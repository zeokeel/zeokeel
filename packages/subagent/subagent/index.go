// Port of DSH packages/subagent/subagent/src/index.ts.
//
// Service Definition for the subagent capability seam (`ctx.subagents`): a
// named-provider registry plus a capability-validating asynchronous start API.
// Providers establish a child before returning its run, so fulfillment is the
// single publication and ownership-transfer boundary.
//
// Multiple providers coexist: each registers under a unique name and callers
// select one by name.

package subagent

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/typert/protocol"
	timeutil "github.com/zeokeel/zeokeel/packages/util/time"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the DSH Context property (`ctx.subagents`).
const ServiceName = "subagents"

// Key resolves `ctx.subagents`.
var Key = cordis.NewServiceKey[*Runtime](ServiceName)

// maxSafeNumber is JavaScript's Number.MAX_SAFE_INTEGER as a float64.
const maxSafeNumber = 9007199254740991

// Config is the host configuration for continuable subagent capacity.
type Config struct {
	// MaxActiveSubagents is the maximum live children sharing uninterrupted
	// continuable parent links (default 8).
	MaxActiveSubagents *cosmokit.Volatile `json:"maxActiveSubagents"`
	// MaxDepth is the default delegation depth for tools without an explicit
	// limit (default 1).
	MaxDepth *cosmokit.Volatile `json:"maxDepth"`
}

// ConfigSchema is DSH `SubagentRuntime.Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("maxDepth", schemastery.Number().Step(1).Min(0).Max(maxSafeNumber).Default(1).Volatile()),
	schemastery.Field("maxActiveSubagents", schemastery.Number().Step(1).Min(1).Max(maxSafeNumber).Default(8).Volatile()),
)

// Runtime is the named provider registry with managed activations, durable
// discovery, and local child messaging (DSH `SubagentRuntime`).
type Runtime struct {
	ctx        cordis.Context
	config     Config
	providers  map[string]Provider
	providerMu sync.Mutex
	manager    *Manager
	managerMu  sync.Mutex
	emit       lifecycleEmitter
	// catalog and identity are the service-owned projection handles the
	// manager reads through its host hooks.
	catalog  *sessionprojection.ProjectionHandle[*CatalogState]
	identity *sessionprojection.ProjectionHandle[*IdentityState]
}

// Plugin is the Loader row `@deepseek-ai/dsh-subagent` (DSH default export
// SubagentRuntime, inject `workingDirectory`, `sessionProjections`).
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return ServiceName }

// Inject implements the DSH `static inject`.
func (*Plugin) Inject() []string { return []string{"workingDirectory", "sessionProjections"} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate registers the three projections, binds the manager to the agents
// service, and provides `subagents`.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	// The kernel applies ConfigSchema before this activation (volatile fields
	// arrive as live references), so decoding the delivered value is enough.
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	runtime := &Runtime{ctx: ctx, config: config, providers: map[string]Provider{}}
	runtime.emit = emitLifecycle(ctx)
	catalog, err := sessionprojection.Register(ctx, SubagentCatalogProjectionDefinition())
	if err != nil {
		return err
	}
	if _, err := sessionprojection.Register(ctx, SubagentTimingProjectionDefinition()); err != nil {
		return err
	}
	identity, err := sessionprojection.Register(ctx, SubagentIdentityProjectionDefinition())
	if err != nil {
		return err
	}
	runtime.catalog = catalog
	runtime.identity = identity
	if _, err := ctx.Inject([]string{agent.ServiceName}, func(childCtx cordis.Context) error {
		manager, err := NewManager(childCtx, subagentHost{
			identityOf: func(sess *session.Session) *IdentityProjection {
				state := identity.StateOf(sess)
				if state == nil {
					return nil
				}
				return state.Identity
			},
			catalogOf: func(sess *session.Session) []CatalogEntry {
				return subagentCatalogEntries(catalog.StateOf(sess))
			},
			emitLifecycle: runtime.emit,
		}, func() int { return runtime.MaxActiveSubagents() })
		if err != nil {
			return err
		}
		runtime.managerMu.Lock()
		runtime.manager = manager
		runtime.managerMu.Unlock()
		if _, err := childCtx.EffectLabeled("subagents.managerBinding()", func() cordis.Effect {
			return cordis.Effect{func() {
				runtime.managerMu.Lock()
				if runtime.manager == manager {
					runtime.manager = nil
				}
				runtime.managerMu.Unlock()
			}}
		}); err != nil {
			return err
		}
		return nil
	}); err != nil {
		return err
	}
	if err := registerRemote(ctx, runtime); err != nil {
		return err
	}
	_, err = ctx.Provide(Key, runtime)
	return err
}

// MaxActiveSubagents is the current concurrency limit shared by all
// descendants in each subagent tree.
func (r *Runtime) MaxActiveSubagents() int {
	if r.config.MaxActiveSubagents == nil {
		return 8
	}
	if value, ok := cosmokit.ToNumber(r.config.MaxActiveSubagents.Get()); ok {
		return int(value)
	}
	return 8
}

// maxDepth is the current default delegation depth.
func (r *Runtime) maxDepth() int {
	if r.config.MaxDepth == nil {
		return 1
	}
	if value, ok := cosmokit.ToNumber(r.config.MaxDepth.Get()); ok {
		return int(value)
	}
	return 1
}

// ResolveMaxDepth resolves a delegation tool's depth policy against the
// current user setting. providerManaged returns nil (the provider owns depth
// enforcement).
func (r *Runtime) ResolveMaxDepth(configured *int, providerManaged bool) (*int, error) {
	if providerManaged {
		return nil, nil
	}
	if configured != nil {
		return configured, nil
	}
	depth := r.maxDepth()
	if err := AssertSubagentMaxDepth(&depth); err != nil {
		return nil, err
	}
	return &depth, nil
}

// StartActivation establishes a managed child with backend-specific execution
// capabilities.
func (r *Runtime) StartActivation(spec ActivationSpec) (*Activation, error) {
	provider, err := r.expectProvider(spec.Provider)
	if err != nil {
		return nil, err
	}
	if spec.ChildID != "" {
		if _, ok := hasContinuable(provider); !ok {
			return nil, NewSubagentError("reserved child ids require a local backend", CodeUnsupportedCapability, nil)
		}
	}
	if err := AssertSubagentMaxDepth(spec.MaxDepth); err != nil {
		return nil, err
	}
	if err := assertCapabilities(provider, spec); err != nil {
		return nil, err
	}
	manager, err := r.requireManager()
	if err != nil {
		return nil, err
	}
	registry := r.agents()
	if registry == nil {
		return nil, NewSubagentError("subagent creation requires the exact live parent agent", CodeUnauthorized, nil)
	}
	if live, ok := registry.Get(spec.Parent.ID()); !ok || live != spec.Parent {
		return nil, NewSubagentError("subagent creation requires the exact live parent agent", CodeUnauthorized, nil)
	}
	if spec.OutputSchema != nil {
		if _, err := tools.AssertObjectJsonSchema(spec.OutputSchema); err != nil {
			return nil, err
		}
	}
	continuable, isContinuable := hasContinuable(provider)
	if isContinuable {
		return manager.StartLocal(spec, func(request ContinuableCreateRequest) (ContinuableCreateSpec, error) {
			if err := r.assertProviderCurrent(provider); err != nil {
				return ContinuableCreateSpec{}, err
			}
			return continuable.PrepareContinuable(request)
		})
	}
	starter, ok := hasStarter(provider)
	if !ok {
		return nil, NewSubagentError(
			"subagent provider \""+spec.Provider+"\" must implement start or prepareContinuable", CodeUnsupportedCapability, nil)
	}
	return manager.StartExternal(spec, func(request ResolvedStartRequest) (*Run, error) {
		if err := r.assertProviderCurrent(provider); err != nil {
			return nil, err
		}
		return starter.Start(request)
	})
}

// RootOf resolves the root shared by an Agent and its other agents in its
// subagent tree.
func (r *Runtime) RootOf(caller agent.Agent) (agent.Agent, error) {
	manager, err := r.requireManager()
	if err != nil {
		return nil, err
	}
	return manager.RootOf(caller)
}

// CapacityOf observes the shared concurrency capacity of the caller's
// subagent tree.
func (r *Runtime) CapacityOf(caller agent.Agent) (Capacity, error) {
	manager, err := r.requireManager()
	if err != nil {
		return Capacity{}, err
	}
	return manager.CapacityOf(caller)
}

// NamesOf reports the model-facing names of a live tree member and its direct
// creator.
func (r *Runtime) NamesOf(a agent.Agent) (MemberNames, error) {
	manager, err := r.requireManager()
	if err != nil {
		return MemberNames{}, err
	}
	return manager.NamesOf(a)
}

// ResolveName resolves a model-supplied agent reference within the caller's
// tree.
func (r *Runtime) ResolveName(caller agent.Agent, name string, signal context.Context) (session.SessionID, error) {
	root, err := r.RootOf(caller)
	if err != nil {
		return "", err
	}
	if name == ROOT_AGENT_NAME {
		return root.ID(), nil
	}
	resolved, ok, err := ResolveAgentPath(r.ctx, root.ID(), name, signal)
	if err != nil {
		return "", err
	}
	if ok {
		return resolved, nil
	}
	if containsSlash(name) {
		return "", NewSubagentError(
			"agent name "+jsonString(name)+" was not found in this subagent tree; use list_agents to see the names",
			CodeAgentNameNotFound, nil)
	}
	return session.SessionID(name), nil
}

// containsSlash reports whether the reference is a path rather than a single
// token.
func containsSlash(name string) bool {
	for i := 0; i < len(name); i++ {
		if name[i] == '/' {
			return true
		}
	}
	return false
}

// WaitForTreeWork joins progressing subagent tree work for its root.
func (r *Runtime) WaitForTreeWork(root agent.Agent) (bool, error) {
	r.managerMu.Lock()
	manager := r.manager
	r.managerMu.Unlock()
	if manager == nil {
		return false, nil
	}
	return manager.WaitForTreeWork(root)
}

// SendMessage steers one model-authored message to another member of the same
// subagent tree.
func (r *Runtime) SendMessage(
	sender agent.Agent,
	targetID session.SessionID,
	content []llm.ContentBlock,
	options SendMessageOptions,
) (llm.MessageID, error) {
	manager, err := r.requireManager()
	if err != nil {
		return "", err
	}
	return manager.SendMessage(sender, targetID, content, options)
}

// Interrupt interrupts one live child's current execution under a trusted user
// operation or an exact live ancestor Agent.
func (r *Runtime) Interrupt(targetSessionID session.SessionID, authority InterruptAuthority) error {
	r.managerMu.Lock()
	manager := r.manager
	r.managerMu.Unlock()
	if manager == nil {
		return nil
	}
	return manager.Interrupt(targetSessionID, authority)
}

// SelectModel records a local child's complete model choice for future steps
// without adding a message or changing user defaults.
func (r *Runtime) SelectModel(
	childID session.SessionID,
	selection agent.ModelSelection,
	authority InterruptAuthority,
	signal context.Context,
) (agent.ModelSelection, error) {
	manager, err := r.requireManager()
	if err != nil {
		return agent.ModelSelection{}, err
	}
	return manager.SelectModel(childID, selection, authority, signal)
}

// DrainDescendants closes admission and stops all instances in the selected
// subagent trees, then awaits pending startup and cleanup.
func (r *Runtime) DrainDescendants(parents []agent.Agent) error {
	r.managerMu.Lock()
	manager := r.manager
	r.managerMu.Unlock()
	// An absent activation manager cannot own materialized children.
	if manager == nil {
		return nil
	}
	return manager.DrainDescendants(parents)
}

// ListDescendants recursively lists reachable parent catalogs in stable
// pre-order.
func (r *Runtime) ListDescendants(rootSessionID session.SessionID, signal context.Context) ([]ListEntry, error) {
	return ListDescendants(r.ctx, rootSessionID, signal)
}

// Prompt delivers one browser-authored message to a continuable child through
// its live subagent tree root.
func (r *Runtime) Prompt(invocation *gateway.Invocation, args requestArgs[PromptRequest]) (PromptReceipt, error) {
	request := args.Request
	signal := invocationSignal(invocation)
	// DSH validates the payload first, then the optional browser zone.
	if err := validateControlRequest("subagent.prompt", promptViolations(request)); err != nil {
		return PromptReceipt{}, err
	}
	if request.ClientTimeZone != "" && !isCanonicalClientTimeZone(request.ClientTimeZone) {
		return PromptReceipt{}, gateway.NewRemoteError(RemoteErrInvalidTimeZone,
			"clientTimeZone must be UTC or a valid IANA Area/Location name",
			map[string]any{"value": request.ClientTimeZone})
	}
	var principal *principalWire
	if invocation != nil {
		if caller := protocol.PrincipalOf(invocation); caller != nil {
			principal = &principalWire{Kind: caller.Kind}
		}
	}
	source := browserPromptSource(request.RequestID, request.ClientTimeZone, principal)
	// Admission precedes delivery: image parts become durable references here,
	// so the child inbox only ever accepts Host-persisted attachments.
	content, err := r.admitPromptContent(request.Content)
	if err != nil {
		return PromptReceipt{}, rejectPrompt(err, request.ChildSessionID, signal)
	}
	manager, managerErr := r.requireManager()
	if managerErr != nil {
		return PromptReceipt{}, rejectPrompt(managerErr, request.ChildSessionID, signal)
	}
	messageID, err := manager.DeliverPrompt(request.ChildSessionID, content, childDeliveryOptions{
		delivery: Delivery(request.Delivery), source: source, signal: signal,
	})
	if err != nil {
		return PromptReceipt{}, rejectPrompt(err, request.ChildSessionID, signal)
	}
	return PromptReceipt{MessageID: messageID}, nil
}

// admitPromptContent admits every prompt part, persisting image parts through
// the attachment store.
func (r *Runtime) admitPromptContent(parts []PromptPart) ([]llm.ContentBlock, error) {
	textOnly := true
	for _, part := range parts {
		if part.Type != "text" {
			textOnly = false
			break
		}
	}
	if textOnly {
		content := make([]llm.ContentBlock, 0, len(parts))
		for _, part := range parts {
			content = append(content, llm.TextBlock(part.Text))
		}
		return content, nil
	}
	store, ok := cordis.Get(r.ctx, attachment.Key)
	if !ok || store == nil {
		return nil, fmt.Errorf("subagent image prompt requires an attachment store")
	}
	admissionParts := make([]attachment.AttachmentAdmissionPart, 0, len(parts))
	for _, part := range parts {
		if part.Type == "text" {
			admissionParts = append(admissionParts, attachment.AttachmentAdmissionPart{Type: attachment.PartText, Text: part.Text})
			continue
		}
		name := part.Name
		var nameRef *string
		if name != "" {
			nameRef = &name
		}
		admissionParts = append(admissionParts, attachment.AttachmentAdmissionPart{
			Type: attachment.PartImage, MediaType: attachment.ImageMediaType(part.MediaType), Data: part.Data, Name: nameRef,
		})
	}
	admitted, err := attachment.AdmitPromptContent(store, admissionParts)
	if err != nil {
		return nil, err
	}
	blocks := make([]llm.ContentBlock, 0, len(admitted))
	for _, part := range admitted {
		switch part.Type {
		case attachment.PartText:
			blocks = append(blocks, llm.TextBlock(part.Text))
		case attachment.PartImage:
			if part.Image != nil {
				blocks = append(blocks, llm.ImageBlock(*part.Image))
			}
		case attachment.PartFile:
			if part.File != nil {
				blocks = append(blocks, llm.FileBlock(*part.File))
			}
		}
	}
	return blocks, nil
}

// interruptByUser is the Remote face of Interrupt, authorized on the target
// Session by the Gateway.
func (r *Runtime) interruptByUser(_ *gateway.Invocation, args InterruptArgs) (InterruptReceipt, error) {
	if err := validateControlRequest("subagent.interrupt", interruptViolations(args.ChildSessionID)); err != nil {
		return InterruptReceipt{}, err
	}
	if err := r.Interrupt(args.ChildSessionID, UserInterruptAuthority()); err != nil {
		return InterruptReceipt{}, gateway.NewRemoteError("gateway/internal",
			"subagent interrupt failed: "+renderError(err), map[string]any{})
	}
	return InterruptReceipt{Accepted: true}, nil
}

// selectModelByUser selects a local child's model under the caller's
// target-Session permission.
func (r *Runtime) selectModelByUser(invocation *gateway.Invocation, args requestArgs[SelectModelRequest]) (SelectModelReceipt, error) {
	request := args.Request
	signal := invocationSignal(invocation)
	if err := validateControlRequest("subagent.selectModel", selectModelViolations(request)); err != nil {
		return SelectModelReceipt{}, err
	}
	selection := agent.ModelSelection{
		Provider:        request.Provider,
		Model:           request.Model,
		ReasoningEffort: llm.ReasoningEffortID(request.ReasoningEffort),
	}
	if err := r.assertListedModel(selection); err != nil {
		return SelectModelReceipt{}, rejectModelSelection(err, request.ChildSessionID, signal)
	}
	selected, err := r.SelectModel(request.ChildSessionID, selection, UserInterruptAuthority(), signal)
	if err != nil {
		return SelectModelReceipt{}, rejectModelSelection(err, request.ChildSessionID, signal)
	}
	return SelectModelReceipt{Selected: selected}, nil
}

// assertListedModel refuses a user choice that the provider catalog does not
// list.
func (r *Runtime) assertListedModel(selection agent.ModelSelection) error {
	runtime, ok := cordis.Get(r.ctx, llm.Key)
	if !ok || runtime == nil {
		return NewSubagentError("cannot validate the selected subagent model because the LLM service is unavailable", CodeModelUnavailable, nil)
	}
	listed, err := runtime.IsModelInCatalog(selection.Provider, selection.Model)
	if err != nil {
		return err
	}
	if !listed {
		return NewSubagentError(
			"provider \""+selection.Provider+"\" does not list model \""+selection.Model+"\"", CodeModelUnavailable, nil)
	}
	return nil
}

// RegisterProvider registers a provider under its name. Registration is
// effect-scoped and HMR safe; removing a provider blocks new starts but does
// not revoke runs that were already returned to their holders.
func (r *Runtime) RegisterProvider(provider Provider) (func(), error) {
	name := provider.Name()
	_, hasStart := hasStarter(provider)
	_, hasPrepare := hasContinuable(provider)
	if !hasStart && !hasPrepare {
		return nil, NewSubagentError(
			"subagent provider \""+name+"\" must implement start or prepareContinuable", CodeUnsupportedCapability, nil)
	}
	// A duplicate name is the spec's typed refusal (DSH throws
	// DUPLICATE_PROVIDER from the registration effect); Go reports it as the
	// returned error so a failing row cannot panic the loader.
	r.providerMu.Lock()
	if _, duplicate := r.providers[name]; duplicate {
		r.providerMu.Unlock()
		return nil, NewSubagentError(
			"a subagent provider named \""+name+"\" is already registered", CodeDuplicateProvider, nil)
	}
	r.providers[name] = provider
	r.providerMu.Unlock()
	remove := func() {
		r.providerMu.Lock()
		if current, ok := r.providers[name]; ok && current == provider {
			delete(r.providers, name)
		}
		r.providerMu.Unlock()
	}
	disposer, err := r.ctx.EffectLabeled("subagents.registerProvider()", func() cordis.Effect {
		return cordis.Effect{func() {
			remove()
			r.emit(EventProviderRemoved, name, nil)
		}}
	})
	if err != nil {
		remove()
		return nil, err
	}
	// A throwing added-listener unwinds the registration, matching the
	// repository's fail-loud registration semantics.
	r.emit(EventProviderAdded, provider, nil)
	return disposer.Dispose, nil
}

// GetProvider looks up a provider by name.
func (r *Runtime) GetProvider(name string) (Provider, bool) {
	r.providerMu.Lock()
	defer r.providerMu.Unlock()
	provider, ok := r.providers[name]
	return provider, ok
}

// assertProviderCurrent requires a pending start to use the exact provider
// whose capabilities were checked.
func (r *Runtime) assertProviderCurrent(provider Provider) error {
	current, ok := r.GetProvider(provider.Name())
	if !ok || current != provider {
		return NewSubagentError(
			"subagent provider \""+provider.Name()+"\" changed during startup; retry the delegation",
			CodeProviderChanged, nil)
	}
	return nil
}

// expectProvider looks up a provider for dispatch or fails loud.
func (r *Runtime) expectProvider(name string) (Provider, error) {
	provider, ok := r.GetProvider(name)
	if !ok {
		return nil, NewSubagentError("no subagent provider registered for \""+name+"\"", CodeNoProvider, nil)
	}
	return provider, nil
}

// requireManager resolves the subagent manager or fails loud.
func (r *Runtime) requireManager() (*Manager, error) {
	r.managerMu.Lock()
	defer r.managerMu.Unlock()
	if r.manager == nil {
		return nil, NewSubagentError("continuable subagents require the agents service", CodeContinuationUnavailable, nil)
	}
	return r.manager, nil
}

// agents reads the live agent registry, if mounted.
func (r *Runtime) agents() *agent.AgentRegistry {
	registry, ok := cordis.Get(r.ctx, agent.Key)
	if !ok {
		return nil
	}
	return registry
}

// assertCapabilities rejects the first requested capability that the provider
// lacks.
func assertCapabilities(provider Provider, spec ActivationSpec) error {
	capabilities := provider.Capabilities()
	if spec.AgentPreset != "" && (!capabilities.AgentPreset || provider.InheritsParentContext()) {
		return NewSubagentError(
			"subagent provider \""+provider.Name()+"\" does not support independent agent preset selection",
			CodeUnsupportedCapability, nil)
	}
	type need struct {
		when bool
		cap  string
		have bool
	}
	for _, candidate := range []need{
		{spec.AgentOptions != nil, "agentOptions", capabilities.AgentOptions},
		{spec.OutputSchema != nil, "outputSchema", capabilities.OutputSchema},
		{spec.MaxDepth != nil, "depthLimit", capabilities.DepthLimit},
	} {
		if candidate.when && !candidate.have {
			return NewSubagentError(
				"subagent provider \""+provider.Name()+"\" does not support the \""+candidate.cap+"\" capability",
				CodeUnsupportedCapability, nil)
		}
	}
	return nil
}

// invocationSignal reads the invocation's cancellation context.
func invocationSignal(invocation *gateway.Invocation) context.Context {
	if invocation == nil || invocation.Signal == nil {
		return context.Background()
	}
	return invocation.Signal
}

// principalWire is one caller identity as the message source records it.
type principalWire struct {
	Kind string `json:"kind"`
}

// browserPromptSource builds the durable attribution of one browser prompt
// (DSH `BrowserPromptSource`), in DSH's literal member order.
func browserPromptSource(rpcID, clientTimeZone string, principal *principalWire) llm.MessageSource {
	w := newObjectWriter()
	w.field("kind", llm.SourceUser)
	w.field("rpcId", rpcID)
	if clientTimeZone != "" {
		w.field("clientTimeZone", clientTimeZone)
	}
	if principal != nil {
		encoded, err := json.Marshal(principal)
		if err == nil {
			w.raw("principal", encoded)
		}
	}
	encoded, _ := w.bytes()
	return llm.MessageSource{Kind: llm.SourceUser, Raw: encoded}
}

// isCanonicalClientTimeZone validates a browser-supplied IANA zone.
func isCanonicalClientTimeZone(value string) bool {
	_, ok := timeutil.CanonicalClientTimeZone(value)
	return ok
}

// registerRemote installs the three browser-facing Remote methods.
func registerRemote(ctx cordis.Context, runtime *Runtime) error {
	_, err := gateway.Register(ctx, subagentMethods...)
	return err
}

// subagentOf resolves the service owning one invocation of this package.
// The Gateway already refused the call when the service is absent.
func subagentOf(inv *gateway.Invocation) *Runtime {
	return gateway.MustReceiver[*Runtime](inv)
}

// subagentMethods is this package's static Remote surface, declared at
// package load (see packages/api/gateway/static.go).
var subagentMethods = []gateway.Method{
	gateway.Unary("subagents", "prompt",
		func(inv *gateway.Invocation, args requestArgs[PromptRequest]) (PromptReceipt, error) {
			return subagentOf(inv).Prompt(inv, args)
		},
		gateway.WithService(ServiceName), gateway.WithCancellation(),
		gateway.WithResources(map[string]gateway.ResourceReader{
			"session": func(args ...any) (any, error) {
				if len(args) == 0 {
					return nil, nil
				}
				if request, ok := args[0].(PromptRequest); ok {
					return request.ChildSessionID, nil
				}
				return nil, nil
			},
		})),
	gateway.Unary("subagents", "interruptByUser",
		func(inv *gateway.Invocation, args InterruptArgs) (InterruptReceipt, error) {
			return subagentOf(inv).interruptByUser(inv, args)
		},
		gateway.WithService(ServiceName),
		gateway.WithResources(map[string]gateway.ResourceReader{
			"session": func(args ...any) (any, error) {
				if len(args) == 0 {
					return nil, nil
				}
				if id, ok := args[0].(session.SessionID); ok {
					return id, nil
				}
				return nil, nil
			},
		})),
	gateway.Unary("subagents", "selectModelByUser",
		func(inv *gateway.Invocation, args requestArgs[SelectModelRequest]) (SelectModelReceipt, error) {
			return subagentOf(inv).selectModelByUser(inv, args)
		},
		gateway.WithService(ServiceName), gateway.WithCancellation(),
		gateway.WithResources(map[string]gateway.ResourceReader{
			"session": func(args ...any) (any, error) {
				if len(args) == 0 {
					return nil, nil
				}
				if request, ok := args[0].(SelectModelRequest); ok {
					return request.ChildSessionID, nil
				}
				return nil, nil
			},
		})),
}

func init() { gateway.Declare(PackageName, subagentMethods...) }
