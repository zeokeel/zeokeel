package search

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
	"github.com/zeokeel/zeokeel/test/pgtest"
)

// sysDDL 是第 13.1.2 节、第 13.2.2 节的表（正式由迁移引擎创建；测试按规格自建）。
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
CREATE INDEX ix_search_doc_tokens ON {{sys}}.search_doc USING gin (tokens);
GRANT SELECT, INSERT, UPDATE, DELETE ON {{sys}}.files, {{sys}}.file_link, {{sys}}.search_doc TO {{rw}};
`

// fakeVis 模拟 data 实现的 search.Visibility。
type fakeVis struct {
	mu       sync.Mutex
	scopes   map[uuid.UUID][]Scope              // 用户 → 可检索范围
	visible  map[uuid.UUID]map[uuid.UUID]string // 用户 → 可见记录 → 标题
	docs     map[uuid.UUID]*Document
	asked    [][]string // Searchable 收到的 objects
	visCalls int
}

func (v *fakeVis) Searchable(_ context.Context, app string, p *contract.Principal, objects []string) ([]Scope, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.asked = append(v.asked, objects)
	var out []Scope
	for _, s := range v.scopes[p.UserID] {
		if len(objects) == 0 || slices.Contains(objects, s.Object) {
			out = append(out, s)
		}
	}
	return out, nil
}

func (v *fakeVis) Visible(_ context.Context, app string, p *contract.Principal, object string, ids []uuid.UUID) (map[uuid.UUID]string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.visCalls++
	out := map[uuid.UUID]string{}
	for _, id := range ids {
		if t, ok := v.visible[p.UserID][id]; ok {
			out[id] = t
		}
	}
	return out, nil
}

func (v *fakeVis) Document(_ context.Context, app, objectID string, id uuid.UUID) (*Document, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.docs[id], nil
}

type fixture struct {
	env   *storetest.Env
	app   string
	names store.AppNames
	vis   *fakeVis
	svc   *Service
	alice uuid.UUID
	bob   uuid.UUID
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	if testing.Short() {
		t.Skip("集成测试")
	}
	env := storetest.New(t)
	key := env.NewApp(t)
	names, _ := store.AppNamesFor(key)
	ddl := strings.NewReplacer("{{sys}}", names.SysSchema, "{{rw}}", names.RWRole).Replace(sysDDL)
	err := store.MigratorTx(context.Background(), env.Migrator, store.MigratorTxOptions{Role: names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, ddl)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{env: env, app: key, names: names, alice: uuid.Must(uuid.NewV7()), bob: uuid.Must(uuid.NewV7()),
		vis: &fakeVis{scopes: map[uuid.UUID][]Scope{}, visible: map[uuid.UUID]map[uuid.UUID]string{}, docs: map[uuid.UUID]*Document{}}}
	f.svc, err = New(Deps{DB: env.Runtime, Segmenter: testSegmenter(t), Visibility: f.vis,
		Now: func() time.Time { return time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC) }})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) principal(u uuid.UUID) *contract.Principal {
	return &contract.Principal{UserID: u, ClientID: contract.ClientWebConsole, Channel: contract.ChannelUI}
}

func (f *fixture) rw(t *testing.T, fn func(ctx context.Context, tx pgx.Tx) error) {
	t.Helper()
	if err := store.InTx(context.Background(), f.env.Runtime, store.TxOptions{Role: f.names.RWRole, Session: store.SystemSession("t")}, fn); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) sources(t *testing.T, rec uuid.UUID) []string {
	t.Helper()
	var out []string
	f.rw(t, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT source FROM `+f.names.SysSchema+`.search_doc WHERE record_id = $1 ORDER BY source`, rec)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	return out
}

// addFile 插入一个已提取文本的文件并关联到记录。
func (f *fixture) addFile(t *testing.T, rec uuid.UUID, fieldID, text, textStatus string) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	f.rw(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO `+f.names.SysSchema+`.files (id, sha256, size, mime, name, object_id, field_id, backend, status, text_status, extracted_text, uploaded_by, created_at)
			VALUES ($1, 'x', 1, 'text/plain', 'a.txt', 'obj_contract', $2, 'local', 'ready', $3, $4, $5, now())`, id, fieldID, textStatus, text, f.alice)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO `+f.names.SysSchema+`.file_link VALUES ($1, 'obj_contract', $2, $3)`, id, rec, fieldID)
		return err
	})
	return id
}

func (f *fixture) doc(rec uuid.UUID, title string, fields map[string]string, fileFields ...string) {
	d := &Document{ObjectID: "obj_contract", RecordID: rec, Title: title, RowVersion: 3, FileFields: fileFields}
	for _, k := range slices.Sorted(mapsKeys(fields)) {
		d.Fields = append(d.Fields, FieldText{FieldID: k, Text: fields[k]})
	}
	f.vis.mu.Lock()
	f.vis.docs[rec] = d
	f.vis.mu.Unlock()
}

func mapsKeys(m map[string]string) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

func TestReindex(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	rec := uuid.Must(uuid.NewV7())
	fileA := f.addFile(t, rec, "fld_scan", "附件里的保密条款", "done")
	f.addFile(t, rec, "fld_scan", "", "pending")     // 尚未提取：不建行
	f.addFile(t, rec, "fld_other", "其他附件字段", "done") // 不在 search.fields：不建行
	f.doc(rec, "采购合同 A", map[string]string{"fld_name": "华东采购合同", "fld_note": "", "fld_desc": "关于服务器采购"}, "fld_scan")
	if err := f.svc.Reindex(ctx, f.app, "obj_contract", rec); err != nil {
		t.Fatal(err)
	}
	want := []string{"field:fld_desc", "field:fld_name", "file:" + fileA.String()}
	if got := f.sources(t, rec); !slices.Equal(got, want) {
		t.Fatalf("索引行: %q", got)
	}
	f.rw(t, func(ctx context.Context, tx pgx.Tx) error {
		var title, fieldID, tokens string
		var rv int64
		err := tx.QueryRow(ctx, `SELECT title, field_id, tokens::text, row_version FROM `+f.names.SysSchema+`.search_doc WHERE source = $1`, "file:"+fileA.String()).Scan(&title, &fieldID, &tokens, &rv)
		if err != nil {
			return err
		}
		if title != "采购合同 A" || fieldID != "fld_scan" || rv != 3 || !strings.Contains(tokens, "'保密'") || !strings.Contains(tokens, "'条款'") {
			t.Errorf("file 行: %s %s %s %d", title, fieldID, tokens, rv)
		}
		return nil
	})
	// 重建：先删后建（字段变为空则删除该行）。
	f.doc(rec, "采购合同 A", map[string]string{"fld_name": "华东采购合同"})
	if err := f.svc.Reindex(ctx, f.app, "obj_contract", rec); err != nil {
		t.Fatal(err)
	}
	if got := f.sources(t, rec); !slices.Equal(got, []string{"field:fld_name"}) {
		t.Fatalf("重建后: %q", got)
	}
	// 软删除：只删除。记录不存在：同样只删除。
	f.vis.docs[rec].Deleted = true
	if err := f.svc.Reindex(ctx, f.app, "obj_contract", rec); err != nil {
		t.Fatal(err)
	}
	if got := f.sources(t, rec); len(got) != 0 {
		t.Fatalf("软删除后: %q", got)
	}
	f.doc(rec, "x", map[string]string{"fld_name": "y"})
	f.svc.Reindex(ctx, f.app, "obj_contract", rec)
	delete(f.vis.docs, rec)
	if err := f.svc.Reindex(ctx, f.app, "obj_contract", rec); err != nil || len(f.sources(t, rec)) != 0 {
		t.Fatalf("记录不存在: %v", err)
	}
	// 原文超过 1 MB 截断。
	big := uuid.Must(uuid.NewV7())
	f.doc(big, "大", map[string]string{"fld_desc": strings.Repeat("合同", 400_000)})
	if err := f.svc.Reindex(ctx, f.app, "obj_contract", big); err != nil {
		t.Fatal(err)
	}
	f.rw(t, func(ctx context.Context, tx pgx.Tx) error {
		var n int
		tx.QueryRow(ctx, `SELECT octet_length(content) FROM `+f.names.SysSchema+`.search_doc WHERE record_id = $1`, big).Scan(&n)
		if n > MaxContentBytes {
			t.Errorf("content 应 ≤ 1 MB: %d", n)
		}
		return nil
	})
}

func (f *fixture) seed(t *testing.T) (r1, r2, r3 uuid.UUID, file uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	r1, r2, r3 = uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	file = f.addFile(t, r3, "fld_scan", "扫描件中写明了违约金条款", "done")
	f.doc(r1, "索引标题1", map[string]string{"fld_name": "华东区服务器采购合同", "fld_secret": "合同底价机密"})
	f.doc(r2, "索引标题2", map[string]string{"fld_name": "华南区办公用品采购合同"})
	f.doc(r3, "索引标题3", map[string]string{"fld_name": "租赁协议"}, "fld_scan")
	for _, r := range []uuid.UUID{r1, r2, r3} {
		if err := f.svc.Reindex(ctx, f.app, "obj_contract", r); err != nil {
			t.Fatal(err)
		}
	}
	// alice：可检索 name 与附件字段；fld_secret 在某个条目中被 deny，不参与检索。
	f.vis.scopes[f.alice] = []Scope{{Object: "contract", ObjectID: "obj_contract", Fields: []string{"fld_name", "fld_scan"}}}
	f.vis.visible[f.alice] = map[uuid.UUID]string{r1: "合同一", r3: "合同三"} // r2 行级不可见
	return
}

func ids(hits []Hit) []uuid.UUID {
	var out []uuid.UUID
	for _, h := range hits {
		out = append(out, h.ID)
	}
	return out
}

func TestSearch(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	r1, _, r3, file := f.seed(t)
	p := f.principal(f.alice)

	hits, err := f.svc.Search(ctx, f.app, p, Query{Query: "采购合同"})
	if err != nil {
		t.Fatal(err)
	}
	// r2 行级不可见被过滤；标题取查询编译器投影的 titleField，不用 search_doc.title。
	if len(hits) != 1 || hits[0].ID != r1 || hits[0].Object != "contract" || hits[0].Title != "合同一" || hits[0].Score <= 0 {
		t.Fatalf("%+v", hits)
	}
	if hits[0].Snippet != "华东区服务器【采购】合同" {
		t.Errorf("摘要: %q", hits[0].Snippet)
	}
	// 被 deny 的字段不参与匹配（防止探测）。
	if hits, _ := f.svc.Search(ctx, f.app, p, Query{Query: "底价"}); len(hits) != 0 {
		t.Fatalf("不可检索字段命中: %+v", hits)
	}
	// 附件文本命中；摘要来自匹配行。
	hits, err = f.svc.Search(ctx, f.app, p, Query{Query: "违约金"})
	if err != nil || len(hits) != 1 || hits[0].ID != r3 || !strings.Contains(hits[0].Snippet, "【违约金】") {
		t.Fatalf("附件命中: %+v %v", hits, err)
	}
	// 文件已不再关联到该记录时，file: 行不参与匹配。
	f.rw(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM `+f.names.SysSchema+`.file_link WHERE file_id = $1`, file)
		return err
	})
	if hits, _ := f.svc.Search(ctx, f.app, p, Query{Query: "违约金"}); len(hits) != 0 {
		t.Fatalf("取消关联后不应命中: %+v", hits)
	}
	// 用户在应用中没有任何可检索对象：空结果，不查询可见性。
	before := f.vis.visCalls
	if hits, err := f.svc.Search(ctx, f.app, f.principal(f.bob), Query{Query: "采购合同"}); err != nil || len(hits) != 0 || f.vis.visCalls != before {
		t.Fatalf("无权对象: %+v %v", hits, err)
	}
	// objects 参数传给 Visibility。
	f.svc.Search(ctx, f.app, p, Query{Query: "合同", Objects: []string{"contract"}})
	if last := f.vis.asked[len(f.vis.asked)-1]; !slices.Equal(last, []string{"contract"}) {
		t.Errorf("objects: %q", last)
	}
}

func TestSearchQueryEdgeCases(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.seed(t)
	p := f.principal(f.alice)
	// tsquery 语法字符作为普通文本处理，不报错。
	for _, q := range []string{"合同 & | ! : ( ) '", "'; DROP TABLE x; --", "a:*", "!!!", "合同<->采购"} {
		if _, err := f.svc.Search(ctx, f.app, p, Query{Query: q}); err != nil {
			t.Errorf("%q: %v", q, err)
		}
	}
	// 分词后为空：空结果。
	if hits, err := f.svc.Search(ctx, f.app, p, Query{Query: "，。！"}); err != nil || len(hits) != 0 {
		t.Errorf("空分词: %+v %v", hits, err)
	}
	// 参数校验。
	for _, q := range []Query{{Query: ""}, {Query: "合同", Limit: 51}, {Query: "合同", Limit: -1}, {Query: strings.Repeat("长", MaxQueryRunes+1)}} {
		var ce *contract.Error
		if _, err := f.svc.Search(ctx, f.app, p, q); !errors.As(err, &ce) || ce.Code != contract.CodeInvalidInput {
			t.Errorf("%+v: %v", q, err)
		}
	}
}

func TestSearchLimitAndOrder(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.vis.scopes[f.alice] = []Scope{{Object: "contract", ObjectID: "obj_contract", Fields: []string{"fld_name"}}}
	f.vis.visible[f.alice] = map[uuid.UUID]string{}
	var strong uuid.UUID
	for i := 0; i < 8; i++ {
		rec := uuid.Must(uuid.NewV7())
		text := fmt.Sprintf("第%d号 采购 说明 文本 很长 很长 很长", i)
		if i == 5 {
			text, strong = "采购 采购 采购 采购", rec
		}
		f.doc(rec, "", map[string]string{"fld_name": text})
		if err := f.svc.Reindex(ctx, f.app, "obj_contract", rec); err != nil {
			t.Fatal(err)
		}
		f.vis.visible[f.alice][rec] = fmt.Sprint(i)
	}
	hits, err := f.svc.Search(ctx, f.app, f.principal(f.alice), Query{Query: "采购", Limit: 3})
	if err != nil || len(hits) != 3 {
		t.Fatalf("limit: %d %v", len(hits), err)
	}
	if hits[0].ID != strong || hits[0].Score < hits[1].Score || hits[1].Score < hits[2].Score {
		t.Errorf("按得分排序: %+v", hits)
	}
}

func TestRetokenizeAll(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	r1, _, _, _ := f.seed(t)
	// 模拟 pg_upgrade 后旧的 tsvector 失效：清空后由回填重新计算。
	f.rw(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE `+f.names.SysSchema+`.search_doc SET tokens = ''::tsvector`)
		return err
	})
	if hits, _ := f.svc.Search(ctx, f.app, f.principal(f.alice), Query{Query: "采购"}); len(hits) != 0 {
		t.Fatal("清空后不应命中")
	}
	n, err := f.svc.RetokenizeAll(ctx, f.app, 2)
	if err != nil || n != 5 {
		t.Fatalf("重算 %d 行: %v", n, err)
	}
	if hits, _ := f.svc.Search(ctx, f.app, f.principal(f.alice), Query{Query: "采购"}); len(hits) != 1 || hits[0].ID != r1 {
		t.Fatalf("重算后: %+v", hits)
	}
}

// TestTSVectorLocaleProviders 验证第 2.1.1 节的 PG 19 注意事项：应用层分词后用空格拼接的输入，
// 在 libc、builtin、ICU 三种 locale provider 的数据库中 to_tsvector('simple', …) 都得到相同的中文词元。
func TestTSVectorLocaleProviders(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	seg := testSegmenter(t)
	input := Join(seg.IndexTokens("华东区服务器采购合同 Order-2026 B超检查"))
	conn, err := pgx.Connect(ctx, f.env.SuperuserDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	var provider string
	if err := conn.QueryRow(ctx, `SELECT datlocprovider::text FROM pg_database WHERE datname = current_database()`).Scan(&provider); err != nil {
		t.Fatal(err)
	}
	t.Logf("测试库 locale provider: %s", provider)
	var base string
	if err := conn.QueryRow(ctx, `SELECT to_tsvector('simple', $1)::text`, input).Scan(&base); err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"'华东'", "'服务器'", "'采购'", "'合同'", "'b超'"} {
		if !strings.Contains(base, w) {
			t.Errorf("缺少词元 %s: %s", w, base)
		}
	}
	for name, opts := range map[string]string{
		"builtin": "LOCALE_PROVIDER builtin BUILTIN_LOCALE 'C.UTF-8'",
		"icu":     "LOCALE_PROVIDER icu ICU_LOCALE 'und' LOCALE 'C.UTF-8'",
	} {
		db := "zeokeel_locale_" + name + "_" + strings.ReplaceAll(uuid.NewString()[:8], "-", "")
		if _, err := conn.Exec(ctx, `CREATE DATABASE `+db+` TEMPLATE template0 ENCODING 'UTF8' `+opts); err != nil {
			t.Logf("跳过 %s：%v", name, err)
			continue
		}
		t.Cleanup(func() { conn.Exec(context.Background(), `DROP DATABASE IF EXISTS `+db+` WITH (FORCE)`) })
		c2, err := pgx.Connect(ctx, pgtest.WithDatabase(t, f.env.SuperuserDSN, db))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var got string
		err = c2.QueryRow(ctx, `SELECT to_tsvector('simple', $1)::text`, input).Scan(&got)
		c2.Close(ctx)
		if err != nil || got != base {
			t.Errorf("%s provider: %s（libc: %s）%v", name, got, base, err)
		}
	}
}

// TestHasDocs：对象是否已有任何索引行（检索索引缺口检查，ADR-103）。
func TestHasDocs(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	ok, err := f.svc.HasDocs(ctx, f.app, "obj_contract")
	if err != nil || ok {
		t.Fatalf("空索引: %v %v", ok, err)
	}
	rec := uuid.Must(uuid.NewV7())
	f.doc(rec, "采购合同 A", map[string]string{"fld_name": "华东采购合同"})
	if err := f.svc.Reindex(ctx, f.app, "obj_contract", rec); err != nil {
		t.Fatal(err)
	}
	ok, err = f.svc.HasDocs(ctx, f.app, "obj_contract")
	if err != nil || !ok {
		t.Fatalf("已建索引: %v %v", ok, err)
	}
	if ok, _ := f.svc.HasDocs(ctx, f.app, "obj_other"); ok {
		t.Fatal("其他对象没有索引")
	}
}
