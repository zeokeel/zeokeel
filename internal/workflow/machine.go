package workflow

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/open-workflow-specification/sdk-go/v4/model"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/expr"
)

// 流程实例状态（第 11.4.1 节）。
const (
	FlowRunning   = "running"
	FlowWaiting   = "waiting"
	FlowCompleted = "completed"
	FlowFaulted   = "faulted"
	FlowCancelled = "cancelled"
)

// 每次推进的让出阈值（第 11.4.2 节）。
const (
	yieldTasks = 50
	yieldAfter = 5 * time.Second
)

// FlowError 是 Open Workflow 错误（RFC 7807 风格），code 为平台错误码（第 10.5.1 节）。
type FlowError struct {
	Type     string `json:"type"`
	Status   int    `json:"status"`
	Title    string `json:"title,omitempty"`
	Detail   string `json:"detail,omitempty"`
	Instance string `json:"instance,omitempty"`
	Code     string `json:"code,omitempty"`
	// Fields 是能力返回的字段级错误（ADR-505）：流程运行页据此显示是哪个参数不对。
	Fields []contract.FieldError `json:"fields,omitempty"`
}

func (e *FlowError) Error() string { return fmt.Sprintf("%s: %s", e.Title, e.Detail) }

func (e *FlowError) asMap() map[string]any {
	m, _ := normalizeJSON(e).(map[string]any)
	return m
}

func flowErr(typ string, status int, title, detail string) *FlowError {
	return &FlowError{Type: typ, Status: status, Title: title, Detail: detail}
}

// errorFromCall 把能力调用错误映射为流程错误。
func errorFromCall(err error) *FlowError {
	ce := contract.AsError(err)
	typ := model.ErrorTypeRuntime
	switch ce.Code {
	case contract.CodeForbidden, contract.CodeInsufficientScope, contract.CodeConfirmationUnavailable:
		typ = model.ErrorTypeAuthorization
	case contract.CodeUnauthenticated:
		typ = model.ErrorTypeAuthentication
	case contract.CodeInvalidInput, contract.CodeValidationFailed, contract.CodeRuleViolated:
		typ = model.ErrorTypeValidation
	case contract.CodeUnavailable, contract.CodeRateLimited:
		typ = model.ErrorTypeCommunication
	}
	detail := ce.Message
	if len(ce.FieldErrors) > 0 {
		parts := make([]string, len(ce.FieldErrors))
		for i, fe := range ce.FieldErrors {
			parts[i] = fe.Field + "：" + fe.Message
		}
		detail += "：" + strings.Join(parts, "；")
	}
	return &FlowError{Type: typ, Status: ce.Code.HTTPStatus(), Title: string(ce.Code), Detail: detail, Code: string(ce.Code),
		Fields: ce.FieldErrors}
}

func exprError(err error) *FlowError {
	return &FlowError{Type: model.ErrorTypeExpression, Status: 400, Title: "expression", Detail: err.Error(), Code: string(contract.CodeInvalidInput)}
}

// frame 是执行栈的一层：正在执行的任务列表及其所属任务。
type frame struct {
	List    string         `json:"list"`              // 任务列表的 JSON Pointer
	Idx     int            `json:"idx"`               // 下一个要执行的下标
	Kind    string         `json:"kind"`              // root | do | for | try | catch | fork（Items 收集分支输出）
	Owner   string         `json:"owner,omitempty"`   // 所属任务的 JSON Pointer
	Input   any            `json:"input,omitempty"`   // 所属任务的（变换后）输入
	Items   []any          `json:"items,omitempty"`   // for：集合
	I       int            `json:"i,omitempty"`       // for：当前下标
	Attempt int            `json:"attempt,omitempty"` // try：第几次执行（从 1 开始）
	Pass    int            `json:"pass,omitempty"`    // then 跳回本列表同一或更早任务的次数（ADR-505）：参与幂等键，重跑的调用不被去重
	Vars    map[string]any `json:"vars,omitempty"`    // 暴露在 task 中的变量（for 的 each/at、catch 的 as）
}

// flowState 是执行器的可持久化状态（保存在 context 的保留键中）。
type flowState struct {
	Frames []*frame    `json:"frames"`
	Carry  any         `json:"carry,omitempty"` // 上一个任务的输出
	Event  *CloudEvent `json:"event,omitempty"` // 触发事件
	Depth  int         `json:"depth,omitempty"` // 流程链深度
	Output any         `json:"output,omitempty"`
	Parent *uuid.UUID  `json:"parent,omitempty"` // 等待本实例（run: workflow）的父实例
}

// stepRecord 是一行 flow_step。
type stepRecord struct {
	Seq        int
	Position   string
	TaskType   string
	Status     string // succeeded | failed | skipped
	Input      any
	Output     any
	Error      *FlowError
	StartedAt  time.Time
	FinishedAt time.Time
}

// flowHost 是执行器访问外部的接口。
type flowHost interface {
	// call 执行 call: zeokeel；key 为第 11.4.2 节的幂等键，由宿主按能力类型决定是否携带。
	call(ctx context.Context, capability string, args any, key string) (any, error)
	// emit 发出事件（写 outbox）。
	emit(ctx context.Context, e *CloudEvent) error
	// newEvent 构造 emit 的事件（source 等）。
	eventSource() string
}

// runOutcome 是一次推进的结果。
type runOutcome struct {
	Status     string // running（让出）| waiting | completed | faulted
	RunAt      time.Time
	WaitingFor map[string]any
	Error      *FlowError
	Output     any
	// HTTP 非空表示在 call: http 前让出：宿主保存状态、在事务外执行请求，再以结果恢复（第 11.4.2 节）。
	HTTP *httpCall
}

// machine 解释执行一个流程实例。
type machine struct {
	wf         *Workflow
	host       flowHost
	instanceID uuid.UUID
	input      any
	ctxData    map[string]any
	st         *flowState
	user       *expr.User
	startedAt  time.Time
	nextSeq    int
	steps      []stepRecord
	sync       bool
	now        func() time.Time
	position   string
	httpResult *httpResult // 恢复时提供的 call: http 结果
}

func newMachine(wf *Workflow, h flowHost, id uuid.UUID, input any, user *expr.User, now func() time.Time) *machine {
	if now == nil {
		now = time.Now
	}
	m := &machine{wf: wf, host: h, instanceID: id, input: input, ctxData: map[string]any{}, user: user, now: now,
		startedAt: now(), nextSeq: 1, st: &flowState{Frames: []*frame{{List: "/do", Kind: "root"}}, Carry: input}}
	return m
}

// loadMachine 从持久化的 context（$context）与 state（执行器内部状态，第 11.4.1 节）恢复。
func loadMachine(wf *Workflow, h flowHost, id uuid.UUID, input any, rawContext, rawState []byte, user *expr.User, startedAt time.Time, nextSeq int, now func() time.Time) (*machine, error) {
	if now == nil {
		now = time.Now
	}
	var c map[string]any
	if err := json.Unmarshal(rawContext, &c); err != nil {
		return nil, fmt.Errorf("解析实例 context: %w", err)
	}
	st := &flowState{}
	if len(rawState) > 0 {
		if err := json.Unmarshal(rawState, st); err != nil {
			return nil, fmt.Errorf("解析执行器状态: %w", err)
		}
	}
	if c == nil {
		c = map[string]any{}
	}
	return &machine{wf: wf, host: h, instanceID: id, input: input, ctxData: c, st: st, user: user, now: now,
		startedAt: startedAt, nextSeq: nextSeq}, nil
}

// contextJSON 返回要保存到 flow_instance.context 的 JSON（只有 $context，大小上限只计它）。
func (m *machine) contextJSON() ([]byte, error) {
	if m.ctxData == nil {
		return []byte("{}"), nil
	}
	return json.Marshal(m.ctxData)
}

// stateJSON 返回要保存到 flow_instance.state 的执行器内部状态。
func (m *machine) stateJSON() ([]byte, error) { return json.Marshal(m.st) }

// start 处理 workflow.input.from（新实例的第一次推进前调用）。
func (m *machine) start(ctx context.Context) *FlowError {
	if in := m.wf.Model.Input; in != nil && in.From != nil {
		v, err := m.evalValue(ctx, in.From.GetValue(), m.input, nil)
		if err != nil {
			return err
		}
		m.st.Carry = v
	}
	return nil
}

// ---- 求值 ----

func (m *machine) activation(output any, task map[string]any) expr.Activation {
	vars := map[string]any{
		"context": m.ctxData,
		"output":  output,
		"workflow": map[string]any{"id": m.instanceID.String(), "input": m.input, "startedAt": m.startedAt.UTC().Format(time.RFC3339Nano),
			"definition": map[string]any{"document": map[string]any{"namespace": m.wf.Model.Document.Namespace, "name": m.wf.Model.Document.Name,
				"version": m.wf.Model.Document.Version, "dsl": m.wf.Model.Document.DSL}}},
		"task":    task,
		"runtime": map[string]any{"name": "zeokeel", "version": "1"},
		"event":   nil,
	}
	if m.st.Event != nil {
		vars["event"] = m.st.Event.generic()
	}
	return expr.Activation{Input: m.input, Vars: vars, User: m.user, Now: m.now()}
}

// evalValue 递归求值：占位符字符串按 CEL 求值，其余原样（结果规范化为 JSON 值）。
func (m *machine) evalValue(ctx context.Context, v any, output any, task map[string]any) (any, *FlowError) {
	switch t := v.(type) {
	case nil:
		return nil, nil
	case model.RuntimeExpression:
		return m.evalValue(ctx, t.Value, output, task)
	case *model.RuntimeExpression:
		if t == nil {
			return nil, nil
		}
		return m.evalValue(ctx, t.Value, output, task)
	case *model.ObjectOrRuntimeExpr:
		if t == nil {
			return nil, nil
		}
		return m.evalValue(ctx, t.GetValue(), output, task)
	case string:
		p := m.wf.program(t)
		if p == nil {
			return t, nil
		}
		r, err := p.Eval(ctx, m.activation(output, task))
		if err != nil {
			return nil, exprError(err)
		}
		return normalizeJSON(r), nil
	case []any:
		out := make([]any, len(t))
		for i, x := range t {
			r, err := m.evalValue(ctx, x, output, task)
			if err != nil {
				return nil, err
			}
			out[i] = r
		}
		return out, nil
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, x := range t {
			r, err := m.evalValue(ctx, x, output, task)
			if err != nil {
				return nil, err
			}
			out[k] = r
		}
		return out, nil
	}
	return normalizeJSON(v), nil
}

func (m *machine) evalBool(ctx context.Context, e *model.RuntimeExpression, output any, task map[string]any) (bool, *FlowError) {
	v, err := m.evalValue(ctx, e, output, task)
	if err != nil {
		return false, err
	}
	b, ok := v.(bool)
	if !ok {
		return false, exprError(fmt.Errorf("表达式 %s 的结果不是 bool", e.Value))
	}
	return b, nil
}

func (m *machine) duration(ctx context.Context, d *model.Duration, task map[string]any) (time.Duration, *FlowError) {
	if d == nil {
		return 0, nil
	}
	if s := d.AsExpression(); s != "" && m.wf.program(s) != nil {
		v, err := m.evalValue(ctx, s, m.st.Carry, task)
		if err != nil {
			return 0, err
		}
		str, ok := v.(string)
		if !ok {
			return 0, exprError(fmt.Errorf("时长表达式的结果必须是 ISO 8601 字符串"))
		}
		d = model.NewDurationExpr(str)
	}
	r, err := model.DurationToTime(d, m.now())
	if err != nil {
		return 0, flowErr(model.ErrorTypeConfiguration, 400, "duration", err.Error())
	}
	return r, nil
}

// taskVars 返回 task 变量：名称、引用、输入及外层 for / catch 的变量。
func (m *machine) taskVars(key, ptr string, input any) map[string]any {
	t := map[string]any{}
	for _, f := range m.st.Frames {
		for k, v := range f.Vars {
			t[k] = v
		}
	}
	t["name"], t["reference"], t["input"] = key, ptr, input
	return t
}

// forPath 是外层各 for 的当前下标，用 / 连接（第 11.4.2 节）。
func (m *machine) forPath() string {
	var parts []string
	for _, f := range m.st.Frames {
		if f.Kind == "for" {
			parts = append(parts, strconv.Itoa(f.I))
		}
		if f.Pass > 0 {
			// 往回跳过的列表再执行同一任务是新的一次执行（如分页查询跳回查询步骤）；从未往回跳时不出现，键与旧版本相同。
			parts = append(parts, "r"+strconv.Itoa(f.Pass))
		}
	}
	return strings.Join(parts, "/")
}

// attempt 是最内层 try 造成的第几次执行（从 1 开始）。
func (m *machine) attempt() int {
	for i := len(m.st.Frames) - 1; i >= 0; i-- {
		if f := m.st.Frames[i]; f.Kind == "try" && f.Attempt > 0 {
			return f.Attempt
		}
	}
	return 1
}

// IdempotencyKey 返回 call: zeokeel 的幂等键 hex(sha256(<实例 ID>:<position>:<for 下标路径>:<第几次执行>))（第 11.4.2 节）。
func IdempotencyKey(instanceID uuid.UUID, position, forPath string, attempt int) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s:%s:%s:%d", instanceID, position, forPath, attempt)))
	return hex.EncodeToString(sum[:])
}

// ---- 执行 ----

type resumeInput struct {
	Event   *CloudEvent // listen 收到的事件
	Timeout bool        // listen 超时
	Subflow *subflowResult
}

func (m *machine) top() *frame { return m.st.Frames[len(m.st.Frames)-1] }

func (m *machine) record(ptr, typ, status string, in, out any, e *FlowError, started time.Time) {
	m.steps = append(m.steps, stepRecord{Seq: m.nextSeq, Position: ptr, TaskType: typ, Status: status, Input: in, Output: out, Error: e,
		StartedAt: started, FinishedAt: m.now()})
	m.nextSeq++
}

func taskType(t model.Task) string {
	switch t.(type) {
	case *model.CallFunction, *model.CallHTTP, *model.CallMCP:
		return "call"
	case *model.SetTask:
		return "set"
	case *model.SwitchTask:
		return "switch"
	case *model.ForTask:
		return "for"
	case *model.TryTask:
		return "try"
	case *model.RaiseTask:
		return "raise"
	case *model.WaitTask:
		return "wait"
	case *model.EmitTask:
		return "emit"
	case *model.ListenTask:
		return "listen"
	case *model.DoTask:
		return "do"
	case *model.ForkTask:
		return "fork"
	case *model.RunTask:
		return "run"
	}
	return "unknown"
}

// run 推进实例直到让出、等待、结束或出错。
func (m *machine) run(ctx context.Context, resume *resumeInput) runOutcome {
	began := m.now()
	executed := 0
	if resume != nil && resume.Subflow != nil {
		if out, done := m.resumeSubflow(ctx, resume.Subflow); done {
			return out
		}
	} else if resume != nil {
		if out, done := m.resumeListen(ctx, resume); done {
			return out
		}
	}
	for {
		if len(m.st.Frames) == 0 {
			return m.finish(ctx)
		}
		if ctx.Err() != nil {
			return runOutcome{Status: FlowFaulted, Error: flowErr(model.ErrorTypeTimeout, 408, "timeout", "执行超时或被取消")}
		}
		if !m.sync && (executed >= yieldTasks || m.now().Sub(began) > yieldAfter) {
			return runOutcome{Status: FlowRunning, RunAt: m.now()}
		}
		f := m.top()
		list := m.wf.lists[f.List]
		if f.Kind == "fork" && f.Idx > len(f.Items) {
			// 上一个分支已结束：收集其输出，下一个分支以 fork 的输入开始
			f.Items = append(f.Items, m.st.Carry)
			m.st.Carry = f.Input
			if m.wf.tasks[f.Owner].Task.(*model.ForkTask).Fork.Compete {
				f.Idx = len(*list)
			}
		}
		if list == nil || f.Idx >= len(*list) {
			if out, stop := m.endFrame(ctx); stop {
				return out
			}
			continue
		}
		item := (*list)[f.Idx]
		ptr := fmt.Sprintf("%s/%d/%s", f.List, f.Idx, item.Key)
		m.position = ptr
		executed++
		out, stop := m.execTask(ctx, item, ptr)
		if stop {
			return out
		}
	}
}

func (m *machine) finish(ctx context.Context) runOutcome {
	out := m.st.Carry
	if o := m.wf.Model.Output; o != nil && o.As != nil {
		v, err := m.evalValue(ctx, o.As.GetValue(), out, nil)
		if err != nil {
			return runOutcome{Status: FlowFaulted, Error: err}
		}
		out = v
	}
	m.st.Output = out
	return runOutcome{Status: FlowCompleted, Output: out}
}

// execTask 执行一个任务；stop = true 时返回 out。
func (m *machine) execTask(ctx context.Context, item *model.TaskItem, ptr string) (runOutcome, bool) {
	started := m.now()
	base := item.GetBase()
	in := m.st.Carry
	typ := taskType(item.Task)
	task := m.taskVars(item.Key, ptr, in)
	if base.If != nil {
		ok, err := m.evalBool(ctx, base.If, in, task)
		if err != nil {
			return m.fault(ctx, err, ptr, typ, in, started)
		}
		if !ok {
			m.record(ptr, typ, "skipped", in, nil, nil, started)
			m.top().Idx++
			return runOutcome{}, false
		}
	}
	tin := in
	if base.Input != nil && base.Input.From != nil {
		v, err := m.evalValue(ctx, base.Input.From.GetValue(), in, task)
		if err != nil {
			return m.fault(ctx, err, ptr, typ, in, started)
		}
		tin = v
	}
	task["input"] = tin
	switch t := item.Task.(type) {
	case *model.SetTask:
		v, err := m.evalValue(ctx, t.Set.GetValue(), tin, task)
		if err != nil {
			return m.fault(ctx, err, ptr, typ, tin, started)
		}
		return m.complete(ctx, item, ptr, typ, tin, v, started, base.Then)
	case *model.CallFunction:
		return m.execCall(ctx, item, t, ptr, tin, task, started)
	case *model.CallMCP:
		return m.execMCP(ctx, item, t, ptr, tin, task, started)
	case *model.CallHTTP:
		return m.execHTTP(ctx, item, t, ptr, tin, task, started)
	case *model.SwitchTask:
		for _, si := range t.Switch {
			for _, c := range si {
				matched := c.When == nil
				if !matched {
					ok, err := m.evalBool(ctx, c.When, tin, task)
					if err != nil {
						return m.fault(ctx, err, ptr, typ, tin, started)
					}
					matched = ok
				}
				if matched {
					return m.complete(ctx, item, ptr, typ, tin, tin, started, c.Then)
				}
			}
		}
		return m.complete(ctx, item, ptr, typ, tin, tin, started, base.Then)
	case *model.RaiseTask:
		e := m.raiseError(ctx, t, task)
		return m.fault(ctx, e, ptr, typ, tin, started)
	case *model.DoTask:
		m.st.Frames = append(m.st.Frames, &frame{List: ptr + "/do", Kind: "do", Owner: ptr, Input: tin})
		m.st.Carry = tin
		return runOutcome{}, false
	case *model.ForTask:
		items, err := m.forItems(ctx, t, tin, task)
		if err != nil {
			return m.fault(ctx, err, ptr, typ, tin, started)
		}
		if len(items) == 0 {
			return m.complete(ctx, item, ptr, typ, tin, tin, started, base.Then)
		}
		each, at := t.For.Each, t.For.At
		if each == "" {
			each = "item"
		}
		if at == "" {
			at = "index"
		}
		m.st.Frames = append(m.st.Frames, &frame{List: ptr + "/do", Kind: "for", Owner: ptr, Input: tin, Items: items,
			Vars: map[string]any{each: items[0], at: 0}})
		m.st.Carry = tin
		return runOutcome{}, false
	case *model.ForkTask:
		m.st.Frames = append(m.st.Frames, &frame{List: ptr + "/fork/branches", Kind: "fork", Owner: ptr, Input: tin})
		m.st.Carry = tin
		return runOutcome{}, false
	case *model.RunTask:
		return m.execRun(ctx, item, t, ptr, tin, task, started)
	case *model.TryTask:
		m.st.Frames = append(m.st.Frames, &frame{List: ptr + "/try", Kind: "try", Owner: ptr, Input: tin, Attempt: 1})
		m.st.Carry = tin
		return runOutcome{}, false
	case *model.WaitTask:
		if m.sync {
			return m.fault(ctx, flowErr(model.ErrorTypeConfiguration, 400, "configuration", "同步执行的流程不能包含 wait"), ptr, typ, tin, started)
		}
		d, err := m.duration(ctx, t.Wait, task)
		if err != nil {
			return m.fault(ctx, err, ptr, typ, tin, started)
		}
		until := m.now().Add(d)
		if out, stop := m.complete(ctx, item, ptr, typ, tin, tin, started, base.Then); stop {
			return out, true
		}
		return runOutcome{Status: FlowWaiting, RunAt: until, WaitingFor: map[string]any{"until": until.UTC().Format(time.RFC3339Nano)}}, true
	case *model.ListenTask:
		if m.sync {
			return m.fault(ctx, flowErr(model.ErrorTypeConfiguration, 400, "configuration", "同步执行的流程不能包含 listen"), ptr, typ, tin, started)
		}
		filters, _ := filtersOf(t.Listen.To)
		wf := map[string]any{"event": filters, "position": ptr, "input": tin}
		out := runOutcome{Status: FlowWaiting, WaitingFor: wf}
		if base.Timeout != nil && base.Timeout.Timeout != nil {
			d, err := m.duration(ctx, base.Timeout.Timeout.After, task)
			if err != nil {
				return m.fault(ctx, err, ptr, typ, tin, started)
			}
			out.RunAt = m.now().Add(d)
			wf["timeoutAt"] = out.RunAt.UTC().Format(time.RFC3339Nano)
		}
		return out, true
	case *model.EmitTask:
		return m.execEmit(ctx, item, t, ptr, tin, task, started)
	}
	return m.fault(ctx, flowErr(model.ErrorTypeConfiguration, 400, "configuration", "不支持的任务类型"), ptr, typ, tin, started)
}

func (m *machine) forItems(ctx context.Context, t *model.ForTask, tin any, task map[string]any) ([]any, *FlowError) {
	if t.For.In == nil {
		return nil, nil
	}
	v, err := m.evalValue(ctx, t.For.In.GetValue(), tin, task)
	if err != nil {
		return nil, err
	}
	items, ok := v.([]any)
	if !ok {
		return nil, exprError(fmt.Errorf("for.in 的结果必须是列表"))
	}
	if len(items) > MaxForItems {
		return nil, flowErr(model.ErrorTypeRuntime, 400, "limit", fmt.Sprintf("for 迭代次数 %d 超过上限 %d", len(items), MaxForItems))
	}
	return items, nil
}

func (m *machine) raiseError(ctx context.Context, t *model.RaiseTask, task map[string]any) *FlowError {
	d := t.Raise.Error.Definition
	if d == nil {
		return flowErr(model.ErrorTypeConfiguration, 400, "configuration", "raise 引用的错误未定义")
	}
	e := &FlowError{Status: d.Status}
	str := func(v any) string {
		r, err := m.evalValue(ctx, v, m.st.Carry, task)
		if err != nil {
			return ""
		}
		s, _ := r.(string)
		return s
	}
	if d.Type != nil {
		e.Type = str(d.Type.String())
	}
	if d.Title != nil {
		e.Title = str(d.Title.String())
	}
	if d.Detail != nil {
		e.Detail = str(d.Detail.String())
	}
	return e
}

func (m *machine) execCall(ctx context.Context, item *model.TaskItem, t *model.CallFunction, ptr string, tin any, task map[string]any, started time.Time) (runOutcome, bool) {
	capV, ferr := m.evalValue(ctx, t.With["capability"], tin, task)
	if ferr != nil {
		return m.fault(ctx, ferr, ptr, "call", tin, started)
	}
	capID, ok := capV.(string)
	if !ok || capID == "" {
		return m.fault(ctx, exprError(fmt.Errorf("with.capability 必须是字符串")), ptr, "call", tin, started)
	}
	args, ferr := m.evalValue(ctx, t.With["args"], tin, task)
	if ferr != nil {
		return m.fault(ctx, ferr, ptr, "call", tin, started)
	}
	if args == nil {
		args = map[string]any{}
	}
	key := IdempotencyKey(m.instanceID, ptr, m.forPath(), m.attempt())
	res, err := m.host.call(ctx, capID, args, key)
	if err != nil {
		e := errorFromCall(err)
		return m.fault(ctx, e, ptr, "call", tin, started)
	}
	return m.complete(ctx, item, ptr, "call", tin, normalizeJSON(res), started, item.GetBase().Then)
}

func (m *machine) execEmit(ctx context.Context, item *model.TaskItem, t *model.EmitTask, ptr string, tin any, task map[string]any, started time.Time) (runOutcome, bool) {
	raw, err := json.Marshal(t.Emit.Event.With)
	if err != nil {
		return m.fault(ctx, flowErr(model.ErrorTypeConfiguration, 400, "configuration", err.Error()), ptr, "emit", tin, started)
	}
	var props map[string]any
	_ = json.Unmarshal(raw, &props)
	v, ferr := m.evalValue(ctx, props, tin, task)
	if ferr != nil {
		return m.fault(ctx, ferr, ptr, "emit", tin, started)
	}
	p := v.(map[string]any)
	e := &CloudEvent{SpecVersion: "1.0", ID: uuid.Must(uuid.NewV7()).String(), Source: m.host.eventSource(), Time: m.now().UTC(),
		DataContentType: "application/json", Depth: m.st.Depth + 1}
	e.Type, _ = p["type"].(string)
	e.Subject, _ = p["subject"].(string)
	if s, ok := p["source"].(string); ok && s != "" {
		e.Source = s
	}
	if d, ok := p["data"]; ok {
		e.Data, _ = json.Marshal(d)
	}
	if e.Type == "" {
		return m.fault(ctx, flowErr(model.ErrorTypeValidation, 400, "validation", "emit 的事件缺少 type"), ptr, "emit", tin, started)
	}
	if err := m.host.emit(ctx, e); err != nil {
		return m.fault(ctx, errorFromCall(err), ptr, "emit", tin, started)
	}
	return m.complete(ctx, item, ptr, "emit", tin, e.generic(), started, item.GetBase().Then)
}

// complete 结束一个任务：output.as、export.as、记录步骤、按 then 指令推进。
func (m *machine) complete(ctx context.Context, item *model.TaskItem, ptr, typ string, tin, raw any, started time.Time, then *model.FlowDirective) (runOutcome, bool) {
	base := item.GetBase()
	task := m.taskVars(item.Key, ptr, tin)
	task["output"] = raw
	out := raw
	if base.Output != nil && base.Output.As != nil {
		v, err := m.evalValue(ctx, base.Output.As.GetValue(), raw, task)
		if err != nil {
			return m.fault(ctx, err, ptr, typ, tin, started)
		}
		out = v
	}
	if base.Export != nil && base.Export.As != nil {
		v, err := m.evalValue(ctx, base.Export.As.GetValue(), out, task)
		if err != nil {
			return m.fault(ctx, err, ptr, typ, tin, started)
		}
		c, ok := v.(map[string]any)
		if !ok {
			return m.fault(ctx, exprError(fmt.Errorf("export.as 的结果必须是对象")), ptr, typ, tin, started)
		}
		old := m.ctxData
		m.ctxData = c
		if b, _ := m.contextJSON(); len(b) > MaxContextBytes {
			m.ctxData = old
			return m.fault(ctx, flowErr(model.ErrorTypeRuntime, 400, "limit", fmt.Sprintf("context 超过 %d 字节上限", MaxContextBytes)), ptr, typ, tin, started)
		}
	}
	m.record(ptr, typ, "succeeded", tin, out, nil, started)
	m.st.Carry = out
	return m.directive(ctx, then)
}

// directive 按 then 指令推进（continue | exit | end | 同级任务名）。
func (m *machine) directive(ctx context.Context, then *model.FlowDirective) (runOutcome, bool) {
	f := m.top()
	d := ""
	if then != nil {
		d = then.Value
	}
	switch d {
	case "", string(model.FlowDirectiveContinue):
		f.Idx++
	case string(model.FlowDirectiveExit):
		f.Idx = 1 << 30
		if f.Kind == "for" {
			f.I = len(f.Items) // exit 结束整个循环
		}
	case string(model.FlowDirectiveEnd):
		m.st.Frames = nil
	default:
		list := m.wf.lists[f.List]
		idx, _ := list.KeyAndIndex(d)
		if idx < 0 {
			return m.fault(ctx, flowErr(model.ErrorTypeConfiguration, 400, "configuration", "then 指向不存在的任务 "+d), m.position, "flow", nil, m.now())
		}
		if idx <= f.Idx {
			f.Pass++
		}
		f.Idx = idx
	}
	return runOutcome{}, false
}

// endFrame 在任务列表执行完毕时结束所属任务。
func (m *machine) endFrame(ctx context.Context) (runOutcome, bool) {
	f := m.top()
	if f.Kind == "for" && f.I+1 < len(f.Items) {
		f.I++
		f.Idx = 0
		for k := range f.Vars {
			delete(f.Vars, k)
		}
		owner := m.wf.tasks[f.Owner].Task.(*model.ForTask)
		each, at := owner.For.Each, owner.For.At
		if each == "" {
			each = "item"
		}
		if at == "" {
			at = "index"
		}
		f.Vars[each], f.Vars[at] = f.Items[f.I], f.I
		return runOutcome{}, false
	}
	m.st.Frames = m.st.Frames[:len(m.st.Frames)-1]
	if f.Kind == "fork" {
		// 顺序执行各分支；compete 时为第一个完成的分支输出
		if m.wf.tasks[f.Owner].Task.(*model.ForkTask).Fork.Compete && len(f.Items) > 0 {
			m.st.Carry = f.Items[0]
		} else {
			m.st.Carry = append([]any{}, f.Items...)
		}
	}
	if f.Kind == "root" {
		return runOutcome{}, false
	}
	item := m.wf.tasks[f.Owner]
	return m.complete(ctx, item, f.Owner, taskType(item.Task), f.Input, m.st.Carry, m.now(), item.GetBase().Then)
}

// fault 处理任务错误：从内向外查找能捕获它的 try；找不到时实例 faulted。
func (m *machine) fault(ctx context.Context, e *FlowError, ptr, typ string, in any, started time.Time) (runOutcome, bool) {
	if e.Instance == "" {
		e.Instance = ptr
	}
	m.record(ptr, typ, "failed", in, nil, e, started)
	for i := len(m.st.Frames) - 1; i >= 0; i-- {
		f := m.st.Frames[i]
		if f.Kind != "try" {
			continue
		}
		item := m.wf.tasks[f.Owner]
		tt := item.Task.(*model.TryTask)
		c := tt.Catch
		if c == nil || !errorMatches(c.Errors.With, e) {
			continue
		}
		as := c.As
		if as == "" {
			as = "error"
		}
		task := m.taskVars(item.Key, f.Owner, f.Input)
		task[as] = e.asMap()
		if c.When != nil {
			if ok, err := m.evalBool(ctx, c.When, f.Input, task); err != nil || !ok {
				continue
			}
		}
		if c.ExceptWhen != nil {
			if ok, err := m.evalBool(ctx, c.ExceptWhen, f.Input, task); err != nil || ok {
				continue
			}
		}
		if out, handled := m.retry(ctx, i, f, c.Retry, task); handled {
			return out, out.Status != ""
		}
		if c.Retry != nil && (c.Do == nil || len(*c.Do) == 0) {
			continue // 重试用尽且没有 catch.do：错误继续向外传播
		}
		// 捕获：执行 catch.do 或直接以 try 的输入结束
		m.st.Frames = m.st.Frames[:i+1]
		if c.Do != nil && len(*c.Do) > 0 {
			m.st.Frames[i] = &frame{List: f.Owner + "/catch/do", Kind: "catch", Owner: f.Owner, Input: f.Input, Vars: map[string]any{as: e.asMap()}}
			m.st.Carry = f.Input
			return runOutcome{}, false
		}
		m.st.Frames = m.st.Frames[:i]
		m.st.Carry = f.Input
		return m.complete(ctx, item, f.Owner, "try", f.Input, f.Input, m.now(), c.Then)
	}
	return runOutcome{Status: FlowFaulted, Error: e}, true
}

// retry 按重试策略重新执行 try；handled = false 表示不重试。
func (m *machine) retry(ctx context.Context, i int, f *frame, p *model.RetryPolicy, task map[string]any) (runOutcome, bool) {
	if p == nil {
		return runOutcome{}, false
	}
	if p.When != nil {
		if ok, err := m.evalBool(ctx, p.When, f.Input, task); err != nil || !ok {
			return runOutcome{}, false
		}
	}
	if p.ExceptWhen != nil {
		if ok, err := m.evalBool(ctx, p.ExceptWhen, f.Input, task); err != nil || ok {
			return runOutcome{}, false
		}
	}
	limit := 0
	if p.Limit.Attempt != nil {
		limit = p.Limit.Attempt.Count
	}
	retries := f.Attempt - 1
	if limit > 0 && retries >= limit {
		return runOutcome{}, false
	}
	delay, err := m.duration(ctx, p.Delay, task)
	if err != nil {
		return runOutcome{}, false
	}
	n := retries + 1
	if p.Backoff != nil {
		switch {
		case p.Backoff.Linear != nil:
			delay *= time.Duration(n)
		case p.Backoff.Exponential != nil:
			delay *= time.Duration(1) << min(n-1, 30)
		}
	}
	if p.Jitter != nil {
		from, e1 := m.duration(ctx, p.Jitter.From, task)
		to, e2 := m.duration(ctx, p.Jitter.To, task)
		if e1 == nil && e2 == nil && to > from {
			delay += from + time.Duration(rand.Int64N(int64(to-from)))
		}
	}
	m.st.Frames = m.st.Frames[:i+1]
	f.Attempt++
	f.Idx = 0
	m.st.Carry = f.Input
	if delay <= 0 {
		return runOutcome{}, true
	}
	if m.sync {
		t := time.NewTimer(delay)
		defer t.Stop()
		select {
		case <-ctx.Done():
		case <-t.C:
		}
		return runOutcome{}, true
	}
	// 退避：把当前任务行改回 queued，run_at 为退避结束时间（第 11.4.2 节）
	return runOutcome{Status: FlowRunning, RunAt: m.now().Add(delay)}, true
}

func errorMatches(f *model.ErrorFilter, e *FlowError) bool {
	if f == nil {
		return true
	}
	if f.Type != "" && f.Type != e.Type && !strings.HasSuffix(e.Type, "/errors/"+f.Type) {
		return false
	}
	if f.Status != 0 && f.Status != e.Status {
		return false
	}
	if f.Title != "" && f.Title != e.Title {
		return false
	}
	if d := f.GetDetail(); d != "" && d != e.Detail {
		return false
	}
	if f.Instance != "" && f.Instance != e.Instance {
		return false
	}
	return true
}

// resumeListen 以事件或超时恢复等待中的 listen 任务。done = true 表示已得到最终结果。
func (m *machine) resumeListen(ctx context.Context, r *resumeInput) (runOutcome, bool) {
	f := m.top()
	list := m.wf.lists[f.List]
	if list == nil || f.Idx >= len(*list) {
		return runOutcome{}, false
	}
	item := (*list)[f.Idx]
	if _, ok := item.Task.(*model.ListenTask); !ok {
		return runOutcome{}, false
	}
	ptr := fmt.Sprintf("%s/%d/%s", f.List, f.Idx, item.Key)
	m.position = ptr
	in := m.st.Carry
	if r.Timeout {
		out, stop := m.fault(ctx, flowErr(model.ErrorTypeTimeout, 408, "timeout", "等待事件超时"), ptr, "listen", in, m.now())
		return out, stop
	}
	if r.Event == nil {
		return runOutcome{}, false
	}
	return m.complete(ctx, item, ptr, "listen", in, []any{r.Event.generic()}, m.now(), item.GetBase().Then)
}

// listenFilters 解析 waiting_for.event。
func listenFilters(waiting map[string]any) []EventFilter {
	raw, ok := waiting["event"]
	if !ok {
		return nil
	}
	b, _ := json.Marshal(raw)
	var fs []EventFilter
	_ = json.Unmarshal(b, &fs)
	return fs
}

// matchesAny 报告事件是否匹配任一过滤器。
func matchesAny(fs []EventFilter, e *CloudEvent) bool {
	for _, f := range fs {
		if f.Matches(e) {
			return true
		}
	}
	return false
}
