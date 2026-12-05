// Port of DSH packages/subagent/tool-subagent/src/index.ts.
//
// Model-facing delegation through one configured `ctx.subagents` provider.
// Provider lifecycle controls tool registration and context-sensitive schema
// wording. Every delegation starts a managed activation and returns its child
// id; the subagent runtime owns result delivery and resource cleanup.

package toolsubagent

import (
	"encoding/json"
	"fmt"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentpresetregistry "github.com/zeokeel/zeokeel/packages/preset/agent-preset-registry"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	"github.com/zeokeel/zeokeel/third_party/schemastery"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-tool-subagent"

// Name is the plugin name (DSH `export const name`).
const Name = "tool-subagent"

// Inject is DSH `export const inject = ['tools', 'subagents', 'systemPrompt']`.
var Inject = []string{tools.ServiceName, subagent.ServiceName, systemprompt.ServiceName}

// DELEGATION_SECTION is the guidance section every delegation tool shares.
const DELEGATION_SECTION = "tool:subagent"

// maxSafeNumber is JavaScript's Number.MAX_SAFE_INTEGER as a float64.
const maxSafeNumber = 9007199254740991

// Config is which registered provider this tool delegates to, plus child
// defaults (DSH `Config extends PresetSelectionConfig`).
type Config struct {
	// Provider is the `ctx.subagents` provider name to start runs on.
	Provider string `json:"provider"`
	// ToolName is the model-facing tool name (default `subagent`).
	ToolName string `json:"toolName"`
	// ModelSelection exposes optional child provider/model/reasoning_effort
	// fields.
	ModelSelection bool `json:"modelSelection"`
	// ModelDiscovery registers the shared `list_subagent_models` tool.
	ModelDiscovery bool `json:"modelDiscovery"`
	// AgentOptions are applied to every child.
	AgentOptions *agent.AgentOptions `json:"agentOptions"`
	// AgentPreset is the default independent preset ("" inherits the parent).
	AgentPreset string `json:"agentPreset"`
	// AllowedAgentPresets is the non-empty allowlist exposing agent_preset.
	AllowedAgentPresets []string `json:"allowedAgentPresets"`
	// MaxDepth is a non-negative safe integer, or providerManaged to send no
	// cap (nil = the current Host default).
	MaxDepth *int `json:"maxDepth"`
	// MaxDepthProviderManaged records DSH `'provider-managed'`.
	MaxDepthProviderManaged bool `json:"-"`
}

// ConfigSchema is DSH `Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("provider", schemastery.String().Required()),
	schemastery.Field("toolName", schemastery.String().Default("subagent")),
	schemastery.Field("modelSelection", schemastery.Boolean().Default(false)),
	schemastery.Field("modelDiscovery", schemastery.Boolean().Default(false)),
	// DSH writes `.default(undefined)`: no `default` key on the wire and an
	// omitted agentOptions never materializes as `{}`.
	schemastery.Field("agentOptions", schemastery.Object(
		schemastery.Field("provider", schemastery.String()),
		schemastery.Field("model", schemastery.String()),
		schemastery.Field("reasoningEffort", schemastery.String().Min(1)),
		schemastery.Field("maxTokens", schemastery.Number().Step(1).Min(1).Max(maxSafeNumber)),
	).DefaultUndefined()),
	schemastery.Field("agentPreset", schemastery.String().Min(1)),
	// DSH writes `.default(undefined)`: no `default` key on the wire.
	schemastery.Field("allowedAgentPresets", schemastery.Array(schemastery.String().Min(1)).Min(1).DefaultUndefined()),
	schemastery.Field("maxDepth", schemastery.Union(
		schemastery.Natural().Max(maxSafeNumber), schemastery.Const("provider-managed"))),
)

// peelProviderManagedMaxDepth removes the `provider-managed` string arm of
// `maxDepth` from a raw config object and reports its presence.
func peelProviderManagedMaxDepth(value cordis.Value) (cordis.Value, bool) {
	record, ok := sf.Members(value)
	if !ok {
		return value, false
	}
	raw, present := record["maxDepth"]
	if !present {
		return value, false
	}
	text, isText := raw.(string)
	if !isText || text != "provider-managed" {
		return value, false
	}
	if ordered, ok := value.(*sf.Object); ok {
		// An ordered config keeps its member order; the peeled copy does too.
		peeled := ordered.Clone()
		peeled.Delete("maxDepth")
		return peeled, true
	}
	peeled := make(map[string]any, len(record))
	for key, item := range record {
		if key != "maxDepth" {
			peeled[key] = item
		}
	}
	return peeled, true
}

// providerWording is the model-facing wording from the provider's
// conversation-history descriptor.
func providerWording(inheritsConversation bool) (description, promptDescription string) {
	if inheritsConversation {
		return "Delegate a task to a subagent that inherits this conversation: a child agent seeded with all " +
				"completed turns so far (it does not see the current in-flight turn). Use this when the subtask " +
				"builds on this conversation's context — a follow-up analysis, " +
				"a review, a continuation — without consuming this conversation's context for the work itself. " +
				"You receive its result, not its intermediate steps.",
			"The task for the subagent. It already sees this conversation's completed turns, so build on them " +
				"freely and state only what is new."
	}
	return "Delegate a self-contained task to a subagent (a separate agent that works in its own context) " +
			"to offload focused, independent work — research, a scoped " +
			"implementation, an analysis — so it does not consume this conversation's context. The subagent " +
			"returns its result, not its intermediate steps.",
		"The complete, self-contained task for the subagent. It does not share this " +
			"conversation's context, so include everything it needs."
}

// toolPlugin is one delegation-tool composition.
type toolPlugin struct {
	ctx    cordis.Context
	config Config
	// service is the subagent runtime (`ctx.subagents`).
	service *subagent.Runtime
	// presets validates configured preset choices.
	presets               *SubagentPresetSelection
	toolName              string
	modelSelectionEnabled bool
	// mounting guards the currently mounted provider.
	mu          sync.Mutex
	mounted     subagent.Provider
	disposeTool func()
}

// Plugin is the Loader row `@deepseek-ai/dsh-tool-subagent`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements the DSH `static inject`.
func (*Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate installs one delegation-tool composition.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	// `maxDepth: 'provider-managed'` is one schema union arm; the Go struct
	// keeps it in a side field, so peel it off before the struct decode.
	peeled, providerManaged := peelProviderManagedMaxDepth(value)
	if providerManaged {
		config.MaxDepthProviderManaged = true
	}
	if err := schemastery.Decode(peeled, &config); err != nil {
		return err
	}
	presets, err := NewSubagentPresetSelection(PresetSelectionConfig{
		AgentPreset: config.AgentPreset, AllowedAgentPresets: config.AllowedAgentPresets,
	})
	if err != nil {
		return err
	}
	service, ok := cordis.Get(ctx, subagent.Key)
	if !ok || service == nil {
		return fmt.Errorf("tool-subagent: the subagents service is unavailable")
	}
	if presets.Configured() {
		if _, ok := cordis.Get(ctx, agentpresetregistry.Key); !ok {
			return fmt.Errorf("tool-subagent: agent preset selection requires the agent-presets service")
		}
	}
	// Direct apply() bypasses Schemastery's numeric constraints. A direct-apply
	// omission stays capless (the schema default only runs through the loader).
	if !config.MaxDepthProviderManaged {
		if err := subagent.AssertSubagentMaxDepth(config.MaxDepth); err != nil {
			return err
		}
	}
	if config.ToolName == "" {
		config.ToolName = "subagent"
	}
	plugin := &toolPlugin{
		ctx: ctx, config: config, service: service, presets: presets,
		toolName: config.ToolName, modelSelectionEnabled: config.ModelSelection,
	}
	if plugin.modelSelectionEnabled && config.AgentOptions != nil && !hasAgentOptions(*config.AgentOptions) {
		// Schemastery materializes an omitted agentOptions as `{}` through some
		// loaders; the DSH schema prevents it, so drop the empty value.
		plugin.config.AgentOptions = nil
	}
	if _, err := agentpresetregistryDeclared(ctx, plugin); err != nil {
		return err
	}
	// Validate provider-owned config outside the optional LLM binding so an
	// invalid provider always rejects its registration or this plugin's load.
	// `subagent.OnProviderAdded`/`OnProviderRemoved` unwrap the registry's scope
	// carrier, so a provider that appears after this row did really mounts the
	// delegation tool (and its removal retires it).
	if _, err := subagent.OnProviderAdded(ctx, func(provider subagent.Provider) {
		if provider.Name() != config.Provider {
			return
		}
		if err := plugin.assertProviderConfiguration(provider); err != nil {
			plugin.ctx.Logger().Warn("tool-subagent: "+err.Error(), nil)
			return
		}
		plugin.mount(provider)
	}); err != nil {
		return err
	}
	if _, err := subagent.OnProviderRemoved(ctx, func(name string) {
		if name != config.Provider {
			return
		}
		plugin.mu.Lock()
		dispose := plugin.disposeTool
		plugin.disposeTool = nil
		plugin.mounted = nil
		plugin.mu.Unlock()
		if dispose != nil {
			dispose()
		}
	}); err != nil {
		return err
	}
	if initial, ok := service.GetProvider(config.Provider); ok {
		if err := plugin.assertProviderConfiguration(initial); err != nil {
			return err
		}
		plugin.mount(initial)
	} else {
		// A backend fiber may activate later; a misspelled provider remains
		// visible in this log.
		ctx.Logger().Info(fmt.Sprintf(
			"subagent provider %q not registered yet; the %q tool will register when it appears",
			config.Provider, config.ToolName), nil)
	}
	if config.ModelDiscovery {
		if err := RegisterListSubagentModels(ctx); err != nil {
			return err
		}
	}
	return plugin.registerDepthContext()
}

// hasAgentOptions reports whether the options carry any declaration.
func hasAgentOptions(options agent.AgentOptions) bool {
	return options.Provider != "" || options.Model != "" || options.ReasoningEffort != "" || options.MaxTokens != nil
}

// agentpresetregistryDeclared keeps the preset-registry import meaningful for
// the configuration check DSH performs in apply.
func agentpresetregistryDeclared(ctx cordis.Context, plugin *toolPlugin) (bool, error) {
	if plugin.presets.Configured() {
		if _, ok := cordis.Get(ctx, agentpresetregistry.Key); !ok {
			return false, fmt.Errorf("tool-subagent: agent preset selection requires the agent-presets service")
		}
	}
	return true, nil
}

// assertProviderConfiguration validates one registered provider against this
// tool instance's configuration.
func (p *toolPlugin) assertProviderConfiguration(provider subagent.Provider) error {
	if err := p.presets.AssertProvider(provider); err != nil {
		return err
	}
	maxDepth, err := p.service.ResolveMaxDepth(p.config.MaxDepth, p.config.MaxDepthProviderManaged)
	if err != nil {
		return err
	}
	if maxDepth != nil && !provider.Capabilities().DepthLimit {
		return fmt.Errorf(
			"tool-subagent: provider %q cannot enforce maxDepth (no depthLimit capability) — "+
				"set maxDepth: 'provider-managed' to leave the recursion budget to the provider", provider.Name())
	}
	if p.config.AgentOptions != nil && !provider.Capabilities().AgentOptions {
		return fmt.Errorf("tool-subagent: provider %q does not support child agentOptions", provider.Name())
	}
	if p.modelSelectionEnabled && !provider.Capabilities().AgentOptions {
		return fmt.Errorf("tool-subagent: provider %q does not support child model selection", provider.Name())
	}
	return nil
}

// settingsDefaultRoute reads the Host default child route for a call without
// route fields. It replaces only parent inheritance: tool or provider route
// defaults win.
func (p *toolPlugin) settingsDefaultRoute(provider subagent.Provider) *AllowedModelRoute {
	if !p.modelSelectionEnabled || routeDefaults(provider) != nil ||
		(p.config.AgentOptions != nil && (p.config.AgentOptions.Provider != "" || p.config.AgentOptions.Model != "")) {
		return nil
	}
	if settings, ok := cordis.Get(p.ctx, ModelSelectionKey); ok && settings != nil {
		return settings.DefaultRoute()
	}
	return nil
}

// routeDefaults reads a provider's static route defaults.
func routeDefaults(provider subagent.Provider) *AllowedModelRoute {
	if routes, ok := provider.(subagent.ProviderRouteDefaults); ok {
		if providerID, model, ok := routes.AgentRouteDefaults(); ok {
			return &AllowedModelRoute{Provider: providerID, Model: model}
		}
	}
	return nil
}

// mount registers (or replaces) the delegation tool for one provider.
func (p *toolPlugin) mount(provider subagent.Provider) {
	if err := p.assertProviderConfiguration(provider); err != nil {
		p.ctx.Logger().Warn("tool-subagent: "+err.Error(), nil)
		return
	}
	p.mu.Lock()
	if p.mounted == provider {
		p.mu.Unlock()
		return
	}
	previous := p.disposeTool
	p.mu.Unlock()
	if previous != nil {
		previous()
	}
	definition, err := p.defineTool(provider)
	if err != nil {
		p.ctx.Logger().Warn("tool-subagent: "+err.Error(), nil)
		return
	}
	service, ok := cordis.Get(p.ctx, tools.Key)
	if !ok || service == nil {
		return
	}
	disposer, err := service.Register(p.ctx, definition)
	if err != nil {
		p.ctx.Logger().Warn("tool-subagent: "+err.Error(), nil)
		return
	}
	p.mu.Lock()
	p.mounted = provider
	p.disposeTool = disposer.Dispose
	p.mu.Unlock()
}

// defineTool builds the delegation tool for one provider.
func (p *toolPlugin) defineTool(provider subagent.Provider) (*tools.ToolDefinition, error) {
	description, promptDescription := providerWording(provider.InheritsParentContext())
	_, continuable := provider.(subagent.ProviderContinuable)
	suffix := " This backend does not accept follow-up messages."
	if continuable {
		suffix = " Use `send_message` to steer it while running or continue its conversation after it finishes."
	}
	if p.modelSelectionEnabled && provider.InheritsParentContext() {
		suffix += " Changing the route can prevent provider-side reuse of the inherited conversation prefix."
	}
	description += " This tool starts an independently managed subagent and immediately returns its name. " +
		"If you are still online when it finishes, the runtime automatically delivers its completion notice. " +
		"The notice includes the final answer unless the child sent you a message just before finishing." + suffix
	parameters := tools.ParameterSchemaSpec{
		tools.Prop("description", tools.ValueSchemaSpec{
			Type: tools.SchemaString, Required: true,
			Description: "A short (3-5 word) description of the delegated task, for display. " +
				"Use the language of the user's current request.",
		}),
		tools.Prop("name", tools.ValueSchemaSpec{
			Type: tools.SchemaString,
			Description: "Optional short name for the subagent, unique among the subagents you create: lower-case letters, " +
				"digits, and hyphens, starting with a letter, at most 32 characters; lead is reserved for the root agent. " +
				"Omitted names default to agent-1, agent-2, and so on.",
		}),
		tools.Prop("prompt", tools.ValueSchemaSpec{Type: tools.SchemaString, Required: true, Description: promptDescription}),
	}
	if choices := p.presets.Choices(); choices != nil {
		enum := make([]any, len(choices))
		for i, choice := range choices {
			enum[i] = choice
		}
		parameters = append(parameters, tools.Prop("agent_preset", tools.ValueSchemaSpec{
			Type: tools.SchemaString, Enum: enum, Description: p.presets.Description(),
		}))
	}
	if p.modelSelectionEnabled {
		providerSource := ""
		if p.config.ModelDiscovery {
			providerSource = " Use a provider id listed by `list_subagent_models`."
		}
		parameters = append(parameters,
			tools.Prop("provider", tools.ValueSchemaSpec{
				Type: tools.SchemaString,
				Description: "LLM provider id for the subagent. Set it with `model` only when the task requires a specific model." +
					providerSource,
			}),
			tools.Prop("model", tools.ValueSchemaSpec{Type: tools.SchemaString, Description: "Model id within that provider; requires `provider`."}),
			tools.Prop("reasoning_effort", tools.ValueSchemaSpec{
				Type:        tools.SchemaString,
				Description: "Reasoning effort id; requires `provider` and `model`. Omit to use that model's default effort.",
			}),
		)
	}
	additional := false
	outputSchema := tools.ValueSchemaSpec{
		Type: tools.SchemaObject, AdditionalProperties: &additional,
		Properties: tools.ParameterSchemaSpec{
			tools.Prop("kind", tools.ValueSchemaSpec{Type: tools.SchemaString, Required: true, Const: "activation", HasConst: true}),
			tools.Prop("name", tools.ValueSchemaSpec{Type: tools.SchemaString, Required: true}),
		},
	}
	available := func(names []string) string {
		if len(names) == 0 {
			return "`" + p.toolName + "`"
		}
		out := ""
		for i, name := range names {
			if i > 0 {
				out += " or "
			}
			out += "`" + name + "`"
		}
		return out
	}
	guidanceText := func(names []string) string {
		return "Start independent delegations with " + available(names) +
			" together in one assistant message and continue useful work while they run. " +
			"The concurrency limit of all the subagents is " + fmt.Sprint(p.service.MaxActiveSubagents()) + ". " +
			"When only waiting for their results remains, end your turn instead of sleeping or polling; the next result starts a new turn. " +
			"Collect the subagent results required to complete the task before giving the user a final answer.\n\n" +
			"Bash, formatters, code generators, and scripts can overwrite concurrent edits without conflict detection; " +
			"coordinate their changes explicitly. The agent integrating the work must review the final diff and run relevant tests."
	}
	retirement := "The subagent delegation tools are no longer available. Their instructions no longer apply."
	definition, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, map[string]any]{
		Name:        p.toolName,
		Description: description,
		Parameters:  parameters,
		Output: tools.DefineToolOutput[map[string]any, map[string]any]{
			Schema: outputSchema,
			Render: func(_ map[string]any, value map[string]any) []llm.ContentBlock {
				name, _ := value["name"].(string)
				return []llm.ContentBlock{llm.TextBlock("started subagent " + name)}
			},
			PresentationMeta: func(_ map[string]any, value map[string]any) any {
				return map[string]any{"kind": value["kind"], "name": value["name"]}
			},
		},
		Guidance: &tools.ToolGuidance{
			Section: DELEGATION_SECTION, Order: "TOOL_SUBAGENT",
			Retirement: &retirement,
			TextFunc:   guidanceText,
		},
		IsConcurrencySafe: func(map[string]any) bool { return true },
		Execute: func(args map[string]any, exec *tools.ToolExecution) (map[string]any, error) {
			return p.execute(provider, args, exec)
		},
	})
	return definition, err
}

// execute runs one delegation.
func (p *toolPlugin) execute(
	provider subagent.Provider,
	args map[string]any,
	exec *tools.ToolExecution,
) (map[string]any, error) {
	parent := exec.Agent
	if parent == nil {
		// Non-agent callers provide no parent for delegation ownership.
		return nil, tools.NewToolContextUnavailableError("subagent tool requires a calling agent (exec.agent was undefined)", nil)
	}
	agentPreset, err := p.presets.Resolve(PresetSelectionRequest{AgentPreset: args["agent_preset"]})
	if err != nil {
		return nil, err
	}
	modelRequest := DelegationModelRequestOf(args)
	var settingsRoute *AllowedModelRoute
	if !HasDelegationModelRequest(modelRequest) {
		settingsRoute = p.settingsDefaultRoute(provider)
	}
	var policy *ModelSelectionPolicy
	if p.modelSelectionEnabled && HasDelegationModelRequest(modelRequest) {
		if settings, ok := cordis.Get(p.ctx, ModelSelectionKey); ok && settings != nil {
			routes, err := settings.AllowedRoutes()
			if err != nil {
				return nil, err
			}
			if routes != nil {
				policy = &ModelSelectionPolicy{Routes: routes}
			}
		}
	}
	parentOptions := subagent.ParentAgentOptionsForDelegation(parent)
	providerDefaults := routeDefaults(provider)
	requiresRoutePreflight := HasDelegationModelRequest(modelRequest) ||
		HasConfiguredLlmSelection(p.config.AgentOptions) || settingsRoute != nil
	// Like an explicit route, the settings route clears configured and
	// inherited effort so the model's default applies.
	configured := p.config.AgentOptions
	switch {
	case settingsRoute != nil:
		merged := agent.AgentOptions{Provider: settingsRoute.Provider, Model: settingsRoute.Model}
		if p.config.AgentOptions != nil {
			merged.MaxTokens = p.config.AgentOptions.MaxTokens
		}
		configured = &merged
	case requiresRoutePreflight && providerDefaults != nil:
		merged := agent.AgentOptions{Provider: providerDefaults.Provider, Model: providerDefaults.Model}
		if p.config.AgentOptions != nil {
			if p.config.AgentOptions.Provider != "" {
				merged.Provider = p.config.AgentOptions.Provider
			}
			if p.config.AgentOptions.Model != "" {
				merged.Model = p.config.AgentOptions.Model
			}
			merged.ReasoningEffort = p.config.AgentOptions.ReasoningEffort
			merged.MaxTokens = p.config.AgentOptions.MaxTokens
		}
		configured = &merged
	}
	requested, err := RequestedAgentOptions(configured, modelRequest, p.modelSelectionEnabled, policy, parentOptions)
	if err != nil {
		return nil, err
	}
	_, continuable := provider.(subagent.ProviderContinuable)
	if !continuable && requiresRoutePreflight {
		runtime, ok := cordis.Get(p.ctx, llm.Key)
		if !ok || runtime == nil {
			return nil, tools.NewToolContextUnavailableError(
				"cannot resolve the selected child LLM route because the `llm` service is unavailable", nil)
		}
		inheritParentEffort := providerDefaults == nil && !HasDelegationModelRequest(modelRequest) && settingsRoute == nil
		if err := PreflightChildLlmRoute(runtime, parentOptions, requested, exec.Signal, inheritParentEffort); err != nil {
			return nil, err
		}
		if current, ok := p.service.GetProvider(p.config.Provider); !ok || current != provider {
			return nil, subagent.NewSubagentError(
				"subagent provider \""+p.config.Provider+"\" changed while resolving the child LLM route; retry the delegation",
				subagent.CodeProviderChanged, nil)
		}
	}
	if err := cancelled(exec.Signal); err != nil {
		return nil, err
	}
	maxDepth, err := p.service.ResolveMaxDepth(p.config.MaxDepth, p.config.MaxDepthProviderManaged)
	if err != nil {
		return nil, err
	}
	description, _ := args["description"].(string)
	name, _ := args["name"].(string)
	prompt, _ := args["prompt"].(string)
	spec := subagent.ActivationSpec{
		Provider: p.config.Provider,
		Label:    description,
		Name:     name,
		Prompt:   []llm.ContentBlock{llm.TextBlock(prompt)},
		Parent:   parent,
		Signal:   exec.Signal,
		Delivery: subagent.DeliveryParent,
		MaxDepth: maxDepth,
	}
	if agentPreset != "" {
		spec.AgentPreset = agentPreset
	}
	if requested != nil {
		spec.AgentOptions = requested
	}
	started, err := p.service.StartActivation(spec)
	if err != nil {
		return nil, err
	}
	return map[string]any{"kind": "activation", "name": started.Name}, nil
}

// registerDepthContext contributes the delegation-depth status context.
func (p *toolPlugin) registerDepthContext() error {
	prompt, ok := cordis.Get(p.ctx, systemprompt.Key)
	if !ok || prompt == nil {
		return fmt.Errorf("tool-subagent: the system-prompt service is unavailable")
	}
	interpolate := false
	_, err := prompt.Context(p.ctx, systemprompt.PromptContext{
		Name:        "tool:" + p.toolName + ":depth",
		Order:       prompt.GetContextOrder("SUBAGENT_DELEGATION"),
		Interpolate: &interpolate,
		TextFunc: func(actx *systemprompt.AssembleContext) string {
			a, ok := agent.AssemblyAgent(actx)
			if !ok || !p.isMounted() {
				return ""
			}
			maxDepth, err := p.service.ResolveMaxDepth(p.config.MaxDepth, p.config.MaxDepthProviderManaged)
			if err != nil || maxDepth == nil {
				return ""
			}
			depth, err := subagent.DelegationDepthOf(a)
			if err != nil || depth < *maxDepth {
				return ""
			}
			return "Delegation depth for `" + p.toolName + "`: current " + fmt.Sprint(depth) +
				", maximum " + fmt.Sprint(*maxDepth) + ", remaining levels 0." +
				" Do not call `" + p.toolName + "` at this depth; carry out the work directly."
		},
	})
	return err
}

// isMounted reports whether the delegation tool is currently registered.
func (p *toolPlugin) isMounted() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.mounted != nil
}

// encodeArgs is a small helper for tests that need the canonical JSON form of
// decoded tool arguments.
func encodeArgs(args map[string]any) json.RawMessage {
	encoded, err := json.Marshal(args)
	if err != nil {
		return nil
	}
	return encoded
}

// registerScriptedProvider is unused in production builds but keeps the
// session import meaningful for the durable-message helpers below (DSH's
// BrowserPromptSource identity vocabulary).
var _ = session.SessionID("")

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
