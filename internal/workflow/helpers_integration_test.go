package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

// 迁移引擎的系统表（第 6.17 节）在测试中只建流程引擎用到的最小结构。
const testDSLTables = `
CREATE TABLE {{sys}}.dsl_version (id uuid PRIMARY KEY, version_no int UNIQUE, status text NOT NULL, content jsonb NOT NULL);
CREATE TABLE {{sys}}.current_state (singleton boolean PRIMARY KEY DEFAULT true, published_version_no int);
INSERT INTO {{sys}}.current_state (singleton) VALUES (true);
CREATE TABLE {{sys}}.audit (id uuid NOT NULL, at timestamptz NOT NULL, user_id uuid, client_id text, channel text, capability_id text NOT NULL,
  outcome text NOT NULL, args jsonb, result_summary jsonb, trace_id text, duration_ms int, object_id text, record_ids uuid[], field_reads text[]);
CREATE TABLE {{sys}}.secret (name text PRIMARY KEY, purpose text NOT NULL, ciphertext text NOT NULL, created_by uuid NOT NULL,
  created_at timestamptz NOT NULL, updated_at timestamptz NOT NULL);
GRANT SELECT, INSERT, UPDATE, DELETE ON {{sys}}.secret TO {{rw}};
GRANT SELECT ON {{sys}}.dsl_version, {{sys}}.current_state TO {{rw}};
GRANT SELECT, INSERT ON {{sys}}.audit TO {{rw}};
CREATE TABLE {{sys}}.intercepted_effect (id uuid PRIMARY KEY, at timestamptz NOT NULL, kind text NOT NULL, source text NOT NULL,
  target text NOT NULL, summary jsonb NOT NULL, record_ids uuid[], flow_instance_id uuid);
GRANT SELECT, INSERT ON {{sys}}.intercepted_effect TO {{rw}};
`

type fakeInvoker struct {
	mu      sync.Mutex
	calls   []invokedCall
	respond func(c invokedCall) (*contract.Result, error)
}

type invokedCall struct {
	P    contract.Principal
	Cap  string
	Args map[string]any
	Ctx  context.Context
}

func (f *fakeInvoker) Invoke(ctx context.Context, p *contract.Principal, id string, raw json.RawMessage) (*contract.Result, error) {
	var a map[string]any
	_ = json.Unmarshal(raw, &a)
	c := invokedCall{P: *p, Cap: id, Args: a, Ctx: ctx}
	f.mu.Lock()
	f.calls = append(f.calls, c)
	r := f.respond
	f.mu.Unlock()
	if r != nil {
		return r(c)
	}
	return &contract.Result{Value: map[string]any{"id": "r1"}}, nil
}

func (f *fakeInvoker) Calls() []invokedCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]invokedCall(nil), f.calls...)
}

type fakeCaps map[string][2]bool // id → {isQuery, idempotent}

func (f fakeCaps) CapabilityKind(id string) (contract.Kind, bool, bool) {
	v, ok := f[id]
	if !ok {
		return "", false, false
	}
	if v[0] {
		return contract.KindQuery, false, true
	}
	return contract.KindMutation, v[1], true
}

type fakeDirectory struct {
	roles    map[string][]uuid.UUID
	managers map[uuid.UUID]uuid.UUID
	leaders  map[uuid.UUID]uuid.UUID
	admins   []uuid.UUID
	devs     []uuid.UUID // 应用开发者（第 8.3.1 节：可查看流程，不能取消）
	padmins  []uuid.UUID
	outsider map[uuid.UUID]bool // 在应用（环境）中没有任何角色的用户
	// M3：职级、部门负责人（部门 → 负责人）、上级部门、分管领导、岗位、按部门的角色、委托。
	levels      map[uuid.UUID]int
	deptLeader  map[string]uuid.UUID
	deptParent  map[string]string
	supervisor  map[string]uuid.UUID
	positions   map[string][]uuid.UUID // code → 担任者
	roleInDept  map[string][]uuid.UUID // role + "/" + dept → 成员
	delegates   map[uuid.UUID]uuid.UUID
	primaryDept map[uuid.UUID]string
}

func (d *fakeDirectory) ManagerChain(_ context.Context, u uuid.UUID, max int) ([]OrgUser, error) {
	var out []OrgUser
	seen := map[uuid.UUID]bool{}
	for len(out) < max {
		m, ok := d.managers[u]
		if !ok || seen[m] {
			break
		}
		seen[m] = true
		out = append(out, OrgUser{ID: m, Level: d.levels[m]})
		u = m
	}
	return out, nil
}
func (d *fakeDirectory) DepartmentLeaders(_ context.Context, dept string, max int) ([]OrgUser, error) {
	var out []OrgUser
	for dept != "" && len(out) < max {
		if l, ok := d.deptLeader[dept]; ok {
			out = append(out, OrgUser{ID: l, Level: d.levels[l]})
		}
		dept = d.deptParent[dept]
	}
	return out, nil
}
func (d *fakeDirectory) DepartmentSupervisor(_ context.Context, dept string) (uuid.UUID, bool, error) {
	s, ok := d.supervisor[dept]
	return s, ok, nil
}
func (d *fakeDirectory) PositionHolders(_ context.Context, code, _ string, _ bool) ([]uuid.UUID, error) {
	return d.positions[code], nil
}
func (d *fakeDirectory) RoleInDepartment(_ context.Context, _, role, dept string) ([]uuid.UUID, error) {
	return d.roleInDept[role+"/"+dept], nil
}
func (d *fakeDirectory) ActiveDelegate(_ context.Context, u uuid.UUID, _ string, _ time.Time) (uuid.UUID, bool, error) {
	x, ok := d.delegates[u]
	return x, ok, nil
}

func (d *fakeDirectory) UserInfo(_ context.Context, _ string, id uuid.UUID) (*expr.User, error) {
	if d.outsider[id] {
		return &expr.User{ID: id.String()}, nil
	}
	return &expr.User{ID: id.String(), Roles: []string{"member"}, PrimaryDepartment: d.primaryDept[id]}, nil
}
func (d *fakeDirectory) RoleMembers(_ context.Context, _ string, role string) ([]uuid.UUID, error) {
	if role == "admin" {
		return d.admins, nil
	}
	return d.roles[role], nil
}
func (d *fakeDirectory) ManagerOf(_ context.Context, u uuid.UUID) (uuid.UUID, bool, error) {
	m, ok := d.managers[u]
	return m, ok, nil
}
func (d *fakeDirectory) DepartmentLeaderOf(_ context.Context, u uuid.UUID) (uuid.UUID, bool, error) {
	m, ok := d.leaders[u]
	return m, ok, nil
}
func (d *fakeDirectory) AppAdmins(context.Context, string) ([]uuid.UUID, error) { return d.admins, nil }
func (d *fakeDirectory) PlatformAdmins(context.Context) ([]uuid.UUID, error)    { return d.padmins, nil }
func (d *fakeDirectory) IsAppAdmin(_ context.Context, _ string, u uuid.UUID) (bool, error) {
	for _, a := range d.admins {
		if a == u {
			return true, nil
		}
	}
	return false, nil
}

// IsAppDeveloper 实现 workflow.DeveloperDirectory。
func (d *fakeDirectory) IsAppDeveloper(_ context.Context, _ string, u uuid.UUID) (bool, error) {
	return slices.Contains(d.devs, u), nil
}

type testEnv struct {
	env    *storetest.Env
	app    string // 应用引用（测试环境为 "<key>@test"）
	key    string
	names  store.AppNames
	e      *Engine
	inv    *fakeInvoker
	dir    *fakeDirectory
	caps   fakeCaps
	worker *queue.Worker
	inst   uuid.UUID
	deps   *Deps
	status string // 公开表单用例中 <obj>.get 返回的状态
}

func newTestEnv(t *testing.T, resources ...string) *testEnv {
	t.Helper()
	return newTestEnvIn(t, contract.EnvProd, resources...)
}

// newTestEnvIn 在环境 envOf 中创建应用：测试环境（v2）先建正式版应用，再以 "<key>@test" 建角色、schema 与授权，
// test_env_status = ready；te.app 为应用引用，te.key 为应用 key。
func newTestEnvIn(t *testing.T, envOf contract.Env, resources ...string) *testEnv {
	t.Helper()
	env := storetest.New(t)
	key := env.NewApp(t)
	app := store.AppRef(key, envOf)
	ctx0 := context.Background()
	if envOf.IsTest() {
		if err := store.CreateAppRoles(ctx0, env.Migrator, app); err != nil {
			t.Fatal(err)
		}
		if err := store.CreateAppSchemas(ctx0, env.Migrator, app); err != nil {
			t.Fatal(err)
		}
		if err := store.GrantAppPrivileges(ctx0, env.Migrator, app); err != nil {
			t.Fatal(err)
		}
		if err := store.InTx(ctx0, env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE platform.app SET test_env_status = 'ready' WHERE key = $1`, key)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	n, _ := store.AppNamesFor(app)
	ddl, err := SysTablesDDL(app)
	if err != nil {
		t.Fatal(err)
	}
	ddl += strings.NewReplacer("{{sys}}", n.SysSchema, "{{rw}}", n.RWRole).Replace(testDSLTables)
	// 应用审计哈希链（第 10.8.1 节；正式环境由 sysdb 执行）。
	chain, _ := store.AppAuditChain(app)
	ddl += ";\n" + strings.Join(chain.DDL(), ";\n")
	ctx := context.Background()
	if err := store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: n.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, ddl); err != nil {
			return err
		}
		// 哈希分区（ADR-533）与入站日志按月分区（ADR-532）；正式环境由 sysdb 补建
		for _, h := range store.AppHashPartitions { // 这里只建流程引擎用到的表，posting_entry 不一定有
			var ok bool
			if err := tx.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, n.SysSchema+"."+h.Table).Scan(&ok); err != nil {
				return err
			}
			if ok {
				if err := store.HashPartitionTable(ctx, tx, n.SysSchema, h.Table, h.Key); err != nil {
					return err
				}
			}
		}
		return store.EnsureMonthlyPartitions(ctx, tx, n.SysSchema, "inbound_log", time.Now(), 3)
	}); err != nil {
		t.Fatalf("建系统表: %v", err)
	}
	te := &testEnv{env: env, app: app, key: key, names: n, inv: &fakeInvoker{}, dir: &fakeDirectory{roles: map[string][]uuid.UUID{},
		managers: map[uuid.UUID]uuid.UUID{}, leaders: map[uuid.UUID]uuid.UUID{},
		levels: map[uuid.UUID]int{}, deptLeader: map[string]uuid.UUID{}, deptParent: map[string]string{}, supervisor: map[string]uuid.UUID{},
		positions: map[string][]uuid.UUID{}, roleInDept: map[string][]uuid.UUID{}, delegates: map[uuid.UUID]uuid.UUID{}, primaryDept: map[uuid.UUID]string{}}, caps: fakeCaps{}, inst: uuid.New()}
	if len(resources) > 0 {
		te.publish(t, 1, resources...)
	}
	te.deps = &Deps{DB: env.Runtime, Migrator: env.Migrator, Defs: NewCatalog(env.Runtime, testEngine, env.APIGroup), Invoker: te.inv,
		Capabilities: te.caps, Directory: te.dir, Expr: testEngine, APIGroup: env.APIGroup, DeploymentID: env.DeploymentID}
	te.rebuild(t)
	return te
}

// rebuild 按 te.deps 重建引擎与 worker（测试中替换依赖后调用）。
func (te *testEnv) rebuild(t *testing.T) {
	t.Helper()
	e, err := New(*te.deps)
	if err != nil {
		t.Fatal(err)
	}
	te.e = e
	te.worker = queue.NewWorker(e.Queue(), queue.Config{Instance: te.inst, Concurrency: map[string]int{}, ReapEvery: -1,
		Backoff: func(*queue.Job) time.Duration { return 0 }, OnFinalFailure: e.NotifyJobFailure})
	e.Register(te.worker)
}

func (te *testEnv) publish(t *testing.T, version int, resources ...string) {
	t.Helper()
	content := testContent(t, resources...)
	te.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return nil
	})
	ctx := context.Background()
	if err := store.MigratorTx(ctx, te.env.Migrator, store.MigratorTxOptions{Role: te.names.MigratorRole}, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO `+te.names.SysSchema+`.dsl_version (id, version_no, status, content) VALUES ($1, $2, 'published', $3)`,
			uuid.New(), version, []byte(content)); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE `+te.names.SysSchema+`.current_state SET published_version_no = $1`, version)
		return err
	}); err != nil {
		t.Fatalf("发布: %v", err)
	}
}

func (te *testEnv) appTx(t *testing.T, fn func(ctx context.Context, tx pgx.Tx) error) {
	t.Helper()
	if err := store.InTx(context.Background(), te.env.Runtime, store.TxOptions{Role: te.names.RWRole, Session: store.SystemSession("")}, fn); err != nil {
		t.Fatal(err)
	}
}

func (te *testEnv) platformTx(t *testing.T, fn func(ctx context.Context, tx pgx.Tx) error) {
	t.Helper()
	if err := te.e.Queue().InTx(context.Background(), fn); err != nil {
		t.Fatal(err)
	}
}

// emit 写入一条 outbox 事件。
func (te *testEnv) emit(t *testing.T, typ, subject string, data any) *CloudEvent {
	t.Helper()
	ev, err := NewEvent(te.env.DeploymentID, te.app, typ, subject, data, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	te.appTx(t, func(ctx context.Context, tx pgx.Tx) error { return WriteOutbox(ctx, tx, te.app, ev) })
	return ev
}

// runJobs 分发 outbox 并处理本应用到期的任务，直到没有可做的事（最多 rounds 轮）。
func (te *testEnv) runJobs(t *testing.T, rounds int) int {
	t.Helper()
	ctx := context.Background()
	total := 0
	for r := 0; r < rounds; r++ {
		if _, err := te.e.DispatchApp(ctx, te.app); err != nil {
			t.Fatalf("分发: %v", err)
		}
		var jobs []*queue.Job
		te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `UPDATE platform.job SET status = 'running', locked_by = $2, locked_until = now() + interval '60 seconds', attempts = attempts + 1
WHERE id IN (SELECT id FROM platform.job WHERE app_key = $1 AND env = $3 AND status = 'queued' AND run_at <= now() ORDER BY priority DESC, run_at FOR UPDATE SKIP LOCKED)
RETURNING id`, te.key, te.inst, te.names.Env.String())
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var id uuid.UUID
				if err := rows.Scan(&id); err != nil {
					return err
				}
				jobs = append(jobs, &queue.Job{ID: id})
			}
			return rows.Err()
		})
		if len(jobs) == 0 {
			return total
		}
		for _, j := range jobs {
			full, err := te.e.Queue().Get(ctx, j.ID)
			if err != nil {
				t.Fatal(err)
			}
			te.worker.RunOne(ctx, full)
			total++
		}
	}
	return total
}

func (te *testEnv) jobs(t *testing.T, kind string) []*queue.Job {
	t.Helper()
	var ids []uuid.UUID
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id FROM platform.job WHERE app_key = $1 AND kind = $2 AND env = $3 ORDER BY created_at`, te.key, kind, te.names.Env.String())
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			rows.Scan(&id)
			ids = append(ids, id)
		}
		return rows.Err()
	})
	var out []*queue.Job
	for _, id := range ids {
		j, err := te.e.Queue().Get(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, j)
	}
	return out
}

func (te *testEnv) instances(t *testing.T) []*instanceRow {
	t.Helper()
	var out []*instanceRow
	te.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, sqlq("instance_all", te.names))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scanInstance(rows)
			if err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	return out
}

func (te *testEnv) steps(t *testing.T, id uuid.UUID) []string {
	t.Helper()
	var out []string
	te.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT seq, position, status FROM `+te.names.SysSchema+`.flow_step WHERE instance_id = $1 ORDER BY seq`, id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var seq int
			var pos, st string
			rows.Scan(&seq, &pos, &st)
			out = append(out, fmt.Sprintf("%d %s %s", seq, pos, st))
		}
		return rows.Err()
	})
	return out
}
