// Port of DSH packages/subagent/subagent/tests/external-activation.spec.ts
// and tests/external-lifecycle.spec.ts.
//
// External execution ownership, result delivery, and process cleanup: a
// scripted external provider (the same fixture shape the DSH spec uses: a
// `start` closure returning a run handle whose result/dispose the test holds
// open) starts against the real manager, the real session store, projections,
// Agent registry, working-directory service and session query. No module-level
// doubles are needed: every interleaving point is a real gate in the provider
// or in a lifecycle listener.

package subagent_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
)

// extGate is one openable latch.
type extGate struct {
	ch   chan struct{}
	once sync.Once
}

func newExtGate() *extGate { return &extGate{ch: make(chan struct{})} }

// open releases every waiter (idempotent).
func (g *extGate) open() { g.once.Do(func() { close(g.ch) }) }

// wait blocks until open.
func (g *extGate) wait() { <-g.ch }

// extParent is one registered Agent double: its Session is durable lineage,
// and its inbox records every delivery so a test can assert what the manager
// told the parent without driving a model turn (DSH's `createInboxStub`).
type extParent struct {
	id      session.SessionID
	session *session.Session
	ctx     cordis.Context
	status  agent.AgentStatus

	mu       sync.Mutex
	nextTurn []llm.Message
	nextStep []llm.Message
	cancels  []session.AgentCancelCause
}

func (p *extParent) ID() session.SessionID          { return p.id }
func (p *extParent) Options() *agent.AgentOptions   { return &agent.AgentOptions{} }
func (p *extParent) Session() *session.Session      { return p.session }
func (p *extParent) Model() agent.Model             { panic("extParent.Model") }
func (p *extParent) Inbox() agent.Inbox             { panic("extParent.Inbox") }
func (p *extParent) Status() agent.AgentStatus      { return p.status }
func (p *extParent) Ctx() cordis.Context            { return p.ctx }
func (p *extParent) WhenIdle(context.Context) error { return nil }
func (p *extParent) RunMaintenance(func(context.Context) (any, error)) (any, error) {
	panic("extParent.RunMaintenance")
}

func (p *extParent) Cancel(cause session.AgentCancelCause, options *agent.CancelOptions) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cancels = append(p.cancels, cause)
	if options == nil || !options.KeepInbox {
		p.nextTurn, p.nextStep = nil, nil
	}
	return nil
}

func (p *extParent) Send(message llm.Message, target agent.InboxTarget, _ bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if target == agent.NextStep {
		p.nextStep = append(p.nextStep, message)
	} else {
		p.nextTurn = append(p.nextTurn, message)
	}
	return nil
}

func (p *extParent) Followup(message llm.Message) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.nextTurn = append(p.nextTurn, message)
	return nil
}

func (p *extParent) Steer(message llm.Message) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.nextStep = append(p.nextStep, message)
	return nil
}

func (p *extParent) Inject(message llm.Message) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.nextStep = append(p.nextStep, message)
	return nil
}

// nextTurnMessages copies the queued next-turn notices.
func (p *extParent) nextTurnMessages() []llm.Message {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]llm.Message(nil), p.nextTurn...)
}

// scriptedExternalProvider is an out-of-process style backend whose `start`
// the test scripts (DSH's inline `{ name, capabilities, start }` provider).
type scriptedExternalProvider struct {
	name  string
	start func(subagent.ResolvedStartRequest) (*subagent.Run, error)
}

func (p *scriptedExternalProvider) Name() string { return p.name }
func (*scriptedExternalProvider) Capabilities() subagent.Capabilities {
	return subagent.NO_START_CAPABILITIES
}
func (*scriptedExternalProvider) InheritsParentContext() bool { return false }
func (p *scriptedExternalProvider) Start(request subagent.ResolvedStartRequest) (*subagent.Run, error) {
	return p.start(request)
}

// extExecution is one controllable backend execution (DSH `execution()`):
// result and cleanup resolvers, a `cleaning` signal that dispose began, and a
// dispose counter.
type extExecution struct {
	result  *subagent.ResultFuture
	cleaned chan struct{}
	cleanup *extGate

	cleanedOnce sync.Once
	disposed    atomic.Int32
	cleanupErr  error
	dispose     func() error
}

func newExtExecution() *extExecution {
	e := &extExecution{result: subagent.NewResultFuture(), cleaned: make(chan struct{}), cleanup: newExtGate()}
	e.dispose = func() error {
		if e.disposed.Add(1) == 1 {
			e.cleanedOnce.Do(func() { close(e.cleaned) })
		}
		e.cleanup.wait()
		return e.cleanupErr
	}
	return e
}

// run publishes the handle over this execution.
func (e *extExecution) run(id string) *subagent.Run {
	return &subagent.Run{ID: session.SessionID(id), Result: e.result, Dispose: e.dispose}
}

// extHarness is the real composition plus the registered parent.
type extHarness struct {
	root        cordis.Context
	sessions    *session.SessionStore
	agents      *agent.AgentRegistry
	projections *sp.SessionProjectionRegistry
	runtime     *subagent.Runtime
	parent      *extParent
	detach      func()
}

// newExtHarness mounts only the registries an external child's parent needs;
// no model is driven.
func newExtHarness(t *testing.T) *extHarness {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	workdir := t.TempDir()
	for _, step := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{session.Plugin{}, nil},
		{sp.Plugin{}, nil},
		{&agent.Plugin{}, nil},
		{fslocal.Plugin{}, nil},
		{&systemprompt.Plugin{}, nil},
		{&workingdirectory.Plugin{}, map[string]any{"defaultDirectory": workdir}},
		{provideSessionQuery{}, nil},
		{&subagent.Plugin{}, map[string]any{"maxDepth": 3, "maxActiveSubagents": 8}},
	} {
		mount(t, ctx, step.plugin, step.config)
	}
	h := &extHarness{
		root:        ctx,
		sessions:    mustGet(t, ctx, session.Key),
		agents:      mustGet(t, ctx, agent.Key),
		projections: mustGet(t, ctx, sp.Key),
		runtime:     mustGet(t, ctx, subagent.Key),
	}
	h.parent, h.detach = h.newParent(t, "external-parent")
	return h
}

// newParent creates one registered, observable parent Agent and its detach.
func (h *extHarness) newParent(t *testing.T, id session.SessionID) (*extParent, func()) {
	t.Helper()
	stored, err := h.sessions.Create(h.root, id, nil)
	if err != nil {
		t.Fatalf("create parent session: %v", err)
	}
	return h.registerParent(t, stored)
}

// registerParent registers one Agent double for an existing session.
func (h *extHarness) registerParent(t *testing.T, stored *session.Session) (*extParent, func()) {
	t.Helper()
	parent := &extParent{id: stored.ID(), session: stored, ctx: h.root, status: agent.StatusIdle}
	detach, err := h.agents.Register(h.root, parent)
	if err != nil {
		t.Fatalf("register parent: %v", err)
	}
	t.Cleanup(detach)
	return parent, detach
}

// replacementParent registers a second instance for the same identity (DSH
// `ctx.agents.enter({...parent})`).
func (h *extHarness) replacementParent(t *testing.T, original *extParent) (*extParent, func()) {
	t.Helper()
	return h.registerParent(t, original.session)
}

// register installs one scripted external provider.
func (h *extHarness) register(t *testing.T, provider *scriptedExternalProvider) {
	t.Helper()
	if _, err := h.runtime.RegisterProvider(provider); err != nil {
		t.Fatalf("register provider: %v", err)
	}
}

// start begins one activation through the real service.
func (h *extHarness) start(t *testing.T, parent *extParent, delivery, name string) (*subagent.Activation, error) {
	t.Helper()
	spec := subagent.ActivationSpec{
		Provider: "external", Label: "External work", Prompt: []llm.ContentBlock{llm.TextBlock("Work independently")},
		Parent: parent, Signal: context.Background(), Delivery: delivery,
	}
	if name != "" {
		spec.Name = name
	}
	return h.runtime.StartActivation(spec)
}

// records reads one parent's parent-owned catalog.
func (h *extHarness) records(t *testing.T, parent *extParent) []subagent.CatalogEntry {
	t.Helper()
	snapshot, err := h.projections.Snapshot(parent.session, nil)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	entries, _ := snapshot.Values[subagent.CatalogProjectionKey].([]subagent.CatalogEntry)
	return entries
}

// waitOpen blocks until one gate opens within the budget.
func waitOpen(t *testing.T, gate *extGate) {
	t.Helper()
	done := make(chan struct{})
	go func() { gate.wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("gate was never released")
	}
}

// messageText joins one message's text blocks.
func extMessageText(message llm.Message) string {
	parts := make([]string, 0, len(message.Content))
	for _, block := range message.Content {
		if block.Type == llm.BlockText {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// TestExternalStartupCancellationStaysAttachedUntilUnpublishedCleanup
// translates "external subagent activations > keeps startup cancellation
// attached until unpublished resources finish cleanup": the caller abort
// reaches the provider signal during startup, the start does not return until
// the unpublished cleanup finishes, and nothing is cataloged or delivered.
func TestExternalStartupCancellationStaysAttachedUntilUnpublishedCleanup(t *testing.T) {
	h := newExtHarness(t)
	entered := make(chan context.Context, 1)
	cancelled := newExtGate()
	cleanup := newExtGate()
	h.register(t, &scriptedExternalProvider{name: "external", start: func(request subagent.ResolvedStartRequest) (*subagent.Run, error) {
		entered <- request.Signal
		<-request.Signal.Done()
		cancelled.open()
		cleanup.wait()
		return nil, context.Cause(request.Signal)
	}})
	controller, cancel := context.WithCancelCause(context.Background())
	t.Cleanup(func() { cancel(nil) })
	type outcome struct {
		activation *subagent.Activation
		err        error
	}
	started := make(chan outcome, 1)
	go func() {
		spec := subagent.ActivationSpec{
			Provider: "external", Label: "External work", Prompt: []llm.ContentBlock{llm.TextBlock("Work independently")},
			Parent: h.parent, Signal: controller, Delivery: subagent.DeliveryCaller,
		}
		activation, err := h.runtime.StartActivation(spec)
		started <- outcome{activation, err}
	}()
	providerSignal := <-entered
	var settled atomic.Bool
	var outcomeDone = make(chan struct{})
	go func() {
		// Watch settlement without consuming the outcome channel.
		for {
			select {
			case <-outcomeDone:
				return
			default:
			}
			if len(started) > 0 {
				settled.Store(true)
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
	cause := errors.New("cancel startup")
	cancel(cause)
	waitOpen(t, cancelled)
	if providerSignal.Err() == nil {
		t.Fatal("the caller abort must reach the provider signal during startup")
	}
	if settled.Load() {
		t.Fatal("startup returned before the unpublished resources finished cleanup")
	}
	if entries := h.records(t, h.parent); len(entries) != 0 {
		t.Fatalf("unpublished start must not be cataloged: %+v", entries)
	}
	cleanup.open()
	select {
	case result := <-started:
		close(outcomeDone)
		if result.err == nil || !strings.Contains(result.err.Error(), "cancel startup") {
			t.Fatalf("start = %+v, %v", result.activation, result.err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("startup never settled")
	}
	if notices := h.parent.nextTurnMessages(); len(notices) != 0 {
		t.Fatalf("unpublished start must not notify the parent: %+v", notices)
	}
}

// TestExternalPublicationRechecksAuthorityAfterAStartListener translates
// "external subagent activations > rechecks publication authority after a
// start listener triggers {drain | parent-detach | parent-replace}": the start
// edge fires before catalog publication, and a listener that closes admission
// or replaces the parent makes the publication step reject — the backend is
// disposed once and nothing is cataloged or delivered.
func TestExternalPublicationRechecksAuthorityAfterAStartListener(t *testing.T) {
	for _, change := range []string{"drain", "parent-detach", "parent-replace"} {
		t.Run(change, func(t *testing.T) {
			h := newExtHarness(t)
			backend := newExtExecution()
			backend.cleanup.open()
			h.register(t, &scriptedExternalProvider{name: "external", start: func(request subagent.ResolvedStartRequest) (*subagent.Run, error) {
				go func() {
					<-request.Signal.Done()
					backend.result.Resolve(subagent.Result{StopReason: subagent.StopAborted})
				}()
				return backend.run("external-task"), nil
			}})
			parent, detach := h.newParent(t, "publication-parent")
			var drainDone chan error
			var replacementDetach func()
			var once sync.Once
			_, err := h.root.On(subagent.EventStart, func([]cordis.Value) cordis.EventResult {
				once.Do(func() {
					switch change {
					case "drain":
						// DSH's drain() closes admission synchronously and
						// awaits elsewhere; keep both halves in that order.
						finish, drainErr := subagent.BeginDrainForTest(h.runtime)
						if drainErr != nil {
							t.Errorf("begin drain: %v", drainErr)
							return
						}
						drainDone = make(chan error, 1)
						go func() { drainDone <- finish() }()
					case "parent-detach":
						detach()
					case "parent-replace":
						detach()
						_, replacementDetach = h.replacementParent(t, parent)
					}
				})
				return cordis.Continue()
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if replacementDetach != nil {
					replacementDetach()
				}
			})
			_, startErr := h.start(t, parent, subagent.DeliveryParent, "")
			wantCode := subagent.CodeDraining
			if change != "drain" {
				wantCode = "UNAUTHORIZED"
			}
			if startErr == nil || !isErrorCode(startErr, wantCode) {
				t.Fatalf("%s: start = %v, want %s", change, startErr, wantCode)
			}
			if drainDone != nil {
				select {
				case err := <-drainDone:
					if err != nil {
						t.Fatalf("drain: %v", err)
					}
				case <-time.After(20 * time.Second):
					t.Fatal("drain never finished")
				}
			}
			if backend.disposed.Load() != 1 {
				t.Fatalf("backend disposals = %d", backend.disposed.Load())
			}
			if entries := h.records(t, parent); len(entries) != 0 {
				t.Fatalf("an unpublished start must not be cataloged: %+v", entries)
			}
			if notices := parent.nextTurnMessages(); len(notices) != 0 {
				t.Fatalf("an unpublished start must not notify the parent: %+v", notices)
			}
		})
	}
}

// TestExternalAcceptedWorkDetachesFromCallerCancellation translates "external
// subagent activations > detaches accepted work from caller cancellation and
// waits for cleanup before delivering its result": after acceptance the
// caller signal no longer reaches the provider, both the result wait and the
// parent wait stay pending until the backend cleanup completes, and the
// receipt disposal joins that cleanup exactly once.
func TestExternalAcceptedWorkDetachesFromCallerCancellation(t *testing.T) {
	h := newExtHarness(t)
	backend := newExtExecution()
	var providerSignal context.Context
	h.register(t, &scriptedExternalProvider{name: "external", start: func(request subagent.ResolvedStartRequest) (*subagent.Run, error) {
		providerSignal = request.Signal
		return backend.run("detached-work"), nil
	}})
	controller, cancel := context.WithCancelCause(context.Background())
	t.Cleanup(func() { cancel(nil) })
	activation, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "external", Label: "External work", Prompt: []llm.ContentBlock{llm.TextBlock("Work independently")},
		Parent: h.parent, Signal: controller, Delivery: subagent.DeliveryCaller,
	})
	if err != nil {
		t.Fatal(err)
	}
	cancel(errors.New("caller stopped waiting"))
	if providerSignal == nil || providerSignal.Err() != nil {
		t.Fatal("the caller abort must not reach accepted work")
	}
	if backend.disposed.Load() != 0 {
		t.Fatalf("accepted work was disposed by caller cancellation (%d)", backend.disposed.Load())
	}
	if _, live := h.sessions.Get(activation.ChildID); live {
		t.Fatal("an external child owns no local Session")
	}
	backend.result.Resolve(subagent.Result{
		Output: []llm.ContentBlock{llm.TextBlock("Reviewed three files.")},
		Structured: map[string]any{
			"files": float64(3),
		}, HasStructured: true, StopReason: subagent.StopCompleted,
	})
	select {
	case <-backend.cleaned:
	case <-time.After(20 * time.Second):
		t.Fatal("natural settlement never began backend cleanup")
	}
	var resultSettled atomic.Bool
	go func() { _, _ = activation.Result.Wait(context.Background()); resultSettled.Store(true) }()
	waiting := make(chan bool, 1)
	go func() { value, _ := h.runtime.WaitForTreeWork(h.parent); waiting <- value }()
	disposal := make(chan error, 1)
	go func() { disposal <- activation.Dispose() }()
	go func() { _ = activation.Dispose() }()
	time.Sleep(20 * time.Millisecond)
	if resultSettled.Load() || len(waiting) > 0 {
		t.Fatal("the result and the parent wait must stay pending until cleanup")
	}
	if backend.disposed.Load() != 1 {
		t.Fatalf("backend disposals = %d", backend.disposed.Load())
	}
	backend.cleanup.open()
	select {
	case err := <-disposal:
		if err != nil {
			t.Fatalf("dispose: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("disposal never finished")
	}
	result, err := activation.Result.Wait(waitContext(t, 20*time.Second))
	if err != nil {
		t.Fatalf("result: %v", err)
	}
	if result.StopReason != subagent.StopCompleted || len(result.Output) != 1 || result.Output[0].Text != "Reviewed three files." {
		t.Fatalf("result = %+v", result)
	}
	if value := <-waiting; !value {
		t.Fatal("the parent wait must observe the work")
	}
	if err := activation.Dispose(); err != nil {
		t.Fatalf("second dispose: %v", err)
	}
	if backend.disposed.Load() != 1 {
		t.Fatalf("backend disposals = %d", backend.disposed.Load())
	}
	if entries := h.records(t, h.parent); len(entries) != 0 {
		t.Fatalf("a caller-delivered run must not be cataloged: %+v", entries)
	}
	if notices := h.parent.nextTurnMessages(); len(notices) != 0 {
		t.Fatalf("a caller-delivered run must not notify the parent: %+v", notices)
	}
}

// TestExternalFailedExecutionRejectsOnlyAfterCleanup translates "external
// subagent activations > rejects a failed execution only after cleanup and
// lets parent waiting finish".
func TestExternalFailedExecutionRejectsOnlyAfterCleanup(t *testing.T) {
	h := newExtHarness(t)
	backend := newExtExecution()
	h.register(t, &scriptedExternalProvider{name: "external", start: func(subagent.ResolvedStartRequest) (*subagent.Run, error) {
		return backend.run("failed-work"), nil
	}})
	activation, err := h.start(t, h.parent, subagent.DeliveryCaller, "")
	if err != nil {
		t.Fatal(err)
	}
	failure := errors.New("backend execution failed")
	var observed atomic.Bool
	go func() { _, _ = activation.Result.Wait(context.Background()); observed.Store(true) }()
	waiting := make(chan bool, 1)
	go func() { value, _ := h.runtime.WaitForTreeWork(h.parent); waiting <- value }()
	backend.result.Reject(failure)
	select {
	case <-backend.cleaned:
	case <-time.After(20 * time.Second):
		t.Fatal("the failed settlement never began backend cleanup")
	}
	disposal := make(chan error, 1)
	go func() { _ = activation.Dispose(); disposal <- nil }()
	time.Sleep(20 * time.Millisecond)
	if observed.Load() {
		t.Fatal("a failed execution must not reject before cleanup")
	}
	if len(waiting) > 0 {
		t.Fatal("parent waiting must not finish before cleanup")
	}
	backend.cleanup.open()
	<-disposal
	if _, err := activation.Result.Wait(waitContext(t, 20*time.Second)); !errors.Is(err, failure) {
		t.Fatalf("result error = %v", err)
	}
	if value := <-waiting; !value {
		t.Fatal("the parent wait must observe the work")
	}
	second, err := h.runtime.WaitForTreeWork(h.parent)
	if err != nil {
		t.Fatal(err)
	}
	if second {
		t.Fatal("the settled tree has no work left")
	}
}

// TestExternalCancelsTheBackendOnceWhenRepeatedlyDisposed translates "external
// subagent activations > cancels the external process once when the receipt is
// repeatedly disposed".
func TestExternalCancelsTheBackendOnceWhenRepeatedlyDisposed(t *testing.T) {
	h := newExtHarness(t)
	backend := newExtExecution()
	var cancelled atomic.Int32
	cancelSeen := make(chan struct{}, 4)
	h.register(t, &scriptedExternalProvider{name: "external", start: func(request subagent.ResolvedStartRequest) (*subagent.Run, error) {
		context.AfterFunc(request.Signal, func() {
			cancelled.Add(1)
			backend.result.Resolve(subagent.Result{StopReason: subagent.StopAborted})
			cancelSeen <- struct{}{}
		})
		return backend.run("repeated-disposal"), nil
	}})
	activation, err := h.start(t, h.parent, subagent.DeliveryCaller, "")
	if err != nil {
		t.Fatal(err)
	}
	disposal := make(chan error, 1)
	go func() { disposal <- activation.Dispose() }()
	go func() { _ = activation.Dispose() }()
	select {
	case <-backend.cleaned:
	case <-time.After(20 * time.Second):
		t.Fatal("disposal never reached the backend")
	}
	// context.AfterFunc runs its callback on its own goroutine; the DSH
	// listener is synchronous, so join it before counting.
	select {
	case <-cancelSeen:
	case <-time.After(20 * time.Second):
		t.Fatal("the provider never observed cancellation")
	}
	if cancelled.Load() != 1 {
		t.Fatalf("provider cancellations = %d", cancelled.Load())
	}
	if backend.disposed.Load() != 1 {
		t.Fatalf("backend disposals = %d", backend.disposed.Load())
	}
	backend.cleanup.open()
	select {
	case err := <-disposal:
		if err != nil {
			t.Fatalf("dispose: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("disposal never finished")
	}
	result, err := activation.Result.Wait(waitContext(t, 20*time.Second))
	if err != nil || result.StopReason != subagent.StopAborted || len(result.Output) != 0 {
		t.Fatalf("result = %+v, %v", result, err)
	}
	if err := activation.Dispose(); err != nil {
		t.Fatalf("second dispose: %v", err)
	}
	if cancelled.Load() != 1 {
		t.Fatalf("provider cancellations after a second dispose = %d", cancelled.Load())
	}
}

// TestExternalBackendThatSettlesOnlyWhenDisposalBegins translates "external
// subagent activations > can cancel a backend whose result settles only when
// disposal begins".
func TestExternalBackendThatSettlesOnlyWhenDisposalBegins(t *testing.T) {
	h := newExtHarness(t)
	result := subagent.NewResultFuture()
	var disposed atomic.Int32
	h.register(t, &scriptedExternalProvider{name: "external", start: func(subagent.ResolvedStartRequest) (*subagent.Run, error) {
		return &subagent.Run{
			ID:     "dispose-settled",
			Result: result,
			Dispose: func() error {
				disposed.Add(1)
				result.Resolve(subagent.Result{StopReason: subagent.StopAborted})
				return nil
			},
		}, nil
	}})
	activation, err := h.start(t, h.parent, subagent.DeliveryCaller, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := activation.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	settled, err := activation.Result.Wait(waitContext(t, 20*time.Second))
	if err != nil || settled.StopReason != subagent.StopAborted || len(settled.Output) != 0 {
		t.Fatalf("result = %+v, %v", settled, err)
	}
	if disposed.Load() != 1 {
		t.Fatalf("backend disposals = %d", disposed.Load())
	}
}

// TestExternalInterruptJoinsCleanupUnderUserOrAncestorAuthority translates
// "external subagent activations > interrupts an external run with {user |
// ancestor} authority and joins cleanup": the provider signal carries the
// authority reason once, the result stays pending until cleanup, and an
// ancestor interrupt with a failing cleanup rejects while the result still
// settles aborted.
func TestExternalInterruptJoinsCleanupUnderUserOrAncestorAuthority(t *testing.T) {
	for _, kind := range []string{"user", "ancestor"} {
		t.Run(kind, func(t *testing.T) {
			h := newExtHarness(t)
			backend := newExtExecution()
			t.Cleanup(backend.cleanup.open)
			var cause string
			causeSeen := make(chan struct{}, 1)
			h.register(t, &scriptedExternalProvider{name: "external", start: func(request subagent.ResolvedStartRequest) (*subagent.Run, error) {
				if request.Signal != nil {
					context.AfterFunc(request.Signal, func() {
						if c := context.Cause(request.Signal); c != nil {
							cause = c.Error()
						}
						select {
						case causeSeen <- struct{}{}:
						default:
						}
					})
				}
				return &subagent.Run{
					ID:     "interrupt-work",
					Result: backend.result,
					Dispose: func() error {
						backend.result.Resolve(subagent.Result{StopReason: subagent.StopAborted})
						return backend.dispose()
					},
				}, nil
			}})
			activation, err := h.start(t, h.parent, subagent.DeliveryCaller, "")
			if err != nil {
				t.Fatal(err)
			}
			authority := subagent.UserInterruptAuthority()
			if kind == "ancestor" {
				authority = subagent.AncestorInterruptAuthority(h.parent)
			}
			if err := h.runtime.Interrupt(activation.ChildID, authority); err != nil {
				t.Fatal(err)
			}
			if err := h.runtime.Interrupt(activation.ChildID, authority); err != nil {
				t.Fatal(err)
			}
			select {
			case <-backend.cleaned:
			case <-time.After(20 * time.Second):
				t.Fatal("interrupt never reached the backend disposal")
			}
			// The DSH signal listener runs synchronously inside abort(); the Go
			// AfterFunc callback runs on its own goroutine, so join it first.
			select {
			case <-causeSeen:
			case <-time.After(20 * time.Second):
				t.Fatal("the provider never observed the interrupt reason")
			}
			wantKind := "user"
			if kind == "ancestor" {
				wantKind = "parent"
			}
			if cause != "aborted ("+wantKind+")" {
				t.Fatalf("provider signal reason = %q", cause)
			}
			if backend.disposed.Load() != 1 {
				t.Fatalf("backend disposals = %d", backend.disposed.Load())
			}
			var observed atomic.Bool
			go func() { _, _ = activation.Result.Wait(context.Background()); observed.Store(true) }()
			disposal := make(chan error, 1)
			go func() { disposal <- activation.Dispose() }()
			time.Sleep(20 * time.Millisecond)
			if observed.Load() {
				t.Fatal("the result must stay pending while cleanup is open")
			}
			if kind == "ancestor" {
				backend.cleanupErr = errors.New("interrupt cleanup failed")
				backend.cleanup.open()
				select {
				case err := <-disposal:
					if err == nil || !strings.Contains(err.Error(), "interrupt cleanup failed") {
						t.Fatalf("dispose = %v", err)
					}
				case <-time.After(20 * time.Second):
					t.Fatal("disposal never finished")
				}
				if !waitFor(t, 20*time.Second, func() bool { return loggedMessage(h.root, "activation teardown failed") }) {
					t.Fatal("an interrupt cleanup failure must be reported in the log")
				}
			} else {
				backend.cleanup.open()
				select {
				case err := <-disposal:
					if err != nil {
						t.Fatalf("dispose: %v", err)
					}
				case <-time.After(20 * time.Second):
					t.Fatal("disposal never finished")
				}
			}
			result, err := activation.Result.Wait(waitContext(t, 20*time.Second))
			if err != nil || result.StopReason != subagent.StopAborted {
				t.Fatalf("result = %+v, %v", result, err)
			}
			if backend.disposed.Load() != 1 {
				t.Fatalf("backend disposals = %d", backend.disposed.Load())
			}
			if notices := h.parent.nextTurnMessages(); len(notices) != 0 {
				t.Fatalf("a caller-delivered run must not notify the parent: %+v", notices)
			}
		})
	}
}

// TestExternalReleasesTheHandleWhenCallerCancellationPreventsPublication
// translates "external subagent activations > releases an external handle when
// caller cancellation prevents publication".
func TestExternalReleasesTheHandleWhenCallerCancellationPreventsPublication(t *testing.T) {
	h := newExtHarness(t)
	backend := newExtExecution()
	cause := errors.New("startup cancelled")
	controller, cancel := context.WithCancelCause(context.Background())
	h.register(t, &scriptedExternalProvider{name: "external", start: func(subagent.ResolvedStartRequest) (*subagent.Run, error) {
		cancel(cause)
		backend.result.Resolve(subagent.Result{StopReason: subagent.StopCompleted})
		return backend.run("cancelled-start"), nil
	}})
	started := make(chan error, 1)
	go func() {
		_, err := h.runtime.StartActivation(subagent.ActivationSpec{
			Provider: "external", Label: "External work", Prompt: []llm.ContentBlock{llm.TextBlock("Work independently")},
			Parent: h.parent, Signal: controller, Delivery: subagent.DeliveryParent,
		})
		started <- err
	}()
	select {
	case <-backend.cleaned:
	case <-time.After(20 * time.Second):
		t.Fatal("the cancelled startup never released its handle")
	}
	if backend.disposed.Load() != 1 {
		t.Fatalf("backend disposals = %d", backend.disposed.Load())
	}
	if entries := h.records(t, h.parent); len(entries) != 0 {
		t.Fatalf("a cancelled startup must not be cataloged: %+v", entries)
	}
	if notices := h.parent.nextTurnMessages(); len(notices) != 0 {
		t.Fatalf("a cancelled startup must not notify the parent: %+v", notices)
	}
	backend.cleanup.open()
	select {
	case err := <-started:
		if !isErrorCode(err, subagent.CodeCancelled) {
			t.Fatalf("start = %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("startup never settled")
	}
	waiting, err := h.runtime.WaitForTreeWork(h.parent)
	if err != nil || waiting {
		t.Fatalf("wait = %v, %v", waiting, err)
	}
}

// TestExternalDeliversTheFullFailedResult translates "external subagent
// activations > delivers the full failed result with {parent | caller}
// delivery".
func TestExternalDeliversTheFullFailedResult(t *testing.T) {
	for _, delivery := range []string{subagent.DeliveryParent, subagent.DeliveryCaller} {
		t.Run(delivery, func(t *testing.T) {
			h := newExtHarness(t)
			backend := newExtExecution()
			backend.cleanup.open()
			h.register(t, &scriptedExternalProvider{name: "external", start: func(subagent.ResolvedStartRequest) (*subagent.Run, error) {
				return backend.run("failed-delivery"), nil
			}})
			activation, err := h.start(t, h.parent, delivery, "")
			if err != nil {
				t.Fatal(err)
			}
			failed := subagent.Result{
				Output: []llm.ContentBlock{llm.TextBlock("Reviewed three files.")},
				Structured: map[string]any{
					"files": float64(3),
				}, HasStructured: true,
				StopReason: subagent.StopError, Diagnostic: "External transport failed.",
			}
			backend.result.Resolve(failed)
			result, err := activation.Result.Wait(waitContext(t, 20*time.Second))
			if err != nil || result.StopReason != subagent.StopError || result.Diagnostic != failed.Diagnostic {
				t.Fatalf("result = %+v, %v", result, err)
			}
			if err := activation.Dispose(); err != nil {
				t.Fatalf("dispose: %v", err)
			}
			entries := h.records(t, h.parent)
			if delivery == subagent.DeliveryParent {
				if len(entries) != 1 || entries[0].ID != activation.ChildID || entries[0].Mode != subagent.CatalogExternal {
					t.Fatalf("catalog = %+v", entries)
				}
			} else if len(entries) != 0 {
				t.Fatalf("a caller-delivered run must not be cataloged: %+v", entries)
			}
			notices := h.parent.nextTurnMessages()
			if delivery == subagent.DeliveryCaller {
				if len(notices) != 0 {
					t.Fatalf("caller delivery must not notify the parent: %+v", notices)
				}
				return
			}
			if len(notices) != 1 {
				t.Fatalf("settlement notices = %d", len(notices))
			}
			notice := notices[0]
			if notice.Source.Kind != subagent.SourceSubagentSettled ||
				!strings.Contains(string(notice.Source.Raw), "\"senderSessionId\":\""+string(activation.ChildID)+"\"") ||
				!strings.Contains(string(notice.Source.Raw), "\"stopReason\":\"error\"") {
				t.Fatalf("notice source = %s", notice.Source.Raw)
			}
			text := extMessageText(notice)
			if !strings.Contains(text, "Reviewed three files.") ||
				!strings.Contains(text, "Structured result: {\"files\":3}") ||
				!strings.Contains(text, "External transport failed.") ||
				strings.Contains(text, "follow-up") {
				t.Fatalf("notice = %q", text)
			}
		})
	}
}

// TestExternalPreservesTheCompletedResultWhenCleanupFails translates "external
// subagent activations > preserves the completed result for {parent | caller}
// delivery when cleanup fails": the result stays completed, the end edge
// reports error, the disposal rejects with the safe outer message only, and a
// parent notice still carries the completed closing text.
func TestExternalPreservesTheCompletedResultWhenCleanupFails(t *testing.T) {
	for _, delivery := range []string{subagent.DeliveryParent, subagent.DeliveryCaller} {
		t.Run(delivery, func(t *testing.T) {
			h := newExtHarness(t)
			backend := newExtExecution()
			h.register(t, &scriptedExternalProvider{name: "external", start: func(subagent.ResolvedStartRequest) (*subagent.Run, error) {
				return backend.run("cleanup-failure"), nil
			}})
			var ends []subagent.RunEndInfo
			var endsMu sync.Mutex
			if _, err := scope.On(h.root, subagent.EventEnd, func(args []cordis.Value) cordis.EventResult {
				if len(args) > 0 {
					if info, ok := args[0].(subagent.RunEndInfo); ok {
						endsMu.Lock()
						ends = append(ends, info)
						endsMu.Unlock()
					}
				}
				return cordis.Continue()
			}); err != nil {
				t.Fatal(err)
			}
			activation, err := h.start(t, h.parent, delivery, "")
			if err != nil {
				t.Fatal(err)
			}
			completed := subagent.Result{
				Output: []llm.ContentBlock{llm.TextBlock("Reviewed three files.")},
				Structured: map[string]any{
					"files": float64(3),
				}, HasStructured: true, StopReason: subagent.StopCompleted,
			}
			backend.result.Resolve(completed)
			select {
			case <-backend.cleaned:
			case <-time.After(20 * time.Second):
				t.Fatal("settlement never began cleanup")
			}
			disposal := make(chan error, 1)
			go func() { disposal <- activation.Dispose() }()
			backend.cleanupErr = errors.New("safe cleanup failure")
			backend.cleanup.open()
			var disposeErr error
			select {
			case disposeErr = <-disposal:
			case <-time.After(20 * time.Second):
				t.Fatal("disposal never finished")
			}
			if disposeErr == nil || !strings.Contains(disposeErr.Error(), "safe cleanup failure") {
				t.Fatalf("dispose = %v", disposeErr)
			}
			if strings.Contains(disposeErr.Error(), "SECRET_TOKEN") || strings.Contains(disposeErr.Error(), "/private/path") {
				t.Fatalf("dispose leaked provider detail: %v", disposeErr)
			}
			result, err := activation.Result.Wait(waitContext(t, 20*time.Second))
			if err != nil || result.StopReason != subagent.StopCompleted {
				t.Fatalf("result = %+v, %v", result, err)
			}
			if err := activation.Dispose(); err == nil {
				t.Fatal("a repeated disposal must repeat the failure")
			}
			entries := h.records(t, h.parent)
			if delivery == subagent.DeliveryParent {
				if len(entries) != 1 || entries[0].ID != activation.ChildID || entries[0].Mode != subagent.CatalogExternal {
					t.Fatalf("catalog = %+v", entries)
				}
			} else if len(entries) != 0 {
				t.Fatalf("a caller-delivered run must not be cataloged: %+v", entries)
			}
			endsMu.Lock()
			collected := append([]subagent.RunEndInfo(nil), ends...)
			endsMu.Unlock()
			if len(collected) != 1 || collected[0].StopReason != subagent.StopError {
				t.Fatalf("end edges = %+v", collected)
			}
			notices := h.parent.nextTurnMessages()
			if delivery == subagent.DeliveryCaller {
				if len(notices) != 0 {
					t.Fatalf("caller delivery must not notify the parent: %+v", notices)
				}
				return
			}
			if len(notices) != 1 {
				t.Fatalf("settlement notices = %d", len(notices))
			}
			text := extMessageText(notices[0])
			if !strings.Contains(text, "finished") || !strings.Contains(text, "Reviewed three files.") ||
				!strings.Contains(text, "Structured result: {\"files\":3}") ||
				strings.Contains(text, "failed before it finished") {
				t.Fatalf("notice = %q", text)
			}
		})
	}
}

// TestExternalMembershipIsRecordedAtCreationWithoutSettlementUpdates
// translates the top-level "records external membership at creation without
// publishing settlement updates": one catalog change at creation, no local
// Session, and settlement leaves the (bounded) snapshot untouched.
func TestExternalMembershipIsRecordedAtCreationWithoutSettlementUpdates(t *testing.T) {
	h := newExtHarness(t)
	backend := newExtExecution()
	h.register(t, &scriptedExternalProvider{name: "external", start: func(subagent.ResolvedStartRequest) (*subagent.Run, error) {
		return backend.run("membership"), nil
	}})
	var snapshots []any
	var snapshotsMu sync.Mutex
	if _, err := h.projections.Snapshot(h.parent.session, nil); err != nil {
		t.Fatal(err)
	}
	unsubscribe, err := h.projections.OnChanged(h.root, func(_ *session.Session, key sp.ProjectionKey, _ any, _ session.SessionSeq) {
		if key != subagent.CatalogProjectionKey {
			return
		}
		snapshotsMu.Lock()
		snapshots = append(snapshots, h.records(t, h.parent))
		snapshotsMu.Unlock()
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(unsubscribe)
	activation, err := h.start(t, h.parent, subagent.DeliveryParent, "")
	if err != nil {
		t.Fatal(err)
	}
	rows, err := subagent.ListDescendants(h.root, h.parent.id, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ID != activation.ChildID || rows[0].Mode != subagent.CatalogExternal || rows[0].Label != "External work" {
		t.Fatalf("descendants = %+v", rows)
	}
	if _, live := h.sessions.Get(activation.ChildID); live {
		t.Fatal("an external child owns no local Session")
	}
	result := subagent.Result{Output: []llm.ContentBlock{llm.TextBlock(strings.Repeat("x", 100_000))}, StopReason: subagent.StopCompleted}
	backend.result.Resolve(result)
	backend.cleanup.open()
	settled, err := activation.Result.Wait(waitContext(t, 20*time.Second))
	if err != nil || settled.StopReason != subagent.StopCompleted {
		t.Fatalf("result = %+v, %v", settled, err)
	}
	if err := activation.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	rows, err = subagent.ListDescendants(h.root, h.parent.id, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ID != activation.ChildID || rows[0].Mode != subagent.CatalogExternal {
		t.Fatalf("descendants after settlement = %+v", rows)
	}
	snapshotsMu.Lock()
	count := len(snapshots)
	var encoded []byte
	if count > 0 {
		encoded, _ = json.Marshal(snapshots[0])
	}
	snapshotsMu.Unlock()
	if count != 1 {
		t.Fatalf("catalog changes = %d", count)
	}
	if len(encoded) >= 1000 {
		t.Fatalf("a settlement must not enlarge the catalog snapshot (%d bytes)", len(encoded))
	}
}

// TestExternalRefusesAReservedSessionIDBeforeDispatch translates "refuses a
// reserved Session id for an external provider before dispatch".
func TestExternalRefusesAReservedSessionIDBeforeDispatch(t *testing.T) {
	h := newExtHarness(t)
	var starts atomic.Int32
	h.register(t, &scriptedExternalProvider{name: "external", start: func(subagent.ResolvedStartRequest) (*subagent.Run, error) {
		starts.Add(1)
		return newExtExecution().run("reserved"), nil
	}})
	_, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "external", ChildID: "reserved", Label: "External",
		Prompt: nil, Parent: h.parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if !isErrorCode(err, subagent.CodeUnsupportedCapability) {
		t.Fatalf("start = %v", err)
	}
	if starts.Load() != 0 {
		t.Fatal("a reserved id must be refused before dispatch")
	}
}

// TestExternalReportsStopWithoutOfferingAnotherTurn translates "reports
// external {completed | aborted} without offering another turn".
func TestExternalReportsStopWithoutOfferingAnotherTurn(t *testing.T) {
	for _, stop := range []subagent.StopReason{subagent.StopCompleted, subagent.StopAborted} {
		t.Run(string(stop), func(t *testing.T) {
			h := newExtHarness(t)
			backend := newExtExecution()
			h.register(t, &scriptedExternalProvider{name: "external", start: func(subagent.ResolvedStartRequest) (*subagent.Run, error) {
				return backend.run("stop-report"), nil
			}})
			activation, err := h.start(t, h.parent, subagent.DeliveryParent, "")
			if err != nil {
				t.Fatal(err)
			}
			backend.result.Resolve(subagent.Result{StopReason: stop})
			backend.cleanup.open()
			if err := activation.Dispose(); err != nil {
				t.Fatalf("dispose: %v", err)
			}
			notices := h.parent.nextTurnMessages()
			if len(notices) != 1 {
				t.Fatalf("settlement notices = %d", len(notices))
			}
			text := extMessageText(notices[0])
			want := "cannot receive follow-up messages"
			if stop == subagent.StopAborted {
				want = "was stopped before it finished"
			}
			if !strings.Contains(text, want) || strings.Contains(text, "send it more") {
				t.Fatalf("notice = %q", text)
			}
		})
	}
}

// TestExternalRecordsAParentDeliveredRunUnderItsRequestedName translates
// "records a parent-delivered external run under its requested name".
func TestExternalRecordsAParentDeliveredRunUnderItsRequestedName(t *testing.T) {
	h := newExtHarness(t)
	backend := newExtExecution()
	h.register(t, &scriptedExternalProvider{name: "external", start: func(subagent.ResolvedStartRequest) (*subagent.Run, error) {
		return backend.run("named-auditor"), nil
	}})
	activation, err := h.start(t, h.parent, subagent.DeliveryParent, "auditor")
	if err != nil {
		t.Fatal(err)
	}
	if activation.Name != "auditor" {
		t.Fatalf("name = %q", activation.Name)
	}
	entries := h.records(t, h.parent)
	if len(entries) != 1 || entries[0].ID != activation.ChildID || entries[0].Mode != subagent.CatalogExternal || entries[0].Name != "auditor" {
		t.Fatalf("catalog = %+v", entries)
	}
	backend.result.Resolve(subagent.Result{StopReason: subagent.StopCompleted})
	backend.cleanup.open()
	if err := activation.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
}

// TestExternalNamedRunResolvesButNotAPathBelowIt translates "resolves a named
// external run but not a path below it".
func TestExternalNamedRunResolvesButNotAPathBelowIt(t *testing.T) {
	h := newExtHarness(t)
	backend := newExtExecution()
	h.register(t, &scriptedExternalProvider{name: "external", start: func(subagent.ResolvedStartRequest) (*subagent.Run, error) {
		return backend.run("named-path"), nil
	}})
	activation, err := h.start(t, h.parent, subagent.DeliveryParent, "auditor")
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := h.runtime.ResolveName(h.parent, "auditor", context.Background())
	if err != nil || resolved != activation.ChildID {
		t.Fatalf("resolve = %q, %v", resolved, err)
	}
	// The external run owns no local Session, so a further segment cannot name
	// a descendant.
	if _, err := h.runtime.ResolveName(h.parent, "auditor/deeper", context.Background()); !isErrorCode(err, subagent.CodeAgentNameNotFound) {
		t.Fatalf("nested resolve = %v", err)
	}
	backend.result.Resolve(subagent.Result{StopReason: subagent.StopCompleted})
	backend.cleanup.open()
	if err := activation.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
}

// TestExternalCallerDeliveredRunRejectsANameAndNeverEntersTheCatalog translates
// "rejects a name for a caller-delivered external run that never enters the
// catalog".
func TestExternalCallerDeliveredRunRejectsANameAndNeverEntersTheCatalog(t *testing.T) {
	h := newExtHarness(t)
	var starts atomic.Int32
	backend := newExtExecution()
	h.register(t, &scriptedExternalProvider{name: "external", start: func(subagent.ResolvedStartRequest) (*subagent.Run, error) {
		starts.Add(1)
		return backend.run("caller-unnamed"), nil
	}})
	if _, err := h.start(t, h.parent, subagent.DeliveryCaller, "auditor"); !isErrorCode(err, subagent.CodeUnsupportedCapability) {
		t.Fatalf("named caller delivery = %v", err)
	}
	if starts.Load() != 0 {
		t.Fatal("a named caller-delivered run must be refused before dispatch")
	}
	activation, err := h.start(t, h.parent, subagent.DeliveryCaller, "")
	if err != nil {
		t.Fatal(err)
	}
	if activation.Name != string(activation.ChildID) {
		t.Fatalf("unnamed caller delivery name = %q", activation.Name)
	}
	backend.result.Resolve(subagent.Result{StopReason: subagent.StopCompleted})
	backend.cleanup.open()
	if err := activation.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
}

// The external-lifecycle spec's cases below reuse the same harness; their
// names follow tests/external-lifecycle.spec.ts.

// TestExternalLifecycleObservesAdmittedStartup translates "external activation
// ownership > observes admitted startup and reports no children after the
// execution releases".
func TestExternalLifecycleObservesAdmittedStartup(t *testing.T) {
	h := newExtHarness(t)
	entered := newExtGate()
	published := make(chan *subagent.Run, 1)
	h.register(t, &scriptedExternalProvider{name: "external", start: func(subagent.ResolvedStartRequest) (*subagent.Run, error) {
		entered.open()
		run := <-published
		return run, nil
	}})
	if value, err := h.runtime.WaitForTreeWork(h.parent); err != nil || value {
		t.Fatalf("idle wait = %v, %v", value, err)
	}
	activationCh := make(chan *subagent.Activation, 1)
	startErr := make(chan error, 1)
	go func() {
		activation, err := h.start(t, h.parent, subagent.DeliveryCaller, "")
		activationCh <- activation
		startErr <- err
	}()
	waitOpen(t, entered)
	waiting := make(chan bool, 1)
	go func() { value, _ := h.runtime.WaitForTreeWork(h.parent); waiting <- value }()
	time.Sleep(20 * time.Millisecond)
	if len(waiting) > 0 {
		t.Fatal("an admitted startup must keep the parent wait pending")
	}
	future := subagent.NewResultFuture()
	future.Resolve(subagent.Result{StopReason: subagent.StopCompleted})
	published <- &subagent.Run{ID: "admitted-start", Result: future, Dispose: func() error { return nil }}
	activation := <-activationCh
	if err := <-startErr; err != nil {
		t.Fatal(err)
	}
	if value := <-waiting; !value {
		t.Fatal("the parent wait must observe the startup")
	}
	if err := activation.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	if value, err := h.runtime.WaitForTreeWork(h.parent); err != nil || value {
		t.Fatalf("post-dispose wait = %v, %v", value, err)
	}
}

// TestExternalLifecycleDrainsOneParentWithoutCancellingAnother translates
// "external activation ownership > drains one parent's external child without
// cancelling another parent's pending startup".
func TestExternalLifecycleDrainsOneParentWithoutCancellingAnother(t *testing.T) {
	h := newExtHarness(t)
	result := subagent.NewResultFuture()
	startingSibling := newExtGate()
	sibling := make(chan *subagent.Run, 1)
	var starts atomic.Int32
	var siblingSignal context.Context
	h.register(t, &scriptedExternalProvider{name: "external", start: func(request subagent.ResolvedStartRequest) (*subagent.Run, error) {
		if starts.Add(1) == 1 {
			if request.Signal != nil {
				context.AfterFunc(request.Signal, func() {
					result.Resolve(subagent.Result{StopReason: subagent.StopAborted})
				})
			}
			return &subagent.Run{ID: "owned-child", Result: result, Dispose: func() error { return nil }}, nil
		}
		siblingSignal = request.Signal
		startingSibling.open()
		return <-sibling, nil
	}})
	other, _ := h.newParent(t, "other-parent")
	first, err := h.start(t, h.parent, subagent.DeliveryCaller, "")
	if err != nil {
		t.Fatal(err)
	}
	otherCh := make(chan *subagent.Activation, 1)
	otherErr := make(chan error, 1)
	go func() {
		activation, err := h.start(t, other, subagent.DeliveryCaller, "")
		otherCh <- activation
		otherErr <- err
	}()
	waitOpen(t, startingSibling)
	if err := h.runtime.DrainDescendants([]agent.Agent{h.parent}); err != nil {
		t.Fatalf("drain: %v", err)
	}
	settled, err := first.Result.Wait(waitContext(t, 20*time.Second))
	if err != nil || settled.StopReason != subagent.StopAborted {
		t.Fatalf("drained result = %+v, %v", settled, err)
	}
	if siblingSignal == nil || siblingSignal.Err() != nil {
		t.Fatal("another parent's pending startup must not be cancelled")
	}
	future := subagent.NewResultFuture()
	future.Resolve(subagent.Result{StopReason: subagent.StopCompleted})
	sibling <- &subagent.Run{ID: "sibling-child", Result: future, Dispose: func() error { return nil }}
	second := <-otherCh
	if err := <-otherErr; err != nil {
		t.Fatal(err)
	}
	if err := second.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
}

// TestExternalLifecycleCleansAnExecutionWhoseIDCollides translates "external
// activation ownership > cleans an external execution whose id collides with
// a resident Session".
func TestExternalLifecycleCleansAnExecutionWhoseIDCollides(t *testing.T) {
	h := newExtHarness(t)
	var disposed atomic.Int32
	h.register(t, &scriptedExternalProvider{name: "external", start: func(subagent.ResolvedStartRequest) (*subagent.Run, error) {
		future := subagent.NewResultFuture()
		future.Resolve(subagent.Result{StopReason: subagent.StopCompleted})
		return &subagent.Run{ID: "occupied-id", Result: future, Dispose: func() error { disposed.Add(1); return nil }}, nil
	}})
	if _, err := h.sessions.Create(h.root, "occupied-id", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := h.start(t, h.parent, subagent.DeliveryCaller, ""); !isErrorCode(err, subagent.CodeDuplicateChild) {
		t.Fatalf("start = %v", err)
	}
	if disposed.Load() != 1 {
		t.Fatalf("backend disposals = %d", disposed.Load())
	}
	if entries := h.records(t, h.parent); len(entries) != 0 {
		t.Fatalf("catalog = %+v", entries)
	}
}

// TestExternalLifecycleRejectsARepeatedIDAcrossParents translates "external
// activation ownership > rejects a repeated external id across parents without
// disturbing its first execution".
func TestExternalLifecycleRejectsARepeatedIDAcrossParents(t *testing.T) {
	h := newExtHarness(t)
	firstResult := subagent.NewResultFuture()
	var firstDisposed, duplicateDisposed atomic.Int32
	var starts atomic.Int32
	h.register(t, &scriptedExternalProvider{name: "external", start: func(subagent.ResolvedStartRequest) (*subagent.Run, error) {
		if starts.Add(1) == 1 {
			return &subagent.Run{
				ID: "shared-external-id", Result: firstResult,
				Dispose: func() error { firstDisposed.Add(1); return nil },
			}, nil
		}
		future := subagent.NewResultFuture()
		future.Resolve(subagent.Result{StopReason: subagent.StopCompleted})
		return &subagent.Run{
			ID: "shared-external-id", Result: future,
			Dispose: func() error { duplicateDisposed.Add(1); return nil },
		}, nil
	}})
	other, _ := h.newParent(t, "duplicate-other-parent")
	first, err := h.start(t, h.parent, subagent.DeliveryParent, "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		firstResult.Resolve(subagent.Result{StopReason: subagent.StopCompleted})
		_ = first.Dispose()
	}()
	if _, err := h.start(t, other, subagent.DeliveryParent, ""); !isErrorCode(err, subagent.CodeDuplicateChild) {
		t.Fatalf("duplicate start = %v", err)
	}
	if duplicateDisposed.Load() != 1 || firstDisposed.Load() != 0 {
		t.Fatalf("disposals: duplicate=%d first=%d", duplicateDisposed.Load(), firstDisposed.Load())
	}
	if entries := h.records(t, other); len(entries) != 0 {
		t.Fatalf("the rejected duplicate must not be cataloged: %+v", entries)
	}
	entries := h.records(t, h.parent)
	if len(entries) != 1 || entries[0].ID != first.ChildID || entries[0].Mode != subagent.CatalogExternal {
		t.Fatalf("first catalog = %+v", entries)
	}
	if value, err := h.runtime.WaitForTreeWork(other); err != nil || value {
		t.Fatalf("other wait = %v, %v", value, err)
	}
	firstResult.Resolve(subagent.Result{StopReason: subagent.StopCompleted})
	if err := first.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	if firstDisposed.Load() != 1 {
		t.Fatalf("first disposals = %d", firstDisposed.Load())
	}
}

// TestExternalLifecycleRejectsMessagesWithoutAffectingTheResult translates
// "external activation ownership > rejects messages to a resident external
// activation without affecting its result".
func TestExternalLifecycleRejectsMessagesWithoutAffectingTheResult(t *testing.T) {
	h := newExtHarness(t)
	backend := newExtExecution()
	backend.cleanup.open()
	h.register(t, &scriptedExternalProvider{name: "external", start: func(subagent.ResolvedStartRequest) (*subagent.Run, error) {
		return backend.run("no-continuation"), nil
	}})
	activation, err := h.start(t, h.parent, subagent.DeliveryCaller, "")
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.runtime.SendMessage(h.parent, activation.ChildID, []llm.ContentBlock{llm.TextBlock("follow up")},
		subagent.SendMessageOptions{Signal: context.Background()})
	if !isErrorCode(err, subagent.CodeNotContinuable) {
		t.Fatalf("send = %v", err)
	}
	backend.result.Resolve(subagent.Result{StopReason: subagent.StopCompleted})
	if err := activation.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	result, err := activation.Result.Wait(waitContext(t, 20*time.Second))
	if err != nil || result.StopReason != subagent.StopCompleted {
		t.Fatalf("result = %+v, %v", result, err)
	}
}

// TestExternalLifecycleRetainsTheCatalogFailureDuringRollback translates
// "external activation ownership > retains the catalog failure and reports
// cleanup failure during admission rollback": a catalog append failure
// rejects startup with that exact failure, the backend is disposed once, and
// both the rollback failure and the non-Error teardown are logged.
func TestExternalLifecycleRetainsTheCatalogFailureDuringRollback(t *testing.T) {
	h := newExtHarness(t)
	var disposed atomic.Int32
	h.register(t, &scriptedExternalProvider{name: "external", start: func(subagent.ResolvedStartRequest) (*subagent.Run, error) {
		future := subagent.NewResultFuture()
		future.Resolve(subagent.Result{StopReason: subagent.StopCompleted})
		return &subagent.Run{
			ID: "rollback-child", Result: future,
			// DSH rejects this disposal with a non-Error (`null`), which its
			// failure renderer reports as "unknown teardown failure"; Go's
			// error-returning seam cannot express a failure without an error,
			// so the cleanup fails with an Error and the same warning path runs.
			Dispose: func() error { disposed.Add(1); return errors.New("rollback cleanup failed") },
		}, nil
	}})
	failure := errors.New("catalog unavailable")
	// DSH spies `parent.session.append` to throw once; the Go seam for that is
	// the Session's append veto.
	// DSH spies `parent.session.append` once, at the catalog append; the Go
	// veto is event-typed, so only the catalog append is refused (the working
	// directory may append its own root-change event first).
	var vetoes atomic.Int32
	h.parent.session.AddAppendVeto(func(_ *session.Session, event session.SessionEvent) error {
		if event.Type != subagent.EventCatalog {
			return nil
		}
		vetoes.Add(1)
		return failure
	})
	if _, err := h.start(t, h.parent, subagent.DeliveryParent, ""); !errors.Is(err, failure) {
		t.Fatalf("start = %v", err)
	}
	if vetoes.Load() != 1 {
		t.Fatalf("catalog vetoes = %d", vetoes.Load())
	}
	if !waitFor(t, 20*time.Second, func() bool { return disposed.Load() == 1 }) {
		t.Fatalf("backend disposals = %d", disposed.Load())
	}
	if !waitFor(t, 20*time.Second, func() bool { return loggedMessage(h.root, "admission rollback failed:") }) {
		t.Fatal("a rollback failure must be reported in the log")
	}
	if value, err := h.runtime.WaitForTreeWork(h.parent); err != nil || value {
		t.Fatalf("wait = %v, %v", value, err)
	}
}

// TestExternalLifecycleContainsANonErrorCleanupRejection translates "external
// activation ownership > contains a non-Error backend cleanup rejection and
// retains the execution result".
func TestExternalLifecycleContainsANonErrorCleanupRejection(t *testing.T) {
	h := newExtHarness(t)
	backend := newExtExecution()
	h.register(t, &scriptedExternalProvider{name: "external", start: func(subagent.ResolvedStartRequest) (*subagent.Run, error) {
		return backend.run("failed-cleanup"), nil
	}})
	activation, err := h.start(t, h.parent, subagent.DeliveryCaller, "")
	if err != nil {
		t.Fatal(err)
	}
	backend.result.Resolve(subagent.Result{StopReason: subagent.StopCompleted})
	disposal := make(chan error, 1)
	go func() { disposal <- activation.Dispose() }()
	backend.cleanupErr = errors.New("SECRET_TOKEN")
	backend.cleanup.open()
	select {
	case err := <-disposal:
		if err == nil || !strings.Contains(err.Error(), "unknown teardown failure") && !strings.Contains(err.Error(), "SECRET_TOKEN") {
			t.Fatalf("dispose = %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("disposal never finished")
	}
	result, err := activation.Result.Wait(waitContext(t, 20*time.Second))
	if err != nil || result.StopReason != subagent.StopCompleted {
		t.Fatalf("result = %+v, %v", result, err)
	}
}
