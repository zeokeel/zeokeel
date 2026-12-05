// Port of DSH packages/sdk/server/src/user-questions.ts.
//
// Native SDK adapter for the shared user-questions seam.

package sdkserver

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	userquestions "github.com/zeokeel/zeokeel/packages/interaction/user-questions"
	"github.com/zeokeel/zeokeel/packages/sdk/protocol"
)

// SdkUserQuestionBridge owns question forwarding and cancellation for one SDK
// transport.
type SdkUserQuestionBridge struct {
	ctx       cordis.Context
	transport protocol.Peer
	ownsAgent func(agent coreagent.Agent) bool

	mu             sync.Mutex
	enabled        bool
	questionShutdn context.Context
	cancelShutdown context.CancelCauseFunc
	unregister     *cordis.Disposer
}

// NewSdkUserQuestionBridge subscribes to the `user-questions/request`
// waterfall. Enabled is false until the host advertises an answerer at
// initialization.
func NewSdkUserQuestionBridge(
	ctx cordis.Context,
	transport protocol.Peer,
	ownsAgent func(agent coreagent.Agent) bool,
) (*SdkUserQuestionBridge, error) {
	shutdown, cancel := context.WithCancelCause(context.Background())
	bridge := &SdkUserQuestionBridge{
		ctx:            ctx,
		transport:      transport,
		ownsAgent:      ownsAgent,
		questionShutdn: shutdown,
		cancelShutdown: cancel,
	}
	disposer, err := userquestions.OnRequest(ctx,
		func(c context.Context, request userquestions.AskUserQuestionRequest,
			next func() (userquestions.AskUserQuestionAnswer, error)) (userquestions.AskUserQuestionAnswer, error) {
			agent := request.Agent
			if !bridge.Enabled() || agent == nil || !ownsAgent(agent) {
				return next()
			}
			return bridge.ask(c, request, string(agent.Session().ID()))
		})
	if err != nil {
		cancel(nil)
		return nil, err
	}
	bridge.unregister = disposer
	return bridge, nil
}

// Enabled reports whether the host advertised an answerer.
func (b *SdkUserQuestionBridge) Enabled() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.enabled
}

// SetEnabled admits or stops host questions.
func (b *SdkUserQuestionBridge) SetEnabled(enabled bool) {
	b.mu.Lock()
	b.enabled = enabled
	b.mu.Unlock()
}

// Close stops admission and cancels outstanding questions before SDK Agents
// drain.
func (b *SdkUserQuestionBridge) Close() {
	b.SetEnabled(false)
	b.mu.Lock()
	unregister := b.unregister
	b.unregister = nil
	b.mu.Unlock()
	if unregister != nil {
		unregister.Dispose()
	}
	b.cancelShutdown(userquestions.NewUserQuestionError("SDK server is shutting down", userquestions.CodeAskAborted, nil))
}

func (b *SdkUserQuestionBridge) ask(
	c context.Context, request userquestions.AskUserQuestionRequest, sessionID string,
) (userquestions.AskUserQuestionAnswer, error) {
	params := protocol.SdkUserQuestionRequest{
		RequestID: newRequestID(),
		SessionID: sessionID,
		Questions: request.Questions,
	}
	// DSH composes the request signal with the bridge's shutdown signal.
	if c == nil {
		c = context.Background()
	}
	signal, cancel := context.WithCancelCause(c)
	defer cancel(nil)
	stopShutdown := context.AfterFunc(b.questionShutdn, func() {
		cancel(context.Cause(b.questionShutdn))
	})
	defer stopShutdown()
	if cause := context.Cause(signal); cause != nil {
		return userquestions.AskUserQuestionAnswer{}, abortQuestionError(signal)
	}
	questionIDs := make([]string, 0, len(request.Questions))
	for _, question := range request.Questions {
		questionIDs = append(questionIDs, question.ID)
	}
	// The cancellation notification must reach the host once, before the
	// request settles. The abort listener reports it as soon as the signal is
	// cancelled; the settled-request path re-checks so the notification is
	// always delivered before the question result is (a late answer still counts
	// as settled).
	notified := &onceNotifier{}
	notifyCancelled := func() {
		if notified.once() {
			b.transport.Notify(protocol.NotificationUserQuestionCancelled, protocol.SdkUserQuestionCancelled{
				RequestID: params.RequestID,
				SessionID: sessionID,
			})
		}
	}
	stopCancelled := context.AfterFunc(signal, notifyCancelled)
	defer stopCancelled()

	raw, err := b.transport.Request(signal, protocol.MethodUserQuestionAsk, params)
	if err != nil {
		if harness, ok := userquestions.AsUserQuestionError(err); ok {
			return userquestions.AskUserQuestionAnswer{}, harness
		}
		if context.Cause(signal) != nil {
			notifyCancelled()
			return userquestions.AskUserQuestionAnswer{}, userquestions.NewUserQuestionError(
				"SDK user question was cancelled", userquestions.CodeAskAborted, err)
		}
		return userquestions.AskUserQuestionAnswer{}, userquestions.NewUserQuestionError(
			"SDK host could not answer the user question", userquestions.CodeProviderError, err)
	}
	return parseHostAnswer(raw, questionIDs)
}

// parseHostAnswer validates the untrusted host response before it enters a
// tool result or approval decision.
func parseHostAnswer(raw json.RawMessage, questionIDs []string) (userquestions.AskUserQuestionAnswer, error) {
	badAnswer := func() (userquestions.AskUserQuestionAnswer, error) {
		return userquestions.AskUserQuestionAnswer{}, userquestions.NewUserQuestionError(
			"SDK host must answer each question id exactly once with selected labels and optional custom text",
			userquestions.CodeBadAnswer, nil)
	}
	var shape map[string]json.RawMessage
	if err := json.Unmarshal(raw, &shape); err != nil || shape == nil {
		return badAnswer()
	}
	if dismissed, ok := shape["cancelled"]; ok {
		var cancelled bool
		if json.Unmarshal(dismissed, &cancelled) != nil || !cancelled || len(shape) != 1 {
			return badAnswer()
		}
		return userquestions.AskUserQuestionAnswer{}, userquestions.NewUserQuestionError(
			"The user dismissed the SDK question", "ASK_CANCELLED", nil)
	}
	answersRaw, ok := shape["answers"]
	if !ok {
		return badAnswer()
	}
	var items []struct {
		ID       *string   `json:"id"`
		Selected *[]string `json:"selected"`
		Custom   *string   `json:"custom"`
	}
	if err := json.Unmarshal(answersRaw, &items); err != nil || items == nil {
		return badAnswer()
	}
	answers := make([]userquestions.AskUserQuestionAnswerItem, 0, len(items))
	for _, item := range items {
		if item.ID == nil || item.Selected == nil {
			return badAnswer()
		}
		for _, label := range *item.Selected {
			if label == "" {
				// Labels are plain strings; an empty label is still a string.
				break
			}
		}
		answers = append(answers, userquestions.AskUserQuestionAnswerItem{
			ID: *item.ID, Selected: *item.Selected, Custom: item.Custom,
		})
	}
	seen := map[string]bool{}
	for _, answer := range answers {
		if seen[answer.ID] {
			return badAnswer()
		}
		seen[answer.ID] = true
	}
	if len(answers) != len(questionIDs) {
		return badAnswer()
	}
	for _, id := range questionIDs {
		if !seen[id] {
			return badAnswer()
		}
	}
	return userquestions.AskUserQuestionAnswer{Answers: answers}, nil
}

// abortQuestionError maps a cancelled question context to the DSH aborted
// question error.
func abortQuestionError(signal context.Context) error {
	return userquestions.NewUserQuestionError("SDK user question was cancelled", userquestions.CodeAskAborted,
		context.Cause(signal))
}

type onceNotifier struct {
	mu sync.Mutex
	on bool
}

func (n *onceNotifier) once() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.on {
		return false
	}
	n.on = true
	return true
}

// newRequestID mints DSH's randomUUID-equivalent request identity.
func newRequestID() string {
	buffer := make([]byte, 16)
	if _, err := rand.Read(buffer); err != nil {
		panic(err)
	}
	return hex.EncodeToString(buffer[0:4]) + "-" + hex.EncodeToString(buffer[4:6]) + "-" +
		hex.EncodeToString(buffer[6:8]) + "-" + hex.EncodeToString(buffer[8:10]) + "-" +
		hex.EncodeToString(buffer[10:16])
}
