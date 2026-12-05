// Port of DSH packages/interaction/user-questions/src/index.ts.
//
// Service Definition for the user-questions capability seam
// (`ctx.userQuestions`): a UI-backed service for pausing an agent tool call
// until the human answers a question. The model-facing tool lives in
// `@deepseek-ai/dsh-tool-ask-user`; UI packages compose answerers on the
// Agent-scoped `user-questions/request` waterfall.

package userquestions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the DSH Context property and Remote namespace
// (`ctx.userQuestions`).
const ServiceName = "userQuestions"

// Key resolves `ctx.userQuestions`.
var Key = cordis.NewServiceKey[*UserQuestionService](ServiceName)

// ErrorName is the `name` of every UserQuestionError.
const ErrorName = "UserQuestionError"

// UserQuestionError codes.
const (
	CodeAskAborted      = "ASK_ABORTED"
	CodeNoProvider      = "NO_PROVIDER"
	CodeEmptyQuestions  = "EMPTY_QUESTIONS"
	CodeCallerNotLive   = "CALLER_NOT_LIVE"
	CodeDelegatedCaller = "DELEGATED_CALLER"
	CodeBadIntent       = "BAD_INTENT"
	CodeBadTimeout      = "BAD_TIMEOUT"
	CodeDuplicateWait   = "DUPLICATE_WAIT"
	CodeAskTimedOut     = "ASK_TIMED_OUT"
	CodeReplyQueued     = "REPLY_QUEUED"
	CodeBadAnswer       = "BAD_ANSWER"
	CodeProviderError   = "PROVIDER_ERROR"
)

// NewUserQuestionError builds a UserQuestionError (the stable error taxonomy
// for user-questions failures): a HarnessError named ErrorName.
func NewUserQuestionError(message, code string, cause error) *dsherror.HarnessError {
	return dsherror.Named(ErrorName, message, code, cause)
}

// AsUserQuestionError reports whether err itself is a UserQuestionError.
func AsUserQuestionError(err error) (*dsherror.HarnessError, bool) {
	harness, ok := err.(*dsherror.HarnessError)
	if ok && harness.Name == ErrorName {
		return harness, true
	}
	return nil, false
}

func abortedQuestion(cause error) *dsherror.HarnessError {
	return NewUserQuestionError("ask_user_question was aborted before the user answered", CodeAskAborted, cause)
}

// restoreUserQuestionError keeps a UserQuestionError, and restores one found
// deeper in the chain (DSH: a structurally cloned error-like record).
func restoreUserQuestionError(reason error) error {
	if _, ok := AsUserQuestionError(reason); ok {
		return reason
	}
	var harness *dsherror.HarnessError
	if errors.As(reason, &harness) && harness.Name == ErrorName {
		return NewUserQuestionError(harness.Message, harness.Code, reason)
	}
	return reason
}

// TimedUserQuestionResult is the timed ask result: the answer, or, when the
// foreground answer window closed, `{pending: true, callId}`.
type TimedUserQuestionResult struct {
	// Answer is the answer; nil for a pending result.
	Answer *AskUserQuestionAnswer
	// Pending marks the pending result.
	Pending bool
	// CallID is the pending call.
	CallID llm.ToolCallID
}

// MarshalJSON writes the answer or `{"pending":true,"callId":…}`.
func (r TimedUserQuestionResult) MarshalJSON() ([]byte, error) {
	if r.Pending {
		return json.Marshal(struct {
			Pending bool           `json:"pending"`
			CallID  llm.ToolCallID `json:"callId"`
		}{true, r.CallID})
	}
	return json.Marshal(r.Answer)
}

type queuedReply struct {
	messageID   llm.MessageID
	claimedTurn *int
}

// UserQuestionService is `ctx.userQuestions`: validation plus the scoped
// answerer waterfall.
type UserQuestionService struct {
	ctx cordis.Context

	mu            sync.Mutex
	handle        *sessionprojection.ProjectionHandle[*UserQuestionProjectionState]
	waits         map[coreagent.Agent]map[llm.ToolCallID]*TimedQuestionWait
	queuedReplies map[*session.Session]map[llm.ToolCallID]*queuedReply
}

func newService(ctx cordis.Context) *UserQuestionService {
	return &UserQuestionService{
		ctx:           ctx,
		waits:         map[coreagent.Agent]map[llm.ToolCallID]*TimedQuestionWait{},
		queuedReplies: map[*session.Session]map[llm.ToolCallID]*queuedReply{},
	}
}

func (s *UserQuestionService) projection() *sessionprojection.ProjectionHandle[*UserQuestionProjectionState] {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.handle
}

func (s *UserQuestionService) onClaimed(payload coreagent.InboxClaimedPayload) {
	callID, ok := replyCallID(payload.Message.Source)
	if !ok || payload.Agent == nil {
		return
	}
	sess := payload.Agent.Session()
	turn := payload.Turn
	s.mu.Lock()
	defer s.mu.Unlock()
	calls := s.queuedReplies[sess]
	if calls == nil {
		calls = map[llm.ToolCallID]*queuedReply{}
		s.queuedReplies[sess] = calls
	}
	reply, present := calls[callID]
	if !present {
		calls[callID] = &queuedReply{messageID: payload.Message.ID, claimedTurn: &turn}
	} else if reply.messageID == payload.Message.ID {
		reply.claimedTurn = &turn
	}
}

func (s *UserQuestionService) onSessionEvent(sess *session.Session, event session.SessionEvent) {
	switch event.Type {
	case session.EventUserMessage:
		message, err := session.DecodeData[llm.Message](event)
		if err != nil {
			return
		}
		if callID, ok := replyCallID(message.Source); ok {
			s.releaseReply(sess, callID, message.ID)
		}
	case session.EventTurnEnd:
		data, err := session.DecodeData[session.TurnEndData](event)
		if err != nil {
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		for callID, reply := range s.queuedReplies[sess] {
			if reply.claimedTurn != nil && *reply.claimedTurn == data.Turn {
				delete(s.queuedReplies[sess], callID)
			}
		}
	}
}

func (s *UserQuestionService) releaseReply(sess *session.Session, callID llm.ToolCallID, messageID llm.MessageID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	calls := s.queuedReplies[sess]
	if reply, ok := calls[callID]; !ok || reply.messageID != messageID {
		return
	}
	delete(calls, callID)
}

func (s *UserQuestionService) assertLiveRoot(agent coreagent.Agent) error {
	agents, ok := cordis.Get(s.ctx, coreagent.Key)
	var live coreagent.Agent
	if ok && agents != nil {
		live, _ = agents.Get(agent.ID())
	}
	if live == nil || live != agent {
		return NewUserQuestionError("human interaction requires the exact live calling agent when an agent is supplied", CodeCallerNotLive, nil)
	}
	if agent.Session().Header().Origin == session.OriginSubagent {
		return NewUserQuestionError("human interaction is unavailable while the calling agent is owned by another live agent; "+
			"include the unresolved question or decision in the child agent's final result", CodeDelegatedCaller, nil)
	}
	return nil
}

func (s *UserQuestionService) continued(agent coreagent.Agent) []PendingUserQuestion {
	handle := s.projection()
	if handle == nil {
		return nil
	}
	var out []PendingUserQuestion
	for _, question := range handle.StateOf(agent.Session()).Questions.Active {
		if question.State == StateContinued {
			out = append(out, question)
		}
	}
	return out
}

// stringify is JSON.stringify: no HTML escaping, no trailing newline.
func stringify(value any) (string, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return "", err
	}
	return string(bytes.TrimSuffix(buffer.Bytes(), []byte("\n"))), nil
}

func matchesReply(callID llm.ToolCallID) func(llm.Message) bool {
	return func(message llm.Message) bool {
		replied, ok := replyCallID(message.Source)
		return ok && replied == callID
	}
}

func anyMessage(messages []llm.Message, match func(llm.Message) bool) bool {
	for _, message := range messages {
		if match(message) {
			return true
		}
	}
	return false
}

// Answer answers a continued question (the `userQuestions/answer` Remote).
// The reply is steered into the agent as a user message whose source names
// the call; that message is also the record that closes the question in
// the projection.
//
// The only call this method can answer is one the projection lists as
// `continued` on this Session, and it steers a user message into the running
// turn, so it speaks for the person the Session runs for. Plan review and
// approval asks never pass a wait or a timeout, so they never become
// `continued`; a future approval surface must keep asking without
// wait/timeout or gain its own owner-only gate.
//
// It returns whether the question is still continued (false when this
// Session lists no such continued call, or its composition carries no
// Session projections); an accepted reply stays queued until the agent
// admits its user message. A UserQuestionError `BAD_ANSWER` reports a batch
// that does not name each question of the call exactly once; `REPLY_QUEUED`
// a reply already waiting for admission.
func (s *UserQuestionService) Answer(agent coreagent.Agent, callID llm.ToolCallID, answer AskUserQuestionAnswer) (bool, error) {
	if err := s.assertLiveRoot(agent); err != nil {
		return false, err
	}
	// The projection is the authorization: its `continued` entries are exactly
	// the timed asks still answerable, and an approval ask never enters it.
	var question *PendingUserQuestion
	for _, item := range s.continued(agent) {
		if item.CallID == callID {
			question = &item
			break
		}
	}
	if question == nil {
		return false, nil
	}
	sess := agent.Session()
	s.mu.Lock()
	_, queued := s.queuedReplies[sess][callID]
	s.mu.Unlock()
	matches := matchesReply(callID)
	if queued || anyMessage(agent.Inbox().NextTurn(), matches) || anyMessage(agent.Inbox().NextStep(), matches) {
		return false, NewUserQuestionError("a reply is already queued for this question", CodeReplyQueued, nil)
	}
	answered := map[string]bool{}
	for _, item := range answer.Answers {
		answered[item.ID] = true
	}
	complete := len(answered) == len(answer.Answers) && len(question.Questions) == len(answer.Answers)
	for _, item := range question.Questions {
		complete = complete && answered[item.ID]
	}
	if !complete {
		return false, NewUserQuestionError(fmt.Sprintf("the answer batch for %s must name each of its %d questions exactly once", callID, len(question.Questions)), CodeBadAnswer, nil)
	}
	answers := answer.Answers
	if answers == nil {
		answers = []AskUserQuestionAnswerItem{}
	}
	text, err := stringify(struct {
		Kind      string                      `json:"kind"`
		Tool      string                      `json:"tool"`
		CallID    llm.ToolCallID              `json:"callId"`
		Questions []AskUserQuestionItem       `json:"questions"`
		Answers   []AskUserQuestionAnswerItem `json:"answers"`
	}{"answer_to_pending_question", ASK_USER_QUESTION_TOOL, callID, question.Questions, answers})
	if err != nil {
		return false, err
	}
	raw, err := stringify(struct {
		Kind    string         `json:"kind"`
		CallID  llm.ToolCallID `json:"callId"`
		Outcome string         `json:"outcome"`
	}{SourceUserQuestionReply, callID, "answered"})
	if err != nil {
		return false, err
	}
	message := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: SourceUserQuestionReply, Raw: json.RawMessage(raw)})
	s.mu.Lock()
	calls := s.queuedReplies[sess]
	if calls == nil {
		calls = map[llm.ToolCallID]*queuedReply{}
		s.queuedReplies[sess] = calls
	}
	calls[callID] = &queuedReply{messageID: message.ID}
	s.mu.Unlock()
	if err := agent.Steer(message); err != nil {
		s.releaseReply(sess, callID, message.ID)
		return false, err
	}
	return true, nil
}

// AttachWait lets one answer UI hold a live timed wait (the
// `userQuestions/attachWait` stream Remote): it yields one Host-computed
// remaining duration, or no frames once the wait ended. Closing signal
// releases the claim.
func (s *UserQuestionService) AttachWait(signal context.Context, agent coreagent.Agent, callID llm.ToolCallID, yield func(remainingMs int64) error) error {
	if err := s.assertLiveRoot(agent); err != nil {
		return err
	}
	s.mu.Lock()
	wait := s.waits[agent][callID]
	s.mu.Unlock()
	if wait == nil {
		return nil
	}
	return wait.Attach(signal, yield)
}

// AskTimed is a foreground wait whose first settlement the Client decides:
// the Client rejects with `ASK_TIMED_OUT` when its countdown ends, and this
// method maps that code to the pending result. It returns the answer when it
// arrives inside the window, otherwise a pending result, also when no
// connected Client claimed the request by the deadline. A non-integer,
// non-positive, or oversized timeoutMs fails `BAD_TIMEOUT`.
func (s *UserQuestionService) AskTimed(request AskUserQuestionRequest, callID llm.ToolCallID, timeoutMs int64) (TimedUserQuestionResult, error) {
	if timeoutMs < 1 || timeoutMs > 2_147_483_647 {
		return TimedUserQuestionResult{}, NewUserQuestionError("timeout must fit a positive platform timer", CodeBadTimeout, nil)
	}
	if request.Agent == nil {
		return TimedUserQuestionResult{}, NewUserQuestionError("human interaction requires the exact live calling agent when an agent is supplied", CodeCallerNotLive, nil)
	}
	if err := s.assertLiveRoot(request.Agent); err != nil {
		return TimedUserQuestionResult{}, err
	}
	agent := request.Agent
	s.mu.Lock()
	calls := s.waits[agent]
	if calls == nil {
		calls = map[llm.ToolCallID]*TimedQuestionWait{}
	}
	if _, exists := calls[callID]; exists {
		s.mu.Unlock()
		return TimedUserQuestionResult{}, NewUserQuestionError("the question call already has a foreground wait", CodeDuplicateWait, nil)
	}
	wait := NewTimedQuestionWait(now().Add(time.Duration(timeoutMs)*time.Millisecond), request.Signal,
		NewUserQuestionError("ask_user_question timed out before the user answered", CodeAskTimedOut, nil))
	calls[callID] = wait
	s.waits[agent] = calls
	s.mu.Unlock()
	defer func() {
		wait.Close(abortedQuestion(nil))
		s.mu.Lock()
		delete(calls, callID)
		if len(calls) == 0 && s.waits[agent] != nil && len(s.waits[agent]) == 0 {
			delete(s.waits, agent)
		}
		s.mu.Unlock()
	}()
	answer, err := func() (AskUserQuestionAnswer, error) {
		timed := request
		timed.Signal = wait.Signal()
		timed.Wait = &RequestWait{CallID: callID, Timed: true}
		answer, err := s.Ask(timed)
		if err == nil {
			return answer, nil
		}
		if wait.Signal().Err() != nil {
			return answer, context.Cause(wait.Signal())
		}
		if harness, ok := AsUserQuestionError(err); ok && harness.Code == CodeNoProvider {
			<-wait.Done()
			return answer, context.Cause(wait.Signal())
		}
		return answer, err
	}()
	if err == nil {
		return TimedUserQuestionResult{Answer: &answer}, nil
	}
	if harness, ok := AsUserQuestionError(err); ok && harness.Code == CodeAskTimedOut {
		return TimedUserQuestionResult{Pending: true, CallID: callID}, nil
	}
	if wait.Signal().Err() != nil {
		return TimedUserQuestionResult{}, abortedQuestion(err)
	}
	return TimedUserQuestionResult{}, err
}

func (s *UserQuestionService) validate(request AskUserQuestionRequest) error {
	for _, question := range request.Questions {
		intent := question.Intent
		if intent == nil {
			continue
		}
		labels := []string{intent.Approve}
		if intent.Kind == IntentApproval {
			labels = append(labels, intent.Reject)
			if intent.Always != nil {
				labels = append(labels, *intent.Always)
			}
		}
		unoffered, missing := "", false
		for _, label := range labels {
			offered := false
			for _, option := range question.Options {
				if option.Label == label {
					offered = true
					break
				}
			}
			if !offered {
				unoffered, missing = label, true
				break
			}
		}
		if missing {
			if intent.Kind == IntentPlanReview {
				return NewUserQuestionError(fmt.Sprintf("question %s declares intent %s whose approve label %s names none of its options",
					question.ID, intent.Kind, mustStringify(intent.Approve)), CodeBadIntent, nil)
			}
			return NewUserQuestionError(fmt.Sprintf("question %s declares intent %s whose action label %s names none of its options",
				question.ID, intent.Kind, mustStringify(unoffered)), CodeBadIntent, nil)
		}
		if question.Detail == nil {
			detail := "detail it reviews"
			if intent.Kind == IntentApproval {
				detail = "scope detail it requires"
			}
			return NewUserQuestionError(fmt.Sprintf("question %s declares intent %s without the %s", question.ID, intent.Kind, detail), CodeBadIntent, nil)
		}
		if intent.Kind == IntentApproval {
			if len(request.Questions) != 1 {
				return NewUserQuestionError(fmt.Sprintf("approval presentation requires one question; received %d", len(request.Questions)), CodeBadIntent, nil)
			}
			if question.MultiSelect != nil && *question.MultiSelect {
				return NewUserQuestionError(fmt.Sprintf("approval question %s does not support multiSelect", question.ID), CodeBadIntent, nil)
			}
			if request.Wait != nil {
				return NewUserQuestionError(fmt.Sprintf("approval question %s requires a blocking request without wait", question.ID), CodeBadIntent, nil)
			}
			distinct := map[string]bool{}
			for _, label := range labels {
				distinct[label] = true
			}
			if len(distinct) != len(labels) {
				return NewUserQuestionError(fmt.Sprintf("approval question %s requires distinct action labels; received %s", question.ID, mustStringify(labels)), CodeBadIntent, nil)
			}
			if len(question.Options) != len(labels) {
				return NewUserQuestionError(fmt.Sprintf("approval question %s requires %d options matching its actions; received %d", question.ID, len(labels), len(question.Options)), CodeBadIntent, nil)
			}
		}
	}
	return nil
}

func mustStringify(value any) string {
	text, _ := stringify(value)
	return text
}

// Ask asks the scoped answerer waterfall and waits for the user's answer.
//
// When a caller supplies an agent, human interaction is valid only for the
// exact live instance of an ordinary Session. Explicit subagent origin
// rejects delegated callers; historical ordinary forks may retain parent
// metadata and still ask normally.
//
// UserQuestionError codes: `ASK_ABORTED` when the supplied signal is
// already or becomes aborted, `CALLER_NOT_LIVE` when a supplied agent is not
// the registry's exact live instance, `DELEGATED_CALLER` when that live agent
// has subagent origin, or `PROVIDER_ERROR`, keeping the original message,
// when an answerer fails with an error that is not a HarnessError; a coded
// HarnessError from an answerer keeps its name and code.
func (s *UserQuestionService) Ask(request AskUserQuestionRequest) (AskUserQuestionAnswer, error) {
	if request.Signal != nil && request.Signal.Err() != nil {
		return AskUserQuestionAnswer{}, abortedQuestion(nil)
	}
	if len(request.Questions) == 0 {
		return AskUserQuestionAnswer{}, NewUserQuestionError("ask_user_question requires at least one question", CodeEmptyQuestions, nil)
	}
	if request.Agent != nil {
		if err := s.assertLiveRoot(request.Agent); err != nil {
			return AskUserQuestionAnswer{}, err
		}
	}
	if err := s.validate(request); err != nil {
		return AskUserQuestionAnswer{}, err
	}
	noAnswerer := func(context.Context) (AskUserQuestionAnswer, error) {
		return AskUserQuestionAnswer{}, NewUserQuestionError("no user-questions answerer accepted the request", CodeNoProvider, nil)
	}
	answer, err := func() (answer AskUserQuestionAnswer, err error) {
		defer func() {
			if recovered := recover(); recovered != nil {
				if e, ok := recovered.(error); ok {
					err = e
				} else {
					err = fmt.Errorf("%v", recovered)
				}
			}
		}()
		// An agentless request carries no scope target: only unscoped
		// answerers see it.
		return coreagent.Waterfall(coreagent.AgentEvents(s.ctx, request.Agent, nil), request.Signal, EventRequest, request, noAnswerer)
	}()
	if err == nil {
		return answer, nil
	}
	restored := restoreUserQuestionError(err)
	if _, ok := AsUserQuestionError(restored); ok {
		return AskUserQuestionAnswer{}, restored
	}
	if request.Signal != nil && request.Signal.Err() != nil {
		return AskUserQuestionAnswer{}, abortedQuestion(err)
	}
	if _, ok := dsherror.CodeOf(restored); ok {
		return AskUserQuestionAnswer{}, restored
	}
	return AskUserQuestionAnswer{}, NewUserQuestionError(err.Error(), CodeProviderError, err)
}

// dispose closes every foreground wait as aborted.
func (s *UserQuestionService) dispose() {
	s.mu.Lock()
	var waits []*TimedQuestionWait
	for _, calls := range s.waits {
		for _, wait := range calls {
			waits = append(waits, wait)
		}
	}
	s.waits = map[coreagent.Agent]map[llm.ToolCallID]*TimedQuestionWait{}
	s.mu.Unlock()
	for _, wait := range waits {
		wait.Close(abortedQuestion(nil))
	}
}

// OnRequest registers a `user-questions/request` answerer on ctx: an
// agent-scoped context receives only that agent's requests. Return an
// answer to claim the request or call next() to delegate.
func OnRequest(ctx cordis.Context, listener func(c context.Context, req AskUserQuestionRequestEvent, next func() (AskUserQuestionAnswer, error)) (AskUserQuestionAnswer, error)) (*cordis.Disposer, error) {
	return coreagent.OnWaterfall(ctx, EventRequest, listener)
}

// --- Remote surface ---

type answerArgs struct {
	Agent  coreagent.Agent       `remote:"agent,lookup"`
	CallID llm.ToolCallID        `remote:"callId"`
	Answer AskUserQuestionAnswer `remote:"answer"`
}

type attachWaitArgs struct {
	Agent  coreagent.Agent `remote:"agent,lookup"`
	CallID llm.ToolCallID  `remote:"callId"`
}

// RemainingFrame is one `userQuestions/attachWait` frame.
type RemainingFrame struct {
	RemainingMs int64 `json:"remainingMs"`
}

// ConfigSchema is DSH `UserQuestionService.Config`: no settings.
var ConfigSchema = schemastery.Object()

// Plugin is the `@deepseek-ai/dsh-user-questions` Loader row: it provides
// `ctx.userQuestions` and the `userQuestions/*` Remote methods.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "user-questions" }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin. Session projections are optional: the
// `userQuestions` projection is registered while `sessionProjections` is
// available.
func (*Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	service := newService(ctx)
	if _, err := ctx.EffectLabeled("userQuestions: foreground waits", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(service.dispose)}
	}); err != nil {
		return err
	}
	if _, err := coreagent.OnInboxClaimed(ctx, func(payload coreagent.InboxClaimedPayload) error {
		service.onClaimed(payload)
		return nil
	}); err != nil {
		return err
	}
	if _, err := coreagent.OnInboxDiscarded(ctx, func(payload coreagent.InboxDiscardedPayload) error {
		if callID, ok := replyCallID(payload.Message.Source); ok && payload.Agent != nil {
			service.releaseReply(payload.Agent.Session(), callID, payload.Message.ID)
		}
		return nil
	}); err != nil {
		return err
	}
	if _, err := session.OnEvent(ctx, service.onSessionEvent); err != nil {
		return err
	}
	// DSH WeakMap<Session>: drop a disposed Session's queued replies.
	if _, err := session.OnDisposed(ctx, func(sess *session.Session) {
		service.mu.Lock()
		delete(service.queuedReplies, sess)
		service.mu.Unlock()
	}); err != nil {
		return err
	}
	if _, err := ctx.Inject([]string{sessionprojection.ServiceName}, func(scope cordis.Context) error {
		handle, err := sessionprojection.Register(scope, ProjectionDefinition())
		if err != nil {
			return err
		}
		service.mu.Lock()
		service.handle = handle
		service.mu.Unlock()
		_, err = scope.EffectLabeled("userQuestions: projection handle", func() cordis.Effect {
			return cordis.Effect{cordis.CleanupOf(func() {
				service.mu.Lock()
				if service.handle == handle {
					service.handle = nil
				}
				service.mu.Unlock()
			})}
		})
		return err
	}); err != nil {
		return err
	}
	if _, err := gateway.Register(ctx, userQuestionMethods...); err != nil {
		return err
	}
	_, err := ctx.Provide(Key, service)
	return err
}

// userQuestionOf resolves the service owning one invocation of this package.
// The Gateway already refused the call when the service is absent.
func userQuestionOf(inv *gateway.Invocation) *UserQuestionService {
	return gateway.MustReceiver[*UserQuestionService](inv)
}

// userQuestionMethods is this package's static Remote surface, declared at
// package load (see packages/api/gateway/static.go).
// userQuestionService is the option every method here carries: the Cordis key
// checked (and resolved) at call time.
var userQuestionService = gateway.WithService(ServiceName)

var userQuestionMethods = []gateway.Method{
	gateway.Unary(ServiceName, "answer", func(inv *gateway.Invocation, args answerArgs) (bool, error) {
		return userQuestionOf(inv).Answer(args.Agent, args.CallID, args.Answer)
	}, gateway.WithService(ServiceName)),
	gateway.Stream(ServiceName, "attachWait", func(inv *gateway.Invocation, args attachWaitArgs, yield func(RemainingFrame) error) error {
		return userQuestionOf(inv).AttachWait(inv.Signal, args.Agent, args.CallID, func(remainingMs int64) error {
			return yield(RemainingFrame{RemainingMs: remainingMs})
		})
	}, gateway.WithService(ServiceName), gateway.WithCancellation()),
}

func init() { gateway.Declare(PackageName, userQuestionMethods...) }
