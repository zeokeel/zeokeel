// Port of DSH packages/ptc-runtime/ptc-runtime-node/src/execution.ts.
//
// Select program syntax and own temporary or retained Node processes.

package ptcruntimenode

import (
	"context"
	"errors"
	"math"
	"path/filepath"
	"reflect"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

// ExecutionMode is the syntax, state retention and model guidance selected
// during provider construction.
type ExecutionMode struct {
	// Format is the child evaluator selected independently of process lifetime.
	Format ptcruntime.PtcProgramFormat
	// RetainsState says whether caller-owned objects retain processes between runs.
	RetainsState bool
	// ExecutionInstructions is the model-facing syntax, output and recovery rules.
	ExecutionInstructions string
	// StripTypes erases TypeScript in the selected syntax without executing
	// the program; the error message is the program diagnostic.
	StripTypes func(program string) (string, error)
}

const (
	stripPrefix = "async function __dsh_program__() {\n"
	stripSuffix = "\n}"
)

// RETAINED_STATE_INSTRUCTIONS is the shared retained-state model guidance.
const RETAINED_STATE_INSTRUCTIONS = "Timeout and cancellation results say whether retained variables were preserved or cleared. Restart, sandbox changes, or process failure clears them. Recreate missing variables and resources; conversation history does not restore state. Earlier mutations and tool effects are not rolled back. Approved sandbox escalations use a fresh environment and discard its variables afterward. Do not redeclare existing let, const, or class names; reuse mutable bindings or choose new names. Await tools and cleanup before the program ends; unfinished tools reject. After completion, timeout, or cancellation, new tool calls are rejected and captured output is discarded; background work may still change state. Await child-process completion before the program ends; raw output belongs to the active evaluation."

const outputInstructions = "Use inspect(...values) to display output. Do not use console." +
	" Use the raw form of a template literal only for short text whose backslashes must stay exactly as written, such as a regular expression;" +
	" write other text, in particular file contents and commands, as ordinary strings." +
	" Write file contents as an array of quoted strings, one line each, joined with newlines; never as one template literal."

func scopedReplMode(strip func(string) (string, error)) *ExecutionMode {
	return &ExecutionMode{
		Format:                FormatScopedRepl,
		RetainsState:          true,
		ExecutionInstructions: "The program contains TypeScript REPL statements; only erasable syntax is accepted, with no enum or namespaces. Type annotations are advisory. Top-level declarations and await are supported; top-level return is not supported. " + outputInstructions + " The program runs in strict mode: assigning an undeclared name throws, so use globalThis for intentional globals; eval and new Function are unavailable. Variables, functions, and imported modules remain in memory for this Agent across calls. Each call runs one program in its own top-level scope. Its top-level let, const, var, class, and function declarations, and the names it received from earlier programs, are copied into the top-level scope of later programs: later programs receive copies of these variables, not references to them, so an object they hold is still shared. In one program, either use a copied name or declare it again; do not declare a name and also use its copied value. Assigning to a copied name, even one declared with const, changes only this program's copy, which later programs receive. Do not declare var inside blocks; a block-level var changes which value later programs copy. Functions and still-running code from earlier programs keep the values they captured, and assignments they make later are not copied; keep shared mutable state in objects. If a program fails before a declaration of an existing name finishes, later programs keep that name's earlier value. Use await import(...) for modules; require and module are unavailable. Relative import specifiers resolve from the working directory of this environment's first program, while process.cwd() and relative file paths follow each program's working directory. Direct filesystem access follows the environment's launch-time sandbox policy; process.env starts empty. Timeout and cancellation results say whether retained variables were preserved or cleared. Restart, sandbox changes, or process failure clears them. Recreate missing variables and resources; conversation history does not restore state. Earlier mutations and tool effects are not rolled back. Approved sandbox escalations use a fresh environment and discard its variables afterward. Await tools and cleanup before the program ends; unfinished tools reject. After completion, timeout, or cancellation, new tool calls are rejected and captured output is discarded; background work may still change state. Await child-process completion before the program ends; raw output belongs to the active evaluation.",
		StripTypes:            strip,
	}
}

// resolveMode selects the evaluator, retention and guidance; strip erases
// TypeScript from a complete source text.
func resolveMode(config *ResolvedConfig, strip func(string) (string, error)) *ExecutionMode {
	switch config.ExecutionMode {
	case ExecutionPerCall:
		return &ExecutionMode{
			Format:                FormatFunctionBody,
			RetainsState:          false,
			ExecutionInstructions: "The program is the body of an async TypeScript function; only erasable syntax is accepted, with no enum or namespaces. Type annotations are advisory. Top-level await and return are supported. " + outputInstructions + " Each call runs in a fresh Node process. Node APIs are available through await import(...). Relative paths use the supplied working directory; process.env starts empty. Direct filesystem access follows this execution's sandbox policy.",
			StripTypes: func(program string) (string, error) {
				stripped, err := strip(stripPrefix + program + stripSuffix)
				if err != nil {
					return "", err
				}
				if len(stripped) < len(stripPrefix)+len(stripSuffix) {
					return "", errors.New("ptc-runtime-node: unexpected type-stripping output")
				}
				return stripped[len(stripPrefix) : len(stripped)-len(stripSuffix)], nil
			},
		}
	case ExecutionPersistentInMemory:
		if config.Scoped {
			return scopedReplMode(strip)
		}
		return &ExecutionMode{
			Format:                FormatRepl,
			RetainsState:          true,
			ExecutionInstructions: "The program contains TypeScript REPL statements; only erasable syntax is accepted, with no enum or namespaces. Type annotations are advisory. Top-level declarations and await are supported; top-level return is not supported. " + outputInstructions + " Variables, functions, and imported modules remain in memory for this Agent across calls. Use await import(...) for modules. Direct filesystem access follows the environment's launch-time sandbox policy; process.env starts empty. " + RETAINED_STATE_INSTRUCTIONS,
			StripTypes:            strip,
		}
	case ExecutionVMScript:
		lifetime := "Each call runs in a fresh Node process."
		filePolicy := "Direct filesystem access follows this execution's sandbox policy; process.env starts empty."
		asynchronousFailure := "Await asynchronous work: an uncaught callback exception or unhandled rejection terminates the process."
		recovery := ""
		if config.ScriptPersistence {
			lifetime = "Variables, functions, and imported modules remain in memory for this Agent across calls."
			filePolicy = "Direct filesystem access follows the environment's launch-time sandbox policy; process.env starts empty."
			asynchronousFailure = "Await asynchronous work: an uncaught callback exception or unhandled rejection terminates the process and clears its variables."
			recovery = " " + RETAINED_STATE_INSTRUCTIONS + " If a native top-level let, const, or class initializer throws, its name may remain permanently uninitialized; use a new name or restart the environment."
		}
		return &ExecutionMode{
			Format:                FormatScript,
			RetainsState:          config.ScriptPersistence,
			ExecutionInstructions: "The program contains TypeScript script statements; only erasable syntax is accepted, with no enum or namespaces. Type annotations are advisory. Top-level declarations and await are supported; top-level return is not supported. " + outputInstructions + " The final expression is awaited if it is a Promise. " + lifetime + " Use await import(...) for modules. Relative paths use the supplied working directory. " + filePolicy + " " + asynchronousFailure + " Values from bindings and imports can belong to another realm; use Array.isArray for arrays and the supplied binding error classes for failures, because instanceof Array or Error may be false." + recovery,
			StripTypes:            strip,
		}
	default:
		panic("unexpected execution mode: " + config.ExecutionMode)
	}
}

// NodeExecution owns temporary processes and optional object-owned reuse
// through one process implementation.
type NodeExecution struct {
	ctx       cordis.Context
	config    *ResolvedConfig
	services  workerServices
	processes *PolicyProcesses
	// Mode is the program syntax and TypeScript erasure.
	Mode *ExecutionMode
	// launch resolves the worker invocation for a new process.
	launch func() (LaunchConfig, error)

	mu      sync.Mutex
	owners  map[any]*ProgramWorker
	workers map[*ProgramWorker]bool
}

func newNodeExecution(ctx cordis.Context, config *ResolvedConfig, services workerServices, processes *PolicyProcesses, mode *ExecutionMode, launch func() (LaunchConfig, error)) *NodeExecution {
	return &NodeExecution{
		ctx: ctx, config: config, services: services, processes: processes, Mode: mode, launch: launch,
		owners: map[any]*ProgramWorker{}, workers: map[*ProgramWorker]bool{},
	}
}

func (e *NodeExecution) prefix() string {
	if e.Mode.RetainsState {
		return "persistent PTC"
	}
	return "ptc-runtime-node"
}

// Dispose stops every owned process, retaining failed cleanup for a later retry.
func (e *NodeExecution) Dispose(ctx context.Context) error {
	e.mu.Lock()
	workers := make([]*ProgramWorker, 0, len(e.workers))
	for worker := range e.workers {
		workers = append(workers, worker)
	}
	e.mu.Unlock()
	errs := make([]error, len(workers))
	var wait sync.WaitGroup
	for index, worker := range workers {
		wait.Add(1)
		go func() {
			defer wait.Done()
			if err := worker.Dispose(ctx); err != nil {
				errs[index] = err
				return
			}
			e.mu.Lock()
			delete(e.workers, worker)
			e.mu.Unlock()
		}()
	}
	wait.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// Resolve resolves the common file policy, directory and deadline defaults.
func (e *NodeExecution) Resolve(request ptcruntime.PtcRunRequest, defaultPolicy func() (sandbox.SandboxExecutionPolicy, error)) (ptcruntime.PtcRunSpec, error) {
	spec := ptcruntime.PtcRunSpec{PtcRunRequest: request}
	if request.SandboxPolicy == nil {
		policy, err := defaultPolicy()
		if err != nil {
			return ptcruntime.PtcRunSpec{}, err
		}
		spec.SandboxPolicy = &policy
	}
	if spec.Cwd == "" {
		spec.Cwd = spec.SandboxPolicy.WorkspaceRoot
	}
	if !filepath.IsAbs(spec.Cwd) {
		return ptcruntime.PtcRunSpec{}, ptcruntime.NewPtcRuntimeError(e.prefix()+": cwd must be absolute", ptcruntime.PTC_RUNTIME_INVALID_ARGUMENT, nil)
	}
	if request.NoTimeout {
		spec.TimeoutMs = nil
		return spec, nil
	}
	name := "ptc-runtime-node: timeoutMs"
	if e.Mode.RetainsState {
		name = "persistent PTC timeoutMs"
	}
	resolved, err := timeout.ClampTimeout(request.TimeoutMs, e.config.TimeoutMs, e.config.MaxTimeoutMs, name)
	if err != nil {
		return ptcruntime.PtcRunSpec{}, err
	}
	spec.TimeoutMs = &resolved
	return spec, nil
}

// Run evaluates in a temporary process or reuses an enabled state owner's
// process; initialization is the type-erased source for new environments.
func (e *NodeExecution) Run(spec ptcruntime.PtcRunSpec, initialization *string, bindingCtx context.Context) (ptcruntime.PtcRunResult, error) {
	if spec.SandboxPolicy == nil {
		return ptcruntime.PtcRunResult{}, ptcruntime.NewPtcRuntimeError("ptc-runtime-node: run requires a resolved sandbox policy", ptcruntime.PTC_RUNTIME_INVALID_ARGUMENT, nil)
	}
	if !filepath.IsAbs(spec.Cwd) || spec.NoTimeout && spec.TimeoutMs != nil ||
		(!spec.NoTimeout && (spec.TimeoutMs == nil || math.IsNaN(*spec.TimeoutMs) || math.IsInf(*spec.TimeoutMs, 0) || *spec.TimeoutMs <= 0 || *spec.TimeoutMs > e.config.MaxTimeoutMs)) {
		return ptcruntime.PtcRunResult{}, ptcruntime.NewPtcRuntimeError("ptc-runtime-node: run requires resolved cwd and timeout", ptcruntime.PTC_RUNTIME_INVALID_ARGUMENT, nil)
	}
	bindings, err := ValidateBindings(spec.PtcRunRequest, e.Mode.Format)
	if err != nil {
		return ptcruntime.PtcRunResult{}, err
	}
	var owner any
	if e.Mode.RetainsState && spec.StateOwner != nil {
		owner = spec.StateOwner
		if !reflect.TypeOf(owner).Comparable() {
			return ptcruntime.PtcRunResult{}, ptcruntime.NewPtcRuntimeError("ptc-runtime-node: stateOwner must be a comparable reference", ptcruntime.PTC_RUNTIME_INVALID_ARGUMENT, nil)
		}
	}
	launch, err := e.launch()
	if err != nil {
		return ptcruntime.PtcRunResult{}, err
	}
	e.mu.Lock()
	var worker *ProgramWorker
	if owner != nil {
		worker = e.owners[owner]
	}
	if worker != nil {
		if err := worker.reserve(); err != nil {
			e.mu.Unlock()
			return ptcruntime.PtcRunResult{}, err
		}
		policy := spec.SandboxPolicy
		if !worker.Closed() && (worker.Policy.Mode != policy.Mode || worker.Policy.WorkspaceRoot != policy.WorkspaceRoot || worker.Policy.SessionID != policy.SessionID) {
			worker.release()
			e.mu.Unlock()
			return ptcruntime.PtcRunResult{}, ptcruntime.NewPtcRuntimeError("persistent PTC: release the retained environment before changing its sandbox policy", ptcruntime.PTC_RUNTIME_CONFLICT, nil)
		}
	}
	// Retained processes keep their launch-time directory grants until release.
	if worker == nil || worker.Closed() {
		if worker != nil {
			worker.release()
			delete(e.workers, worker)
		}
		// Direct callers can own mutable policy arrays; the retained process owns its grant snapshot.
		policy := *spec.SandboxPolicy
		if policy.AdditionalWritableRoots != nil {
			policy.AdditionalWritableRoots = append([]string{}, policy.AdditionalWritableRoots...)
		}
		worker = newProgramWorker(e.ctx, e.config, e.services, launch, policy, e.processes, e.Mode, owner != nil, initialization)
		_ = worker.reserve()
		e.workers[worker] = true
		if owner != nil {
			e.owners[owner] = worker
		}
	}
	e.mu.Unlock()
	if bindingCtx == nil {
		bindingCtx = context.Background()
	}
	result := worker.Run(spec, bindings, bindingCtx)
	if worker.CleanupComplete() {
		e.mu.Lock()
		delete(e.workers, worker)
		e.mu.Unlock()
	}
	return result, nil
}

// Release releases retained state and awaits its process cleanup.
func (e *NodeExecution) Release(ctx context.Context, owner any) error {
	if owner == nil || !reflect.TypeOf(owner).Comparable() {
		return nil
	}
	e.mu.Lock()
	worker := e.owners[owner]
	e.mu.Unlock()
	if worker == nil {
		return nil
	}
	if err := worker.Dispose(ctx); err != nil {
		return err
	}
	e.mu.Lock()
	if e.owners[owner] == worker {
		delete(e.owners, owner)
	}
	delete(e.workers, worker)
	e.mu.Unlock()
	return nil
}
