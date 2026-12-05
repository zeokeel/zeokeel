// Go test support for the host half of DSH
// `tests/workflow-ptc.spec.ts` (42 `it`s, audited in PARITY.md).
//
// DSH drives the real guest through the Node PTC runtime with a scripted
// subagent provider. The Go host keeps every production boundary except the
// Node process: the fake runtime below calls the same `workflowHost` bindings
// in the order the embedded guest does, and the scripted providers are the Go
// equivalent of DSH's `StubProvider` (controllable publication, settlement,
// disposal and signal-only honoring).

package workflowptc_test

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
	"github.com/zeokeel/zeokeel/packages/workflow/workflow"
	"github.com/zeokeel/zeokeel/packages/workflow/workflow-ptc"
)

// specMount is one composed engine plus what a case needs to observe it.
type specMountOptions struct {
	// Runtime is the scripted PTC runtime (defaults to a danger-full-access
	// fake that returns no value).
	Runtime ptcruntime.PtcRuntime
	// Provider is registered when non-nil.
	Provider subagent.Provider
	// Config is the engine config.
	Config map[string]any
	// SandboxMode configures the composed sandbox policy ("" = the service
	// default, as DSH's fixture composes it).
	SandboxMode string
}

// mountSpec composes the production services and the workflow-ptc engine, and
// returns the engine's own fiber (so a case can unload it).
func mountSpec(t *testing.T, options specMountOptions) (*harness, *cordis.Fiber) {
	t.Helper()
	runtime := options.Runtime
	if runtime == nil {
		stub := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess,
			format: ptcruntime.FormatFunctionBody}
		stub.body = func(ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
			return completed("unused", 0), nil
		}
		runtime = stub
	}
	ctx := cordis.Root()
	t.Cleanup(func() { ctx.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(ctx, &agentlooptestkit.DependenciesOptions{WorkingDirectory: true}); err != nil {
		t.Fatalf("dependencies: %v", err)
	}
	if options.SandboxMode != "" {
		mountPlugin(t, ctx, &sandboxpolicy.Plugin{}, map[string]any{"mode": options.SandboxMode})
	} else {
		mountPlugin(t, ctx, &sandboxpolicy.Plugin{}, nil)
	}
	mountPlugin(t, ctx, &subagent.Plugin{}, map[string]any{"maxDepth": 3, "maxActiveSubagents": 8})
	mountPlugin(t, ctx, providePtc{runtime: runtime}, nil)
	provider := options.Provider
	if provider == nil {
		// The engine's default route is `spawn`; a registration is required
		// even for a case that starts no child.
		provider = &specProvider{name: "spawn"}
	}
	subs, _ := cordis.Get(ctx, subagent.Key)
	if _, err := subs.RegisterProvider(provider); err != nil {
		t.Fatalf("register provider: %v", err)
	}
	loop, err := agentlooptestkit.MountHarness(ctx)
	if err != nil {
		t.Fatalf("agent loop: %v", err)
	}
	// A typed nil map is not an absent config for schemastery.
	var config cordis.Value
	if options.Config != nil {
		config = options.Config
	}
	fiber := mountPlugin(t, ctx, &workflowptc.Plugin{}, config)
	engine, _ := cordis.Get(ctx, workflow.Key)
	created, err := loop.Create("workflow-spec-parent", &agent.AgentOptions{Provider: "mock", Model: "mock"}, nil)
	if err != nil {
		t.Fatalf("create parent: %v", err)
	}
	h := &harness{ctx: ctx, parent: created, engine: engine, runtime: runtime}
	h.listen(t)
	return h, fiber
}

// completed builds one successful guest result.
func completed(value any, agentsStarted int) ptcruntime.PtcRunResult {
	return ptcruntime.PtcRunResult{Value: map[string]any{
		"value": value, "stopReason": "completed", "agentsStarted": float64(agentsStarted),
	}}
}

// specRun is one controllable child run handed to the provider.
type specRun struct {
	request subagent.ResolvedStartRequest
	future  *subagent.ResultFuture
	gate    chan struct{}
	gateOnc sync.Once

	mu           sync.Mutex
	cancelled    string
	disposed     bool
	disposeCalls int
	published    bool
}

// publish releases a held start.
func (r *specRun) publish() { r.gateOnc.Do(func() { close(r.gate) }) }

// abort records the first cancellation reason and releases a held start.
func (r *specRun) abort(reason string) {
	r.mu.Lock()
	if r.cancelled == "" {
		r.cancelled = reason
	}
	r.mu.Unlock()
	r.publish()
}

// settle resolves the child's terminal result.
func (r *specRun) settle(result subagent.Result) { r.future.Resolve(result) }

// reject rejects the child's terminal result (a broken provider).
func (r *specRun) reject(err error) { r.future.Reject(err) }

// markPublished records that the start returned (the run is published).
func (r *specRun) markPublished() {
	r.mu.Lock()
	r.published = true
	r.mu.Unlock()
}

// wasPublished reports whether the start returned.
func (r *specRun) wasPublished() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.published
}

// reason reads the recorded cancellation reason.
func (r *specRun) reason() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cancelled
}

// wasDisposed reports whether the host disposed this run.
func (r *specRun) wasDisposed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.disposed
}

// disposals reads the disposal count.
func (r *specRun) disposals() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.disposeCalls
}

// specProvider is the Go form of DSH's `StubProvider`: `hold` defers the
// start until the case publishes it, `reply` settles a run as it publishes,
// and the dispose knobs script teardown.
type specProvider struct {
	name        string
	reply       func(index int) subagent.Result
	hold        bool
	disposeWait time.Duration
	disposeErr  error
	onCancel    func(index int, reason string)

	mu   sync.Mutex
	runs []*specRun
}

// Name implements subagent.Provider.
func (p *specProvider) Name() string { return p.name }

// Capabilities implements subagent.Provider: every start-time option.
func (p *specProvider) Capabilities() subagent.Capabilities {
	return subagent.Capabilities{AgentOptions: true, OutputSchema: true, DepthLimit: true}
}

// InheritsParentContext implements subagent.Provider.
func (p *specProvider) InheritsParentContext() bool { return false }

// Start implements subagent.Provider.
func (p *specProvider) Start(request subagent.ResolvedStartRequest) (*subagent.Run, error) {
	run := &specRun{request: request, future: subagent.NewResultFuture(), gate: make(chan struct{})}
	p.mu.Lock()
	index := len(p.runs)
	p.runs = append(p.runs, run)
	p.mu.Unlock()
	if signal := request.Signal; signal != nil {
		go func() {
			<-signal.Done()
			reason := causeText(signal)
			run.abort(reason)
			if p.onCancel != nil {
				p.onCancel(index, reason)
			}
			// A published run winds down as an aborted child; a pending start
			// is refused instead (DSH StubProvider).
			_ = reason
		}()
	}
	if p.hold {
		<-run.gate
		if request.Signal != nil && request.Signal.Err() != nil {
			run.mu.Lock()
			run.disposeCalls++
			run.disposed = true
			run.mu.Unlock()
			return nil, errors.New("child start aborted before publication")
		}
	} else {
		run.publish()
	}
	if p.reply != nil {
		run.future.Resolve(p.reply(index))
	}
	run.markPublished()
	return &subagent.Run{
		ID:     session.SessionID("spec-child-" + strconv.Itoa(index+1)),
		Result: run.future,
		Dispose: func() error {
			run.mu.Lock()
			run.disposeCalls++
			run.mu.Unlock()
			if p.disposeWait > 0 {
				time.Sleep(p.disposeWait)
			}
			// A disposal settles an unfinished child: the activation's
			// teardown waits for the terminal result (the Go seam's provider
			// signal is startup-scoped, so the provider owns that settlement).
			run.future.Resolve(subagent.Result{StopReason: subagent.StopAborted})
			run.mu.Lock()
			run.disposed = true
			run.mu.Unlock()
			return p.disposeErr
		},
	}, nil
}

// count reads how many runs the provider started.
func (p *specProvider) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.runs)
}

// run reads one started run (index 0 is the first).
func (p *specProvider) run(index int) *specRun {
	p.mu.Lock()
	defer p.mu.Unlock()
	if index >= len(p.runs) {
		return nil
	}
	return p.runs[index]
}

// causeText renders a context's cancellation cause the way DSH's
// `String(signal.reason)` does.
func causeText(signal context.Context) string {
	if cause := context.Cause(signal); cause != nil {
		return cause.Error()
	}
	return "cancelled"
}

// signalOnlyProvider honors only the request signal: its result settles as
// aborted when the signal fires, and its dispose does nothing else.
type signalOnlyProvider struct {
	mu      sync.Mutex
	runs    int
	aborted bool
}

// Name implements subagent.Provider.
func (*signalOnlyProvider) Name() string { return "signal-only" }

// Capabilities implements subagent.Provider.
func (*signalOnlyProvider) Capabilities() subagent.Capabilities { return subagent.Capabilities{} }

// InheritsParentContext implements subagent.Provider.
func (*signalOnlyProvider) InheritsParentContext() bool { return false }

// Start implements subagent.Provider.
func (p *signalOnlyProvider) Start(request subagent.ResolvedStartRequest) (*subagent.Run, error) {
	future := subagent.NewResultFuture()
	p.mu.Lock()
	p.runs++
	p.mu.Unlock()
	if signal := request.Signal; signal != nil {
		go func() {
			<-signal.Done()
			p.mu.Lock()
			p.aborted = true
			p.mu.Unlock()
			future.Resolve(subagent.Result{StopReason: subagent.StopAborted})
		}()
	}
	return &subagent.Run{ID: "signal-only-child", Result: future, Dispose: func() error { return nil }}, nil
}

// started reports how many runs started and whether the signal fired.
func (p *signalOnlyProvider) started() (int, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.runs, p.aborted
}

// reorderingProvider publishes through the real registry but hands back a
// provider whose Start rejects, for the AGENT_START/AGENT_RESULT surfaces.
type failingProvider struct {
	name      string
	startErr  error
	resultErr error
}

// Name implements subagent.Provider.
func (p *failingProvider) Name() string { return p.name }

// Capabilities implements subagent.Provider.
func (*failingProvider) Capabilities() subagent.Capabilities { return subagent.Capabilities{} }

// InheritsParentContext implements subagent.Provider.
func (*failingProvider) InheritsParentContext() bool { return false }

// Start implements subagent.Provider.
func (p *failingProvider) Start(subagent.ResolvedStartRequest) (*subagent.Run, error) {
	if p.startErr != nil {
		return nil, p.startErr
	}
	future := subagent.NewResultFuture()
	future.Reject(p.resultErr)
	return &subagent.Run{ID: "failing-child", Result: future, Dispose: func() error { return nil }}, nil
}
