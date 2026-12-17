package semantic

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	tcpg "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/search"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
	"github.com/zeokeel/zeokeel/test/pgtest"
)

// pgvectorImage 是 pgvector 官方的 PG 19 镜像（postgres:19.0 不含 pgvector）。
const pgvectorImage = "pgvector/pgvector:pg19"

// vectorReady 表示测试实例是 pgvector 镜像（可以 CREATE EXTENSION vector）。
var vectorReady bool

// TestMain 在非 -short 时启动 pgvector 镜像，并通过 ZEOKEEL_TEST_PG_DSN 让 pgtest / storetest 复用它；
// 启动失败时退回 postgres:19.0，只运行 "扩展不可用时优雅关闭" 的测试。
func TestMain(m *testing.M) {
	flag.Parse()
	var stop func()
	if !testing.Short() && os.Getenv("ZEOKEEL_TEST_PG_DSN") == "" {
		ctx := context.Background()
		c, err := tcpg.Run(ctx, pgvectorImage, tcpg.WithDatabase("postgres"), tcpg.WithUsername("postgres"),
			tcpg.WithPassword("postgres"), tcpg.BasicWaitStrategies())
		if err == nil {
			var dsn string
			if dsn, err = c.ConnectionString(ctx, "sslmode=disable"); err == nil {
				os.Setenv("ZEOKEEL_TEST_PG_DSN", dsn)
				vectorReady = true
			}
			stop = func() { _ = c.Terminate(context.Background()) }
		}
		if err != nil {
			log.Printf("启动 %s 失败，只测试扩展不可用的情形: %v", pgvectorImage, err)
		}
	}
	code := m.Run()
	if stop != nil {
		stop()
	}
	os.Exit(code)
}

const sysDDL = `
CREATE TABLE {{sys}}.files (
  id uuid PRIMARY KEY, sha256 text NOT NULL, size bigint NOT NULL, mime text NOT NULL, name text NOT NULL,
  object_id text NOT NULL, field_id text NOT NULL, backend text NOT NULL, status text NOT NULL,
  text_status text, extracted_text text, uploaded_by uuid NOT NULL, created_at timestamptz NOT NULL, orphan_since timestamptz);
CREATE TABLE {{sys}}.file_link (
  file_id uuid NOT NULL REFERENCES {{sys}}.files(id), object_id text NOT NULL, record_id uuid NOT NULL, field_id text NOT NULL,
  PRIMARY KEY (file_id, object_id, record_id, field_id));
CREATE TABLE {{sys}}.search_doc (
  object_id text NOT NULL, record_id uuid NOT NULL, source text NOT NULL, field_id text NOT NULL, title text NOT NULL,
  content text NOT NULL, tokens tsvector NOT NULL, owner_id uuid, row_version bigint NOT NULL, updated_at timestamptz NOT NULL,
  PRIMARY KEY (object_id, record_id, source));
GRANT SELECT, INSERT, UPDATE, DELETE ON {{sys}}.files, {{sys}}.file_link, {{sys}}.search_doc TO {{rw}};
`

type fakeVis struct {
	mu      sync.Mutex
	scopes  map[uuid.UUID][]search.Scope
	visible map[uuid.UUID]map[uuid.UUID]string
	docs    map[uuid.UUID]*search.Document
}

func (v *fakeVis) Searchable(_ context.Context, _ string, p *contract.Principal, objects []string) ([]search.Scope, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	var out []search.Scope
	for _, s := range v.scopes[p.UserID] {
		if len(objects) == 0 || slices.Contains(objects, s.Object) {
			out = append(out, s)
		}
	}
	return out, nil
}

func (v *fakeVis) Visible(_ context.Context, _ string, p *contract.Principal, _ string, ids []uuid.UUID) (map[uuid.UUID]string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	out := map[uuid.UUID]string{}
	for _, id := range ids {
		if t, ok := v.visible[p.UserID][id]; ok {
			out[id] = t
		}
	}
	return out, nil
}

func (v *fakeVis) Document(_ context.Context, _, _ string, id uuid.UUID) (*search.Document, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.docs[id], nil
}

var (
	segOnce sync.Once
	segVal  *search.Segmenter
	segErr  error
)

func segmenter(t *testing.T) *search.Segmenter {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	segOnce.Do(func() {
		segVal, segErr = search.NewSegmenter(filepath.Join(filepath.Dir(file), "..", "..", "..", "dict", "dict.txt"))
	})
	if segErr != nil {
		t.Fatal(segErr)
	}
	return segVal
}

// conceptVec 是测试用的 "语义"：按概念词给出 3 维向量。
func conceptVec(text string) []float32 {
	switch {
	case strings.Contains(text, "服务器") || strings.Contains(text, "主机"):
		return []float32{1, 0, 0}
	case strings.Contains(text, "计算节点"):
		return []float32{0.9, 0.2, 0}
	case strings.Contains(text, "办公用品"):
		return []float32{0, 1, 0}
	default:
		return []float32{0, 0, 1}
	}
}

type fixture struct {
	env       *storetest.Env
	app       string
	names     store.AppNames
	vis       *fakeVis
	fts       *search.Service
	emb       *fakeEmbeddings
	svc       *Service
	alice     uuid.UUID
	ext       *Extension
	createVec bool
}

func newFixture(t *testing.T, withVectors bool) *fixture {
	t.Helper()
	if testing.Short() {
		t.Skip("集成测试")
	}
	ctx := context.Background()
	env := storetest.New(t)
	key := env.NewApp(t)
	names, _ := store.AppNamesFor(key)
	ddl := strings.NewReplacer("{{sys}}", names.SysSchema, "{{rw}}", names.RWRole).Replace(sysDDL)
	if err := store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, ddl)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	f := &fixture{env: env, app: key, names: names, alice: uuid.Must(uuid.NewV7()),
		vis: &fakeVis{scopes: map[uuid.UUID][]search.Scope{}, visible: map[uuid.UUID]map[uuid.UUID]string{}, docs: map[uuid.UUID]*search.Document{}}}
	var err error
	f.fts, err = search.New(search.Deps{DB: env.Runtime, Segmenter: segmenter(t), Visibility: f.vis})
	if err != nil {
		t.Fatal(err)
	}
	if withVectors {
		if !vectorReady {
			t.Skipf("%s 不可用", pgvectorImage)
		}
		super, err := pgx.Connect(ctx, env.SuperuserDSN)
		if err != nil {
			t.Fatal(err)
		}
		defer super.Close(ctx)
		// 平台撤销了 public 的 USAGE（第 4.1 节）：扩展装在专用 schema 中并授予 USAGE（第 13.3 节安装步骤）。
		for _, s := range []string{`CREATE SCHEMA IF NOT EXISTS extensions`, `GRANT USAGE ON SCHEMA extensions TO PUBLIC`,
			`CREATE EXTENSION IF NOT EXISTS vector WITH SCHEMA extensions`} {
			if _, err := super.Exec(ctx, s); err != nil {
				t.Fatal(err)
			}
		}
		if err := store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: store.RoleMigrator}, func(ctx context.Context, tx pgx.Tx) error {
			return CreateTable(ctx, tx, key, 3)
		}); err != nil {
			t.Fatal(err)
		}
	}
	f.emb = &fakeEmbeddings{dims: 3, vec: conceptVec}
	e := newTestEmbedder(t, f.emb, nil)
	f.svc, err = New(Deps{DB: env.Runtime, Search: f.fts, Embedder: e})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) principal() *contract.Principal {
	return &contract.Principal{UserID: f.alice, ClientID: contract.ClientWebConsole, Channel: contract.ChannelUI}
}

func (f *fixture) put(t *testing.T, rec uuid.UUID, fields map[string]string) {
	t.Helper()
	d := &search.Document{ObjectID: "obj_contract", RecordID: rec, Title: "t", RowVersion: 1}
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		d.Fields = append(d.Fields, search.FieldText{FieldID: k, Text: fields[k]})
	}
	f.vis.mu.Lock()
	f.vis.docs[rec] = d
	f.vis.mu.Unlock()
	ctx := context.Background()
	if err := f.fts.Reindex(ctx, f.app, "obj_contract", rec); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Sync(ctx, f.app, "obj_contract", rec); err != nil {
		t.Fatal(err)
	}
}

// seed：r1 服务器采购合同（可见）、r2 办公用品采购合同（行级不可见）、r3 计算节点扩容方案（可见，无关键词命中）、
// r4 只有被 deny 字段含 "主机"（可见）。
func (f *fixture) seed(t *testing.T) (r1, r2, r3, r4 uuid.UUID) {
	r1, r2, r3, r4 = uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	f.put(t, r1, map[string]string{"fld_name": "华东区服务器采购合同"})
	f.put(t, r2, map[string]string{"fld_name": "华南区办公用品采购合同"})
	f.put(t, r3, map[string]string{"fld_name": "计算节点扩容方案"})
	f.put(t, r4, map[string]string{"fld_name": "年度报告", "fld_secret": "主机机房密码"})
	f.vis.scopes[f.alice] = []search.Scope{{Object: "contract", ObjectID: "obj_contract", Fields: []string{"fld_name"}}}
	f.vis.visible[f.alice] = map[uuid.UUID]string{r1: "合同一", r3: "方案三", r4: "报告四"}
	return
}

func (f *fixture) vecRows(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := store.InTx(context.Background(), f.env.Runtime, store.TxOptions{Role: f.names.RWRole, Session: store.SystemSession("")}, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT record_id::text || '/' || source, model || '/' || content_hash FROM `+f.names.SysSchema+`.search_vec`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k, v string
			if err := rows.Scan(&k, &v); err != nil {
				return err
			}
			out[k] = v
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func hitIDs(hs []search.Hit) []uuid.UUID {
	var out []uuid.UUID
	for _, h := range hs {
		out = append(out, h.ID)
	}
	return out
}

func TestHybridSearch(t *testing.T) {
	f := newFixture(t, true)
	ctx := context.Background()
	r1, r2, r3, r4 := f.seed(t)
	p := f.principal()

	st, err := f.svc.Status(ctx, f.app)
	if err != nil || !st.Enabled || st.Extension == nil || st.Extension.Schema != "extensions" || !st.Extension.Usable || !st.Table {
		t.Fatalf("Status: %+v %v", st, err)
	}

	// 语义命中：关键词 "主机" 在可读字段中没有全文匹配，按向量找到 r1、r3；r4 只在被 deny 的字段中相似，不出现；
	// r2 行级不可见。
	hits, err := f.svc.Search(ctx, f.app, p, search.Query{Query: "主机"})
	if err != nil {
		t.Fatal(err)
	}
	got := hitIDs(hits)
	if len(got) < 2 || got[0] != r1 || got[1] != r3 || slices.Contains(got, r2) {
		t.Fatalf("语义检索: %+v", hits)
	}
	if slices.Contains(got, r4) && hits[slices.Index(got, r4)].Snippet == "主机机房密码" {
		t.Fatal("摘要泄露了被 deny 字段")
	}
	for _, h := range hits {
		if strings.Contains(h.Snippet, "密码") {
			t.Fatalf("摘要泄露了被 deny 字段: %+v", h)
		}
		if h.Score <= 0 {
			t.Fatalf("score: %+v", h)
		}
	}
	if hits[0].Title != "合同一" || hits[0].Snippet != "华东区服务器采购合同" || hits[0].Object != "contract" {
		t.Fatalf("结果: %+v", hits[0])
	}

	// 混合：全文与向量都命中的 r1 排第一；摘要仍标记关键词。
	hits, err = f.svc.Search(ctx, f.app, p, search.Query{Query: "服务器采购"})
	if err != nil || len(hits) == 0 || hits[0].ID != r1 || !strings.Contains(hits[0].Snippet, "【") {
		t.Fatalf("混合: %+v %v", hits, err)
	}
	// limit
	if hits, _ := f.svc.Search(ctx, f.app, p, search.Query{Query: "主机", Limit: 1}); len(hits) != 1 {
		t.Fatalf("limit: %+v", hits)
	}
	// 输入校验与全文检索一致。
	if _, err := f.svc.Search(ctx, f.app, p, search.Query{Query: ""}); err == nil {
		t.Fatal("空查询应报错")
	}
	// 无可检索字段：空结果，不调用嵌入接口。
	n := len(f.emb.requests)
	other := &contract.Principal{UserID: uuid.Must(uuid.NewV7())}
	if hits, err := f.svc.Search(ctx, f.app, other, search.Query{Query: "主机"}); err != nil || len(hits) != 0 || len(f.emb.requests) != n {
		t.Fatalf("无权: %+v %v", hits, err)
	}

	// 嵌入接口出错：退回全文检索，不报错。
	f.emb.mu.Lock()
	f.emb.status = 500
	f.emb.mu.Unlock()
	hits, err = f.svc.Search(ctx, f.app, p, search.Query{Query: "采购合同"})
	if err != nil || !slices.Equal(hitIDs(hits), []uuid.UUID{r1}) {
		t.Fatalf("退回全文: %+v %v", hits, err)
	}
	f.emb.mu.Lock()
	f.emb.status = 0
	f.emb.mu.Unlock()

	// Spec：与全文检索相同的 ID 与 schema，处理器走混合检索。
	spec := f.svc.Spec(f.app)
	base := f.fts.Spec(f.app)
	if spec.ID != base.ID || string(spec.Input) != string(base.Input) || string(spec.Output) != string(base.Output) {
		t.Fatalf("Spec: %+v", spec)
	}
	res, err := spec.Handler(ctx, &contract.Call{Principal: p, Args: []byte(`{"query":"主机"}`)})
	if err != nil {
		t.Fatal(err)
	}
	if r := res.Value.(*search.Result); len(r.Results) < 2 || r.Results[0].ID != r1 {
		t.Fatalf("Handler: %+v", r)
	}
	if _, err := spec.Handler(ctx, &contract.Call{Principal: p, Args: []byte(`{`)}); err == nil {
		t.Fatal("参数格式错误应报错")
	}
}

func TestSyncAndBackfill(t *testing.T) {
	f := newFixture(t, true)
	ctx := context.Background()
	r1, _, _, r4 := f.seed(t)
	rows := f.vecRows(t)
	// 每个 search_doc 行一个向量（r4 两个字段两行）。
	if len(rows) != 5 {
		t.Fatalf("向量行: %v", rows)
	}
	for _, v := range rows {
		if !strings.HasPrefix(v, "bge-m3/") || len(v) != len("bge-m3/")+64 {
			t.Fatalf("model/hash: %s", v)
		}
	}
	// 内容未变时 Sync 不再调用嵌入接口；变更一个字段只嵌入该行。
	n := len(f.emb.requests)
	if err := f.svc.Sync(ctx, f.app, "obj_contract", r1); err != nil || len(f.emb.requests) != n {
		t.Fatalf("未变更不应嵌入: %v", err)
	}
	f.put(t, r4, map[string]string{"fld_name": "年度报告", "fld_secret": "已删除"})
	if len(f.emb.requests) != n+1 || len(f.emb.requests[n].Input) != 1 || f.emb.requests[n].Input[0] != "已删除" {
		t.Fatalf("只嵌入变更行: %+v", f.emb.requests[n:])
	}
	// 记录删除：向量随之清理。
	f.vis.mu.Lock()
	f.vis.docs[r4].Deleted = true
	f.vis.mu.Unlock()
	if err := f.fts.Reindex(ctx, f.app, "obj_contract", r4); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Sync(ctx, f.app, "obj_contract", r4); err != nil {
		t.Fatal(err)
	}
	for k := range f.vecRows(t) {
		if strings.HasPrefix(k, r4.String()) {
			t.Fatalf("删除后残留向量: %s", k)
		}
	}
	// Backfill：清空后全部重建；更换模型后全部视为过期。
	err := store.InTx(ctx, f.env.Runtime, store.TxOptions{Role: f.names.RWRole, Session: store.SystemSession("")}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM `+f.names.SysSchema+`.search_vec`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	cnt, err := f.svc.Backfill(ctx, f.app, 2)
	if err != nil || cnt != 3 || len(f.vecRows(t)) != 3 {
		t.Fatalf("Backfill: %d %v %v", cnt, err, f.vecRows(t))
	}
	if cnt, err := f.svc.Backfill(ctx, f.app, 2); err != nil || cnt != 0 {
		t.Fatalf("重复 Backfill: %d %v", cnt, err)
	}
	e2, _ := NewOpenAI(testClient(t), OpenAIConfig{BaseURL: f.svc.d.Embedder.(*OpenAI).cfg.BaseURL, Model: "other", Dimensions: 3})
	svc2, _ := New(Deps{DB: f.env.Runtime, Search: f.fts, Embedder: e2})
	if cnt, err := svc2.Backfill(ctx, f.app, 10); err != nil || cnt != 3 {
		t.Fatalf("换模型 Backfill: %d %v", cnt, err)
	}
	for _, v := range f.vecRows(t) {
		if !strings.HasPrefix(v, "other/") {
			t.Fatalf("换模型后: %s", v)
		}
	}
	// 嵌入接口出错时 Backfill 返回错误。
	f.emb.mu.Lock()
	f.emb.status = 500
	f.emb.mu.Unlock()
	if _, err := f.svc.Backfill(ctx, f.app, 10); err == nil {
		t.Fatal("嵌入失败应报错")
	}

	// CreateTable 可重复执行；维度变化报错。
	err = store.MigratorTx(ctx, f.env.Migrator, store.MigratorTxOptions{Role: store.RoleMigrator}, func(ctx context.Context, tx pgx.Tx) error {
		return CreateTable(ctx, tx, f.app, 3)
	})
	if err != nil {
		t.Fatal(err)
	}
	err = store.MigratorTx(ctx, f.env.Migrator, store.MigratorTxOptions{Role: store.RoleMigrator}, func(ctx context.Context, tx pgx.Tx) error {
		return CreateTable(ctx, tx, f.app, 4)
	})
	if err == nil || !strings.Contains(err.Error(), "维度") {
		t.Fatalf("维度变化应报错: %v", err)
	}
}

// TestUnavailable：扩展未安装（或向量表未建、未配置嵌入接口）时功能关闭，<app>.search 与全文检索结果相同，Sync / Backfill 为空操作。
func TestUnavailable(t *testing.T) {
	f := newFixture(t, false)
	ctx := context.Background()
	r1, _, _, _ := f.seed(t) // put 中的 Sync 不报错
	if rows := f.emb.requests; len(rows) != 0 {
		t.Fatalf("功能关闭时不应调用嵌入接口: %d", len(rows))
	}
	st, err := f.svc.Status(ctx, f.app)
	if err != nil || st.Enabled || st.Table {
		t.Fatalf("Status: %+v %v", st, err)
	}
	p := f.principal()
	for _, q := range []string{"采购合同", "主机"} {
		want, err := f.fts.Search(ctx, f.app, p, search.Query{Query: q})
		if err != nil {
			t.Fatal(err)
		}
		got, err := f.svc.Search(ctx, f.app, p, search.Query{Query: q})
		if err != nil || fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("%s: got %+v want %+v (%v)", q, got, want, err)
		}
	}
	if got, _ := f.svc.Search(ctx, f.app, p, search.Query{Query: "采购合同"}); len(got) != 1 || got[0].ID != r1 {
		t.Fatalf("%+v", got)
	}
	if n, err := f.svc.Backfill(ctx, f.app, 10); err != nil || n != 0 {
		t.Fatalf("Backfill: %d %v", n, err)
	}
	// 未配置嵌入接口：同样退回全文检索。
	svc, err := New(Deps{DB: f.env.Runtime, Search: f.fts})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := svc.Search(ctx, f.app, p, search.Query{Query: "采购合同"}); err != nil || len(got) != 1 {
		t.Fatalf("无嵌入接口: %+v %v", got, err)
	}
	if err := svc.Sync(ctx, f.app, "obj_contract", r1); err != nil {
		t.Fatal(err)
	}
}

// TestDetectWithoutExtension：未安装扩展的数据库中 Detect 返回 nil，CreateTable 返回 ErrUnavailable。
func TestDetectWithoutExtension(t *testing.T) {
	dsn := pgtest.NewDatabase(t)
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	ext, err := Detect(ctx, conn)
	if err != nil || ext != nil {
		t.Fatalf("Detect: %+v %v", ext, err)
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := CreateTable(ctx, tx, "crm", 3); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("CreateTable: %v", err)
	}
	_ = tx.Rollback(ctx)
	if vectorReady {
		if _, err := conn.Exec(ctx, `CREATE EXTENSION vector`); err != nil {
			t.Fatal(err)
		}
		ext, err := Detect(ctx, conn)
		if err != nil || ext == nil || ext.Schema != "public" || ext.Version == "" || !ext.Usable {
			t.Fatalf("Detect: %+v %v", ext, err)
		}
		t.Logf("pgvector %s", ext.Version)
		// 当前角色对扩展所在 schema 没有 USAGE 时视为不可用。
		for _, s := range []string{`CREATE ROLE semantic_nousage NOLOGIN`, `REVOKE ALL ON SCHEMA public FROM PUBLIC`, `SET ROLE semantic_nousage`} {
			if _, err := conn.Exec(ctx, s); err != nil {
				t.Fatal(err)
			}
		}
		t.Cleanup(func() {
			c, err := pgx.Connect(context.Background(), dsn)
			if err == nil {
				_, _ = c.Exec(context.Background(), `DROP ROLE IF EXISTS semantic_nousage`)
				c.Close(context.Background())
			}
		})
		ext, err = Detect(ctx, conn)
		if err != nil || ext == nil || ext.Usable {
			t.Fatalf("无 USAGE: %+v %v", ext, err)
		}
		tx2, err := conn.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := CreateTable(ctx, tx2, "crm", 3); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("无 USAGE 时 CreateTable: %v", err)
		}
		_ = tx2.Rollback(ctx)
		if _, err := conn.Exec(ctx, `RESET ROLE`); err != nil {
			t.Fatal(err)
		}
	}
	_ = time.Now
}

// TestEnsureTable：provision / upgrade 按配置调用；扩展不可用或未配置（dims = 0）时为空操作。
func TestEnsureTable(t *testing.T) {
	f := newFixture(t, false)
	ctx := context.Background()
	if err := EnsureTable(ctx, f.env.Migrator, f.app, 0); err != nil {
		t.Fatal(err)
	}
	if st, _ := f.svc.Status(ctx, f.app); st.Table {
		t.Fatal("dims = 0 时不应建表")
	}
	if !vectorReady {
		if err := EnsureTable(ctx, f.env.Migrator, f.app, 3); err != nil {
			t.Fatalf("扩展不可用时应为空操作: %v", err)
		}
		return
	}
	newFixture(t, true) // 确保扩展已安装（共用部署）
	for i := 0; i < 2; i++ {
		if err := EnsureTable(ctx, f.env.Migrator, f.app, 3); err != nil {
			t.Fatal(err)
		}
	}
	if st, err := f.svc.Status(ctx, f.app); err != nil || !st.Enabled {
		t.Fatalf("Status: %+v %v", st, err)
	}
}
