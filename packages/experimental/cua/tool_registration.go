// Port of DSH packages/experimental/cua/src/tool-registration.ts.
//
// Agent-scoped raw CUA and persistent program tool registrations.

package cua

import (
	"context"
	"encoding/json"
	"errors"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistryptc "github.com/zeokeel/zeokeel/packages/core/tool-registry-ptc"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	agentpresetregistry "github.com/zeokeel/zeokeel/packages/preset/agent-preset-registry"
	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
	ptcruntimenode "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime-node"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
)

const programDescription = "Run a TypeScript program to observe and operate desktop applications. " +
	"The global cua object is ready to use; retain application and window objects across calls. " +
	"Call other session tools directly outside cua_run_code. " +
	"Use inspect(...values) to display selected text and images."

// ProgramsServiceName is the DSH service name `cuaPrograms`.
const ProgramsServiceName = "cuaPrograms"

// ProgramsKey is the `cuaPrograms` service key.
var ProgramsKey = cordis.NewServiceKey[CuaPrograms](ProgramsServiceName)

// CuaPrograms is host control over the dedicated `cua_run_code`
// environments (DSH `ctx.cuaPrograms`).
type CuaPrograms interface {
	// Release releases one Agent's retained program environment with the
	// dedicated runtime's owner release. The program process exits, a
	// running program of that Agent fails as aborted, and the next
	// `cua_run_code` call starts a fresh process that re-creates the `cua`
	// global. Held input is released. It returns after the process has
	// exited, its output has drained, and held-input cleanup has settled;
	// when both fail, both causes are reported.
	Release(ctx context.Context, owner agent.Agent) error
	// ReleaseInputs releases the Agent's tracked input while retaining its
	// program variables and application grants.
	ReleaseInputs(ctx context.Context, owner agent.Agent) error
	// ScreenshotRequestTarget is the fixed request-image target, or nil when
	// the Agent's model route selects the delivered version.
	ScreenshotRequestTarget(image attachment.ImageAttachmentRef) *attachment.ImageRequestTarget
}

// FixedScreenshotTarget projects a configured screenshot target onto one
// stored image: maximum screenshot dimensions, with the configured byte
// value as both the hard limit and the soft target.
func FixedScreenshotTarget(configured CuaScreenshotTargetConfig, image attachment.ImageAttachmentRef) attachment.ImageRequestTarget {
	dimensions := attachment.LongEdgeDimensions(image.Width, image.Height, int(configured.LongEdge))
	return attachment.ImageRequestTarget{Width: dimensions.Width, Height: dimensions.Height,
		MaxImageBytes: int(configured.MaxBytes), ImageTargetBytes: int(configured.MaxBytes)}
}

type cuaPrograms struct {
	runtime          ptcruntime.PtcRuntime
	releaseInputs    func(agent.Agent) error
	screenshotTarget *CuaScreenshotTargetConfig
}

func (p *cuaPrograms) Release(ctx context.Context, owner agent.Agent) error {
	if err := p.runtime.Release(ctx, owner); err != nil {
		if cleanup := p.releaseInputs(owner); cleanup != nil {
			return &AggregateError{Message: "Environment release failed: " + errorString(err) + ". Held-input cleanup failed: " + errorString(cleanup),
				Errors: []error{err, cleanup}}
		}
		return err
	}
	return p.releaseInputs(owner)
}

func (p *cuaPrograms) ReleaseInputs(_ context.Context, owner agent.Agent) error {
	return p.releaseInputs(owner)
}

func (p *cuaPrograms) ScreenshotRequestTarget(image attachment.ImageAttachmentRef) *attachment.ImageRequestTarget {
	if p.screenshotTarget == nil {
		return nil
	}
	target := FixedScreenshotTarget(*p.screenshotTarget, image)
	return &target
}

// programNodeLocator overrides the dedicated runtime's Node lookup (tests);
// nil uses the runtime default.
var programNodeLocator func() (string, error)

// funcPlugin is an inline plugin (DSH object-literal plugins).
type funcPlugin struct {
	name     string
	inject   []string
	activate func(ctx cordis.Context) error
}

func (p *funcPlugin) Name() string                                      { return p.name }
func (p *funcPlugin) Inject() []string                                  { return p.inject }
func (p *funcPlugin) Activate(ctx cordis.Context, _ cordis.Value) error { return p.activate(ctx) }

func addCleanup(ctx cordis.Context, label string, cleanup func()) error {
	_, err := ctx.EffectLabeled(label, func() cordis.Effect { return cordis.Effect{cleanup} })
	return err
}

// toolSource is the raw tool or the program registry.
type toolSource struct {
	tool    *tools.ToolDefinition
	program *toolregistryptc.PtcToolRegistry
}

func (s toolSource) empty() bool { return s.tool == nil && s.program == nil }

type agentTools struct {
	scope   *scope.Scope
	source  toolSource
	remove  func()
	current bool
}

// installCuaTools registers raw CUA for Agents on the configured preset and
// a persistent program tool for every other Agent, including Agents without
// a preset and compositions without a preset registry. The returned
// disposer drains programs before native resources can close.
func installCuaTools(ctx cordis.Context, config CuaConfig, tool *tools.ToolDefinition, guidance, programGuidance string,
	releaseInputs func(agent.Agent) error) (func(), error) {
	bridgeURL, err := BridgeURL()
	if err != nil {
		return nil, err
	}
	// PTC publishes the installed JS entry; the dedicated runtime imports the
	// same embedded bridge.
	quoted, _ := json.Marshal(bridgeURL)
	ptcBridgeURL, programBridgeURL := string(quoted), string(quoted)
	prompts, err := cordis.Require(ctx, systemprompt.Key)
	if err != nil {
		return nil, err
	}
	retirement := "The CUA instructions no longer apply."
	order := prompts.GetSectionOrder("TOOL_COMPUTER_USE")
	rawPrompt := systemprompt.PromptSection{Name: CUA_PROMPT_SECTION_NAME, Order: order, Retirement: &retirement,
		TextFunc: func(*systemprompt.AssembleContext) string {
			runtime, ok := cordis.Get(ctx, ptcruntime.Key)
			if !ok || runtime == nil {
				return guidance
			}
			mode, label := "If using per-call PTC, include the bridge initialization at the start of every program before using cua; variables and objects do not persist between calls.", "Per-call"
			if runtime.RetainsState() {
				mode, label = "In persistent PTC, use the host-provided bridge initialization once and retain the returned objects; cua comes from that bridge and is not a preinstalled global.", "Persistent"
			}
			return guidance + "\n\n" + mode + "\n\n" + label + " PTC initialization:\n\n```ts\nvar { connectCua } = await import(" +
				ptcBridgeURL + ");\nvar cua = connectCua(() => tools.cua);\n```"
		}}
	programPrompt := systemprompt.PromptSection{Name: CUA_PROMPT_SECTION_NAME, Order: order, Retirement: &retirement, Text: programGuidance}
	// Raw mode registers the native tool; program mode includes the private
	// registry that offers cua_run_code.
	register := func(owner cordis.Context, source toolSource, instructions systemprompt.PromptSection) (func(), error) {
		registry, err := cordis.Require(owner, tools.Key)
		if err != nil {
			return nil, err
		}
		var removeTool *cordis.Disposer
		if source.program != nil {
			removeTool, err = registry.Include(owner, source.program)
		} else {
			removeTool, err = registry.Register(owner, source.tool)
		}
		if err != nil {
			return nil, err
		}
		promptService, err := cordis.Require(owner, systemprompt.Key)
		if err != nil {
			removeTool.Dispose()
			return nil, err
		}
		removePrompt, err := promptService.Section(owner, instructions)
		if err != nil {
			removeTool.Dispose()
			return nil, err
		}
		return func() {
			defer removeTool.Dispose()
			removePrompt.Dispose()
		}, nil
	}
	if config.AgentPreset.Global {
		return register(ctx, toolSource{tool: tool}, rawPrompt)
	}
	fiber, err := ctx.Inject([]string{tools.ServiceName, agent.ServiceName, systemprompt.ServiceName}, func(base cordis.Context) error {
		return installProgramMode(base, config, tool, rawPrompt, programPrompt, programBridgeURL, releaseInputs, register)
	})
	if err != nil {
		return nil, err
	}
	return func() { _ = fiber.Dispose() }, nil
}

func installProgramMode(base cordis.Context, config CuaConfig, tool *tools.ToolDefinition, rawPrompt, programPrompt systemprompt.PromptSection,
	programBridgeURL string, releaseInputs func(agent.Agent) error,
	register func(cordis.Context, toolSource, systemprompt.PromptSection) (func(), error)) error {
	var (
		mu       sync.Mutex
		syncMu   sync.Mutex
		scopes   = map[agent.Agent]*agentTools{}
		program  *toolregistryptc.PtcToolRegistry
		programs *cordis.Fiber
		closing  bool
	)
	agents, err := cordis.Require(base, agent.Key)
	if err != nil {
		return err
	}
	// The preset registry is optional; while none is mounted no Agent runs
	// the configured preset.
	modeOf := func(a agent.Agent) string {
		if presets, ok := cordis.Get(base, agentpresetregistry.Key); ok && presets != nil {
			if name, ok := presets.ComposedPreset(a.Ctx()); ok && name == config.AgentPreset.Name {
				return "raw"
			}
		}
		return "program"
	}
	syncAgent := func(a agent.Agent) error {
		syncMu.Lock()
		defer syncMu.Unlock()
		mode := modeOf(a)
		mu.Lock()
		source := toolSource{program: program}
		if mode == "raw" {
			source = toolSource{tool: tool}
		}
		entry := scopes[a]
		mu.Unlock()
		if entry != nil && entry.current && entry.source == source {
			return nil
		}
		if entry != nil && entry.current {
			entry.remove()
			entry.current, entry.remove, entry.source = false, nil, toolSource{}
		}
		if source.empty() {
			return nil
		}
		if entry == nil {
			created, err := scope.CreateScope(a.Ctx(), a, nil)
			if err != nil {
				return err
			}
			entry = &agentTools{scope: created}
			mu.Lock()
			scopes[a] = entry
			mu.Unlock()
			if err := addCleanup(created.Ctx, "cua.agent-tools", func() {
				mu.Lock()
				if scopes[a] == entry {
					delete(scopes, a)
				}
				mu.Unlock()
			}); err != nil {
				return err
			}
		}
		instructions := programPrompt
		if mode == "raw" {
			instructions = rawPrompt
		}
		remove, err := register(entry.scope.Ctx, source, instructions)
		if err != nil {
			return err
		}
		entry.source, entry.remove, entry.current = source, remove, true
		return nil
	}
	syncAll := func() error {
		for _, a := range agents.List() {
			if err := syncAgent(a); err != nil {
				return err
			}
		}
		return nil
	}
	// A preset or registry change updates each Agent separately, so one
	// failed registration leaves the others current.
	resync := func(a agent.Agent) {
		if err := syncAgent(a); err != nil {
			base.Logger().Warn("CUA tool scope update failed: "+errorString(err), nil)
		}
	}
	resyncAll := func() {
		for _, a := range agents.List() {
			resync(a)
		}
	}
	if err := addCleanup(base, "cua.program-runtime", func() {
		mu.Lock()
		entries := make([]*agentTools, 0, len(scopes))
		for _, entry := range scopes {
			entries = append(entries, entry)
		}
		mu.Unlock()
		var wg sync.WaitGroup
		for _, entry := range entries {
			wg.Add(1)
			go func() { defer wg.Done(); _ = entry.scope.Dispose() }()
		}
		wg.Wait()
	}); err != nil {
		return err
	}
	runtimeCtx := base.Isolate(ptcruntime.ServiceName)
	runtimeConfig := map[string]any{}
	for k, v := range config.StandaloneRunCode.Runtime {
		runtimeConfig[k] = v
	}
	runtimeConfig["executionMode"] = ptcruntimenode.ExecutionPersistentInMemory
	runtimeConfig["scriptPersistence"] = false
	runtime, err := runtimeCtx.Plugin(&ptcruntimenode.Plugin{LocateNode: programNodeLocator}, runtimeConfig)
	if err != nil {
		return err
	}
	if err := addCleanup(base, "cua.program-runtime.node", func() { _ = runtime.Dispose() }); err != nil {
		return err
	}
	executor := map[string]any{
		"maxSubCallsPerMinute": float64(config.StandaloneRunCode.Executor.MaxSubCallsPerMinute),
		"maxParallelSubCalls":  float64(config.StandaloneRunCode.Executor.MaxParallelSubCalls),
	}
	description := programDescription
	initializer, err := runtimeCtx.Plugin(&funcPlugin{name: "cua-program-initializer", inject: []string{ptcruntime.ServiceName},
		activate: func(owner cordis.Context) error {
			runtimeService, err := cordis.Require(owner, ptcruntime.Key)
			if err != nil {
				return err
			}
			unregister, err := runtimeService.RegisterEnvironmentInitializer(
				"globalThis.cua = (await import(" + programBridgeURL + ")).connectCua(() => tools.cua);")
			if err != nil {
				return err
			}
			if _, err := owner.EffectAsyncLabeled("cua.environment-initializer", func() cordis.AsyncEffect {
				return cordis.AsyncEffect{unregister}
			}); err != nil {
				return err
			}
			child, err := owner.Plugin(&funcPlugin{name: "cua-program-tools",
				inject: []string{ptcruntime.ServiceName, tools.ServiceName, workingdirectory.ServiceName},
				activate: func(consumer cordis.Context) error {
					consumerRuntime, err := cordis.Require(consumer, ptcruntime.Key)
					if err != nil {
						return err
					}
					registry, err := toolregistryptc.NewPtcToolRegistry(consumer, toolregistryptc.PtcToolRegistryOptions{
						Name: "cua_run_code", Description: &description, Runtime: consumerRuntime, Config: executor,
					})
					if err != nil {
						return err
					}
					removeBinding, err := registry.Register(tool)
					if err != nil {
						return err
					}
					if err := addCleanup(consumer, "cua.program-binding", removeBinding); err != nil {
						removeBinding()
						return err
					}
					// Hosts without a model (MCP frontends) end an Agent's
					// environment with the runtime's owner release.
					if _, err := consumer.Provide(ProgramsKey, CuaPrograms(&cuaPrograms{runtime: consumerRuntime,
						releaseInputs: releaseInputs, screenshotTarget: config.ScreenshotTarget})); err != nil {
						return err
					}
					if err := addCleanup(consumer, "cua.program-publication", func() {
						mu.Lock()
						current := program == registry
						if current {
							program = nil
						}
						mu.Unlock()
						if current {
							resyncAll()
						}
					}); err != nil {
						return err
					}
					mu.Lock()
					program = registry
					mu.Unlock()
					resyncAll()
					return nil
				}}, nil)
			if err != nil {
				return err
			}
			mu.Lock()
			programs = child
			mu.Unlock()
			return addCleanup(owner, "cua.environment-programs", func() {
				mu.Lock()
				programs = nil
				mu.Unlock()
				_ = child.Dispose()
			})
		}}, nil)
	if err != nil {
		return err
	}
	if err := addCleanup(base, "cua.program-initializer", func() { _ = initializer.Dispose() }); err != nil {
		return err
	}
	created, err := agent.OnCreated(base, func(c context.Context, payload agent.CreatedPayload) error {
		a := payload.Agent
		mu.Lock()
		stopped := closing
		mu.Unlock()
		if stopped {
			return nil
		}
		if modeOf(a) == "program" {
			if _, live := runtime.UID(); live {
				if err := runtime.AwaitSettledContext(c); err != nil {
					return err
				}
			}
			if err := initializer.AwaitSettledContext(c); err != nil {
				return err
			}
			mu.Lock()
			child := programs
			mu.Unlock()
			if child != nil {
				if err := child.AwaitSettledContext(c); err != nil {
					return err
				}
			}
			mu.Lock()
			stopped, missing := closing, program == nil
			mu.Unlock()
			if stopped {
				return nil
			}
			if modeOf(a) == "program" && missing {
				return errors.New("CUA program tool is unavailable; restore its private runtime and workingDirectory services, or reload the provider")
			}
		}
		return syncAgent(a)
	})
	if err != nil {
		return err
	}
	if err := addCleanup(base, "cua.agent-created", func() { created.Dispose() }); err != nil {
		return err
	}
	selected, err := base.On(agentpresetregistry.EventSelected, func(args []cordis.Value) cordis.EventResult {
		if len(args) > 0 {
			if id, ok := sessionIDArg(args[0]); ok {
				if a, ok := agents.Get(id); ok {
					resync(a)
				}
			}
		}
		return cordis.Continue()
	})
	if err != nil {
		return err
	}
	if err := addCleanup(base, "cua.preset-selected", func() { selected.Dispose() }); err != nil {
		return err
	}
	presets, err := base.Inject([]string{agentpresetregistry.ServiceName}, func(registry cordis.Context) error {
		if err := addCleanup(registry, "cua.preset-registry", func() {
			mu.Lock()
			stopped := closing
			mu.Unlock()
			if !stopped {
				resyncAll()
			}
		}); err != nil {
			return err
		}
		resyncAll()
		return nil
	})
	if err != nil {
		return err
	}
	if err := addCleanup(base, "cua.preset-registry.inject", func() { _ = presets.Dispose() }); err != nil {
		return err
	}
	if err := addCleanup(base, "cua.program-close", func() {
		mu.Lock()
		closing = true
		program = nil
		entries := make([]*agentTools, 0, len(scopes))
		for _, entry := range scopes {
			entries = append(entries, entry)
		}
		mu.Unlock()
		syncMu.Lock()
		defer syncMu.Unlock()
		for _, entry := range entries {
			if entry.current {
				entry.remove()
				entry.current, entry.remove, entry.source = false, nil, toolSource{}
			}
		}
	}); err != nil {
		return err
	}
	return syncAll()
}

// sessionIDArg reads an `agent-preset/selected` session id argument.
func sessionIDArg(value cordis.Value) (session.SessionID, bool) {
	switch id := value.(type) {
	case session.SessionID:
		return id, true
	case string:
		return session.SessionID(id), true
	}
	return "", false
}
