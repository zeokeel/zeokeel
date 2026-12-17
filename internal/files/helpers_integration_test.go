package files

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
)

// sysDDL 是第 13.1.2 节与第 4.6.1 节的表（迁移引擎负责正式创建；测试中按规格自建）。
const sysDDL = `
CREATE TABLE {{sys}}.files (
  id uuid PRIMARY KEY, sha256 text NOT NULL, size bigint NOT NULL, mime text NOT NULL, name text NOT NULL,
  object_id text NOT NULL, field_id text NOT NULL, backend text NOT NULL, status text NOT NULL,
  text_status text, extracted_text text, uploaded_by uuid NOT NULL, created_at timestamptz NOT NULL, orphan_since timestamptz);
CREATE INDEX ix_files_sha256 ON {{sys}}.files (sha256);
CREATE TABLE {{sys}}.file_link (
  file_id uuid NOT NULL REFERENCES {{sys}}.files(id), object_id text NOT NULL, record_id uuid NOT NULL, field_id text NOT NULL,
  PRIMARY KEY (file_id, object_id, record_id, field_id));
CREATE TABLE {{sys}}.audit (
  id uuid NOT NULL, at timestamptz NOT NULL, user_id uuid, client_id text, channel text, capability_id text NOT NULL,
  outcome text NOT NULL, args jsonb, result_summary jsonb, trace_id text, duration_ms int, object_id text,
  record_ids uuid[], field_reads text[], PRIMARY KEY (id, at));
GRANT SELECT, INSERT, UPDATE, DELETE ON {{sys}}.files, {{sys}}.file_link TO {{rw}};
GRANT SELECT, INSERT ON {{sys}}.audit TO {{rw}};
`

type fixture struct {
	env   *storetest.Env
	app   string
	names store.AppNames
	vis   *fakeVis
	svc   *Service
	store Store
	clock *clock
	user  uuid.UUID
	other uuid.UUID
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

// fakeVis 模拟 data 实现的 files.Visibility。
type fakeVis struct {
	mu       sync.Mutex
	targets  map[string]*Target               // "object.field"
	readable map[uuid.UUID]map[uuid.UUID]bool // 记录 ID → 用户 → 可读
}

func (v *fakeVis) UploadTarget(_ context.Context, app string, p *contract.Principal, object, field string) (*Target, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	t, ok := v.targets[object+"."+field]
	if !ok {
		return nil, contract.Errorf(contract.CodeForbidden, "无权上传")
	}
	return t, nil
}

func (v *fakeVis) LinksReadable(_ context.Context, app string, p *contract.Principal, links []Link) (bool, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, l := range links {
		if v.readable[l.RecordID][p.UserID] {
			return true, nil
		}
	}
	return false, nil
}

func (v *fakeVis) allow(record, user uuid.UUID) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.readable[record] == nil {
		v.readable[record] = map[uuid.UUID]bool{}
	}
	v.readable[record][user] = true
}

func newFixture(t *testing.T, st Store, mod ...func(*Deps)) *fixture {
	t.Helper()
	if testing.Short() {
		t.Skip("集成测试")
	}
	env := storetest.New(t)
	key := env.NewApp(t)
	names, _ := store.AppNamesFor(key)
	ctx := context.Background()
	ddl := strings.NewReplacer("{{sys}}", names.SysSchema, "{{rw}}", names.RWRole).Replace(sysDDL)
	// 应用审计哈希链（第 10.8.1 节；正式环境由 sysdb 执行）。
	chain, _ := store.AppAuditChain(key)
	ddl += ";\n" + strings.Join(chain.DDL(), ";\n")
	err := store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, ddl)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if st == nil {
		ls, err := NewLocalStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		st = ls
	}
	f := &fixture{
		env: env, app: key, names: names, store: st,
		clock: &clock{t: time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)},
		user:  uuid.Must(uuid.NewV7()), other: uuid.Must(uuid.NewV7()),
		vis: &fakeVis{
			targets: map[string]*Target{
				"contract.scan":  {ObjectID: "obj_contract", FieldID: "fld_scan", MaxSize: 1 << 20, Accept: []string{"application/pdf", "text/plain", "image/*"}},
				"contract.files": {ObjectID: "obj_contract", FieldID: "fld_files"},
			},
			readable: map[uuid.UUID]map[uuid.UUID]bool{},
		},
	}
	d := Deps{
		DB: env.Runtime, Store: st, Signer: testSigner(t), Visibility: f.vis,
		MaxSize: 10 << 20, TempDir: t.TempDir(), Now: f.clock.Now,
	}
	for _, m := range mod {
		m(&d)
	}
	svc, err := New(d)
	if err != nil {
		t.Fatal(err)
	}
	f.svc = svc
	return f
}

func (f *fixture) principal(u uuid.UUID) *contract.Principal {
	return &contract.Principal{UserID: u, ClientID: contract.ClientWebConsole, Channel: contract.ChannelUI}
}

// rw 以应用 rw 角色执行（系统上下文）。
func (f *fixture) rw(t *testing.T, fn func(ctx context.Context, tx pgx.Tx) error) {
	t.Helper()
	err := store.InTx(context.Background(), f.env.Runtime, store.TxOptions{Role: f.names.RWRole, Session: store.SystemSession("t")}, fn)
	if err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) fileRow(t *testing.T, id uuid.UUID) (status, sha, mime, textStatus string) {
	t.Helper()
	f.rw(t, func(ctx context.Context, tx pgx.Tx) error {
		var ts *string
		err := tx.QueryRow(ctx, `SELECT status, sha256, mime, text_status FROM `+f.names.SysSchema+`.files WHERE id = $1`, id).Scan(&status, &sha, &mime, &ts)
		if ts != nil {
			textStatus = *ts
		}
		return err
	})
	return
}

func (f *fixture) link(t *testing.T, fileID, record uuid.UUID, fieldID string) {
	t.Helper()
	f.rw(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO `+f.names.SysSchema+`.file_link VALUES ($1, 'obj_contract', $2, $3)`, fileID, record, fieldID)
		return err
	})
}
