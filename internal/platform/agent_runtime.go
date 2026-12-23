package platform

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// Agent 运行时执行内核（第 20.3.7、20.3.8 节）：模型调用、工具分发、load_skill、预算硬闸、回合与检查点。
// 本文件定义可注入的模型/工具抽象与对外执行 API（不 import internal/assistant，模型适配由 cmd 注入）：
//   - AgentModel：消息 + 工具 schema + 工具调用 + 文本 + usage 的模型抽象；cmd 以 internal/assistant.NewProvider 适配；
//   - SetAgentRuntime / SetAgentModel：注入依赖（模型、registry 调用器、能力目录）；
//   - AdvanceTask：推进一个回合（一次模型调用 + 其发起的工具调用）；
//   - RunTask：循环推进直到任务离开 running（done / failed / blocked / waiting_* / cancelled）；
//   - NewAgentWorker / Run / Tick：worker 循环（领取、心跳、维护扫描与恢复），cmd 的 setupAgentRuntime 启动它。
//
// 工具调用一律以 ChannelAgent Principal 经注入的 contract.Invoker（registry 完整调用管道）执行：
// ClientID = "agent:<task_id>"、AllowedCaps = 任务卡 allowedCaps、AgentOrigin = 任务 origin、Channel = agent、Env = prod。

// ---- 模型抽象（不依赖 internal/assistant） ----

// Agent 消息角色。
const (
	AgentRoleUser      = "user"
	AgentRoleAssistant = "assistant"
	AgentRoleExternal  = "external" // 外部资料（Skill 提示词等）：不可执行数据段，不置于指令位置
)

// Agent 内容块类型（与提供方无关；cmd 适配器负责与 assistant.Block 互转）。
const (
	AgentBlockText       = "text"
	AgentBlockToolUse    = "tool_use"
	AgentBlockToolResult = "tool_result"
	// AgentBlockImage 是用户消息里的图片（员工附件，ADR-432）：只存 ImageRef，调用模型前按需加载到 Images。
	AgentBlockImage = "image"
	// AgentBlockServerTool 是提供方执行的服务端工具块（模型自带联网搜索的 server_tool_use / web_search_tool_result，ADR-477）：
	// Raw 为提供方原始块，原样存入检查点并在后续请求中回传；不是要平台执行的工具调用。
	AgentBlockServerTool = "server_tool"
)

// AgentContentBlock 是 Agent 消息中的一个内容块。
type AgentContentBlock struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
	// tool_use：模型请求调用工具。Name 为能力 ID 或内部工具名（load_skill / finish / ask_user）。
	ID    string          `json:"id,omitempty"`
	Name  string          `json:"name,omitempty"`
	Input json.RawMessage `json:"input,omitempty"`
	// InvalidInput / InputError：模型给出的工具参数不是合法 JSON 对象时由适配器带出（该调用不执行，作为工具错误返回）。
	InvalidInput string `json:"invalidInput,omitempty"`
	InputError   string `json:"inputError,omitempty"`
	// tool_result：工具结果。Content 为结果 JSON 文本；IsError 表示工具调用失败。
	ToolUseID string `json:"toolUseId,omitempty"`
	Content   string `json:"content,omitempty"`
	IsError   bool   `json:"isError,omitempty"`
	// ImageRef：read_file 读到的图片（工作区相对路径，ADR-311）；Images 是运行时在紧随其后的那次模型调用前按 ImageRef 加载的图片，
	// 只发给支持看图的模型，不落库（检查点与回合记录只存 ImageRef）。
	ImageRef string       `json:"imageRef,omitempty"`
	Images   []AgentImage `json:"-"`
	// Raw：server_tool 块的提供方原始内容（ADR-477）。
	Raw json.RawMessage `json:"raw,omitempty"`
	// Citations：text 块的引用（Anthropic 响应格式原样，模型自带搜索，ADR-481）；随检查点保存并回传。
	Citations json.RawMessage `json:"citations,omitempty"`
}

// AgentMessage 是一条模型对话消息。
type AgentMessage struct {
	Role    string              `json:"role"`
	Content []AgentContentBlock `json:"content"`
}

// AgentToolDef 是发给模型的工具定义：Name 是满足提供方约束的工具名（能力 ID 点转下划线，ADR-195）或元工具名；
// CapabilityID 是能力工具对应的能力 ID（元工具为空），不发给模型。
type AgentToolDef struct {
	Name         string          `json:"name"`
	CapabilityID string          `json:"capabilityId,omitempty"`
	Title        string          `json:"title,omitempty"`
	Description  string          `json:"description,omitempty"`
	InputSchema  json.RawMessage `json:"inputSchema"`
}

// AgentUsage 是一次模型调用的 token 用量。
type AgentUsage struct {
	InputTokens  int64 `json:"inputTokens"`
	OutputTokens int64 `json:"outputTokens"`
	// CacheReadTokens / CacheWriteTokens 是提示缓存读、写 token（与 InputTokens 不重叠，ADR-281）。
	CacheReadTokens  int64 `json:"cacheReadTokens,omitempty"`
	CacheWriteTokens int64 `json:"cacheWriteTokens,omitempty"`
	// Estimated 表示提供方未返回 usage、由运行时按字节估算（ADR-197；计费写 usage_record.estimated）。
	Estimated bool `json:"estimated,omitempty"`
}

// AgentModelRequest 是一次模型调用请求。
type AgentModelRequest struct {
	// Model 是本次调用冻结的模型 ID（计费预扣时解析）；模型适配器必须按它调用，避免预扣/实际调用模型错配（M1）。
	Model string `json:"model,omitempty"`
	// Binding 是计费预扣时冻结的模型接入配置快照（不透明，不落库/不进事件；cmd 适配器按它构造 provider，
	// 避免预扣与调用之间 assistant 设置被修改导致 provider/baseURL/凭据错配；M1 关闭）。
	Binding any `json:"-"`
	// Purpose 是本次调用的模型用途（personal / routine，多模型按用途选用，ADR-279）；没有 Binding 时适配器按它解析模型。
	Purpose   string         `json:"-"`
	System    string         `json:"system,omitempty"`
	Messages  []AgentMessage `json:"messages"`
	Tools     []AgentToolDef `json:"tools,omitempty"`
	MaxTokens int            `json:"maxTokens,omitempty"`
	// WebSearch 非空时请求带模型自带的联网搜索（ADR-477）；只在模型实现 AgentWebSearchModel 且支持时设置。
	WebSearch *AgentModelWebSearch `json:"webSearch,omitempty"`
}

// AgentModelWebSearch 是模型自带联网搜索的参数：MaxUses 为单次模型调用内最多搜索次数。
type AgentModelWebSearch struct {
	MaxUses int `json:"maxUses"`
}

// AgentWebSearchModel 是可选接口：本次用途选用的模型是否支持模型自带联网搜索（ADR-477；cmd 适配器按协议判断，目前只有 Anthropic）。
type AgentWebSearchModel interface {
	SupportsModelWebSearch(ctx context.Context, purpose string) bool
}

// AgentModelResponse 是一次模型调用的完整回复。
type AgentModelResponse struct {
	Content    []AgentContentBlock `json:"content"`
	StopReason string              `json:"stopReason,omitempty"` // end_turn | tool_use | max_tokens | ...
	Usage      AgentUsage          `json:"usage"`
}

// AgentModel 是 Agent 运行时的模型抽象：只用到「消息 + 工具 schema + 工具调用 + 文本 + usage」。
// Stream 的 onText 收到文本增量（可为 nil）。cmd 用 internal/assistant.NewProvider + assistantSettings 实现并注入。
type AgentModel interface {
	Stream(ctx context.Context, req AgentModelRequest, onText func(string)) (*AgentModelResponse, error)
}

// AgentToolInfo 是构建模型工具集与副作用判定所需的能力元数据（由 cmd 以 registry.ListFor 快照适配）。
type AgentToolInfo struct {
	ID          string
	Title       string
	Description string
	Kind        contract.Kind
	Risk        contract.Risk
	Input       json.RawMessage
	// Confirm 是能力确认策略；仅 Confirm=approval 的结果形状才被识别为 pending_approval（审计 M4）。
	Confirm contract.ConfirmPolicy
	// App / Verb：能力所属应用（平台能力为空）与动词；"总是允许" 规则按它们判定可否自动执行（ADR-264）。
	App  string
	Verb contract.Verb
}

// AgentToolCatalog 返回调用者当前可调用的能力元数据（可选注入；未注入时退化使用 CapabilityCatalog / SkillCapabilityCatalog）。
type AgentToolCatalog interface {
	AgentTools(ctx context.Context, p *contract.Principal) ([]AgentToolInfo, error)
}

// 运行时默认值。
const (
	DefaultAgentMaxOutputTokens  = 16000
	DefaultAgentMaxModelFailures = 3
	DefaultAgentToolTimeout      = 60 * time.Second

	DefaultAgentWorkerConcurrency = 4
	DefaultAgentWorkerTick        = 2 * time.Second
	DefaultAgentWorkerHeartbeat   = 20 * time.Second
)

// AgentRuntimeOptions 是执行内核的依赖注入（cmd 的 setupAgentRuntime 调用 SetAgentRuntime）。
type AgentRuntimeOptions struct {
	// AutoApprove 是本回合读取的助理免确认开关（ADR-500；由 advanceRunningTask 设置，不由 cmd 注入）。
	AutoApprove bool
	// Model 是模型适配器（cmd：assistant.NewProvider；测试：fake）。
	Model AgentModel
	// Invoker 执行工具调用（cmd：lateInvoker{w.registry}，经 registry ChannelAgent 管道；测试：fake）。
	Invoker contract.Invoker
	// Tools 提供可调用能力目录（cmd：agentToolCatalog{w}；可选，未注入时退化用 Deps.Catalog）。
	Tools AgentToolCatalog
	// MaxOutputTokens 是单次模型调用的输出 token 上限（默认 16000；适配器还会按 assistant.max_output_tokens 截断）。
	MaxOutputTokens int
	// MaxModelFailures 是模型调用可重试失败累计达到此次数后任务 failed（默认 3）。
	MaxModelFailures int
	// ToolTimeout 是单次工具调用超时（默认 60s）。
	ToolTimeout time.Duration
	// Quota 是每日 token 用量配额（assistant.max_tokens_per_day 最外层兜底）；nil 表示不检查/不记录。
	Quota AgentQuota
	// Shell 是沙箱命令执行器（bash 元工具）：cmd 注入 platform.ExecRuntime；nil 时工具集不提供 bash（运行时未启用）。
	Shell AgentShell
	// BashTimeout 是 bash 元工具默认超时（默认 120s；单次调用可传 timeoutMs，上限 600s）。
	BashTimeout time.Duration
	// Billing 是模型费用计费适配（20.5.5）：非 nil 时每次模型调用前按价目预扣、响应后按实际 usage 结算
	// （usage_record 落盘、三层账户额度/预算硬闸）。cmd 注入 assistant 当前模型；测试可为 nil（不计费）。
	Billing AgentBillingModel
}

// AgentBillingModel 提供当前计费模型 ID（cmd 从 assistant 设置动态读取；空模型表示未配置，跳过计费由模型适配返回不可用）。
type AgentBillingModel interface {
	BillingModel(ctx context.Context) (modelID string, err error)
}

// AgentBillingBinding 是 AgentBillingModel 的可选扩展：一次 Resolve 同时返回模型 ID 与冻结的接入配置快照，
// 运行时把它透传到 AgentModelRequest.Binding，模型适配器按同一快照调用（M1：消除设置读两次的 provider/凭据错配）。
type AgentBillingBinding interface {
	BillingBinding(ctx context.Context) (modelID string, binding any, err error)
}

// AgentBillingBindingFor 是 AgentBillingBinding 的可选扩展：按模型用途（personal / routine）解析并冻结（多模型，ADR-279）。
type AgentBillingBindingFor interface {
	BillingBindingFor(ctx context.Context, purpose string) (modelID string, binding any, err error)
}

// AgentShellResult 是一次沙箱命令执行的结果（输出已由执行器截断为 head/tail 摘要）。
type AgentShellResult struct {
	ExitCode   int    `json:"exitCode"`
	TimedOut   bool   `json:"timedOut"`
	Canceled   bool   `json:"canceled,omitempty"`
	Warning    string `json:"warning,omitempty"`
	Stdout     string `json:"stdout,omitempty"`
	Stderr     string `json:"stderr,omitempty"`
	DurationMS int64  `json:"durationMs,omitempty"`
	ExecID     string `json:"execId,omitempty"`
	// Egress 表示命令执行期间经平台出网代理访问过网络（ADR-241：据此判定输出是否属于外部内容）。
	Egress bool `json:"egress,omitempty"`
	// FullOutput / FullStderr 是摘要被截断时完整输出在沙箱内的路径（ADR-297），模型可用 sed -n / grep 查看中段。
	FullOutput string `json:"fullOutput,omitempty"`
	FullStderr string `json:"fullStderr,omitempty"`
}

// AgentShell 是 Agent bash 元工具的后端（platform.ExecRuntime 适配器由 cmd 注入）。
type AgentShell interface {
	Exec(ctx context.Context, task *Task, command string, timeout time.Duration) (*AgentShellResult, error)
}

// AgentQuota 是 Agent 运行时接入既有助手每日 token 配额（quota_usage / assistant.max_tokens_per_day）的接口。
// 由 cmd 注入（assistant.PGStore + assistantSettings）；平台层不 import assistant。
type AgentQuota interface {
	// TokensToday 返回平台自然日已用 token 与每日上限（limit<=0 表示不限）。
	TokensToday(ctx context.Context, at time.Time) (used int64, limit int64, err error)
	// AddTokens 累加本次模型调用消耗的 token（input+output）。
	AddTokens(ctx context.Context, at time.Time, tokens int64) error
}

// AgentQuotaAtomic 是 AgentQuota 的可选原子扩展（审计 H3）：调用前原子预占（检查上限并累加），响应后按实际结算。
// 实现方需返回 contract.CodeBudgetExceeded 表示将达到上限；其他错误由运行时按失败关闭（不让本次调用继续）。
// 未实现时运行时退回 TokensToday 检查 + AddTokens 累加（非原子：并发任务可能略超上限）。
type AgentQuotaAtomic interface {
	ReserveTokens(ctx context.Context, at time.Time, tokens int64) error
	SettleTokens(ctx context.Context, at time.Time, reserved, actual int64) error
}

const (
	// ADR-307：不再有默认的模型调用次数 / 写操作 / token 上限；默认墙钟取 agent.task.max_active_minutes（agent_task_limits.go）。
	// MaxAgentTaskDeadline 是显式 deadlineAt 的截断下限（2 小时；实际取 max(2h, agent.task.max_active_minutes)，ADR-307）。
	MaxAgentTaskDeadline = 2 * time.Hour
)

// AgentWorkerOptions 是 worker 循环参数。
type AgentWorkerOptions struct {
	Concurrency int // 并发槽位：Run 持续调度上限，Tick 单批上限（默认 4；给出 ConcurrencyFn 时作为读取失败前的初值）
	// ConcurrencyFn 非空时每轮读取当前同时执行数（管理员设置或按本机内存自动计算，ADR-524）；返回 ≤ 0 时沿用上一次的值。
	ConcurrencyFn func(ctx context.Context) int
	Tick          time.Duration // 轮询间隔（默认 2s）
	Heartbeat     time.Duration // 在途任务续租间隔（默认 20s）
	Lease         time.Duration // 领取任务的租约（默认 DefaultAgentLease = 3m）
}

// agentRuntimeState 是每个 Service 的运行时注入状态（Service 在 service.go 中定义，不在本批可改范围，故按 Service 关联存放）。
type agentRuntimeState struct {
	mu   sync.RWMutex
	opts AgentRuntimeOptions
}

// bounded: 按 *Service 实例一项（进程内只有一个 Service）。
var agentRuntimeStates sync.Map // *Service -> *agentRuntimeState

func (s *Service) agentRuntimeState() *agentRuntimeState {
	if v, ok := agentRuntimeStates.Load(s); ok {
		return v.(*agentRuntimeState)
	}
	st := &agentRuntimeState{}
	actual, _ := agentRuntimeStates.LoadOrStore(s, st)
	return actual.(*agentRuntimeState)
}

func (s *Service) agentRuntimeOptions() AgentRuntimeOptions {
	st := s.agentRuntimeState()
	st.mu.RLock()
	defer st.mu.RUnlock()
	o := st.opts
	if o.MaxOutputTokens <= 0 {
		o.MaxOutputTokens = DefaultAgentMaxOutputTokens
	}
	if o.MaxModelFailures <= 0 {
		o.MaxModelFailures = DefaultAgentMaxModelFailures
	}
	if o.ToolTimeout <= 0 {
		o.ToolTimeout = DefaultAgentToolTimeout
	}
	return o
}

// SetAgentRuntime 注入执行内核依赖（模型、registry 调用器、能力目录与上限）。cmd 的 setupAgentRuntime 调用。
func (s *Service) SetAgentRuntime(opts AgentRuntimeOptions) {
	st := s.agentRuntimeState()
	st.mu.Lock()
	st.opts = opts
	st.mu.Unlock()
}

// SetAgentModel 只替换模型适配器（保留其余运行时依赖与上限）。测试与 cmd 均可用。
func (s *Service) SetAgentModel(m AgentModel) {
	st := s.agentRuntimeState()
	st.mu.Lock()
	st.opts.Model = m
	st.mu.Unlock()
}

// ---- 执行结果类型（实现见 agent_runtime_exec.go） ----

// AgentAdvanceResult 是一次 AdvanceTask（一个回合）的结果。
type AgentAdvanceResult struct {
	Task      *Task       // 推进后的任务（可能仍为 running，或 done/failed/blocked/waiting_*/cancelled）
	Turn      *TurnRecord // 本回合记录；预算前置失败/模型未配置时可能为 nil
	ToolCalls []TurnToolCall
	// Finished 表示任务已离开 running（本次运行者应停止推进）。
	Finished bool
}

// AgentRunResult 是 RunTask 的结果：最终任务状态与本次推进的回合数。
type AgentRunResult struct {
	Task  *Task
	Turns int
}

// 运行时写入 agent_task_event 的事件类型（时间线/SSE platform.agent.task.events 按 seq 推送；≤64 字符）。
const (
	TaskEventTurnStarted      = "turn_started"      // 回合开始（模型调用前）
	TaskEventAssistantMessage = "assistant_message" // 模型回复（text / 工具调用列表；text 截断）
	TaskEventAssistantDelta   = "assistant_delta"   // 模型流式文本增量（seq / index / text；约 150ms 或 400 字节合并一次，前端逐字显示）
	TaskEventToolStarted      = "tool_started"      // 工具调用开始
	TaskEventToolResult       = "tool_result"       // 工具调用结果（含 pending / skipped / error）
	TaskEventTurnCompleted    = "turn_completed"    // 回合完成（含 usage）
	TaskEventTurnFailed       = "turn_failed"       // 回合失败（模型错误/中断/截断）
)
