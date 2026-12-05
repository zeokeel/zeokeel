// Port of DSH packages/ptc-runtime/ptc-runtime-node/src/index.ts.
//
// Node PTC provider with uniform admission and configurable evaluation and
// process ownership.

package ptcruntimenode

import (
	"context"
	"errors"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/fs/fs"
	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

type liveRun struct {
	cancel   context.CancelCauseFunc
	finished chan struct{}
}

type initializerRegistration struct {
	// program is the type-erased source; raw holds the source while the
	// user's Node is unavailable for erasure.
	program  *string
	raw      string
	removing bool
	cleanup  *cleanupFuture
}

// NodePtcRuntime is Node execution under file policy, with optional
// owner-scoped retained memory (`ctx.ptcRuntime`).
type NodePtcRuntime struct {
	ptcruntime.BasePtcRuntime
	ctx       cordis.Context
	config    *ResolvedConfig
	execution *NodeExecution
	processes *PolicyProcesses
	policy    *sandboxpolicy.SandboxPolicyService
	stripper  *typeStripper
	// locateNode finds the host Node (LocateNode; a test seam).
	locateNode func() (string, error)

	mu          sync.Mutex
	live        map[*liveRun]bool
	disposed    bool
	admitted    bool
	initializer *initializerRegistration
}

// Language implements ptcruntime.PtcRuntime.
func (*NodePtcRuntime) Language() string { return "typescript" }

// Isolation implements ptcruntime.PtcRuntime.
func (*NodePtcRuntime) Isolation() string { return "process" }

// ProgramFormat implements ptcruntime.PtcRuntime.
func (r *NodePtcRuntime) ProgramFormat() ptcruntime.PtcProgramFormat { return r.execution.Mode.Format }

// RetainsState implements ptcruntime.PtcRuntime.
func (r *NodePtcRuntime) RetainsState() bool { return r.execution.Mode.RetainsState }

// ExecutionInstructions implements ptcruntime.PtcRuntime.
func (r *NodePtcRuntime) ExecutionInstructions() string {
	return r.execution.Mode.ExecutionInstructions
}

// SandboxMode implements ptcruntime.PtcRuntime.
func (r *NodePtcRuntime) SandboxMode() sandbox.SandboxMode { return r.policy.DefaultMode }

// Timeout implements ptcruntime.PtcRuntime.
func (r *NodePtcRuntime) Timeout() *ptcruntime.PtcTimeout {
	defaultMs := r.config.TimeoutMs
	if r.config.MaxTimeoutMs < defaultMs {
		defaultMs = r.config.MaxTimeoutMs
	}
	return &ptcruntime.PtcTimeout{DefaultMs: defaultMs, MaxMs: r.config.MaxTimeoutMs}
}

// Release implements ptcruntime.PtcRuntime.
func (r *NodePtcRuntime) Release(ctx context.Context, owner any) error {
	return r.execution.Release(ctx, owner)
}

func (r *NodePtcRuntime) prefix() string {
	if r.RetainsState() {
		return "persistent PTC"
	}
	return "ptc-runtime-node"
}

// strip erases TypeScript with the user's Node.
func (r *NodePtcRuntime) strip(source string) (string, error) {
	node, err := r.locateNode()
	if err != nil {
		return "", err
	}
	return r.stripper.Strip(node, source)
}

// unavailable converts a host Node failure to DSH's runtime-unavailable path.
func unavailable(err error) error {
	return ptcruntime.NewPtcRuntimeError(err.Error(), ptcruntime.PTC_RUNTIME_UNAVAILABLE, err)
}

// launch resolves the worker invocation: the explicit configuration, or the
// local carrier on the user's Node.
func (r *NodePtcRuntime) launch() (LaunchConfig, error) {
	if !r.config.DefaultLaunch {
		return r.config.ResolvedLaunch, nil
	}
	node, err := r.locateNode()
	if err != nil {
		return LaunchConfig{}, unavailable(err)
	}
	return ResolveLaunch(nil, node)
}

func (r *NodePtcRuntime) drain(reason string) error {
	r.mu.Lock()
	active := make([]*liveRun, 0, len(r.live))
	for run := range r.live {
		active = append(active, run)
	}
	r.mu.Unlock()
	for _, run := range active {
		run.cancel(errors.New(reason))
	}
	err := r.execution.Dispose(context.Background())
	for _, run := range active {
		<-run.finished
	}
	return err
}

// RegisterEnvironmentInitializer implements ptcruntime.PtcRuntime.
func (r *NodePtcRuntime) RegisterEnvironmentInitializer(program string) (func(context.Context) error, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.disposed {
		return nil, errors.New("ptc-runtime-node: initialization registration after disposal")
	}
	if r.config.ExecutionMode != ExecutionPersistentInMemory {
		return nil, errors.New("ptc-runtime-node: initialization requires persistent-in-memory execution")
	}
	if r.initializer != nil {
		return nil, errors.New("ptc-runtime-node: environment initializer is already registered")
	}
	if r.admitted {
		return nil, errors.New("ptc-runtime-node: register initialization before the first run")
	}
	registration := &initializerRegistration{raw: program}
	stripped, err := r.execution.Mode.StripTypes(program)
	if err != nil {
		if !errors.Is(err, ErrNodeUnavailable) {
			return nil, err
		}
		// Erasure waits for the user's Node; Run reports it unavailable meanwhile.
	} else {
		registration.program = &stripped
	}
	r.initializer = registration
	return func(context.Context) error {
		r.mu.Lock()
		if r.initializer != registration {
			r.mu.Unlock()
			return nil
		}
		registration.removing = true
		if registration.cleanup != nil {
			future := registration.cleanup
			r.mu.Unlock()
			<-future.done
			return future.err
		}
		future := &cleanupFuture{done: make(chan struct{})}
		registration.cleanup = future
		r.mu.Unlock()
		err := r.drain("environment initializer removed")
		r.mu.Lock()
		if err == nil {
			r.initializer = nil
		} else {
			registration.cleanup = nil
		}
		r.mu.Unlock()
		future.err = err
		close(future.done)
		return err
	}, nil
}

// Resolve resolves directory, deadline and file policy for the selected
// execution mode.
func (r *NodePtcRuntime) Resolve(request ptcruntime.PtcRunRequest) (ptcruntime.PtcRunSpec, error) {
	r.mu.Lock()
	disposed := r.disposed
	r.mu.Unlock()
	if disposed {
		return ptcruntime.PtcRunSpec{}, ptcruntime.NewPtcRuntimeError(r.prefix()+": resolve after disposal", ptcruntime.PTC_RUNTIME_UNAVAILABLE, nil)
	}
	return r.execution.Resolve(request, func() (sandbox.SandboxExecutionPolicy, error) {
		return r.policy.Resolve(sandboxpolicy.SandboxPolicyRequest{})
	})
}

// Run runs a resolved program under the configured execution mode. Session
// mode changes cancel admitted calls before process launch as well as
// active programs. Without a supported user Node it fails with
// PTC_RUNTIME_UNAVAILABLE.
func (r *NodePtcRuntime) Run(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
	r.mu.Lock()
	if r.disposed {
		r.mu.Unlock()
		return ptcruntime.PtcRunResult{}, ptcruntime.NewPtcRuntimeError("ptc-runtime-node: run after disposal", ptcruntime.PTC_RUNTIME_UNAVAILABLE, nil)
	}
	if r.initializer != nil && r.initializer.removing {
		r.mu.Unlock()
		return ptcruntime.PtcRunResult{}, ptcruntime.NewPtcRuntimeError("ptc-runtime-node: environment initialization cleanup is incomplete", ptcruntime.PTC_RUNTIME_UNAVAILABLE, nil)
	}
	r.admitted = true
	registration := r.initializer
	r.mu.Unlock()
	if _, err := r.locateNode(); err != nil {
		return ptcruntime.PtcRunResult{}, unavailable(err)
	}
	var initialization *string
	if registration != nil {
		r.mu.Lock()
		program := registration.program
		r.mu.Unlock()
		if program == nil {
			stripped, err := r.execution.Mode.StripTypes(registration.raw)
			if err != nil {
				if errors.Is(err, ErrNodeUnavailable) {
					return ptcruntime.PtcRunResult{}, unavailable(err)
				}
				return ptcruntime.PtcRunResult{}, err
			}
			r.mu.Lock()
			registration.program = &stripped
			r.mu.Unlock()
			program = &stripped
		}
		initialization = program
	}
	base := spec.Signal
	if base == nil {
		base = context.Background()
	}
	signal, cancel := context.WithCancelCause(base)
	defer cancel(context.Canceled)
	live := &liveRun{cancel: cancel, finished: make(chan struct{})}
	var unregister func()
	// own is this call's own policy registration: its release waits for this
	// admission to finish, so admission must not wait on it.
	var own *policyProcess
	if spec.SandboxPolicy != nil {
		unregister, own = r.processes.RegisterAdmitted(*spec.SandboxPolicy, func(context.Context) error {
			cancel(errors.New("sandbox mode changed"))
			<-live.finished
			return nil
		})
	}
	r.mu.Lock()
	r.live[live] = true
	r.mu.Unlock()
	defer func() {
		if unregister != nil {
			unregister()
		}
		r.mu.Lock()
		delete(r.live, live)
		r.mu.Unlock()
		close(live.finished)
	}()
	sessionID := ""
	if spec.SandboxPolicy != nil {
		sessionID = spec.SandboxPolicy.SessionID
	}
	if err := r.processes.Wait(sessionID, own); err != nil {
		return ptcruntime.PtcRunResult{}, err
	}
	r.mu.Lock()
	disposed := r.disposed
	r.mu.Unlock()
	// Disposal can begin while a previous policy's process cleanup is pending.
	if disposed {
		return ptcruntime.PtcRunResult{}, ptcruntime.NewPtcRuntimeError(r.prefix()+": run after disposal", ptcruntime.PTC_RUNTIME_UNAVAILABLE, nil)
	}
	runSpec := spec
	runSpec.Signal = signal
	return r.execution.Run(runSpec, initialization, base)
}

// Plugin mounts NodePtcRuntime as `ctx.ptcRuntime` (DSH default export).
type Plugin struct {
	// Runtime is the mounted provider after Activate (Go-only test access).
	Runtime *NodePtcRuntime
	// LocateNode overrides the host Node lookup (tests); nil uses LocateNode.
	LocateNode func() (string, error)
}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "NodePtcRuntime" }

// Inject implements cordis.PluginInject (DSH `static inject`).
func (*Plugin) Inject() []string {
	return []string{fs.ServiceName, subprocess.ServiceName, sandbox.ServiceName, sandboxpolicy.ServiceName}
}

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return NodeConfig }

// Activate implements cordis.Plugin.
func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	resolved := &ResolvedConfig{Config: config, Scoped: ResolveReplScoped(config)}
	if config.Launch != nil {
		launch, err := ResolveLaunch(config.Launch, "")
		if err != nil {
			return err
		}
		resolved.ResolvedLaunch = launch
	} else {
		resolved.DefaultLaunch = true
	}
	if err := ValidateConfig(resolved); err != nil {
		return err
	}
	files, _ := cordis.Get(ctx, fs.Key)
	processRuntime, _ := cordis.Get(ctx, subprocess.Key)
	provider, _ := cordis.Get(ctx, sandbox.Key)
	policy, _ := cordis.Get(ctx, sandboxpolicy.Key)
	if files == nil || processRuntime == nil || provider == nil || policy == nil {
		return errors.New("ptc-runtime-node: required services are unavailable")
	}
	locate := p.LocateNode
	if locate == nil {
		locate = LocateNode
	}
	runtime := &NodePtcRuntime{
		ctx: ctx, config: resolved, policy: policy, stripper: &typeStripper{}, locateNode: locate,
		live: map[*liveRun]bool{},
	}
	processes, err := NewPolicyProcesses(ctx)
	if err != nil {
		return err
	}
	runtime.processes = processes
	services := workerServices{files: files, subprocess: processRuntime, sandbox: provider, bootstrap: HostBootstrapPath}
	runtime.execution = newNodeExecution(ctx, resolved, services, processes, resolveMode(resolved, runtime.strip), runtime.launch)
	if _, err := ctx.EffectAsyncLabeled("Node ptc-runtime cleanup", func() cordis.AsyncEffect {
		return cordis.AsyncEffect{func(context.Context) error {
			runtime.mu.Lock()
			runtime.disposed = true
			runtime.mu.Unlock()
			err := runtime.drain("runtime disposed")
			runtime.stripper.Close()
			return err
		}}
	}); err != nil {
		return err
	}
	if _, err := ctx.Provide(ptcruntime.Key, ptcruntime.PtcRuntime(runtime)); err != nil {
		return err
	}
	p.Runtime = runtime
	return nil
}
