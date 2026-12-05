// Port of DSH packages/interaction/action-cards/src/index.ts.
//
// Optional action cards below an answer: the switch, card state, user actions
// and status notices for registered kinds.

package actioncards

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	remoteaccess "github.com/zeokeel/zeokeel/packages/api/remote-access"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/skill/skill"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the DSH service name (`ctx.actionCards`).
const ServiceName = "actionCards"

// Key is the `actionCards` service key.
var Key = cordis.NewServiceKey[*ActionCards](ServiceName)

// Inject lists the required services.
var Inject = []string{coreagent.ServiceName, sessionprojection.ServiceName, remoteaccess.ServiceName}

// dismiss is the user action every card offers; the shared service records it.
const dismiss = "dismiss"

const (
	statusPreamble = "Latest status of action cards from user actions and background work. " +
		"These are status facts, not a request to start or retry work. Use these receipts instead of the earlier proposal when describing progress."
	statusClosing = "Continue with the user’s current request."
)

// Config is the user switch for the skills that offer cards: `enabled`
// (volatile, default true) lists the skills kinds register through
// SkillProvider in later skill catalogs.
var Config = schemastery.Object(
	schemastery.Field("enabled", schemastery.Boolean().Default(true).Volatile()),
)

// Options is the decoded Config.
type Options struct {
	Enabled *cosmokit.Volatile `json:"enabled"`
}

func (o Options) enabled() bool {
	if o.Enabled == nil {
		return true
	}
	value, ok := o.Enabled.Get().(bool)
	return !ok || value
}

// ActionCardVerb is the shared checks one user action of a kind requires.
type ActionCardVerb struct {
	// Global: the connection must hold global Remote access.
	Global bool
	// Writes: refused while the Session sandbox mode is read-only.
	Writes bool
}

// ActionCardProposalOf is a proposal whose details passed its kind's
// validation; Typed holds the validated details.
type ActionCardProposalOf struct {
	ActionCardProposal
	Typed any
}

// ActionCardKind is the Host half of one action kind.
type ActionCardKind struct {
	// Action is the value of the card's `action` field.
	Action string
	// Details validates `details` before each user action; a card that fails
	// it offers only `dismiss`.
	Details func(details json.RawMessage) (any, bool)
	// Verbs are user actions besides `dismiss`; other verbs are refused.
	Verbs map[string]ActionCardVerb
	// OpenPhases are recorded phases that still offer the action.
	OpenPhases []string
	// StatusGuidance is added to the status notice that reports this kind.
	StatusGuidance string
	// StatusFields are the decision data fields the notice reports; nil
	// reports every field.
	StatusFields []string
	// Dismissal returns fields recorded with a dismissal (nil = none).
	Dismissal func(proposal ActionCardProposalOf, payload json.RawMessage) json.RawMessage
	// Reconcile brings the card's decision up to date with state outside the
	// Session (nil when the kind keeps none). c carries the Agent's
	// initiator scope.
	Reconcile func(c context.Context, agent coreagent.Agent, proposal ActionCardProposalOf) error
	// Act handles one user action other than `dismiss` after the shared
	// checks passed. c carries the Agent's initiator scope.
	Act func(c context.Context, agent coreagent.Agent, proposal ActionCardProposalOf, verb string, payload json.RawMessage) (ActionCardResult, error)
}

type registeredKind struct {
	kind  ActionCardKind
	typed func(proposal ActionCardProposal) (ActionCardProposalOf, bool)
}

func (k *registeredKind) dismissal(proposal ActionCardProposal, payload json.RawMessage) json.RawMessage {
	card, ok := k.typed(proposal)
	if !ok || k.kind.Dismissal == nil {
		return nil
	}
	return k.kind.Dismissal(card, payload)
}

type operation struct {
	done   chan struct{}
	result ActionCardResult
	err    error
}

// ActionCards is the kind registry, skill switch, Session projection, user
// actions and status notices.
type ActionCards struct {
	ctx        cordis.Context
	options    Options
	projection *sessionprojection.ProjectionHandle[*ActionCardState]

	mu       sync.Mutex
	kinds    map[string]*registeredKind
	retired  map[string]bool
	actions  map[string]*operation
	inflight sync.WaitGroup
	controls map[*skill.SkillProviderControl]bool
	closing  bool
}

// Name implements the service's name.
func (*ActionCards) Name() string { return ServiceName }

func (s *ActionCards) agents() (*coreagent.AgentRegistry, bool) {
	return cordis.Get(s.ctx, coreagent.Key)
}

func (s *ActionCards) isLiveRoot(agent coreagent.Agent) bool {
	agents, ok := s.agents()
	if !ok {
		return false
	}
	live, ok := agents.Get(agent.ID())
	return ok && live == agent && agent.Session().Header().Origin != session.OriginSubagent
}

func (s *ActionCards) state(sess *session.Session) *ActionCardState {
	if state := s.projection.StateOf(sess); state != nil {
		return state
	}
	return InitState(sess.Header(), 0)
}

// Projection is the card fold as a Session projection definition (DSH
// `actionCardProjection`).
func Projection() sessionprojection.ProjectionDefinition[*ActionCardState] {
	return sessionprojection.ProjectionDefinition[*ActionCardState]{
		Key: ProjectionKey, StateVersion: StateVersion, StateSchema: DecodeState,
		Init: InitState, Apply: ApplyEvent,
		Wire: &sessionprojection.Wire[*ActionCardState]{
			NoSummary: true, ViewSchema: validateView,
			View: func(state *ActionCardState) any { return WireView(state) },
		},
	}
}

// SkillProvider builds a kind's skill provider factory. It lists the skill
// while recommendations are enabled.
func (s *ActionCards) SkillProvider(candidate skill.SkillCandidate, get func(candidate skill.SkillCandidate, options skill.SkillLookupOptions) (*skill.SkillDefinition, error)) func(control skill.SkillProviderControl) (skill.SkillProvider, error) {
	return func(control skill.SkillProviderControl) (skill.SkillProvider, error) {
		key := &control
		s.mu.Lock()
		s.controls[key] = true
		s.mu.Unlock()
		if control.Signal != nil {
			go func() {
				<-control.Signal.Done()
				s.mu.Lock()
				delete(s.controls, key)
				s.mu.Unlock()
			}()
		}
		return &switchedProvider{service: s, candidate: candidate, get: get}, nil
	}
}

type switchedProvider struct {
	service   *ActionCards
	candidate skill.SkillCandidate
	get       func(skill.SkillCandidate, skill.SkillLookupOptions) (*skill.SkillDefinition, error)
}

func (p *switchedProvider) Name() string { return p.candidate.Provider }
func (p *switchedProvider) List(skill.SkillLookupOptions) (skill.SkillProviderObservation, error) {
	if p.service.options.enabled() {
		return skill.CompleteObservation(p.candidate), nil
	}
	return skill.CompleteObservation(), nil
}
func (p *switchedProvider) Get(candidate skill.SkillCandidate, options skill.SkillLookupOptions) (*skill.SkillDefinition, error) {
	return p.get(candidate, options)
}

// InvalidateSkills invalidates every live kind skill catalog (DSH: on
// `loader/volatile-update`, after `enabled` changed).
func (s *ActionCards) InvalidateSkills() {
	s.mu.Lock()
	controls := make([]*skill.SkillProviderControl, 0, len(s.controls))
	for control := range s.controls {
		controls = append(controls, control)
	}
	s.mu.Unlock()
	for _, control := range controls {
		if control.Invalidate != nil {
			control.Invalidate()
		}
	}
}

// Register registers one action kind for the caller's (ctx) lifetime. The
// disposer removes the kind; actions on its cards are then unavailable. It
// fails when another kind already registered the same action.
func (s *ActionCards) Register(ctx cordis.Context, kind ActionCardKind) (func(), error) {
	entry := &registeredKind{kind: kind, typed: func(proposal ActionCardProposal) (ActionCardProposalOf, bool) {
		if kind.Details == nil {
			return ActionCardProposalOf{ActionCardProposal: proposal, Typed: proposal.Details}, true
		}
		typed, ok := kind.Details(proposal.Details)
		return ActionCardProposalOf{ActionCardProposal: proposal, Typed: typed}, ok
	}}
	var failure error
	disposer, err := ctx.EffectLabeled("action-cards: kind "+kind.Action, func() cordis.Effect {
		s.mu.Lock()
		defer s.mu.Unlock()
		if _, taken := s.kinds[kind.Action]; taken {
			failure = fmt.Errorf("action-cards: action \"%s\" is already registered", kind.Action)
			return nil
		}
		s.kinds[kind.Action] = entry
		return cordis.Effect{func() {
			s.mu.Lock()
			if s.kinds[kind.Action] == entry {
				delete(s.kinds, kind.Action)
			}
			s.retired[kind.Action] = true
			s.mu.Unlock()
		}}
	})
	if err != nil {
		return nil, err
	}
	if failure != nil {
		disposer.Dispose()
		return nil, failure
	}
	return disposer.Dispose, nil
}

// Record records a card decision in the Session log; the next model request
// reports it. It fails when no kind ever registered the decision's action.
func (s *ActionCards) Record(agent coreagent.Agent, decision ActionCardDecision) error {
	s.mu.Lock()
	_, live := s.kinds[decision.Action]
	known := live || s.retired[decision.Action]
	s.mu.Unlock()
	if !known {
		return fmt.Errorf("action-cards: cannot record a decision for unregistered action \"%s\"", decision.Action)
	}
	return s.append(agent, decision)
}

// View reads the cards of one Session whose projections are prepared.
func (s *ActionCards) View(sess *session.Session) ActionCardView { return *s.state(sess).View }

// Act applies a user action to a logged card. Shared checks run first, then
// the kind reconciles the card; `dismiss` is recorded here and every other
// verb goes to the card's kind. `dismiss` also works on an unstarted card
// whose kind is no longer registered. Concurrent actions on one card share
// one operation. invocation is the Remote call (nil for a direct Host call).
func (s *ActionCards) Act(invocation *gateway.Invocation, agent coreagent.Agent, cardID ActionCardId, verb string, payload json.RawMessage) (ActionCardResult, error) {
	if s.isStopping() {
		return Refused("closing"), nil
	}
	if !s.isLiveRoot(agent) {
		return Refused("not-live-root"), nil
	}
	proposal, ok := s.state(agent.Session()).View.Proposals[string(cardID)]
	if !ok {
		return Refused("unknown"), nil
	}
	s.mu.Lock()
	kind := s.kinds[proposal.Action]
	s.mu.Unlock()
	if verb == dismiss {
		return s.coalesce(agent, cardID, func(c context.Context) (ActionCardResult, error) { return s.dismiss(c, agent, kind, proposal, payload) })
	}
	if kind == nil {
		return Refused("unavailable"), nil
	}
	policy, ok := kind.kind.Verbs[verb]
	if !ok {
		return Refused("unavailable"), nil
	}
	if policy.Global {
		access, ok := cordis.Get(s.ctx, remoteaccess.Key)
		if !ok || !access.Allows(invocation, gateway.RemoteAccessResource{Kind: "global"}) {
			return Refused("access-denied"), nil
		}
	}
	return s.coalesce(agent, cardID, func(c context.Context) (ActionCardResult, error) {
		return s.perform(c, agent, kind, proposal, verb, policy, payload)
	})
}

// coalesce shares one operation per card, run under the Agent's initiator,
// until it settles.
func (s *ActionCards) coalesce(agent coreagent.Agent, cardID ActionCardId, run func(c context.Context) (ActionCardResult, error)) (ActionCardResult, error) {
	keyJSON, _ := json.Marshal([]string{string(agent.ID()), string(cardID)})
	key := string(keyJSON)
	s.mu.Lock()
	if existing, ok := s.actions[key]; ok {
		s.mu.Unlock()
		<-existing.done
		return existing.result, existing.err
	}
	op := &operation{done: make(chan struct{})}
	s.actions[key] = op
	s.inflight.Add(1)
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.actions, key)
		s.mu.Unlock()
		close(op.done)
		s.inflight.Done()
	}()
	if agents, ok := s.agents(); ok {
		op.result, op.err = coreagent.RunWithInitiator(agents, context.Background(), agent, run)
	} else {
		op.result, op.err = run(context.Background())
	}
	return op.result, op.err
}

// reconciled awaits the kind's reconciliation; ok false with a refusal when
// it failed or the root closed meanwhile.
func (s *ActionCards) reconciled(c context.Context, agent coreagent.Agent, kind *registeredKind, proposal ActionCardProposal, verb string) (ActionCardResult, bool) {
	if kind.kind.Reconcile == nil {
		return ActionCardResult{}, true
	}
	// A card whose details do not validate never reaches the kind.
	if card, ok := kind.typed(proposal); ok {
		if err := kind.kind.Reconcile(c, agent, card); err != nil {
			s.ctx.Logger().Warn(fmt.Sprintf("Cannot reconcile action card %s before %s: %s", proposal.CardID, verb, "Error: "+err.Error()), nil)
			return Refused("unavailable"), false
		}
	}
	if !s.isLiveRoot(agent) {
		return Refused("not-live-root"), false
	}
	return ActionCardResult{}, true
}

func (s *ActionCards) dismiss(c context.Context, agent coreagent.Agent, kind *registeredKind, proposal ActionCardProposal, payload json.RawMessage) (ActionCardResult, error) {
	if kind != nil {
		if refusal, ok := s.reconciled(c, agent, kind, proposal, dismiss); !ok {
			return refusal, nil
		}
	}
	decision, recorded := s.state(agent.Session()).View.Decisions[string(proposal.CardID)]
	// Without its kind no recorded phase is known to be open, and the kind
	// may return to act on it.
	if recorded && (decision.Phase == "dismissed" || kind == nil || !slices.Contains(kind.kind.OpenPhases, decision.Phase)) {
		return Settled(decision), nil
	}
	dismissed := ActionCardDecision{CardID: proposal.CardID, Action: proposal.Action, Phase: "dismissed"}
	if kind != nil {
		dismissed.Data = kind.dismissal(proposal, payload)
	}
	if err := s.append(agent, dismissed); err != nil {
		return ActionCardResult{}, err
	}
	return Settled(dismissed), nil
}

func (s *ActionCards) perform(c context.Context, agent coreagent.Agent, kind *registeredKind, proposal ActionCardProposal, verb string, policy ActionCardVerb, payload json.RawMessage) (ActionCardResult, error) {
	if refusal, ok := s.reconciled(c, agent, kind, proposal, verb); !ok {
		return refusal, nil
	}
	decision, recorded := s.state(agent.Session()).View.Decisions[string(proposal.CardID)]
	if recorded && decision.Phase == "dismissed" {
		return Settled(decision), nil
	}
	if policy.Writes {
		if sandboxPolicy, ok := cordis.Get(s.ctx, sandboxpolicy.Key); ok && sandboxPolicy != nil {
			resolved, err := sandboxPolicy.Resolve(sandboxpolicy.SandboxPolicyRequest{Session: agent.Session()})
			if err != nil {
				return ActionCardResult{}, err
			}
			if resolved.Mode == sandbox.ModeReadOnly {
				return Refused("read-only"), nil
			}
		}
	}
	card, ok := kind.typed(proposal)
	if !ok {
		return Refused("unavailable"), nil
	}
	return kind.kind.Act(c, agent, card, verb, payload)
}

func (s *ActionCards) append(agent coreagent.Agent, decision ActionCardDecision) error {
	_, err := agent.Session().Append(EventDecision, decision, nil)
	return err
}

func (s *ActionCards) isStopping() bool {
	s.mu.Lock()
	closing := s.closing
	s.mu.Unlock()
	if closing {
		return true
	}
	fiber := s.ctx.Fiber()
	return fiber == nil || fiber.State() == cordis.Unloading || fiber.State() == cordis.Disposed
}

// filterFields keeps only fields of a JSON object, in their order.
func filterFields(raw json.RawMessage, fields []string) json.RawMessage {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return raw
	}
	var out bytes.Buffer
	out.WriteByte('{')
	first := true
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return raw
		}
		key, _ := token.(string)
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return raw
		}
		if !slices.Contains(fields, key) {
			continue
		}
		if !first {
			out.WriteByte(',')
		}
		first = false
		name, _ := json.Marshal(key)
		out.Write(name)
		out.WriteByte(':')
		out.Write(value)
	}
	out.WriteByte('}')
	return out.Bytes()
}

// StatusMessages is the status notice the next model request of agent
// carries (the `agent/pre-step` listener appends it to the admitted step's
// messages): one user message reporting every decision not yet delivered,
// with each kind's guidance once; none when nothing is pending or the
// service is stopping.
func (s *ActionCards) StatusMessages(agent coreagent.Agent) []llm.Message {
	if s.isStopping() {
		return nil
	}
	state := s.state(agent.Session())
	if len(state.PendingStatus) == 0 {
		return nil
	}
	ids := make([]string, 0, len(state.PendingStatus))
	var through session.SessionSeq
	for id, seq := range state.PendingStatus {
		if _, ok := state.View.Decisions[id]; ok {
			ids = append(ids, id)
		}
		through = max(through, seq)
	}
	// Report in record order (DSH: decision insertion order).
	sort.Slice(ids, func(i, j int) bool { return state.PendingStatus[ids[i]] < state.PendingStatus[ids[j]] })
	s.mu.Lock()
	kinds := make(map[string]*registeredKind, len(s.kinds))
	for k, v := range s.kinds {
		kinds[k] = v
	}
	s.mu.Unlock()
	guidance := []string{}
	var updates []string
	for _, id := range ids {
		receipt := state.View.Decisions[id]
		kind := kinds[receipt.Action]
		if kind != nil && kind.kind.StatusGuidance != "" && !slices.Contains(guidance, kind.kind.StatusGuidance) {
			guidance = append(guidance, kind.kind.StatusGuidance)
		}
		data := receipt.Data
		if data != nil && kind != nil && kind.kind.StatusFields != nil {
			data = filterFields(data, kind.kind.StatusFields)
		}
		var b bytes.Buffer
		action, _ := json.Marshal(receipt.Action)
		b.WriteString(`{"action":`)
		b.Write(action)
		if proposal, ok := state.View.Proposals[id]; ok {
			title, _ := json.Marshal(proposal.Title)
			b.WriteString(`,"title":`)
			b.Write(title)
		}
		phase, _ := json.Marshal(receipt.Phase)
		b.WriteString(`,"phase":`)
		b.Write(phase)
		if data != nil {
			b.WriteString(`,"data":`)
			b.Write(data)
		}
		b.WriteByte('}')
		updates = append(updates, b.String())
	}
	text := strings.Join(append(append([]string{statusPreamble}, guidance...), statusClosing), " ") + "\n[" + strings.Join(updates, ",") + "]"
	ordered := []byte(fmt.Sprintf(`{"kind":"action-cards","through":%d,"form":"notice","summary":"Action card status updated"}`, through))
	return []llm.Message{llm.CreateUserMessage([]llm.ContentBlock{{Type: llm.BlockText, Text: text}}, llm.MessageSource{Kind: "action-cards", Raw: ordered})}
}

// actArgs are the `actionCards/act` parameters.
type actArgs struct {
	Agent   coreagent.Agent `remote:"agent,lookup"`
	CardID  ActionCardId    `remote:"cardId"`
	Verb    string          `remote:"verb"`
	Payload json.RawMessage `remote:"payload,optional"`
}

// Plugin is the Loader row `@deepseek-ai/dsh-action-cards` (DSH default
// export ActionCards).
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return PackageName }

// Inject implements cordis.Plugin.
func (*Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate registers the projection, provides `actionCards`, mounts the
// `actionCards/act` Remote method, and drains user actions on unload.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	// The kernel resolved value against ConfigSchema (volatile fields arrive
	// as *cosmokit.Volatile references).
	var options Options
	if err := schemastery.Decode(value, &options); err != nil {
		return err
	}
	handle, err := sessionprojection.Register(ctx, Projection())
	if err != nil {
		return err
	}
	service := &ActionCards{
		ctx: ctx, options: options, projection: handle,
		kinds: map[string]*registeredKind{}, retired: map[string]bool{}, actions: map[string]*operation{},
		controls: map[*skill.SkillProviderControl]bool{},
	}
	// DSH registers this listener with `prepend: true`.
	if _, err := coreagent.OnPreStepPrepend(ctx, func(c context.Context, payload coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		decision, err := next()
		if err != nil || decision.Kind == coreagent.DecisionReject || c.Err() != nil || service.isStopping() {
			return decision, err
		}
		status := service.StatusMessages(payload.Agent)
		if len(status) == 0 {
			return decision, nil
		}
		decision.Messages = append(slices.Clone(decision.Messages), status...)
		return decision, nil
	}); err != nil {
		return err
	}
	if _, err := ctx.EffectLabeled("action-cards: drain user actions", func() cordis.Effect {
		return cordis.Effect{func() {
			service.mu.Lock()
			service.closing = true
			service.mu.Unlock()
			service.inflight.Wait()
		}}
	}); err != nil {
		return err
	}
	if _, err := ctx.Provide(Key, service); err != nil {
		return err
	}
	_, err = gateway.Register(ctx, actionCardsMethods...)
	return err
}

// actionCardsOf resolves the service owning one invocation of this package.
// The Gateway already refused the call when the service is absent.
func actionCardsOf(inv *gateway.Invocation) *ActionCards {
	return gateway.MustReceiver[*ActionCards](inv)
}

// actionCardsMethods is this package's static Remote surface, declared at
// package load (see packages/api/gateway/static.go).
var actionCardsMethods = []gateway.Method{
	gateway.Unary(ServiceName, "act", func(inv *gateway.Invocation, a actArgs) (ActionCardResult, error) {
		return actionCardsOf(inv).Act(inv, a.Agent, a.CardID, a.Verb, a.Payload)
	}, gateway.WithService(ServiceName)),
}

func init() { gateway.Declare(PackageName, actionCardsMethods...) }
