package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

// syncNamespace 是被 Action 同步调用的流程实例 ID（UUIDv5）的命名空间（第 11.4.2 节）。
var syncNamespace = uuid.MustParse("6f1d2c1e-7a0b-5c4d-9e8f-a1b2c3d4e5f6")

// SyncInstanceID 返回被 Action 同步调用的流程实例 ID：UUIDv5(<外层调用 ID>)。
func SyncInstanceID(outerCallID string) uuid.UUID {
	return uuid.NewSHA1(syncNamespace, []byte(outerCallID))
}

// stepPayload 是 workflow.step 任务的 payload。
type stepPayload struct {
	App        string      `json:"app"`
	InstanceID uuid.UUID   `json:"instance_id"`
	Seq        int         `json:"seq"`
	Event      *CloudEvent `json:"event,omitempty"` // workflow.listen 创建的推进任务
}

// triggerPayload 是 workflow.trigger 任务的 payload（事件触发或定时触发）。
type triggerPayload struct {
	App         string      `json:"app"`
	WorkflowID  string      `json:"workflow_id"`
	OutboxID    string      `json:"outbox_id,omitempty"`
	Event       *CloudEvent `json:"event,omitempty"`
	ScheduledAt *time.Time  `json:"scheduled_at,omitempty"`
}

func stepUniqueKey(id uuid.UUID, seq int) string { return fmt.Sprintf("%s:%d", id, seq) }

func enqueueStep(ctx context.Context, tx pgx.Tx, app string, id uuid.UUID, seq int, ev *CloudEvent, uniqueKey string, runAt time.Time) error {
	p, _ := json.Marshal(stepPayload{App: app, InstanceID: id, Seq: seq, Event: ev})
	if uniqueKey == "" {
		uniqueKey = stepUniqueKey(id, seq)
	}
	_, _, err := queue.Enqueue(ctx, tx, queue.NewJob{Queue: queue.QueueWorkflow, Kind: KindWorkflowStep, AppKey: app, Payload: p,
		UniqueKey: uniqueKey, RunAt: runAt})
	return err
}

// actorOf 取事件中的操作人（data.actor 为 ID 字符串或 {id}，或 data.initiator）。
func actorOf(e *CloudEvent) (uuid.UUID, bool) {
	if e == nil {
		return uuid.Nil, false
	}
	var d map[string]any
	if json.Unmarshal(e.Data, &d) != nil {
		return uuid.Nil, false
	}
	for _, k := range []string{"actor", "initiator"} {
		switch v := d[k].(type) {
		case string:
			if id, err := uuid.Parse(v); err == nil {
				return id, true
			}
		case map[string]any:
			if s, ok := v["id"].(string); ok {
				if id, err := uuid.Parse(s); err == nil {
					return id, true
				}
			}
		}
	}
	return uuid.Nil, false
}

// handleTrigger 创建流程实例（trigger_key 去重）并确保其推进任务存在（第 11.4.2 节）。
func (e *Engine) handleTrigger(ctx context.Context, j *queue.Job) (queue.Outcome, error) {
	var p triggerPayload
	if err := decodePayload(j, &p); err != nil {
		return queue.Outcome{}, err
	}
	defs, err := e.d.Defs.Current(ctx, p.App)
	if err != nil {
		return queue.Outcome{}, err
	}
	wf := defs.Workflows[p.WorkflowID]
	if wf == nil {
		return queue.Outcome{}, nil // 流程已删除
	}
	now := e.d.Now()
	st := &flowState{Frames: []*frame{{List: "/do", Kind: "root"}}}
	var input any
	var triggerKey string
	switch {
	case p.ScheduledAt != nil:
		triggerKey = fmt.Sprintf("cron:%s:%s", wf.ID, p.ScheduledAt.UTC().Format(time.RFC3339))
		input = map[string]any{"scheduledAt": p.ScheduledAt.UTC().Format(time.RFC3339)}
		ev, err := NewEvent(e.d.DeploymentID, p.App, e.prefix+".schedule.fired", p.App+"/"+wf.Name, input, now)
		if err != nil {
			return queue.Outcome{}, err
		}
		st.Event = ev
	case p.Event != nil:
		triggerKey = p.OutboxID + ":" + wf.ID
		st.Event, st.Depth = p.Event, p.Event.Depth
		switch wf.Model.Schedule.Read {
		case "envelope":
			input = []any{p.Event.generic()}
		default:
			_ = json.Unmarshal(p.Event.Data, &input)
		}
	default:
		return queue.Outcome{}, queue.Permanent(fmt.Errorf("触发任务缺少事件或计划时间"))
	}
	if input == nil {
		input = map[string]any{}
	}
	runAs := contract.SystemUserID
	if wf.RunAs == RunAsInitiator {
		if a, ok := actorOf(st.Event); ok {
			runAs = a
		}
	}
	st.Carry = input
	stJSON, _ := json.Marshal(st)
	inJSON, _ := json.Marshal(input)
	row := &instanceRow{ID: uuid.Must(uuid.NewV7()), WorkflowID: wf.ID, DSLVersion: defs.Version, Status: FlowRunning, Input: inJSON,
		Context: json.RawMessage(`{}`), State: stJSON, Position: "/do", RunAs: runAs, TriggerKey: &triggerKey, StartedAt: now}
	err = appTx(ctx, e.d.DB, p.App, false, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		id, _, err := insertInstance(ctx, tx, n, row)
		if err != nil {
			return err
		}
		seq, err := nextSeq(ctx, tx, n, id)
		if err != nil {
			return err
		}
		return enqueueStep(ctx, tx, p.App, id, seq, nil, "", time.Time{})
	})
	return queue.Outcome{}, err
}

// listenPayload 是 workflow.listen 任务的 payload。
type listenPayload struct {
	App      string      `json:"app"`
	OutboxID string      `json:"outbox_id"`
	Event    *CloudEvent `json:"event"`
}

// handleListen 为 waiting_for 与事件匹配的实例创建推进任务（unique_key = <实例 ID>:<outbox id>，第 11.3 节）。
func (e *Engine) handleListen(ctx context.Context, j *queue.Job) (queue.Outcome, error) {
	var p listenPayload
	if err := decodePayload(j, &p); err != nil {
		return queue.Outcome{}, err
	}
	err := appTx(ctx, e.d.DB, p.App, false, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		rows, err := tx.Query(ctx, sqlq("instances_waiting_event", n))
		if err != nil {
			return err
		}
		type hit struct {
			id  uuid.UUID
			seq int
		}
		var hits []hit
		for rows.Next() {
			var id uuid.UUID
			var raw []byte
			var seq int
			if err := rows.Scan(&id, &raw, &seq); err != nil {
				rows.Close()
				return err
			}
			var w map[string]any
			_ = json.Unmarshal(raw, &w)
			if matchesAny(listenFilters(w), p.Event) {
				hits = append(hits, hit{id, seq})
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, h := range hits {
			if err := enqueueStep(ctx, tx, p.App, h.id, h.seq, p.Event, h.id.String()+":"+p.OutboxID, time.Time{}); err != nil {
				return err
			}
		}
		return nil
	})
	return queue.Outcome{}, err
}

// flowHostImpl 是执行器的宿主：经 contract.Invoker 调用能力，emit 写入 outbox。
type flowHostImpl struct {
	e         *Engine
	app       string
	principal *contract.Principal
	depth     int
	tx        pgx.Tx // emit 写 outbox 的事务；同步执行时为空则直接用新事务
	queryOnly bool
	names     store.AppNames
	defs      *AppDefs // 实例的 DSL 版本（run: script / run: workflow）
}

func (h *flowHostImpl) eventSource() string { return "zeokeel://" + h.e.d.DeploymentID + "/" + h.app }

func (h *flowHostImpl) call(ctx context.Context, capability string, args any, key string) (any, error) {
	if h.queryOnly {
		if err := h.e.requireQuery(capability); err != nil {
			return nil, err
		}
	}
	return h.e.invokeForFlow(contract.WithChainDepth(ctx, h.depth+1), h.principal, capability, args, key)
}

// invokeForFlow 按第 11.4.2 节调用能力：query 不带幂等键，幂等的 mutation / job 带键，其他能力拒绝。
func (e *Engine) invokeForFlow(ctx context.Context, p *contract.Principal, capability string, args any, key string) (any, error) {
	m, ok := args.(map[string]any)
	if !ok {
		return nil, contract.Errorf(contract.CodeInvalidInput, "with.args 必须是对象")
	}
	cp := make(map[string]any, len(m)+1)
	for k, v := range m {
		cp[k] = v
	}
	if e.d.Capabilities != nil {
		if kind, idem, found := e.d.Capabilities.CapabilityKind(capability); found {
			switch {
			case kind == contract.KindQuery:
			case idem:
				cp["idempotency_key"] = key
			default:
				return nil, contract.Errorf(contract.CodeForbidden, "流程只能调用 query 或幂等的能力（%s 不满足）", capability)
			}
		}
	}
	if e.d.Invoker == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "能力调用不可用")
	}
	if p.Env.IsTest() { // 测试环境：跨应用与平台调用（第 6.20.4 节）
		var intercepted bool
		var err error
		if p, intercepted, err = e.testEnvCall(ctx, p, capability); intercepted || err != nil {
			if err != nil {
				return nil, err
			}
			return interceptedResult(), nil
		}
	}
	raw, err := json.Marshal(cp)
	if err != nil {
		return nil, contract.Errorf(contract.CodeInvalidInput, "参数无法序列化")
	}
	res, err := e.d.Invoker.Invoke(ctx, p, capability, raw)
	if err != nil {
		return nil, err
	}
	return normalizeJSON(res.Value), nil
}

func (h *flowHostImpl) emit(ctx context.Context, ev *CloudEvent) error {
	if h.tx != nil {
		return WriteOutbox(ctx, h.tx, h.app, ev)
	}
	return appTx(ctx, h.e.d.DB, h.app, false, func(ctx context.Context, tx pgx.Tx, _ store.AppNames) error {
		return WriteOutbox(ctx, tx, h.app, ev)
	})
}

func (e *Engine) userInfo(ctx context.Context, app string, id uuid.UUID) (*expr.User, error) {
	if e.d.Directory == nil {
		return &expr.User{ID: id.String()}, nil
	}
	return e.d.Directory.UserInfo(ctx, app, id)
}

func (e *Engine) flowPrincipal(app string, wf *Workflow, runAs uuid.UUID) *contract.Principal {
	key, env := store.SplitAppRef(app)
	return &contract.Principal{UserID: runAs, ClientID: "workflow:" + wf.ID, Channel: contract.ChannelWorkflow, App: key, Env: env}
}

func parseTime(v any) (time.Time, bool) {
	s, ok := v.(string)
	if !ok {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	return t, err == nil
}

// handleStep 推进一个实例（第 11.4.2 节）。
func (e *Engine) handleStep(ctx context.Context, j *queue.Job) (queue.Outcome, error) {
	var p stepPayload
	if err := decodePayload(j, &p); err != nil {
		return queue.Outcome{}, err
	}
	// call: http 分两段（第 11.4.2 节）：第一段事务保存状态（waiting_for.http 记录请求）后提交，
	// 在事务外执行请求，再以结果开启第二段事务恢复执行。进程在两段之间退出时，任务重试会重新发出请求（至少一次）。
	var outcome queue.Outcome
	var httpRes *httpResult
	for {
		var pending *httpCall
		var pendingDefs *AppDefs
		err := e.stepOnce(ctx, p, httpRes, &outcome, &pending, &pendingDefs)
		if err != nil || pending == nil {
			return outcome, err
		}
		httpRes = e.doHTTP(ctx, p.App, pendingDefs, pending)
	}
}

// pendingHTTP 读取实例 waiting_for 中保存的待执行 call: http 及其发起时的推进序号。
func pendingHTTP(inst *instanceRow) (*httpCall, int) {
	raw, ok := inst.WaitingFor["http"]
	if !ok || inst.Status != FlowRunning {
		return nil, 0
	}
	b, _ := json.Marshal(raw)
	var c httpCall
	if json.Unmarshal(b, &c) != nil {
		return nil, 0
	}
	from, _ := inst.WaitingFor["fromSeq"].(float64)
	return &c, int(from)
}

// stepOnce 在一个事务中推进实例；遇到 call: http 时通过 pending 返回待执行的请求。
func (e *Engine) stepOnce(ctx context.Context, p stepPayload, httpRes *httpResult, outcome *queue.Outcome, pending **httpCall, pendingDefs **AppDefs) error {
	return appTx(ctx, e.d.DB, p.App, false, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		*outcome = queue.Outcome{}
		inst, err := lockInstance(ctx, tx, n, p.InstanceID)
		if err != nil || inst == nil {
			return err
		}
		if inst.Status != FlowRunning && inst.Status != FlowWaiting {
			return nil
		}
		seq, err := nextSeq(ctx, tx, n, inst.ID)
		if err != nil {
			return err
		}
		call, fromSeq := pendingHTTP(inst)
		if seq != p.Seq && (call == nil || fromSeq != p.Seq) {
			return nil // 任务已过期（实例已被其他推进任务推进）
		}
		if call != nil && (httpRes == nil || httpRes.Position != call.Position) {
			// 上次在发出请求前后中断：重新执行请求
			defs, err := e.d.Defs.Version(ctx, p.App, inst.DSLVersion)
			if err != nil {
				return err
			}
			*pending, *pendingDefs = call, defs
			return nil
		}
		now := e.d.Now()
		var resume *resumeInput
		switch {
		case call != nil:
		case inst.Status == FlowWaiting && inst.WaitingFor["subflow"] != nil:
			r, err := subflowOutcome(ctx, tx, n, inst.WaitingFor["subflow"])
			if err != nil || r == nil {
				return err // 子流程尚未结束
			}
			resume = &resumeInput{Subflow: r}
		case p.Event != nil:
			if inst.Status != FlowWaiting || !matchesAny(listenFilters(inst.WaitingFor), p.Event) {
				return nil
			}
			resume = &resumeInput{Event: p.Event}
		case inst.Status == FlowWaiting:
			if until, ok := parseTime(inst.WaitingFor["until"]); ok {
				if now.Before(until) {
					outcome.Continue = &queue.Continuation{RunAt: until, NextSeq: seq, UniqueKey: stepUniqueKey(inst.ID, seq)}
					return nil
				}
				break
			}
			at, ok := parseTime(inst.WaitingFor["timeoutAt"])
			if !ok {
				return nil // listen 没有超时：等待事件
			}
			if now.Before(at) {
				outcome.Continue = &queue.Continuation{RunAt: at, NextSeq: seq, UniqueKey: stepUniqueKey(inst.ID, seq)}
				return nil
			}
			resume = &resumeInput{Timeout: true}
		}
		defs, err := e.d.Defs.Version(ctx, p.App, inst.DSLVersion)
		if err != nil {
			return err
		}
		wf := defs.Workflows[inst.WorkflowID]
		if wf == nil {
			return queue.Permanent(fmt.Errorf("实例 %s 的流程 %s 在版本 %d 中不存在", inst.ID, inst.WorkflowID, inst.DSLVersion))
		}
		user, err := e.userInfo(ctx, p.App, inst.RunAs)
		if err != nil {
			return err
		}
		var input any
		_ = json.Unmarshal(inst.Input, &input)
		host := &flowHostImpl{e: e, app: p.App, principal: e.flowPrincipal(p.App, wf, inst.RunAs), tx: tx, names: n, defs: defs}
		m, err := loadMachine(wf, host, inst.ID, input, inst.Context, inst.State, user, inst.StartedAt, seq, e.d.Now)
		if err != nil {
			return queue.Permanent(err)
		}
		host.depth = m.st.Depth
		m.position = inst.Position
		if call != nil {
			m.httpResult = httpRes
		}
		var out runOutcome
		switch {
		case now.Sub(inst.StartedAt) > MaxInstanceAge:
			out = runOutcome{Status: FlowFaulted, Error: flowErr("https://open-workflow-specification.org/spec/1.0.0/errors/timeout", 408, "timeout", "实例运行时长超过 365 天")}
		case seq == 1 && inst.Position == "/do":
			if ferr := m.start(ctx); ferr != nil {
				out = runOutcome{Status: FlowFaulted, Error: ferr}
				break
			}
			out = m.run(ctx, resume)
		default:
			out = m.run(ctx, resume)
		}
		if out.HTTP != nil {
			out.WaitingFor = map[string]any{"http": out.HTTP, "fromSeq": p.Seq}
			*pending, *pendingDefs = out.HTTP, defs
		}
		if err := saveRun(ctx, tx, n, inst.ID, m, out, e.d.Now()); err != nil {
			return err
		}
		if parent := m.st.Parent; parent != nil && (out.Status == FlowCompleted || out.Status == FlowFaulted) {
			// 子流程结束：推进等待它的父实例
			pseq, err := nextSeq(ctx, tx, n, *parent)
			if err != nil {
				return err
			}
			if err := enqueueStep(ctx, tx, p.App, *parent, pseq, nil, "", time.Time{}); err != nil {
				return err
			}
		}
		switch {
		case out.HTTP != nil:
		case out.Status == FlowRunning || (out.Status == FlowWaiting && !out.RunAt.IsZero()):
			outcome.Continue = &queue.Continuation{RunAt: out.RunAt, NextSeq: m.nextSeq, UniqueKey: stepUniqueKey(inst.ID, m.nextSeq)}
		case out.Status == FlowFaulted:
			e.d.Logger.Warn("流程实例出错", "app", p.App, "instance", inst.ID, "error", out.Error)
		}
		return nil
	})
}

// SyncRequest 是被 Action 同步调用的流程（第 11.4.2 节）。
type SyncRequest struct {
	App          string
	WorkflowName string
	Input        any
	Caller       *contract.Principal // Action 的调用者（run_as = 调用者，通道 ChannelWorkflow）
	OuterCallID  string
	QueryOnly    bool // kind: query 的动作：只能调用 query 能力（第 5.9.1 节）
}

// RunSync 在调用请求内同步执行流程：不经过任务队列，仍写 flow_instance / flow_step；总时长 10 秒；
// 实例 ID = UUIDv5(外层调用 ID)，已结束的实例直接返回保存的输出。
func (e *Engine) RunSync(ctx context.Context, r SyncRequest) (any, error) {
	defs, err := e.d.Defs.Current(ctx, r.App)
	if err != nil {
		return nil, err
	}
	wf := defs.WorkflowByName(r.WorkflowName)
	if wf == nil {
		return nil, contract.Errorf(contract.CodeInternal, "流程 %s 不存在", r.WorkflowName)
	}
	if !wf.SyncCompatible() {
		return nil, contract.Errorf(contract.CodeInternal, "流程 %s 含 wait / listen，不能同步执行", r.WorkflowName)
	}
	runCtx, cancel := context.WithTimeout(ctx, SyncTimeout)
	defer cancel()
	// 事务不随超时取消（超时后仍需保存 faulted 状态）；执行与内部调用使用 runCtx。
	txCtx := context.WithoutCancel(runCtx)
	id := SyncInstanceID(r.OuterCallID)
	now := e.d.Now()
	input := normalizeJSON(r.Input)
	if input == nil {
		input = map[string]any{}
	}
	user, err := e.userInfo(runCtx, r.App, r.Caller.UserID)
	if err != nil {
		return nil, err
	}
	var result any
	var resultErr error
	err = appTx(txCtx, e.d.DB, r.App, false, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		st := &flowState{Frames: []*frame{{List: "/do", Kind: "root"}}, Carry: input, Depth: contract.ChainDepth(runCtx)}
		stJSON, _ := json.Marshal(st)
		inJSON, _ := json.Marshal(input)
		if _, _, err := insertInstance(ctx, tx, n, &instanceRow{ID: id, WorkflowID: wf.ID, DSLVersion: defs.Version, Status: FlowRunning,
			Input: inJSON, Context: json.RawMessage(`{}`), State: stJSON, Position: "/do", RunAs: r.Caller.UserID, StartedAt: now}); err != nil {
			return err
		}
		inst, err := lockInstance(ctx, tx, n, id)
		if err != nil {
			return err
		}
		if inst.Status == FlowCompleted {
			st := &flowState{}
			_ = json.Unmarshal(inst.State, st)
			result = st.Output
			return nil
		}
		seq, err := nextSeq(ctx, tx, n, id)
		if err != nil {
			return err
		}
		p := *r.Caller
		p.Channel, p.App = contract.ChannelWorkflow, r.App
		host := &flowHostImpl{e: e, app: r.App, principal: &p, tx: tx, queryOnly: r.QueryOnly, names: n, defs: defs}
		m, err := loadMachine(wf, host, id, input, inst.Context, inst.State, user, inst.StartedAt, seq, e.d.Now)
		if err != nil {
			return err
		}
		m.sync = true
		host.depth = m.st.Depth
		var out runOutcome
		if seq == 1 {
			if ferr := m.start(runCtx); ferr != nil {
				out = runOutcome{Status: FlowFaulted, Error: ferr}
			}
		}
		if out.Status == "" {
			out = m.run(runCtx, nil)
		}
		if out.Status == FlowFaulted && runCtx.Err() != nil {
			out.Error = flowErr("https://open-workflow-specification.org/spec/1.0.0/errors/timeout", 408, "timeout", "同步流程超过 10 秒")
		}
		if err := saveRun(ctx, tx, n, id, m, out, e.d.Now()); err != nil {
			return err
		}
		switch out.Status {
		case FlowCompleted:
			result = out.Output
		case FlowFaulted:
			if runCtx.Err() != nil {
				resultErr = contract.Errorf(contract.CodeUnavailable, "流程执行超时")
			} else if out.Error.Code != "" {
				resultErr = contract.Errorf(contract.Code(out.Error.Code), "%s", out.Error.Detail)
			} else {
				resultErr = contract.Errorf(contract.CodeInternal, "流程执行失败：%s", out.Error.Error())
			}
		default:
			resultErr = contract.Errorf(contract.CodeInternal, "同步流程未结束（%s）", out.Status)
		}
		return nil
	})
	if err != nil {
		if runCtx.Err() != nil {
			return nil, contract.Errorf(contract.CodeUnavailable, "流程执行超时")
		}
		return nil, err
	}
	return result, resultErr
}
