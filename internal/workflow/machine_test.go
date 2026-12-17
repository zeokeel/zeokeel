package workflow

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/expr"
)

type fakeCall struct {
	cap  string
	args any
	key  string
}

type fakeHost struct {
	calls   []fakeCall
	emits   []*CloudEvent
	respond func(c fakeCall) (any, error)
}

func (h *fakeHost) call(_ context.Context, capability string, args any, key string) (any, error) {
	c := fakeCall{capability, args, key}
	h.calls = append(h.calls, c)
	if h.respond != nil {
		return h.respond(c)
	}
	return map[string]any{"id": "r1"}, nil
}
func (h *fakeHost) emit(_ context.Context, e *CloudEvent) error {
	h.emits = append(h.emits, e)
	return nil
}
func (h *fakeHost) eventSource() string { return "zeokeel://dep/crm" }

func compileT(t *testing.T, do string, extra ...string) *Workflow {
	t.Helper()
	spec := `{"document": {"dsl": "1.1.0", "namespace": "crm", "name": "x", "version": "1.0.0"}, "evaluate": {"language": "cel"}` +
		strings.Join(extra, "") + `, "do": ` + do + `}`
	wf, err := CompileWorkflow(WorkflowResource{ID: "flw_t", Name: "x", Spec: []byte(spec)}, testEngine, time.UTC, "paas.example.com")
	if err != nil {
		t.Fatal(err)
	}
	return wf
}

var testUser = &expr.User{ID: contract.SystemUserID.String(), Roles: []string{"admin"}}

func runT(t *testing.T, wf *Workflow, h *fakeHost, input any) (*machine, runOutcome) {
	t.Helper()
	m := newMachine(wf, h, uuid.MustParse("0193a5c0-0000-7000-8000-000000000001"), input, testUser, nil)
	if err := m.start(context.Background()); err != nil {
		t.Fatal(err)
	}
	return m, m.run(context.Background(), nil)
}

func TestMachineSequenceCallSetExport(t *testing.T) {
	wf := compileT(t, `[
	  {"c": {"call": "zeokeel", "with": {"capability": "crm.contract.create", "args": {"n": "${ input.name + '!' }"}},
	         "export": {"as": "${ {'contractId': output.id} }"}}},
	  {"s": {"set": {"cid": "${ context.contractId }", "prev": "${ output.id }", "u": "${ user.id }"}}}
	]`)
	h := &fakeHost{}
	m, out := runT(t, wf, h, map[string]any{"name": "a"})
	if out.Status != FlowCompleted {
		t.Fatalf("%+v", out)
	}
	if len(h.calls) != 1 || h.calls[0].cap != "crm.contract.create" || h.calls[0].args.(map[string]any)["n"] != "a!" {
		t.Fatalf("calls %+v", h.calls)
	}
	wantKey := IdempotencyKey(m.instanceID, "/do/0/c", "", 1)
	if h.calls[0].key != wantKey {
		t.Fatalf("幂等键 %s，期望 %s", h.calls[0].key, wantKey)
	}
	o := out.Output.(map[string]any)
	if o["cid"] != "r1" || o["prev"] != "r1" || o["u"] != contract.SystemUserID.String() {
		t.Fatalf("output %+v", o)
	}
	if len(m.steps) != 2 || m.steps[0].Seq != 1 || m.steps[1].Position != "/do/1/s" || m.steps[1].Status != "succeeded" {
		t.Fatalf("steps %+v", m.steps)
	}
}

func TestMachineIfSkipAndSwitchJump(t *testing.T) {
	wf := compileT(t, `[
	  {"skip": {"if": "${ false }", "set": {"x": 1}}},
	  {"sw": {"switch": [{"big": {"when": "${ input.n > 10.0 }", "then": "big"}}, {"other": {"then": "small"}}]}},
	  {"small": {"set": {"r": "small"}, "then": "end"}},
	  {"big": {"set": {"r": "big"}}}
	]`)
	m, out := runT(t, wf, &fakeHost{}, map[string]any{"n": 20.0})
	if out.Status != FlowCompleted || out.Output.(map[string]any)["r"] != "big" {
		t.Fatalf("%+v", out)
	}
	if m.steps[0].Status != "skipped" {
		t.Fatalf("steps %+v", m.steps)
	}
	_, out = runT(t, wf, &fakeHost{}, map[string]any{"n": 1.0})
	if out.Output.(map[string]any)["r"] != "small" {
		t.Fatalf("%+v", out)
	}
}

func TestMachineForLoopKeysAndVars(t *testing.T) {
	wf := compileT(t, `[
	  {"loop": {"for": {"each": "c", "in": "${ input.items }"}, "do": [
	    {"call": {"call": "zeokeel:1.0.0@default", "with": {"capability": "crm.x.update", "args": {"v": "${ task.c }", "i": "${ task.index }"}}}}
	  ]}}
	]`)
	h := &fakeHost{}
	m, out := runT(t, wf, h, map[string]any{"items": []any{"a", "b", "c"}})
	if out.Status != FlowCompleted || len(h.calls) != 3 {
		t.Fatalf("%+v %+v", out, h.calls)
	}
	keys := map[string]bool{}
	for i, c := range h.calls {
		a := c.args.(map[string]any)
		if a["v"] != []string{"a", "b", "c"}[i] || a["i"] != float64(i) {
			t.Fatalf("args %+v", a)
		}
		want := IdempotencyKey(m.instanceID, "/do/0/loop/do/0/call", []string{"0", "1", "2"}[i], 1)
		if c.key != want {
			t.Fatalf("第 %d 次迭代的幂等键错误", i)
		}
		keys[c.key] = true
	}
	if len(keys) != 3 {
		t.Fatal("各次迭代的幂等键必须不同")
	}
}

func TestMachineForLimit(t *testing.T) {
	wf := compileT(t, `[{"loop": {"for": {"in": "${ input.items }"}, "do": [{"s": {"set": {"a": 1}}}]}}]`)
	items := make([]any, MaxForItems+1)
	_, out := runT(t, wf, &fakeHost{}, map[string]any{"items": items})
	if out.Status != FlowFaulted {
		t.Fatalf("%+v", out)
	}
}

func TestMachineTryCatchDo(t *testing.T) {
	wf := compileT(t, `[
	  {"t": {"try": [{"c": {"call": "zeokeel", "with": {"capability": "crm.x.do", "args": {}}}}],
	         "catch": {"errors": {"with": {"status": 403}}, "as": "err", "do": [{"h": {"set": {"code": "${ task.err.code }"}}}]}}}
	]`)
	h := &fakeHost{respond: func(fakeCall) (any, error) { return nil, contract.Errorf(contract.CodeForbidden, "no") }}
	_, out := runT(t, wf, h, map[string]any{})
	if out.Status != FlowCompleted || out.Output.(map[string]any)["code"] != "forbidden" {
		t.Fatalf("%+v", out)
	}
	// 不匹配的错误不被捕获
	h.respond = func(fakeCall) (any, error) { return nil, contract.Errorf(contract.CodeNotFound, "x") }
	_, out = runT(t, wf, h, map[string]any{})
	if out.Status != FlowFaulted || out.Error.Code != "not_found" || out.Error.Instance != "/do/0/t/try/0/c" {
		t.Fatalf("%+v", out.Error)
	}
}

func TestMachineRetryYieldsWithBackoffAndNewKey(t *testing.T) {
	wf := compileT(t, `[
	  {"t": {"try": [{"c": {"call": "zeokeel", "with": {"capability": "crm.x.do", "args": {}}}}],
	         "catch": {"retry": {"delay": {"seconds": 10}, "backoff": {"exponential": {}}, "limit": {"attempt": {"count": 2}}}}}}
	]`)
	n := 0
	h := &fakeHost{respond: func(fakeCall) (any, error) {
		n++
		return nil, contract.Errorf(contract.CodeUnavailable, "down")
	}}
	m, out := runT(t, wf, h, map[string]any{})
	if out.Status != FlowRunning || out.RunAt.Sub(time.Now()) < 9*time.Second {
		t.Fatalf("应让出并在 10 秒后重试: %+v", out)
	}
	// 持久化后恢复
	m2 := reload(t, m, h)
	out = m2.run(context.Background(), nil)
	if out.Status != FlowRunning || out.RunAt.Sub(time.Now()) < 19*time.Second {
		t.Fatalf("第二次重试应指数退避 20 秒: %+v", out)
	}
	m3 := reload(t, m2, h)
	out = m3.run(context.Background(), nil)
	if out.Status != FlowFaulted || n != 3 {
		t.Fatalf("重试次数用尽后应 faulted: %+v n=%d", out, n)
	}
	if h.calls[0].key == h.calls[1].key || h.calls[1].key == h.calls[2].key {
		t.Fatal("每次重试的执行序号不同，幂等键应不同")
	}
	if h.calls[1].key != IdempotencyKey(m.instanceID, "/do/0/t/try/0/c", "", 2) {
		t.Fatal("第二次执行的幂等键错误")
	}
}

func reload(t *testing.T, m *machine, h flowHost) *machine {
	t.Helper()
	b, err := m.contextJSON()
	if err != nil {
		t.Fatal(err)
	}
	sb, err := m.stateJSON()
	if err != nil {
		t.Fatal(err)
	}
	in, _ := json.Marshal(m.input)
	var input any
	json.Unmarshal(in, &input)
	m2, err := loadMachine(m.wf, h, m.instanceID, input, b, sb, m.user, m.startedAt, m.nextSeq, nil)
	if err != nil {
		t.Fatal(err)
	}
	return m2
}

func TestMachineRaiseUncaught(t *testing.T) {
	wf := compileT(t, `[{"r": {"raise": {"error": {"type": "https://example.com/errors/bad", "status": 422, "title": "坏了", "detail": "${ 'x' + 'y' }"}}}}]`)
	_, out := runT(t, wf, &fakeHost{}, nil)
	if out.Status != FlowFaulted || out.Error.Status != 422 || out.Error.Detail != "xy" || out.Error.Title != "坏了" {
		t.Fatalf("%+v", out.Error)
	}
}

func TestMachineWaitThenResume(t *testing.T) {
	wf := compileT(t, `[{"w": {"wait": {"minutes": 5}}}, {"s": {"set": {"done": true}}}]`)
	h := &fakeHost{}
	m, out := runT(t, wf, h, map[string]any{})
	if out.Status != FlowWaiting || out.WaitingFor["until"] == nil || out.RunAt.Sub(time.Now()) < 4*time.Minute {
		t.Fatalf("%+v", out)
	}
	m2 := reload(t, m, h)
	out = m2.run(context.Background(), nil)
	if out.Status != FlowCompleted || out.Output.(map[string]any)["done"] != true {
		t.Fatalf("%+v", out)
	}
	if m2.nextSeq != 3 {
		t.Fatalf("nextSeq %d", m2.nextSeq)
	}
}

func TestMachineListenEventAndTimeout(t *testing.T) {
	wf := compileT(t, `[
	  {"t": {"try": [{"l": {"listen": {"to": {"one": {"with": {"type": "a.approval.completed", "data": {"result": "approved"}}}}}, "timeout": {"after": {"hours": 1}}}}],
	         "catch": {"errors": {"with": {"status": 408}}, "do": [{"to": {"set": {"timedOut": true}}}]}}},
	  {"s": {"set": {"r": "${ output }"}}}
	]`)
	h := &fakeHost{}
	m, out := runT(t, wf, h, map[string]any{})
	if out.Status != FlowWaiting || out.RunAt.IsZero() {
		t.Fatalf("%+v", out)
	}
	fs := listenFilters(out.WaitingFor)
	e := &CloudEvent{ID: "e1", Type: "a.approval.completed", Data: json.RawMessage(`{"result":"approved"}`)}
	if !matchesAny(fs, e) {
		t.Fatal("事件应匹配")
	}
	m2 := reload(t, m, h)
	out = m2.run(context.Background(), &resumeInput{Event: e})
	if out.Status != FlowCompleted {
		t.Fatalf("%+v", out)
	}
	r := out.Output.(map[string]any)["r"].([]any)
	if r[0].(map[string]any)["id"] != "e1" {
		t.Fatalf("%+v", r)
	}
	m3 := reload(t, m, h)
	out = m3.run(context.Background(), &resumeInput{Timeout: true})
	if out.Status != FlowCompleted || out.Output.(map[string]any)["r"].(map[string]any)["timedOut"] != true {
		t.Fatalf("超时应被 try 捕获: %+v", out)
	}
}

func TestMachineYieldsAfterBudget(t *testing.T) {
	wf := compileT(t, `[{"loop": {"for": {"in": "${ input.items }"}, "do": [{"s": {"set": {"i": "${ task.index }"}}}]}}]`)
	h := &fakeHost{}
	m, out := runT(t, wf, h, map[string]any{"items": make([]any, 120)})
	if out.Status != FlowRunning {
		t.Fatalf("超过 50 个任务应让出: %+v", out)
	}
	total := len(m.steps)
	for i := 0; i < 5 && out.Status == FlowRunning; i++ {
		m = reload(t, m, h)
		out = m.run(context.Background(), nil)
		total += len(m.steps)
	}
	if out.Status != FlowCompleted || total != 121 {
		t.Fatalf("%+v total=%d", out, total)
	}
}

func TestMachineSyncRejectsWait(t *testing.T) {
	wf := compileT(t, `[{"w": {"wait": {"seconds": 1}}}]`)
	m := newMachine(wf, &fakeHost{}, uuid.New(), nil, testUser, nil)
	m.sync = true
	if out := m.run(context.Background(), nil); out.Status != FlowFaulted {
		t.Fatalf("%+v", out)
	}
}

func TestMachineEmitDepth(t *testing.T) {
	wf := compileT(t, `[{"e": {"emit": {"event": {"with": {"type": "com.x.custom", "subject": "crm/x", "data": {"v": "${ input.v }"}}}}}}]`)
	h := &fakeHost{}
	m := newMachine(wf, h, uuid.New(), map[string]any{"v": 1.0}, testUser, nil)
	m.st.Depth = 2
	out := m.run(context.Background(), nil)
	if out.Status != FlowCompleted || len(h.emits) != 1 || h.emits[0].Depth != 3 || string(h.emits[0].Data) != `{"v":1}` || h.emits[0].Source != "zeokeel://dep/crm" {
		t.Fatalf("%+v %+v", out, h.emits)
	}
}

func TestMachineContextLimit(t *testing.T) {
	wf := compileT(t, `[{"s": {"set": {"a": 1}, "export": {"as": "${ {'big': input.big} }"}}}]`)
	_, out := runT(t, wf, &fakeHost{}, map[string]any{"big": strings.Repeat("x", MaxContextBytes)})
	if out.Status != FlowFaulted {
		t.Fatalf("%+v", out)
	}
}

func TestMachineExpressionErrorFaults(t *testing.T) {
	wf := compileT(t, `[{"s": {"set": {"a": "${ input.missing.x }"}}}]`)
	_, out := runT(t, wf, &fakeHost{}, map[string]any{})
	if out.Status != FlowFaulted || out.Error.Title != "expression" {
		t.Fatalf("%+v", out)
	}
}

func TestMachineEventVariableAndOutputAs(t *testing.T) {
	wf := compileT(t, `[{"s": {"set": {"t": "${ event.type }"}, "output": {"as": "${ output.t + '!' }"}}}]`,
		`, "output": {"as": "${ {'final': output} }"}`)
	m := newMachine(wf, &fakeHost{}, uuid.New(), nil, testUser, nil)
	m.st.Event = &CloudEvent{Type: "x.y"}
	out := m.run(context.Background(), nil)
	if out.Status != FlowCompleted || out.Output.(map[string]any)["final"] != "x.y!" {
		t.Fatalf("%+v", out)
	}
}
