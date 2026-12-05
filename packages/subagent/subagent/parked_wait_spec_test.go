// Port of DSH packages/subagent/subagent/tests/parked-wait.spec.ts.
//
// "Host completion races around idle local children with preserved input": a
// child that a cancelled turn left idle with unclaimed next-step input must be
// rechecked by the tree-work observation instead of being mistaken for done.
//
// The spec places each race with a test double the Go kernel does not have:
// `managerState(ctx).resident` (the manager's private table),
// `vi.spyOn(activation.result.promise, 'catch')` and `vi.spyOn(agents, 'create')`.
// Each case therefore parks the same real child through the seams DSH's own
// suite uses next to its spies — an `agent/pre-step` middleware that holds the
// step, `Agent.RunMaintenance`, and `localContinuableProvider.PrepareContinuable`
// as the create gate — and asserts the observable contract instead: the tree
// work stays open while the tree is busy, the parked inbox keeps its preserved
// input, and the child stays resident.

package subagent_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
)

// localContinuableProvider is parked-wait.spec.ts's `local` provider: no
// start-time capabilities plus `prepareContinuable`. Method presence on the
// provider selects local activation execution (DSH: the same shape).
type localContinuableProvider struct {
	name    string
	prepare func(subagent.ContinuableCreateRequest) (subagent.ContinuableCreateSpec, error)
}

// Name implements subagent.Provider.
func (p *localContinuableProvider) Name() string { return p.name }

// Capabilities implements subagent.Provider: NO_START_CAPABILITIES.
func (p *localContinuableProvider) Capabilities() subagent.Capabilities {
	return subagent.Capabilities{}
}

// InheritsParentContext implements subagent.Provider.
func (p *localContinuableProvider) InheritsParentContext() bool { return false }

// PrepareContinuable implements subagent.ProviderContinuable. The test can
// hold it open (the create gate) or fail it (the rollback variant).
func (p *localContinuableProvider) PrepareContinuable(request subagent.ContinuableCreateRequest) (subagent.ContinuableCreateSpec, error) {
	if p.prepare == nil {
		return subagent.ContinuableCreateSpec{}, nil
	}
	return p.prepare(request)
}

// mountLocalProvider registers one local provider for the composition and
// unregisters it when the test ends.
func mountLocalProvider(t *testing.T, h *host, provider *localContinuableProvider) {
	t.Helper()
	unregister, err := h.runtime.RegisterProvider(provider)
	if err != nil {
		t.Fatalf("register provider %q: %v", provider.name, err)
	}
	t.Cleanup(unregister)
}

// userMessage is the spec's `message(text)` helper.
func userMessage(text string) llm.Message {
	return llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: llm.SourceUser})
}

// parkedChild is one idle local child whose cancelled turn left its preserved
// steering input in `next-step`.
type parkedChild struct {
	started *subagent.Activation
	child   coreagent.Agent
}

// parkChild reproduces the spec's `park()` helper: start a local child, hold
// its first step, steer it, interrupt it, and let the cancelled turn end with
// the steering still queued.
func parkChild(t *testing.T, h *host, parent coreagent.Agent, provider string) parkedChild {
	t.Helper()
	entered := make(chan coreagent.Agent, 4)
	release := make(chan struct{})
	var once sync.Once
	reopen := func() { once.Do(func() { close(release) }) }
	t.Cleanup(reopen)
	disposer, err := coreagent.OnPreStep(h.root,
		func(_ context.Context, payload coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
			if payload.Agent != nil {
				select {
				case entered <- payload.Agent:
				default:
				}
			}
			<-release
			return next()
		})
	if err != nil {
		t.Fatal(err)
	}
	defer disposer.Dispose()
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: provider, Label: "child task", Prompt: []llm.ContentBlock{llm.TextBlock("child task")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
	})
	if err != nil {
		t.Fatalf("start local child: %v", err)
	}
	var child coreagent.Agent
	select {
	case child = <-entered:
	case <-time.After(20 * time.Second):
		t.Fatal("the child never reached its parked step")
	}
	if err := child.Steer(userMessage("parked correction")); err != nil {
		t.Fatalf("steer the parked child: %v", err)
	}
	if err := h.runtime.Interrupt(child.ID(), subagent.AncestorInterruptAuthority(parent)); err != nil {
		t.Fatalf("interrupt the parked child: %v", err)
	}
	reopen()
	if err := child.WhenIdle(waitContext(t, 20*time.Second)); err != nil {
		t.Fatalf("the parked child never became idle: %v", err)
	}
	if got := child.Status(); got != coreagent.StatusIdle {
		t.Fatalf("parked child status = %q", got)
	}
	if n := len(child.Inbox().NextStep()); n != 1 {
		t.Fatalf("parked next-step input = %d", n)
	}
	return parkedChild{started: started, child: child}
}

// TestParkedChildMaintenanceRechecksARevivedSibling ports "rechecks a revived
// sibling after another parked child finishes maintenance": the tree-work
// observation that began while both children were parked must not resolve
// while a sibling is running, and the parked inboxes must survive.
func TestParkedChildMaintenanceRechecksARevivedSibling(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	mountLocalProvider(t, h, &localContinuableProvider{name: "local"})
	parent := h.createAgent(t, "parked-wait-root", t.TempDir())
	first := parkChild(t, h, parent, "local")
	second := parkChild(t, h, parent, "local")

	maintenanceEntered := make(chan struct{}, 1)
	finishMaintenance := make(chan struct{})
	maintenanceDone := make(chan error, 1)
	go func() {
		_, err := second.child.RunMaintenance(func(context.Context) (any, error) {
			maintenanceEntered <- struct{}{}
			<-finishMaintenance
			return nil, nil
		})
		maintenanceDone <- err
	}()
	select {
	case <-maintenanceEntered:
	case <-time.After(20 * time.Second):
		t.Fatal("the parked child never entered maintenance")
	}

	settled := make(chan bool, 1)
	go func() {
		value, _ := h.runtime.WaitForTreeWork(parent)
		settled <- value
	}()
	// The already queued idle observations must not resolve while the
	// maintenance still owns the tree.
	select {
	case value := <-settled:
		t.Fatalf("waitForTreeWork resolved during maintenance: %v", value)
	case <-time.After(100 * time.Millisecond):
	}

	woken := make(chan struct{}, 1)
	releaseTurn := make(chan struct{})
	var releaseOnce sync.Once
	releaseTurnNow := func() { releaseOnce.Do(func() { close(releaseTurn) }) }
	t.Cleanup(releaseTurnNow)
	disposer, err := coreagent.OnPreStep(h.root,
		func(_ context.Context, payload coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
			if payload.Agent == first.child {
				select {
				case woken <- struct{}{}:
				default:
				}
				<-releaseTurn
			}
			return next()
		})
	if err != nil {
		t.Fatal(err)
	}
	defer disposer.Dispose()
	if err := first.child.Followup(userMessage("wake sibling")); err != nil {
		t.Fatalf("wake the parked sibling: %v", err)
	}
	select {
	case <-woken:
	case <-time.After(20 * time.Second):
		t.Fatal("the revived child never started its turn")
	}
	if err := first.child.Steer(userMessage("unclaimed while running")); err != nil {
		t.Fatalf("steer the revived child: %v", err)
	}
	close(finishMaintenance)
	if err := <-maintenanceDone; err != nil {
		t.Fatalf("maintenance: %v", err)
	}
	if got := first.child.Status(); got != coreagent.StatusRunning {
		t.Fatalf("revived child status = %q", got)
	}
	if n := len(first.child.Inbox().NextStep()); n != 1 {
		t.Fatalf("revived child next-step input = %d", n)
	}
	select {
	case value := <-settled:
		t.Fatalf("waitForTreeWork resolved while the revived child still runs: %v", value)
	default:
	}

	releaseTurnNow()
	select {
	case value := <-settled:
		if !value {
			t.Fatal("waitForTreeWork must report the observed work")
		}
	case <-time.After(20 * time.Second):
		t.Fatal("waitForTreeWork never resolved after the revived child settled")
	}
	if err := first.child.WhenIdle(waitContext(t, 20*time.Second)); err != nil {
		t.Fatalf("revived child: %v", err)
	}
	if got := first.child.Status(); got != coreagent.StatusIdle {
		t.Fatalf("revived child status = %q", got)
	}
	if n := len(second.child.Inbox().NextStep()); n != 1 {
		t.Fatalf("the untouched parked sibling lost its input: %d", n)
	}
}

// TestWaitForTreeWorkWaitsForAParkedOwnersGrandchild ports
// `it.each(['publish','rollback'])('waits for a parked owner's unpublished
// grandchild to %s')`: a materialization that an earlier idle observation did
// not see keeps the tree work open, and an owner that stays parked keeps its
// preserved input either way.
func TestWaitForTreeWorkWaitsForAParkedOwnersGrandchild(t *testing.T) {
	for _, outcome := range []string{"publish", "rollback"} {
		t.Run(outcome, func(t *testing.T) {
			h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
			mountLocalProvider(t, h, &localContinuableProvider{name: "local"})
			parent := h.createAgent(t, session.SessionID("parked-wait-grandchild-"+outcome), t.TempDir())
			owner := parkChild(t, h, parent, "local")

			preparingEntered := make(chan struct{}, 1)
			releasePrepare := make(chan struct{})
			var prepareOnce sync.Once
			release := func() { prepareOnce.Do(func() { close(releasePrepare) }) }
			t.Cleanup(release)
			mountLocalProvider(t, h, &localContinuableProvider{
				name: "preparing",
				prepare: func(subagent.ContinuableCreateRequest) (subagent.ContinuableCreateSpec, error) {
					preparingEntered <- struct{}{}
					<-releasePrepare
					if outcome == "rollback" {
						return subagent.ContinuableCreateSpec{}, errors.New("preparation rejected")
					}
					return subagent.ContinuableCreateSpec{}, nil
				},
			})

			// Hold the grandchild's first step so "published" is observable.
			entered := make(chan struct{}, 1)
			releaseTurn := make(chan struct{})
			var turnOnce sync.Once
			turnRelease := func() { turnOnce.Do(func() { close(releaseTurn) }) }
			t.Cleanup(turnRelease)
			disposer, err := coreagent.OnPreStep(h.root,
				func(_ context.Context, payload coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
					if payload.Agent != nil && payload.Agent != owner.child {
						select {
						case entered <- struct{}{}:
						default:
						}
						<-releaseTurn
					}
					return next()
				})
			if err != nil {
				t.Fatal(err)
			}
			defer disposer.Dispose()

			type startedResult struct {
				activation *subagent.Activation
				err        error
			}
			startedCh := make(chan startedResult, 1)
			go func() {
				activation, err := h.runtime.StartActivation(subagent.ActivationSpec{
					Provider: "preparing", Label: "grandchild task",
					Prompt: []llm.ContentBlock{llm.TextBlock("grandchild task")},
					Parent: owner.child, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
				})
				startedCh <- startedResult{activation: activation, err: err}
			}()
			select {
			case <-preparingEntered:
			case <-time.After(20 * time.Second):
				t.Fatal("the grandchild never entered preparation")
			}

			settled := make(chan bool, 1)
			go func() {
				value, _ := h.runtime.WaitForTreeWork(parent)
				settled <- value
			}()
			select {
			case value := <-settled:
				t.Fatalf("waitForTreeWork resolved while the grandchild materialized: %v", value)
			case <-time.After(100 * time.Millisecond):
			}
			release()

			if outcome == "publish" {
				var started startedResult
				select {
				case started = <-startedCh:
				case <-time.After(20 * time.Second):
					t.Fatal("the grandchild was never published")
				}
				if started.err != nil {
					t.Fatalf("start: %v", started.err)
				}
				select {
				case <-entered:
				case <-time.After(20 * time.Second):
					t.Fatal("the published grandchild never started its step")
				}
				select {
				case value := <-settled:
					t.Fatalf("waitForTreeWork resolved while the published grandchild runs: %v", value)
				default:
				}
				turnRelease()
				result, err := started.activation.Result.Wait(waitContext(t, 20*time.Second))
				if err != nil {
					t.Fatalf("grandchild result: %v", err)
				}
				if result.StopReason != subagent.StopCompleted {
					t.Fatalf("grandchild stop reason = %q", result.StopReason)
				}
			} else {
				select {
				case started := <-startedCh:
					if started.err == nil || started.err.Error() != "preparation rejected" {
						t.Fatalf("rollback error = %v", started.err)
					}
				case <-time.After(20 * time.Second):
					t.Fatal("the rejected preparation never returned")
				}
			}
			select {
			case value := <-settled:
				if !value {
					t.Fatal("waitForTreeWork must report the materialization it waited for")
				}
			case <-time.After(20 * time.Second):
				t.Fatal("waitForTreeWork never resolved")
			}
			if n := len(owner.child.Inbox().NextStep()); n != 1 {
				t.Fatalf("the parked owner lost its input: %d", n)
			}
			if live, ok := h.agents.Get(owner.child.ID()); !ok || live != owner.child {
				t.Fatal("the parked owner left the registry")
			}
		})
	}
}

// TestInjectionParksTheIdleChildDuringItsFinalFlush ports "releases a
// final-result wait when direct injection parks the idle child during flush":
// an injection that lands while the settlement checkpoint is open leaves the
// child resident with preserved input, so the tree-work wait resolves without
// the activation's result.
func TestInjectionParksTheIdleChildDuringItsFinalFlush(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	mountLocalProvider(t, h, &localContinuableProvider{name: "local"})
	parent := h.createAgent(t, "parked-wait-injection", t.TempDir())

	gate := installFlushGate(t, h.root, childOfSession(parent))

	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "local", Label: "child task", Prompt: []llm.ContentBlock{llm.TextBlock("child task")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
	})
	if err != nil {
		t.Fatalf("start local child: %v", err)
	}
	gate.wait(t)

	child, ok := h.agents.Get(started.ChildID)
	if !ok {
		t.Fatal("the flushing child is not resident")
	}
	settled := make(chan bool, 1)
	go func() {
		value, _ := h.runtime.WaitForTreeWork(parent)
		settled <- value
	}()
	// Let the observation join the activation's final-result wait (DSH's spy
	// on `result.promise.catch` fires at the same point).
	select {
	case value := <-settled:
		t.Fatalf("waitForTreeWork resolved before the injection: %v", value)
	case <-time.After(100 * time.Millisecond):
	}
	if err := child.Inject(userMessage("context for a future turn")); err != nil {
		t.Fatalf("inject: %v", err)
	}
	select {
	case value := <-settled:
		if !value {
			t.Fatal("waitForTreeWork must report the work it observed")
		}
	case <-time.After(20 * time.Second):
		t.Fatal("waitForTreeWork never resolved")
	}
	if started.Result.Settled() {
		t.Fatal("the activation result settled although the child was parked with input")
	}
	if n := len(child.Inbox().NextStep()); n != 1 {
		t.Fatalf("parked next-step input = %d", n)
	}
	if live, ok := h.agents.Get(child.ID()); !ok || live != child {
		t.Fatal("the parked child left the registry")
	}
	gate.open()
}

// TestWaitForTreeWorkDiscoversAChildCreatedDuringAnEarlierIdleObservation ports
// `it.each(['published','materializing'])('discovers a %s child created during
// an earlier idle observation')`: whether the new child is still inside its
// materialization or already published and running, the earlier observation
// rechecks instead of resolving.
func TestWaitForTreeWorkDiscoversAChildCreatedDuringAnEarlierIdleObservation(t *testing.T) {
	for _, phase := range []string{"published", "materializing"} {
		t.Run(phase, func(t *testing.T) {
			h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
			mountLocalProvider(t, h, &localContinuableProvider{name: "local"})
			parent := h.createAgent(t, session.SessionID("parked-wait-observation-"+phase), t.TempDir())
			parked := parkChild(t, h, parent, "local")

			maintenanceEntered := make(chan struct{}, 1)
			finishMaintenance := make(chan struct{})
			maintenanceDone := make(chan error, 1)
			go func() {
				_, err := parked.child.RunMaintenance(func(context.Context) (any, error) {
					maintenanceEntered <- struct{}{}
					<-finishMaintenance
					return nil, nil
				})
				maintenanceDone <- err
			}()
			select {
			case <-maintenanceEntered:
			case <-time.After(20 * time.Second):
				t.Fatal("the parked child never entered maintenance")
			}

			settled := make(chan bool, 1)
			go func() {
				value, _ := h.runtime.WaitForTreeWork(parent)
				settled <- value
			}()

			// The create gate: `materializing` holds the provider's
			// preparation (inside the manager's materialization), `published`
			// holds the child's first step.
			creating := make(chan struct{}, 1)
			releaseCreate := make(chan struct{})
			var createOnce sync.Once
			t.Cleanup(func() { createOnce.Do(func() { close(releaseCreate) }) })
			if phase == "materializing" {
				mountLocalProvider(t, h, &localContinuableProvider{
					name: "gated",
					prepare: func(subagent.ContinuableCreateRequest) (subagent.ContinuableCreateSpec, error) {
						creating <- struct{}{}
						<-releaseCreate
						return subagent.ContinuableCreateSpec{}, nil
					},
				})
			} else {
				mountLocalProvider(t, h, &localContinuableProvider{name: "gated"})
			}

			entered := make(chan struct{})
			var enteredOnce sync.Once
			releaseTurn := make(chan struct{})
			var turnOnce sync.Once
			turnRelease := func() { turnOnce.Do(func() { close(releaseTurn) }) }
			t.Cleanup(turnRelease)
			disposer, err := coreagent.OnPreStep(h.root,
				func(_ context.Context, payload coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
					if payload.Agent != nil && payload.Agent != parked.child {
						enteredOnce.Do(func() { close(entered) })
						<-releaseTurn
					}
					return next()
				})
			if err != nil {
				t.Fatal(err)
			}
			defer disposer.Dispose()

			startedCh := make(chan *subagent.Activation, 1)
			startErr := make(chan error, 1)
			go func() {
				activation, err := h.runtime.StartActivation(subagent.ActivationSpec{
					Provider: "gated", Label: "child task", Prompt: []llm.ContentBlock{llm.TextBlock("child task")},
					Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
				})
				startedCh <- activation
				startErr <- err
			}()
			if phase == "materializing" {
				select {
				case <-creating:
				case <-time.After(20 * time.Second):
					t.Fatal("the child never entered its materialization")
				}
			} else {
				select {
				case <-entered:
				case <-time.After(20 * time.Second):
					t.Fatal("the published child never started its step")
				}
			}
			close(finishMaintenance)
			if err := <-maintenanceDone; err != nil {
				t.Fatalf("maintenance: %v", err)
			}
			select {
			case value := <-settled:
				t.Fatalf("waitForTreeWork resolved while the new child was %s: %v", phase, value)
			case <-time.After(100 * time.Millisecond):
			}

			createOnce.Do(func() { close(releaseCreate) })
			var started *subagent.Activation
			select {
			case started = <-startedCh:
			case <-time.After(20 * time.Second):
				t.Fatal("the child was never published")
			}
			if err := <-startErr; err != nil {
				t.Fatalf("start: %v", err)
			}
			select {
			case <-entered:
			case <-time.After(20 * time.Second):
				t.Fatal("the child never started its step")
			}
			select {
			case value := <-settled:
				t.Fatalf("waitForTreeWork resolved while the child was still running: %v", value)
			default:
			}
			turnRelease()
			select {
			case value := <-settled:
				if !value {
					t.Fatal("waitForTreeWork must report the work it observed")
				}
			case <-time.After(20 * time.Second):
				t.Fatal("waitForTreeWork never resolved")
			}
			result, err := started.Result.Wait(waitContext(t, 20*time.Second))
			if err != nil {
				t.Fatalf("child result: %v", err)
			}
			if result.StopReason != subagent.StopCompleted {
				t.Fatalf("child stop reason = %q", result.StopReason)
			}
			if n := len(parked.child.Inbox().NextStep()); n != 1 {
				t.Fatalf("the parked child lost its input: %d", n)
			}
		})
	}
}
