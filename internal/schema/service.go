package schema

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/exec"
	"github.com/zeokeel/zeokeel/internal/schema/naming"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
	"github.com/zeokeel/zeokeel/internal/store"

	"github.com/zeokeel/zeokeel/internal/brand"
)

// PolicyCompiler 把 DSL 中各角色的行级规则编译为 RLS 策略的 USING 表达式（第 6.3 节、第 8.10 节）。
// 由 authz 实现、cmd/zeokeel 注入（authz 与 schema 同层，参数只用内置类型：应用 key、规范化 content、对象名）。
type PolicyCompiler = physical.PolicyCompiler

// DefaultPolicies 是 M1 的占位实现（authz 未注入时使用）：任一角色的 rows 为 owner 时只允许读写自己的记录，
// 否则不限制。权限判定以应用层为准，策略只是兜底（第 6.3 节）。
type DefaultPolicies struct{}

// OwnerPredicate 是 rows: owner 的谓词。
var OwnerPredicate = "owner_id = nullif(current_setting('" + brand.SessionVar("user_id") + "', true), '')::uuid"

// RowPolicyUsing 实现 PolicyCompiler。
func (DefaultPolicies) RowPolicyUsing(_ string, content json.RawMessage, _ string) (string, error) {
	if strings.Contains(string(content), `"scope":"owner"`) {
		return OwnerPredicate, nil
	}
	return "true", nil
}

// Deps 是 schema 模块的依赖，由 cmd/zeokeel 注入。
type Deps struct {
	Runtime  *pgxpool.Pool // zeokeel_runtime：草稿、迁移行、任务（以 zeokeel_app_<key>_rw）
	Migrator *pgxpool.Pool // zeokeel_migrator：DDL 与 migration_step
	// LockConn 建立 migrator-lock 独立连接（store.Pools.ConnectMigratorLock）。
	LockConn func(ctx context.Context) (*pgx.Conn, error)
	APIGroup string
	// Features 是支持的功能集合；nil 时为 dsl.FeaturesM1。
	Features *dsl.Features
	// Expr 检查 CEL 表达式；nil 时只做本地检查。
	Expr dsl.ExprChecker
	// Capabilities 按当前注册表快照查询能力：草稿校验与发布时检查流程 call: zeokeel 调用的其他应用与平台能力
	// （存在、MCP 暴露、query 或 Idempotent，第 5.16 节第 5 步）。由 cmd/zeokeel 注入；nil 时跳过这些检查。
	Capabilities dsl.CapabilityCatalog
	// OwnCapabilities 按草稿生成本应用能力的 inputSchema，草稿校验据此检查流程调用本应用能力的参数（ADR-505；
	// 注入边 schema → data，由 cmd/zeokeel 的 adapt.DraftInputSchemas 实现）；可为空（不检查）。
	OwnCapabilities func(app *dsl.App) map[string]json.RawMessage
	// OwnObjectCapabilities 按对象生成（adapt.DraftObjectInputSchemas，ADR-512）；设置时代替 OwnCapabilities。
	OwnObjectCapabilities func(app *dsl.App, objects []string) map[string]json.RawMessage
	// RuntimeCheck 是校验第 8 步：按服务端运行时链路编译草稿（ADR-508）；nil 时跳过。
	RuntimeCheck func(app *dsl.App) []dsl.RuntimeIssue
	// Apps 查询其他应用的对象：草稿校验与发布时检查跨应用引用 x-zeokeel-ref.app 的目标应用与对象存在（第 5.5.3 节）。
	// 由 cmd/zeokeel 注入；nil 时跳过该检查。
	Apps dsl.AppLookup
	// Calendars 查询平台工作日历是否存在（Application.spec.calendar 与对象 sla 的 calendar，ADR-090；注入边 schema → platform）；可为空。
	Calendars dsl.CalendarLookup
	// Policies 编译 RLS 策略；nil 时为 DefaultPolicies。
	Policies PolicyCompiler
	// Timezone 是新应用 Application.spec.timezone 的默认值（平台设置），空时为 Asia/Shanghai。
	Timezone string
	Now      func() time.Time
	// NewMigrationID 生成迁移 ID；nil 时为 naming.NewID(naming.PrefixMigration)。
	NewMigrationID func() string
	// AuthorizeAdmin 校验调用者能修改应用结构（dsl.*、migration.*、trash.*、testenv.* 能力）；nil 时按 role_binding 检查有效角色含应用负责人或应用开发者（第 8.3.1 节）。
	AuthorizeAdmin func(ctx context.Context, p *contract.Principal, app string) error
	// Calc 执行计算字段的发布后回填（第 6.11.1 节）：由 data 实现（*data.Service 满足 exec.Calculator），
	// cmd/zeokeel 注入（注入边 schema → data，第 3.3 节）。nil 时含回填步骤的迁移失败并说明原因。
	Calc exec.Calculator
	// DataKeys 在发布含加密字段的版本前确保应用数据密钥 dek_app_<key> 存在（第 5.5.10 节）：
	// 由 crypto 实现，cmd/zeokeel 注入。nil 时含加密字段的发布失败。
	DataKeys DataKeyEnsurer
	// BlindIndexer 由密文重算盲索引（从回收站恢复加密字段后的回填，第 5.5.10 节）：由 data/sensitive 实现，cmd/zeokeel 注入。
	BlindIndexer exec.BlindIndexer
	// InstancesLoaded 报告所有存活实例是否已加载快照（测试用）；nil 时查询 platform.instance。
	InstancesLoaded func(ctx context.Context, app string, snapshot int64) (bool, error)
	// AfterSystemTables 在 app.provision 建系统表之后、首次发布之前调用（可重复执行）：cmd/zeokeel 注入
	// semantic.EnsureTable（配置了 search.embedding 时建语义检索向量表，第 13.3 节）。nil 时跳过。
	AfterSystemTables func(ctx context.Context, key string) error
	// StartTestEnv 在 app.provision 启用应用之后入队测试环境创建（testenv.provision，第 6.19.1 节第 8 步、第 6.20.2 节）：
	// 由测试环境模块实现、cmd/zeokeel 注入；须可重复调用（任务续跑时再次调用）。nil 时不创建测试环境。
	StartTestEnv func(ctx context.Context, key string, createdBy uuid.UUID) error
	// TestEnvSyncDelay 是草稿保存后测试环境同步的去抖延迟（第 6.20.2 节）；0 时为 2 秒。
	TestEnvSyncDelay time.Duration
	// LoadStatus 提供应用各环境最近一次能力注册的结果（<app>.dsl.load_status、testenv.get，ADR-468）：
	// 由 cmd/zeokeel 以注册表的加载记录注入；nil 时 load_status 返回空结果。
	LoadStatus LoadStatusSource
}

// Service 实现 DSL 生命周期（第 5.16 节）、迁移（第 6 章）、应用创建（第 6.19.1 节）与快照加载（第 3.8 节）。
type Service struct {
	d   Deps
	ex  *exec.Executor
	eng *expr.Engine // 汇总过滤、USING 的 CEL 编译（翻译为 SQL）
}

// New 创建服务。
func New(d Deps) *Service {
	if d.Policies == nil {
		d.Policies = DefaultPolicies{}
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.NewMigrationID == nil {
		d.NewMigrationID = func() string { return naming.NewID(naming.PrefixMigration) }
	}
	if d.Timezone == "" {
		d.Timezone = "Asia/Shanghai"
	}
	return &Service{d: d, eng: expr.NewEngine(expr.EngineOptions{}), ex: &exec.Executor{Pool: d.Migrator, LockConn: d.LockConn, Now: d.Now, Calc: d.Calc,
		BlindIndexer: d.BlindIndexer, InstancesLoaded: d.InstancesLoaded}}
}

// HandleMigrationJob 是 migration.run 任务（exec.JobKind）的处理器。
func (s *Service) HandleMigrationJob(ctx context.Context, payload []byte) error {
	return s.ex.HandleJob(ctx, payload)
}

// RunMigration 直接执行（或续跑）迁移。
func (s *Service) RunMigration(ctx context.Context, key, id string) error {
	return s.ex.Run(ctx, key, id)
}

// options 返回 DSL 校验选项；key 可以是测试环境的应用引用 "<key>@test"，DSL 中的应用名仍是应用 key（第 3.9 节）。
func (s *Service) options(key string) dsl.Options {
	appKey, _ := store.SplitAppRef(key)
	return dsl.Options{APIGroup: s.d.APIGroup, AppKey: appKey, Features: s.d.Features, Expr: s.d.Expr, Capabilities: s.d.Capabilities, OwnCapabilities: s.d.OwnCapabilities, OwnObjectCapabilities: s.d.OwnObjectCapabilities, Runtime: s.d.RuntimeCheck, Apps: s.d.Apps, Now: s.d.Now(),
		Calendars: s.d.Calendars}
}

// rw 以 zeokeel_app_<key>_rw 执行事务；actor 写入会话变量 zeokeel.user_id。
func (s *Service) rw(ctx context.Context, key string, actor uuid.UUID, fn func(ctx context.Context, tx pgx.Tx, n store.AppNames) error) error {
	n, err := store.AppNamesFor(key)
	if err != nil {
		return err
	}
	sess := store.Session{UserID: actor.String(), RoleIDs: []string{}, DeptIDs: []string{}}
	return store.InTx(ctx, s.d.Runtime, store.TxOptions{Role: n.RWRole, Session: sess}, func(ctx context.Context, tx pgx.Tx) error {
		return fn(ctx, tx, n)
	})
}
