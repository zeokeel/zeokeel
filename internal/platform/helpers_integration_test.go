package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
)

var seq atomic.Int64

// uniq 返回进程内唯一的后缀（共用部署中避免唯一约束冲突）。
func uniq(prefix string) string { return fmt.Sprintf("%s%d", prefix, seq.Add(1)) }

type testEnv struct {
	env   *storetest.Env
	svc   *Service
	admin *contract.Principal
}

func newTestEnv(t *testing.T, opts ...func(*Deps)) *testEnv {
	t.Helper()
	env := storetest.New(t)
	d := Deps{DB: env.Runtime, Roles: sqlAppRoles{env.Runtime}, Revoker: &testRevoker{}}
	for _, o := range opts {
		o(&d)
	}
	svc, err := New(d)
	if err != nil {
		t.Fatal(err)
	}
	// 默认注入 fake 运行时引擎，便于契约示例与 runtime.* 能力测试；真实 sandbox 测试可自行覆盖。
	svc.SetRuntimeEngine(newRuntimeFakeEngine())
	// 助理免确认（ADR-500）在测试环境默认关闭：既有用例覆盖确认路径，免确认用例自行打开。
	svc.autoApproveDefaultOff.Store(true)
	return &testEnv{env: env, svc: svc, admin: &contract.Principal{
		UserID: uuid.MustParse(env.AdminUserID), ClientID: contract.ClientWebConsole, Channel: contract.ChannelUI, AuthTime: time.Now(),
	}}
}

// platformTx 以 zeokeel_platform_rw 执行 fn（测试准备与断言）。
func (e *testEnv) platformTx(t *testing.T, fn func(ctx context.Context, tx pgx.Tx) error) {
	t.Helper()
	err := store.InTx(context.Background(), e.env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, fn)
	if err != nil {
		t.Fatal(err)
	}
}

func (e *testEnv) count(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error { return tx.QueryRow(ctx, sql, args...).Scan(&n) })
	return n
}

// seedUser 直接插入一个 active 用户（不经能力），返回 ID。
func (e *testEnv) seedUser(t *testing.T, username string) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.users (id, username, display_name, status, created_at, updated_at)
VALUES ($1, $2, $2, 'active', now(), now())`, id, username)
		return err
	})
	return id
}

func principal(id uuid.UUID) *contract.Principal {
	return &contract.Principal{UserID: id, ClientID: contract.ClientWebConsole, Channel: contract.ChannelUI, AuthTime: time.Now()}
}

// call 构造一次已归一化的调用（契约测试与 handler 测试使用）。
func call(p *contract.Principal, id string, args any, key string) *contract.Call {
	b, _ := json.Marshal(args)
	if args == nil {
		b = []byte(`{}`)
	}
	return &contract.Call{CapabilityID: id, Principal: p, Args: b, IdempotencyKey: key, ArgsHash: hashOf(b), RequestID: uuid.NewString()}
}

func asErr(t *testing.T, err error) *contract.Error {
	t.Helper()
	if err == nil {
		t.Fatal("应返回错误")
	}
	ce, ok := err.(*contract.Error)
	if !ok {
		t.Fatalf("错误不是 *contract.Error: %T %v", err, err)
	}
	return ce
}

func wantCode(t *testing.T, err error, code contract.Code) {
	t.Helper()
	if ce := asErr(t, err); ce.Code != code {
		t.Fatalf("错误码 = %s（%s），want %s", ce.Code, ce.Message, code)
	}
}

func mustJSON(t *testing.T, v any) map[string]any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// newAppWithSysTables 创建测试应用，并按第 8.3、10.7 节建 role_binding 与 idempotency 系统表（正式环境由迁移引擎创建）。
func (e *testEnv) newAppWithSysTables(t *testing.T) string {
	t.Helper()
	key := e.env.NewApp(t)
	e.addSysTables(t, key)
	return key
}

// createNamedApp 以指定 key 创建 active 应用（与 storetest.NewApp 相同的步骤）并建系统表。
func (e *testEnv) createNamedApp(t *testing.T, key string) {
	t.Helper()
	ctx := context.Background()
	for _, step := range []func() error{
		func() error { return store.CreateAppRoles(ctx, e.env.Migrator, key) },
		func() error { return store.CreateAppSchemas(ctx, e.env.Migrator, key) },
		func() error { return store.GrantAppPrivileges(ctx, e.env.Migrator, key) },
	} {
		if err := step(); err != nil {
			t.Fatalf("创建应用 %s: %v", key, err)
		}
	}
	e.exec(t, `INSERT INTO platform.app (id, key, name, status, created_by, created_at, launched_at) VALUES ($1, $2, $2, 'active', $3, now(), now())`,
		uuid.Must(uuid.NewV7()), key, contract.SystemUserID)
	e.addSysTables(t, key)
}

// ensureNamedApp 保证共享部署中存在可用的指定 key 应用（角色、schema、授权、系统表与 platform.app 行）。
// 只插入 platform.app 行而不建角色会让后续以该应用角色执行的测试失败（role zeokeel_app_<key>_rw does not exist），
// 因此需要固定 key 的测试一律经此函数准备应用：已有角色时只补 platform.app 行。
func (e *testEnv) ensureNamedApp(t *testing.T, key string) {
	t.Helper()
	names, err := store.AppNamesFor(key)
	if err != nil {
		t.Fatal(err)
	}
	if e.count(t, `SELECT count(*) FROM pg_roles WHERE rolname = $1`, names.RWRole) == 0 {
		ctx := context.Background()
		for _, step := range []func() error{
			func() error { return store.CreateAppRoles(ctx, e.env.Migrator, key) },
			func() error { return store.CreateAppSchemas(ctx, e.env.Migrator, key) },
			func() error { return store.GrantAppPrivileges(ctx, e.env.Migrator, key) },
		} {
			if err := step(); err != nil {
				t.Fatalf("创建应用 %s: %v", key, err)
			}
		}
		e.addSysTables(t, key)
	}
	e.exec(t, `INSERT INTO platform.app (id, key, name, status, created_by, created_at, launched_at) VALUES ($1, $2, $2, 'active', $3, now(), now())
ON CONFLICT (key) DO NOTHING`, uuid.Must(uuid.NewV7()), key, contract.SystemUserID)
}

func (e *testEnv) addSysTables(t *testing.T, key string) {
	t.Helper()
	names, err := store.AppNamesFor(key)
	if err != nil {
		t.Fatal(err)
	}
	sys := pgx.Identifier{names.SysSchema}.Sanitize()
	rw := pgx.Identifier{names.RWRole}.Sanitize()
	err = store.MigratorTx(context.Background(), e.env.Migrator, store.MigratorTxOptions{Role: names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		for _, s := range []string{
			`CREATE TABLE ` + sys + `.role_binding (
  role_id text NOT NULL, subject_type text NOT NULL, subject_id uuid NOT NULL,
  include_sub_departments boolean NOT NULL DEFAULT false,
  created_by uuid NOT NULL, created_at timestamptz NOT NULL,
  PRIMARY KEY (role_id, subject_type, subject_id))`,
			`GRANT SELECT, INSERT, UPDATE, DELETE ON ` + sys + `.role_binding TO ` + rw,
			`CREATE TABLE ` + sys + `.idempotency (
  principal_id uuid NOT NULL, client_id text NOT NULL, capability_id text NOT NULL, key text NOT NULL,
  args_hash text NOT NULL, status text NOT NULL, confirmation_id uuid, result jsonb, created_at timestamptz NOT NULL,
  PRIMARY KEY (principal_id, client_id, capability_id, key))`,
			`GRANT SELECT, INSERT, UPDATE, DELETE ON ` + sys + `.idempotency TO ` + rw,
			`CREATE TABLE ` + sys + `.audit (
  id uuid NOT NULL, at timestamptz NOT NULL, user_id uuid, client_id text, channel text, capability_id text NOT NULL,
  outcome text NOT NULL, args jsonb, result_summary jsonb, trace_id text, duration_ms int,
  object_id text, record_ids uuid[], field_reads text[], PRIMARY KEY (id, at))`,
			`GRANT SELECT, INSERT ON ` + sys + `.audit TO ` + rw,
			strings.Join(appChainDDL(t, key), ";\n"),
			`CREATE TABLE ` + sys + `.saved_view (
  id uuid PRIMARY KEY, user_id uuid NOT NULL, object_id text NOT NULL, base_view_id text,
  name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 64), spec jsonb NOT NULL,
  is_default boolean NOT NULL DEFAULT false, created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (user_id, object_id, name))`,
			`CREATE UNIQUE INDEX ux_saved_view_default ON ` + sys + `.saved_view (user_id, object_id) WHERE is_default`,
			`ALTER TABLE ` + sys + `.saved_view ENABLE ROW LEVEL SECURITY`,
			`ALTER TABLE ` + sys + `.saved_view FORCE ROW LEVEL SECURITY`,
			`CREATE POLICY p_saved_view_own ON ` + sys + `.saved_view FOR ALL TO ` + rw + `
  USING (user_id = nullif(current_setting('zeokeel.user_id', true), '')::uuid)
  WITH CHECK (user_id = nullif(current_setting('zeokeel.user_id', true), '')::uuid)`,
			`GRANT SELECT, INSERT, UPDATE, DELETE ON ` + sys + `.saved_view TO ` + rw,
		} {
			if _, err := tx.Exec(ctx, s); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// bindAppRole 在应用 role_binding 中写入一条绑定（以 zeokeel_app_<key>_rw）。
func (e *testEnv) bindAppRole(t *testing.T, app, role, subjectType string, subject uuid.UUID, includeSub bool) {
	t.Helper()
	names, _ := store.AppNamesFor(app)
	err := store.InTx(context.Background(), e.env.Runtime, store.TxOptions{Role: names.RWRole, Session: store.SystemSession("t")},
		func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO `+pgx.Identifier{names.SysSchema}.Sanitize()+`.role_binding
(role_id, subject_type, subject_id, include_sub_departments, created_by, created_at) VALUES ($1, $2, $3, $4, $5, now())`,
				role, subjectType, subject, includeSub, contract.SystemUserID)
			return err
		})
	if err != nil {
		t.Fatal(err)
	}
}

// execApp 以 zeokeel_app_<key>_rw 执行语句（系统上下文）。
func (e *testEnv) execApp(t *testing.T, app, sql string, args ...any) {
	t.Helper()
	names, _ := store.AppNamesFor(app)
	err := store.InTx(context.Background(), e.env.Runtime, store.TxOptions{Role: names.RWRole, Session: store.SystemSession("t")},
		func(ctx context.Context, tx pgx.Tx) error { _, err := tx.Exec(ctx, sql, args...); return err })
	if err != nil {
		t.Fatal(err)
	}
}

type pgxTx = pgx.Tx

func scanTimes(ctx context.Context, tx pgx.Tx, sql string, arg any, out *[]time.Time) error {
	rows, err := tx.Query(ctx, sql, arg)
	if err != nil {
		return err
	}
	*out, err = pgx.CollectRows(rows, pgx.RowTo[time.Time])
	return err
}

// sqlAppRoles 是测试用的 AppRoles：按第 8.3 节读取应用 role_binding（直接 ∪ 用户组 ∪ 部门，部门可含下级）。
// 生产环境由 cmd/zeokeel 以 authz.Subjects 适配实现（platform 与 authz 同层，不能 import）。
type sqlAppRoles struct{ db store.Beginner }

func (r sqlAppRoles) AppRoleIDs(ctx context.Context, app string, user uuid.UUID) ([]string, error) {
	names, err := store.AppNamesFor(app)
	if err != nil {
		return nil, err
	}
	var roles []string
	err = store.InTx(ctx, r.db, store.TxOptions{Role: names.RWRole, ReadOnly: true,
		Session: store.Session{UserID: user.String(), RoleIDs: []string{}, DeptIDs: []string{}}},
		func(ctx context.Context, tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT DISTINCT rb.role_id FROM `+pgx.Identifier{names.SysSchema}.Sanitize()+`.role_binding rb
WHERE (rb.subject_type = 'user' AND rb.subject_id = $1)
   OR (rb.subject_type = 'group' AND rb.subject_id IN (SELECT group_id FROM platform.group_member WHERE user_id = $1))
   OR (rb.subject_type = 'department' AND rb.subject_id IN (SELECT dept_id FROM platform.user_department WHERE user_id = $1))
   OR (rb.subject_type = 'department' AND rb.include_sub_departments AND rb.subject_id IN (
         SELECT dc.ancestor_id FROM platform.user_department ud JOIN platform.department_closure dc ON dc.descendant_id = ud.dept_id
          WHERE ud.user_id = $1))
ORDER BY 1`, user)
			if err != nil {
				return err
			}
			roles, err = pgx.CollectRows(rows, pgx.RowTo[string])
			return err
		})
	return roles, err
}

// eventListener 在独立连接上 LISTEN zeokeel_events，用于断言 NOTIFY（随提交送达）。
type eventListener struct {
	conn *pgx.Conn
}

func (e *testEnv) listen(t *testing.T) *eventListener {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), e.env.RuntimeDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	if _, err := conn.Exec(context.Background(), "LISTEN "+store.ChannelEvents); err != nil {
		t.Fatal(err)
	}
	return &eventListener{conn: conn}
}

// drain 读取到目前为止收到的全部事件（最多等待 300ms 无新消息）。
func (l *eventListener) drain(t *testing.T) []store.Event {
	t.Helper()
	var out []store.Event
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		n, err := l.conn.WaitForNotification(ctx)
		cancel()
		if err != nil {
			return out
		}
		ev, err := store.DecodeEvent(n.Payload)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, ev)
	}
}

func eventsOf(evs []store.Event, typ store.EventType) []store.Event {
	var out []store.Event
	for _, e := range evs {
		if e.Type == typ {
			out = append(out, e)
		}
	}
	return out
}

// countApp 以 zeokeel_app_<key>_rw 计数；sql 中的 %s 替换为应用系统 schema。
func (e *testEnv) countApp(t *testing.T, app, sql string, args ...any) int {
	t.Helper()
	names, _ := store.AppNamesFor(app)
	var n int
	err := store.InTx(context.Background(), e.env.Runtime, store.TxOptions{Role: names.RWRole, Session: store.SystemSession("t")},
		func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, fmt.Sprintf(sql, pgx.Identifier{names.SysSchema}.Sanitize()), args...).Scan(&n)
		})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// testRevoker 是测试用的 AuthRevoker：执行与 oauth / auth 等价的语句并记录调用（生产由 cmd/zeokeel 适配
// oauth.RevokeUserGrants / RevokeConsent / RevokeClient 与 auth.RevokeUserSessions）。
type testRevoker struct {
	mu    sync.Mutex
	calls []string
}

func (r *testRevoker) record(s string) {
	r.mu.Lock()
	r.calls = append(r.calls, s)
	r.mu.Unlock()
}

func (r *testRevoker) has(s string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Contains(r.calls, s)
}

func (r *testRevoker) RevokeUserSessions(ctx context.Context, db store.DBTX, userID string) error {
	r.record("sessions:" + userID)
	_, err := db.Exec(ctx, `DELETE FROM platform.web_session WHERE user_id = $1`, userID)
	return err
}

func (r *testRevoker) RevokeUserGrants(ctx context.Context, db store.DBTX, userID string, now time.Time) error {
	r.record("grants:" + userID)
	_, err := db.Exec(ctx, `UPDATE platform.oauth_grant SET revoked_at = $2 WHERE user_id = $1 AND revoked_at IS NULL`, userID, now)
	return err
}

func (r *testRevoker) RevokeConsent(ctx context.Context, db store.DBTX, userID, clientID, resource string, now time.Time) error {
	r.record("consent:" + userID + ":" + clientID + ":" + resource)
	if _, err := db.Exec(ctx, `UPDATE platform.oauth_consent SET revoked_at = $4 WHERE user_id = $1 AND client_id = $2 AND resource = $3 AND revoked_at IS NULL`,
		userID, clientID, resource, now); err != nil {
		return err
	}
	_, err := db.Exec(ctx, `UPDATE platform.oauth_grant SET revoked_at = $4 WHERE user_id = $1 AND client_id = $2 AND resource = $3 AND revoked_at IS NULL`,
		userID, clientID, resource, now)
	return err
}

func (r *testRevoker) RevokeClient(ctx context.Context, db store.DBTX, clientID string, now time.Time) error {
	r.record("client:" + clientID)
	if _, err := db.Exec(ctx, `UPDATE platform.oauth_client SET status = 'revoked' WHERE id = $1`, clientID); err != nil {
		return err
	}
	_, err := db.Exec(ctx, `UPDATE platform.oauth_grant SET revoked_at = $2 WHERE client_id = $1 AND revoked_at IS NULL`, clientID, now)
	return err
}

func mustJSONText(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// execAppAs 以 zeokeel_app_<key>_rw、会话用户 user 执行语句（RLS 按 zeokeel.user_id 生效）。
func (e *testEnv) execAppAs(t *testing.T, app string, user uuid.UUID, sql string, args ...any) {
	t.Helper()
	names, _ := store.AppNamesFor(app)
	err := store.InTx(context.Background(), e.env.Runtime, store.TxOptions{Role: names.RWRole,
		Session: store.Session{UserID: user.String(), RoleIDs: []string{}, DeptIDs: []string{}}},
		func(ctx context.Context, tx pgx.Tx) error { _, err := tx.Exec(ctx, sql, args...); return err })
	if err != nil {
		t.Fatal(err)
	}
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

// isolateSettings 让读写平台单例设置的测试可重复运行（-count>1）：开始时暂存并删除这些设置（视为未设置），
// 结束时恢复原值。
func (e *testEnv) isolateSettings(t *testing.T, keys ...string) {
	t.Helper()
	type row struct {
		key, value string
	}
	var saved []row
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT key, value::text FROM platform.setting WHERE key = ANY($1)`, keys)
		if err != nil {
			return err
		}
		got, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
			var x row
			return x, r.Scan(&x.key, &x.value)
		})
		if err != nil {
			return err
		}
		saved = got
		_, err = tx.Exec(ctx, `DELETE FROM platform.setting WHERE key = ANY($1)`, keys)
		return err
	})
	t.Cleanup(func() {
		e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `DELETE FROM platform.setting WHERE key = ANY($1)`, keys); err != nil {
				return err
			}
			for _, r := range saved {
				if _, err := tx.Exec(ctx, `INSERT INTO platform.setting (key, value, updated_at) VALUES ($1, $2::jsonb, now())`, r.key, r.value); err != nil {
					return err
				}
			}
			return nil
		})
	})
}
