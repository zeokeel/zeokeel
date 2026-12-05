// Port of DSH packages/jobs/tool-jobs/tests/tool-jobs.spec.ts's `released
// waits crossed by a settlement` block, plus the tool-level contracts of
// tests/steer-wait.spec.ts that do not need a running agent loop.

package tooljobs

import (
	"context"
	"strings"
	"testing"
	"time"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/jobs/jobs"
)

// releaseSetup is a tool-jobs mount at `quiet` delivery with one fake owner
// to observe notices.
func releaseSetup(t *testing.T) (*world, *fakeAgent) {
	t.Helper()
	w := setup(t, setupOptions{config: map[string]any{"completionDelivery": "quiet"}})
	return w, w.fakeAgent("sess-1", agentOptions{})
}

// waitCount is the number of waits dispatched so far (spyHooks.waits is
// guarded by its mutex).
func (h *spyHooks) waitCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.waits
}

// syncWaits waits until `count` waits have been dispatched. The spy records a
// dispatch just before the registry registers the waiter, so a settlement
// issued here is either seen by that waiter or observed as terminal by it —
// never lost.
func syncWaits(t *testing.T, w *world, count int) {
	t.Helper()
	eventually(t, "the waits to register", func() bool { return w.hooks.waitCount() >= count })
	time.Sleep(2 * time.Millisecond)
}

// awaitingRead registers a real waiter through `job_output`.
func awaitingRead(t *testing.T, w *world, owner *fakeAgent) (*producer, jobs.JobID, <-chan tools.ToolExecutionResult) {
	t.Helper()
	p := newProducer(producerOptions{owner: owner})
	id := w.start(p)
	p.append("partial\n", "")
	pending := w.async(context.Background(), "job_output", map[string]any{"job_id": string(id), "wait": true}, owner)
	syncWaits(t, w, 1)
	return p, id, pending
}

func TestReleasedWaitsCarryASettlementALiveWaitCollected(t *testing.T) {
	w, owner := releaseSetup(t)
	p, id, pending := awaitingRead(t, w, owner)
	// The produced settlement releases the live wait, so its consuming read
	// carries the terminal state and no notice repeats it. DSH's spec also
	// covers the sibling interleaving where the next-step input releases the
	// wait first; Go schedules the registry's settlement on its own goroutine,
	// so that order is not reproducible here (see PARITY.md).
	p.settle(completed("exit code: 0", "final output"))
	expectText(t, await(t, pending), "partial\nfinal output\n[status: completed, exit code: 0]")
	w.awaitSettled(id)
	// The one read consumed the result; no notice repeats the completion.
	read, err := w.jobs.Read(id, ownerOf(owner))
	if err != nil {
		t.Fatal(err)
	}
	if read.Result != nil {
		t.Fatalf("result was not consumed: %v", *read.Result)
	}
	if injected, _ := owner.counts(); injected != 0 {
		t.Fatalf("injected %d", injected)
	}
}

func TestReleasedWaitsStillNotifyASettlementThatFollowsAReadReportingRunning(t *testing.T) {
	w, owner := releaseSetup(t)
	p, id, pending := awaitingRead(t, w, owner)
	// The release wins this ordering, so the read commits against a live job
	// and only the later settlement is an event the model has not seen.
	w.insertNextStep(owner, "RELEASE_INPUT")
	expectText(t, await(t, pending), "partial\n[status: running, user steered]")
	if injected, _ := owner.counts(); injected != 0 {
		t.Fatalf("injected %d", injected)
	}
	p.settle(completed("exit code: 0", ""))
	w.awaitSettled(id)
	if injected, _ := owner.counts(); injected != 1 {
		t.Fatalf("injected %d", injected)
	}
}

func TestReleasedWaitsIgnoreAnotherAgentsInsertionWhileThisOwnerWaits(t *testing.T) {
	w, owner := releaseSetup(t)
	other := w.fakeAgent("sess-2", agentOptions{})
	p, _, pending := awaitingRead(t, w, owner)
	// Only the waiting execution's own agent releases it.
	w.insertNextStep(other, "OTHER_AGENT_INPUT")
	p.settle(completed("exit code: 0", "final output"))
	expectText(t, await(t, pending), "partial\nfinal output\n[status: completed, exit code: 0]")
	if injected, _ := owner.counts(); injected != 0 {
		t.Fatalf("injected %d", injected)
	}
}

func TestReleasedWaitsReleaseBothParallelReadsAndNotifyTheSettlementOnce(t *testing.T) {
	w, owner := releaseSetup(t)
	p := newProducer(producerOptions{owner: owner})
	id := w.start(p)
	p.append("partial\n", "")
	first := w.async(context.Background(), "job_output", map[string]any{"job_id": string(id), "wait": true}, owner)
	second := w.async(context.Background(), "job_output", map[string]any{"job_id": string(id), "wait": true}, owner)
	syncWaits(t, w, 2)
	w.insertNextStep(owner, "RELEASE_INPUT")
	// Both released reads commit in the same drain, so the shared claim ends
	// with the last one; the later settlement notifies once.
	texts := []string{text(await(t, first)), text(await(t, second))}
	// Go schedules the two reads without DSH's microtask order, so either may
	// take the delta; the pair must still consume it exactly once.
	if !((texts[0] == "partial\n[status: running, user steered]" && texts[1] == "(no new output)\n[status: running, user steered]") ||
		(texts[1] == "partial\n[status: running, user steered]" && texts[0] == "(no new output)\n[status: running, user steered]")) {
		t.Fatalf("%q", texts)
	}
	if injected, _ := owner.counts(); injected != 0 {
		t.Fatalf("injected %d", injected)
	}
	p.settle(completed("", ""))
	w.awaitSettled(id)
	if injected, _ := owner.counts(); injected != 1 {
		t.Fatalf("injected %d", injected)
	}
}

func TestReleasedWaitsDeliverTheWithheldNoticeWhenTheReleasedReadNeverCommits(t *testing.T) {
	w, owner := releaseSetup(t)
	p := newProducer(producerOptions{owner: owner})
	id := w.start(p)
	p.append("partial\n", "")
	aborted, cancel := context.WithCancel(context.Background())
	// Settle and cancel at the exact boundary between the released wait and
	// its consuming read: the settlement lands while the release claim is
	// open, and the cancellation discards the read, so the withheld notice is
	// delivered instead of dropped.
	w.hooks.mu.Lock()
	w.hooks.afterWait = func() {
		p.settle(completed("exit code: 0", "final output"))
		cancel()
	}
	w.hooks.mu.Unlock()
	pending := w.async(aborted, "job_output", map[string]any{"job_id": string(id), "wait": true}, owner)
	syncWaits(t, w, 1)
	w.insertNextStep(owner, "RELEASE_INPUT")
	result := await(t, pending)
	if !result.IsError || !strings.Contains(text(result), "aborted") {
		t.Fatalf("%+v %q", result.Error, text(result))
	}
	w.awaitSettled(id)
	if injected, _ := owner.counts(); injected != 1 {
		t.Fatalf("injected %d", injected)
	}
	if message := owner.notice(t, 0); !strings.Contains(noticeText(t, message), "finished") {
		t.Fatal(noticeText(t, message))
	}
}

func TestReleasedWaitsDoNotRepeatACompletionTheModelCollectedByKilling(t *testing.T) {
	w, owner := releaseSetup(t)
	p := newProducer(producerOptions{owner: owner})
	id := w.start(p)
	p.append("partial\n", "")
	aborted, cancel := context.WithCancel(context.Background())
	pending := w.async(aborted, "job_output", map[string]any{"job_id": string(id), "wait": true}, owner)
	syncWaits(t, w, 1)
	// The model killed the job it was waiting on; that result is its delivery.
	if got := text(w.call("job_kill", map[string]any{"job_id": string(id)}, owner)); !strings.Contains(got, "requested") {
		t.Fatal(got)
	}
	w.insertNextStep(owner, "RELEASE_INPUT")
	p.settle(killed("cancelled by the user"))
	// The released read never commits, so the withheld notice must not repeat
	// the kill result the model already collected.
	cancel()
	if result := await(t, pending); !result.IsError {
		t.Fatalf("%+v", result)
	}
	w.awaitSettled(id)
	if injected, _ := owner.counts(); injected != 0 {
		t.Fatalf("injected %d", injected)
	}
}

func TestReleasedWaitsKeepWaitingThroughAPluginNotice(t *testing.T) {
	w, owner := releaseSetup(t)
	p, _, pending := awaitingRead(t, w, owner)
	p.progress("3/10 files")
	// A plugin notice is not user input: it stays queued for the next step
	// instead of interrupting the wait.
	w.insertNotice(owner, "another job finished")
	select {
	case <-pending:
		t.Fatal("the plugin notice released the wait")
	case <-time.After(20 * time.Millisecond):
	}
	p.settle(completed("exit code: 0", "final output"))
	expectText(t, await(t, pending), "partial\nfinal output\n[status: completed, exit code: 0]")
	if injected, _ := owner.counts(); injected != 0 {
		t.Fatalf("injected %d", injected)
	}
}

func TestReleasedWaitsReleaseForAUserSteerEvenWhileAPluginNoticeIsQueued(t *testing.T) {
	w, owner := releaseSetup(t)
	p, _, pending := awaitingRead(t, w, owner)
	p.progress("3/10 files")
	w.insertNotice(owner, "another job finished")
	w.insertNextStep(owner, "RELEASE_INPUT")
	expectText(t, await(t, pending), "partial\n[status: running, 3/10 files; user steered]")
	if injected, _ := owner.counts(); injected != 0 {
		t.Fatalf("injected %d", injected)
	}
	p.settle(completed("", ""))
}

// --- steer-wait.spec.ts tool-level contracts ---------------------------------

func TestSteerWaitReleasesForAlreadyPendingInputWithoutAnotherInsertion(t *testing.T) {
	w := setup(t, setupOptions{})
	owner := w.fakeAgent("sess-1", agentOptions{})
	p := newProducer(producerOptions{owner: owner})
	id := w.start(p)
	p.append("ready output\n", "")
	w.insertNextStep(owner, "ALREADY_PENDING")

	expectText(t, w.call("job_output", map[string]any{"job_id": string(id), "wait": true}, owner),
		"ready output\n[status: running, user steered]")
	if len(owner.Inbox().NextStep()) != 1 {
		t.Fatalf("pending input was consumed: %d", len(owner.Inbox().NextStep()))
	}
	if reasons := p.cancelReasons(); len(reasons) != 0 {
		t.Fatalf("producer cancelled: %v", reasons)
	}
	p.settle(completed("", ""))
}

func TestSteerWaitDoesNotLoseInputInsertedDuringWaiterRegistration(t *testing.T) {
	w := setup(t, setupOptions{})
	owner := w.fakeAgent("sess-1", agentOptions{})
	p := newProducer(producerOptions{owner: owner})
	id := w.start(p)
	p.append("ready output\n", "")
	w.hooks.mu.Lock()
	w.hooks.afterWait = func() {}
	w.hooks.mu.Unlock()
	got := make(chan string, 1)
	go func() {
		got <- text(w.call("job_output", map[string]any{"job_id": string(id), "wait": true}, owner))
	}()
	syncWaits(t, w, 1)
	w.insertNextStep(owner, "REGISTRATION_RACE")
	// The insertion already queued before the wait observes it: the tool reads
	// `nextStep` before registering the listener, so the release is not lost.
	if value := <-got; !strings.Contains(value, "[status: running, user steered]") {
		t.Fatalf("%q", value)
	}
	if reasons := p.cancelReasons(); len(reasons) != 0 {
		t.Fatalf("producer cancelled: %v", reasons)
	}
	p.settle(completed("", ""))
}

func TestSteerWaitKeepsExplicitCancelSeparateAndRemovesTheInputListener(t *testing.T) {
	w := setup(t, setupOptions{})
	owner := w.fakeAgent("sess-1", agentOptions{})
	p := newProducer(producerOptions{owner: owner})
	id := w.start(p)

	aborted, cancel := context.WithCancel(context.Background())
	pending := w.async(aborted, "job_output", map[string]any{"job_id": string(id), "wait": true}, owner)
	syncWaits(t, w, 1)
	cancel()
	result := await(t, pending)
	expectInfo(t, result, "AbortError", "ABORTED")
	if injected, _ := owner.counts(); injected != 0 {
		t.Fatalf("injected %d", injected)
	}
	// A queued input after the cancel must not reopen a claim on this job: a
	// leaked listener would open one here and suppress the notice below.
	w.insertNextStep(owner, "AFTER_CANCEL")
	p.settle(completed("", ""))
	w.awaitSettled(id)
	if injected, _ := owner.counts(); injected != 1 {
		t.Fatalf("injected %d", injected)
	}
}

// unusedAgentsStatus keeps the idle-lane constant referenced in this file's
// imports when a build drops a test.
var _ = coreagent.StatusIdle

// --- completion notices across scoped mounts ---------------------------------

func TestCompletionNoticesAcrossScopedMountsDeliverFromTheOwningScopeOnly(t *testing.T) {
	// Two agent presets mounting `tool-jobs` over ONE host registry: each mount
	// subscribes with `{ owners: 'scope' }`, which the registry files into the
	// mount's own scope layer and reaches along the owner's scope chain. Only
	// the mount whose scope the owner belongs to sees the settlement.
	w := base(t, setupOptions{})
	standingA, err := scope.CreateScope(w.ctx, new(int), nil)
	must(t, err)
	t.Cleanup(func() { _ = standingA.Dispose() })
	standingB, err := scope.CreateScope(w.ctx, new(int), nil)
	must(t, err)
	t.Cleanup(func() { _ = standingB.Dispose() })
	_, err = mountPlugin(standingA.Ctx, &Plugin{}, nil)
	must(t, err)
	_, err = mountPlugin(standingB.Ctx, &Plugin{}, nil)
	must(t, err)

	// The agent joins preset A exactly as `agentPresets.compose` binds it.
	// A fresh key per run: scope parent bindings are process-global state.
	agentKey := new(int)
	agentScope, err := scope.CreateScope(w.ctx, agentKey, nil)
	must(t, err)
	t.Cleanup(func() { _ = agentScope.Dispose() })
	if _, err := scope.BindScopeParent(agentKey, scope.ScopeOf(standingA.Ctx)); err != nil {
		t.Fatal(err)
	}
	owner := w.fakeAgent("sess-scoped", agentOptions{ctx: agentScope.Ctx})

	p := newProducer(producerOptions{owner: owner, label: "pnpm test"})
	w.start(p)
	p.settle(completed("exit code: 0", ""))

	// The world's own observer subscribes at the root scope, so it cannot see
	// a scoped owner's settlement; poll the delivery instead.
	eventually(t, "the scoped delivery", func() bool {
		injected, _ := owner.counts()
		return injected == 1
	})
}

// TestWaitAbortedWithASettlementLandingFirstDeliversTheNoticeOnce is DSH's
// `delivers the notice when the wait aborts and the job settles before the
// rejection lands`. DSH relies on one synchronous span (abort, settle) whose
// microtask order lands the settlement before the rejection reaches the tool;
// Go observes the same instant through the wait hook, which runs after Wait
// returns and before the tool converts the abort.
func TestWaitAbortedWithASettlementLandingFirstDeliversTheNoticeOnce(t *testing.T) {
	w, owner := releaseSetup(t)
	p := newProducer(producerOptions{owner: owner, kind: "test-task"})
	id := w.start(p)
	aborted, cancel := context.WithCancel(context.Background())
	w.hooks.mu.Lock()
	w.hooks.afterWait = func() { p.settle(completed("", "answer")) }
	w.hooks.mu.Unlock()
	pending := w.async(aborted, "job_output", map[string]any{"job_id": string(id), "wait": true}, owner)
	syncWaits(t, w, 1)
	cancel()
	// The tool result carries the abort, not the outcome, so the settlement
	// notice is the model's only completion record.
	result := await(t, pending)
	if !result.IsError || !strings.Contains(text(result), "wait aborted") {
		t.Fatalf("%+v %q", result.Error, text(result))
	}
	w.awaitSettled(id)
	if injected, _ := owner.counts(); injected != 1 {
		t.Fatalf("injected %d", injected)
	}
	if message := owner.notice(t, 0); !strings.Contains(noticeText(t, message), "finished") {
		t.Fatal(noticeText(t, message))
	}
}
