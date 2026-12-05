// Port of DSH packages/interaction/user-approval/src/index.ts.
//
// Service Definition for the approval capability seam, covering requests,
// cancellation, audit, and per-session policy. Missing answerers fail closed;
// grants apply only to the requested action.

package userapproval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/util/crypto"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the DSH Context property (`ctx.approval`).
const ServiceName = "approval"

// Key resolves `ctx.approval`.
var Key = cordis.NewServiceKey[*ApprovalService](ServiceName)

// SourceUserApproval is the message source kind of policy switch notices
// (DSH MessageSourceMap `user-approval`).
const SourceUserApproval = "user-approval"

// outcomes is every ApprovalOutcome, for runtime normalization of answerer
// returns.
var outcomes = []ApprovalOutcome{OutcomeAllowedOnce, OutcomeRejected, OutcomeCancelled, OutcomeUnavailable}

// ApprovalPolicy is what happens to an ask BEFORE any interactive answerer
// sees it: `ask` (the default) delegates to the composed answerers (with
// none, the chain falls through to the fail-closed `unavailable`); `never`
// resolves every ask `rejected` deterministically.
type ApprovalPolicy string

// The approval policies.
const (
	PolicyAsk   ApprovalPolicy = "ask"
	PolicyNever ApprovalPolicy = "never"
)

// APPROVAL_POLICIES is every ApprovalPolicy, for option advertisement and
// runtime validation of untrusted policy strings.
var APPROVAL_POLICIES = []ApprovalPolicy{PolicyAsk, PolicyNever}

const (
	neverSentence = "Approval prompts are disabled in this session: actions that require approval are rejected automatically — do not request sandbox escalation (do not set `sandbox_permissions`)."
	askSentence   = "Approval prompts are enabled in this session: operations that require approval may ask through the configured answerers; without an available answerer, the request fails closed."
)

// policyNoticeNames are the model-facing policy names in switch notices.
var policyNoticeNames = map[ApprovalPolicy]string{
	PolicyAsk:   "ask the user for approval",
	PolicyNever: "never ask the user for approval",
}

// PolicyData is the `approval/policy` payload. Source "delegation" marks an
// override seeded into a child; "" is a runtime switch.
type PolicyData struct {
	Policy ApprovalPolicy `json:"policy"`
	Source string         `json:"source,omitempty"`
}

// ApprovalState is the `approvalState` projection state (host-only).
type ApprovalState struct {
	// Policy is the last logged override; nil without one.
	Policy *ApprovalPolicy `json:"policy"`
	// TurnOpen mirrors the AgentRegistry's turn enclosure.
	TurnOpen bool `json:"turnOpen"`
}

// ApprovalStateKey is the projection key.
const ApprovalStateKey = "approvalState"

func decodeApprovalState(raw json.RawMessage) (*ApprovalState, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	if len(fields) != 2 {
		return nil, errors.New("approvalState: expected exactly policy and turnOpen")
	}
	policy, ok := fields["policy"]
	turnOpen, ok2 := fields["turnOpen"]
	if !ok || !ok2 {
		return nil, errors.New("approvalState: policy and turnOpen are required")
	}
	state := &ApprovalState{}
	if string(policy) != "null" {
		var p ApprovalPolicy
		if err := json.Unmarshal(policy, &p); err != nil || !slices.Contains(APPROVAL_POLICIES, p) {
			return nil, errors.New("approvalState: invalid policy")
		}
		state.Policy = &p
	}
	if err := json.Unmarshal(turnOpen, &state.TurnOpen); err != nil {
		return nil, err
	}
	return state, nil
}

// ApprovalStateDefinition is the `approvalState` projection unit.
func ApprovalStateDefinition() sessionprojection.ProjectionDefinition[*ApprovalState] {
	return sessionprojection.ProjectionDefinition[*ApprovalState]{
		Key:          ApprovalStateKey,
		StateVersion: 1,
		StateSchema:  decodeApprovalState,
		Init: func(session.SessionHeader, session.SessionLogOffset) *ApprovalState {
			return &ApprovalState{}
		},
		Apply: func(state *ApprovalState, event session.SessionEvent) *ApprovalState {
			switch event.Type {
			case EventPolicy:
				data, err := session.DecodeData[PolicyData](event)
				if err != nil || (state.Policy != nil && *state.Policy == data.Policy) {
					return state
				}
				policy := data.Policy
				return &ApprovalState{Policy: &policy, TurnOpen: state.TurnOpen}
			case session.EventTurnStart:
				if state.TurnOpen {
					return state
				}
				return &ApprovalState{Policy: state.Policy, TurnOpen: true}
			case session.EventTurnEnd:
				if !state.TurnOpen {
					return state
				}
				return &ApprovalState{Policy: state.Policy, TurnOpen: false}
			default:
				return state
			}
		},
	}
}

// SetApprovalPolicy appends the sole durable representation of a session
// policy override. Invalid values fail before the log changes.
func SetApprovalPolicy(s *session.Session, policy ApprovalPolicy) error {
	if !slices.Contains(APPROVAL_POLICIES, policy) {
		return errors.New(`approval policy must be one of "ask" or "never"`)
	}
	_, err := s.Append(EventPolicy, PolicyData{Policy: policy}, nil)
	return err
}

// Config is the plugin config: the deployment's default ApprovalPolicy for
// sessions without an `approval/policy` override.
type Config struct {
	Policy ApprovalPolicy `json:"policy"`
}

// ConfigSchema is DSH `ApprovalService.Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("policy", schemastery.Union("ask", "never").Default("ask")),
)

// ApprovalService applies session policy before answerers and logs every
// ask/outcome pair to the requesting session. It exposes deterministic
// policy changes to the model through the runtime-context snapshot and
// switch notices.
type ApprovalService struct {
	ctx    cordis.Context
	config Config
	handle *sessionprojection.ProjectionHandle[*ApprovalState]
}

// Config returns the effective plugin config.
func (s *ApprovalService) Config() Config { return s.config }

// SetPolicy switches one live agent's policy and queues the transition for
// its next model step. Session initialization uses SetApprovalPolicy
// directly because there is no previously visible policy to change.
func (s *ApprovalService) SetPolicy(agent coreagent.Agent, policy ApprovalPolicy) error {
	previous := s.effectivePolicy(agent.Session())
	if previous == policy {
		return nil
	}
	if err := SetApprovalPolicy(agent.Session(), policy); err != nil {
		return err
	}
	text := fmt.Sprintf(`The user changed the approval policy from "%s" to "%s".`, policyNoticeNames[previous], policyNoticeNames[policy])
	return agent.Inject(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: SourceUserApproval, Raw: json.RawMessage(`{"kind":"user-approval"}`)}))
}

// Request asks the composed answerers to decide one readonly same-process
// request. It requires an open turn because the audit pair must be enclosed
// by the durable log's commit/replay boundary; an idle ask fails before
// appending anything. The answerer phase always produces an outcome: a
// cancelled signal yields `cancelled`, a missing or failing answerer yields
// `unavailable` (fail closed), and a non-vocabulary return is normalized to
// `unavailable`. A failure that prevents either audit append from
// committing is returned.
func (s *ApprovalService) Request(req ApprovalRequest) (ApprovalOutcome, error) {
	sess := req.Agent.Session()
	if !s.approvalStateOf(sess).TurnOpen {
		return "", errors.New("approval.request() outside an open turn: the approval/asked + approval/decided audit pair " +
			"must be turn-enclosed (a bare event between turns is crash-tail garbage on reload). " +
			"Ask from inside the turn that needs the decision.")
	}
	id := ApprovalRequestId(crypto.RandomUUID())
	if _, err := sess.Append(EventAsked, AskedData{ID: id, ToolName: req.ToolName, CallID: req.CallID, Reason: req.Reason}, nil); err != nil {
		return "", err
	}
	outcome := s.decide(req, sess)
	if _, err := sess.Append(EventDecided, DecidedData{ID: id, Outcome: outcome}, nil); err != nil {
		return "", err
	}
	return outcome, nil
}

// effectivePolicy is the session's projected override, else the configured
// default.
func (s *ApprovalService) effectivePolicy(sess *session.Session) ApprovalPolicy {
	if policy, ok := s.OverrideOf(sess); ok {
		return policy
	}
	if s.config.Policy != "" {
		return s.config.Policy
	}
	return PolicyAsk
}

// OverrideOf reads the session override without applying the configured
// default; ok false without one.
func (s *ApprovalService) OverrideOf(sess *session.Session) (ApprovalPolicy, bool) {
	state := s.approvalStateOf(sess)
	if state.Policy == nil {
		return "", false
	}
	return *state.Policy, true
}

func (s *ApprovalService) approvalStateOf(sess *session.Session) *ApprovalState {
	return s.handle.StateOf(sess)
}

// decide dispatches the waterfall, contained and raced against the request
// signal.
func (s *ApprovalService) decide(req ApprovalRequest, sess *session.Session) ApprovalOutcome {
	signal := req.Signal
	if signal != nil && signal.Err() != nil {
		return OutcomeCancelled
	}
	// The 'never' policy is decided HERE, before any dispatch, so no answerer
	// registration order can bypass it.
	if s.effectivePolicy(sess) == PolicyNever {
		return OutcomeRejected
	}
	dispatch := signal
	if dispatch == nil {
		dispatch = context.Background()
	}
	answer := make(chan ApprovalOutcome, 1)
	go func() {
		outcome, err := func() (outcome ApprovalOutcome, err error) {
			defer func() {
				if recovered := recover(); recovered != nil {
					err = fmt.Errorf("%v", recovered)
				}
			}()
			return coreagent.Waterfall(coreagent.AgentEvents(s.ctx, req.Agent, nil), dispatch, EventRequest, req,
				func(context.Context) (ApprovalOutcome, error) { return OutcomeUnavailable, nil })
		}()
		if err != nil || !slices.Contains(outcomes, outcome) {
			outcome = OutcomeUnavailable
		}
		answer <- outcome
	}()
	if signal == nil {
		return <-answer
	}
	select {
	case outcome := <-answer:
		return outcome
	case <-signal.Done():
		// A late answer is discarded by construction.
		return OutcomeCancelled
	}
}

// OnRequest registers an `approval/request` answerer on ctx: an
// agent-scoped context receives only that agent's requests. Return an
// outcome to claim the request or call next() to delegate.
func OnRequest(ctx cordis.Context, listener func(c context.Context, req ApprovalRequestEvent, next func() (ApprovalOutcome, error)) (ApprovalOutcome, error)) (*cordis.Disposer, error) {
	return coreagent.OnWaterfall(ctx, EventRequest, listener)
}

// Plugin is the `@deepseek-ai/dsh-user-approval` Loader row: it provides
// `ctx.approval`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "user-approval" }

// Inject is DSH `static inject = ['sessionProjections']`.
func (*Plugin) Inject() []string { return []string{sessionprojection.ServiceName} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin: it registers the `approvalState`
// projection, contributes `approval:policy` runtime context while
// `systemPrompt` is available, and provides `ctx.approval`.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	service := &ApprovalService{ctx: ctx, config: config}
	handle, err := sessionprojection.Register(ctx, ApprovalStateDefinition())
	if err != nil {
		return err
	}
	service.handle = handle
	// The complete current value travels after retained history, so switching
	// policy does not rewrite the stable system-prompt cache prefix.
	if _, err := ctx.Inject([]string{systemprompt.ServiceName}, func(scope cordis.Context) error {
		prompt, err := scope.Require(systemprompt.Key)
		if err != nil {
			return err
		}
		_, err = prompt.Context(scope, systemprompt.PromptContext{
			Name:  "approval:policy",
			Order: prompt.GetContextOrder("APPROVAL_POLICY"),
			TextFunc: func(actx *systemprompt.AssembleContext) string {
				agent, ok := coreagent.AssemblyAgent(actx)
				// A bare assemble (tests, diagnostics) has no session to state.
				if !ok {
					return ""
				}
				if service.effectivePolicy(agent.Session()) == PolicyNever {
					return neverSentence
				}
				return askSentence
			},
		})
		return err
	}); err != nil {
		return err
	}
	_, err = ctx.Provide(Key, service)
	return err
}
