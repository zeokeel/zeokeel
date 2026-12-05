// Port of DSH packages/jobs/jobs-local/tests/jobs.spec.ts (selected cases)
// and tests/loader-composition.spec.ts.

package jobslocal

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/jobs/jobs"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

type logCapture struct {
	mu       sync.Mutex
	messages []string
}

func (l *logCapture) Export(record cordis.LogRecord) {
	if record.Level != cordis.LogWarn {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.messages = append(l.messages, record.Message)
}

func (l *logCapture) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.messages...)
}

type world struct {
	ctx    cordis.Context
	jobs   *LocalJobRegistry
	agents *coreagent.AgentRegistry
	logs   *logCapture
	fiber  *cordis.Fiber
}

func newWorld(t *testing.T, config map[string]any, attach bool) *world {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	// DSH's harness contexts are never disposed; ours are, and service
	// teardown awaits every producer, so settle the stragglers first.
	t.Cleanup(settleAllProducers)
	logs := &logCapture{}
	ctx.LoggerService().Exporter(logs)
	if _, err := ctx.Plugin(sessionprojection.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Plugin(&coreagent.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	var value cordis.Value
	if config != nil {
		value = config
	}
	fiber, err := ctx.Plugin(&Plugin{}, value)
	if err != nil {
		t.Fatal(err)
	}
	if fiber.State() != cordis.Active {
		t.Fatal(fiber.Error())
	}
	registry, _ := ctx.Get(jobs.Key)
	agents, _ := ctx.Get(coreagent.Key)
	w := &world{ctx: ctx, jobs: registry.(*LocalJobRegistry), agents: agents, logs: logs, fiber: fiber}
	if attach {
		w.jobs.AttachController("test-controller")
	}
	return w
}

func (w *world) liveAgent(t *testing.T, id string, presetScope scope.ScopeKey) (*agenttest.Stub, *cordis.Fiber) {
	t.Helper()
	agent, fiber := agentIn(t, w.ctx, id, presetScope)
	if _, err := w.agents.Register(w.ctx, agent); err != nil {
		t.Fatal(err)
	}
	return agent, fiber
}

type testProducer struct {
	spec    jobs.JobSpec
	outcome chan jobs.JobOutcome
	failure chan error
	mu      sync.Mutex
	cancels []string
	handle  jobs.JobHandle
	once    sync.Once
}

type producerOptions struct {
	kind             jobs.JobKind
	label            string
	owner            coreagent.Agent
	outputLimitBytes *int64
	output           []jobs.JobOutputSource
	cancel           func(p *testProducer, reason string) error
}

func newProducer(o producerOptions) *testProducer {
	p := &testProducer{outcome: make(chan jobs.JobOutcome, 1), failure: make(chan error, 1)}
	producersMu.Lock()
	producers = append(producers, p)
	producersMu.Unlock()
	kind, label := o.kind, o.label
	if kind == "" {
		kind = "bash"
	}
	if label == "" {
		label = "sleep 60"
	}
	p.spec = jobs.JobSpec{Kind: kind, Label: label, OutputLimitBytes: o.outputLimitBytes, Output: o.output}
	if o.owner != nil {
		id := o.owner.ID()
		p.spec.Owner = &id
	}
	p.spec.Run = func(job jobs.JobHandle) (jobs.JobHooks, error) {
		p.mu.Lock()
		p.handle = job
		p.mu.Unlock()
		return jobs.JobHooks{
			Cancel: func(reason string) error {
				p.mu.Lock()
				p.cancels = append(p.cancels, reason)
				p.mu.Unlock()
				if o.cancel != nil {
					return o.cancel(p, reason)
				}
				return nil
			},
			Done: func() (jobs.JobOutcome, error) {
				select {
				case outcome := <-p.outcome:
					return outcome, nil
				case err := <-p.failure:
					return jobs.JobOutcome{}, err
				}
			},
		}, nil
	}
	return p
}

var (
	producersMu sync.Mutex
	producers   []*testProducer
)

func settleAllProducers() {
	producersMu.Lock()
	all := producers
	producers = nil
	producersMu.Unlock()
	for _, p := range all {
		p.settle(jobs.JobOutcome{Status: jobs.StatusKilled})
	}
}

func (p *testProducer) settle(outcome jobs.JobOutcome) {
	p.once.Do(func() { p.outcome <- outcome })
}

func (p *testProducer) job() jobs.JobHandle {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.handle
}

func str(s string) *string { return &s }

func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

func eventually(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(time.Millisecond)
	}
}

// settled waits until the job's record is terminal.
func (w *world) settled(t *testing.T, id jobs.JobID, caller *session.SessionID) jobs.JobView {
	t.Helper()
	view := must(w.jobs.Wait(context.Background(), id, 3000, caller))
	if view.Status == jobs.StatusRunning || view.Status == jobs.StatusStopping {
		t.Fatalf("not settled: %+v", view)
	}
	return view
}

type eventLog struct {
	mu     sync.Mutex
	events []jobs.JobEvent
}

func (w *world) collect(filter jobs.JobEventFilter, types ...string) *eventLog {
	log := &eventLog{}
	// DSH `ctx.jobs.events` from the test's root context.
	w.jobs.Bind(w.ctx).Events().Subscribe(filter, func(event jobs.JobEvent) {
		if len(types) > 0 && !strings.Contains(strings.Join(types, ","), event.Type) {
			return
		}
		log.mu.Lock()
		log.events = append(log.events, event)
		log.mu.Unlock()
	})
	return log
}

func (l *eventLog) all() []jobs.JobEvent {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]jobs.JobEvent(nil), l.events...)
}

func expectJobError(t *testing.T, err error, code string) {
	t.Helper()
	var jobError *jobs.JobError
	if got, _ := dsherror.CodeOf(err); got != code || !errors.As(err, &jobError) {
		t.Fatalf("want %s, got %v", code, err)
	}
}

var idPattern = regexp.MustCompile(`^bash-[0-9a-f]{16}$`)

func TestRefusesWithoutController(t *testing.T) {
	w := newWorld(t, nil, false)
	_, err := w.jobs.Start(newProducer(producerOptions{}).spec)
	if err == nil || err.Error() != "background jobs unavailable: no job controller serves this agent (load @deepseek-ai/dsh-tool-jobs in its composition)" {
		t.Fatal(err)
	}
	expectJobError(t, err, jobs.JOB_CONTROLLER_UNAVAILABLE)
}

func TestScopedControllersServeTheirOwnersOnly(t *testing.T) {
	w := newWorld(t, nil, false)
	withControls, _ := scope.CreateScope(w.ctx, new(struct{ _ byte }), nil)
	withoutControls, _ := scope.CreateScope(w.ctx, new(struct{ _ byte }), nil)
	pluginCtx, _ := childCtx(t, withControls.Ctx)
	w.jobs.Bind(pluginCtx).AttachController("tool-jobs")
	served, _ := w.liveAgent(t, "served", scope.ScopeOf(withControls.Ctx))
	unserved, _ := w.liveAgent(t, "unserved", scope.ScopeOf(withoutControls.Ctx))
	if _, err := w.jobs.Start(newProducer(producerOptions{owner: served}).spec); err != nil {
		t.Fatal(err)
	}
	if _, err := w.jobs.Start(newProducer(producerOptions{owner: unserved}).spec); err == nil || !strings.Contains(err.Error(), "no job controller serves this agent") {
		t.Fatal(err)
	}
	if _, err := w.jobs.Start(newProducer(producerOptions{}).spec); err == nil {
		t.Fatal("unowned job served by a scoped controller")
	}
}

func TestDetachingLastControllerRearmsFence(t *testing.T) {
	w := newWorld(t, nil, false)
	detach := w.jobs.AttachController("a")
	if _, err := w.jobs.Start(newProducer(producerOptions{}).spec); err != nil {
		t.Fatal(err)
	}
	detach()
	if _, err := w.jobs.Start(newProducer(producerOptions{}).spec); err == nil {
		t.Fatal("fence not re-armed")
	}
}

func TestStartValidation(t *testing.T) {
	w := newWorld(t, nil, true)
	if _, err := w.jobs.Start(newProducer(producerOptions{kind: "-"}).spec); err != nil {
		t.Fatal(err)
	}
	spec := newProducer(producerOptions{}).spec
	spec.Kind = ""
	if _, err := w.jobs.Start(spec); err == nil || !strings.Contains(err.Error(), "invalid job kind") {
		t.Fatal(err)
	}
	spec = newProducer(producerOptions{}).spec
	spec.Label = ""
	if _, err := w.jobs.Start(spec); err == nil || !strings.Contains(err.Error(), "invalid job label") {
		t.Fatal(err)
	}
	zero := int64(0)
	if _, err := w.jobs.Start(newProducer(producerOptions{outputLimitBytes: &zero}).spec); err == nil || !strings.Contains(err.Error(), "outputLimitBytes") {
		t.Fatal(err)
	}
}

func TestRejectsInvalidConfig(t *testing.T) {
	for _, config := range []map[string]any{
		{"maxConcurrentJobsPerOwner": 0}, {"maxConcurrentJobsPerOwner": -1}, {"maxConcurrentJobsPerOwner": 1.5},
		{"maxConcurrentJobsPerOwner": float64(maxSafeInteger + 1)}, {"pumpPollMs": 0},
	} {
		ctx := cordis.Root()
		fiber, err := ctx.Plugin(&Plugin{}, config)
		if err == nil && fiber.State() == cordis.Active {
			t.Fatalf("accepted %v", config)
		}
		_ = ctx.DisposeAll()
	}
	w := newWorld(t, map[string]any{"maxConcurrentJobsPerOwner": float64(maxSafeInteger)}, true)
	if w.jobs.core.config.MaxConcurrentJobsPerOwner != maxSafeInteger {
		t.Fatal(w.jobs.core.config)
	}
}

func TestDefaultLimitTen(t *testing.T) {
	w := newWorld(t, nil, true)
	var live []*testProducer
	for range 10 {
		p := newProducer(producerOptions{})
		must(w.jobs.Start(p.spec))
		live = append(live, p)
	}
	blocked := newProducer(producerOptions{})
	ran := false
	run := blocked.spec.Run
	blocked.spec.Run = func(h jobs.JobHandle) (jobs.JobHooks, error) { ran = true; return run(h) }
	_, err := w.jobs.Start(blocked.spec)
	if err == nil || !strings.Contains(err.Error(), "background job limit reached for this owner (limit: 10)") {
		t.Fatal(err)
	}
	expectJobError(t, err, jobs.JOB_LIMIT_REACHED)
	if ran {
		t.Fatal("producer started past the limit")
	}
	for _, p := range live {
		p.settle(jobs.JobOutcome{Status: jobs.StatusCompleted})
	}
}

func TestStoppingJobHoldsTheBucket(t *testing.T) {
	w := newWorld(t, map[string]any{"maxConcurrentJobsPerOwner": 1}, true)
	first := newProducer(producerOptions{})
	id := must(w.jobs.Start(first.spec))
	if !idPattern.MatchString(id) {
		t.Fatal(id)
	}
	if outcome := must(w.jobs.Kill(id, nil, "")); outcome != jobs.KillRequested {
		t.Fatal(outcome)
	}
	if _, err := w.jobs.Start(newProducer(producerOptions{}).spec); err == nil || !strings.Contains(err.Error(), "(limit: 1)") {
		t.Fatal(err)
	}
	first.settle(jobs.JobOutcome{Status: jobs.StatusKilled})
	w.settled(t, id, nil)
	must(w.jobs.Start(newProducer(producerOptions{}).spec))
}

func TestRetriesShortUUIDCollision(t *testing.T) {
	w := newWorld(t, nil, true)
	ids := []string{"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", "aaaaaaaa-aaaa-4aaa-8aaa-bbbbbbbbbbbb", "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"}
	original := randomUUID
	randomUUID = func() string { next := ids[0]; ids = ids[1:]; return next }
	defer func() { randomUUID = original }()
	first := must(w.jobs.Start(newProducer(producerOptions{}).spec))
	second := must(w.jobs.Start(newProducer(producerOptions{}).spec))
	if first != "bash-aaaaaaaaaaaa4aaa" || second != "bash-bbbbbbbbbbbb4bbb" {
		t.Fatal(first, second)
	}
	list := w.jobs.List(nil)
	if len(list) != 2 || list[0].ID != first || list[1].ID != second {
		t.Fatal(list)
	}
}

func TestReadConsumesReadAtDoesNot(t *testing.T) {
	w := newWorld(t, nil, true)
	p := newProducer(producerOptions{})
	id := must(w.jobs.Start(p.spec))
	p.job().Append("first", jobs.JobAppendOptions{Channel: "stdout"})
	p.job().Append("err", jobs.JobAppendOptions{Channel: "stderr"})
	first := must(w.jobs.Read(id, nil))
	deepEqual(t, first.Chunks, []jobs.JobChunk{{At: 0, Text: "first", Channel: "stdout"}, {At: 5, Text: "err", Channel: "stderr"}})
	if first.Lossy || first.Result != nil || first.Job.Status != jobs.StatusRunning || first.Job.Output.Total != 8 {
		t.Fatalf("%+v", first)
	}
	if len(must(w.jobs.Read(id, nil)).Chunks) != 0 {
		t.Fatal("cursor did not advance")
	}
	if len(must(w.jobs.ReadAt(id, 0, nil)).Chunks) != 2 {
		t.Fatal("readAt")
	}
	p.job().Append("rest", jobs.JobAppendOptions{})
	deepEqual(t, must(w.jobs.Read(id, nil)).Chunks, []jobs.JobChunk{{At: 8, Text: "rest"}})
	if _, err := w.jobs.ReadAt(id, -1, nil); err == nil || !strings.Contains(err.Error(), "invalid output read offset") {
		t.Fatal(err)
	}
}

func TestResultHandedOutOnce(t *testing.T) {
	w := newWorld(t, nil, true)
	p := newProducer(producerOptions{kind: "test-task", label: "research job"})
	id := must(w.jobs.Start(p.spec))
	p.settle(jobs.JobOutcome{Status: jobs.StatusCompleted, Result: str("final answer")})
	w.settled(t, id, nil)
	read := must(w.jobs.Read(id, nil))
	if read.Result == nil || *read.Result != "final answer" || read.Job.FinishedAt == nil {
		t.Fatalf("%+v", read)
	}
	if must(w.jobs.Read(id, nil)).Result != nil {
		t.Fatal("result handed out twice")
	}
	limit := int64(64)
	limited := must(w.jobs.Start(newProducer(producerOptions{outputLimitBytes: &limit}).spec))
	if view := must(w.jobs.Get(limited, nil)); *view.OutputLimitBytes != 64 {
		t.Fatal(view)
	}
}

func TestUnknownJob(t *testing.T) {
	w := newWorld(t, nil, true)
	_, err := w.jobs.Get("bash-99", nil)
	if err == nil || err.Error() != "unknown job bash-99" {
		t.Fatal(err)
	}
	expectJobError(t, err, jobs.JOB_NOT_FOUND)
}

func TestSettlementAnnouncedWithContainment(t *testing.T) {
	w := newWorld(t, nil, true)
	w.jobs.Events().Subscribe(jobs.JobEventFilter{Owners: "all"}, func(jobs.JobEvent) { panic(errors.New("listener boom")) })
	seen := w.collect(jobs.JobEventFilter{Owners: "all"}, "settled")
	p := newProducer(producerOptions{})
	id := must(w.jobs.Start(p.spec))
	p.settle(jobs.JobOutcome{Status: jobs.StatusCompleted, Detail: str("exit code: 0")})
	eventually(t, func() bool { return len(seen.all()) == 1 })
	event := seen.all()[0]
	if event.Cause != jobs.CauseProducer || event.Job.ID != id || *event.Job.Detail != "exit code: 0" {
		t.Fatalf("%+v", event)
	}
	if !strings.Contains(strings.Join(w.logs.all(), "\n"), "listener boom") {
		t.Fatal(w.logs.all())
	}
}

func TestDoneRejectionIsFailed(t *testing.T) {
	w := newWorld(t, nil, true)
	p := newProducer(producerOptions{})
	id := must(w.jobs.Start(p.spec))
	p.failure <- errors.New("transport exploded")
	view := w.settled(t, id, nil)
	if view.Status != jobs.StatusFailed || *view.Detail != "Error: transport exploded" {
		t.Fatalf("%+v", view)
	}
	if !strings.Contains(strings.Join(w.logs.all(), "\n"), "producer contract violation") {
		t.Fatal(w.logs.all())
	}
}

func TestKillForwardsReasonAndMergesDetail(t *testing.T) {
	w := newWorld(t, nil, true)
	seen := w.collect(jobs.JobEventFilter{Owners: "all"}, "stopping", "settled")
	p := newProducer(producerOptions{})
	id := must(w.jobs.Start(p.spec))
	if must(w.jobs.Kill(id, nil, "no longer needed")) != jobs.KillRequested {
		t.Fatal("kill")
	}
	deepEqual(t, p.cancels, []string{"no longer needed"})
	if w.jobs.List(nil)[0].Status != jobs.StatusStopping {
		t.Fatal("not stopping")
	}
	p.settle(jobs.JobOutcome{Status: jobs.StatusKilled, Detail: str("signal: SIGTERM")})
	eventually(t, func() bool { return len(seen.all()) == 2 })
	events := seen.all()
	if events[0].Type != jobs.EventStopping || events[1].Cause != jobs.CauseKill || *events[1].Job.Detail != "signal: SIGTERM; no longer needed" {
		t.Fatalf("%+v", events)
	}
	if must(w.jobs.Kill(id, nil, "")) != jobs.KillAlreadyFinished {
		t.Fatal("already-finished")
	}

	killed := newProducer(producerOptions{})
	killedID := must(w.jobs.Start(killed.spec))
	must(w.jobs.Kill(killedID, nil, "cancelled by the user"))
	killed.settle(jobs.JobOutcome{Status: jobs.StatusKilled})
	outran := newProducer(producerOptions{})
	outranID := must(w.jobs.Start(outran.spec))
	must(w.jobs.Kill(outranID, nil, "too late"))
	outran.settle(jobs.JobOutcome{Status: jobs.StatusCompleted, Detail: str("exit code: 0"), ExitCode: new(int)})
	if *w.settled(t, killedID, nil).Detail != "cancelled by the user" {
		t.Fatal("killed detail")
	}
	if view := w.settled(t, outranID, nil); *view.Detail != "exit code: 0" || view.ExitCode == nil {
		t.Fatalf("%+v", view)
	}
}

func TestThrowingCancelLeavesJobUntouched(t *testing.T) {
	w := newWorld(t, nil, true)
	seen := w.collect(jobs.JobEventFilter{Owners: "all"}, "stopping", "settled")
	p := newProducer(producerOptions{cancel: func(*testProducer, string) error { return errors.New("cancel boom") }})
	id := must(w.jobs.Start(p.spec))
	if _, err := w.jobs.Kill(id, nil, ""); err == nil || err.Error() != "cancel boom" {
		t.Fatal(err)
	}
	if must(w.jobs.Get(id, nil)).Status != jobs.StatusRunning || len(seen.all()) != 0 {
		t.Fatal("kill mutated the job")
	}
	p.settle(jobs.JobOutcome{Status: jobs.StatusCompleted})
	eventually(t, func() bool { return len(seen.all()) == 1 })
	if seen.all()[0].Cause != jobs.CauseProducer {
		t.Fatal(seen.all())
	}
}

func TestWait(t *testing.T) {
	w := newWorld(t, nil, true)
	seen := w.collect(jobs.JobEventFilter{Owners: "all"}, "settled")
	p := newProducer(producerOptions{})
	id := must(w.jobs.Start(p.spec))
	if view := must(w.jobs.Wait(context.Background(), id, 5, nil)); view.Status != jobs.StatusRunning {
		t.Fatal(view)
	}
	if len(w.jobs.core.store[id].waiters) != 0 {
		t.Fatal("timed-out waiter retained")
	}
	for _, bad := range []float64{0, -1} {
		if _, err := w.jobs.Wait(context.Background(), id, bad, nil); err == nil || !strings.Contains(err.Error(), "invalid wait timeout") {
			t.Fatal(err)
		}
	}
	signal, abort := context.WithCancel(context.Background())
	go func() { time.Sleep(5 * time.Millisecond); abort() }()
	_, err := w.jobs.Wait(signal, id, 5000, nil)
	var aborted *WaitAbortedError
	if !errors.As(err, &aborted) || err.Error() != "wait aborted" || aborted.ErrorName() != "AbortError" || aborted.ErrorCode() != "ABORTED" {
		t.Fatal(err)
	}
	if _, err := w.jobs.Wait(signal, id, 5000, nil); !errors.As(err, &aborted) {
		t.Fatal(err)
	}
	if must(w.jobs.Get(id, nil)).Status != jobs.StatusRunning {
		t.Fatal("abort killed the job")
	}

	done := make(chan jobs.JobView)
	go func() { view, _ := w.jobs.Wait(context.Background(), id, 5000, nil); done <- view }()
	eventually(t, func() bool {
		w.jobs.core.mu.Lock()
		defer w.jobs.core.mu.Unlock()
		return len(w.jobs.core.store[id].waiters) == 1
	})
	p.settle(jobs.JobOutcome{Status: jobs.StatusCompleted})
	if view := <-done; view.Status != jobs.StatusCompleted {
		t.Fatal(view)
	}
	eventually(t, func() bool { return len(seen.all()) == 1 })
	if !seen.all()[0].Awaited {
		t.Fatal("settlement not awaited")
	}
	if view := must(w.jobs.Wait(context.Background(), id, 5000, nil)); view.Status != jobs.StatusCompleted {
		t.Fatal(view)
	}
}

// TestWaitAbortedErrorCarriesTheAbortedIdentity pins the DSH identity a wait
// cancellation records: DSH's `waitAborted()` throws an Error named
// `AbortError`, and the tools pipeline classifies it as `ABORTED`
// (`TOOL_ABORTED`). The Go error therefore has to expose the same name and
// code to any consumer that reads the structured identity only.
func TestWaitAbortedErrorCarriesTheAbortedIdentity(t *testing.T) {
	var err error = &WaitAbortedError{}
	if err.Error() != "wait aborted" {
		t.Fatal(err.Error())
	}
	if name := err.(interface{ ErrorName() string }).ErrorName(); name != "AbortError" {
		t.Fatal(name)
	}
	if code := err.(interface{ ErrorCode() string }).ErrorCode(); code != "ABORTED" {
		t.Fatal(code)
	}
}

func TestAbortAfterSettlementStillDeliversProjection(t *testing.T) {
	w := newWorld(t, nil, true)
	signal, abort := context.WithCancel(context.Background())
	w.jobs.Events().Subscribe(jobs.JobEventFilter{Owners: "all"}, func(event jobs.JobEvent) {
		if event.Type == jobs.EventSettled {
			abort()
		}
	})
	p := newProducer(producerOptions{})
	id := must(w.jobs.Start(p.spec))
	done := make(chan error)
	go func() {
		view, err := w.jobs.Wait(signal, id, 5000, nil)
		if err == nil && view.Status != jobs.StatusCompleted {
			err = errors.New(view.Status)
		}
		done <- err
	}()
	eventually(t, func() bool {
		w.jobs.core.mu.Lock()
		defer w.jobs.core.mu.Unlock()
		return len(w.jobs.core.store[id].waiters) == 1
	})
	p.settle(jobs.JobOutcome{Status: jobs.StatusCompleted})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestUnwatchedSettlementIsNotAwaited(t *testing.T) {
	w := newWorld(t, nil, true)
	seen := w.collect(jobs.JobEventFilter{Owners: "all"}, "settled")
	p := newProducer(producerOptions{})
	id := must(w.jobs.Start(p.spec))
	must(w.jobs.Wait(context.Background(), id, 5, nil))
	p.settle(jobs.JobOutcome{Status: jobs.StatusCompleted})
	eventually(t, func() bool { return len(seen.all()) == 1 })
	if seen.all()[0].Awaited {
		t.Fatal("awaited")
	}
}

func TestRemove(t *testing.T) {
	w := newWorld(t, nil, true)
	seen := w.collect(jobs.JobEventFilter{Owners: "all"}, "removed")
	p := newProducer(producerOptions{})
	id := must(w.jobs.Start(p.spec))
	if err := w.jobs.Remove(id, nil); err == nil || !strings.Contains(err.Error(), "is still running") {
		t.Fatal(err)
	}
	p.settle(jobs.JobOutcome{Status: jobs.StatusCompleted, Detail: str("exit code: 0")})
	w.settled(t, id, nil)
	if err := w.jobs.Remove(id, nil); err != nil {
		t.Fatal(err)
	}
	if len(w.jobs.List(nil)) != 0 {
		t.Fatal("still listed")
	}
	if _, err := w.jobs.Get(id, nil); err == nil || err.Error() != "unknown job "+id {
		t.Fatal(err)
	}
	if events := seen.all(); len(events) != 1 || events[0].Job.ID != id || *events[0].Job.Detail != "exit code: 0" {
		t.Fatal(events)
	}
}

func TestOwnerIsolation(t *testing.T) {
	w := newWorld(t, nil, true)
	alice, _ := w.liveAgent(t, "alice", nil)
	aliceID, bobID := alice.ID(), session.SessionID("bob")
	owned := must(w.jobs.Start(newProducer(producerOptions{owner: alice}).spec))
	unowned := must(w.jobs.Start(newProducer(producerOptions{}).spec))
	if _, err := w.jobs.Get(owned, &bobID); err == nil {
		t.Fatal("foreign read")
	} else {
		expectJobError(t, err, jobs.JOB_FOREIGN_SESSION)
		if err.Error() != "job "+owned+" belongs to another session" {
			t.Fatal(err)
		}
	}
	if _, err := w.jobs.Get(owned, nil); err == nil {
		t.Fatal("caller-less read of an owned job")
	}
	must(w.jobs.Get(owned, &aliceID))
	must(w.jobs.Get(unowned, &bobID))
	if list := w.jobs.List(&bobID); len(list) != 1 || list[0].ID != unowned {
		t.Fatal(list)
	}
	if list := w.jobs.List(&aliceID); len(list) != 2 || *list[0].Owner != aliceID {
		t.Fatal(list)
	}
	ghost := session.SessionID("ghost")
	spec := newProducer(producerOptions{}).spec
	spec.Owner = &ghost
	_, err := w.jobs.Start(spec)
	expectJobError(t, err, jobs.JOB_OWNER_NOT_LIVE)
	if err.Error() != `session "ghost" has no live agent (background job owner must be live)` {
		t.Fatal(err)
	}
}

func TestOwnerWithoutAgentRegistry(t *testing.T) {
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	must(ctx.Plugin(&Plugin{}, nil))
	registry, _ := ctx.Get(jobs.Key)
	registry.AttachController("x")
	owner := session.SessionID("x")
	spec := newProducer(producerOptions{}).spec
	spec.Owner = &owner
	_, err := registry.Start(spec)
	expectJobError(t, err, jobs.JOB_OWNER_REGISTRY_UNAVAILABLE)
}

func TestOwnerCleanupDrains(t *testing.T) {
	w := newWorld(t, nil, true)
	owner, fiber := w.liveAgent(t, "owner", nil)
	ownerID := owner.ID()
	removed := w.collect(jobs.JobEventFilter{Owner: &ownerID}, "removed")
	settled := w.collect(jobs.JobEventFilter{Owners: "all"}, "settled")
	long := newProducer(producerOptions{kind: "test-task", label: "long research", owner: owner, cancel: func(p *testProducer, _ string) error {
		p.settle(jobs.JobOutcome{Status: jobs.StatusKilled})
		return nil
	}})
	must(w.jobs.Start(long.spec))
	terminal := newProducer(producerOptions{owner: owner})
	terminalID := must(w.jobs.Start(terminal.spec))
	terminal.settle(jobs.JobOutcome{Status: jobs.StatusCompleted})
	w.settled(t, terminalID, &ownerID)

	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	deepEqual(t, long.cancels, []string{"owner disposed"})
	if len(w.jobs.List(&ownerID)) != 0 {
		t.Fatal("rows kept")
	}
	events := removed.all()
	if len(events) != 2 || !strings.HasPrefix(events[0].Job.ID, "test-task-") || !idPattern.MatchString(events[1].Job.ID) {
		t.Fatal(events)
	}
	last := settled.all()[len(settled.all())-1]
	if last.Cause != jobs.CauseTeardown || last.Job.Status != jobs.StatusKilled {
		t.Fatalf("%+v", last)
	}
	if len(w.jobs.core.ownerCleanups) != 0 {
		t.Fatal("owner cleanup retained")
	}
}

func TestTeardownForceFailsThrowingCancel(t *testing.T) {
	w := newWorld(t, nil, true)
	p := newProducer(producerOptions{cancel: func(*testProducer, string) error { return errors.New("stuck") }})
	id := must(w.jobs.Start(p.spec))
	removed := w.collect(jobs.JobEventFilter{Owners: "all"}, "removed")
	if err := w.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	events := removed.all()
	if len(events) != 1 || events[0].Job.ID != id || events[0].Job.Status != jobs.StatusFailed ||
		*events[0].Job.Detail != "cancel threw during teardown; work may be orphaned: Error: stuck" {
		t.Fatalf("%+v", events)
	}
	p.settle(jobs.JobOutcome{Status: jobs.StatusCompleted})
}

func TestEventsAndProgress(t *testing.T) {
	w := newWorld(t, nil, true)
	seen := w.collect(jobs.JobEventFilter{Owners: "all"}, "registered", "progress", "stopping", "settled")
	p := newProducer(producerOptions{})
	id := must(w.jobs.Start(p.spec))
	p.job().UpdateProgress("3/10 agents done")
	if view := must(w.jobs.Get(id, nil)); *view.Progress != "3/10 agents done" {
		t.Fatal(view)
	}
	must(w.jobs.Kill(id, nil, ""))
	p.settle(jobs.JobOutcome{Status: jobs.StatusKilled})
	view := w.settled(t, id, nil)
	if view.Progress != nil || view.Detail != nil {
		t.Fatalf("%+v", view)
	}
	eventually(t, func() bool { return len(seen.all()) == 4 })
	var types []string
	for _, event := range seen.all() {
		types = append(types, event.Type)
	}
	deepEqual(t, types, []string{"registered", "progress", "stopping", "settled"})
}

func TestOutputRingSettlement(t *testing.T) {
	w := newWorld(t, map[string]any{"retainBytes": 1024, "settledRetainBytes": 4}, true)
	outputs := w.collect(jobs.JobEventFilter{Owners: "all"}, "output")
	p := newProducer(producerOptions{})
	id := must(w.jobs.Start(p.spec))
	p.job().Append("abcdefgh", jobs.JobAppendOptions{})
	p.settle(jobs.JobOutcome{Status: jobs.StatusCompleted, Detail: str("exit code: 0")})
	w.settled(t, id, nil)
	eventually(t, func() bool { return len(outputs.all()) == 2 })
	if view := must(w.jobs.Get(id, nil)); view.Output.Total != 8 || view.Output.Earliest != 0 {
		t.Fatal(view)
	}
	deepEqual(t, must(w.jobs.Read(id, nil)).Chunks, []jobs.JobChunk{{At: 0, Text: "abcdefgh"}})
	deepEqual(t, must(w.jobs.Get(id, nil)).Output, jobs.JobOutput{Total: 8, Earliest: 4})
	deepEqual(t, must(w.jobs.ReadAt(id, 0, nil)), jobs.JobOutputRead{Chunks: []jobs.JobChunk{{At: 4, Text: "efgh", GapBefore: true}}, Next: 8, Lossy: true})
	p.job().Append("late", jobs.JobAppendOptions{})
	p.job().UpdateProgress("late progress")
	logs := strings.Join(w.logs.all(), "\n")
	if !strings.Contains(logs, "append to settled job") || !strings.Contains(logs, "progress update on settled job") || len(outputs.all()) != 2 {
		t.Fatal(logs)
	}
}

func TestStagedStarterWritesAndPullSources(t *testing.T) {
	w := newWorld(t, map[string]any{"pumpPollMs": 5}, true)
	outputs := w.collect(jobs.JobEventFilter{Owners: "all"}, "registered", "output")
	reads := []scriptedRead{{text: "now"}, {text: ""}, {text: "later", spillPath: "/spill/a"}}
	for range 10000 {
		reads = append(reads, scriptedRead{spillPath: "/spill/a"})
	}
	src := &scripted{reads: reads}
	p := newProducer(producerOptions{output: []jobs.JobOutputSource{src.source("stdout"), {Read: func(int64) jobs.JobSourceRead { panic(errors.New("source boom")) }}}})
	run := p.spec.Run
	p.spec.Run = func(h jobs.JobHandle) (jobs.JobHooks, error) {
		h.Append("staged", jobs.JobAppendOptions{})
		h.UpdateProgress("starting")
		return run(h)
	}
	id := must(w.jobs.Start(p.spec))
	first := outputs.all()[0]
	if first.Type != jobs.EventRegistered || first.Job.Output.Total != 6 || *first.Job.Progress != "starting" {
		t.Fatalf("%+v", first)
	}
	eventually(t, func() bool { return must(w.jobs.Get(id, nil)).Output.Total >= 14 })
	p.settle(jobs.JobOutcome{Status: jobs.StatusCompleted})
	view := w.settled(t, id, nil)
	deepEqual(t, view.Output.SpillPaths, []string{"/spill/a"})
	var texts []string
	for _, chunk := range must(w.jobs.Read(id, nil)).Chunks {
		texts = append(texts, chunk.Text)
	}
	deepEqual(t, texts, []string{"staged", "now", "later"})
	if logs := strings.Join(w.logs.all(), "\n"); strings.Count(logs, "its stream stops here") != 1 {
		t.Fatal(logs)
	}
}

func TestSessionLifecycleRecords(t *testing.T) {
	w := newWorld(t, nil, true)
	owner, _ := w.liveAgent(t, "journal-owner", nil)
	ownerID := owner.ID()
	originalNow := now
	clock := int64(1000)
	now = func() int64 { return clock }
	defer func() { now = originalNow }()
	p := newProducer(producerOptions{owner: owner})
	p.spec.ToolCall = &jobs.JobToolCall{CallID: "root:ptc:1", RootCallID: "root"}
	id := must(w.jobs.Start(p.spec))
	must(w.jobs.Kill(id, &ownerID, "requested by user"))
	for _, event := range owner.Session().SnapshotEvents(0, -1) {
		if event.Type == jobs.EventJobSettled {
			t.Fatal("settled recorded before producer settlement")
		}
	}
	clock = 2500
	p.settle(jobs.JobOutcome{Status: jobs.StatusKilled})
	w.settled(t, id, &ownerID)
	var data []string
	for _, event := range owner.Session().SnapshotEvents(0, -1) {
		if strings.HasPrefix(event.Type, "job/") {
			data = append(data, event.Type+" "+string(must(sf.MarshalJS(event.Data))))
		}
	}
	deepEqual(t, data, []string{
		`job/registered {"jobId":"` + id + `","owner":"journal-owner","kind":"bash","label":"sleep 60","startedAt":1000,"toolCall":{"callId":"root:ptc:1","rootCallId":"root"}}`,
		`job/settled {"jobId":"` + id + `","owner":"journal-owner","kind":"bash","label":"sleep 60","startedAt":1000,"toolCall":{"callId":"root:ptc:1","rootCallId":"root"},"finishedAt":2500,"status":"killed","cause":"kill","producerReported":true,"detail":"requested by user"}`,
	})
}

// TestLoaderComposition ports loader-composition.spec.ts: the row's
// provider-owned admission config applies.
func TestLoaderComposition(t *testing.T) {
	w := newWorld(t, map[string]any{"maxConcurrentJobsPerOwner": 1}, true)
	p := newProducer(producerOptions{})
	must(w.jobs.Start(p.spec))
	if _, err := w.jobs.Start(newProducer(producerOptions{}).spec); err == nil || !strings.Contains(err.Error(), "(limit: 1)") {
		t.Fatal(err)
	}
	p.settle(jobs.JobOutcome{Status: jobs.StatusKilled})
}
