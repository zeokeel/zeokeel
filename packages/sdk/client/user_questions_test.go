// Port of DSH packages/sdk/client/tests/user-questions.spec.ts.
//
// The client-side answerer for runtime-to-host user questions: capability
// advertisement, answering, dismissal, rejection, duplicate identity,
// cancellation, and teardown.

package sdkclient

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/interaction/user-questions"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sdk/protocol"
)

// questionClientOptions are the runtime options for the question fixture.
func questionClientOptions(t *testing.T) RuntimeProcessOptions {
	options := fakeRuntimeOptions(t, "questions")
	options.RequestTimeoutMs = 5_000
	return options
}

// startQuestionClient creates and starts one client over the question fixture.
func startQuestionClient(t *testing.T, answer OnUserQuestion) *Client {
	t.Helper()
	client := NewClientWithRuntime(Options{OnUserQuestion: answer}, questionClientOptions(t))
	if err := client.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

// initializeQuestionClient runs the handshake and returns the advertised
// capabilities the fixture echoed.
func initializeQuestionClient(t *testing.T, client *Client) string {
	t.Helper()
	identity, err := client.Initialize(protocol.InitializeParams{CWD: "/fake/workspace", Provider: "mock", Model: "mock"})
	if err != nil {
		t.Fatalf("initialize: %v", err)
	}
	return identity.ServerInfo.Version
}

// questionRoundTrip sends one test/question request and returns the runtime's
// answer envelope.
func questionRoundTrip(t *testing.T, client *Client, params map[string]any) map[string]any {
	t.Helper()
	raw, err := client.Request(context.Background(), "test/question", params, nil)
	if err != nil {
		t.Fatalf("test/question: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("test/question result: %v", err)
	}
	return out
}

// TestUserQuestionAdvertisesTheCallbackAndAnswers is DSH's `advertises a
// callback and answers a runtime request`.
func TestUserQuestionAdvertisesTheCallbackAndAnswers(t *testing.T) {
	answer := protocol.SdkUserQuestionResult{Answer: userquestions.AskUserQuestionAnswer{
		Answers: []userquestions.AskUserQuestionAnswerItem{{ID: "format", Selected: []string{"CSV"}}},
	}}
	seen := []string{}
	var mu sync.Mutex
	client := startQuestionClient(t, func(ctx context.Context, request protocol.SdkUserQuestionRequest) (protocol.SdkUserQuestionResult, error) {
		if ctx.Err() != nil {
			t.Errorf("the callback signal was already cancelled")
		}
		mu.Lock()
		seen = append(seen, request.SessionID)
		mu.Unlock()
		return answer, nil
	})
	if version := initializeQuestionClient(t, client); version != `{"userQuestions":true}` {
		t.Fatalf("advertised capabilities = %s", version)
	}
	result := questionRoundTrip(t, client, map[string]any{})
	encoded, _ := json.Marshal(result)
	want := `{"answer":{"answers":[{"id":"format","selected":["CSV"]}]},"error":null}`
	if string(encoded) != want {
		t.Fatalf("result = %s, want %s", encoded, want)
	}
	if len(seen) != 1 || seen[0] != "main" {
		t.Fatalf("seen sessions = %v", seen)
	}
}

// TestUserQuestionWithoutACallbackIsReported is DSH's `does not advertise a
// missing callback and reports an unexpected question instead of hanging`.
func TestUserQuestionWithoutACallbackIsReported(t *testing.T) {
	client := startQuestionClient(t, nil)
	if version := initializeQuestionClient(t, client); version != "null" {
		t.Fatalf("advertised capabilities = %s", version)
	}
	result := questionRoundTrip(t, client, map[string]any{})
	errPayload, _ := result["error"].(map[string]any)
	message, _ := errPayload["message"].(string)
	if !strings.Contains(message, "onUserQuestion") {
		t.Fatalf("error = %v", result["error"])
	}
}

// TestUserQuestionForwardsAnExplicitDismissal is DSH's `forwards a user
// dismissal as a result distinct from callback failure`.
func TestUserQuestionForwardsAnExplicitDismissal(t *testing.T) {
	client := startQuestionClient(t, func(context.Context, protocol.SdkUserQuestionRequest) (protocol.SdkUserQuestionResult, error) {
		return protocol.SdkUserQuestionResult{Cancelled: true}, nil
	})
	initializeQuestionClient(t, client)
	result := questionRoundTrip(t, client, map[string]any{})
	encoded, _ := json.Marshal(result)
	if string(encoded) != `{"answer":{"cancelled":true},"error":null}` {
		t.Fatalf("result = %s", encoded)
	}
}

// TestUserQuestionRejectsUnsupportedOrMalformedRequests is DSH's `rejects
// unsupported or malformed runtime requests`.
func TestUserQuestionRejectsUnsupportedOrMalformedRequests(t *testing.T) {
	called := false
	client := startQuestionClient(t, func(context.Context, protocol.SdkUserQuestionRequest) (protocol.SdkUserQuestionResult, error) {
		called = true
		return protocol.SdkUserQuestionResult{}, errors.New("invalid requests must not reach the host")
	})
	initializeQuestionClient(t, client)

	result := questionRoundTrip(t, client, map[string]any{"method": "unexpected/request"})
	message := errorMessageOf(t, result)
	if !strings.Contains(message, "unknown runtime request") {
		t.Fatalf("unsupported request error = %q", message)
	}

	// A questions array with a missing identity is rejected before the callback.
	raw, err := client.Request(context.Background(), "test/question", map[string]any{
		"raw": `{"questions":[{"question":"Missing identity"}]}`,
	}, nil)
	if err != nil {
		t.Fatalf("test/question: %v", err)
	}
	var malformed map[string]any
	if err := json.Unmarshal(raw, &malformed); err != nil {
		t.Fatal(err)
	}
	if message := errorMessageOf(t, malformed); !strings.Contains(message, "requires requestId, sessionId, and questions") {
		t.Fatalf("malformed envelope error = %q", message)
	}
	if called {
		t.Fatal("a malformed question reached the host")
	}
}

// TestUserQuestionRejectsADuplicateIdentity is DSH's `rejects a duplicate
// question identity without cancelling the original host callback`.
func TestUserQuestionRejectsADuplicateIdentity(t *testing.T) {
	entered := make(chan context.Context, 1)
	release := make(chan struct{})
	answer := protocol.SdkUserQuestionResult{Answer: userquestions.AskUserQuestionAnswer{
		Answers: []userquestions.AskUserQuestionAnswerItem{{ID: "format", Selected: []string{"CSV"}}},
	}}
	client := startQuestionClient(t, func(ctx context.Context, _ protocol.SdkUserQuestionRequest) (protocol.SdkUserQuestionResult, error) {
		entered <- ctx
		<-release
		return answer, nil
	})
	initializeQuestionClient(t, client)

	type result struct {
		payload map[string]any
		err     error
	}
	original := make(chan result, 1)
	go func() {
		raw, err := client.Request(context.Background(), "test/question", map[string]any{
			"requestId": "shared", "sessionId": "main",
		}, nil)
		payload := map[string]any{}
		if err == nil {
			_ = json.Unmarshal(raw, &payload)
		}
		original <- result{payload: payload, err: err}
	}()
	ctx := <-entered

	duplicate := questionRoundTrip(t, client, map[string]any{"requestId": "shared", "sessionId": "main"})
	if message := errorMessageOf(t, duplicate); !strings.Contains(message, "duplicate") {
		t.Fatalf("duplicate error = %q", message)
	}
	if ctx.Err() != nil {
		t.Fatal("the duplicate cancelled the original question")
	}
	close(release)
	first := <-original
	if first.err != nil {
		t.Fatalf("original question: %v", first.err)
	}
	if _, failed := first.payload["error"]; failed && first.payload["error"] != nil {
		t.Fatalf("original error = %v", first.payload["error"])
	}
}

// TestUserQuestionReportsRuntimeCancellation is DSH's `notifies a callback of
// cancellation and ignores its later answer`.
func TestUserQuestionReportsRuntimeCancellation(t *testing.T) {
	entered := make(chan context.Context, 1)
	release := make(chan struct{})
	client := startQuestionClient(t, func(ctx context.Context, _ protocol.SdkUserQuestionRequest) (protocol.SdkUserQuestionResult, error) {
		entered <- ctx
		<-release
		return protocol.SdkUserQuestionResult{Answer: userquestions.AskUserQuestionAnswer{
			Answers: []userquestions.AskUserQuestionAnswerItem{{ID: "format", Selected: []string{"late"}}},
		}}, nil
	})
	initializeQuestionClient(t, client)

	type result struct {
		payload map[string]any
		err     error
	}
	original := make(chan result, 1)
	go func() {
		raw, err := client.Request(context.Background(), "test/question", map[string]any{
			"requestId": "cancel-me", "sessionId": "main",
		}, nil)
		payload := map[string]any{}
		if err == nil {
			_ = json.Unmarshal(raw, &payload)
		}
		original <- result{payload: payload, err: err}
	}()
	ctx := <-entered
	if _, err := client.Request(context.Background(), "test/cancel", map[string]any{
		"requestId": "cancel-me", "sessionId": "main",
	}, nil); err != nil {
		t.Fatalf("test/cancel: %v", err)
	}
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the callback signal was never cancelled")
	}
	close(release)
	settled := <-original
	if settled.err != nil {
		t.Fatalf("question request: %v", settled.err)
	}
	message := errorMessageOf(t, settled.payload)
	if !strings.Contains(message, "cancelled") {
		t.Fatalf("cancelled error = %q", message)
	}
}

// TestUserQuestionAbortsHostWorkOnClose is DSH's `aborts host work when the
// client or runtime closes`.
func TestUserQuestionAbortsHostWorkOnClose(t *testing.T) {
	entered := make(chan context.Context, 1)
	stopped := make(chan struct{})
	client := startQuestionClient(t, func(ctx context.Context, _ protocol.SdkUserQuestionRequest) (protocol.SdkUserQuestionResult, error) {
		entered <- ctx
		go func() {
			<-ctx.Done()
			close(stopped)
		}()
		return protocol.SdkUserQuestionResult{}, ctx.Err()
	})
	initializeQuestionClient(t, client)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = client.Request(context.Background(), "test/question", map[string]any{"sessionId": "main"}, nil)
	}()
	<-entered
	if err := client.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("closing the client did not abort the host question")
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the pending question never settled")
	}
}

// TestUserQuestionCoexistsWithAnApprovalRequestHandler is DSH's `keeps native
// questions active beside the approval request handler`.
func TestUserQuestionCoexistsWithAnApprovalRequestHandler(t *testing.T) {
	answer := protocol.SdkUserQuestionResult{Answer: userquestions.AskUserQuestionAnswer{
		Answers: []userquestions.AskUserQuestionAnswerItem{{ID: "format", Selected: []string{"CSV"}}},
	}}
	client := startQuestionClient(t, func(context.Context, protocol.SdkUserQuestionRequest) (protocol.SdkUserQuestionResult, error) {
		return answer, nil
	})
	if err := client.OnRequest(func(_ context.Context, method string, _ json.RawMessage) (any, error) {
		if method != protocol.MethodApprovalRequest {
			t.Errorf("unexpected request method %q", method)
		}
		return map[string]any{"outcome": "allowed-once"}, nil
	}); err != nil {
		t.Fatal(err)
	}
	initializeQuestionClient(t, client)

	results := make(chan map[string]any, 2)
	for _, params := range []map[string]any{
		{"requestId": "native", "sessionId": "main"},
		{"requestId": "approval", "sessionId": "main", "method": protocol.MethodApprovalRequest},
	} {
		go func(params map[string]any) {
			raw, err := client.Request(context.Background(), "test/question", params, nil)
			out := map[string]any{}
			if err == nil {
				_ = json.Unmarshal(raw, &out)
			}
			results <- out
		}(params)
	}
	for range 2 {
		select {
		case result := <-results:
			if result["error"] != nil {
				t.Fatalf("result error = %v", result["error"])
			}
		case <-time.After(10 * time.Second):
			t.Fatal("a concurrent request never settled")
		}
	}
}

// errorMessageOf extracts one runtime answer envelope's error message.
func errorMessageOf(t *testing.T, payload map[string]any) string {
	t.Helper()
	errPayload, _ := payload["error"].(map[string]any)
	if errPayload == nil {
		return ""
	}
	message, _ := errPayload["message"].(string)
	return message
}

var _ = llm.BlockText
