package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/outbound"
	"github.com/zeokeel/zeokeel/internal/outbound/imapi"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
	"github.com/zeokeel/zeokeel/internal/workflow/script"
)

// 任务类型（platform.job.kind）。
const (
	KindWorkflowTrigger = "workflow.trigger"
	KindWorkflowListen  = "workflow.listen"
	KindWorkflowStep    = "workflow.step"
	KindApprovalExecute = "approval.execute"
	KindNotifyDeliver   = "notify.deliver"
	KindSystemTask      = "system.task"
	KindWebhookDeliver  = "webhook.deliver"
)

// HTTPClient 是出站 HTTP 客户端（*outbound.Client 实现，第 16.6 节）：Webhook、连接器与通知渠道的请求都经过它。
type HTTPClient interface {
	DoWith(ctx context.Context, req *http.Request, ro outbound.RequestOptions) (*http.Response, error)
}

// SecretBox 解密 app_<key>_sys.secret 中的密钥（*crypto.Keyring 实现，第 4.4 节格式）。
type SecretBox interface {
	Decrypt(s string) ([]byte, error)
}

// CapabilityInfo 返回能力的类别与幂等性（按当前注册表快照），由 cmd/zeokeel 以 registry 快照适配注入。
type CapabilityInfo interface {
	CapabilityKind(id string) (kind contract.Kind, idempotent bool, ok bool)
}

// ArgsValidator 是 CapabilityInfo 的可选扩展（ADR-505）：按能力的 inputSchema 校验参数而不执行。
// 测试版拦截跨应用与平台 mutation 前用它校验，使测试版能跑的流程在正式版不会因参数失败；未实现时不校验。
type ArgsValidator interface {
	ValidateArgs(id string, raw json.RawMessage) error
}

// Directory 提供组织与角色信息（由 platform / authz 实现、cmd/zeokeel 注入）。
type Directory interface {
	// UserInfo 返回 CEL / 脚本中的 user（第 5.15.1 节）；system 用户返回本应用的 admin 角色。
	UserInfo(ctx context.Context, app string, userID uuid.UUID) (*expr.User, error)
	// RoleMembers 返回应用角色（角色名）的当前成员。
	RoleMembers(ctx context.Context, app, role string) ([]uuid.UUID, error)
	// ManagerOf 返回用户的直属上级；没有时 ok = false。
	ManagerOf(ctx context.Context, userID uuid.UUID) (manager uuid.UUID, ok bool, err error)
	// DepartmentLeaderOf 返回用户主部门的负责人；没有时 ok = false。
	DepartmentLeaderOf(ctx context.Context, userID uuid.UUID) (leader uuid.UUID, ok bool, err error)
	// AppAdmins 返回 "需要应用管理者处理" 的通知对象：应用负责人与业务管理员（第 8.3.1 节）。
	AppAdmins(ctx context.Context, app string) ([]uuid.UUID, error)
	// PlatformAdmins 返回 platform_admin 的成员。
	PlatformAdmins(ctx context.Context) ([]uuid.UUID, error)
	// IsAppAdmin 报告用户能否做审批与流程运维（查看全部审批实例、指定审批人、取消流程、管理他人的后台任务）：
	// 应用负责人或业务管理员（第 8.3.1 节）。
	IsAppAdmin(ctx context.Context, app string, userID uuid.UUID) (bool, error)

	// 以下为组织审批人与委托（ADR-072、075）；读取 platform 的岗位、汇报线、部门与委托表。
	// ManagerChain 返回用户的逐级上级（直属上级在前，含职级），最多 max 级；汇报线成环时在重复处停止。
	ManagerChain(ctx context.Context, userID uuid.UUID, max int) ([]OrgUser, error)
	// DepartmentLeaders 返回部门负责人，再向上逐级取上级部门的负责人（本部门在前），最多 max 个部门；没有负责人的部门跳过。
	DepartmentLeaders(ctx context.Context, deptID string, max int) ([]OrgUser, error)
	// DepartmentSupervisor 返回部门的分管领导；没有时 ok = false。
	DepartmentSupervisor(ctx context.Context, deptID string) (user uuid.UUID, ok bool, err error)
	// PositionHolders 返回担任岗位 code 的有效用户；deptID 非空时只取该部门（includeChildren 含下级部门）。
	PositionHolders(ctx context.Context, code, deptID string, includeChildren bool) ([]uuid.UUID, error)
	// RoleInDepartment 返回应用角色 role 中按部门授予、授权范围覆盖 deptID 的成员：从 deptID 向上找，取最近一层。
	RoleInDepartment(ctx context.Context, app, role, deptID string) ([]uuid.UUID, error)
	// ActiveDelegate 返回用户在时刻 at 对应用 app（应用 key）有效的审批受托人；没有时 ok = false。委托不传递。
	ActiveDelegate(ctx context.Context, userID uuid.UUID, app string, at time.Time) (delegate uuid.UUID, ok bool, err error)
}

// Deps 是流程引擎的外部依赖，由 cmd/zeokeel 注入。
type Deps struct {
	DB           store.Beginner // zeokeel_runtime 连接池（worker 池或 runtime 池）
	Migrator     store.Beginner // migrator 池（分区维护）；可为空
	Defs         DefsSource
	Invoker      contract.Invoker
	Capabilities CapabilityInfo
	Directory    Directory
	// ApprovedCalls 执行审批通过的能力型调用（registry 实现，第 10.6.4 节）。
	ApprovedCalls ApprovedCallInvoker
	// ApprovalFinished 在审批实例结束为 rejected/withdrawn 后回调（事务提交后、尽力而为；用于 Agent 任务回灌拒绝结果）。
	ApprovalFinished func(ctx context.Context, app string, instanceID uuid.UUID, status string)
	// ConfirmCleanup 是确认清理钩子（cmd 注入 platform.CleanupConfirmations）：含 approved 超时的幂等恢复
	// （executed/failed + agent_result）与过期/24h 清理；生产必须注入（审计第十轮高 1：CleanupConfirmations 曾未接线，
	// 定时任务只跑 SQL confirmation_stuck 直接置 failed，丢失幂等恢复/agent_result）。
	ConfirmCleanup func(ctx context.Context) error
	// Transitions 执行审批通过的流转（data 实现，第 11.5.2 节第 4 条）。
	Transitions ApprovedTransitionRunner
	// Records 提供审批关联记录的摘要（data 实现）；可为空。
	Records RecordSummaries
	// Signer 签名审批列表的游标（平台签名密钥，用途 cursor）；为空时列表不返回 nextCursor，传入 cursor 返回 invalid_input。
	Signer CursorSigner
	Mailer Mailer // 可为空：不发邮件
	// HTTP 是出站客户端（Webhook、call: http、通知渠道）；为空时这些功能返回 unavailable。
	HTTP HTTPClient
	// Secrets 解密 Webhook 与连接器的密钥。
	Secrets SecretBox
	// Channels 提供通知渠道（企业微信、钉钉、飞书机器人，platform 实现）；可为空。
	Channels ChannelSource
	// IM、IMClients、PublicURL 用于个人工作通知（ADR-084）：IM 提供开启工作通知的企业微信 / 钉钉 / 飞书身份提供方
	// 与接收人的 im_user_id（platform 实现），IMClients 是厂商协议客户端，PublicURL 是站点地址（通知链接）。任一为空时不推送。
	IM        IMDirectory
	IMClients *imapi.Clients
	PublicURL string
	// EgressRetentionDays 是出网记录 platform.sandbox_egress 的保留天数（配置 runtime.egress.retention_days；
	// 0 取默认 180 天，低于 180 天按 180 天，ADR-525）。
	EgressRetentionDays int
	// MCP 执行流程的 call: mcp（federation 实现）；为空时 call: mcp 失败（unavailable）。
	MCP MCPCaller
	// Todos 写入平台待办索引（platform 实现，ADR-092）；为空时不同步待办。
	Todos TodoWriter
	// SLAFields 写回服务时限字段（data 实现，ADR-091）；为空时不写回。
	SLAFields SLAFieldWriter
	// Hooks 是由其他模块实现的内置定时任务。
	Hooks   SystemHooks
	Expr    *expr.Engine
	Scripts *script.Runner

	APIGroup     string
	DeploymentID string
	// ServerTZ 是 server.timezone（平台内置定时任务，第 11.6 节）。
	ServerTZ *time.Location
	Logger   *slog.Logger
	Now      func() time.Time
}

// Engine 是流程引擎：任务处理器、分发器、调度器、审批与能力。
type Engine struct {
	d          Deps
	sysMu      sync.Mutex
	extraTasks map[string]SystemTask
	extraSubs  []EventSubscriber
	q          *queue.DB
	prefix     string        // 反转组名
	ext        externalState // 入站与公开表单的进程内限流与计数（inbound.go）
}

// New 创建引擎。
func New(d Deps) (*Engine, error) {
	if d.DB == nil || d.Defs == nil {
		return nil, errors.New("workflow: DB 与 Defs 必须提供")
	}
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Expr == nil {
		d.Expr = expr.NewEngine(expr.EngineOptions{})
	}
	if d.Scripts == nil {
		d.Scripts = script.NewRunner(0)
	}
	if d.ServerTZ == nil {
		loc, err := time.LoadLocation("Asia/Shanghai")
		if err != nil {
			loc = time.UTC
		}
		d.ServerTZ = loc
	}
	e := &Engine{d: d, q: queue.NewDB(d.DB), prefix: EventTypePrefix(d.APIGroup)}
	e.AddSystemTask(SystemTask{Name: SLATickTask, Cron: "* * * * *", Run: e.SLATick})
	if d.Todos != nil {
		e.AddSystemTask(SystemTask{Name: TodoReconcileTask, Cron: "20 * * * *", Run: func(ctx context.Context) error {
			_, err := e.ReconcileTodos(ctx)
			return err
		}})
	}
	return e, nil
}

// Queue 返回任务队列的数据库操作。
func (e *Engine) Queue() *queue.DB { return e.q }

// Register 向 worker 登记引擎的任务处理器。
func (e *Engine) Register(w *queue.Worker) {
	w.Handle(KindWorkflowTrigger, queue.Handler{Run: e.handleTrigger})
	w.Handle(KindWorkflowListen, queue.Handler{Run: e.handleListen})
	w.Handle(KindWorkflowStep, queue.Handler{Run: e.handleStep, OnFinalFailure: e.stepExhausted})
	w.Handle(KindApprovalExecute, queue.Handler{Run: e.handleApprovalExecute, OnFinalFailure: e.approvalExecuteExhausted})
	w.Handle(KindNotifyDeliver, queue.Handler{Run: e.handleNotify})
	w.Handle(KindNotifyChannel, queue.Handler{Run: e.handleChannelPush})
	w.Handle(KindNotifyIM, queue.Handler{Run: e.handleIMPush})
	w.Handle(KindApprovalTimeout, queue.Handler{Run: e.handleApprovalTimeout})
	w.Handle(KindWebhookDeliver, queue.Handler{Run: e.handleWebhook, OnFinalFailure: e.webhookExhausted})
	w.Handle(KindSystemTask, queue.Handler{Run: e.handleSystemTask})
	w.Handle(KindTodoSync, queue.Handler{Run: e.handleTodoSync})
	w.Handle(KindSLAEval, queue.Handler{Run: e.handleSLAEval})
	w.Handle(KindSLARecalc, queue.Handler{Run: e.handleSLARecalc})
}

func decodePayload(j *queue.Job, v any) error {
	if err := json.Unmarshal(j.Payload, v); err != nil {
		return queue.Permanent(fmt.Errorf("任务 %s 的 payload 无效: %w", j.Kind, err))
	}
	return nil
}
