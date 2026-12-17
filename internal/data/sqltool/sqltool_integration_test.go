package sqltool

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
)

type fixture struct {
	env       *storetest.Env
	app       string
	svc       *Service
	provision atomic.Int32
}

// newFixture 新建应用：业务表 customer、系统表 secret_x、BI 视图 customer（不含 phone 列）。
func newFixture(t *testing.T, timeout time.Duration) *fixture {
	t.Helper()
	if testing.Short() {
		t.Skip("集成测试")
	}
	env := storetest.New(t)
	app := env.NewApp(t)
	n, err := store.AppNamesFor(app)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	id := func(s string) string { return pgx.Identifier{s}.Sanitize() }
	err = pgx.BeginFunc(ctx, env.Migrator, func(tx pgx.Tx) error {
		if err := store.EnableAppBI(ctx, tx, app); err != nil {
			return err
		}
		for _, s := range []string{
			"SET LOCAL ROLE " + id(n.OwnerRole),
			`CREATE TABLE ` + id(n.Schema) + `.customer (id uuid PRIMARY KEY, name text, phone text, amount numeric(18,2),
				tags text[], born date, created_at timestamptz, meta jsonb, deleted_at timestamptz)`,
			`INSERT INTO ` + id(n.Schema) + `.customer VALUES
				('01900000-0000-7000-8000-000000000001', '华东客户', '13800000000', 1234.50, '{a,b}', '1990-05-06', '2026-12-11 08:00:00+08', '{"k":1}', NULL),
				('01900000-0000-7000-8000-000000000002', '已删除', NULL, 1, NULL, NULL, NULL, NULL, now())`,
			`CREATE TABLE ` + id(n.SysSchema) + `.secret_x (v text)`,
			`CREATE VIEW ` + id(n.BISchema) + `.customer AS SELECT id, name, amount, tags, born, created_at, meta
				FROM ` + id(n.Schema) + `.customer WHERE deleted_at IS NULL`,
			`GRANT SELECT ON ` + id(n.BISchema) + `.customer TO ` + id(n.BIRole),
		} {
			if _, err := tx.Exec(ctx, s); err != nil {
				return fmt.Errorf("%s: %w", s, err)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := pgx.ParseConfig(env.RuntimeDSN)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{env: env, app: app}
	svc, err := New(Options{
		ConnConfig: cfg, MAC: testSigner(t), StatementTimeout: timeout,
		Provisioner: provisionFunc(func(ctx context.Context, app, pw string) error {
			f.provision.Add(1)
			return store.EnsureSQLLogin(ctx, env.Migrator, app, pw)
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	f.svc = svc
	t.Cleanup(func() {
		ctx := context.Background()
		_ = store.DropSQLLogin(ctx, env.Migrator, app)
		_, _ = env.Migrator.Exec(ctx, "DROP ROLE IF EXISTS "+id(n.BILogin))
	})
	return f
}

func (f *fixture) query(t *testing.T, q Query) (*Result, error) {
	t.Helper()
	return f.svc.Query(context.Background(), f.app, q)
}

func wantCode(t *testing.T, err error, code contract.Code) *contract.Error {
	t.Helper()
	if err == nil {
		t.Fatalf("期望 %s，实际成功", code)
	}
	ce := contract.AsError(err)
	if ce.Code != code {
		t.Fatalf("期望 %s，得到 %s：%v", code, ce.Code, err)
	}
	return ce
}

func TestIntegrationReadsBIView(t *testing.T) {
	f := newFixture(t, 0)
	res, err := f.query(t, Query{SQL: "SELECT * FROM app_" + f.app + "_bi.customer"})
	if err != nil {
		t.Fatal(err)
	}
	if f.provision.Load() != 1 {
		t.Fatalf("首次调用应创建登录角色一次，实际 %d 次", f.provision.Load())
	}
	b, _ := json.Marshal(res)
	want := `{"columns":[{"name":"id","type":"uuid"},{"name":"name","type":"text"},{"name":"amount","type":"numeric"},` +
		`{"name":"tags","type":"_text"},{"name":"born","type":"date"},{"name":"created_at","type":"timestamptz"},{"name":"meta","type":"jsonb"}],` +
		`"rows":[["01900000-0000-7000-8000-000000000001","华东客户","1234.50",["a","b"],"1990-05-06","2026-12-11T00:00:00Z",{"k":1}]],` +
		`"rowCount":1,"truncated":false}`
	if string(b) != want {
		t.Fatalf("结果\n%s\n期望\n%s", b, want)
	}
	if _, err := f.query(t, Query{SQL: "SELECT count(*) FROM app_" + f.app + "_bi.customer"}); err != nil {
		t.Fatal(err)
	}
	if f.provision.Load() != 1 {
		t.Fatal("登录成功时不应再创建角色")
	}
}

func TestIntegrationCannotReadOtherData(t *testing.T) {
	f := newFixture(t, 0)
	other := f.env.NewApp(t)
	for _, sql := range []string{
		"SELECT * FROM app_" + f.app + ".customer",
		"SELECT * FROM app_" + f.app + "_sys.secret_x",
		"SELECT * FROM platform.users",
		"SELECT * FROM platform.data_key",
		"SELECT * FROM app_" + other + ".m2m_x",
	} {
		_, err := f.query(t, Query{SQL: sql})
		ce := wantCode(t, err, contract.CodeForbidden)
		if !strings.Contains(ce.Message, "BI 视图") {
			t.Errorf("%s: 消息 %q", sql, ce.Message)
		}
	}
}

func TestIntegrationRejectsWrites(t *testing.T) {
	f := newFixture(t, 0)
	bi := "app_" + f.app + "_bi"
	for _, sql := range []string{
		"INSERT INTO " + bi + ".customer (id, name) VALUES (gen_random_uuid(), 'x')",
		"UPDATE " + bi + ".customer SET name = 'x'",
		"DELETE FROM " + bi + ".customer",
		"CREATE TEMP TABLE t (x int)",
		"CREATE TABLE " + bi + ".t (x int)",
	} {
		_, err := f.query(t, Query{SQL: sql})
		wantCode(t, err, contract.CodeForbidden)
	}
	res, err := f.query(t, Query{SQL: "SELECT name FROM " + bi + ".customer"})
	if err != nil || res.Rows[0][0] != "华东客户" {
		t.Fatalf("数据不应被修改：%v %v", res, err)
	}
}

func TestIntegrationTimeout(t *testing.T) {
	f := newFixture(t, 300*time.Millisecond)
	start := time.Now()
	_, err := f.query(t, Query{SQL: "SELECT pg_sleep(5)"})
	ce := wantCode(t, err, contract.CodeInvalidInput)
	if !strings.Contains(ce.Message, "超过") {
		t.Errorf("超时消息 %q", ce.Message)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("语句超时未生效：耗时 %s", d)
	}
	// 语句内修改 statement_timeout 不影响本条语句。
	_, err = f.query(t, Query{SQL: "SELECT set_config('statement_timeout', '0', true), pg_sleep(5)"})
	wantCode(t, err, contract.CodeInvalidInput)
	if d := time.Since(start); d > 4*time.Second {
		t.Fatalf("语句超时被绕过：耗时 %s", d)
	}
}

func TestIntegrationStatementRules(t *testing.T) {
	f := newFixture(t, 0)
	_, err := f.query(t, Query{SQL: "SELECT 1; SELECT 2"})
	wantCode(t, err, contract.CodeInvalidInput)
	_, err = f.query(t, Query{SQL: "SELEC 1"})
	wantCode(t, err, contract.CodeInvalidInput)
	_, err = f.query(t, Query{SQL: "SELECT 1/0"})
	wantCode(t, err, contract.CodeInvalidInput)
}

func TestIntegrationLimit(t *testing.T) {
	f := newFixture(t, 0)
	res, err := f.query(t, Query{SQL: "SELECT g FROM generate_series(1, 100000) g", Limit: 3})
	if err != nil {
		t.Fatal(err)
	}
	if res.RowCount != 3 || len(res.Rows) != 3 || !res.Truncated || res.Rows[2][0] != int64(3) {
		t.Fatalf("截断不对：%+v", res)
	}
	res, err = f.query(t, Query{SQL: "SELECT g FROM generate_series(1, 3) g", Limit: 3})
	if err != nil || res.Truncated || res.RowCount != 3 {
		t.Fatalf("恰好 limit 行时不应截断：%+v %v", res, err)
	}
	res, err = f.query(t, Query{SQL: "SELECT g FROM generate_series(1, 150) g"})
	if err != nil || res.RowCount != DefaultLimit || !res.Truncated {
		t.Fatalf("默认 limit 应为 %d：%+v %v", DefaultLimit, res.RowCount, err)
	}
}

func TestIntegrationParamsViaHandler(t *testing.T) {
	f := newFixture(t, 0)
	args := `{"sql":"SELECT $1::int + 1 AS a, $2::text AS b, $3::date AS c, $4::boolean AS d, $5::numeric AS e, $6::text AS f","params":[1,"x","2026-01-02",true,1.5,null]}`
	res, err := f.svc.Spec(f.app).Handler(context.Background(), &contract.Call{Args: json.RawMessage(args)})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res.Value.(*Result).Rows)
	if string(b) != `[[2,"x","2026-01-02",true,"1.5",null]]` {
		t.Fatalf("结果 %s", b)
	}
}

func TestIntegrationReprovisionsOnPasswordDrift(t *testing.T) {
	f := newFixture(t, 0)
	if _, err := f.query(t, Query{SQL: "SELECT 1"}); err != nil {
		t.Fatal(err)
	}
	if err := store.EnsureSQLLogin(context.Background(), f.env.Migrator, f.app, "another-password"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.query(t, Query{SQL: "SELECT 1"}); err != nil {
		t.Fatalf("密码不符时应重设后重试成功：%v", err)
	}
	if f.provision.Load() != 2 {
		t.Fatalf("应重设密码一次，Provision 共 %d 次", f.provision.Load())
	}
}

func TestIntegrationExamples(t *testing.T) {
	f := newFixture(t, 0)
	sp := f.svc.Spec(f.app)
	in, out := compile(t, "in", sp.Input), compile(t, "out", sp.Output)
	p := &contract.Principal{UserID: uuid.New(), Channel: contract.ChannelUI}
	for _, ex := range sp.Examples {
		if err := validate(in, string(ex.Input)); err != nil {
			t.Fatalf("%s: %v", ex.Title, err)
		}
		res, err := sp.Handler(context.Background(), &contract.Call{CapabilityID: sp.ID, Principal: p, Args: ex.Input})
		if err != nil {
			t.Fatalf("%s: %v", ex.Title, err)
		}
		b, _ := json.Marshal(res.Value)
		if err := validate(out, string(b)); err != nil {
			t.Fatalf("%s 输出不符合 outputSchema: %v（%s）", ex.Title, err, b)
		}
		if ex.Title == "列出可查询的视图" && !strings.Contains(string(b), `"customer"`) {
			t.Fatalf("应列出 customer 视图：%s", b)
		}
	}
}
