package data

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/expr/sqlgen"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
)

var (
	adminUser = uuid.MustParse("01900000-0000-7000-8000-0000000000a1")
	salesA    = uuid.MustParse("01900000-0000-7000-8000-0000000000b1")
	salesB    = uuid.MustParse("01900000-0000-7000-8000-0000000000b2")
	// bizAdmin 是业务管理员（rol_biz_admin，第 8.3.1 节）：全部行只读，没有业务角色
	bizAdmin = uuid.MustParse("01900000-0000-7000-8000-0000000000c1")
)

func principal(u uuid.UUID) *contract.Principal {
	return &contract.Principal{UserID: u, ClientID: contract.ClientWebConsole, Channel: contract.ChannelUI}
}

// fakeDecider：adminUser 为应用 admin；其他用户为 rol_sales —— 读写本人负责的记录，读条目 deny secret。
type fakeDecider struct {
	// writeDeny 是写条目的 fields.deny；readOnly 是 fields.readOnly。
	writeDeny, readOnly []string
	// readDeny 是读条目额外的 fields.deny。
	readDeny []string
	// noExtra 中的动作不授予（流转、share 等默认授予本人负责的记录）。
	noExtra map[string]bool
	// noRead 中的用户对任何对象都没有读条目。
	noRead map[string]bool
}

func (fakeDecider) Subject(_ context.Context, _ string, p *contract.Principal) (*model.Subject, error) {
	s := &model.Subject{UserID: p.UserID.String(), DeptIDs: []string{}}
	switch {
	case p.UserID == adminUser || p.UserID == contract.SystemUserID:
		s.Admin, s.RoleIDs, s.RoleNames = true, []string{"rol_admin"}, []string{"admin"}
	case p.UserID == bizAdmin:
		s.BizAdmin, s.RoleIDs, s.RoleNames = true, []string{"rol_biz_admin"}, []string{"biz_admin"}
	default:
		s.RoleIDs, s.RoleNames = []string{"rol_sales"}, []string{"sales"}
	}
	return s, nil
}

func (d fakeDecider) Entries(_ context.Context, _ string, s *model.Subject, object, action, alias string) ([]model.Entry, error) {
	if s.Admin {
		return []model.Entry{{Rows: sqlgen.Fragment{SQL: "true"}}}, nil
	}
	if s.BizAdmin { // 与 authz 编译的内置条目一致：read / export / history / print，rows: all
		switch action {
		case "read", "export", "history", "print":
			return []model.Entry{{Rows: sqlgen.Fragment{SQL: "true"}}}, nil
		}
		return nil, nil
	}
	if d.noRead[s.UserID] {
		return nil, nil
	}
	own := sqlgen.Fragment{SQL: alias + `."owner_id" = $1::uuid`, Args: []any{s.UserID}}
	switch action {
	case "read":
		return []model.Entry{{Rows: own, Deny: append([]string{"secret"}, d.readDeny...)}}, nil
	case "create", "update", "delete", "restore", "assign":
		if object == "customer" && action != "create" {
			return nil, nil
		}
		return []model.Entry{{Rows: own, Deny: append([]string{"secret"}, d.writeDeny...), ReadOnly: d.readOnly}}, nil
	}
	if object == "customer" || d.noExtra[action] {
		return nil, nil
	}
	// 流转、share、history、export 等：本人负责的记录
	return []model.Entry{{Rows: own, Deny: []string{"secret"}}}, nil
}

// FileUploadAllowed：与 create / update 条目一致（customer 只能 create）。
func (d fakeDecider) FileUploadAllowed(_ context.Context, _ string, s *model.Subject, object, field string) (bool, error) {
	return s.Admin || (field != "secret" && !slices.Contains(d.writeDeny, field)), nil
}

type testEnv struct {
	env *storetest.Env
	key string
	app *model.App
	svc *Service
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	if testing.Short() {
		t.Skip("集成测试")
	}
	env := storetest.New(t)
	key := env.NewApp(t)
	app := testModel(key)
	setupSchema(t, env, key)
	signer, err := crypto.NewSigner([]byte(strings.Repeat("k", 32)))
	if err != nil {
		t.Fatal(err)
	}
	svc := New(Deps{DB: env.Runtime, Decider: fakeDecider{}, Signer: signer})
	svc.d.Snapshot = func(_ context.Context, k string) (*model.App, error) {
		if k != key {
			return nil, contract.Errorf(contract.CodeNotFound, "应用 %s 不存在", k)
		}
		return app, nil
	}
	return &testEnv{env: env, key: key, app: app, svc: svc}
}

func (e *testEnv) owner(t *testing.T, sqls ...string) {
	t.Helper()
	err := store.MigratorTx(context.Background(), e.env.Migrator, store.MigratorTxOptions{Role: "zeokeel_app_" + e.key + "_owner"},
		func(ctx context.Context, tx pgx.Tx) error {
			for _, s := range sqls {
				if _, err := tx.Exec(ctx, s); err != nil {
					return fmt.Errorf("%s: %w", s, err)
				}
			}
			return nil
		})
	if err != nil {
		t.Fatal(err)
	}
}

// migrator 以 zeokeel_app_<key>_migrator（BYPASSRLS）执行 SQL，用于预置数据与检查结果。
func (e *testEnv) migrator(t *testing.T, fn func(ctx context.Context, tx pgx.Tx) error) {
	t.Helper()
	if err := store.MigratorTx(context.Background(), e.env.Migrator, store.MigratorTxOptions{Role: "zeokeel_app_" + e.key + "_migrator"}, fn); err != nil {
		t.Fatal(err)
	}
}

func sysColumns() string {
	return `id uuid PRIMARY KEY DEFAULT uuidv7(), created_at timestamptz NOT NULL, created_by uuid NOT NULL,
 updated_at timestamptz NOT NULL, updated_by uuid NOT NULL, owner_id uuid, row_version bigint NOT NULL DEFAULT 1,
 deleted_at timestamptz, deleted_by uuid, _calc_rev int NOT NULL DEFAULT 0`
}

// setupSchema 按第 6.17、4.6、7.9、7.10、10.7、11.2 节建测试需要的系统表，按第 4.7、8.10 节建业务表与 RLS 策略。
func setupSchema(t *testing.T, env *storetest.Env, key string) {
	t.Helper()
	e := &testEnv{env: env, key: key}
	app, sys, rw := "app_"+key, "app_"+key+"_sys", "zeokeel_app_"+key+"_rw"
	policy := func(table string) string {
		return fmt.Sprintf(`ALTER TABLE %[1]s.%[2]s ENABLE ROW LEVEL SECURITY;
ALTER TABLE %[1]s.%[2]s FORCE ROW LEVEL SECURITY;
CREATE POLICY rls_%[2]s ON %[1]s.%[2]s AS PERMISSIVE FOR ALL TO %[3]s USING (
  'rol_admin' = ANY (coalesce(nullif(current_setting('zeokeel.role_ids', true), ''), '{}')::text[])
  OR ('rol_sales' = ANY (coalesce(nullif(current_setting('zeokeel.role_ids', true), ''), '{}')::text[]) AND owner_id = %[4]s)
  OR EXISTS (SELECT 1 FROM %[5]s.record_share s WHERE s.record_id = %[2]s.id AND s.subject_type = 'user' AND s.subject_id = %[4]s)
  OR (updated_by = %[4]s AND updated_at = transaction_timestamp())
) WITH CHECK (true)`, app, table, rw, sqlgen.SessionUserID, sys)
	}
	e.owner(t,
		`CREATE TABLE `+sys+`.current_state (singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton), snapshot_no bigint NOT NULL, published_version_no int, open_migration_id text, fencing_token bigint NOT NULL DEFAULT 0, updated_at timestamptz NOT NULL)`,
		`INSERT INTO `+sys+`.current_state (snapshot_no, updated_at) VALUES (1, now())`,
		`CREATE TABLE `+sys+`.record_share (object_id text NOT NULL, record_id uuid NOT NULL, subject_type text NOT NULL, subject_id uuid NOT NULL, level text NOT NULL, shared_by uuid NOT NULL, expires_at timestamptz, created_at timestamptz NOT NULL, PRIMARY KEY (object_id, record_id, subject_type, subject_id))`,
		`CREATE TABLE `+sys+`.idempotency (principal_id uuid NOT NULL, client_id text NOT NULL, capability_id text NOT NULL, key text NOT NULL, args_hash text NOT NULL, status text NOT NULL, confirmation_id uuid, result jsonb, created_at timestamptz NOT NULL, PRIMARY KEY (principal_id, client_id, capability_id, key))`,
		`CREATE TABLE `+sys+`.audit (id uuid NOT NULL, at timestamptz NOT NULL, user_id uuid, client_id text, channel text, capability_id text NOT NULL, outcome text NOT NULL, args jsonb, result_summary jsonb, trace_id text, duration_ms int, object_id text, record_ids uuid[], field_reads text[], PRIMARY KEY (id, at)) PARTITION BY RANGE (at)`,
		`CREATE TABLE `+sys+`.audit_default PARTITION OF `+sys+`.audit DEFAULT`,
		`CREATE TABLE `+sys+`.record_history (id uuid NOT NULL, object_id text NOT NULL, record_id uuid NOT NULL, at timestamptz NOT NULL, actor_id uuid NOT NULL, client_id text, action text NOT NULL, transition text, changes jsonb NOT NULL, trace_id text, PRIMARY KEY (id, at)) PARTITION BY RANGE (at)`,
		`CREATE TABLE `+sys+`.record_history_default PARTITION OF `+sys+`.record_history DEFAULT`,
		`CREATE TABLE `+sys+`.counter (field_id text NOT NULL, scope_key text NOT NULL, next_value bigint NOT NULL, PRIMARY KEY (field_id, scope_key))`,
		`CREATE TABLE `+sys+`.outbox (id uuid PRIMARY KEY, event jsonb NOT NULL, created_at timestamptz NOT NULL, dispatched_at timestamptz)`,
		`CREATE TABLE `+sys+`.files (id uuid PRIMARY KEY, sha256 text NOT NULL, size bigint NOT NULL, mime text NOT NULL, name text NOT NULL, object_id text NOT NULL, field_id text NOT NULL, backend text NOT NULL, status text NOT NULL, text_status text, extracted_text text, uploaded_by uuid NOT NULL, created_at timestamptz NOT NULL, orphan_since timestamptz)`,
		`CREATE TABLE `+sys+`.file_link (file_id uuid NOT NULL REFERENCES `+sys+`.files(id), object_id text NOT NULL, record_id uuid NOT NULL, field_id text NOT NULL, PRIMARY KEY (file_id, object_id, record_id, field_id))`,
		`CREATE TABLE `+sys+`.comment (id uuid PRIMARY KEY, object_id text NOT NULL, record_id uuid NOT NULL, parent_id uuid REFERENCES `+sys+`.comment (id), author_id uuid NOT NULL, body text NOT NULL, mentions uuid[] NOT NULL DEFAULT '{}', created_at timestamptz NOT NULL, edited_at timestamptz, deleted_at timestamptz, deleted_by uuid, CHECK (char_length(body) <= 10000))`,
		`GRANT SELECT ON `+sys+`.current_state TO `+rw,
		`GRANT SELECT, INSERT, UPDATE, DELETE ON `+sys+`.record_share, `+sys+`.idempotency, `+sys+`.counter, `+sys+`.outbox, `+sys+`.files, `+sys+`.file_link, `+sys+`.comment TO `+rw,
		`GRANT SELECT, INSERT ON `+sys+`.audit, `+sys+`.record_history TO `+rw,
		strings.Join(appChainDDL(t, key), ";\n"),
		`CREATE TABLE `+app+`.customer (`+sysColumns()+`, name text NOT NULL, level text)`,
		`CREATE TABLE `+app+`.opportunity (`+sysColumns()+`, name text NOT NULL, stage text DEFAULT 'quoting', total numeric(18,2),
		  customer uuid REFERENCES `+app+`.customer (id) ON DELETE RESTRICT, close_date date, note text, secret text, score bigint, code text, double numeric(18,2))`,
		`CREATE UNIQUE INDEX ux_opp_code ON `+app+`.opportunity (code) WHERE deleted_at IS NULL`,
		`CREATE INDEX ix_opp_close ON `+app+`.opportunity (close_date)`,
		`ALTER TABLE `+app+`.customer ADD COLUMN deal_total numeric(18,2) DEFAULT 0`,
		`CREATE TABLE `+app+`.deal (`+sysColumns()+`, name text NOT NULL, stage text, amount numeric(18,2), reason text,
		  customer uuid REFERENCES `+app+`.customer (id) ON DELETE RESTRICT, contract_file uuid REFERENCES `+sys+`.files (id) ON DELETE RESTRICT,
		  lines_total numeric(18,2) DEFAULT 0, lines_count bigint DEFAULT 0, grand numeric(18,2), plain text)`,
		`CREATE TABLE `+app+`.deal_line (`+sysColumns()+`, label text, deal uuid REFERENCES `+app+`.deal (id) ON DELETE RESTRICT, subtotal numeric(18,2))`,
		`CREATE TABLE `+app+`.m2m_deal_contacts (source_id uuid NOT NULL REFERENCES `+app+`.deal (id) ON DELETE RESTRICT,
		  target_id uuid NOT NULL REFERENCES `+app+`.customer (id) ON DELETE RESTRICT, PRIMARY KEY (source_id, target_id))`,
		policy("customer"),
		policy("opportunity"),
		policy("deal"),
		policy("deal_line"),
	)
	// 汇总函数（第 7.7 节）：属主 migrator，SECURITY DEFINER，只有 rw 可执行。
	rollup := func(name, body string) string {
		return `CREATE FUNCTION ` + sys + `.` + name + `(p uuid) RETURNS void LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $f$ ` +
			body + ` $f$; REVOKE ALL ON FUNCTION ` + sys + `.` + name + `(uuid) FROM PUBLIC; GRANT EXECUTE ON FUNCTION ` + sys + `.` + name + `(uuid) TO ` + rw
	}
	e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
		for _, q := range []string{
			rollup("rollup_deal_lines_total", `UPDATE `+app+`.deal SET lines_total = (SELECT coalesce(sum(subtotal), 0) FROM `+app+`.deal_line WHERE deal = p AND deleted_at IS NULL) WHERE id = p;`),
			rollup("rollup_deal_lines_count", `UPDATE `+app+`.deal SET lines_count = (SELECT count(*) FROM `+app+`.deal_line WHERE deal = p AND deleted_at IS NULL) WHERE id = p;`),
			rollup("rollup_customer_deal_total", `UPDATE `+app+`.customer SET deal_total = (SELECT coalesce(sum(lines_total), 0) FROM `+app+`.deal WHERE customer = p AND deleted_at IS NULL) WHERE id = p;`),
		} {
			if _, err := tx.Exec(ctx, q); err != nil {
				return fmt.Errorf("%s: %w", q, err)
			}
		}
		return nil
	})
}

type rec map[string]any

// seed 以 migrator 直接插入一条记录（绕过管道），返回 ID。
func (e *testEnv) seed(t *testing.T, table string, owner uuid.UUID, vals rec) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	if v, ok := vals["id"]; ok {
		id = v.(uuid.UUID)
		delete(vals, "id")
	}
	cols := []string{"id", "created_at", "created_by", "updated_at", "updated_by", "owner_id"}
	now := time.Now()
	args := []any{id, now, owner, now, owner, owner}
	for k, v := range vals {
		cols = append(cols, pgx.Identifier{k}.Sanitize())
		args = append(args, v)
	}
	ph := make([]string, len(args))
	for i := range ph {
		ph[i] = fmt.Sprintf("$%d", i+1)
	}
	e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "INSERT INTO "+pgx.Identifier{"app_" + e.key, table}.Sanitize()+" ("+strings.Join(cols, ", ")+") VALUES ("+strings.Join(ph, ", ")+")", args...)
		return err
	})
	return id
}

func (e *testEnv) spec(t *testing.T, verb string) contract.CapabilitySpec {
	t.Helper()
	return e.specOf(t, "opportunity", verb)
}

func (e *testEnv) specOf(t *testing.T, object, verb string) contract.CapabilitySpec {
	t.Helper()
	specs, err := e.svc.ObjectCapabilities(e.app, e.app.Object(object))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range specs {
		if s.ID == e.key+"."+object+"."+verb {
			return s
		}
	}
	t.Fatalf("能力 %s.%s 不存在", object, verb)
	return contract.CapabilitySpec{}
}

// invoke 模拟调用管道中与 handler 相关的部分：输入校验、handler、输出校验。
func (e *testEnv) invoke(t *testing.T, u uuid.UUID, object, verb string, args string) (map[string]any, error) {
	t.Helper()
	return e.invokeCtx(context.Background(), t, u, object, verb, args)
}

// invokeCtx 同 invoke，使用给定的 ctx（例如带流程链深度）。
func (e *testEnv) invokeCtx(ctx context.Context, t *testing.T, u uuid.UUID, object, verb string, args string) (map[string]any, error) {
	t.Helper()
	s := e.specOf(t, object, verb)
	in, err := compileSchema(s.ID+"/in", s.Input)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateJSON(in, []byte(args)); err != nil {
		return nil, contract.Wrap(contract.CodeInvalidInput, err, "输入不符合 inputSchema: "+err.Error())
	}
	c := normalizedCall(principal(u), s.ID, []byte(args))
	res, err := s.Handler(ctx, c)
	if err != nil {
		return nil, err
	}
	b, _ := jsonMarshal(res.Value)
	if !res.Replayed {
		out, err := compileSchema(s.ID+"/out", s.Output)
		if err != nil {
			t.Fatal(err)
		}
		if err := validateJSON(out, b); err != nil {
			t.Fatalf("%s 输出不符合 outputSchema: %v（%s）", s.ID, err, b)
		}
	}
	var m map[string]any
	if err := jsonUnmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m, nil
}

func (e *testEnv) mustInvoke(t *testing.T, u uuid.UUID, object, verb, args string) map[string]any {
	t.Helper()
	m, err := e.invoke(t, u, object, verb, args)
	if err != nil {
		t.Fatalf("%s.%s %s: %v", object, verb, args, err)
	}
	return m
}

func codeOf(err error) contract.Code {
	if err == nil {
		return ""
	}
	return contract.AsError(err).Code
}

// appChainDDL 是应用审计哈希链的 DDL（第 10.8.1 节；正式环境由 sysdb 执行）。
func appChainDDL(t *testing.T, key string) []string {
	t.Helper()
	c, err := store.AppAuditChain(key)
	if err != nil {
		t.Fatal(err)
	}
	return c.DDL()
}
