package platform

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// Agent 任务核心的纯状态机（第 20.3.4 节、ADR-153/154/165）。本文件不访问数据库：
// 状态与合法迁移、waiting_for 的 TTL 与格式、origin 的来源推导、回合/恢复点决策都在这里，
// 供 agent_task.go 的领域操作与后续调度器（Recover / Resume）复用。

// validationf 构造带格式化消息的 validation_failed 错误（字段级校验失败，第 5 章规则错误码）。
func validationf(field, reason, format string, args ...any) *contract.Error {
	msg := format
	if len(args) > 0 {
		msg = fmt.Sprintf(format, args...)
	}
	return validation(field, reason, msg)
}

// TaskState 是 agent_task.state 的取值（第 20.3.4 节）。
type TaskState string

const (
	TaskQueued          TaskState = "queued"
	TaskRunning         TaskState = "running"
	TaskWaitingUser     TaskState = "waiting_user"
	TaskWaitingApproval TaskState = "waiting_approval"
	TaskWaitingExternal TaskState = "waiting_external"
	TaskBlocked         TaskState = "blocked"
	TaskDone            TaskState = "done"
	TaskFailed          TaskState = "failed"
	TaskCancelled       TaskState = "cancelled"
)

// Valid 报告是否为状态机定义的状态。
func (s TaskState) Valid() bool {
	switch s {
	case TaskQueued, TaskRunning, TaskWaitingUser, TaskWaitingApproval, TaskWaitingExternal,
		TaskBlocked, TaskDone, TaskFailed, TaskCancelled:
		return true
	}
	return false
}

// IsTerminal 报告是否为终态（done / failed / cancelled）；终态不可逆（ADR-165）。
func (s TaskState) IsTerminal() bool {
	return s == TaskDone || s == TaskFailed || s == TaskCancelled
}

// IsWaiting 报告是否为 waiting_* 状态（必须带 waiting_for）。
func (s TaskState) IsWaiting() bool {
	return s == TaskWaitingUser || s == TaskWaitingApproval || s == TaskWaitingExternal
}

// IsActive 报告是否为已开始且未结束的任务（running / waiting_* / blocked）。
// 注意：同会话串行只约束「执行中」（running 且持有租约，ux_task_session_executing，ADR-201），不按本口径。
func (s TaskState) IsActive() bool {
	return s == TaskRunning || s.IsWaiting() || s == TaskBlocked
}

// TaskOrigin 是 agent_task.origin 的取值（第 14.16.1 节、第 20.4.5 节）。
type TaskOrigin string

const (
	TaskOriginUserDirective TaskOrigin = "user_directive"
	TaskOriginAutonomous    TaskOrigin = "autonomous"
)

// MessageSource 的 11 种取值（第 14.16.1 节）。只有 console_input 产生 user_directive。
const (
	SourceConsoleInput   = "console_input"
	SourceConsolePaste   = "console_paste"
	SourcePageContext    = "page_context"
	SourceMCPInbound     = "mcp_inbound"
	SourceInboundWebhook = "inbound_webhook"
	SourceInboundEmail   = "inbound_email"
	SourceIMMessage      = "im_message"
	SourceFileContent    = "file_content"
	SourceBrowserPage    = "browser_page"
	SourceSkillPrompt    = "skill_prompt"
	SourceScheduled      = "scheduled"
	// SourceRoutine：员工定时任务到点（或在定时任务页 "立即运行"）创建的任务（第 21.13 节，ADR-252）。
	SourceRoutine = "routine"
)

var messageSources = []string{
	SourceConsoleInput, SourceConsolePaste, SourcePageContext, SourceMCPInbound, SourceInboundWebhook,
	SourceInboundEmail, SourceIMMessage, SourceFileContent, SourceBrowserPage, SourceSkillPrompt, SourceScheduled,
	SourceSandboxOutput, SourceExternalTool, SourceRoutine,
}

// ValidMessageSource 报告是否为已登记的 MessageSource（未登记的来源无法写入 agent_task.source）。
func ValidMessageSource(s string) bool {
	return slices.Contains(messageSources, s)
}

// NormalizeSources 校验消息来源并去重（保持首次出现的顺序）。source 由接收入口写入，不由前端传值（第 14.16.1 节）。
func NormalizeSources(sources []string) ([]string, error) {
	if len(sources) == 0 {
		return nil, validationf("source", reasonRequired, "source 不能为空")
	}
	out := make([]string, 0, len(sources))
	for _, s := range sources {
		if !ValidMessageSource(s) {
			return nil, validationf("source", reasonInvalid, "未知的消息来源 %q（新入口须先在 14.16.1 登记）", s)
		}
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out, nil
}

// DeriveOrigin 按服务端来源推导 origin：只有唯一的 console_input 才是 user_directive；
// 其余来源（粘贴、页面上下文、IM、邮件、Webhook、文件、网页、Skill、定时、外部 MCP）以及混合来源一律 autonomous。
// 对应数据库约束 ck_task_origin_source：user_directive 只允许单元素 source。
func DeriveOrigin(sources []string) (TaskOrigin, error) {
	norm, err := NormalizeSources(sources)
	if err != nil {
		return "", err
	}
	if len(norm) == 1 && norm[0] == SourceConsoleInput {
		return TaskOriginUserDirective, nil
	}
	return TaskOriginAutonomous, nil
}

// TaskTrigger 是状态迁移的触发原因（写入 state_change 事件的 payload.trigger）。
type TaskTrigger string

const (
	TriggerClaim            TaskTrigger = "claim"             // queued → running（调度器取到 + 拿到 lease）
	TriggerAskUser          TaskTrigger = "ask_user"          // running → waiting_user
	TriggerNeedApproval     TaskTrigger = "need_approval"     // running → waiting_approval
	TriggerWaitExternal     TaskTrigger = "wait_external"     // running → waiting_external
	TriggerWaitResolved     TaskTrigger = "wait_resolved"     // waiting_* → running（事件到达 / 确认被拒绝）
	TriggerTimeout          TaskTrigger = "timeout"           // waiting_* → blocked（TTL 到期）
	TriggerStalled          TaskTrigger = "stalled"           // running → blocked（心跳超 2 分钟）
	TriggerIncompleteEffect TaskTrigger = "incomplete_effect" // running → blocked（崩溃恢复：有副作用无结果）
	TriggerRuntimeReset     TaskTrigger = "runtime_reset"     // running/waiting_* → blocked（重置环境）
	// TriggerBudgetExhausted：running → blocked（任务上限到达，已做收尾调用；员工点 "继续" 追加一份，ADR-308）。
	TriggerBudgetExhausted TaskTrigger = "budget_exhausted"
	TriggerComplete        TaskTrigger = "complete" // running → done
	TriggerFail            TaskTrigger = "fail"     // running → failed
	TriggerCancel          TaskTrigger = "cancel"   // 任意非终态 → cancelled
	TriggerContinue        TaskTrigger = "continue" // blocked → running（从检查点继续）/ queued（无检查点重来）
	// TriggerRecoverRestart 只出现在崩溃恢复事件中（running → queued：没有任何回合），不经通用迁移校验。
	TriggerRecoverRestart TaskTrigger = "recover_restart"
)

// 等待类型与 TTL（第 20.3.4 节，ADR-244、ADR-295）：user（追问、命令审批）8 小时；confirmation（本人确认）8 小时、
// approval（审批流，他人审批）24 小时，两者都对应 waiting_approval 状态；external 30 分钟（工具可在 waiting_for.ttl 声明覆盖，上限 24 小时）。
type WaitingType string

const (
	WaitingUser     WaitingType = "user"
	WaitingApproval WaitingType = "approval"
	WaitingExternal WaitingType = "external"
	// WaitingConfirmation 是本人确认（pending_confirmation）：员工自己在对话里确认/取消（ADR-295）。
	WaitingConfirmation WaitingType = "confirmation"

	WaitingUserTTL = 8 * time.Hour
	// WaitingConfirmationTTL 与 Agent 确认有效期（registry AgentConfirmationTTL）一致。
	WaitingConfirmationTTL = 8 * time.Hour
	WaitingApprovalTTL     = 24 * time.Hour
	WaitingExternalTTL     = 30 * time.Minute
	MaxWaitingTTL          = 24 * time.Hour

	maxWaitingIDLen = 200
)

// waitingExpiryLayout 是 waiting_for.expiresAt 落库的固定宽度 UTC 格式。
// 固定宽度使文本字典序与时间序一致，ix_task_waiting_expiry（表达式 waiting_for->>'expiresAt'）可直接用于到期扫描。
const waitingExpiryLayout = "2006-01-02T15:04:05.000000000Z"

// WaitingFor 是 agent_task.waiting_for 的结构：{type, id?, expiresAt}。
// 进入 waiting_* 必须带 waiting_for，离开时必须清空（数据库约束 ck_task_waiting）。
type WaitingFor struct {
	Type      WaitingType `json:"type"`
	ID        string      `json:"id,omitempty"`
	ExpiresAt time.Time   `json:"expiresAt"`
	// TTL 仅用于构造输入：ExpiresAt 为零时按 TTL（零值取默认 TTL）计算到期时间；不落库。
	TTL time.Duration `json:"-"`
}

type waitingForJSON struct {
	Type      WaitingType `json:"type"`
	ID        string      `json:"id,omitempty"`
	ExpiresAt string      `json:"expiresAt"`
}

// MarshalJSON 以固定宽度 UTC 格式输出 expiresAt（见 waitingExpiryLayout）。
func (w WaitingFor) MarshalJSON() ([]byte, error) {
	return json.Marshal(waitingForJSON{Type: w.Type, ID: w.ID, ExpiresAt: w.ExpiresAt.UTC().Format(waitingExpiryLayout)})
}

// UnmarshalJSON 兼容固定宽度与标准 RFC3339 时间串。
func (w *WaitingFor) UnmarshalJSON(b []byte) error {
	var raw waitingForJSON
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	w.Type, w.ID = raw.Type, raw.ID
	w.ExpiresAt = time.Time{}
	if raw.ExpiresAt != "" {
		t, err := time.Parse(time.RFC3339Nano, raw.ExpiresAt)
		if err != nil {
			return fmt.Errorf("解析 waiting_for.expiresAt: %w", err)
		}
		w.ExpiresAt = t
	}
	return nil
}

// Valid 报告等待类型是否合法。
func (t WaitingType) Valid() bool {
	return t == WaitingUser || t == WaitingApproval || t == WaitingExternal || t == WaitingConfirmation
}

// IsSelfConfirmation 报告等待的是否为本人确认（ADR-295；升级前的旧数据由迁移 0032 改写为 confirmation）。
func (w WaitingFor) IsSelfConfirmation() bool { return w.Type == WaitingConfirmation }

// WaitingTTL 返回等待类型的默认 TTL；未知类型报错。
func WaitingTTL(typ WaitingType) (time.Duration, error) {
	switch typ {
	case WaitingUser:
		return WaitingUserTTL, nil
	case WaitingApproval:
		return WaitingApprovalTTL, nil
	case WaitingConfirmation:
		return WaitingConfirmationTTL, nil
	case WaitingExternal:
		return WaitingExternalTTL, nil
	}
	return 0, validationf("waitingFor", reasonInvalid, "未知的等待类型 %q", typ)
}

// WaitingStateFor 返回等待类型对应的 waiting_* 状态。
func WaitingStateFor(typ WaitingType) (TaskState, error) {
	switch typ {
	case WaitingUser:
		return TaskWaitingUser, nil
	case WaitingApproval, WaitingConfirmation:
		return TaskWaitingApproval, nil
	case WaitingExternal:
		return TaskWaitingExternal, nil
	}
	return "", validationf("waitingFor", reasonInvalid, "未知的等待类型 %q", typ)
}

// WaitingTypeForState 返回 waiting_* 状态所需的 waiting_for.type；非 waiting 状态返回 false。
func WaitingTypeForState(s TaskState) (WaitingType, bool) {
	switch s {
	case TaskWaitingUser:
		return WaitingUser, true
	case TaskWaitingApproval:
		return WaitingApproval, true
	case TaskWaitingExternal:
		return WaitingExternal, true
	}
	return "", false
}

// maxWaitingForTTL 是某一等待状态允许的最大 TTL（显式 expiresAt 的上界）。
// 定时唤醒（wait_until，waiting_external 且 id = timer）上限 7 天（ADR-473）。
func maxWaitingForTTL(typ WaitingType, id string) time.Duration {
	if typ == WaitingExternal && id == agentTimerWaitID {
		return MaxTimerWaitTTL
	}
	if typ == WaitingApproval {
		return WaitingApprovalTTL
	}
	if typ == WaitingConfirmation {
		return WaitingConfirmationTTL
	}
	if typ == WaitingExternal {
		return MaxWaitingTTL
	}
	return WaitingUserTTL
}

func validateWaitingForShape(typ WaitingType, id string, expiresAt, now time.Time) error {
	if !typ.Valid() {
		return validationf("waitingFor", reasonInvalid, "未知的等待类型 %q", typ)
	}
	if utf8.RuneCountInString(id) > maxWaitingIDLen {
		return validationf("waitingFor.id", reasonInvalid, "waiting_for.id 不得超过 %d 个字符", maxWaitingIDLen)
	}
	if expiresAt.IsZero() {
		return validationf("waitingFor.expiresAt", reasonRequired, "waiting_for.expiresAt 必填")
	}
	if !expiresAt.After(now) {
		return validationf("waitingFor.expiresAt", reasonInvalid, "waiting_for.expiresAt 必须晚于当前时间")
	}
	if max := now.Add(maxWaitingForTTL(typ, id)); expiresAt.After(max) {
		return validationf("waitingFor.expiresAt", reasonInvalid, "等待 TTL 超过上限（%s 最多 %s）", typ, maxWaitingForTTL(typ, id))
	}
	return nil
}

// NewWaitingFor 构造 wait_for：ttl 为零时取该类型默认 TTL；仅 external 可覆盖 TTL，且不超过 24 小时（定时唤醒 7 天）。
func NewWaitingFor(typ WaitingType, id string, ttl time.Duration, now time.Time) (WaitingFor, error) {
	def, err := WaitingTTL(typ)
	if err != nil {
		return WaitingFor{}, err
	}
	if ttl < 0 {
		return WaitingFor{}, validationf("waitingFor.ttl", reasonInvalid, "等待 TTL 不能为负")
	}
	if ttl == 0 || ttl == def {
		ttl = def
	} else if typ != WaitingExternal {
		return WaitingFor{}, validationf("waitingFor.ttl", reasonInvalid, "只有 waiting_external 可以覆盖等待 TTL")
	}
	if ttl > maxWaitingForTTL(typ, id) {
		return WaitingFor{}, validationf("waitingFor.ttl", reasonInvalid, "等待 TTL 不得超过 %s", maxWaitingForTTL(typ, id))
	}
	w := WaitingFor{Type: typ, ID: id, ExpiresAt: now.Add(ttl)}
	if err := validateWaitingForShape(typ, id, w.ExpiresAt, now); err != nil {
		return WaitingFor{}, err
	}
	return w, nil
}

// NormalizeWaitingFor 在进入 waiting_* 前规整 waiting_for：ExpiresAt 为零时按 TTL/默认值补齐，
// 显式给出时校验在未来且不超过该类型 TTL 上限。ExpiresAt 与 TTL 不能同时给出。
func NormalizeWaitingFor(w *WaitingFor, now time.Time) (WaitingFor, error) {
	if w == nil {
		return WaitingFor{}, validationf("waitingFor", reasonRequired, "waiting_for 必填")
	}
	if !w.Type.Valid() {
		return WaitingFor{}, validationf("waitingFor", reasonInvalid, "未知的等待类型 %q", w.Type)
	}
	if w.ExpiresAt.IsZero() {
		if w.TTL < 0 {
			return WaitingFor{}, validationf("waitingFor.ttl", reasonInvalid, "等待 TTL 不能为负")
		}
		return NewWaitingFor(w.Type, w.ID, w.TTL, now)
	}
	if w.TTL != 0 {
		return WaitingFor{}, validationf("waitingFor", reasonInvalid, "waiting_for.expiresAt 与 ttl 只能给出一个")
	}
	if err := validateWaitingForShape(w.Type, w.ID, w.ExpiresAt, now); err != nil {
		return WaitingFor{}, err
	}
	return WaitingFor{Type: w.Type, ID: w.ID, ExpiresAt: w.ExpiresAt}, nil
}

// Expired 报告等待条件在 now 时刻是否已到期（到期时刻本身算到期）。
func (w WaitingFor) Expired(now time.Time) bool { return !w.ExpiresAt.After(now) }

// TaskError 是 agent_task.error 的结构：blocked / failed 必须带 reason。
type TaskError struct {
	Reason  string `json:"reason"`
	Message string `json:"message,omitempty"`
}

// 常见 error.reason（第 20.3.4、20.3.9 节）。
const (
	ReasonTimeout          = "timeout"
	ReasonStalled          = "stalled"
	ReasonIncompleteEffect = "incomplete_effect"
	ReasonRuntimeReset     = "runtime_reset"
	ReasonBudgetExhausted  = "budget_exhausted"
)

const (
	maxTaskErrorReasonLen  = 64
	maxTaskErrorMessageLen = 2000
)

// defaultTaskErrorMessage 为已知原因补一句业务语言说明（ADR-132：不向用户暴露内部词汇）。
func defaultTaskErrorMessage(reason string) string {
	switch reason {
	case ReasonTimeout:
		return "等待超时"
	case ReasonStalled:
		return "任务心跳超时"
	case ReasonIncompleteEffect:
		return "上一回合的操作可能已执行但结果未记录，请确认后继续"
	case ReasonRuntimeReset:
		return "运行环境已重置，请确认后继续"
	case ReasonBudgetExhausted:
		return "已达到单次任务的上限"
	}
	return ""
}

// CanTransition 报告 from → to 是否为第 20.3.4 节允许的状态迁移（不含 waiting_for / error 等附加字段约束）：
//
//	queued → running | cancelled
//	running → waiting_user | waiting_approval | waiting_external | blocked | done | failed | cancelled
//	waiting_* → running | blocked | cancelled
//	blocked → running | queued | cancelled（无检查点时退回 queued 重头开始）
//
// 终态不可逆；running → queued 只允许崩溃恢复（20.3.9，经 RecoverOrphanTask，不在此表内）。
func CanTransition(from, to TaskState) bool {
	switch from {
	case TaskQueued:
		return to == TaskRunning || to == TaskCancelled
	case TaskRunning:
		switch to {
		case TaskWaitingUser, TaskWaitingApproval, TaskWaitingExternal, TaskBlocked, TaskDone, TaskFailed, TaskCancelled:
			return true
		}
	case TaskWaitingUser, TaskWaitingApproval, TaskWaitingExternal:
		return to == TaskRunning || to == TaskBlocked || to == TaskCancelled
	case TaskBlocked:
		return to == TaskRunning || to == TaskQueued || to == TaskCancelled
	}
	return false
}

// TransitionRequest 是一次状态迁移的纯校验请求。Now 为零时用当前时间校验 waiting_for。
type TransitionRequest struct {
	From    TaskState
	To      TaskState
	Trigger TaskTrigger // 可选；给出时须与迁移及 error.reason 匹配
	Waiting *WaitingFor // 进入 waiting_* 必填；其余状态必须为空
	Err     *TaskError  // 进入 blocked / failed 必填；其余状态必须为空
	Now     time.Time
}

// ValidateTransition 校验一次状态迁移（第 20.3.4 节）：
//   - 非法迁移、终态上的任何操作、waiting_* 缺少/错配 waiting_for、blocked/failed 缺少 error、
//     非 waiting 状态带 waiting_for、非 blocked/failed 带 error、trigger 不匹配 → conflict；
//   - 未知状态、未知等待类型、未知 trigger、waiting_for 过期/超上限、error 字段超长 → validation_failed。
//
// 非法迁移一律返回 conflict 且不静默修正；领域层在返回前不会改动数据库状态。
func ValidateTransition(req TransitionRequest) error {
	now := req.Now
	if now.IsZero() {
		now = time.Now()
	}
	if !req.From.Valid() {
		return validationf("state", reasonInvalid, "未知的任务状态 %q", req.From)
	}
	if !req.To.Valid() {
		return validationf("state", reasonInvalid, "未知的任务状态 %q", req.To)
	}
	if !CanTransition(req.From, req.To) {
		if req.From.IsTerminal() {
			return contract.Errorf(contract.CodeConflict, "任务已处于终态（%s），不能迁移到 %s", req.From, req.To)
		}
		return contract.Errorf(contract.CodeConflict, "非法状态迁移：%s → %s", req.From, req.To)
	}

	// waiting_for：进入 waiting_* 必须带且类型一致；其余状态必须为空。
	if wantTyp, ok := WaitingTypeForState(req.To); ok {
		if req.Waiting == nil {
			return contract.Errorf(contract.CodeConflict, "进入 %s 必须提供 waiting_for", req.To)
		}
		if !req.Waiting.Type.Valid() {
			return validationf("waitingFor", reasonInvalid, "未知的等待类型 %q", req.Waiting.Type)
		}
		if req.Waiting.Type != wantTyp && !(wantTyp == WaitingApproval && req.Waiting.Type == WaitingConfirmation) {
			return contract.Errorf(contract.CodeConflict, "%s 的 waiting_for.type 必须为 %s，得到 %s", req.To, wantTyp, req.Waiting.Type)
		}
		if err := validateWaitingForShape(req.Waiting.Type, req.Waiting.ID, req.Waiting.ExpiresAt, now); err != nil {
			return err
		}
	} else if req.Waiting != nil {
		return contract.Errorf(contract.CodeConflict, "仅 waiting_* 状态可携带 waiting_for，%s 不得携带", req.To)
	}

	// error：仅 blocked / failed 可带且必须带非空 reason。
	if req.To == TaskBlocked || req.To == TaskFailed {
		if req.Err == nil || strings.TrimSpace(req.Err.Reason) == "" {
			return contract.Errorf(contract.CodeConflict, "进入 %s 必须提供 error.reason", req.To)
		}
		if utf8.RuneCountInString(req.Err.Reason) > maxTaskErrorReasonLen {
			return validationf("error.reason", reasonInvalid, "error.reason 不得超过 %d 个字符", maxTaskErrorReasonLen)
		}
		if utf8.RuneCountInString(req.Err.Message) > maxTaskErrorMessageLen {
			return validationf("error.message", reasonInvalid, "error.message 不得超过 %d 个字符", maxTaskErrorMessageLen)
		}
	} else if req.Err != nil {
		return contract.Errorf(contract.CodeConflict, "仅 blocked / failed 状态可携带 error，%s 不得携带", req.To)
	}

	if req.Trigger == "" {
		return nil
	}
	return validateTransitionTrigger(req)
}

// validateTransitionTrigger 校验 trigger 与 from/to、error.reason 的对应关系。
func validateTransitionTrigger(req TransitionRequest) error {
	mismatch := func() error {
		return contract.Errorf(contract.CodeConflict, "触发原因 %s 与迁移 %s → %s 不匹配", req.Trigger, req.From, req.To)
	}
	requireReason := func(want string) error {
		if req.Err == nil || req.Err.Reason != want {
			return contract.Errorf(contract.CodeConflict, "触发原因 %s 要求 error.reason 为 %s", req.Trigger, want)
		}
		return nil
	}
	switch req.Trigger {
	case TriggerClaim:
		if req.From != TaskQueued || req.To != TaskRunning {
			return mismatch()
		}
	case TriggerAskUser:
		if req.From != TaskRunning || req.To != TaskWaitingUser {
			return mismatch()
		}
	case TriggerNeedApproval:
		if req.From != TaskRunning || req.To != TaskWaitingApproval {
			return mismatch()
		}
	case TriggerWaitExternal:
		if req.From != TaskRunning || req.To != TaskWaitingExternal {
			return mismatch()
		}
	case TriggerWaitResolved:
		if !req.From.IsWaiting() || req.To != TaskRunning {
			return mismatch()
		}
	case TriggerTimeout:
		if !req.From.IsWaiting() || req.To != TaskBlocked {
			return mismatch()
		}
		return requireReason(ReasonTimeout)
	case TriggerStalled:
		if req.From != TaskRunning || req.To != TaskBlocked {
			return mismatch()
		}
		return requireReason(ReasonStalled)
	case TriggerIncompleteEffect:
		if req.From != TaskRunning || req.To != TaskBlocked {
			return mismatch()
		}
		return requireReason(ReasonIncompleteEffect)
	case TriggerRuntimeReset:
		if !(req.From == TaskRunning || req.From.IsWaiting()) || req.To != TaskBlocked {
			return mismatch()
		}
		return requireReason(ReasonRuntimeReset)
	case TriggerBudgetExhausted:
		if req.From != TaskRunning || req.To != TaskBlocked {
			return mismatch()
		}
		return requireReason(ReasonBudgetExhausted)
	case TriggerComplete:
		if req.From != TaskRunning || req.To != TaskDone {
			return mismatch()
		}
	case TriggerFail:
		if req.From != TaskRunning || req.To != TaskFailed {
			return mismatch()
		}
	case TriggerCancel:
		if req.From.IsTerminal() || req.To != TaskCancelled {
			return mismatch()
		}
	case TriggerContinue:
		if req.From != TaskBlocked || (req.To != TaskRunning && req.To != TaskQueued) {
			return mismatch()
		}
	default:
		return validationf("trigger", reasonInvalid, "未知的触发原因 %q", req.Trigger)
	}
	return nil
}

// TurnState 是 agent_turn_record.state 的取值（第 20.3.5 节）。
type TurnState string

const (
	TurnPending   TurnState = "pending"
	TurnStreaming TurnState = "streaming"
	TurnDone      TurnState = "done"
	TurnFailed    TurnState = "failed"
)

// Valid 报告是否为合法回合状态。
func (s TurnState) Valid() bool {
	return s == TurnPending || s == TurnStreaming || s == TurnDone || s == TurnFailed
}

// TurnToolCall 是 agent_turn_record.tool_calls 数组中的一项（本包约定的结构）。
// SideEffect 标记该调用是否可能产生外部副作用（写操作、沙箱执行、发邮件、建记录等）；
// Result 缺省或为 JSON null 表示工具结果尚未落库——崩溃恢复据此判断「有副作用无结果」，绝不自动重做。
type TurnToolCall struct {
	ID           string          `json:"id,omitempty"`           // 模型返回的 tool_call ID
	CapabilityID string          `json:"capabilityId,omitempty"` // 能力 ID（如 crm.customer.create）
	SideEffect   bool            `json:"sideEffect,omitempty"`   // 是否有外部副作用
	Result       json.RawMessage `json:"result,omitempty"`       // 工具结果；缺省或 null 表示尚未落库
}

// HasResult 报告工具结果是否已落库：缺省、空白与 JSON null 都算无结果；false / 0 / "" 是合法结果。
func (c TurnToolCall) HasResult() bool {
	b := bytes.TrimSpace(c.Result)
	return len(b) > 0 && !bytes.Equal(b, []byte("null"))
}

// TurnRecord 是 agent_turn_record 的领域视图（第 20.3.5 节）。
type TurnRecord struct {
	ID        uuid.UUID
	TaskID    uuid.UUID
	Seq       int
	State     TurnState
	Request   json.RawMessage
	Response  json.RawMessage
	ToolCalls []TurnToolCall
	Usage     json.RawMessage
	StartedAt time.Time
	EndedAt   *time.Time
}

// HasSideEffect 报告该回合是否已发起过可能产生外部副作用的工具调用。
func (t TurnRecord) HasSideEffect() bool {
	for _, c := range t.ToolCalls {
		if c.SideEffect {
			return true
		}
	}
	return false
}

// UnresolvedSideEffectIndex 返回第一条「有副作用但结果尚未落库」的工具调用下标；没有时返回 -1。
func (t TurnRecord) UnresolvedSideEffectIndex() int {
	for i, c := range t.ToolCalls {
		if c.SideEffect && !c.HasResult() {
			return i
		}
	}
	return -1
}

// HasUnresolvedSideEffect 报告是否存在「有副作用但结果尚未落库」的工具调用。
func (t TurnRecord) HasUnresolvedSideEffect() bool { return t.UnresolvedSideEffectIndex() >= 0 }

// jsonResultPresent 报告 resolved 是否给出了有效结果（空或 JSON null 都视为未查到）。
func jsonResultPresent(raw json.RawMessage) bool {
	b := bytes.TrimSpace(raw)
	return len(b) > 0 && !bytes.Equal(b, []byte("null")) && json.Valid(b)
}

// ResumePlan 是 blocked 任务「继续」的纯决策结果（第 20.3.4 节「检查点与恢复点」）。
type ResumePlan struct {
	To                TaskState // running：从检查点继续；queued：尚无检查点，重头开始
	CheckpointTurnSeq int       // 最新检查点回合序号；无检查点为 0
	ResumeFromTurn    int       // 下一个执行的回合序号：checkpoint + 1；重头开始时为 1
	Restarted         bool      // true 表示退回 queued 从第 1 回合重来
}

// PlanResume 决定 blocked 任务的恢复点（第 20.3.4、20.3.9 节）：
//   - 仅 blocked 可继续；其他状态（含终态）返回 conflict；
//   - 取最新检查点 N，从 N+1 回合继续；无检查点（N = 0）退回 queued 重头开始；
//   - 任意回合（含检查点所在回合与更早回合）存在「有副作用且结果未记录」→ conflict，不能自动重做；
//   - 检查点之后存在已完成回合（检查点落后）→ conflict；
//   - 检查点之后存在未完成但含任何副作用（即使结果已记录）的回合 → conflict（B2：结果未进检查点，重放会重复执行）。
//
// turns 为任务的全部回合记录（顺序不限，内部按 seq 排序）；未记录副作用检查覆盖全部回合，
// 已完成回合检查只针对 seq > checkpointTurnSeq 的回合。
func PlanResume(state TaskState, checkpointTurnSeq int, turns []TurnRecord) (ResumePlan, error) {
	if !state.Valid() {
		return ResumePlan{}, validationf("state", reasonInvalid, "未知的任务状态 %q", state)
	}
	if state.IsTerminal() {
		return ResumePlan{}, contract.Errorf(contract.CodeConflict, "任务已处于终态（%s），不能继续", state)
	}
	if state != TaskBlocked {
		return ResumePlan{}, contract.Errorf(contract.CodeConflict, "仅 blocked 状态的任务可以继续，当前为 %s", state)
	}
	if checkpointTurnSeq < 0 {
		return ResumePlan{}, validationf("checkpointTurnSeq", reasonInvalid, "检查点回合序号不能为负")
	}
	ordered := slices.Clone(turns)
	slices.SortFunc(ordered, func(a, b TurnRecord) int { return a.Seq - b.Seq })
	for _, t := range ordered {
		// 任何回合（包括检查点所在的回合与更早回合）存在未记录结果的副作用，都不能自动继续。
		if t.HasUnresolvedSideEffect() {
			return ResumePlan{}, contract.Errorf(contract.CodeConflict,
				"第 %d 回合有副作用但结果未记录，不能自动重做；请先确认执行结果", t.Seq)
		}
		if t.Seq <= checkpointTurnSeq {
			continue
		}
		if t.State == TurnDone {
			return ResumePlan{}, contract.Errorf(contract.CodeConflict,
				"最新检查点（第 %d 回合）落后于已完成的第 %d 回合，无法安全确定恢复点", checkpointTurnSeq, t.Seq)
		}
		// 检查点之后未完成但已发起副作用（即使结果已记录）：结果未进入检查点上下文，从旧检查点重放会重复执行（审计 B2）。
		if t.HasSideEffect() {
			return ResumePlan{}, contract.Errorf(contract.CodeConflict,
				"最新检查点（第 %d 回合）之后存在含副作用但未完成的第 %d 回合，结果可能已落库，不能自动重放；请确认执行结果", checkpointTurnSeq, t.Seq)
		}
	}
	if checkpointTurnSeq == 0 {
		return ResumePlan{To: TaskQueued, CheckpointTurnSeq: 0, ResumeFromTurn: 1, Restarted: true}, nil
	}
	return ResumePlan{To: TaskRunning, CheckpointTurnSeq: checkpointTurnSeq, ResumeFromTurn: checkpointTurnSeq + 1}, nil
}

// OrphanRecoveryAction 是崩溃恢复（第 20.3.9 节）对 state=running 且租约过期的孤儿任务的动作。
type OrphanRecoveryAction string

const (
	OrphanRecoverToQueued  OrphanRecoveryAction = "queued"  // 没有回合：退回队列重头开始
	OrphanRecoverToRunning OrphanRecoveryAction = "running" // 回到 running（可补写幂等结果）
	OrphanRecoverToBlocked OrphanRecoveryAction = "blocked" // 有副作用无结果：blocked(incomplete_effect)
)

// OrphanRecovery 是孤儿任务的崩溃恢复决策（第 20.3.9 节）。
type OrphanRecovery struct {
	Action            OrphanRecoveryAction
	Err               *TaskError // Action = blocked 时为 {reason: incomplete_effect}
	ResolvedTurnSeq   int        // Action = running 且补写幂等结果时，对应回合 seq；否则 0
	ResolvedCallIndex int        // Action = running 且补写幂等结果时，对应 ToolCalls 下标；否则 -1
	ResolvedCallID    string     // 对应工具调用 ID（若有）
}

// PlanOrphanRecovery 按第 20.3.9 节决定 state=running 且租约过期的任务如何恢复。
// 为避免只看最后一回合而漏掉更早回合的未决副作用，本函数检查任务的**全部回合**：
//   - 没有回合 → 退回 queued；
//   - 存在多个未完成回合（pending / streaming）或未知回合状态 → blocked；
//   - 任意未完成回合含「有副作用且结果已记录」→ blocked（B2：结果未进检查点，自动 running 会重放）；
//   - 任意回合存在「有副作用且结果未记录」：
//     · 只有一条未决且 resolved 给出可查到的幂等结果 → running 并补写结果（运行时随后 B2 复核仍会转 blocked，只补结果不继续）；
//     · 否则 → blocked（error.reason = incomplete_effect），不自动重做；
//   - 否则 → running（保持 running，交给调度器处理或开始下一回合）。
//
// resolved 只用于补写唯一一条未决副作用调用的结果；存在多条未决时仍 blocked。
func PlanOrphanRecovery(turns []TurnRecord, resolved json.RawMessage) OrphanRecovery {
	if len(turns) == 0 {
		return OrphanRecovery{Action: OrphanRecoverToQueued, ResolvedCallIndex: -1}
	}
	blocked := func(msg string) OrphanRecovery {
		if msg == "" {
			msg = defaultTaskErrorMessage(ReasonIncompleteEffect)
		}
		return OrphanRecovery{
			Action:            OrphanRecoverToBlocked,
			Err:               &TaskError{Reason: ReasonIncompleteEffect, Message: msg},
			ResolvedCallIndex: -1,
		}
	}
	ordered := slices.Clone(turns)
	slices.SortFunc(ordered, func(a, b TurnRecord) int { return a.Seq - b.Seq })
	active := 0
	type pendingEffect struct {
		turnSeq int
		idx     int
		callID  string
	}
	var unresolved []pendingEffect
	recordedEffect := false
	for _, t := range ordered {
		if !t.State.Valid() {
			return blocked("任务存在未知状态的回合，无法自动恢复")
		}
		if t.State == TurnPending || t.State == TurnStreaming {
			active++
		}
		for i, c := range t.ToolCalls {
			if c.SideEffect && !c.HasResult() {
				unresolved = append(unresolved, pendingEffect{turnSeq: t.Seq, idx: i, callID: c.ID})
			}
			// 未完成回合里已有结果的副作用：结果未进入检查点，自动恢复为 running 后重放会重复执行（审计 B2）。
			if t.State != TurnDone && c.SideEffect && c.HasResult() {
				recordedEffect = true
			}
		}
	}
	if recordedEffect {
		return blocked("任务存在含副作用且结果已记录但未完成的回合，不能自动重放；请确认执行结果")
	}
	if active > 1 {
		return blocked("任务存在多个未完成回合，无法自动确定恢复点")
	}
	if len(unresolved) > 0 {
		if len(unresolved) == 1 && jsonResultPresent(resolved) {
			u := unresolved[0]
			return OrphanRecovery{Action: OrphanRecoverToRunning, ResolvedTurnSeq: u.turnSeq, ResolvedCallIndex: u.idx, ResolvedCallID: u.callID}
		}
		return blocked("")
	}
	return OrphanRecovery{Action: OrphanRecoverToRunning, ResolvedCallIndex: -1}
}
