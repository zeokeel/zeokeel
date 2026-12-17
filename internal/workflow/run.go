package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/open-workflow-specification/sdk-go/v4/model"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
	"github.com/zeokeel/zeokeel/internal/workflow/script"
)

// subflowNamespace 是子流程实例 ID（UUIDv5）的命名空间。
var subflowNamespace = uuid.MustParse("6b1f3c1e-7c55-4d0e-9a51-2f7a3e0c9d11")

// runHost 是 run: script / run: workflow 需要的宿主能力（flowHostImpl 实现）。
type runHost interface {
	// runScript 运行 Script 资源；outerKey 是该步骤的幂等键（内部 mutation 的幂等键由它派生）。
	runScript(ctx context.Context, name string, input any, user *expr.User, outerKey string) (any, error)
	// startChild 以 key 幂等地启动子流程实例；parent 非空时子流程结束后推进父实例。
	startChild(ctx context.Context, workflowName string, input any, key string, depth int, parent *uuid.UUID) (uuid.UUID, error)
}

// subflowResult 是子流程结束时恢复父流程的结果。
type subflowResult struct {
	Output any
	Err    *FlowError
}

// scriptName 解析 run.script.source：endpoint 为 "script:<名称>"（第 5.7 节，只能运行 Script 资源）。
func scriptName(s *model.Script) (string, error) {
	if s.InlineCode != nil {
		return "", fmt.Errorf("run: script 只能运行 Script 资源，不能内联代码")
	}
	if s.Language != "javascript" && s.Language != "js" {
		return "", fmt.Errorf("run: script 只支持 javascript")
	}
	if s.External == nil || s.External.Endpoint == nil {
		return "", fmt.Errorf("run: script 缺少 source")
	}
	name, ok := strings.CutPrefix(endpointSource(s.External.Endpoint), "script:")
	if !ok || name == "" {
		return "", fmt.Errorf("run.script.source.endpoint 必须是 script:<Script 名称>")
	}
	return name, nil
}

// checkRunTask 编译期检查 run 任务：只支持 script 与 workflow。
func checkRunTask(t *model.RunTask) error {
	switch {
	case t.Run.Script != nil:
		_, err := scriptName(t.Run.Script)
		return err
	case t.Run.Workflow != nil:
		return nil
	}
	return fmt.Errorf("只支持 run: script 与 run: workflow")
}

func (m *machine) execRun(ctx context.Context, item *model.TaskItem, t *model.RunTask, ptr string, tin any, task map[string]any, started time.Time) (runOutcome, bool) {
	h, ok := m.host.(runHost)
	if !ok {
		return m.fault(ctx, flowErr(model.ErrorTypeConfiguration, 400, "configuration", "宿主不支持 run 任务"), ptr, "run", tin, started)
	}
	key := IdempotencyKey(m.instanceID, ptr, m.forPath(), m.attempt())
	if s := t.Run.Script; s != nil {
		name, err := scriptName(s)
		if err != nil {
			return m.fault(ctx, flowErr(model.ErrorTypeConfiguration, 400, "configuration", err.Error()), ptr, "run", tin, started)
		}
		in := tin
		if s.Arguments != nil {
			v, ferr := m.evalValue(ctx, s.Arguments.Value, tin, task)
			if ferr != nil {
				return m.fault(ctx, ferr, ptr, "run", tin, started)
			}
			in = v
		}
		out, err := h.runScript(ctx, name, in, m.user, key)
		if err != nil {
			return m.fault(ctx, errorFromCall(err), ptr, "run", tin, started)
		}
		return m.complete(ctx, item, ptr, "run", tin, normalizeJSON(out), started, item.GetBase().Then)
	}
	w := t.Run.Workflow
	var in any = map[string]any{}
	if w.Input != nil {
		v, ferr := m.evalValue(ctx, w.Input, tin, task)
		if ferr != nil {
			return m.fault(ctx, ferr, ptr, "run", tin, started)
		}
		in = v
	}
	if m.st.Depth+1 > contract.MaxChainDepth {
		return m.fault(ctx, flowErr(model.ErrorTypeConfiguration, 400, "configuration", "子流程嵌套超过链深度上限"), ptr, "run", tin, started)
	}
	await := t.Run.Await == nil || *t.Run.Await
	var parent *uuid.UUID
	if await {
		parent = &m.instanceID
	}
	child, err := h.startChild(ctx, w.Name, in, key, m.st.Depth+1, parent)
	if err != nil {
		return m.fault(ctx, errorFromCall(err), ptr, "run", tin, started)
	}
	if !await {
		return m.complete(ctx, item, ptr, "run", tin, map[string]any{"instanceId": child.String()}, started, item.GetBase().Then)
	}
	return runOutcome{Status: FlowWaiting, WaitingFor: map[string]any{"subflow": child.String()}}, true
}

// resumeSubflow 以子流程的结果完成等待中的 run: workflow 任务。
func (m *machine) resumeSubflow(ctx context.Context, r *subflowResult) (runOutcome, bool) {
	f := m.top()
	list := m.wf.lists[f.List]
	if list == nil || f.Idx >= len(*list) {
		return runOutcome{}, false
	}
	item := (*list)[f.Idx]
	if _, ok := item.Task.(*model.RunTask); !ok {
		return runOutcome{}, false
	}
	ptr := fmt.Sprintf("%s/%d/%s", f.List, f.Idx, item.Key)
	m.position = ptr
	in := m.st.Carry
	if r.Err != nil {
		return m.fault(ctx, r.Err, ptr, "run", in, m.now())
	}
	return m.complete(ctx, item, ptr, "run", in, normalizeJSON(r.Output), m.now(), item.GetBase().Then)
}

func (h *flowHostImpl) runScript(ctx context.Context, name string, input any, user *expr.User, outer string) (any, error) {
	if h.defs == nil || h.defs.Scripts[name] == nil {
		return nil, contract.Errorf(contract.CodeInternal, "脚本 %s 不存在", name)
	}
	s := h.defs.Scripts[name]
	inJSON, err := json.Marshal(input)
	if err != nil {
		return nil, contract.Errorf(contract.CodeInvalidInput, "脚本输入无效")
	}
	su := scriptUserOf(user)
	res, err := h.e.d.Scripts.Run(ctx, script.Request{Source: s.Source, Timeout: time.Duration(s.TimeoutMs) * time.Millisecond, Input: inJSON,
		User: su, Now: h.e.d.Now(),
		Call: func(ctx context.Context, seq int, capID string, raw json.RawMessage) (json.RawMessage, error) {
			var a any
			if err := json.Unmarshal(raw, &a); err != nil {
				return nil, contract.Errorf(contract.CodeInvalidInput, "参数无效")
			}
			v, err := h.e.invokeForFlow(contract.WithChainDepth(ctx, h.depth+1), h.principal, capID, a, innerKey(outer, seq))
			if err != nil {
				return nil, err
			}
			return json.Marshal(v)
		}})
	if err != nil {
		return nil, err
	}
	var out any
	if len(res.Output) > 0 {
		_ = json.Unmarshal(res.Output, &out)
	}
	return out, nil
}

func (h *flowHostImpl) startChild(ctx context.Context, name string, input any, key string, depth int, parent *uuid.UUID) (uuid.UUID, error) {
	if h.tx == nil || h.defs == nil {
		return uuid.Nil, contract.Errorf(contract.CodeInternal, "同步执行的流程不能启动子流程")
	}
	wf := h.defs.WorkflowByName(name)
	if wf == nil {
		return uuid.Nil, contract.Errorf(contract.CodeNotFound, "流程 %s 不存在", name)
	}
	if input == nil {
		input = map[string]any{}
	}
	st := &flowState{Frames: []*frame{{List: "/do", Kind: "root"}}, Carry: input, Depth: depth, Parent: parent}
	stJSON, _ := json.Marshal(st)
	inJSON, _ := json.Marshal(input)
	trig := "subflow:" + key
	row := &instanceRow{ID: uuid.NewSHA1(subflowNamespace, []byte(key)), WorkflowID: wf.ID, DSLVersion: h.defs.Version, Status: FlowRunning,
		Input: inJSON, Context: json.RawMessage(`{}`), State: stJSON, Position: "/do", RunAs: h.principal.UserID, TriggerKey: &trig,
		StartedAt: h.e.d.Now()}
	n := h.names
	id, inserted, err := insertInstance(ctx, h.tx, n, row)
	if err != nil || !inserted {
		return id, err
	}
	seq, err := nextSeq(ctx, h.tx, n, id)
	if err != nil {
		return id, err
	}
	return id, enqueueStep(ctx, h.tx, h.app, id, seq, nil, "", time.Time{})
}

// subflowOutcome 读取子流程实例的结果；子流程尚未结束时返回 nil。子流程被取消时按错误处理。
func subflowOutcome(ctx context.Context, tx pgx.Tx, n store.AppNames, raw any) (*subflowResult, error) {
	s, _ := raw.(string)
	id, err := uuid.Parse(s)
	if err != nil {
		return &subflowResult{Err: flowErr(model.ErrorTypeRuntime, 500, "runtime", "子流程 ID 无效")}, nil
	}
	child, err := getInstance(ctx, tx, n, id)
	if err != nil {
		return nil, err
	}
	if child == nil {
		return &subflowResult{Err: flowErr(model.ErrorTypeRuntime, 500, "runtime", "子流程实例不存在")}, nil
	}
	switch child.Status {
	case FlowCompleted:
		var st flowState
		_ = json.Unmarshal(child.State, &st)
		return &subflowResult{Output: st.Output}, nil
	case FlowFaulted:
		var fe FlowError
		if len(child.Error) == 0 || json.Unmarshal(child.Error, &fe) != nil {
			fe = *flowErr(model.ErrorTypeRuntime, 500, "runtime", "子流程出错")
		}
		return &subflowResult{Err: &fe}, nil
	case FlowCancelled:
		return &subflowResult{Err: flowErr(model.ErrorTypeRuntime, 500, "runtime", "子流程已取消")}, nil
	}
	return nil, nil
}

// stepExhausted 是推进任务的死信回调：重试到上限或永久性错误后，把仍未结束的实例置为 faulted（内部推进失败），
// 并推进等待它的父实例。
func (e *Engine) stepExhausted(ctx context.Context, j *queue.Job, cause error) {
	var p stepPayload
	if json.Unmarshal(j.Payload, &p) != nil {
		return
	}
	err := appTx(ctx, e.d.DB, p.App, false, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		inst, err := lockInstance(ctx, tx, n, p.InstanceID)
		if err != nil || inst == nil || (inst.Status != FlowRunning && inst.Status != FlowWaiting) {
			return err
		}
		fe := flowErr(model.ErrorTypeRuntime, 500, "runtime", "内部推进失败："+truncateRunes(cause.Error(), 500))
		fe.Instance = inst.Position
		if _, err := tx.Exec(ctx, sqlq("instance_fault", n), inst.ID, jsonOrNil(fe)); err != nil {
			return err
		}
		return notifyParentOf(ctx, tx, n, p.App, inst.State)
	})
	if err != nil {
		e.d.Logger.Error("标记流程实例失败", "app", p.App, "instance", p.InstanceID, "err", err)
	}
}
