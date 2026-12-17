package testenv_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
	"github.com/zeokeel/zeokeel/internal/schema/testenv"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
)

const noteID = "fld_01JF8Z6X3T8ZK4MNT9Q2W7E409"

var (
	customerV1 = st.Customer + "      note: {type: string, title: 备注, x-zeokeel-id: " + noteID + "}\n"
	// customerLossy 把 note 改为 integer：有损类型变更，没有 USING 时计划被阻止（第 6.6.2 节）。
	customerLossy = st.Customer + "      note: {type: integer, title: 备注, x-zeokeel-id: " + noteID + "}\n"
)

type fixture struct {
	env     *storetest.Env
	svc     *schema.Service
	mgr     *testenv.Manager
	key     string
	creator uuid.UUID
}

func setup(t *testing.T) *fixture {
	t.Helper()
	if testing.Short() {
		t.Skip("集成测试")
	}
	env := storetest.New(t)
	svc := schema.New(schema.Deps{
		Runtime: env.Runtime, Migrator: env.Migrator,
		LockConn: func(ctx context.Context) (*pgx.Conn, error) { return pgx.Connect(ctx, env.MigratorDSN) },
		APIGroup: dsl.ExampleAPIGroup, Features: dsl.FeaturesAll, Policies: st.RolePolicies{},
	})
	ctx := context.Background()
	creator := uuid.Must(uuid.NewV7())
	key := "e" + strings.ReplaceAll(uuid.Must(uuid.NewV7()).String()[24:], "-", "")
	err := store.InTx(ctx, env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.app (id, key, name, status, created_by, created_at) VALUES ($1, $2, $2, 'provisioning', $3, now())`,
			uuid.Must(uuid.NewV7()), key, creator)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Provision(ctx, key, creator, st.ForKey(st.Join(st.Application, customerV1), key)); err != nil {
		t.Fatal(err)
	}
	mgr := testenv.New(testenv.Deps{Runtime: env.Runtime, Migrator: env.Migrator, Schema: svc,
		WaitUnloaded: func(context.Context, string) error { return nil }})
	return &fixture{env: env, svc: svc, mgr: mgr, key: key, creator: creator}
}

func (f *fixture) status(t *testing.T) string {
	t.Helper()
	var s string
	err := store.InTx(context.Background(), f.env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT test_env_status FROM platform.app WHERE key = $1`, f.key).Scan(&s)
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (f *fixture) names(env contract.Env) store.AppNames {
	n, _ := store.AppNamesForEnv(f.key, env)
	return n
}

// rw 以某个环境的 rw 角色执行。
func (f *fixture) rw(t *testing.T, env contract.Env, fn func(ctx context.Context, tx pgx.Tx, n store.AppNames) error) {
	t.Helper()
	n := f.names(env)
	err := store.InTx(context.Background(), f.env.Runtime, store.TxOptions{Role: n.RWRole, Session: store.SystemSession("t")},
		func(ctx context.Context, tx pgx.Tx) error { return fn(ctx, tx, n) })
	if err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) count(t *testing.T, env contract.Env, table string) int {
	t.Helper()
	var c int
	f.rw(t, env, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		schema := n.Schema
		if strings.HasPrefix(table, "sys.") {
			schema, table = n.SysSchema, strings.TrimPrefix(table, "sys.")
		}
		return tx.QueryRow(ctx, `SELECT count(*) FROM `+pgx.Identifier{schema, table}.Sanitize()).Scan(&c)
	})
	return c
}

func (f *fixture) source(t *testing.T, custom string) string {
	t.Helper()
	return st.ForKey(st.Join(st.Application, custom), f.key)
}

func (f *fixture) jobs(t *testing.T, kind string) []string {
	t.Helper()
	var out []string
	err := store.InTx(context.Background(), f.env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT status || ' ' || env || ' ' || coalesce(unique_key, '') || ' ' || (run_at > now() + interval '1 second')::text
  FROM platform.job WHERE app_key = $1 AND kind = $2 ORDER BY created_at`, f.key, kind)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// 创建：3 个 schema、3 个角色，授权恰好等于正式版以 <sk> 代入（BI 除外）；运行正式版内容（无草稿时）。
func TestProvisionMatchesProd(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	if f.status(t) != testenv.StatusNone {
		t.Fatalf("初始状态 = %s", f.status(t))
	}
	for i := 0; i < 2; i++ { // 可从头续跑
		if _, err := f.mgr.Provision(ctx, f.key, f.creator); err != nil {
			t.Fatalf("第 %d 次 Provision: %v", i+1, err)
		}
	}
	if f.status(t) != testenv.StatusReady {
		t.Fatalf("状态 = %s", f.status(t))
	}
	var roles, schemas int
	_ = f.env.Migrator.QueryRow(ctx, `SELECT count(*) FROM pg_roles WHERE rolname LIKE $1`, "zeokeel_app_"+f.key+"_test_%").Scan(&roles)
	_ = f.env.Migrator.QueryRow(ctx, `SELECT count(*) FROM pg_namespace WHERE nspname LIKE $1`, "app_"+f.key+"_test%").Scan(&schemas)
	if roles != 3 || schemas != 3 {
		t.Fatalf("角色 %d、schema %d", roles, schemas)
	}
	prod := storetest.GrantFingerprint(t, f.env.Migrator, f.names(contract.EnvProd))
	test := storetest.GrantFingerprint(t, f.env.Migrator, f.names(contract.EnvTest))
	if !slices.Equal(prod, test) {
		t.Fatalf("授权不同：\n正式版 %q\n测试版 %q", prod, test)
	}
	pv, _ := f.svc.GetDSL(ctx, f.key, 0)
	tv, err := f.svc.GetDSL(ctx, store.AppRef(f.key, contract.EnvTest), 0)
	if err != nil || tv.ContentHash != pv.ContentHash {
		t.Fatalf("测试环境应运行正式版内容：%v %v", tv, err)
	}
	// 不写绑定（应用管理员隐式拥有，第 6.20.6 节）
	if n := f.count(t, contract.EnvTest, "sys.role_binding"); n != 0 {
		t.Fatalf("测试环境绑定 = %d", n)
	}
	// 快照加载：Base 为应用 key + env
	b, err := f.svc.Load(ctx, store.AppRef(f.key, contract.EnvTest))
	if err != nil || b.App != f.key || b.Env != contract.EnvTest || b.DSLVersion != 1 {
		t.Fatalf("Load = %+v %v", b, err)
	}
	info, err := f.mgr.Get(ctx, f.key)
	if err != nil || info.Status != testenv.StatusReady || !info.InSync || info.VersionNo == nil || *info.VersionNo != 1 || info.Records["customer"] != 0 {
		t.Fatalf("Get = %+v %v", info, err)
	}
}

// 草稿连续保存 5 次只产生 ≤ 2 次同步且最终一致（去抖，第 6.20.2 节）。
func TestDraftSaveDebouncedSync(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	// 测试环境尚未创建时不入队
	if res, err := f.svc.SaveDraft(ctx, f.key, f.creator, []byte(f.source(t, customerV1))); err != nil || res.TestEnvSyncQueued {
		t.Fatalf("未创建测试环境: %+v %v", res, err)
	}
	if _, err := f.mgr.Provision(ctx, f.key, f.creator); err != nil {
		t.Fatal(err)
	}
	var last string
	for i := 0; i < 5; i++ {
		c := strings.Replace(customerV1, "title: 客户\n", "title: 客户"+string(rune('A'+i))+"\n", 1)
		res, err := f.svc.SaveDraft(ctx, f.key, f.creator, []byte(f.source(t, c)))
		if err != nil || !res.Valid || !res.TestEnvSyncQueued {
			t.Fatalf("保存草稿: %+v %v", res, err)
		}
		last = res.ContentHash
	}
	// 无效草稿不入队
	if res, _ := f.svc.SaveDraft(ctx, f.key, f.creator, []byte(f.source(t, customerV1)+"      x: {type: string, x-zeokeel-ref: {object: nope}}\n")); res.Valid {
		t.Fatal("应为无效草稿")
	}
	jobs := f.jobs(t, testenv.KindSync)
	if len(jobs) != 1 || jobs[0] != "queued prod testenv.sync:"+f.key+" true" {
		t.Fatalf("同步任务 = %q", jobs)
	}
	// 恢复为有效草稿（最后一次有效保存），执行同步
	if _, err := f.svc.SaveDraft(ctx, f.key, f.creator, []byte(f.source(t, strings.Replace(customerV1, "title: 客户\n", "title: 客户E\n", 1)))); err != nil {
		t.Fatal(err)
	}
	res, err := f.mgr.Sync(ctx, f.key, f.creator)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != testenv.StatusReady || res.ContentHash != last || res.Synced != 1 {
		t.Fatalf("同步结果 = %+v（期望 %s）", res, last)
	}
	info, _ := f.mgr.Get(ctx, f.key)
	if !info.InSync || info.DraftHash == nil || *info.DraftHash != last {
		t.Fatalf("Get = %+v", info)
	}
	// 再次同步：已一致，空操作
	if res, _ := f.mgr.Sync(ctx, f.key, f.creator); res.Synced != 0 {
		t.Fatalf("已一致时不应同步：%+v", res)
	}
	if len(f.jobs(t, testenv.KindSync)) > 2 {
		t.Fatal("最多 2 个同步任务")
	}
}

// 不可执行的计划 → blocked；reset 后恢复且成员保留（第 6.20.2 节）。
func TestBlockedThenReset(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	if _, err := f.mgr.Provision(ctx, f.key, f.creator); err != nil {
		t.Fatal(err)
	}
	member := uuid.Must(uuid.NewV7())
	f.rw(t, contract.EnvTest, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		_, err := tx.Exec(ctx, `INSERT INTO `+n.SysSchema+`.role_binding (role_id, subject_type, subject_id, created_by, created_at) VALUES ('rol_admin', 'user', $1, $1, now())`, member)
		return err
	})
	if res, err := f.svc.SaveDraft(ctx, f.key, f.creator, []byte(f.source(t, customerLossy))); err != nil || !res.Valid {
		t.Fatalf("%+v %v", res, err)
	}
	res, err := f.mgr.Sync(ctx, f.key, f.creator)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != testenv.StatusBlocked || len(res.BlockedBy) == 0 || f.status(t) != testenv.StatusBlocked {
		t.Fatalf("应为 blocked：%+v / %s", res, f.status(t))
	}
	info, _ := f.mgr.Get(ctx, f.key)
	if info.Status != testenv.StatusBlocked || info.InSync || len(info.BlockedBy) == 0 {
		t.Fatalf("Get = %+v", info)
	}
	// 测试环境仍以上一次成功同步的版本运行
	if tv, _ := f.svc.GetDSL(ctx, store.AppRef(f.key, contract.EnvTest), 0); *tv.VersionNo != 1 {
		t.Fatal("blocked 时测试环境版本不变")
	}
	rr, err := f.mgr.Reset(ctx, f.key, f.creator, testenv.ResetOptions{KeepMembers: true})
	if err != nil {
		t.Fatal(err)
	}
	if rr.Status != testenv.StatusReady || f.status(t) != testenv.StatusReady {
		t.Fatalf("重置后 = %+v / %s", rr, f.status(t))
	}
	d, _ := f.svc.GetDraft(ctx, f.key)
	tv, _ := f.svc.GetDSL(ctx, store.AppRef(f.key, contract.EnvTest), 0)
	if tv.ContentHash != d.ContentHash {
		t.Fatal("重置后测试环境应运行当前草稿")
	}
	if n := f.count(t, contract.EnvTest, "sys.role_binding"); n != 1 {
		t.Fatalf("成员应保留：%d", n)
	}
	// keepMembers: false
	if _, err := f.mgr.Reset(ctx, f.key, f.creator, testenv.ResetOptions{}); err != nil {
		t.Fatal(err)
	}
	if n := f.count(t, contract.EnvTest, "sys.role_binding"); n != 0 {
		t.Fatalf("不保留成员：%d", n)
	}
}

// clear：业务表与列出的系统表为空、成员保留、正式版不变（第 6.20.2 节）。
func TestClear(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	if _, err := f.mgr.Provision(ctx, f.key, f.creator); err != nil {
		t.Fatal(err)
	}
	ins := func(env contract.Env) {
		f.rw(t, env, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
			_, err := tx.Exec(ctx, `INSERT INTO `+n.Schema+`.customer (id, created_at, created_by, updated_at, updated_by, name) VALUES (uuidv7(), now(), $1, now(), $1, '甲')`, f.creator)
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `INSERT INTO `+n.SysSchema+`.intercepted_effect (id, at, kind, source, target, summary) VALUES (uuidv7(), now(), 'webhook', 'erp', 'https://erp.example.com/h', '{"type":"x"}')`)
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `INSERT INTO `+n.SysSchema+`.posting_entry (id, posting_id, kind, source_object, source_id, target_object, target_id, deltas, at, actor)
				VALUES (uuidv7(), 'pst_x', 'posting', 'obj_a', uuidv7(), 'obj_b', uuidv7(), '{}', now(), $1)`, f.creator)
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `INSERT INTO `+n.SysSchema+`.role_binding (role_id, subject_type, subject_id, created_by, created_at) VALUES ('rol_admin', 'user', $1, $1, now()) ON CONFLICT DO NOTHING`, f.creator)
			return err
		})
	}
	ins(contract.EnvProd)
	ins(contract.EnvTest)
	eff, err := f.mgr.Effects(ctx, f.key, testenv.EffectsQuery{})
	if err != nil || len(eff.Items) != 1 || eff.Items[0].Kind != "webhook" || eff.Items[0].Target != "https://erp.example.com/h" {
		t.Fatalf("Effects = %+v %v", eff, err)
	}
	info, _ := f.mgr.Get(ctx, f.key)
	if info.Records["customer"] != 1 || info.InterceptedEffects != 1 || info.Members != 1 {
		t.Fatalf("Get = %+v", info)
	}
	if _, err := f.mgr.Clear(ctx, f.key, f.creator); err != nil {
		t.Fatal(err)
	}
	if f.count(t, contract.EnvTest, "customer") != 0 || f.count(t, contract.EnvTest, "sys.intercepted_effect") != 0 {
		t.Fatal("测试环境的业务表与 intercepted_effect 应清空")
	}
	if f.count(t, contract.EnvTest, "sys.posting_entry") != 0 {
		t.Fatal("测试环境的过账台账应清空")
	}
	if f.count(t, contract.EnvTest, "sys.role_binding") != 1 {
		t.Fatal("成员保留")
	}
	if f.count(t, contract.EnvProd, "customer") != 1 || f.count(t, contract.EnvProd, "sys.intercepted_effect") != 1 || f.count(t, contract.EnvProd, "sys.posting_entry") != 1 {
		t.Fatal("正式版不变")
	}
}

// 删除测试环境（应用删除 / 丢弃时调用，第 6.19.2 节）：两套 schema / 角色中只删除测试环境。
func TestDrop(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	if _, err := f.mgr.Provision(ctx, f.key, f.creator); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := f.mgr.Drop(ctx, f.key); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	_ = f.env.Migrator.QueryRow(ctx, `SELECT (SELECT count(*) FROM pg_roles WHERE rolname LIKE $1) + (SELECT count(*) FROM pg_namespace WHERE nspname LIKE $2)`,
		"zeokeel_app_"+f.key+"_test_%", "app_"+f.key+"_test%").Scan(&n)
	if n != 0 {
		t.Fatalf("测试环境残留 %d 个对象", n)
	}
	if f.count(t, contract.EnvProd, "customer") != 0 {
		t.Fatal("正式版应仍可访问")
	}
	if f.status(t) != testenv.StatusNone {
		t.Fatalf("状态 = %s", f.status(t))
	}
	info, err := f.mgr.Get(ctx, f.key)
	if err != nil || info.Status != testenv.StatusNone || info.InSync {
		t.Fatalf("Get = %+v %v", info, err)
	}
	if _, err := f.mgr.Clear(ctx, f.key, f.creator); !isCode(err, contract.CodeConflict) {
		t.Fatalf("测试环境不存在时 clear 应为 conflict: %v", err)
	}
}

// 能力（第 6.20.9 节）：sync 在 none 时先创建；reset / clear 入队任务。
func TestCapabilities(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	specs := f.mgr.Specs(f.key)
	byID := map[string]contract.CapabilitySpec{}
	for _, s := range specs {
		byID[s.ID] = s
	}
	call := func(id, args string) (*contract.Result, error) {
		s, ok := byID[f.key+"."+id]
		if !ok {
			t.Fatalf("缺少能力 %s", id)
		}
		return s.Handler(ctx, &contract.Call{CapabilityID: s.ID, Args: json.RawMessage(args),
			Principal: &contract.Principal{UserID: f.creator, Channel: contract.ChannelUI}})
	}
	r, err := call("testenv.get", `{}`)
	if err != nil || r.Value.(*testenv.Info).Status != testenv.StatusNone {
		t.Fatalf("get = %+v %v", r, err)
	}
	if _, err := call("testenv.clear", `{}`); !isCode(err, contract.CodeConflict) {
		t.Fatalf("clear: %v", err)
	}
	r, err = call("testenv.sync", `{}`)
	if err != nil {
		t.Fatal(err)
	}
	if got := f.jobs(t, testenv.KindProvision); len(got) != 1 || f.status(t) != testenv.StatusProvisioning {
		t.Fatalf("none 时 sync 应入队创建：%q %s", got, f.status(t))
	}
	if r.Value.(testenv.JobRef).Status != "queued" {
		t.Fatalf("sync = %+v", r.Value)
	}
	if _, err := f.mgr.Provision(ctx, f.key, f.creator); err != nil {
		t.Fatal(err)
	}
	if _, err := call("testenv.reset", `{"seed":false,"keepMembers":true}`); err != nil {
		t.Fatal(err)
	}
	if _, err := call("testenv.clear", `{}`); err != nil {
		t.Fatal(err)
	}
	if len(f.jobs(t, testenv.KindReset)) != 1 || len(f.jobs(t, testenv.KindClear)) != 1 {
		t.Fatal("reset / clear 应入队")
	}
	if _, err := call("testenv.effects", `{"kind":"webhook","limit":10}`); err != nil {
		t.Fatal(err)
	}
	time.Sleep(0)
}

func isCode(err error, code contract.Code) bool {
	ce, ok := err.(*contract.Error)
	return ok && ce.Code == code
}
