// Port of DSH packages/jobs/tool-jobs/tests/tool-jobs.spec.ts: setup,
// rendering, and the three control tools.

package tooljobs

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/jobs/jobs"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

const noController = "background jobs unavailable: no job controller serves this agent (load @deepseek-ai/dsh-tool-jobs in its composition)"

func valueMap(t *testing.T, result tools.ToolExecutionResult) map[string]any {
	t.Helper()
	if result.IsError {
		t.Fatalf("expected success, got %+v (%q)", result.Error, text(result))
	}
	var out map[string]any
	must(t, json.Unmarshal(result.Value, &out))
	return out
}

func TestSetupAttachesTheJobControllerOnLoadAndDetachesItWithTheFiber(t *testing.T) {
	w := setup(t, setupOptions{})
	w.start(newProducer(producerOptions{}))
	w.toolsFiber.Dispose()
	_, err := w.jobs.Start(newProducer(producerOptions{never: true}).spec)
	if err == nil || err.Error() != noController {
		t.Fatalf("got %v", err)
	}
}

func TestSetupServesUnownedJobsInACompositionWithoutAnAgentRegistry(t *testing.T) {
	w := setup(t, setupOptions{noAgents: true})
	p := newProducer(producerOptions{})
	id := w.start(p)
	p.append("open\n", "")
	expectText(t, w.call("job_output", map[string]any{"job_id": id}, nil), "open\n[status: running]")
	w.settle(p, id, completed("", ""))
	expectText(t, w.call("job_list", map[string]any{}, nil), string(id)+" [bash] completed — sleep 60")
}

func TestSetupRejectsAConfigWhoseDefaultWaitExceedsTheCap(t *testing.T) {
	w := base(t, setupOptions{})
	_, err := mountPlugin(w.ctx, &Plugin{}, map[string]any{"waitTimeoutMs": 100, "maxWaitTimeoutMs": 50})
	if err == nil || !strings.Contains(err.Error(), "waitTimeoutMs (100) exceeds maxWaitTimeoutMs (50)") {
		t.Fatalf("got %v", err)
	}
}

func TestSetupDefaultsDeliveryToUnboundedWakeupAndRejectsAnUnknownLane(t *testing.T) {
	validated, err := ConfigSchema.Validate(map[string]any{})
	must(t, err)
	config := validated.(map[string]any)
	if config["completionDelivery"] != "wakeup" {
		t.Fatalf("%+v", config)
	}
	if _, ok := config["maxConsecutiveWakes"]; ok {
		t.Fatalf("%+v", config)
	}
	if _, err := ConfigSchema.Validate(map[string]any{"completionDelivery": "loud"}); err == nil {
		t.Fatal("accepted unknown lane")
	}
	if _, err := ConfigSchema.Validate(map[string]any{"maxConsecutiveWakes": 0}); err == nil {
		t.Fatal("accepted zero wake budget")
	}
}

func TestSetupRejectsAWakeBudgetThatCannotBoundAnything(t *testing.T) {
	loadWith := func(budget any) string {
		w := base(t, setupOptions{})
		if _, err := mountPlugin(w.ctx, &Plugin{}, map[string]any{"maxConsecutiveWakes": budget}); err != nil {
			return err.Error()
		}
		return "loaded"
	}
	// The kernel collapses the activation error's text; the schema names the field.
	if got := loadWith(2.5); got == "loaded" {
		t.Fatal("2.5 loaded")
	}
	if err := Apply(base(t, setupOptions{}).ctx, Config{MaxConsecutiveWakes: float64Ptr(2.5)}); err == nil || !strings.Contains(err.Error(), "maxConsecutiveWakes") {
		t.Fatalf("got %v", err)
	}
	if got := loadWith(1); got != "loaded" {
		t.Fatal(got)
	}
}

func float64Ptr(v float64) *float64 { return &v }

func TestRendersStatusLinesWithAndWithoutProducerDetail(t *testing.T) {
	if got := StatusLine(jobs.StatusRunning, nil); got != "[status: running]" {
		t.Fatal(got)
	}
	if got := StatusLine(jobs.StatusCompleted, str("exit code: 0")); got != "[status: completed, exit code: 0]" {
		t.Fatal(got)
	}
}

func TestProjectsThePublicJobLiveProgressOrTerminalDetailNeverOwnershipOrOffsets(t *testing.T) {
	owner := session.SessionID("sess-1")
	limit := int64(8)
	live := jobs.JobView{ID: "bash-1", Kind: "bash", Label: "x", Owner: &owner, OutputLimitBytes: &limit, Status: jobs.StatusRunning, Progress: str("3/10 files"), StartedAt: 5}
	want := PublicJobSnapshot{ID: "bash-1", Kind: "bash", Label: "x", Status: jobs.StatusRunning, Detail: str("3/10 files"), StartedAt: 5}
	if got := PublicJob(live); !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
	finished := int64(9)
	settled := jobs.JobView{ID: "bash-1", Kind: "bash", Label: "x", Status: jobs.StatusCompleted, Detail: str("exit code: 0"), StartedAt: 5, FinishedAt: &finished}
	want = PublicJobSnapshot{ID: "bash-1", Kind: "bash", Label: "x", Status: jobs.StatusCompleted, Detail: str("exit code: 0"), StartedAt: 5, FinishedAt: &finished}
	if got := PublicJob(settled); !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
	raw, _ := json.Marshal(PublicJob(live))
	if strings.Contains(string(raw), "owner") || strings.Contains(string(raw), "output") {
		t.Fatal(string(raw))
	}
}

func TestRendersAModelDeltaAsStdoutOneStderrSectionAndADroppedOutputNotice(t *testing.T) {
	cases := []struct {
		chunks []jobs.JobChunk
		lossy  bool
		spills []string
		want   string
	}{
		{nil, false, nil, ""},
		{nil, true, nil, "[some output was dropped from memory; full output: (unavailable)]"},
		{[]jobs.JobChunk{
			{At: 0, Text: "a"},
			{At: 1, Text: "e1\n", Channel: "stderr"},
			{At: 4, Text: "narration", Channel: "log"},
			{At: 13, Text: "b", Channel: "stdout"},
			{At: 14, Text: "e2", Channel: "stderr"},
		}, false, nil, "ab\n[stderr]\ne1\ne2"},
		{[]jobs.JobChunk{{At: 0, Text: "tail"}}, true, nil, "tail\n[some output was dropped from memory; full output: (unavailable)]"},
		{[]jobs.JobChunk{{At: 0, Text: "line\n"}}, true, nil, "line\n[some output was dropped from memory; full output: (unavailable)]"},
		{[]jobs.JobChunk{{At: 8, Text: "tail"}}, true, []string{"/spill/out.log", "/spill/err.log"}, "tail\n[some output was dropped from memory; full output: /spill/out.log, /spill/err.log]"},
		// Producer-side gaps.
		{[]jobs.JobChunk{{At: 0, Text: "head"}, {At: 4, Text: "tail", GapBefore: true}}, false, []string{"/spill/out.log"}, "headtail\n[some output was dropped from memory; full output: /spill/out.log]"},
		{[]jobs.JobChunk{{At: 0, Text: "o", GapBefore: true}, {At: 1, Text: "e", Channel: "stderr", GapBefore: true}}, false, []string{"/spill/out.log", "/spill/err.log"}, "o\n[stderr]\ne\n[some output was dropped from memory; full output: /spill/out.log, /spill/err.log]"},
		{[]jobs.JobChunk{{At: 0, Text: "tail", GapBefore: true}}, false, nil, "tail\n[some output was dropped from memory; full output: (unavailable)]"},
		{[]jobs.JobChunk{{At: 0, Text: "phase", Channel: "log", GapBefore: true}}, false, []string{"/spill/log"}, ""},
	}
	for i, c := range cases {
		if got := RenderModelDelta(c.chunks, c.lossy, c.spills); got != c.want {
			t.Errorf("case %d: got %q want %q", i, got, c.want)
		}
	}
}

func TestNamesTheSpillFileWhenTheRingEvictedOutputTheModelNeverRead(t *testing.T) {
	w := setup(t, setupOptions{registry: map[string]any{"retainBytes": 8}})
	owner := w.fakeAgent("sess-1", agentOptions{})
	source := jobs.JobOutputSource{Channel: "stdout", Read: func(from int64) jobs.JobSourceRead {
		if from == 0 {
			return jobs.JobSourceRead{Text: strings.Repeat("x", 32), NextOffset: 32, SpillPath: "/spill/out.log"}
		}
		return jobs.JobSourceRead{NextOffset: from, SpillPath: "/spill/out.log"}
	}}
	p := newProducer(producerOptions{label: "noisy", owner: owner, output: []jobs.JobOutputSource{source}})
	id := w.start(p)
	expectText(t, w.call("job_output", map[string]any{"job_id": id}, owner),
		strings.Repeat("x", 8)+"\n[some output was dropped from memory; full output: /spill/out.log]\n[status: running]")
	w.settle(p, id, completed("", ""))
}

func TestAppliesTheBuiltInWaitBoundsWhenApplyReceivesABareConfig(t *testing.T) {
	w := base(t, setupOptions{})
	must(t, Apply(w.ctx, Config{}))
	service, _ := cordis.Get(w.ctx, tools.Key)
	if definition, _ := service.Get("job_output", nil); definition == nil {
		t.Fatal("job_output not registered")
	}
	w.start(newProducer(producerOptions{}))
}

// --- job_output ---------------------------------------------------------------

func TestJobOutputReadsAConsumingDeltaWithATrailingStatusLine(t *testing.T) {
	w := setup(t, setupOptions{})
	p := newProducer(producerOptions{})
	id := w.start(p)
	p.append("line one\n", "")
	first := w.call("job_output", map[string]any{"job_id": id}, nil)
	value := valueMap(t, first)
	job := value["job"].(map[string]any)
	if value["text"] != "line one\n" || job["id"] != string(id) || job["kind"] != "bash" || job["label"] != "sleep 60" || job["status"] != "running" {
		t.Fatalf("%+v", value)
	}
	if _, ok := job["owner"]; ok {
		t.Fatal("owner leaked")
	}
	if _, ok := job["output"]; ok {
		t.Fatal("output leaked")
	}
	expectText(t, first, "line one\n[status: running]")
	expectText(t, w.call("job_output", map[string]any{"job_id": id}, nil), "(no new output)\n[status: running]")
}

func TestJobOutputRendersStderrInATrailingSectionAndNeverShowsLogNarration(t *testing.T) {
	w := setup(t, setupOptions{})
	p := newProducer(producerOptions{})
	id := w.start(p)
	p.append("out\n", "")
	p.append("warn\n", "stderr")
	p.append("observer-only narration", "log")
	expectText(t, w.call("job_output", map[string]any{"job_id": id}, nil), "out\n[stderr]\nwarn\n[status: running]")
	expectText(t, w.call("job_output", map[string]any{"job_id": id}, nil), "(no new output)\n[status: running]")
}

func TestJobOutputShowsLiveProgressUntilSettlementReplacesItWithTheTerminalDetail(t *testing.T) {
	w := setup(t, setupOptions{})
	p := newProducer(producerOptions{})
	id := w.start(p)
	p.progress("3/10 files")
	expectText(t, w.call("job_output", map[string]any{"job_id": id}, nil), "(no new output)\n[status: running, 3/10 files]")
	w.settle(p, id, completed("exit code: 0", ""))
	expectText(t, w.call("job_output", map[string]any{"job_id": id}, nil), "(no new output)\n[status: completed, exit code: 0]")
}

func TestJobOutputFlagsAReadWhoseCursorFellBehindTheRing(t *testing.T) {
	w := setup(t, setupOptions{registry: map[string]any{"retainBytes": 16}})
	p := newProducer(producerOptions{})
	id := w.start(p)
	p.append(strings.Repeat("x", 40), "")
	first := text(w.call("job_output", map[string]any{"job_id": id}, nil))
	if !strings.Contains(first, "[some output was dropped from memory; full output: (unavailable)]") || !strings.Contains(first, "[status: running]") || strings.Contains(first, strings.Repeat("x", 17)) {
		t.Fatal(first)
	}
	expectText(t, w.call("job_output", map[string]any{"job_id": id}, nil), "(no new output)\n[status: running]")
}

func TestJobOutputReturnsTheResultOfASettledJobExactlyOnceAfterThePendingDelta(t *testing.T) {
	w := setup(t, setupOptions{})
	p := newProducer(producerOptions{kind: "test-task", label: "research"})
	id := w.start(p)
	expectText(t, w.call("job_output", map[string]any{"job_id": id}, nil), "(no new output)\n[status: running]")
	p.append("partial", "")
	w.settle(p, id, completed("completed", "the answer"))
	expectText(t, w.call("job_output", map[string]any{"job_id": id}, nil), "partial\nthe answer\n[status: completed, completed]")
	expectText(t, w.call("job_output", map[string]any{"job_id": id}, nil), "(no new output)\n[status: completed, completed]")
}

func TestJobOutputKeepsANewlineTerminatedDeltaAndTheResultOnSeparateLines(t *testing.T) {
	w := setup(t, setupOptions{})
	p := newProducer(producerOptions{kind: "test-task", label: "research"})
	id := w.start(p)
	p.append("progress log\n", "")
	w.settle(p, id, completed("", "the answer"))
	expectText(t, w.call("job_output", map[string]any{"job_id": id}, nil), "progress log\nthe answer\n[status: completed]")
}

func TestJobOutputAppliesAProducerLimitToTheCompleteBodyAndStatusResult(t *testing.T) {
	w := setup(t, setupOptions{})
	p := newProducer(producerOptions{outputLimitBytes: 48})
	id := w.start(p)
	p.append(strings.Repeat("界", 100), "")
	output := text(w.call("job_output", map[string]any{"job_id": id}, nil))
	if len(output) > 48 || !strings.Contains(output, "[status: running]") {
		t.Fatal(output)
	}
}

func TestJobOutputPreservesEmptyAndNewlineTerminatedOutputUnderAProducerLimit(t *testing.T) {
	w := setup(t, setupOptions{})
	p := newProducer(producerOptions{outputLimitBytes: 64})
	id := w.start(p)
	expectText(t, w.call("job_output", map[string]any{"job_id": id}, nil), "(no new output)\n[status: running]")
	p.append("line\n", "")
	expectText(t, w.call("job_output", map[string]any{"job_id": id}, nil), "line\n[status: running]")
}

func onPost(t *testing.T, ctx cordis.Context, listener tools.PostExecuteListener) {
	t.Helper()
	_, err := tools.OnPostExecute(ctx, listener)
	must(t, err)
}

func jobIDArg(exec *tools.ToolExecution) string {
	var args struct {
		JobID  string `json:"job_id"`
		Reason string `json:"reason"`
	}
	_ = json.Unmarshal(exec.Arguments, &args)
	return args.JobID
}

func reasonArg(exec *tools.ToolExecution) string {
	var args struct {
		Reason string `json:"reason"`
	}
	_ = json.Unmarshal(exec.Arguments, &args)
	return args.Reason
}

func TestJobOutputBoundsPostPolicyOutputWithoutRestoringTheCanonicalStatusRendering(t *testing.T) {
	w := setup(t, setupOptions{})
	p := newProducer(producerOptions{outputLimitBytes: 64})
	id := w.start(p)
	p.append("canonical output", "")
	onPost(t, w.ctx, func(_ context.Context, exec *tools.ToolExecution, _ tools.ToolExecutionResult, next func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
		if exec.Name != "job_output" {
			return next()
		}
		return tools.PostToolDecision{Kind: tools.DecisionAccept, Content: []llm.ContentBlock{llm.TextBlock(strings.Repeat("p", 1000))}}, nil
	})
	got := text(w.call("job_output", map[string]any{"job_id": id}, nil))
	if len(got) > 64 || !strings.Contains(got, "[result truncated]") || strings.Contains(got, "[status: running]") {
		t.Fatal(got)
	}
}

func TestJobOutputDoesNotDoubleATruncationMarkerAPolicyAlreadyAppended(t *testing.T) {
	w := setup(t, setupOptions{})
	id := w.start(newProducer(producerOptions{outputLimitBytes: 64}))
	onPost(t, w.ctx, func(_ context.Context, exec *tools.ToolExecution, _ tools.ToolExecutionResult, next func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
		if exec.Name != "job_output" {
			return next()
		}
		return tools.PostToolDecision{Kind: tools.DecisionAccept, Content: []llm.ContentBlock{llm.TextBlock(strings.Repeat("z", 1000) + "\n[result truncated]")}}, nil
	})
	got := text(w.call("job_output", map[string]any{"job_id": id}, nil))
	if len(got) > 64 || strings.Count(got, "[result truncated]") != 1 {
		t.Fatal(got)
	}
}

func TestJobOutputRefusesAJobOwnedByAnotherSessionAsAnErroredResult(t *testing.T) {
	w := setup(t, setupOptions{})
	alice := w.fakeAgent("sess-alice", agentOptions{})
	id := w.start(newProducer(producerOptions{owner: alice}))
	bob := w.fakeAgent("sess-bob", agentOptions{})
	result := w.call("job_output", map[string]any{"job_id": id}, bob)
	if !result.IsError || !strings.Contains(text(result), "belongs to another session") {
		t.Fatalf("%+v", result)
	}
	if !w.call("job_output", map[string]any{"job_id": id}, nil).IsError {
		t.Fatal("unowned caller read an owned job")
	}
	if w.call("job_output", map[string]any{"job_id": id}, alice).IsError {
		t.Fatal("owner refused")
	}
}

func TestJobOutputBoundsPreAroundAndPostExecutePolicyOutcomesAndFailures(t *testing.T) {
	w := setup(t, setupOptions{})
	var ids []jobs.JobID
	for i := 0; i < 5; i++ {
		ids = append(ids, w.start(newProducer(producerOptions{outputLimitBytes: 64})))
	}
	_, err := tools.OnPreExecute(w.ctx, func(_ context.Context, exec *tools.ToolExecution, next func() (tools.PreToolDecision, error)) (tools.PreToolDecision, error) {
		switch jobIDArg(exec) {
		case string(ids[0]):
			return tools.DenyDecision(strings.Repeat("d", 1000), nil), nil
		case string(ids[2]):
			return tools.PreToolDecision{}, errors.New("pre failed: " + strings.Repeat("p", 1000))
		}
		return next()
	})
	must(t, err)
	_, err = tools.OnExecute(w.ctx, func(_ context.Context, exec *tools.ToolExecution, next func() (tools.ToolExecutionResult, error)) (tools.ToolExecutionResult, error) {
		switch jobIDArg(exec) {
		case string(ids[1]):
			value, _ := json.Marshal(map[string]any{
				"text": strings.Repeat("a", 1000),
				"job":  map[string]any{"id": string(ids[1]), "kind": "bash", "label": "sleep 60", "status": "running", "startedAt": 0},
			})
			return tools.ToolExecutionResult{Content: []llm.ContentBlock{}, Value: value}, nil
		case string(ids[3]):
			return tools.ToolExecutionResult{}, errors.New("around failed: " + strings.Repeat("e", 1000))
		}
		return next()
	})
	must(t, err)
	onPost(t, w.ctx, func(_ context.Context, exec *tools.ToolExecution, _ tools.ToolExecutionResult, next func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
		if jobIDArg(exec) == string(ids[4]) {
			return tools.PostToolDecision{}, errors.New("post failed: " + strings.Repeat("o", 1000))
		}
		return next()
	})

	denied := w.call("job_output", map[string]any{"job_id": ids[0]}, nil)
	if !denied.IsError || len(text(denied)) > 64 || !strings.Contains(text(denied), "[result truncated]") {
		t.Fatalf("denied: %q", text(denied))
	}
	short := w.call("job_output", map[string]any{"job_id": ids[1]}, nil)
	if short.IsError || len(text(short)) > 64 || !strings.Contains(text(short), "[output truncated]") {
		t.Fatalf("short-circuited: %+v %q", short.Error, text(short))
	}
	for _, index := range []int{2, 3, 4} {
		failure := w.call("job_output", map[string]any{"job_id": ids[index]}, nil)
		if !failure.IsError || len(text(failure)) > 64 || !strings.Contains(text(failure), "[result truncated]") {
			t.Fatalf("failure %d: %q", index, text(failure))
		}
	}
}

func TestJobOutputWaitBlocksUntilSettlementAndReportsTheTerminalState(t *testing.T) {
	w := setup(t, setupOptions{})
	w.hooks.waitCh = make(chan struct{}, 1)
	p := newProducer(producerOptions{kind: "test-task", label: "research"})
	id := w.start(p)
	pending := w.async(context.Background(), "job_output", map[string]any{"job_id": id, "wait": true}, nil)
	<-w.hooks.waitCh
	p.settle(completed("", "done deal"))
	expectText(t, await(t, pending), "done deal\n[status: completed]")
}

func TestJobOutputWaitTimesOutAgainstTheConfiguredCapAndLeavesTheJobAlive(t *testing.T) {
	w := setup(t, setupOptions{config: map[string]any{"waitTimeoutMs": 10, "maxWaitTimeoutMs": 20}})
	id := w.start(newProducer(producerOptions{}))
	started := time.Now()
	result := w.call("job_output", map[string]any{"job_id": id, "wait": true, "timeout_ms": 600_000}, nil)
	expectText(t, result, "(no new output)\n[status: running]")
	if time.Since(started) > 5*time.Second {
		t.Fatal("the model-supplied timeout was not clamped")
	}
}

func TestJobOutputRejectsAnEmptyOrUnknownJobIDAsAnErroredResult(t *testing.T) {
	w := setup(t, setupOptions{})
	expectInfo(t, w.call("job_output", map[string]any{"job_id": ""}, nil), "ToolArgsError", "INVALID_ARGS")
	unknown := w.call("job_output", map[string]any{"job_id": "bash-99"}, nil)
	expectInfo(t, unknown, "JobError", "JOB_NOT_FOUND")
	if !strings.Contains(text(unknown), "unknown job bash-99") {
		t.Fatal(text(unknown))
	}
	expectInfo(t, w.call("job_output", map[string]any{"job_id": "bash-99", "wait": true, "timeout_ms": 0}, nil), "ToolArgsError", "INVALID_ARGS")
}

// --- job_list -----------------------------------------------------------------

func definition(t *testing.T, w *world, name string) *tools.ToolDefinition {
	t.Helper()
	service, _ := cordis.Get(w.ctx, tools.Key)
	found, err := service.Get(name, nil)
	if err != nil || found == nil {
		t.Fatalf("%s: %v", name, err)
	}
	return found
}

func TestJobListIsTheOnlyParallelSafeJobTool(t *testing.T) {
	w := setup(t, setupOptions{})
	list := definition(t, w, "job_list")
	if list.IsConcurrencySafe == nil || !list.IsConcurrencySafe(json.RawMessage(`{}`)) {
		t.Fatal("job_list is not concurrency safe")
	}
	for _, name := range []string{"job_output", "job_kill"} {
		if definition(t, w, name).IsConcurrencySafe != nil {
			t.Fatalf("%s declares concurrency safety", name)
		}
	}
}

func TestJobListListsCallerVisibleJobsAndRendersTheEmptyCase(t *testing.T) {
	w := setup(t, setupOptions{})
	expectText(t, w.call("job_list", map[string]any{}, nil), "(no background jobs)")
	alice := w.fakeAgent("sess-alice", agentOptions{})
	first := w.start(newProducer(producerOptions{owner: alice, label: "pnpm test"}))
	task := w.start(newProducer(producerOptions{kind: "test-task", label: "open research"}))
	p := newProducer(producerOptions{owner: alice, label: "build"})
	build := w.start(p)
	w.settle(p, build, completed("exit code: 0", ""))

	listed := w.call("job_list", map[string]any{}, alice)
	if listed.IsError {
		t.Fatalf("%+v", listed.Error)
	}
	var value []map[string]any
	must(t, json.Unmarshal(listed.Value, &value))
	if len(value) != 3 || value[0]["id"] != string(first) || value[0]["label"] != "pnpm test" || value[0]["status"] != "running" ||
		value[2]["id"] != string(build) || value[2]["status"] != "completed" || value[2]["detail"] != "exit code: 0" {
		t.Fatalf("%+v", value)
	}
	for _, job := range value {
		if _, ok := job["owner"]; ok {
			t.Fatal("owner leaked")
		}
		if _, ok := job["output"]; ok {
			t.Fatal("output leaked")
		}
	}
	expectText(t, listed, strings.Join([]string{
		string(first) + " [bash] running — pnpm test",
		string(task) + " [test-task] running — open research",
		string(build) + " [bash] completed — build",
	}, "\n"))
	bob := w.fakeAgent("sess-bob", agentOptions{})
	expectText(t, w.call("job_list", map[string]any{}, bob), string(task)+" [test-task] running — open research")
}

// --- job_kill -----------------------------------------------------------------

func TestJobKillRequestsCancellationWithTheForwardedReason(t *testing.T) {
	w := setup(t, setupOptions{})
	p := newProducer(producerOptions{})
	id := w.start(p)
	result := w.call("job_kill", map[string]any{"job_id": id, "reason": "superseded"}, nil)
	value := valueMap(t, result)
	job := value["job"].(map[string]any)
	if value["outcome"] != "cancellation-requested" || job["id"] != string(id) || job["status"] != "stopping" {
		t.Fatalf("%+v", value)
	}
	if _, ok := job["owner"]; ok {
		t.Fatal("owner leaked")
	}
	expectText(t, result, "requested cancellation of job "+string(id))
	if reasons := p.cancelReasons(); len(reasons) != 1 || reasons[0] == nil || *reasons[0] != "superseded" {
		t.Fatalf("%+v", reasons)
	}
}

func TestJobKillAppliesTheProducerOutputLimitToACancellationAcknowledgement(t *testing.T) {
	w := setup(t, setupOptions{})
	p := newProducer(producerOptions{outputLimitBytes: 8})
	id := w.start(p)
	if got := text(w.call("job_kill", map[string]any{"job_id": id}, nil)); len(got) > 8 {
		t.Fatal(got)
	}
	if reasons := p.cancelReasons(); len(reasons) != 1 || reasons[0] != nil {
		t.Fatalf("%+v", reasons)
	}
}

func TestJobKillAppliesTheProducerOutputLimitToANormalizedCancellationFailure(t *testing.T) {
	w := setup(t, setupOptions{})
	id := w.start(newProducer(producerOptions{outputLimitBytes: 64, cancel: func(*producer, string) error {
		return errors.New(strings.Repeat("cancel failed: ", 100))
	}}))
	result := w.call("job_kill", map[string]any{"job_id": id}, nil)
	if !result.IsError || len(text(result)) > 64 || !strings.Contains(text(result), "[result truncated]") {
		t.Fatalf("%q", text(result))
	}
	view, err := w.jobs.Get(id, nil)
	must(t, err)
	if view.Status != jobs.StatusRunning {
		t.Fatal(view.Status)
	}
}

func TestJobKillBoundsSingleTextPostPolicyWhilePreservingStructuredPolicyResults(t *testing.T) {
	w := setup(t, setupOptions{})
	onPost(t, w.ctx, func(_ context.Context, exec *tools.ToolExecution, _ tools.ToolExecutionResult, next func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
		if exec.Name != "job_kill" {
			return next()
		}
		switch reasonArg(exec) {
		case "replace":
			return tools.PostToolDecision{Kind: tools.DecisionAccept, Content: []llm.ContentBlock{llm.TextBlock(strings.Repeat("r", 1000))}}, nil
		case "block":
			return tools.PostToolDecision{Kind: tools.DecisionBlock, Feedback: []llm.ContentBlock{llm.TextBlock(strings.Repeat("b", 1000))}}, nil
		case "multi":
			return tools.PostToolDecision{Kind: tools.DecisionBlock, Feedback: []llm.ContentBlock{llm.TextBlock("first"), llm.TextBlock("second")}}, nil
		case "reasoning":
			return tools.PostToolDecision{Kind: tools.DecisionBlock, Feedback: []llm.ContentBlock{llm.ReasoningBlock("policy detail")}}, nil
		}
		return next()
	})
	var ids []jobs.JobID
	for i := 0; i < 4; i++ {
		ids = append(ids, w.start(newProducer(producerOptions{outputLimitBytes: 64})))
	}
	replaced := w.call("job_kill", map[string]any{"job_id": ids[0], "reason": "replace"}, nil)
	if replaced.IsError || len(text(replaced)) > 64 || !strings.Contains(text(replaced), "[result truncated]") {
		t.Fatalf("replaced: %q", text(replaced))
	}
	blocked := w.call("job_kill", map[string]any{"job_id": ids[1], "reason": "block"}, nil)
	if !blocked.IsError || len(text(blocked)) > 64 || !strings.Contains(text(blocked), "[result truncated]") {
		t.Fatalf("blocked: %q", text(blocked))
	}
	multi := w.call("job_kill", map[string]any{"job_id": ids[2], "reason": "multi"}, nil)
	if !reflect.DeepEqual(multi.Content, []llm.ContentBlock{llm.TextBlock("first"), llm.TextBlock("second")}) {
		t.Fatalf("multi: %+v", multi.Content)
	}
	reasoning := w.call("job_kill", map[string]any{"job_id": ids[3], "reason": "reasoning"}, nil)
	if !reflect.DeepEqual(reasoning.Content, []llm.ContentBlock{llm.ReasoningBlock("policy detail")}) {
		t.Fatalf("reasoning: %+v", reasoning.Content)
	}
}

func TestJobKillReportsAnAlreadyFinishedJobWithoutConsumingItsPendingDelta(t *testing.T) {
	w := setup(t, setupOptions{})
	p := newProducer(producerOptions{})
	id := w.start(p)
	p.append("unread tail", "")
	w.settle(p, id, completed("exit code: 0", ""))
	killed := w.call("job_kill", map[string]any{"job_id": id}, nil)
	value := valueMap(t, killed)
	job := value["job"].(map[string]any)
	if value["outcome"] != "already-finished" || job["status"] != "completed" || job["detail"] != "exit code: 0" {
		t.Fatalf("%+v", value)
	}
	expectText(t, killed, "job "+string(id)+" had already finished [status: completed, exit code: 0]")
	expectText(t, w.call("job_output", map[string]any{"job_id": id}, nil), "unread tail\n[status: completed, exit code: 0]")
}

func TestJobKillRejectsAnEmptyJobIDAsAnErroredResult(t *testing.T) {
	w := setup(t, setupOptions{})
	if !w.call("job_kill", map[string]any{"job_id": ""}, nil).IsError {
		t.Fatal("accepted empty id")
	}
}

func TestPresentCallRendersGenericCardsForAllThreeControlTools(t *testing.T) {
	w := setup(t, setupOptions{})
	check := func(name, args string, want tools.GenericCallView) {
		t.Helper()
		got := definition(t, w, name).PresentCall(json.RawMessage(args))
		gotJSON, _ := json.Marshal(got)
		wantJSON, _ := json.Marshal(want)
		if got.CallCard() != "generic" || string(gotJSON) != string(wantJSON) {
			t.Fatalf("%s: %s want %s", name, gotJSON, wantJSON)
		}
	}
	check("job_output", `{"job_id":"bash-1"}`, tools.GenericCallView{Title: "Read output from background job bash-1", Kind: tools.KindRead, RawInput: "bash-1"})
	check("job_list", `{}`, tools.GenericCallView{Title: "List background jobs", Kind: tools.KindRead})
	check("job_kill", `{"job_id":"test-task-2"}`, tools.GenericCallView{Title: "Kill background job test-task-2", Kind: tools.KindExecute, RawInput: "test-task-2"})
}

// Silence unused-import churn while later sections are ported.
var (
	_ = coreagent.StatusIdle
	_ = systemprompt.Key
	_ = toolregistrynative.Plugin{}
	_ = sp.Plugin{}
)
