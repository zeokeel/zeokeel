package workflow

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 第 5.7 节 fork（P1）：分支按顺序执行，输出为各分支输出的数组；compete 时为第一个完成的分支输出。
func TestForkCollectsBranchOutputs(t *testing.T) {
	te := newTestEnv(t)
	te.publish(t, 1, wfResource("f", "flw_f", flowSpec(te.app, `{"type": "x.y"}`, `[
	  {"f": {"fork": {"branches": [
	     {"a": {"set": {"v": "${ input.n + 1.0 }"}}},
	     {"b": {"set": {"v": "${ input.n * 10.0 }"}}}]}}},
	  {"g": {"fork": {"compete": true, "branches": [
	     {"c": {"set": {"w": "${ size(output) }"}}},
	     {"d": {"set": {"w": 0}}}]}}}]`)))
	in := te.runOne(t, map[string]any{"n": 2})
	if in.Status != FlowCompleted {
		t.Fatalf("%s %s", in.Status, in.Error)
	}
	if out := instanceOutput(t, in).(map[string]any); out["w"] != 2.0 {
		t.Fatalf("compete 取第一个分支，且每个分支的输入为 fork 的输入（上一步输出两个元素）: %v", out)
	}
	steps := te.steps(t, in.ID)
	if len(steps) == 0 {
		t.Fatal("应记录步骤")
	}
}

func TestForkOutputArray(t *testing.T) {
	te := newTestEnv(t)
	te.publish(t, 1, wfResource("f", "flw_f", flowSpec(te.app, `{"type": "x.y"}`, `[
	  {"f": {"fork": {"branches": [
	     {"a": {"set": {"v": "${ input.n + 1.0 }"}}},
	     {"b": {"set": {"v": "${ input.n * 10.0 }"}}}]}}}]`)))
	in := te.runOne(t, map[string]any{"n": 2})
	out, ok := instanceOutput(t, in).([]any)
	if in.Status != FlowCompleted || !ok || len(out) != 2 || out[0].(map[string]any)["v"] != 3.0 || out[1].(map[string]any)["v"] != 20.0 {
		t.Fatalf("%s %v %s", in.Status, instanceOutput(t, in), in.Error)
	}
}

// run: script 运行 Script 资源：参数为 script.arguments（省略时为任务输入）；内部 mutation 的幂等键由该步骤的幂等键派生。
func TestRunScriptInFlow(t *testing.T) {
	te := newTestEnv(t)
	te.caps[te.app+".opp.update"] = [2]bool{false, true}
	te.publish(t, 1, scriptResource("bump", "scr_b", `async function main(ctx, input) {
	    await ctx.call("`+te.app+`.opp.update", {n: input.n});
	    return {doubled: input.n * 2, user: ctx.user.id};
	  }`),
		wfResource("r", "flw_r", flowSpec(te.app, `{"type": "x.y"}`, `[
	  {"r": {"run": {"script": {"language": "javascript", "source": {"endpoint": "script:bump"}, "arguments": {"n": "${ input.k }"}}}}}]`)))
	in := te.runOne(t, map[string]any{"k": 4})
	if in.Status != FlowCompleted {
		t.Fatalf("%s %s", in.Status, in.Error)
	}
	if out := instanceOutput(t, in).(map[string]any); out["doubled"] != 8.0 || out["user"] != contract.SystemUserID.String() {
		t.Fatalf("%v", out)
	}
	calls := te.inv.Calls()
	outer := IdempotencyKey(in.ID, "/do/0/r", "", 1)
	if len(calls) != 1 || calls[0].P.Channel != contract.ChannelWorkflow || calls[0].Args["idempotency_key"] != innerKey(outer, 1) {
		t.Fatalf("%+v", calls)
	}
}

func TestCompileRunTask(t *testing.T) {
	compile := func(do string) error {
		_, err := CompileWorkflow(WorkflowResource{ID: "w", Name: "w", Spec: []byte(flowSpec("crm", "", do))}, testEngine, nil, "paas.example.com")
		return err
	}
	if err := compile(`[{"r": {"run": {"script": {"language": "javascript", "code": "1"}}}}]`); err == nil {
		t.Fatal("只能运行 Script 资源，不能内联代码")
	}
	if err := compile(`[{"r": {"run": {"shell": {"command": "ls"}}}}]`); err == nil {
		t.Fatal("不支持 run: shell")
	}
	if err := compile(`[{"r": {"run": {"script": {"language": "python", "source": {"endpoint": "script:s"}}}}}]`); err == nil {
		t.Fatal("只支持 javascript")
	}
}

// run: workflow 启动子流程：await（默认）时父流程等待子流程结束并以其输出为任务输出；子流程出错时父任务出错（可捕获）。
func TestRunWorkflowAwaitsChild(t *testing.T) {
	te := newTestEnv(t)
	te.publish(t, 1,
		wfResource("child", "flw_c", flowSpec(te.app, "", `[{"w": {"wait": {"seconds": 0}}}, {"s": {"set": {"got": "${ input.v }"}}}]`)),
		wfResource("parent", "flw_p", flowSpec(te.app, `{"type": "x.y"}`, `[
	  {"r": {"run": {"workflow": {"namespace": "`+te.app+`", "name": "child", "version": "1.0.0", "input": {"v": "${ input.v }"}}}}},
	  {"s": {"set": {"res": "${ output.got }"}}}]`)))
	te.emit(t, "x.y", te.app+"/o", map[string]any{"v": "hi"})
	te.runJobs(t, 20)
	var parent, child *instanceRow
	for _, in := range te.instances(t) {
		switch in.WorkflowID {
		case "flw_p":
			parent = in
		case "flw_c":
			child = in
		}
	}
	if child == nil || child.Status != FlowCompleted {
		t.Fatalf("子流程: %+v", child)
	}
	if parent == nil || parent.Status != FlowCompleted || instanceOutput(t, parent).(map[string]any)["res"] != "hi" {
		t.Fatalf("父流程: %+v %v", parent, instanceOutput(t, parent))
	}
}

func TestRunWorkflowChildFaultPropagates(t *testing.T) {
	te := newTestEnv(t)
	te.publish(t, 1,
		wfResource("child", "flw_c", flowSpec(te.app, "", `[{"x": {"raise": {"error": {"type": "https://e/x", "status": 422, "title": "bad"}}}}]`)),
		wfResource("parent", "flw_p", flowSpec(te.app, `{"type": "x.y"}`, `[
	  {"t": {"try": [{"r": {"run": {"workflow": {"namespace": "`+te.app+`", "name": "child", "version": "1.0.0"}}}}],
	     "catch": {"do": [{"c": {"set": {"caught": "${ task.error.status }"}}}]}}}]`)))
	te.emit(t, "x.y", te.app+"/o", map[string]any{})
	te.runJobs(t, 20)
	for _, in := range te.instances(t) {
		if in.WorkflowID == "flw_p" && (in.Status != FlowCompleted || instanceOutput(t, in).(map[string]any)["caught"] != 422.0) {
			t.Fatalf("%s %v %s", in.Status, instanceOutput(t, in), in.Error)
		}
	}
}

func TestRunWorkflowNoAwait(t *testing.T) {
	te := newTestEnv(t)
	te.publish(t, 1,
		wfResource("child", "flw_c", flowSpec(te.app, "", `[{"w": {"wait": {"hours": 1}}}]`)),
		wfResource("parent", "flw_p", flowSpec(te.app, `{"type": "x.y"}`, `[
	  {"r": {"run": {"await": false, "workflow": {"namespace": "`+te.app+`", "name": "child", "version": "1.0.0"}}}}]`)))
	te.emit(t, "x.y", te.app+"/o", map[string]any{})
	te.runJobs(t, 10)
	n := 0
	for _, in := range te.instances(t) {
		if in.WorkflowID == "flw_p" && in.Status != FlowCompleted {
			t.Fatalf("不等待子流程: %s", in.Status)
		}
		if in.WorkflowID == "flw_c" {
			n++
		}
	}
	if n != 1 {
		t.Fatal("应启动子流程")
	}
}

func subflowEnv(t *testing.T, catch bool) (*testEnv, func() (*instanceRow, *instanceRow)) {
	t.Helper()
	te := newTestEnv(t)
	run := `{"r": {"run": {"workflow": {"namespace": "` + te.app + `", "name": "child", "version": "1.0.0"}}}}`
	do := `[` + run + `]`
	if catch {
		do = `[{"t": {"try": [` + run + `], "catch": {"do": [{"c": {"set": {"caught": "${ task.error.title }"}}}]}}}]`
	}
	te.publish(t, 1,
		wfResource("child", "flw_c", flowSpec(te.app, "", `[{"w": {"wait": {"hours": 1}}}]`)),
		wfResource("parent", "flw_p", flowSpec(te.app, `{"type": "x.y"}`, do)))
	te.emit(t, "x.y", te.app+"/o", map[string]any{})
	te.runJobs(t, 10)
	get := func() (parent, child *instanceRow) {
		for _, in := range te.instances(t) {
			switch in.WorkflowID {
			case "flw_p":
				parent = in
			case "flw_c":
				child = in
			}
		}
		return
	}
	if p, c := get(); p == nil || c == nil || p.Status != FlowWaiting || c.Status != FlowWaiting {
		t.Fatalf("父流程应等待子流程: %+v %+v", p, c)
	}
	return te, get
}

// 子流程被取消时父流程的 run: workflow 任务得到错误（可被 try 捕获），不再停在 waiting。
func TestRunWorkflowChildCancelledFailsParent(t *testing.T) {
	te, get := subflowEnv(t, true)
	_, c := get()
	if _, err := te.e.CancelFlow(context.Background(), p(uuid.New()), te.app, c.ID); err != nil {
		t.Fatal(err)
	}
	te.runJobs(t, 10)
	par, _ := get()
	if par.Status != FlowCompleted || instanceOutput(t, par).(map[string]any)["caught"] == nil {
		t.Fatalf("%s %v %s", par.Status, instanceOutput(t, par), par.Error)
	}
}

func TestRunWorkflowChildCancelledFaultsParentWithoutTry(t *testing.T) {
	te, get := subflowEnv(t, false)
	_, c := get()
	te.e.CancelFlow(context.Background(), p(uuid.New()), te.app, c.ID)
	te.runJobs(t, 10)
	if par, _ := get(); par.Status != FlowFaulted {
		t.Fatalf("%s", par.Status)
	}
}

// 父流程被取消时级联取消正在等待的子流程。
func TestCancelParentCascadesToChild(t *testing.T) {
	te, get := subflowEnv(t, false)
	par, _ := get()
	if _, err := te.e.CancelFlow(context.Background(), p(uuid.New()), te.app, par.ID); err != nil {
		t.Fatal(err)
	}
	te.runJobs(t, 5)
	if par, c := get(); par.Status != FlowCancelled || c.Status != FlowCancelled {
		t.Fatalf("%s %s", par.Status, c.Status)
	}
}

// 推进任务最终失败（进入死信）时实例置为 faulted（内部推进失败），并通知等待它的父流程。
func TestStepJobDeadLetterFaultsInstanceAndParent(t *testing.T) {
	te, get := subflowEnv(t, true)
	_, c := get()
	te.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE `+te.names.SysSchema+`.flow_instance SET context = '"坏"', waiting_for = '{"until": "2000-01-01T00:00:00Z"}' WHERE id = $1`, c.ID)
		return err
	})
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.job SET run_at = now() WHERE kind = $1 AND status = 'queued'`, KindWorkflowStep)
		return err
	})
	te.runJobs(t, 10)
	par, c := get()
	if c.Status != FlowFaulted || !strings.Contains(string(c.Error), "内部推进失败") {
		t.Fatalf("子实例: %s %s", c.Status, c.Error)
	}
	if par.Status != FlowCompleted || instanceOutput(t, par).(map[string]any)["caught"] == nil {
		t.Fatalf("父实例: %s %s", par.Status, par.Error)
	}
}
