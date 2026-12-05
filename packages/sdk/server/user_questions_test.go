// Port of the cases in DSH packages/sdk/server/tests/user-questions.spec.ts that
// exercise the SDK bridge: forwarding, the untrusted-answer validation, explicit
// dismissal, and the no-answerer path.

package sdkserver

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	userquestions "github.com/zeokeel/zeokeel/packages/interaction/user-questions"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sdk/protocol"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

var testQuestions = []userquestions.AskUserQuestionItem{
	{ID: "format", Question: "Which format?", Options: []userquestions.AskUserQuestionOption{
		{Label: "CSV"}, {Label: "JSON"},
	}},
}

// questionFixture boots a server whose scripted model answers "ready" and lets
// the host answer one question.
func questionFixture(t *testing.T, hostQuestions bool, answer func(ctx context.Context, params json.RawMessage) (any, error)) (*Server, *recordingTransport, coreagent.Agent) {
	t.Helper()
	root, _ := sdkBench(t, agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("ready")))
	if fiber, err := root.Plugin(&userquestions.Plugin{}, nil); err != nil {
		t.Fatal(err)
	} else if fiber.State() != cordis.Active {
		t.Fatalf("user-questions: %v %v", fiber.State(), fiber.Error())
	}
	transport := newRecordingTransport()
	if answer != nil {
		transport.Answer(protocol.MethodUserQuestionAsk, answer)
	}
	server := startServer(t, root, transport, Options{})
	capabilities := &protocol.SdkCapabilities{UserQuestions: ptr(hostQuestions)}
	if _, err := server.Initialize(protocol.InitializeParams{
		CWD: t.TempDir(), Provider: "mock", Model: "mock", Capabilities: capabilities,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := server.Prompt(protocol.SessionPromptParams{
		SessionID:     "main",
		ContentBlocks: []protocol.SdkPromptContentBlock{protocol.NewPromptContentBlock(llm.TextBlock("start"))},
	}); err != nil {
		t.Fatal(err)
	}
	if err := server.Wait(protocol.SessionWaitParams{SessionID: "main"}); err != nil {
		t.Fatal(err)
	}
	agents, _ := cordis.Get(root, coreagent.Key)
	agent, ok := agents.Get("main")
	if !ok {
		t.Fatal("agent missing")
	}
	return server, transport, agent
}

func TestUserQuestionForwardsTheHostAnswer(t *testing.T) {
	answer := map[string]any{"answers": []any{
		map[string]any{"id": "format", "selected": []any{"CSV"}, "custom": "include a header"},
	}}
	server, transport, agent := questionFixture(t, true, func(context.Context, json.RawMessage) (any, error) { return answer, nil })
	service, ok := cordis.Get(server.ctx, userquestions.Key)
	if !ok {
		t.Fatal("userQuestions service missing")
	}
	result, err := service.Ask(userquestions.AskUserQuestionRequest{Agent: agent, Questions: testQuestions})
	if err != nil {
		t.Fatalf("ask: %v", err)
	}
	if len(result.Answers) != 1 || result.Answers[0].ID != "format" ||
		len(result.Answers[0].Selected) != 1 || result.Answers[0].Selected[0] != "CSV" ||
		result.Answers[0].Custom == nil || *result.Answers[0].Custom != "include a header" {
		t.Fatalf("answer = %+v", result)
	}
	transport.mu.Lock()
	requests := append([]recordedRequest{}, transport.requests...)
	transport.mu.Unlock()
	if len(requests) != 1 || requests[0].method != protocol.MethodUserQuestionAsk {
		t.Fatalf("requests = %+v", requests)
	}
	var params protocol.SdkUserQuestionRequest
	if err := json.Unmarshal(requests[0].params, &params); err != nil {
		t.Fatal(err)
	}
	if params.RequestID == "" || params.SessionID != "main" || len(params.Questions) != 1 ||
		params.Questions[0].ID != "format" {
		t.Fatalf("params = %+v", params)
	}
	for _, notification := range transport.Notifications(protocol.NotificationUserQuestionCancelled) {
		t.Fatalf("unexpected cancellation notification: %s", notification)
	}
}

func TestUserQuestionKeepsNativeAnswerersWithoutHostSupport(t *testing.T) {
	server, transport, agent := questionFixture(t, false, func(context.Context, json.RawMessage) (any, error) {
		return nil, errors.New("must not ask the host")
	})
	service, _ := cordis.Get(server.ctx, userquestions.Key)
	_, err := service.Ask(userquestions.AskUserQuestionRequest{Agent: agent, Questions: testQuestions})
	if err == nil {
		t.Fatal("ask succeeded without an answerer")
	}
	if _, ok := userquestions.AsUserQuestionError(err); !ok {
		t.Fatalf("error = %v", err)
	}
	// A native answerer registered after the fact still answers.
	if _, err := userquestions.OnRequest(server.ctx, func(context.Context, userquestions.AskUserQuestionRequestEvent,
		func() (userquestions.AskUserQuestionAnswer, error)) (userquestions.AskUserQuestionAnswer, error) {
		return userquestions.AskUserQuestionAnswer{Answers: []userquestions.AskUserQuestionAnswerItem{
			{ID: "format", Selected: []string{"JSON"}},
		}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	result, err := service.Ask(userquestions.AskUserQuestionRequest{Agent: agent, Questions: testQuestions})
	if err != nil {
		t.Fatalf("native ask: %v", err)
	}
	if result.Answers[0].Selected[0] != "JSON" {
		t.Fatalf("answer = %+v", result)
	}
	transport.mu.Lock()
	defer transport.mu.Unlock()
	if len(transport.requests) != 0 {
		t.Fatalf("host was asked: %+v", transport.requests)
	}
}

func TestUserQuestionRejectsInvalidHostAnswers(t *testing.T) {
	invalid := []string{
		"null",
		"42",
		"{}",
		`{"answers":false}`,
		`{"answers":[null]}`,
		`{"answers":["wrong"]}`,
		`{"answers":[{"selected":[]}]}`,
		`{"answers":[{"id":42,"selected":[]}]}`,
		`{"answers":[{"id":"format"}]}`,
		`{"answers":[{"id":"format","selected":false}]}`,
		`{"answers":[]}`,
		`{"answers":[{"id":"wrong","selected":[]}]}`,
		`{"answers":[{"id":"format","selected":[]},{"id":"format","selected":[]}]}`,
		`{"answers":[{"id":"format","selected":[1]}]}`,
		`{"answers":[{"id":"format","selected":[],"custom":false}]}`,
		`{"cancelled":false}`,
		`{"cancelled":true,"answers":[]}`,
	}
	for _, payload := range invalid {
		payload := payload
		t.Run(payload, func(t *testing.T) {
			server, _, agent := questionFixture(t, true, func(context.Context, json.RawMessage) (any, error) {
				return json.RawMessage(payload), nil
			})
			service, _ := cordis.Get(server.ctx, userquestions.Key)
			_, err := service.Ask(userquestions.AskUserQuestionRequest{Agent: agent, Questions: testQuestions})
			harness, ok := userquestions.AsUserQuestionError(err)
			if !ok || harness.Code != userquestions.CodeBadAnswer {
				t.Fatalf("error = %v, want BAD_ANSWER", err)
			}
		})
	}
}

func TestUserQuestionMapsExplicitDismissal(t *testing.T) {
	server, transport, agent := questionFixture(t, true, func(context.Context, json.RawMessage) (any, error) {
		return map[string]any{"cancelled": true}, nil
	})
	service, _ := cordis.Get(server.ctx, userquestions.Key)
	_, err := service.Ask(userquestions.AskUserQuestionRequest{Agent: agent, Questions: testQuestions})
	harness, ok := userquestions.AsUserQuestionError(err)
	if !ok || harness.Code != "ASK_CANCELLED" {
		t.Fatalf("error = %v", err)
	}
	transport.mu.Lock()
	defer transport.mu.Unlock()
	for _, notification := range transport.notifications {
		if notification.method == protocol.NotificationUserQuestionCancelled {
			t.Fatalf("unexpected cancellation notification: %s", notification.params)
		}
	}
}

func TestUserQuestionReportsHostFailure(t *testing.T) {
	server, _, agent := questionFixture(t, true, func(context.Context, json.RawMessage) (any, error) {
		return nil, errors.New("host disconnected")
	})
	service, _ := cordis.Get(server.ctx, userquestions.Key)
	_, err := service.Ask(userquestions.AskUserQuestionRequest{Agent: agent, Questions: testQuestions})
	harness, ok := userquestions.AsUserQuestionError(err)
	if !ok || harness.Code != userquestions.CodeProviderError {
		t.Fatalf("error = %v, want PROVIDER_ERROR", err)
	}
}

func TestUserQuestionCancelsAnOutstandingHostRequest(t *testing.T) {
	entered := make(chan struct{})
	answer := func(ctx context.Context, _ json.RawMessage) (any, error) {
		close(entered)
		<-ctx.Done()
		return nil, context.Cause(ctx)
	}
	server, transport, agent := questionFixture(t, true, answer)
	service, _ := cordis.Get(server.ctx, userquestions.Key)
	signal, cancel := context.WithCancelCause(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := service.Ask(userquestions.AskUserQuestionRequest{Agent: agent, Questions: testQuestions, Signal: signal})
		done <- err
	}()
	<-entered
	cancel(errors.New("user cancelled the tool"))
	err := <-done
	harness, ok := userquestions.AsUserQuestionError(err)
	if !ok || harness.Code != userquestions.CodeAskAborted {
		t.Fatalf("error = %v, want ASK_ABORTED", err)
	}
	// The cancellation notification is delivered from the abort listener; the
	// kernel's waterfall returns to the caller as soon as the signal is
	// cancelled, so the notification may land just after the rejection (see
	// PARITY deviation 10). Wait for it instead of assuming the order.
	deadline := time.Now().Add(time.Second)
	for {
		transport.mu.Lock()
		notified := false
		for _, notification := range transport.notifications {
			if notification.method != protocol.NotificationUserQuestionCancelled {
				continue
			}
			if !strings.Contains(string(notification.params), `"sessionId":"main"`) {
				transport.mu.Unlock()
				t.Fatalf("cancellation = %s", notification.params)
			}
			notified = true
		}
		transport.mu.Unlock()
		if notified {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no user-question.cancelled notification")
		}
		time.Sleep(time.Millisecond)
	}
}
