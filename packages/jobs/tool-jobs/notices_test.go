// Port of DSH packages/jobs/tool-jobs/tests/tool-jobs.spec.ts, the
// `completion notice delivery`, `completion notices` and
// `completion notice output` blocks.

package tooljobs

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/jobs/jobs"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// boolPtr is a pointer to v, for the harness's optional agent knobs.
func boolPtr(v bool) *bool { return &v }

// ownerOf is the caller identity of a fake owner.
func ownerOf(a *fakeAgent) *session.SessionID {
	id := a.ID()
	return &id
}

// killed is a settlement the producer reports after a kill.
func killed(detail string) jobs.JobOutcome {
	outcome := jobs.JobOutcome{Status: jobs.StatusKilled}
	if detail != "" {
		outcome.Detail = str(detail)
	}
	return outcome
}

// settleTasks starts and settles `count` owned jobs one at a time, letting
// each notice land (the spec's `settleTasks`).
func settleTasks(t *testing.T, w *world, owner *fakeAgent, count int) {
	t.Helper()
	for i := 0; i < count; i++ {
		p := newProducer(producerOptions{owner: owner})
		id := w.start(p)
		w.settle(p, id, completed("", ""))
	}
}

// noticeSource is the durable one-line account a notice declares.
func noticeSource(t *testing.T, message llm.Message) string {
	t.Helper()
	return string(message.Source.Raw)
}

// --- completion notice delivery ----------------------------------------------

func TestCompletionNoticeDeliveryOpensATurnOnAnIdleOwnerWhenAJobSettles(t *testing.T) {
	w := setup(t, setupOptions{})
	owner := w.fakeAgent("sess-1", agentOptions{status: coreagent.StatusIdle})
	p := newProducer(producerOptions{owner: owner, label: "pnpm test"})
	id := w.start(p)

	w.settle(p, id, completed("exit code: 0", ""))

	injected, followed := owner.counts()
	if followed != 1 || injected != 0 {
		t.Fatalf("followed=%d injected=%d", followed, injected)
	}
}

func TestCompletionNoticeDeliveryDeliversTheNoticeForAHumanKillReasonIncluded(t *testing.T) {
	w := setup(t, setupOptions{})
	owner := w.fakeAgent("sess-1", agentOptions{})
	p := newProducer(producerOptions{owner: owner, label: "pnpm run watch"})
	id := w.start(p)

	// A kill outside the model's own job_kill (the web client's stop button)
	// claims nothing in the ledger, so the notice stays due.
	if _, err := w.jobs.Kill(id, ownerOf(owner), "cancelled by the user"); err != nil {
		t.Fatal(err)
	}
	w.settle(p, id, killed("signal: SIGTERM"))

	if _, followed := owner.counts(); followed != 0 {
		t.Fatal("running owner was woken")
	}
	notice := owner.notice(t, 0)
	want := "background job " + string(id) + " (bash: pnpm run watch) finished [status: killed, signal: SIGTERM; cancelled by the user]. No new output."
	if got := noticeText(t, notice); got != want {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
}

func TestCompletionNoticeDeliveryNeverWakesAnIdleOwnerUnderQuietDelivery(t *testing.T) {
	w := setup(t, setupOptions{config: map[string]any{"completionDelivery": "quiet"}})
	owner := w.fakeAgent("sess-1", agentOptions{status: coreagent.StatusIdle})
	p := newProducer(producerOptions{owner: owner})
	id := w.start(p)

	w.settle(p, id, completed("", ""))

	injected, followed := owner.counts()
	if injected != 1 || followed != 0 {
		t.Fatalf("followed=%d injected=%d", followed, injected)
	}
}

func TestCompletionNoticeDeliveryWakesAnIdleOwnerForEveryCompletionWithoutABudget(t *testing.T) {
	w := setup(t, setupOptions{})
	owner := w.fakeAgent("sess-1", agentOptions{status: coreagent.StatusIdle})

	// Four unattended completions in a row must each open a turn; no user
	// input arrives in between to refill anything.
	settleTasks(t, w, owner, 4)

	injected, followed := owner.counts()
	if followed != 4 || injected != 0 {
		t.Fatalf("followed=%d injected=%d", followed, injected)
	}
}

func TestCompletionNoticeDeliveryDegradesToInjectionOnceTheWakeBudgetIsSpent(t *testing.T) {
	w := setup(t, setupOptions{config: map[string]any{"maxConsecutiveWakes": 2}})
	owner := w.fakeAgent("sess-1", agentOptions{status: coreagent.StatusIdle})

	settleTasks(t, w, owner, 3)

	// A woken turn that starts another job is the self-exciting case: the
	// budget stops the chain, and the notice still reaches the inbox.
	injected, followed := owner.counts()
	if followed != 2 || injected != 1 {
		t.Fatalf("followed=%d injected=%d", followed, injected)
	}
}

func TestCompletionNoticeDeliveryRestoresTheWakeBudgetWhenTheOwnerClaimsAUserMessage(t *testing.T) {
	w := setup(t, setupOptions{config: map[string]any{"maxConsecutiveWakes": 1}})
	owner := w.fakeAgent("sess-1", agentOptions{status: coreagent.StatusIdle})

	settleTasks(t, w, owner, 2)
	if _, followed := owner.counts(); followed != 1 {
		t.Fatalf("followed=%d", followed)
	}

	coreagent.EmitAgentEvent(w.ctx, owner, coreagent.EventInboxClaimed, coreagent.InboxClaimedPayload{
		Message: llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("carry on")}, llm.MessageSource{Kind: "user"}),
		Turn:    1,
	})
	settleTasks(t, w, owner, 1)
	if _, followed := owner.counts(); followed != 2 {
		t.Fatalf("followed=%d", followed)
	}
}

func TestCompletionNoticeDeliveryKeepsTheBudgetSpentWhenTheOwnerOnlyClaimsPluginNotices(t *testing.T) {
	w := setup(t, setupOptions{config: map[string]any{"maxConsecutiveWakes": 1}})
	owner := w.fakeAgent("sess-1", agentOptions{status: coreagent.StatusIdle})

	settleTasks(t, w, owner, 1)
	coreagent.EmitAgentEvent(w.ctx, owner, coreagent.EventInboxClaimed, coreagent.InboxClaimedPayload{
		Message: llm.CreateUserMessage(
			[]llm.ContentBlock{llm.TextBlock("background job bash-1 finished")},
			llm.MessageSource{Kind: SourceKind, Raw: json.RawMessage(`{"kind":"tool-jobs","form":"notice","summary":"bash"}`)},
		),
		Turn: 1,
	})
	settleTasks(t, w, owner, 1)

	injected, followed := owner.counts()
	if followed != 1 || injected != 1 {
		t.Fatalf("followed=%d injected=%d", followed, injected)
	}
}

func TestCompletionNoticeDeliveryNeitherWakesNorInjectsIntoAnOwnerItsOwnTeardownDrains(t *testing.T) {
	w := setup(t, setupOptions{})
	owner := w.fakeAgent("sess-1", agentOptions{status: coreagent.StatusIdle})
	p := newProducer(producerOptions{
		owner: owner,
		cancel: func(p *producer, _ string) error {
			p.settle(killed(""))
			return nil
		},
	})
	id := w.start(p)

	// Disposal cancels and settles the owned job with a teardown cause. Waking
	// here would spend a model request on an agent the host is destroying.
	if err := owner.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	w.awaitSettled(id)

	injected, followed := owner.counts()
	if followed != 0 || injected != 0 {
		t.Fatalf("followed=%d injected=%d", followed, injected)
	}
}

func TestCompletionNoticeDeliveryNeitherWakesNorInjectsWhenTheTeardownCancelThrew(t *testing.T) {
	w := setup(t, setupOptions{})
	owner := w.fakeAgent("sess-1", agentOptions{status: coreagent.StatusIdle})
	newProducer(producerOptions{
		owner: owner,
		kind:  "bash",
		label: "broken producer",
		cancel: func(*producer, string) error {
			return fmt.Errorf("cancel boom")
		},
	})
	// A producer that never settles on its own: the registry force-fails it.
	p := newProducer(producerOptions{owner: owner, label: "broken producer", never: true,
		cancel: func(*producer, string) error { return fmt.Errorf("cancel boom") }})
	id := w.start(p)

	// The registry force-fails the record instead of deadlocking. That
	// settlement also announces a teardown cause, so a throwing producer is
	// not enough to spend a model request on an owner being destroyed.
	if err := owner.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	w.awaitSettled(id)

	if !w.logs.contains("work may be orphaned") {
		t.Fatal("no orphan warning")
	}
	injected, followed := owner.counts()
	if followed != 0 || injected != 0 {
		t.Fatalf("followed=%d injected=%d", followed, injected)
	}
}

// --- completion notices -------------------------------------------------------

func TestCompletionNoticesInjectANoticeIntoTheOwningAgentWhenAnUncollectedJobSettles(t *testing.T) {
	w := setup(t, setupOptions{})
	owner := w.fakeAgent("sess-1", agentOptions{})
	p := newProducer(producerOptions{owner: owner, label: "pnpm test"})
	id := w.start(p)

	w.settle(p, id, completed("exit code: 0", ""))

	notice := owner.notice(t, 0)
	want := "background job " + string(id) + " (bash: pnpm test) finished [status: completed, exit code: 0]. No new output."
	if got := noticeText(t, notice); got != want {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
	if notice.Role != llm.RoleUser {
		t.Fatal(notice.Role)
	}
	wantSource := `{"kind":"tool-jobs","form":"notice","summary":"bash pnpm test [status: completed, exit code: 0]"}`
	if got := noticeSource(t, notice); got != wantSource {
		t.Fatalf("got  %s\nwant %s", got, wantSource)
	}
}

func TestCompletionNoticesKeepCollectionGuidanceWhenABoundedNoticeCannotCarryTheID(t *testing.T) {
	w := setup(t, setupOptions{})
	owner := w.fakeAgent("sess-1", agentOptions{})

	first := newProducer(producerOptions{owner: owner, kind: "test-task", label: strings.Repeat("x", 1000), outputLimitBytes: 55})
	firstID := w.start(first)
	w.settle(first, firstID, completed(strings.Repeat("d", 1000), ""))

	notice := owner.notice(t, 0)
	if got := noticeText(t, notice); got != "background job ended; use job_list for id." {
		t.Fatalf("got %q", got)
	}
	// The label and status detail are unbounded caller text, so the durable
	// one-line account caps itself rather than committing their full length.
	wantSource := `{"kind":"tool-jobs","form":"notice","summary":"test-task ` + strings.Repeat("x", 109) + `…"}`
	if got := noticeSource(t, notice); got != wantSource {
		t.Fatalf("got  %s\nwant %s", got, wantSource)
	}

	second := newProducer(producerOptions{owner: owner, kind: "test-task", label: strings.Repeat("x", 1000), outputLimitBytes: 60})
	secondID := w.start(second)
	w.settle(second, secondID, completed(strings.Repeat("d", 1000), ""))

	text := noticeText(t, owner.notice(t, 1))
	if len(text) > 80 {
		t.Fatalf("%d bytes: %q", len(text), text)
	}
	if want := "background job " + string(secondID) + "\nDone; job_output."; text != want {
		t.Fatalf("got  %q\nwant %q", text, want)
	}
}

func TestCompletionNoticesGuideCollectionThroughJobListWhenThePTYIDExceedsItsOutputLimit(t *testing.T) {
	// Go job ids are `<kind>-<16 hex>`, so the id length is fixed; only the
	// producer cap decides whether the notice can name it.
	w := setup(t, setupOptions{})
	owner := w.fakeAgent("sess-1", agentOptions{})
	target := newProducer(producerOptions{owner: owner, kind: "pty-send", label: strings.Repeat("x", 1000), outputLimitBytes: 56})
	id := w.start(target)

	w.settle(target, id, completed(strings.Repeat("d", 1000), ""))

	text := noticeText(t, owner.notice(t, 0))
	if len(text) > 56 {
		t.Fatalf("%d bytes: %q", len(text), text)
	}
	if text != "background job ended; use job_list for id." {
		t.Fatalf("got %q", text)
	}
}

func TestCompletionNoticesKeepACompleteJobIDAtTheExactNoticeBoundary(t *testing.T) {
	w := setup(t, setupOptions{})
	owner := w.fakeAgent("notice-boundary", agentOptions{})
	fixedBytes := len("background job test-task-" + strings.Repeat("0", 16) + "\n[notice truncated]\nDone; job_output.")
	for index, extra := range []string{"", " (t"} {
		p := newProducer(producerOptions{owner: owner, kind: "test-task", label: strings.Repeat("x", 1000), outputLimitBytes: int64(fixedBytes + len(extra))})
		id := w.start(p)
		if len(id) != len("test-task-")+16 {
			t.Fatalf("unexpected id %q", id)
		}
		w.settle(p, id, completed("", ""))

		notice := noticeText(t, owner.notice(t, index))
		if want := "background job " + string(id) + extra + "\n[notice truncated]\nDone; job_output."; notice != want {
			t.Fatalf("got  %q\nwant %q", notice, want)
		}
		if len(notice) != fixedBytes+len(extra) {
			t.Fatalf("%d bytes, want %d", len(notice), fixedBytes+len(extra))
		}
	}
}

func TestCompletionNoticesKeepACompleteJobListActionWhenTheIDExceedsASmallerBudget(t *testing.T) {
	w := setup(t, setupOptions{})
	owner := w.fakeAgent("sess-1", agentOptions{})
	limits := []int64{8, 32, 3}
	producers := make([]*producer, len(limits))
	ids := make([]jobs.JobID, len(limits))
	for i, limit := range limits {
		p := newProducer(producerOptions{owner: owner, kind: "pty-send", label: strings.Repeat("x", 100), outputLimitBytes: limit})
		producers[i] = p
		ids[i] = w.start(p)
	}
	for i := range producers {
		w.settle(producers[i], ids[i], completed("", ""))
	}

	wants := []string{"job_list", "job_list", "job"}
	for i, want := range wants {
		notice := noticeText(t, owner.notice(t, i))
		if len(notice) > int(limits[i]) {
			t.Fatalf("notice %d: %d bytes over %d: %q", i, len(notice), limits[i], notice)
		}
		if notice != want {
			t.Fatalf("notice %d: got %q want %q", i, notice, want)
		}
	}
}

func TestCompletionNoticesSuppressTheNoticeForAJobTheModelAlreadyKilled(t *testing.T) {
	w := setup(t, setupOptions{})
	owner := w.fakeAgent("sess-1", agentOptions{})
	p := newProducer(producerOptions{owner: owner})
	id := w.start(p)

	w.call("job_kill", map[string]any{"job_id": string(id)}, owner)
	w.settle(p, id, killed(""))

	if injected, _ := owner.counts(); injected != 0 {
		t.Fatalf("injected %d", injected)
	}
}

func TestCompletionNoticesSuppressTheNoticeWhenAWaitReturnedTheTerminalState(t *testing.T) {
	w := setup(t, setupOptions{})
	owner := w.fakeAgent("sess-1", agentOptions{})
	p := newProducer(producerOptions{owner: owner, kind: "test-task"})
	id := w.start(p)

	pending := w.async(context.Background(), "job_output", map[string]any{"job_id": string(id), "wait": true}, owner)
	eventually(t, "the wait to register", func() bool { return w.hooks.waitCount() > 0 })
	p.settle(completed("", "answer"))
	result := await(t, pending)
	if !strings.Contains(text(result), "answer") {
		t.Fatal(text(result))
	}
	// The settlement the wait collected is not announced again.
	w.awaitSettled(id)
	if injected, _ := owner.counts(); injected != 0 {
		t.Fatalf("injected %d", injected)
	}
}

func TestCompletionNoticesTimedOutWaitWithdrawsOnlyItsOwnClaim(t *testing.T) {
	w := setup(t, setupOptions{config: map[string]any{"waitTimeoutMs": 10, "maxWaitTimeoutMs": 1000}})
	owner := w.fakeAgent("sess-1", agentOptions{})
	p := newProducer(producerOptions{owner: owner})
	id := w.start(p)

	patient := w.async(context.Background(), "job_output", map[string]any{"job_id": string(id), "wait": true, "timeout_ms": 1000}, owner)
	eventually(t, "the patient wait to register", func() bool { return w.hooks.waitCount() > 0 })
	expectText(t, w.call("job_output", map[string]any{"job_id": string(id), "wait": true, "timeout_ms": 10}, owner), "(no new output)\n[status: running]")
	w.settle(p, id, completed("", ""))
	expectText(t, await(t, patient), "(no new output)\n[status: completed]")
	if injected, _ := owner.counts(); injected != 0 {
		t.Fatalf("injected %d", injected)
	}
}

func TestCompletionNoticesWithdrawTheWaitClaimWhenTheWaitTimesOut(t *testing.T) {
	w := setup(t, setupOptions{config: map[string]any{"waitTimeoutMs": 10, "maxWaitTimeoutMs": 20}})
	owner := w.fakeAgent("sess-1", agentOptions{})
	p := newProducer(producerOptions{owner: owner})
	id := w.start(p)

	expectText(t, w.call("job_output", map[string]any{"job_id": string(id), "wait": true}, owner), "(no new output)\n[status: running]")
	w.settle(p, id, completed("", ""))
	if injected, _ := owner.counts(); injected != 1 {
		t.Fatalf("injected %d", injected)
	}
}

func TestCompletionNoticesWithdrawTheWaitClaimWhenTheCallerAbortsTheWait(t *testing.T) {
	w := setup(t, setupOptions{})
	owner := w.fakeAgent("sess-1", agentOptions{})
	p := newProducer(producerOptions{owner: owner})
	id := w.start(p)

	aborter, cancel := context.WithCancel(context.Background())
	pending := w.async(aborter, "job_output", map[string]any{"job_id": string(id), "wait": true}, owner)
	eventually(t, "the wait to register", func() bool { return w.hooks.waitCount() > 0 })
	cancel()
	result := await(t, pending)
	expectInfo(t, result, "AbortError", "ABORTED")
	if !strings.Contains(text(result), "wait aborted") {
		t.Fatal(text(result))
	}

	w.settle(p, id, completed("", ""))
	if injected, _ := owner.counts(); injected != 1 {
		t.Fatalf("injected %d", injected)
	}
}

func TestCompletionNoticesKeepAClaimOnOneJobWhileAnotherJobSettles(t *testing.T) {
	w := setup(t, setupOptions{})
	owner := w.fakeAgent("sess-1", agentOptions{})
	killedJob := newProducer(producerOptions{owner: owner})
	other := newProducer(producerOptions{owner: owner})
	killedID := w.start(killedJob)
	otherID := w.start(other)

	w.call("job_kill", map[string]any{"job_id": string(killedID)}, owner)
	w.settle(other, otherID, completed("", ""))
	if injected, _ := owner.counts(); injected != 1 {
		t.Fatalf("injected %d", injected)
	}
	w.settle(killedJob, killedID, killed(""))
	if injected, _ := owner.counts(); injected != 1 {
		t.Fatalf("injected %d after the killed job settled", injected)
	}
}

func TestCompletionNoticesDropTheNoticeForUnownedJobsWithoutThrowing(t *testing.T) {
	w := setup(t, setupOptions{})
	// Unowned: settles with nobody to notify — nothing throws.
	unowned := newProducer(producerOptions{})
	id := w.start(unowned)
	w.settle(unowned, id, completed("", ""))
}

func TestCompletionNoticesDeliverToTheAgentCurrentlyRegisteredForTheOwnerSession(t *testing.T) {
	w := setup(t, setupOptions{})
	oldOwner := w.fakeAgent("shared", agentOptions{})
	p := newProducer(producerOptions{owner: oldOwner})
	id := w.start(p)

	oldOwner.detach()
	replacement := w.fakeAgent("shared", agentOptions{})
	w.settle(p, id, completed("", ""))

	if injected, _ := oldOwner.counts(); injected != 0 {
		t.Fatalf("old agent injected %d", injected)
	}
	if injected, _ := replacement.counts(); injected != 1 {
		t.Fatalf("replacement injected %d", injected)
	}
	expectText(t, w.call("job_output", map[string]any{"job_id": string(id)}, replacement), "(no new output)\n[status: completed]")
}

func TestCompletionNoticesDropTheNoticeWhenTheAgentRegistryLeftBeforeSettlement(t *testing.T) {
	w := setup(t, setupOptions{})
	owner := w.fakeAgent("sess-1", agentOptions{})
	p := newProducer(producerOptions{owner: owner})
	id := w.start(p)

	if err := w.agentsFiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	w.settle(p, id, completed("", ""))
	if injected, _ := owner.counts(); injected != 0 {
		t.Fatalf("injected %d", injected)
	}
}

func TestCompletionNoticesDropTheNoticeWhenTheOwnerSessionHasNoLiveAgent(t *testing.T) {
	w := setup(t, setupOptions{})
	owner := w.fakeAgent("sess-1", agentOptions{})
	p := newProducer(producerOptions{owner: owner})
	id := w.start(p)

	owner.detach()
	w.settle(p, id, completed("", ""))
	if injected, _ := owner.counts(); injected != 0 {
		t.Fatalf("injected %d", injected)
	}
}

func TestCompletionNoticesSurfaceAnInjectFailureThroughListenerContainment(t *testing.T) {
	w := setup(t, setupOptions{})
	owner := w.fakeAgent("sess-1", agentOptions{injectErr: fmt.Errorf("unexpected inject bug")})
	p := newProducer(producerOptions{owner: owner})
	id := w.start(p)

	w.settle(p, id, completed("", ""))
	// The throw escapes the notice listener and is contained (logged) by the
	// registry's per-listener containment — visible, not swallowed.
	if !w.logs.contains("unexpected inject bug") {
		t.Fatal("inject failure was swallowed")
	}
}

// --- completion notice output -------------------------------------------------

func TestCompletionNoticeOutputCarriesUnreadOutputThatFitsAndIsSpentOnceLogged(t *testing.T) {
	w := setup(t, setupOptions{})
	owner := w.fakeAgent("sess-1", agentOptions{})
	p := newProducer(producerOptions{owner: owner, label: "pnpm test"})
	id := w.start(p)
	p.append("ok 3 tests\n", jobs.ChannelStdout)
	w.settle(p, id, completed("exit code: 0", ""))

	notice := owner.notice(t, 0)
	if want := "background job " + string(id) + " (bash: pnpm test) finished [status: completed, exit code: 0]. Output:\nok 3 tests"; noticeText(t, notice) != want {
		t.Fatalf("got  %q\nwant %q", noticeText(t, notice), want)
	}
	w.logged(owner, notice)
	expectText(t, w.call("job_output", map[string]any{"job_id": string(id)}, owner), "(no new output)\n[status: completed, exit code: 0]")
}

func TestCompletionNoticeOutputInlinesExactlyInlineOutputBytesCountedInUTF8(t *testing.T) {
	// Job ids have a fixed length, so a placeholder id sizes the notice
	// exactly. Three characters, nine bytes: a character count would admit
	// the longer notice too.
	bound := len("background job bash-" + strings.Repeat("0", 16) + " (bash: exact) finished [status: completed]. Output:\n日本語")

	w := setup(t, setupOptions{config: map[string]any{"inlineOutputBytes": bound}})
	owner := w.fakeAgent("sess-1", agentOptions{})
	fits := newProducer(producerOptions{owner: owner, label: "exact"})
	fitsID := w.start(fits)
	fits.append("日本語", "")
	w.settle(fits, fitsID, completed("", ""))
	over := newProducer(producerOptions{owner: owner, label: "exact"})
	overID := w.start(over)
	over.append("日本語x", "")
	w.settle(over, overID, completed("", ""))

	inlined := owner.notice(t, 0)
	if want := "background job " + string(fitsID) + " (bash: exact) finished [status: completed]. Output:\n日本語"; noticeText(t, inlined) != want {
		t.Fatalf("got  %q\nwant %q", noticeText(t, inlined), want)
	}
	if len(noticeText(t, inlined)) != bound {
		t.Fatalf("%d bytes, want %d", len(noticeText(t, inlined)), bound)
	}
	pointer := owner.notice(t, 1)
	if want := "background job " + string(overID) + " (bash: exact) finished [status: completed]. Read its output with job_output."; noticeText(t, pointer) != want {
		t.Fatalf("got  %q\nwant %q", noticeText(t, pointer), want)
	}
	w.logged(owner, pointer)
	expectText(t, w.call("job_output", map[string]any{"job_id": string(overID)}, owner), "日本語x\n[status: completed]")
}

func TestCompletionNoticeOutputPointsOneByteOverTheBoundAtJobOutput(t *testing.T) {
	bound := len("background job bash-" + strings.Repeat("0", 16) + " (bash: exact) finished [status: completed]. Output:\n日本語")
	w := setup(t, setupOptions{config: map[string]any{"inlineOutputBytes": bound - 1}})
	owner := w.fakeAgent("sess-1", agentOptions{})
	p := newProducer(producerOptions{owner: owner, label: "exact"})
	id := w.start(p)
	p.append("日本語", "")
	w.settle(p, id, completed("", ""))

	notice := owner.notice(t, 0)
	if want := "background job " + string(id) + " (bash: exact) finished [status: completed]. Read its output with job_output."; noticeText(t, notice) != want {
		t.Fatalf("got  %q\nwant %q", noticeText(t, notice), want)
	}
	w.logged(owner, notice)
	expectText(t, w.call("job_output", map[string]any{"job_id": string(id)}, owner), "日本語\n[status: completed]")
}

func TestCompletionNoticeOutputLeavesALargeFinalResultForJobOutput(t *testing.T) {
	w := setup(t, setupOptions{})
	owner := w.fakeAgent("sess-1", agentOptions{})
	p := newProducer(producerOptions{owner: owner, kind: "test-task", label: "answer"})
	id := w.start(p)
	w.settle(p, id, completed("", strings.Repeat("r", 5_000)))

	notice := owner.notice(t, 0)
	if want := "background job " + string(id) + " (test-task: answer) finished [status: completed]. Read its output with job_output."; noticeText(t, notice) != want {
		t.Fatalf("got  %q\nwant %q", noticeText(t, notice), want)
	}
	// A logged pointer notice keeps the read: the model collects it through job_output.
	w.logged(owner, notice)
	expectText(t, w.call("job_output", map[string]any{"job_id": string(id)}, owner), strings.Repeat("r", 5_000)+"\n[status: completed]")
	expectText(t, w.call("job_output", map[string]any{"job_id": string(id)}, owner), "(no new output)\n[status: completed]")
}

func TestCompletionNoticeOutputNeverInlinesWhenInlineOutputBytesIsZero(t *testing.T) {
	w := setup(t, setupOptions{config: map[string]any{"inlineOutputBytes": 0}})
	owner := w.fakeAgent("sess-1", agentOptions{})
	p := newProducer(producerOptions{owner: owner, label: "quiet"})
	id := w.start(p)
	p.append("kept in the registry\n", "")
	w.settle(p, id, completed("", ""))

	if want := "background job " + string(id) + " (bash: quiet) finished [status: completed]. Read its output with job_output."; noticeText(t, owner.notice(t, 0)) != want {
		t.Fatalf("got %q", noticeText(t, owner.notice(t, 0)))
	}
	expectText(t, w.call("job_output", map[string]any{"job_id": string(id)}, owner), "kept in the registry\n[status: completed]")
}

func TestCompletionNoticeOutputLeavesANoticeOverTheProducerCapForJobOutput(t *testing.T) {
	w := setup(t, setupOptions{})
	owner := w.fakeAgent("sess-1", agentOptions{})
	p := newProducer(producerOptions{owner: owner, kind: "test-task", label: "capped", outputLimitBytes: 140})
	id := w.start(p)
	w.settle(p, id, completed("", strings.Repeat("r", 499)+"z"))

	if want := "background job " + string(id) + " (test-task: capped) finished [status: completed]. Read its output with job_output."; noticeText(t, owner.notice(t, 0)) != want {
		t.Fatalf("got %q", noticeText(t, owner.notice(t, 0)))
	}
	read := text(w.call("job_output", map[string]any{"job_id": string(id)}, owner))
	if len(read) > 140 {
		t.Fatalf("%d bytes: %q", len(read), read)
	}
	if !strings.HasSuffix(read, "rz\n[output truncated]\n[status: completed]") || strings.Trim(read, "r") != "z\n[output truncated]\n[status: completed]" {
		t.Fatalf("got %q", read)
	}
}

func TestCompletionNoticeOutputWithdrawsAPendingNoticeWhenJobOutputReturnsTheSameOutput(t *testing.T) {
	w := setup(t, setupOptions{})
	owner := w.fakeAgent("sess-1", agentOptions{})
	p := newProducer(producerOptions{owner: owner, kind: "test-task"})
	id := w.start(p)
	p.append("partial\n", "")
	w.settle(p, id, completed("", "answer"))

	notice := owner.notice(t, 0)
	expectText(t, w.call("job_output", map[string]any{"job_id": string(id), "wait": true}, owner), "partial\nanswer\n[status: completed]")
	if removed := owner.removedIDs(); len(removed) != 1 || removed[0] != notice.ID {
		t.Fatalf("removed %v, want %s", removed, notice.ID)
	}
	expectText(t, w.call("job_output", map[string]any{"job_id": string(id)}, owner), "(no new output)\n[status: completed]")
	if removed := owner.removedIDs(); len(removed) != 1 {
		t.Fatalf("removed %v", removed)
	}
}

func TestCompletionNoticeOutputKeepsTheOutputOfAnInlineNoticeClaimedButNeverLogged(t *testing.T) {
	w := setup(t, setupOptions{})
	owner := w.fakeAgent("sess-1", agentOptions{remove: boolPtr(false)})
	p := newProducer(producerOptions{owner: owner})
	id := w.start(p)
	p.append("lost line\n", "")
	w.settle(p, id, completed("", ""))

	notice := owner.notice(t, 0)
	// A rejected or cancelled step claims the notice without logging it.
	coreagent.EmitAgentEvent(w.ctx, owner, coreagent.EventInboxClaimed, coreagent.InboxClaimedPayload{Message: notice, Turn: 1})
	expectText(t, w.call("job_output", map[string]any{"job_id": string(id)}, owner), "lost line\n[status: completed]")
	if removed := owner.removedIDs(); len(removed) != 1 || removed[0] != notice.ID {
		t.Fatalf("removed %v", removed)
	}
}

func TestCompletionNoticeOutputSpendsOnlyTheInlineReadOfTheLoggedNoticeInItsOwnSession(t *testing.T) {
	w := setup(t, setupOptions{})
	owner := w.fakeAgent("sess-1", agentOptions{})
	other := w.fakeAgent("sess-2", agentOptions{})
	p := newProducer(producerOptions{owner: owner})
	id := w.start(p)
	p.append("kept\n", "")
	w.settle(p, id, completed("", ""))

	w.logged(other, owner.notice(t, 0))
	w.logged(owner, llm.CreateUserMessage(
		[]llm.ContentBlock{llm.TextBlock("x")},
		llm.MessageSource{Kind: SourceKind, Raw: json.RawMessage(`{"kind":"tool-jobs","form":"notice","summary":"x"}`)},
	))
	w.logged(owner, llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("hi")}, llm.MessageSource{Kind: "user"}))
	expectText(t, w.call("job_output", map[string]any{"job_id": string(id)}, owner), "kept\n[status: completed]")
}

func TestCompletionNoticeOutputWithdrawsTheNoticeFromTheAgentNowRegisteredForTheOwner(t *testing.T) {
	w := setup(t, setupOptions{})
	oldOwner := w.fakeAgent("shared", agentOptions{})
	p := newProducer(producerOptions{owner: oldOwner})
	id := w.start(p)
	w.settle(p, id, completed("", ""))
	notice := oldOwner.notice(t, 0)

	oldOwner.detach()
	replacement := w.fakeAgent("shared", agentOptions{})
	expectText(t, w.call("job_output", map[string]any{"job_id": string(id)}, replacement), "(no new output)\n[status: completed]")
	if removed := oldOwner.removedIDs(); len(removed) != 0 {
		t.Fatalf("old agent removed %v", removed)
	}
	if removed := replacement.removedIDs(); len(removed) != 1 || removed[0] != notice.ID {
		t.Fatalf("removed %v", removed)
	}
}

func TestCompletionNoticeOutputWithdrawsNothingWhenTheOwnerSessionHasNoLiveAgent(t *testing.T) {
	w := setup(t, setupOptions{})
	owner := w.fakeAgent("gone", agentOptions{})
	p := newProducer(producerOptions{owner: owner})
	id := w.start(p)
	w.settle(p, id, completed("", ""))

	owner.detach()
	expectText(t, w.call("job_output", map[string]any{"job_id": string(id)}, owner), "(no new output)\n[status: completed]")
}

func TestCompletionNoticeOutputNamesAMultiLineLabelByItsFirstLine(t *testing.T) {
	w := setup(t, setupOptions{})
	owner := w.fakeAgent("sess-1", agentOptions{})
	p := newProducer(producerOptions{owner: owner, label: "cat > a.mjs <<'EOF'\nconsole.log(1)\nEOF"})
	id := w.start(p)
	w.settle(p, id, completed("", ""))

	want := "background job " + string(id) + " (bash: cat > a.mjs <<'EOF'…) finished [status: completed]. No new output."
	if got := noticeText(t, owner.notice(t, 0)); got != want {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
}
