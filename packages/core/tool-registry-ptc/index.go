// Port of DSH packages/core/tool-registry-ptc/src/index.ts.
//
// PTC registries: one program entry whose programs call the registry's
// bindings.

package toolregistryptc

import (
	"context"
	"fmt"
	"runtime"
	"sync"
	"weak"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
)

// PtcOnlyInstruction is the `tools:ptc-only` section text.
const PtcOnlyInstruction = "`" + tools.RunCodeName + "` is the only tool you can call directly — a tool call naming any other tool fails. Reach every tool the SDK declares below from inside the program."

// PtcToolRegistryOptions are the entry, runtime, and limits of one PTC
// registry.
type PtcToolRegistryOptions struct {
	// Name is the model-facing program entry name; a root registry uses
	// `run_code`.
	Name string
	// Description is capability instructions replacing the runtime's default
	// entry description (nil = default).
	Description *string
	// Runtime is a fixed TypeScript runtime; nil reads the context's
	// `ptcRuntime` service for each program.
	Runtime ptcruntime.PtcRuntime
	// Config is the partial program call limits (DSH `Partial<Config>`, a
	// JSON-shaped map); omitted fields use ConfigSchema defaults.
	Config map[string]any
}

// PtcToolRegistry is a registry with one directly callable program entry.
// Its registrations and included entries are bindings that programs call
// through the shared invocation pipeline; they are not entries, so a
// model-direct call to a binding fails as UNKNOWN_TOOL.
type PtcToolRegistry struct {
	ctx            cordis.Context
	options        PtcToolRegistryOptions
	bindingEntries *tools.ToolEntries
	pipeline       *tools.ToolExecutionPipeline
	calls          *PtcCalls
	entry          *tools.ToolDefinition

	mu           sync.Mutex
	stepBindings map[weak.Pointer[tools.ToolStep]]*pinnedBindings
}

// NewPtcToolRegistry creates a registry on ctx, the owning context: policy
// events, runtime and working-directory lookup, and program cleanup on
// disposal. It fails when the limits are invalid, and with
// ToolContextUnavailableError when a fixed runtime is not TypeScript.
func NewPtcToolRegistry(ctx cordis.Context, options PtcToolRegistryOptions) (*PtcToolRegistry, error) {
	var fixed ptcruntime.PtcRuntime
	if options.Runtime != nil {
		var err error
		if fixed, err = RequireRuntimeLanguage(options.Runtime); err != nil {
			return nil, err
		}
	}
	var partial any
	if options.Config != nil {
		partial = options.Config
	}
	config, err := ParseConfig(partial)
	if err != nil {
		return nil, err
	}
	name := options.Name
	r := &PtcToolRegistry{
		ctx:            ctx,
		options:        options,
		bindingEntries: tools.NewToolEntries(fmt.Sprintf("PTC registry %q", name)),
		stepBindings:   map[weak.Pointer[tools.ToolStep]]*pinnedBindings{},
	}
	if r.calls, err = NewPtcCalls(ctx); err != nil {
		return nil, err
	}
	if r.pipeline, err = tools.NewToolExecutionPipeline(ctx, tools.ToolExecutionSource{
		Get: r.binding,
	}); err != nil {
		return nil, err
	}
	runtimeOf := func() (ptcruntime.PtcRuntime, error) {
		if fixed != nil {
			return fixed, nil
		}
		return RequirePtcRuntime(ctx)
	}
	r.entry, err = CreateRunCodeTransport(ctx, r.pipeline, config, r.calls, ProgramEntrySpec{
		Name:        name,
		Description: options.Description,
		Runtime:     runtimeOf,
		SandboxMode: func() sandbox.SandboxMode {
			if fixed != nil {
				return fixed.SandboxMode()
			}
			if current, ok := cordis.Get(ctx, ptcruntime.Key); ok && current != nil {
				return current.SandboxMode()
			}
			return ""
		},
		Bindings: func(exec *tools.ToolExecution) ([]*tools.ToolDefinition, error) {
			var viewing scope.ScopeKey
			if exec.Agent != nil {
				viewing = exec.Agent
			}
			return r.Bindings(viewing, exec.ToolStep)
		},
	})
	if err != nil {
		return nil, err
	}
	return r, nil
}

// Register adds one program binding callable as `tools.<name>`; it returns
// the disposer that removes it.
func (r *PtcToolRegistry) Register(tool *tools.ToolDefinition) (func(), error) {
	return r.bindingEntries.Register(tool)
}

// Include binds another registry's entries in programs. As a root, the
// registry receives the registrations its scope sees from SetRoot.
func (r *PtcToolRegistry) Include(registry tools.ToolSource) (func(), error) {
	return r.bindingEntries.Include(registry)
}

// Get returns the program entry, or nil for any other name.
func (r *PtcToolRegistry) Get(name string, _ scope.ScopeKey) (*tools.ToolDefinition, error) {
	if name == r.entry.Name {
		return r.entry, nil
	}
	return nil, nil
}

// GetAll lists the one program entry.
func (r *PtcToolRegistry) GetAll(scope.ScopeKey) ([]*tools.ToolDefinition, error) {
	return []*tools.ToolDefinition{r.entry}, nil
}

// Entry is the program entry definition.
func (r *PtcToolRegistry) Entry() *tools.ToolDefinition { return r.entry }

// Bindings lists the bindings programs receive. With a model step, the first
// query pins the step's bindings, so its declarations and program calls
// agree; otherwise viewing is the scope. Bindings come in registration
// order, then inclusion order; a ToolCompositionError reports a name with
// several definitions or an inclusion cycle.
func (r *PtcToolRegistry) Bindings(viewing scope.ScopeKey, step *tools.ToolStep) ([]*tools.ToolDefinition, error) {
	if step == nil {
		return r.bindingEntries.ResolveAll(viewing)
	}
	declared, order, err := r.declaredBindings(step)
	if err != nil {
		return nil, err
	}
	out := make([]*tools.ToolDefinition, 0, len(order))
	for _, name := range order {
		out = append(out, declared[name])
	}
	return out, nil
}

// DeclaredBy tests whether a model step declares this registry's program
// entry (whether prompt guidance for this entry applies).
func (r *PtcToolRegistry) DeclaredBy(step *tools.ToolStep) bool {
	return step != nil && step.Declares(r.entry)
}

// RenderSdk renders TypeScript declarations for the bindings a step's
// programs call. It fails with ToolContextUnavailableError when no
// TypeScript runtime is available.
func (r *PtcToolRegistry) RenderSdk(step *tools.ToolStep) (string, error) {
	runtime := r.options.Runtime
	if runtime == nil {
		var err error
		if runtime, err = RequirePtcRuntime(r.ctx); err != nil {
			return "", err
		}
	}
	var viewing scope.ScopeKey
	if step.Agent != nil {
		viewing = step.Agent
	}
	definitions, err := r.Bindings(viewing, step)
	if err != nil {
		return "", err
	}
	schemas := make([]ToolSdkSchema, 0, len(definitions))
	for _, definition := range definitions {
		schema, err := tools.ProjectToolSchema(definition, false)
		if err != nil {
			return "", err
		}
		schemas = append(schemas, ToolSdkSchema{Name: schema.Name, Description: schema.Description, Parameters: schema.Parameters, Output: definition.Output.Schema})
	}
	return RenderToolsSdk(schemas, runtime.ProgramFormat()), nil
}

// Reset clears one Agent's retained environment without executing program
// code. It returns after process and nested-call cleanup and a queued
// model-visible state-loss notice. It fails without changing admission when
// no supported runtime is available or the runtime does not retain state
// (CodeResetFailedError); a cleanup or notice failure (CodeResetFailedError)
// blocks programs until a reset retry succeeds.
func (r *PtcToolRegistry) Reset(a agent.Agent) error {
	runtime := r.options.Runtime
	if runtime == nil {
		var err error
		if runtime, err = RequirePtcRuntime(r.ctx); err != nil {
			return err
		}
	}
	if !runtime.RetainsState() {
		return NewCodeResetFailedError("The PTC runtime does not retain an environment")
	}
	err := r.calls.Reset(a.Session().ID(), func() error { return runtime.Release(context.Background(), a) }, func() error {
		return a.Inject(llm.CreateUserMessage(
			[]llm.ContentBlock{llm.TextBlock("Program environment reset; retained variables cleared. Completed tool effects remain.")},
			llm.MessageSource{Kind: SourcePtcMode}))
	}).Wait()
	if err != nil {
		return NewCodeResetFailedError("Program environment reset failed: " + tools.ToolErrorMessage(err) + ". State may not be cleared; retry the host reset before running more code.")
	}
	return nil
}

// MountRoot selects this registry as the root of the scope it was
// constructed in. It binds every tool registered for the scope's Agents and
// declares them in the system prompt of each step that declares its entry.
// The registry keeps those registrations after the root unloads, so accepted
// batches settle their programs' calls. It fails when the scope already has
// a live root, before any contribution.
func (r *PtcToolRegistry) MountRoot() (*cordis.Disposer, error) {
	service, ok := cordis.Get(r.ctx, tools.Key)
	if !ok || service == nil {
		return nil, fmt.Errorf("ptc-tool-registry: the tools service is unavailable")
	}
	prompt, ok := cordis.Get(r.ctx, systemprompt.Key)
	if !ok || prompt == nil {
		return nil, fmt.Errorf("ptc-tool-registry: the systemPrompt service is unavailable")
	}
	var failure error
	disposer, err := r.ctx.EffectLabeled("ptc-tool-registry.root", func() cordis.Effect {
		var effect cordis.Effect
		root, err := service.SetRoot(r.ctx, r)
		if err != nil {
			failure = err
			return effect
		}
		effect = append(effect, root.Dispose)
		interpolate := false
		only, err := prompt.Section(r.ctx, systemprompt.PromptSection{
			Name:        "tools:ptc-only",
			Order:       prompt.GetSectionOrder("PTC_ONLY"),
			Interpolate: &interpolate,
			TextFunc: func(actx *systemprompt.AssembleContext) string {
				if r.DeclaredBy(tools.AssemblyToolStep(actx)) {
					return PtcOnlyInstruction
				}
				return ""
			},
		})
		if err != nil {
			failure = err
			return effect
		}
		effect = append(effect, only.Dispose)
		sdk, err := prompt.Section(r.ctx, systemprompt.PromptSection{
			Name:        "tools:sdk",
			Order:       prompt.GetSectionOrder("TOOLS_SDK"),
			Interpolate: &interpolate,
			TextFunc: func(actx *systemprompt.AssembleContext) string {
				step := tools.AssemblyToolStep(actx)
				if step == nil || !r.DeclaredBy(step) {
					return ""
				}
				text, err := r.RenderSdk(step)
				if err != nil {
					// DSH lets the failure reject the assembly; Go TextProvider
					// has no error channel, so the section renders empty.
					r.ctx.Logger().Warn("ptc-tool-registry: tools:sdk section unavailable: "+err.Error(), nil)
					return ""
				}
				return text
			},
		})
		if err != nil {
			failure = err
			return effect
		}
		return append(effect, sdk.Dispose)
	})
	if err != nil {
		return nil, err
	}
	if failure != nil {
		disposer.Dispose()
		return nil, failure
	}
	return disposer, nil
}

// binding resolves one program call's definition; with a model step, only
// the step's pinned binding.
func (r *PtcToolRegistry) binding(name string, viewing scope.ScopeKey, step *tools.ToolStep) (*tools.ToolDefinition, error) {
	current, err := r.bindingEntries.Get(name, viewing)
	if err != nil || current == nil || step == nil {
		return current, err
	}
	declared, _, err := r.declaredBindings(step)
	if err != nil {
		return nil, err
	}
	if declared[name] == current {
		return current, nil
	}
	return nil, nil
}

type pinnedBindings struct {
	byName map[string]*tools.ToolDefinition
	order  []string
}

// declaredBindings pins one step's bindings at its first query.
func (r *PtcToolRegistry) declaredBindings(step *tools.ToolStep) (map[string]*tools.ToolDefinition, []string, error) {
	key := weak.Make(step)
	r.mu.Lock()
	pinned, ok := r.stepBindings[key]
	r.mu.Unlock()
	if ok {
		return pinned.byName, pinned.order, nil
	}
	var viewing scope.ScopeKey
	if step.Agent != nil {
		viewing = step.Agent
	}
	resolved, err := r.bindingEntries.ResolveAll(viewing)
	if err != nil {
		return nil, nil, err
	}
	pinned = &pinnedBindings{byName: make(map[string]*tools.ToolDefinition, len(resolved))}
	for _, definition := range resolved {
		if _, seen := pinned.byName[definition.Name]; !seen {
			pinned.order = append(pinned.order, definition.Name)
		}
		pinned.byName[definition.Name] = definition
	}
	r.mu.Lock()
	if existing, ok := r.stepBindings[key]; ok {
		r.mu.Unlock()
		return existing.byName, existing.order, nil
	}
	r.stepBindings[key] = pinned
	r.mu.Unlock()
	runtime.AddCleanup(step, func(key weak.Pointer[tools.ToolStep]) {
		r.mu.Lock()
		delete(r.stepBindings, key)
		r.mu.Unlock()
	}, key)
	return pinned.byName, pinned.order, nil
}
