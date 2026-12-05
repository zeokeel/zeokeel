// Port of DSH packages/api/session-controller/src/agent.ts.
//
// Agent activation, composition and initial model route owned by API Session:
// explicit resume with concurrent-resume deduplication, blank-Session reuse
// for a new conversation, and the preset/meta composition both paths share.

package sessioncontroller

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	agentdefaultmodel "github.com/zeokeel/zeokeel/packages/core/agent-default-model"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/fs/fs"
	agentpresetregistry "github.com/zeokeel/zeokeel/packages/preset/agent-preset-registry"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
)

// ApiSessionNotFound is a cold Session identity absent from persistence.
type ApiSessionNotFound struct{ SessionID session.SessionID }

func (e *ApiSessionNotFound) Error() string {
	return fmt.Sprintf("session %q not found", e.SessionID)
}

// ApiSessionSubagentOwnership is a Session identity whose lifecycle belongs to
// subagent routing.
type ApiSessionSubagentOwnership struct{ SessionID session.SessionID }

func (e *ApiSessionSubagentOwnership) Error() string {
	return fmt.Sprintf("session %q is a subagent session; use subagent delivery", e.SessionID)
}

// ApiSessionCwdConflict is an explicit-id creation that tried to adopt a
// Session under another cwd.
type ApiSessionCwdConflict struct {
	SessionID    session.SessionID
	RequestedCwd string
	ExistingCwd  string
}

func (e *ApiSessionCwdConflict) Error() string {
	if e.ExistingCwd == "" {
		return fmt.Sprintf("session %q records no cwd and cannot be adopted for %q", e.SessionID, e.RequestedCwd)
	}
	return fmt.Sprintf("session %q belongs to %q, not %q", e.SessionID, e.ExistingCwd, e.RequestedCwd)
}

// ApiSessionPresetConflict is reuse of a Session that named an Agent preset
// while the deployment composes no preset roster.
type ApiSessionPresetConflict struct {
	SessionID       session.SessionID
	RequestedPreset string
}

func (e *ApiSessionPresetConflict) Error() string {
	return fmt.Sprintf(
		"the deployment composes no agent preset roster, so session %q cannot run preset %q",
		e.SessionID, e.RequestedPreset)
}

// ApiSessionStartedSinceObserved is a blank Session chosen for reuse that
// started a turn before this Host acquired its writer.
type ApiSessionStartedSinceObserved struct{}

func (*ApiSessionStartedSinceObserved) Error() string {
	return "the reused session started a turn before the writer was acquired"
}

// ApiSessionCreateRequest is the placement and Agent preset for one Session
// created for a new conversation (DSH `ApiSessionCreateRequest`).
type ApiSessionCreateRequest struct {
	// SessionID is the blank Session to reuse, or the identity of a new
	// Session when none is stored under it ("" = mint one).
	SessionID session.SessionID
	// Cwd is the directory the Session owns.
	Cwd string
	// AgentPreset is the preset the Session runs ("" = the configured
	// default).
	AgentPreset string
	// Reusable is the caller-owned placement rule.
	Reusable func(sessionID session.SessionID) bool
}

// ApiSessionCreated is the Session one creation request created or reused.
type ApiSessionCreated struct {
	// Agent is the live Agent of the Session.
	Agent agent.Agent
	// AgentPreset is the preset the Session ran when the request finished
	// ("" = no roster).
	AgentPreset string
}

// apiSessionComposition is the resolved preset and pre-publication setup.
type apiSessionComposition struct {
	agentPreset string
	setup       agent.AgentSetup
}

// apiSessionAgentError is a stable Session-domain failure
// (DSH `ApiSessionAgentError`).
type apiSessionAgentError = *gateway.RemoteError

// ApiSessionAgentResult is the outcome of resolving one Session identity to
// its live Agent: either Agent or Error.
type ApiSessionAgentResult struct {
	Agent agent.Agent
	Error apiSessionAgentError
}

// HasApiSessionSubagentOwner reports whether subagent routing owns the
// Session identity (DSH `hasApiSessionSubagentOwner`).
func HasApiSessionSubagentOwner(h session.SessionHeader) bool {
	return h.Origin == session.OriginSubagent
}

// apiSessionSubagentOwnershipError is the stable caller-facing subagent
// ownership rejection.
func apiSessionSubagentOwnershipError(sessionID session.SessionID) apiSessionAgentError {
	return gateway.NewRemoteError(
		"session/agent-busy",
		fmt.Sprintf("session %q is owned by subagent routing", sessionID),
		map[string]any{"reason": "use subagent delivery for this child session"},
	)
}

// resumePromise is one in-flight resume shared by every concurrent waiter.
type resumePromise struct {
	done  chan struct{}
	agent agent.Agent
	err   error
}

// claimChain is one per-Session serialization chain for creates.
type claimChain struct {
	mu sync.Mutex
}

// ApiSessionAgentController owns every operation that may create, resume or
// configure a Web Agent (DSH `ApiSessionAgentController`).
type ApiSessionAgentController struct {
	ctx cordis.Context

	mu       sync.Mutex
	resumes  map[session.SessionID]*resumePromise
	claims   map[session.SessionID]*claimChain
	admitter map[agent.Agent]*admissionChain

	// resolvePreset reads one preset's current metadata; nil = the composed
	// `agentPresets` registry. Tests substitute it to hold one resolution
	// (PARITY: the Go seam for the spec's `resolving` pair in
	// session-presets.host.spec.ts, which makes one preset's resolution wait
	// while a later request arrives).
	resolvePreset func(string) (agentpresetregistry.AgentPreset, error)

	// selectPreset rebinds one live blank Agent to the requested preset;
	// nil = the composed `agentPresets` registry. Tests substitute it to answer
	// a preset switch the registry refuses (PARITY: the Go seam for DSH's
	// `vi.spyOn(ctx.agentPresets, 'select')` in
	// session-presets.host.spec.ts, whose `locked` option answers
	// `agent-preset/locked` without a race).
	selectPreset func(agent.Agent, string) (string, error)
}

// admissionChain serializes image admission and model selection per Agent.
type admissionChain struct {
	mu   sync.Mutex
	tail chan struct{}
}

// NewApiSessionAgentController builds the controller.
func NewApiSessionAgentController(ctx cordis.Context) *ApiSessionAgentController {
	return &ApiSessionAgentController{
		ctx:      ctx,
		resumes:  map[session.SessionID]*resumePromise{},
		claims:   map[session.SessionID]*claimChain{},
		admitter: map[agent.Agent]*admissionChain{},
	}
}

// Initialize prepares Agent activation for the Remote surface: the `agent` and
// `session` typert lookups resolve through this controller's resume path, so a
// Remote method that declares one of them addresses a cold Session by id and
// gets the resumed Agent (DSH `ApiSessionAgentController.initialize`).
//
// The owning packages keep their providers (`core/agent` owns `agent`,
// `core/session` owns `session`): this layers only the resolver, which the
// gateway applies on every resolution, so a live Agent still resolves through
// the same call. The `agent` scoped Context is not layered — no Remote method
// this build registers is scoped (`gateway.WithScope`), so nothing would read
// it; add `gateway.ConfigureContext(...)` here with the first scoped method.
func (c *ApiSessionAgentController) Initialize() error {
	if _, err := gateway.ConfigureLookup(c.ctx, agent.AgentLookup.Key, c.resolveLookupAgent); err != nil {
		return err
	}
	_, err := gateway.ConfigureLookup(c.ctx, session.SessionLookup.Key, c.resolveLookupSession)
	return err
}

// resolveLookupAgent resolves one lookup identity to its live Agent, resuming a
// cold Session (DSH `initialize`'s `agent` resolver). A failure leaves as the
// stable Session-domain RemoteError, so the gateway reports `session/not-found`
// or `session/agent-busy` instead of a generic lookup failure.
func (c *ApiSessionAgentController) resolveLookupAgent(_ context.Context, identity any) (any, error) {
	id, ok := wireSessionID(identity)
	if !ok {
		return nil, nil
	}
	found := c.ResolveAgent(session.SessionID(id))
	if found.Error != nil {
		return nil, found.Error
	}
	return found.Agent, nil
}

// resolveLookupSession is the `session` half of the same resolution: the
// resumed Agent's Session, shared with the `agent` half instead of resuming
// twice.
func (c *ApiSessionAgentController) resolveLookupSession(ctx context.Context, identity any) (any, error) {
	resolved, err := c.resolveLookupAgent(ctx, identity)
	if err != nil || resolved == nil {
		return nil, err
	}
	resumed, ok := resolved.(agent.Agent)
	if !ok {
		return nil, nil
	}
	return resumed.Session(), nil
}

// wireSessionID reads the Session identity a lookup resolver receives: the
// wire value the gateway decodes (its raw JSON form) or an already-decoded
// string (DSH's `sessionId: SessionId`). False for any other shape.
func wireSessionID(identity any) (string, bool) {
	switch value := identity.(type) {
	case string:
		return value, true
	case session.SessionID:
		return string(value), true
	case json.RawMessage:
		var id string
		if json.Unmarshal(value, &id) == nil {
			return id, true
		}
	}
	return "", false
}

// ResolveAgent resolves or resumes one ordinary Session, deduplicating
// concurrent resumes.
func (c *ApiSessionAgentController) ResolveAgent(sessionID session.SessionID) ApiSessionAgentResult {
	return c.resolve(sessionID, nil)
}

// ResolveObservedAgent resolves one ordinary Session from an already-retained
// exact observation.
func (c *ApiSessionAgentController) ResolveObservedAgent(observation *sessionquery.SessionObservation) ApiSessionAgentResult {
	return c.resolve(observation.Header.ID, observation)
}

func (c *ApiSessionAgentController) resolve(
	sessionID session.SessionID,
	observation *sessionquery.SessionObservation,
) ApiSessionAgentResult {
	if live, ok := c.liveAgent(sessionID); ok {
		return live
	}
	if attached, ok := sessionsOf(c.ctx).Get(sessionID); ok && HasApiSessionSubagentOwner(attached.Header()) {
		return ApiSessionAgentResult{Error: apiSessionSubagentOwnershipError(sessionID)}
	}
	promise, err := c.sharedResume(sessionID, observation)
	if err != nil {
		return c.resumeFailure(sessionID, err)
	}
	if promise.err != nil {
		return c.resumeFailure(sessionID, promise.err)
	}
	// A shared resume can publish an identity that subagent routing adopts
	// before every waiter observes it; apply the live ownership policy again.
	if published, ok := c.liveAgent(sessionID); ok {
		return published
	}
	return ApiSessionAgentResult{Agent: promise.agent}
}

// sharedResume returns the in-flight resume for sessionID, starting it when
// no other caller holds one.
func (c *ApiSessionAgentController) sharedResume(
	sessionID session.SessionID,
	observation *sessionquery.SessionObservation,
) (*resumePromise, error) {
	c.mu.Lock()
	if existing, ok := c.resumes[sessionID]; ok {
		c.mu.Unlock()
		<-existing.done
		return existing, nil
	}
	promise := &resumePromise{done: make(chan struct{})}
	c.resumes[sessionID] = promise
	c.mu.Unlock()
	func() {
		defer func() {
			c.mu.Lock()
			if c.resumes[sessionID] == promise {
				delete(c.resumes, sessionID)
			}
			c.mu.Unlock()
			close(promise.done)
		}()
		promise.agent, promise.err = c.resume(sessionID, observation)
	}()
	return promise, nil
}

// resumeFailure maps one resume failure to its stable Session-domain error.
func (c *ApiSessionAgentController) resumeFailure(sessionID session.SessionID, err error) ApiSessionAgentResult {
	var notFound *ApiSessionNotFound
	if errors.As(err, &notFound) {
		return ApiSessionAgentResult{Error: gateway.NewRemoteError("session/not-found", notFound.Error(),
			map[string]any{"sessionId": string(sessionID)})}
	}
	var ownership *ApiSessionSubagentOwnership
	if errors.As(err, &ownership) {
		return ApiSessionAgentResult{Error: apiSessionSubagentOwnershipError(ownership.SessionID)}
	}
	if live, ok := c.liveAgent(sessionID); ok {
		return live
	}
	if raced, ok := sessionsOf(c.ctx).Get(sessionID); ok && HasApiSessionSubagentOwner(raced.Header()) {
		return ApiSessionAgentResult{Error: apiSessionSubagentOwnershipError(sessionID)}
	}
	var owned *sessionpersistence.SessionAlreadyOwnedError
	if errors.As(err, &owned) {
		return ApiSessionAgentResult{Error: gateway.NewRemoteError("session/writer-held", err.Error(),
			map[string]any{"sessionId": string(sessionID)})}
	}
	return ApiSessionAgentResult{Error: gateway.NewRemoteError(
		"gateway/internal", fmt.Sprintf("resume failed for session %q: %v", sessionID, err), map[string]any{})}
}

// CreateSession creates a Session for a new conversation, reusing the named
// blank Session while it is still reusable.
func (c *ApiSessionAgentController) CreateSession(request ApiSessionCreateRequest) (ApiSessionCreated, error) {
	if request.SessionID == "" {
		composition, err := c.ComposeAgent(request.AgentPreset)
		if err != nil {
			return ApiSessionCreated{}, err
		}
		created, err := c.createMinted(request.Cwd, composition)
		if err != nil {
			return ApiSessionCreated{}, err
		}
		return c.created(created), nil
	}
	named := request.SessionID
	var result ApiSessionCreated
	err := c.inOrder(named, func() error {
		created, err := c.claim(named, request)
		if err != nil {
			return err
		}
		result = c.created(created)
		return nil
	})
	if err != nil {
		return ApiSessionCreated{}, err
	}
	return result, nil
}

// PresetForSession reads the current Agent preset from the Session projection
// ("" = none).
func (c *ApiSessionAgentController) PresetForSession(s *session.Session) string {
	presets, ok := c.presets()
	if !ok {
		return ""
	}
	if id := presets.PresetForSession(s); id != nil {
		return *id
	}
	return ""
}

// SerializeImageAdmission serializes image admission and model selection for
// one Agent.
func (c *ApiSessionAgentController) SerializeImageAdmission(target agent.Agent, operation func() error) error {
	c.mu.Lock()
	chain, ok := c.admitter[target]
	if !ok {
		chain = &admissionChain{}
		c.admitter[target] = chain
	}
	c.mu.Unlock()
	chain.mu.Lock()
	defer chain.mu.Unlock()
	return operation()
}

// ComposeAgent resolves the preset id and pre-publication Agent setup for a
// create or resume.
func (c *ApiSessionAgentController) ComposeAgent(presetID string) (apiSessionComposition, error) {
	presets, ok := c.presets()
	if !ok {
		return apiSessionComposition{setup: func(agentCtx cordis.Context, _ agent.Agent) (agent.AgentSetupCommit, error) {
			if _, err := agent.InstallModelSelection(agentCtx); err != nil {
				return nil, err
			}
			return nil, nil
		}}, nil
	}
	preset, err := c.resolveFor(presetID)
	if err != nil {
		return apiSessionComposition{}, err
	}
	return apiSessionComposition{
		agentPreset: preset.ID,
		setup: func(agentCtx cordis.Context, _ agent.Agent) (agent.AgentSetupCommit, error) {
			if _, err := agent.InstallModelSelection(agentCtx); err != nil {
				return nil, err
			}
			_, err := presets.Mount(agentCtx, preset.ID)
			return nil, err
		},
	}, nil
}

// PresetForObservation reads the current Agent preset from an all-projections
// observation.
func (c *ApiSessionAgentController) PresetForObservation(observation *sessionquery.SessionObservation) (string, error) {
	if observation.Projections == nil {
		return "", fmt.Errorf("api-session: Agent activation requires a projected Session observation")
	}
	if value, ok := observation.Projections.Values[agentPresetProjectionKey]; ok {
		if id, ok := value.(string); ok && id != "" {
			return id, nil
		}
	}
	return "", nil
}

// agentPresetProjectionKey is the `agentPreset` Session projection key.
const agentPresetProjectionKey = "agentPreset"

func (c *ApiSessionAgentController) liveAgent(sessionID session.SessionID) (ApiSessionAgentResult, bool) {
	registry, ok := cordis.Get(c.ctx, agent.Key)
	if !ok || registry == nil {
		return ApiSessionAgentResult{}, false
	}
	live, found := registry.Get(sessionID)
	if !found {
		return ApiSessionAgentResult{}, false
	}
	if HasApiSessionSubagentOwner(live.Session().Header()) {
		return ApiSessionAgentResult{Error: apiSessionSubagentOwnershipError(sessionID)}, true
	}
	return ApiSessionAgentResult{Agent: live}, true
}

func (c *ApiSessionAgentController) resume(
	sessionID session.SessionID,
	supplied *sessionquery.SessionObservation,
) (agent.Agent, error) {
	if supplied != nil {
		return c.resumeObserved(sessionID, supplied)
	}
	query, ok := cordis.Get(c.ctx, sessionquery.Key)
	if !ok || query == nil {
		return nil, fmt.Errorf("session-controller: sessionQuery service is unavailable")
	}
	observation, err := query.ObserveSession(sessionID, sessionquery.SessionObservationOptions{})
	if err != nil {
		var queryError *sessionquery.SessionQueryError
		if errors.As(err, &queryError) && queryError.Code == sessionquery.CodeSessionNotFound {
			return nil, &ApiSessionNotFound{SessionID: sessionID}
		}
		return nil, err
	}
	defer observation.Dispose()
	return c.resumeObserved(sessionID, observation)
}

func (c *ApiSessionAgentController) resumeObserved(
	sessionID session.SessionID,
	observation *sessionquery.SessionObservation,
) (agent.Agent, error) {
	if observation.Header.ID != sessionID || observation.Header.Cwd == "" {
		return nil, &ApiSessionNotFound{SessionID: sessionID}
	}
	if HasApiSessionSubagentOwner(observation.Header) {
		return nil, &ApiSessionSubagentOwnership{SessionID: sessionID}
	}
	preset, err := c.PresetForObservation(observation)
	if err != nil {
		return nil, err
	}
	composition, err := c.ComposeAgent(preset)
	if err != nil {
		return nil, err
	}
	if published, ok := sessionsOf(c.ctx).Get(sessionID); ok && HasApiSessionSubagentOwner(published.Header()) {
		return nil, &ApiSessionSubagentOwnership{SessionID: sessionID}
	}
	registry, ok := cordis.Get(c.ctx, agent.Key)
	if !ok || registry == nil {
		return nil, fmt.Errorf("session-controller: agents service is unavailable")
	}
	handle, err := registry.Resume(c.ctx, agent.ResumeAgentOptions{
		ResumeSessionID: sessionID,
		AgentOptions:    c.agentOptions(),
		Setup:           composition.setup,
	})
	if err != nil {
		return nil, err
	}
	return handle.Agent, nil
}

// inOrder serializes operations naming one Session identity in arrival order.
func (c *ApiSessionAgentController) inOrder(sessionID session.SessionID, operation func() error) error {
	c.mu.Lock()
	previous, ok := c.claims[sessionID]
	if !ok {
		previous = &claimChain{}
		c.claims[sessionID] = previous
	}
	c.mu.Unlock()
	previous.mu.Lock()
	defer previous.mu.Unlock()
	return operation()
}

// claim returns the reused Session, a new Session under sessionID when none is
// stored, or a new Session under a minted identity.
func (c *ApiSessionAgentController) claim(sessionID session.SessionID, request ApiSessionCreateRequest) (agent.Agent, error) {
	sessions := sessionsOf(c.ctx)
	if attached, ok := sessions.Get(sessionID); ok && HasApiSessionSubagentOwner(attached.Header()) {
		return nil, &ApiSessionSubagentOwnership{SessionID: sessionID}
	}
	if registry, ok := cordis.Get(c.ctx, agent.Key); ok && registry != nil {
		if live, found := registry.Get(sessionID); found {
			names, err := c.namesDirectory(live.Session().Header().Cwd, request.Cwd)
			if err != nil {
				return nil, err
			}
			if !names {
				return nil, &ApiSessionCwdConflict{
					SessionID: live.ID(), RequestedCwd: request.Cwd, ExistingCwd: live.Session().Header().Cwd,
				}
			}
			composition, err := c.ComposeAgent(request.AgentPreset)
			if err != nil {
				return nil, err
			}
			reused, err := c.reuseLive(live, request, composition)
			if err != nil {
				return nil, err
			}
			if reused != nil {
				return reused, nil
			}
			return c.createMinted(request.Cwd, composition)
		}
	}
	query, ok := cordis.Get(c.ctx, sessionquery.Key)
	if !ok || query == nil {
		return nil, fmt.Errorf("session-controller: sessionQuery service is unavailable")
	}
	observation, err := query.ObserveSession(sessionID, sessionquery.SessionObservationOptions{})
	if err != nil {
		var queryError *sessionquery.SessionQueryError
		if !errors.As(err, &queryError) || queryError.Code != sessionquery.CodeSessionNotFound {
			return nil, err
		}
		composition, composeErr := c.ComposeAgent(request.AgentPreset)
		if composeErr != nil {
			return nil, composeErr
		}
		return c.createAgent(sessionID, request.Cwd, composition)
	}
	names, err := c.namesDirectory(observation.Header.Cwd, request.Cwd)
	reusable := false
	subagent := HasApiSessionSubagentOwner(observation.Header)
	hasTurnStart := false
	for _, event := range observation.Events() {
		if event.Type == "turn/start" {
			hasTurnStart = true
			break
		}
	}
	observation.Dispose()
	if err != nil {
		return nil, err
	}
	if subagent {
		return nil, &ApiSessionSubagentOwnership{SessionID: sessionID}
	}
	if !names {
		return nil, &ApiSessionCwdConflict{SessionID: sessionID, RequestedCwd: request.Cwd, ExistingCwd: observation.Header.Cwd}
	}
	reusable = request.Reusable(sessionID) && !hasTurnStart
	composition, err := c.ComposeAgent(request.AgentPreset)
	if err != nil {
		return nil, err
	}
	if !reusable {
		return c.createMinted(request.Cwd, composition)
	}
	if err := c.assertPresetApplicable(sessionID, request.AgentPreset); err != nil {
		return nil, err
	}
	registry, ok := cordis.Get(c.ctx, agent.Key)
	if !ok || registry == nil {
		return nil, fmt.Errorf("session-controller: agents service is unavailable")
	}
	handle, err := registry.Resume(c.ctx, agent.ResumeAgentOptions{
		ResumeSessionID: sessionID,
		AgentOptions:    c.agentOptions(),
		Setup:           c.reuseSetup(composition),
	})
	if err == nil {
		return handle.Agent, nil
	}
	var started *ApiSessionStartedSinceObserved
	if errors.As(err, &started) {
		return c.createMinted(request.Cwd, composition)
	}
	var owned *sessionpersistence.SessionAlreadyOwnedError
	if !errors.As(err, &owned) {
		return nil, err
	}
	// Another resume in this process may hold the writer for the Agent it
	// published.
	if _, found := registry.Get(sessionID); !found {
		return c.createMinted(request.Cwd, composition)
	}
	return c.claim(sessionID, request)
}

// reuseLive returns the live blank Session under the requested preset, or nil
// when it cannot be reused.
func (c *ApiSessionAgentController) reuseLive(
	live agent.Agent,
	request ApiSessionCreateRequest,
	composition apiSessionComposition,
) (agent.Agent, error) {
	if !request.Reusable(live.ID()) || !c.isBlank(live.Session()) {
		return nil, nil
	}
	if err := c.assertPresetApplicable(live.ID(), request.AgentPreset); err != nil {
		return nil, err
	}
	current := c.PresetForSession(live.Session())
	_, hasPresets := c.presets()
	target := composition.agentPreset
	if !hasPresets || target == "" || target == current {
		return live, nil
	}
	if _, err := c.selectFor(live, target); err != nil {
		if remote := gateway.RemoteErrorOf(err); remote == nil || remote.Code != "agent-preset/locked" {
			return nil, err
		}
		return nil, nil
	}
	return live, nil
}

// resolveFor resolves one preset identity: the substituted seam when a test
// replaced it, otherwise the composed registry.
func (c *ApiSessionAgentController) resolveFor(id string) (agentpresetregistry.AgentPreset, error) {
	if c.resolvePreset != nil {
		return c.resolvePreset(id)
	}
	presets, ok := c.presets()
	if !ok {
		return agentpresetregistry.AgentPreset{}, nil
	}
	return presets.Resolve(id)
}

// selectFor rebinds one live blank Agent: the substituted seam when a test
// replaced it, otherwise the composed registry.
func (c *ApiSessionAgentController) selectFor(live agent.Agent, target string) (string, error) {
	if c.selectPreset != nil {
		return c.selectPreset(live, target)
	}
	presets, ok := c.presets()
	if !ok {
		return target, nil
	}
	return presets.Select(live, target)
}

// reuseSetup re-checks blankness under the acquired writer, then records a
// preset change before publication.
func (c *ApiSessionAgentController) reuseSetup(composition apiSessionComposition) agent.AgentSetup {
	return func(agentCtx cordis.Context, live agent.Agent) (agent.AgentSetupCommit, error) {
		if !c.isBlank(live.Session()) {
			return nil, &ApiSessionStartedSinceObserved{}
		}
		commit, err := composition.setup(agentCtx, live)
		if err != nil {
			return nil, err
		}
		target := composition.agentPreset
		if target != "" && c.PresetForSession(live.Session()) != target {
			if _, err := live.Session().Append("agent-preset/selected",
				map[string]any{"agentPreset": target}, nil); err != nil {
				return nil, err
			}
		}
		return commit, nil
	}
}

// isBlank reports whether no turn has started, by the predicate the preset
// registry's Select enforces.
func (c *ApiSessionAgentController) isBlank(s *session.Session) bool {
	registry, ok := cordis.Get(c.ctx, agent.Key)
	if !ok || registry == nil {
		return s.Seq() == 0
	}
	boundary := registry.TurnBoundaryOf(s)
	return boundary.OpenTurnStartSeq == nil && boundary.LastTurn == 0
}

// assertPresetApplicable rejects a named preset when no roster is composed.
func (c *ApiSessionAgentController) assertPresetApplicable(sessionID session.SessionID, requested string) error {
	if requested == "" {
		return nil
	}
	if _, ok := c.presets(); ok {
		return nil
	}
	return &ApiSessionPresetConflict{SessionID: sessionID, RequestedPreset: requested}
}

func (c *ApiSessionAgentController) created(live agent.Agent) ApiSessionCreated {
	return ApiSessionCreated{Agent: live, AgentPreset: c.PresetForSession(live.Session())}
}

func (c *ApiSessionAgentController) createMinted(cwd string, composition apiSessionComposition) (agent.Agent, error) {
	return c.createAgent(session.SessionID("session-"+newUUID()), cwd, composition)
}

func (c *ApiSessionAgentController) createAgent(
	sessionID session.SessionID,
	cwd string,
	composition apiSessionComposition,
) (agent.Agent, error) {
	if err := os.MkdirAll(cwd, 0o777); err != nil {
		return nil, fmt.Errorf("failed to ensure project directory %q: %v", cwd, err)
	}
	canonical, err := c.canonical(cwd)
	if err != nil {
		return nil, err
	}
	registry, ok := cordis.Get(c.ctx, agent.Key)
	if !ok || registry == nil {
		return nil, fmt.Errorf("session-controller: agents service is unavailable")
	}
	handle, err := registry.Create(c.ctx, agent.CreateAgentOptions{
		SessionID: sessionID,
		Meta: &agent.CreateAgentMeta{
			Cwd:         canonical,
			AgentPreset: composition.agentPreset,
		},
		AgentOptions: c.agentOptions(),
		Setup:        composition.setup,
	})
	if err != nil {
		return nil, err
	}
	return handle.Agent, nil
}

// canonical is the canonical spelling of a project directory, which new
// headers record.
func (c *ApiSessionAgentController) canonical(cwd string) (string, error) {
	provider, ok := cordis.Get(c.ctx, fs.Key)
	if !ok || provider == nil {
		return cwd, nil
	}
	target, err := provider.Resolve(context.Background(), cwd, fs.ResolveOptions{})
	if err != nil {
		return cwd, nil
	}
	return provider.ProcessPath(target), nil
}

// namesDirectory reports whether a request names the directory a Session
// header records.
func (c *ApiSessionAgentController) namesDirectory(recorded, requested string) (bool, error) {
	if recorded == requested {
		return true, nil
	}
	if recorded == "" {
		return false, nil
	}
	canonical, err := c.canonical(requested)
	if err != nil {
		return false, err
	}
	return recorded == canonical, nil
}

// agentOptions follows the deployment default until the Session records its
// own selection.
func (c *ApiSessionAgentController) agentOptions() *agent.AgentOptions {
	options := &agent.AgentOptions{}
	service, ok := cordis.Get(c.ctx, agentdefaultmodel.Key)
	if !ok || service == nil {
		return options
	}
	selection := service.CurrentSelection()
	options.Provider = selection.Provider
	options.Model = selection.Model
	options.ReasoningEffort = selection.ReasoningEffort
	return options
}

func (c *ApiSessionAgentController) presets() (*agentpresetregistry.AgentPresetRegistry, bool) {
	service, ok := cordis.Get(c.ctx, agentpresetregistry.Key)
	if !ok || service == nil {
		return nil, false
	}
	return service, true
}

// sessionsOf reads the Session store, or an unusable empty store.
func sessionsOf(ctx cordis.Context) *session.SessionStore {
	store, ok := cordis.Get(ctx, session.Key)
	if !ok || store == nil {
		return &session.SessionStore{}
	}
	return store
}

// newUUID mints one lowercase RFC 4122 version 4 UUID.
func newUUID() string {
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		panic(err)
	}
	bytes[6] = (bytes[6] & 0x0f) | 0x40
	bytes[8] = (bytes[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", bytes[0:4], bytes[4:6], bytes[6:8], bytes[8:10], bytes[10:16])
}
