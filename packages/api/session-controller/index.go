// Port of DSH packages/api/session-controller/src/index.ts.
//
// Host Session Remote owner: the `session` namespace's cold reads, explicit
// Agent commands and live control transport. This port implements the
// methods the first screen uses — `session/list`, `session/control` (stream)
// and `session/modelCatalog` — plus the `session` resource kind's default
// identity extraction. The remaining Remote methods of the namespace
// (`create`, `prompt`, `page`, ...) are listed in PARITY.md.

package sessioncontroller

import (
	"context"
	"fmt"
	"os"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/client/file-upload"
	filereference "github.com/zeokeel/zeokeel/packages/context/file-reference"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	agentdefaultmodel "github.com/zeokeel/zeokeel/packages/core/agent-default-model"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/fs/fs"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/session-query/session-query"
	"github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/typert/protocol"
	"github.com/zeokeel/zeokeel/packages/typert/registry"
	timeutil "github.com/zeokeel/zeokeel/packages/util/time"
	"github.com/zeokeel/zeokeel/packages/workspace/workspace"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the Cordis service key (`ctx.sessionController`) and the
// Remote method's owning service.
const ServiceName = "sessionController"

// Namespace is the Remote namespace (`ctx.remote.session`).
const Namespace = "session"

// Key resolves the controller.
var Key = cordis.NewServiceKey[*SessionController](ServiceName)

// DefaultListWorkSliceMs is DSH's `listWorkSliceMs` default.
const DefaultListWorkSliceMs = 16

// api-session events this owner publishes (DSH `declare module ... Events`).
const (
	// EventAPISessionAdded carries a SessionSummary: the Session became
	// visible or its Agent was created or disposed.
	EventAPISessionAdded = "api-session/added"
	// EventAPISessionRemoved carries the Session identity that left the live
	// Host registry.
	EventAPISessionRemoved = "api-session/removed"
	// EventAPISessionStatus carries (SessionId, running).
	EventAPISessionStatus = "api-session/status"
	// EventAPISessionActivity carries (SessionId, durable message time).
	EventAPISessionActivity = "api-session/activity"
	// EventAPISessionError carries (SessionId, user-safe failure chain).
	EventAPISessionError = "api-session/error"
)

// Config is DSH `SessionController.Config`.
var Config = schemastery.Object(
	schemastery.Field("nativeOpen", schemastery.Boolean()),
	schemastery.Field("listWorkSliceMs", schemastery.Natural().Min(1).Default(DefaultListWorkSliceMs)),
)

// Options is the decoded Config.
type Options struct {
	// NativeOpen overrides platform desktop-opener detection (nil = follow
	// the platform).
	NativeOpen *bool `json:"nativeOpen,omitempty"`
	// ListWorkSliceMs is the positive integral milliseconds of list work
	// before yielding between complete rows.
	ListWorkSliceMs int `json:"listWorkSliceMs"`
}

// ResolveConfig applies the schema defaults and validation to a raw config
// (DSH `SessionController.Config(config)`), rejecting a non-positive or
// non-integral work budget the way the schema does.
func ResolveConfig(value cordis.Value) (Options, error) {
	options, err := schemastery.Parse[Options](Config, value)
	if err != nil {
		return Options{}, err
	}
	if options.ListWorkSliceMs < 1 {
		return Options{}, fmt.Errorf("session-controller: listWorkSliceMs must be a positive integer")
	}
	return options, nil
}

// Plugin is the Loader row.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "session-controller" }

// Inject is DSH `static inject`, all thirteen services. Every one gates
// activation exactly as in DSH: when `workspaceRegistry` fails to start (e.g.
// the session root refuses an encoding mismatch) the controller stays pending
// and every `session/*` call answers `gateway/service-unavailable`, as DSH's
// does. The optional surfaces (the `/api/file` route, `skills/list`) are
// still mounted only when their own services — `connection`, `skills`,
// `workingDirectory` — are present.
func (*Plugin) Inject() []string {
	return []string{
		agentdefaultmodel.ServiceName,
		agent.ServiceName,
		attachment.ServiceName,
		fileupload.ServiceName,
		fs.ServiceName,
		llm.ServiceName,
		gateway.RemoteAccessServiceName,
		session.ServiceName,
		sessionprojection.ServiceName,
		sessionquery.ServiceName,
		registry.ServiceName,
		gateway.ServiceName,
		workspace.ServiceName,
	}
}

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate implements cordis.Plugin.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	options, err := ResolveConfig(value)
	if err != nil {
		return err
	}
	controller, err := NewSessionController(ctx, options)
	if err != nil {
		return err
	}
	if _, err := ctx.Provide(Key, controller); err != nil {
		return err
	}
	if _, err := gateway.Register(ctx, sessionMethods...); err != nil {
		return err
	}
	return nil
}

type listArgs struct {
	// Request is DSH's reserved empty list request (wire `_request`).
	Request SessionListRequest `remote:"_request"`
}

// requestArgs is the `request` business parameter every command and read
// method takes (DSH: one positional `request` argument).
type requestArgs[T any] struct {
	// Request is the method's request value.
	Request T `remote:"request"`
}

// searchArgs is the search request parameter.
type searchArgs struct {
	// Request is the literal message-content query.
	Request SessionSearchRequest `remote:"request"`
}

// SessionController is the Host service backing the `session` Remote
// namespace.
type SessionController struct {
	ctx cordis.Context

	options   Options
	listState *ApiSessionList
	control   *SessionControlController

	agents   *ApiSessionAgentController
	commands *SessionCommandController
	history  *HistoryController
	state    *StateController
	web      *WebController

	// desktop holds the native handoffs the desktop Remote methods call
	// (DSH `SessionControllerInternals`, defaulted to native-command).
	desktop desktopHooks

	// resolveObserved activates one prepared follow observation; nil = the
	// Session Agent controller. Tests substitute it to hold or fail a
	// background promotion (PARITY: the Go seam for DSH's
	// `vi.spyOn(agents, 'resolveObservedAgent')` in controller.host.spec.ts).
	resolveObserved func(*sessionquery.SessionObservation) ApiSessionAgentResult

	mu         sync.Mutex
	promotions map[*promotion]struct{}
}

// promotion is one in-flight background activation.
type promotion struct{ done chan struct{} }

// sessionControllerSeams are the construction-time test seams the specs drive;
// the zero value is production behaviour.
type sessionControllerSeams struct {
	// beforeListInit runs once at the start of the list owner's Initialize:
	// after the Assistant-stream listener exists, before the list projection
	// reader is registered.
	beforeListInit func()
}

// NewSessionController builds the controller and everything its
// `Service.init` composes, in DSH's order: the `session` resource kind, the
// live control transport, then the list owner (which registers the
// `imageLimits` projection reader), then the lifecycle publications.
func NewSessionController(ctx cordis.Context, options Options) (*SessionController, error) {
	return newSessionControllerWithSeams(ctx, options, sessionControllerSeams{})
}

// newSessionControllerWithSeams is NewSessionController with explicit test
// seams threaded to the pieces it composes.
func newSessionControllerWithSeams(
	ctx cordis.Context, options Options, seams sessionControllerSeams,
) (*SessionController, error) {
	c := &SessionController{
		ctx: ctx, options: options, promotions: map[*promotion]struct{}{},
		desktop: defaultDesktopHooks(ctx, options),
	}
	if _, err := gateway.RegisterResource(ctx, gateway.ResourceDeclaration{
		Kind:    SessionResourceKind,
		Resolve: ResolveSessionResource,
	}); err != nil {
		return nil, err
	}
	c.agents = NewApiSessionAgentController(ctx)
	if err := c.agents.Initialize(); err != nil {
		return nil, err
	}
	defaultCwd, err := os.Getwd()
	if err != nil {
		defaultCwd = "."
	}
	c.commands = NewSessionCommandController(ctx, c.agents, defaultCwd)
	// The file-upload service resolves a Session's Agent through this
	// controller so an upload always binds to the live Agent.
	if uploads, ok := cordis.Get(ctx, fileupload.Key); ok && uploads != nil {
		if _, err := uploads.RegisterAgentResolver(func(_ context.Context, sessionID string) (agent.Agent, error) {
			found := c.agents.ResolveAgent(session.SessionID(sessionID))
			if found.Error != nil {
				return nil, found.Error
			}
			return found.Agent, nil
		}); err != nil {
			return nil, err
		}
	}
	control, err := NewSessionControlController(ctx)
	if err != nil {
		return nil, err
	}
	c.control = control
	if _, err := ctx.EffectLabeled("session-controller.promotions", func() cordis.Effect {
		return cordis.Effect{func() { c.settlePromotions() }}
	}); err != nil {
		return nil, err
	}
	// Assistant-stream observation must be live before the list read yields.
	history, err := NewHistoryController(ctx)
	if err != nil {
		return nil, err
	}
	c.history = history
	c.state = NewStateController(ctx, history)
	c.web = NewWebController(ctx, history, c.promote)
	c.listState = NewApiSessionList(ctx, options.ListWorkSliceMs)
	c.listState.initializeBarrier = seams.beforeListInit
	if err := c.commands.Initialize(); err != nil {
		return nil, err
	}
	if err := c.listState.Initialize(); err != nil {
		return nil, err
	}
	if err := c.registerFileReferences(); err != nil {
		return nil, err
	}
	if err := c.registerMediaReferences(); err != nil {
		return nil, err
	}
	if err := c.registerSkillCatalog(); err != nil {
		return nil, err
	}
	// An archived Session, or a subagent descendant of one, runs no model step
	// until it is restored.
	if err := c.registerArchivedSessionGate(); err != nil {
		return nil, err
	}
	if err := c.publishLifecycle(); err != nil {
		return nil, err
	}
	return c, nil
}

// publishLifecycle forwards Session and Agent lifecycle to the
// `api-session/*` events list and status consumers listen to (DSH
// `Service.init`'s `ctx.on` block).
func (c *SessionController) publishLifecycle() error {
	if _, err := session.OnCreated(c.ctx, func(s *session.Session) error {
		summary, err := c.listState.SummaryFor(s)
		if err != nil {
			return err
		}
		c.ctx.Emit(EventAPISessionAdded, summary)
		return nil
	}); err != nil {
		return err
	}
	if _, err := session.OnDisposed(c.ctx, func(s *session.Session) {
		c.ctx.Emit(EventAPISessionRemoved, s.ID())
	}); err != nil {
		return err
	}
	publishAvailability := func(a agent.Agent) {
		sessions, ok := cordis.Get(c.ctx, session.Key)
		if !ok || sessions == nil {
			return
		}
		if live, found := sessions.Get(a.ID()); !found || live != a.Session() {
			return
		}
		summary, err := c.listState.SummaryFor(a.Session())
		if err != nil {
			return
		}
		c.ctx.Emit(EventAPISessionAdded, summary)
	}
	agents, ok := cordis.Get(c.ctx, agent.Key)
	if !ok || agents == nil {
		return nil
	}
	if _, err := agent.OnCreated(c.ctx, func(_ context.Context, payload agent.CreatedPayload) error {
		publishAvailability(payload.Agent)
		return nil
	}); err != nil {
		return err
	}
	if _, err := agent.OnDisposed(c.ctx, func(payload agent.DisposedPayload) error {
		publishAvailability(payload.Agent)
		return nil
	}); err != nil {
		return err
	}
	if _, err := agent.OnStatus(c.ctx, func(payload agent.StatusPayload) error {
		c.ctx.Emit(EventAPISessionStatus, payload.Agent.ID(), payload.Status == agent.StatusRunning)
		return nil
	}); err != nil {
		return err
	}
	if _, err := agent.OnError(c.ctx, func(payload agent.ErrorPayload) error {
		c.ctx.Emit(EventAPISessionError, payload.Agent.ID(), llm.ErrorChain(payload.Error))
		return nil
	}); err != nil {
		return err
	}
	if _, err := session.OnEvent(c.ctx, func(s *session.Session, event session.SessionEvent) {
		if event.Type != eventUserMessage {
			return
		}
		data, err := session.DecodeData[userMessageSource](event)
		if err != nil || data.Source.Kind != "user" {
			return
		}
		c.ctx.Emit(EventAPISessionActivity, s.ID(), event.Time)
	}); err != nil {
		return err
	}
	return nil
}

// eventUserMessage is the durable user prompt event type.
const eventUserMessage = "user/message"

// userMessageSource reads the message source of a `user/message` payload.
type userMessageSource struct {
	Source struct {
		Kind string `json:"kind"`
	} `json:"source"`
}

// List reads all visible Session rows without resuming an Agent.
func (c *SessionController) List(inv *gateway.Invocation, _ SessionListRequest) (SessionListValue, error) {
	items, err := c.listState.List(invocationSignal(inv))
	if err != nil {
		return SessionListValue{}, err
	}
	visible := make([]SessionSummary, 0, len(items))
	for _, item := range items {
		if c.allows(inv, item.SessionID) {
			visible = append(visible, item)
		}
	}
	return SessionListValue{Items: visible}, nil
}

// Control streams one complete live-control baseline followed by replacement
// frames, filtered by Session access.
func (c *SessionController) Control(inv *gateway.Invocation, yield func(SessionControlFrame) error) error {
	return c.control.Control(invocationSignal(inv), func(frame SessionControlFrame) error {
		switch value := frame.(type) {
		case SessionControlBaselineFrame:
			blocks := SessionProjectionBlocks{}
			for _, id := range value.Value.Projections.Keys() {
				if !c.allows(inv, id) {
					continue
				}
				block, _ := value.Value.Projections.Get(id)
				blocks.Set(id, block)
			}
			return yield(NewControlBaselineFrame(SessionControlBaseline{Projections: blocks}))
		case SessionControlProjectionFrame:
			if !c.allows(inv, value.SessionID) {
				return nil
			}
			return yield(value)
		default:
			return yield(frame)
		}
	})
}

// ModelCatalog describes every currently routable model for Host-generation
// selectors.
func (c *SessionController) ModelCatalog() (ModelCatalog, error) {
	defaults, err := c.defaultSelection()
	if err != nil {
		return ModelCatalog{}, err
	}
	return BuildModelCatalog(c.ctx, defaults)
}

// defaultSelection is `ctx.agentDefaultModel.currentSelection()`.
func (c *SessionController) defaultSelection() (ModelSelection, error) {
	service, ok := cordis.Get(c.ctx, agentdefaultmodel.Key)
	if !ok || service == nil {
		return ModelSelection{}, fmt.Errorf("session-controller: agentDefaultModel is unavailable")
	}
	selection := service.CurrentSelection()
	return ModelSelection{
		Provider:        selection.Provider,
		Model:           selection.Model,
		ReasoningEffort: string(selection.ReasoningEffort),
	}, nil
}

// allows is DSH `ctx.remoteAccess.allows({ kind: 'session', id })` for the
// invocation: true for the owner and outside a Remote call.
func (c *SessionController) allows(inv *gateway.Invocation, id session.SessionID) bool {
	service, ok := cordis.Get(c.ctx, gateway.RemoteAccessKey)
	if !ok || service == nil {
		return true
	}
	resource := gateway.RemoteAccessResource{Kind: "session", ID: string(id)}
	if allower, ok := service.(allower); ok {
		return allower.Allows(inv, resource)
	}
	principal := protocol.PrincipalOf(inv)
	if principal == nil {
		return true
	}
	decision := service.Decide(gateway.AccessRequest{
		Principal: *principal,
		Action:    inv.Request.Namespace + "/" + inv.Request.Method,
		Resources: []gateway.RemoteAccessResource{resource},
	})
	return decision.Kind == "allow"
}

// allower is the remote-access port's in-call filter (`Allows`).
type allower interface {
	Allows(invocation *gateway.Invocation, resource gateway.RemoteAccessResource) bool
}

// invocationSignal reads the cancellation signal of a Remote invocation.
func invocationSignal(inv *gateway.Invocation) context.Context {
	if inv == nil || inv.Signal == nil {
		return context.Background()
	}
	return inv.Signal
}

// promote requests background activation through the Session Agent
// controller; the task owns the observation lease.
func (c *SessionController) promote(observation *sessionquery.SessionObservation) {
	sessionID := observation.Header.ID
	task := &promotion{done: make(chan struct{})}
	c.mu.Lock()
	c.promotions[task] = struct{}{}
	c.mu.Unlock()
	go func() {
		defer close(task.done)
		found := c.resolveObservedAgent(observation)
		observation.Dispose()
		if found.Error != nil {
			c.ctx.Emit(EventAPISessionError, sessionID, errorText(found.Error))
		}
		c.mu.Lock()
		delete(c.promotions, task)
		c.mu.Unlock()
	}()
}

// resolveObservedAgent is promote's activation step: the substituted seam or
// the Session Agent controller.
func (c *SessionController) resolveObservedAgent(observation *sessionquery.SessionObservation) ApiSessionAgentResult {
	if c.resolveObserved != nil {
		return c.resolveObserved(observation)
	}
	return c.agents.ResolveObservedAgent(observation)
}

// settlePromotions waits for every admitted background activation.
func (c *SessionController) settlePromotions() {
	c.mu.Lock()
	tasks := make([]*promotion, 0, len(c.promotions))
	for task := range c.promotions {
		tasks = append(tasks, task)
	}
	c.mu.Unlock()
	for _, task := range tasks {
		<-task.done
	}
}

// ResolveAgent resolves or resumes one ordinary Session for another Host API
// domain.
func (c *SessionController) ResolveAgent(sessionID session.SessionID) ApiSessionAgentResult {
	return c.agents.ResolveAgent(sessionID)
}

// Search searches visible Session content without resuming an Agent.
func (c *SessionController) Search(inv *gateway.Invocation, request SessionSearchRequest) (SessionSearchValue, error) {
	result, err := c.listState.Search(request.Query, invocationSignal(inv))
	if err != nil {
		return SessionSearchValue{}, err
	}
	items := make([]SessionSearchItem, 0, len(result.Items))
	for _, item := range result.Items {
		if c.allows(inv, item.SessionID) {
			items = append(items, item)
		}
	}
	result.Items = items
	return result, nil
}

// Create creates one ordinary Session for a new conversation.
func (c *SessionController) Create(_ *gateway.Invocation, request SessionCreateRequest) (SessionCreateValue, error) {
	return c.commands.Create(request)
}

// SelectModel selects one Session-local model after explicitly resuming the
// Session; the default is saved in the background.
func (c *SessionController) SelectModel(_ *gateway.Invocation, request SessionSelectModelRequest) (SessionSelectModelValue, error) {
	return c.commands.SelectModel(request)
}

// InitializeDefaultModel makes the default an account model after login when
// no provider API key is configured.
func (c *SessionController) InitializeDefaultModel(_ *gateway.Invocation) error {
	const provider = "deepseek-account"
	configured, err := hasProviderAPIKey(c.ctx)
	if err != nil {
		return err
	}
	if configured {
		return nil
	}
	catalog, err := c.ModelCatalog()
	if err != nil {
		return err
	}
	var models []ModelCatalogModel
	for _, group := range catalog.Groups {
		if group.ID == provider {
			models = group.Models
			break
		}
	}
	if len(models) == 0 {
		return gateway.NewRemoteError("session/provider-models-unavailable",
			fmt.Sprintf("provider %q has no available models", provider), map[string]any{"provider": provider})
	}
	model := models[0]
	defaults, ok := cordis.Get(c.ctx, agentdefaultmodel.Key)
	if !ok || defaults == nil {
		return gateway.NewRemoteError("gateway/internal", "agentDefaultModel is unavailable", map[string]any{})
	}
	saved := defaults.CurrentSelection()
	if saved.Provider == provider {
		for _, listed := range models {
			if listed.ID == saved.Model {
				return nil
			}
		}
	}
	selection := agent.ModelSelection{Provider: provider, Model: model.ID}
	if model.Reasoning != nil && model.Reasoning.DefaultEffort != "" {
		selection.ReasoningEffort = llm.ReasoningEffortID(model.Reasoning.DefaultEffort)
	}
	return defaults.SaveSelection(selection)
}

// Rename renames one Session after explicitly resuming it.
func (c *SessionController) Rename(_ *gateway.Invocation, request SessionRenameRequest) (SessionRenameValue, error) {
	return c.commands.Rename(request)
}

// Fork forks one cold-readable exact event prefix into a new Session.
func (c *SessionController) Fork(_ *gateway.Invocation, request SessionForkRequest) (SessionForkValue, error) {
	return c.commands.Fork(request)
}

// Prompt admits one prompt after explicitly resuming its Session.
func (c *SessionController) Prompt(inv *gateway.Invocation, request SessionPromptRequest) (SessionPromptValue, error) {
	signal := invocationSignal(inv)
	if err := aborted(signal); err != nil {
		return SessionPromptValue{}, err
	}
	// The prompt parameter's strict descriptor (required `mode`, its two-value
	// enum, the content vocabulary) is enforced here: a value outside it is a
	// boundary failure, the same class DSH's gateway reports.
	if err := ValidatePromptRequest(request); err != nil {
		return SessionPromptValue{}, gateway.NewRemoteError("gateway/arguments-invalid", err.Error(), map[string]any{})
	}
	if len(request.Content) > 0 && !HasPromptContent(request.Content) {
		return SessionPromptValue{}, gateway.NewRemoteError("gateway/bad-request",
			"prompt content must include non-whitespace text or an attachment", map[string]any{})
	}
	kind := llm.SourceUser
	if len(request.Content) == 0 {
		kind = "retry"
	}
	// DSH normalizes the caller's zone before recording it: an unusable name is
	// its own refusal, and an alias is stored under the canonical identity a
	// later reader derives.
	clientTimeZone := request.ClientTimeZone
	if clientTimeZone != "" {
		canonical, ok := timeutil.CanonicalClientTimeZone(clientTimeZone)
		if !ok {
			return SessionPromptValue{}, gateway.NewRemoteError("session/invalid-time-zone",
				"clientTimeZone must be UTC or a valid IANA Area/Location name",
				map[string]any{"value": clientTimeZone})
		}
		clientTimeZone = canonical
	}
	var principal *principalWire
	if inv != nil {
		if caller := protocol.PrincipalOf(inv); caller != nil {
			principal = &principalWire{Kind: caller.Kind}
		}
	}
	source := buildUserMessageSource(kind, request.RequestID, clientTimeZone, principal)
	return c.commands.Prompt(request, source)
}

// Attachment reads one image from the attachment store after gateway
// authorization.
func (c *SessionController) Attachment(_ *gateway.Invocation, request SessionAttachmentRequest) (SessionAttachmentValue, error) {
	return c.commands.Attachment(request)
}

// UpdateQueue mutates one still-pending queue occurrence.
func (c *SessionController) UpdateQueue(_ *gateway.Invocation, request SessionUpdateQueueRequest) (SessionUpdateQueueValue, error) {
	return c.commands.UpdateQueue(request)
}

// Cancel cancels one active Agent turn without dropping its pending inbox.
func (c *SessionController) Cancel(_ *gateway.Invocation, request SessionCancelRequest) (SessionCancelValue, error) {
	return c.commands.Cancel(request)
}

// Page reads one cold-safe, message-aligned Session history page.
func (c *SessionController) Page(inv *gateway.Invocation, request SessionPageRequest) (SessionEventsPage, error) {
	return c.history.Events(request, invocationSignal(inv))
}

// ObserveEvent subscribes to Session events without reading a snapshot.
func (c *SessionController) ObserveEvent(
	inv *gateway.Invocation,
	request SessionObserveEventRequest,
	yield func(SessionEventFrame) error,
) error {
	// The address arm is a boundary contract for every method that carries it.
	if err := ValidateAddress(request.Address); err != nil {
		return err
	}
	return c.history.ObserveEvent(request, invocationSignal(inv), yield)
}

// ObserveProjections subscribes to Session projection changes.
func (c *SessionController) ObserveProjections(
	inv *gateway.Invocation,
	request SessionProjectionsRequest,
	yield func(SessionProjectionFrame) error,
) error {
	return c.history.ObserveProjections(request, invocationSignal(inv), yield)
}

// Projections reads exact projections, returning cached hints only when
// migration is required.
func (c *SessionController) Projections(inv *gateway.Invocation, request SessionProjectionsRequest) (any, error) {
	return c.history.Projections(request, invocationSignal(inv))
}

// State reads passive Session state.
func (c *SessionController) State(inv *gateway.Invocation, request SessionStateRequest) (SessionState, error) {
	return c.state.State(request, invocationSignal(inv))
}

// ObserveState subscribes to complete Session state replacements.
func (c *SessionController) ObserveState(
	inv *gateway.Invocation,
	request SessionStateRequest,
	yield func(SessionState) error,
) error {
	return c.state.ObserveState(request, invocationSignal(inv), yield)
}

// Wait waits for Session quiescence or pending input with bounded assistant
// output.
func (c *SessionController) Wait(inv *gateway.Invocation, request SessionWaitRequest) (SessionWaitValue, error) {
	return c.state.Wait(request, invocationSignal(inv))
}

// Follow follows one Session log from its opening or resume cursor.
func (c *SessionController) Follow(
	inv *gateway.Invocation,
	request SessionFollowRequest,
	yield func(any) error,
) error {
	if err := ValidateAddress(request.Address); err != nil {
		return err
	}
	return c.web.Follow(request, invocationSignal(inv), yield)
}

// serviceSessionFileReferences is DSH's `sessionFileReferences` service: the
// Host owner of the `fileReferences` Remote namespace.
const serviceSessionFileReferences = "sessionFileReferences"

// SessionFileReferences is DSH's SessionFileReferences: the Host service
// backing `ctx.remote.fileReferences` over the composed provider.
type SessionFileReferences struct {
	provider filereference.FileReferenceService
}

// SessionFileReferencesKey resolves the `sessionFileReferences` service.
var SessionFileReferencesKey = cordis.NewServiceKey[*SessionFileReferences](serviceSessionFileReferences)

// List lists file and directory candidates for one Agent's working directory.
func (s *SessionFileReferences) List(
	signal context.Context, agent agent.Agent, query string,
) ([]filereference.FileReferenceCandidate, error) {
	return s.provider.List(signal, agent, query)
}

// fileReferenceArgs is the `fileReferences/list` parameter list: the target
// Agent resolved from the Session identity, then the path text.
type fileReferenceArgs struct {
	// Agent is the lookup-resolved Agent (wire `agentId`).
	Agent agent.Agent `remote:"agent,lookup"`
	// Query is the path text following `@` or `@"`.
	Query string `remote:"query"`
}

// registerFileReferences contributes the `fileReferences` namespace when the
// composed file-reference provider is available (DSH
// `ctx.plugin(SessionFileReferences)`; it injects `fileReferences`).
func (c *SessionController) registerFileReferences() error {
	provider, ok := cordis.Get(c.ctx, filereference.Key)
	if !ok || provider == nil {
		return nil
	}
	service := &SessionFileReferences{provider: provider}
	if _, err := c.ctx.Provide(SessionFileReferencesKey, service); err != nil {
		return err
	}
	_, err := gateway.Register(c.ctx, fileReferenceMethods...)
	return err
}
