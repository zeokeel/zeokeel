// Port of the behaviour covered by DSH packages/sdk/client/tests/sdk-client.spec.ts,
// launch.spec.ts, run.spec.ts and dispose.spec.ts.
//
// The runtime subprocess is this test binary re-executed in fake-runtime mode:
// it speaks the real SDK protocol over stdio, so the client's spawn, transport,
// subscription, timeout and dispose paths all run against a real process without
// needing an installed harness.

package sdkclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sdk/protocol"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

const (
	fakeRuntimeEnv = "ZEOKEEL_FAKE_SDK_RUNTIME"
	fakeModeEnv    = "ZEOKEEL_FAKE_SDK_RUNTIME_MODE"
	fakeCwd        = "/fake/workspace"
)

// TestMain serves as the fake runtime when re-executed by the tests.
func TestMain(m *testing.M) {
	if os.Getenv(fakeRuntimeEnv) == "1" {
		runFakeRuntime()
		return
	}
	os.Exit(m.Run())
}

// runFakeRuntime serves the SDK wire protocol on stdio.
func runFakeRuntime() {
	mode := os.Getenv(fakeModeEnv)
	switch mode {
	case "query":
		runQueryFixture()
		return
	case dshFakeRuntimeMode:
		runDSHFakeRuntime()
		return
	case "crash":
		fmt.Fprintln(os.Stderr, "fake runtime crashed on purpose")
		os.Exit(3)
	case "ignore-eof":
		// Read stdin forever: the dispose ladder must escalate to a signal.
		_, _ = io.Copy(io.Discard, os.Stdin)
		time.Sleep(time.Hour)
	}
	transport := protocol.NewLineTransport(os.Stdin, os.Stdout)
	done := make(chan struct{})
	transport.OnRequest(func(method string, params json.RawMessage) (any, error) {
		switch method {
		case protocol.MethodInitialize:
			if mode == "questions" {
				// Echo the host capabilities so the test can assert what the client
				// advertised (DSH's fixture reports them as the server version).
				var initialize protocol.InitializeParams
				_ = json.Unmarshal(params, &initialize)
				encoded := "null"
				if initialize.Capabilities != nil && initialize.Capabilities.UserQuestions != nil &&
					*initialize.Capabilities.UserQuestions {
					encoded = `{"userQuestions":true}`
				}
				return protocol.InitializeResult{ServerInfo: protocol.ServerInfo{
					Name: protocol.ServerName, Version: encoded,
				}}, nil
			}
			return protocol.NewInitializeResult(), nil
		case protocol.MethodSessionPrompt:
			var prompt protocol.SessionPromptParams
			_ = json.Unmarshal(params, &prompt)
			if mode == "translation" {
				text := os.Getenv("ZEOKEEL_FAKE_TEXT")
				go emitTranslationTurn(transport, prompt.SessionID, text, os.Getenv("ZEOKEEL_FAKE_SESSION_EVENTS"))
				return protocol.SessionPromptResult{MessageID: "message-1"}, nil
			}
			go emitTurn(transport, prompt.SessionID, "reply: "+firstText(prompt.ContentBlocks))
			return protocol.SessionPromptResult{MessageID: "message-1"}, nil
		case protocol.MethodSessionQuery:
			var query protocol.SessionQueryParams
			_ = json.Unmarshal(params, &query)
			if text := firstText(query.ContentBlocks); strings.HasPrefix(strings.TrimSpace(text), "/cmd") {
				execution := commands.CommandExecution{CommandID: "cmd-1", Result: commands.Success("command output")}
				go emitCommand(transport, string(query.SessionID), execution)
				return protocol.NewCommandQueryResult(execution), nil
			}
			if mode == "translation" {
				go emitTranslationTurn(transport, string(query.SessionID),
					os.Getenv("ZEOKEEL_FAKE_TEXT"), os.Getenv("ZEOKEEL_FAKE_SESSION_EVENTS"))
				return protocol.NewPromptQueryResult(protocol.SessionPromptResult{MessageID: "message-1"}), nil
			}
			go emitTurn(transport, string(query.SessionID), "reply: "+firstText(query.ContentBlocks))
			return protocol.NewPromptQueryResult(protocol.SessionPromptResult{MessageID: "message-1"}), nil
		case protocol.MethodSessionResume:
			return struct{}{}, nil
		case protocol.MethodSessionWait:
			if mode == "hang-wait" {
				// Never answer; the client's request timeout must abandon it.
				time.Sleep(30 * time.Second)
			}
			return struct{}{}, nil
		case protocol.MethodSessionWorkingDirectoryGet:
			return protocol.SessionWorkingDirectoryResult{CWD: fakeCwd}, nil
		case protocol.MethodSessionWorkingDirectorySet:
			var request protocol.SessionWorkingDirectorySetParams
			_ = json.Unmarshal(params, &request)
			return protocol.SessionWorkingDirectoryResult{CWD: request.Path}, nil
		case protocol.MethodShutdown:
			close(done)
			return struct{}{}, nil
		case "test/question":
			if raw, ok := rawQuestionPayload(params); ok {
				// A caller can forward an arbitrary envelope to prove the client
				// rejects malformed runtime requests.
				answer, err := transport.Request(context.Background(), protocol.MethodUserQuestionAsk, json.RawMessage(raw))
				if err != nil {
					return map[string]any{"answer": nil, "error": map[string]any{"message": err.Error()}}, nil
				}
				var decoded any
				_ = json.Unmarshal(answer, &decoded)
				return map[string]any{"answer": decoded, "error": nil}, nil
			}
			// Answer a test question by asking the host, exactly like the runtime's
			// own user-question bridge (DSH tests/fixtures/user-questions.ts).
			var request struct {
				RequestID string `json:"requestId"`
				SessionID string `json:"sessionId"`
				Method    string `json:"method"`
			}
			_ = json.Unmarshal(params, &request)
			// DSH's fixture defaults the envelope identity for bare requests.
			if request.SessionID == "" {
				request.SessionID = "main"
			}
			if request.RequestID == "" {
				request.RequestID = "request-" + request.SessionID
			}
			questionsGiven := strings.Contains(string(params), `"questions"`)
			wireMethod := request.Method
			if wireMethod == "" {
				wireMethod = protocol.MethodUserQuestionAsk
			}
			var payload map[string]any
			if wireMethod == protocol.MethodUserQuestionAsk {
				payload = map[string]any{
					"requestId": request.RequestID,
					"sessionId": request.SessionID,
					"questions": []any{map[string]any{
						"id": "format", "question": "Which format?",
						"options": []any{map[string]any{"id": "csv", "label": "CSV"}},
					}},
				}
				if !questionsGiven && request.SessionID == "malformed" {
					// A caller can request the malformed envelope explicitly.
				}
			} else {
				payload = map[string]any{"sessionId": request.SessionID, "toolName": "bash"}
			}
			// Track the pending question so test/cancel can withdraw it, exactly like
			// the runtime bridge that owns the waiting tool call.
			cancelled := make(chan error, 1)
			registerPendingQuestion(request.RequestID, cancelled)
			defer unregisterPendingQuestion(request.RequestID)
			type answerResult struct {
				answer any
				err    error
			}
			answered := make(chan answerResult, 1)
			go func() {
				raw, err := transport.Request(context.Background(), wireMethod, payload)
				if err != nil {
					answered <- answerResult{err: err}
					return
				}
				var answer any
				answered <- answerResult{answer: answer, err: json.Unmarshal(raw, &answer)}
			}()
			select {
			case stopped := <-cancelled:
				return map[string]any{"answer": nil, "error": map[string]any{"message": stopped.Error()}}, nil
			case settled := <-answered:
				if settled.err != nil {
					return map[string]any{"answer": nil, "error": map[string]any{"message": settled.err.Error()}}, nil
				}
				return map[string]any{"answer": settled.answer, "error": nil}, nil
			}
		case "test/cancel":
			var request struct {
				RequestID string `json:"requestId"`
				SessionID string `json:"sessionId"`
			}
			_ = json.Unmarshal(params, &request)
			transport.Notify(protocol.NotificationUserQuestionCancelled, protocol.SdkUserQuestionCancelled{
				RequestID: request.RequestID, SessionID: request.SessionID,
			})
			cancelPendingQuestion(request.RequestID)
			return struct{}{}, nil
		case "test/disconnect":
			go func() {
				time.Sleep(10 * time.Millisecond)
				transport.Close()
				os.Exit(0)
			}()
			return struct{}{}, nil
		default:
			return nil, protocol.UnknownMethodError(method)
		}
	})
	transport.Start()
	<-done
	// Give the shutdown response a moment to flush, then exit as a real runtime
	// does (the app bin owns the exit).
	_ = transport.Flush()
	time.Sleep(10 * time.Millisecond)
	os.Exit(0)
}

// pendingQuestions tracks the fake runtime's waiting host questions.
var (
	pendingQuestionsMu sync.Mutex
	pendingQuestions   = map[string]chan error{}
)

// registerPendingQuestion records one waiting question by request identity.
func registerPendingQuestion(requestID string, cancelled chan error) {
	pendingQuestionsMu.Lock()
	pendingQuestions[requestID] = cancelled
	pendingQuestionsMu.Unlock()
}

// unregisterPendingQuestion drops one settled question.
func unregisterPendingQuestion(requestID string) {
	pendingQuestionsMu.Lock()
	delete(pendingQuestions, requestID)
	pendingQuestionsMu.Unlock()
}

// cancelPendingQuestion withdraws one waiting question.
func cancelPendingQuestion(requestID string) {
	pendingQuestionsMu.Lock()
	cancelled := pendingQuestions[requestID]
	pendingQuestionsMu.Unlock()
	if cancelled != nil {
		select {
		case cancelled <- errors.New("SDK runtime cancelled the user question"):
		default:
		}
	}
}

// rawQuestionPayload returns the caller's verbatim envelope when it supplied one.
func rawQuestionPayload(params json.RawMessage) (string, bool) {
	var envelope struct {
		Raw *string `json:"raw"`
	}
	if err := json.Unmarshal(params, &envelope); err != nil || envelope.Raw == nil {
		return "", false
	}
	return *envelope.Raw, true
}

func firstText(blocks []protocol.SdkPromptContentBlock) string {
	for _, block := range blocks {
		if block.Encoded == nil && block.Block.Type == llm.BlockText {
			return block.Block.Text
		}
	}
	return ""
}

// emitTurn publishes a full prompt turn's events for one session.
func emitTurn(transport *protocol.LineTransport, sessionID, reply string) {
	transport.Notify(protocol.NotificationSessionStatus, protocol.SessionStatusNotification{
		SessionID: sessionID, Status: protocol.SessionStatusRunning,
	})
	emitEvent(transport, sessionID, session.EventUserMessage, map[string]any{
		"turn": 1, "step": 0,
		"message": map[string]any{
			"id": "message-1", "role": "user", "source": map[string]any{"kind": "user"},
			"content": []any{map[string]any{"type": "text", "text": "hello"}},
		},
	})
	transport.Notify(protocol.NotificationSessionEvent, protocol.SessionEventNotification{
		SessionID: sessionID,
		Event: session.SessionEvent{Type: "agent/inbox/spliced", Seq: 2, Time: 1, Data: fakeObject(
			"target", "next-turn", "start", 0, "removedCount", 0,
			"inserted", []any{map[string]any{"id": "message-1", "role": "user", "content": []any{}}})},
	})
	emitEvent(transport, sessionID, session.EventAssistantMessage, map[string]any{
		"turn": 1, "step": 0, "stream": []any{},
		"message": map[string]any{
			"id": "reply-1", "role": "assistant", "source": map[string]any{"kind": "model", "provider": "fake", "model": "fake"},
			"content": []any{map[string]any{"type": "text", "text": reply}},
		},
	})
	emitEvent(transport, sessionID, session.EventTurnEnd, map[string]any{
		"turn": 1, "reason": map[string]any{"kind": "stop"},
	})
	transport.Notify(protocol.NotificationSessionStatus, protocol.SessionStatusNotification{
		SessionID: sessionID, Status: protocol.SessionStatusIdle,
	})
}

// emitTranslationTurn publishes a turn whose log carries out-of-surface plugin
// audit records before its committed answer (DSH's fake-runtime `FAKE_TEXT` /
// `FAKE_SESSION_EVENTS` projection).
func emitTranslationTurn(transport *protocol.LineTransport, sessionID, text, events string) {
	transport.Notify(protocol.NotificationSessionStatus, protocol.SessionStatusNotification{
		SessionID: sessionID, Status: protocol.SessionStatusRunning,
	})
	// The receipt opens the activity, so every later record belongs to it.
	emitEvent(transport, sessionID, session.EventUserMessage, map[string]any{
		"turn": 1, "step": 0,
		"message": map[string]any{
			"id": "message-1", "role": "user", "source": map[string]any{"kind": "user"},
			"content": []any{map[string]any{"type": "text", "text": "hello"}},
		},
	})
	transport.Notify(protocol.NotificationSessionEvent, protocol.SessionEventNotification{
		SessionID: sessionID,
		Event: session.SessionEvent{Type: "agent/inbox/spliced", Seq: 1, Time: 1, Data: fakeObject(
			"target", "next-turn", "start", 0, "removedCount", 0,
			"inserted", []any{map[string]any{"id": "message-1", "role": "user", "content": []any{}}})},
	})
	var records []json.RawMessage
	if err := json.Unmarshal([]byte(events), &records); err == nil {
		for _, record := range records {
			var parsed struct {
				Type      string         `json:"type"`
				Seq       int            `json:"seq"`
				Time      int64          `json:"time"`
				Data      map[string]any `json:"data"`
				Ignorable bool           `json:"ignorable"`
			}
			if err := json.Unmarshal(record, &parsed); err != nil {
				continue
			}
			transport.Notify(protocol.NotificationSessionEvent, protocol.SessionEventNotification{
				SessionID: sessionID,
				Event: session.SessionEvent{
					Type: parsed.Type, Seq: session.SessionSeq(parsed.Seq), Time: parsed.Time,
					Data: fakeObject(parsed.Data), Ignorable: parsed.Ignorable,
				},
			})
		}
	}
	emitEvent(transport, sessionID, session.EventAssistantMessage, map[string]any{
		"turn": 1, "step": 0, "stream": []any{},
		"message": map[string]any{
			"id": "reply-1", "role": "assistant", "source": map[string]any{"kind": "model", "provider": "fake", "model": "fake"},
			"content": []any{map[string]any{"type": "text", "text": text}},
		},
	})
	emitEvent(transport, sessionID, session.EventTurnEnd, map[string]any{
		"turn": 1, "reason": map[string]any{"kind": "stop"},
	})
	transport.Notify(protocol.NotificationSessionStatus, protocol.SessionStatusNotification{
		SessionID: sessionID, Status: protocol.SessionStatusIdle,
	})
}

// emitCommand publishes a native command's lifecycle and completion.
func emitCommand(transport *protocol.LineTransport, sessionID string, execution commands.CommandExecution) {
	transport.Notify(protocol.NotificationSessionStatus, protocol.SessionStatusNotification{
		SessionID: sessionID, Status: protocol.SessionStatusRunning,
	})
	emitEvent(transport, sessionID, commands.EventCommandRun, map[string]any{
		"commandId": execution.CommandID, "name": "cmd", "source": map[string]any{"kind": "user"},
	})
	emitEvent(transport, sessionID, commands.EventCommandDone, map[string]any{
		"commandId": execution.CommandID, "kind": "success", "text": "command output",
	})
	transport.Notify(protocol.NotificationSessionQueryCompleted, protocol.SessionQueryCompletedNotification{
		SessionID:     session.SessionID(sessionID),
		CommandID:     execution.CommandID,
		FinalResponse: "command output",
		FinishReason:  "completed",
	})
	transport.Notify(protocol.NotificationSessionStatus, protocol.SessionStatusNotification{
		SessionID: sessionID, Status: protocol.SessionStatusIdle,
	})
}

func emitEvent(transport *protocol.LineTransport, sessionID, eventType string, data map[string]any) {
	transport.Notify(protocol.NotificationSessionEvent, protocol.SessionEventNotification{
		SessionID: sessionID,
		Event:     session.SessionEvent{Type: eventType, Seq: 1, Time: 1, Data: fakeObject(data)},
	})
}

// fakeObject builds an order-preserving JSON object from alternating keys and
// values, nested maps included.
func fakeObject(pairs ...any) any {
	if len(pairs) == 1 {
		if object, ok := pairs[0].(map[string]any); ok {
			encoded, err := json.Marshal(object)
			if err != nil {
				panic(err)
			}
			value, err := sf.ParseJSON(encoded)
			if err != nil {
				panic(err)
			}
			return value
		}
	}
	encoded, err := json.Marshal(alternatingObject(pairs))
	if err != nil {
		panic(err)
	}
	value, err := sf.ParseJSON(encoded)
	if err != nil {
		panic(err)
	}
	return value
}

func alternatingObject(pairs []any) map[string]any {
	out := map[string]any{}
	for index := 0; index+1 < len(pairs); index += 2 {
		key, _ := pairs[index].(string)
		out[key] = pairs[index+1]
	}
	return out
}

// fakeRuntimeOptions is the runtime specification pointing at this test binary.
func fakeRuntimeOptions(t *testing.T, mode string) RuntimeProcessOptions {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return RuntimeProcessOptions{
		Command: executable,
		Environment: func() []string {
			environment := append([]string{}, os.Environ()...)
			environment = append(environment, fakeRuntimeEnv+"=1")
			if mode != "" {
				environment = append(environment, fakeModeEnv+"="+mode)
			}
			return environment
		},
		Description:         `fake runtime (mode ` + mode + `)`,
		InitializeTimeoutMs: 5_000,
		RequestTimeoutMs:    5_000,
		ShutdownTimeoutMs:   1_000,
		DisposeEOFGraceMs:   2_000,
		DisposeGraceMs:      2_000,
	}
}

func TestClientInitializePromptAndWorkingDirectory(t *testing.T) {
	client := NewClientWithRuntime(Options{}, fakeRuntimeOptions(t, ""))
	t.Cleanup(func() { _ = client.Close() })
	identity, err := client.Initialize(protocol.InitializeParams{CWD: fakeCwd, Provider: "fake", Model: "fake"})
	if err != nil {
		t.Fatalf("initialize: %v", err)
	}
	if identity.ServerInfo.Name != protocol.ServerName || identity.ServerInfo.Version != protocol.ServerVersion {
		t.Fatalf("identity = %+v", identity.ServerInfo)
	}
	subscription := client.Subscribe(nil)
	defer subscription.Close()
	messageID, err := client.Prompt("s1", []protocol.SdkPromptContentBlock{
		protocol.NewPromptContentBlock(llm.TextBlock("hello"))}, "")
	if err != nil {
		t.Fatalf("prompt: %v", err)
	}
	if messageID != "message-1" {
		t.Fatalf("message id = %q", messageID)
	}
	// Collect until the session goes idle.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var methods []string
	for {
		notification, err := subscription.Next(ctx)
		if err != nil {
			t.Fatalf("next: %v", err)
		}
		methods = append(methods, notification.Method)
		if notification.Method == protocol.NotificationSessionStatus &&
			strings.Contains(string(notification.Params), `"status":"idle"`) {
			break
		}
	}
	if !strings.Contains(strings.Join(methods, ","), protocol.NotificationSessionEvent) {
		t.Fatalf("methods = %v", methods)
	}
	cwd, err := client.GetWorkingDirectory("s1")
	if err != nil || cwd != fakeCwd {
		t.Fatalf("get cwd = %q, %v", cwd, err)
	}
	next, err := client.SetWorkingDirectory("s1", "/elsewhere")
	if err != nil || next != "/elsewhere" {
		t.Fatalf("set cwd = %q, %v", next, err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}

func TestHarnessRunCollectsTheTurn(t *testing.T) {
	harness, err := NewHarnessWithRuntime(fakeRuntimeOptions(t, ""), HarnessOptions{
		Provider: "fake", Model: "fake",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = harness.Close() })
	var observed []string
	result, err := harness.Run("hello", &RunOptions{
		OnNotification: func(notification Notification) { observed = append(observed, notification.Method) },
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if result.FinalResponse != "reply: hello" {
		t.Fatalf("final response = %q", result.FinalResponse)
	}
	if result.FinishReason == nil || *result.FinishReason != "stop" {
		t.Fatalf("finish reason = %v", result.FinishReason)
	}
	if result.SessionID == "" || !strings.HasPrefix(result.SessionID, "session-") {
		t.Fatalf("session id = %q", result.SessionID)
	}
	var types []string
	for _, event := range result.Events {
		types = append(types, event.Type)
	}
	joined := strings.Join(types, ",")
	// The receipt (agent/inbox/spliced) opens the activity, so the pre-receipt
	// user/message notification is ignored exactly as in DSH.
	for _, want := range []string{session.EventAssistantMessage, session.EventTurnEnd} {
		if !strings.Contains(joined, want) {
			t.Fatalf("events %s missing %s", joined, want)
		}
	}
	if len(observed) == 0 || len(result.Notifications) == 0 {
		t.Fatalf("observer=%v notifications=%d", observed, len(result.Notifications))
	}
}

func TestHarnessRunCollectsACommandCompletion(t *testing.T) {
	harness, err := NewHarnessWithRuntime(fakeRuntimeOptions(t, ""), HarnessOptions{Provider: "fake", Model: "fake"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = harness.Close() })
	result, err := harness.Run("/cmd", &RunOptions{SessionID: "command-session"})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if result.SessionID != "command-session" || result.FinalResponse != "command output" {
		t.Fatalf("result = %+v", result)
	}
	if result.FinishReason == nil || *result.FinishReason != "completed" {
		t.Fatalf("finish reason = %v", result.FinishReason)
	}
}

func TestRequestTimeoutIsAbandoned(t *testing.T) {
	client := NewClientWithRuntime(Options{}, fakeRuntimeOptions(t, "hang-wait"))
	t.Cleanup(func() { _ = client.Close() })
	if _, err := client.Initialize(protocol.InitializeParams{CWD: fakeCwd, Provider: "fake", Model: "fake"}); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	timeout := 200
	started := time.Now()
	_, err := client.Request(context.Background(), protocol.MethodSessionWait,
		protocol.SessionWaitParams{SessionID: "s1"}, &timeout)
	var timeoutErr *RequestTimeoutError
	if !errors.As(err, &timeoutErr) {
		t.Fatalf("error = %v, want RequestTimeoutError", err)
	}
	if !strings.Contains(timeoutErr.Message, "session/wait timed out after 200ms") {
		t.Fatalf("message = %q", timeoutErr.Message)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("timeout took %s", elapsed)
	}
}

func TestRuntimeDeathClosesRequests(t *testing.T) {
	client := NewClientWithRuntime(Options{}, fakeRuntimeOptions(t, "crash"))
	t.Cleanup(func() { _ = client.Close() })
	deadline := time.Now().Add(5 * time.Second)
	var err error
	for time.Now().Before(deadline) {
		_, err = client.Request(context.Background(), protocol.MethodInitialize, protocol.InitializeParams{}, nil)
		if err != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	var closed *TransportClosedError
	if !errors.As(err, &closed) {
		t.Fatalf("error = %v, want TransportClosedError", err)
	}
	if !strings.Contains(closed.Message, "exit code: 3") {
		t.Fatalf("message = %q", closed.Message)
	}
	if !strings.Contains(closed.Message, "fake runtime crashed on purpose") {
		t.Fatalf("message = %q", closed.Message)
	}
}

func TestSubscriptionCloseAndRuntimeFailure(t *testing.T) {
	client := NewClientWithRuntime(Options{}, fakeRuntimeOptions(t, ""))
	if err := client.Start(); err != nil {
		t.Fatal(err)
	}
	subscription := client.Subscribe(nil)
	subscription.Close()
	if _, err := subscription.Next(context.Background()); err == nil ||
		!strings.Contains(err.Error(), "notification subscription closed") {
		t.Fatalf("error = %v", err)
	}
	// A subscription born after the runtime died is failed immediately.
	if err := client.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	dead := client.Subscribe(nil)
	if _, err := dead.Next(context.Background()); err == nil {
		t.Fatal("dead subscription did not fail")
	}
}

func TestDisposeRuntimeProcessEscalatesPastStdinEOF(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	options := fakeRuntimeOptions(t, "ignore-eof")
	state, err := spawnForTest(executable, options)
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	if err := DisposeRuntimeProcess(state, 200, 2_000); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	if !state.hasExited() {
		t.Fatal("process did not exit")
	}
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Fatalf("dispose took %s", elapsed)
	}
}

func TestSubscribeSessionTreeFiltersForeignSessions(t *testing.T) {
	client := NewClientWithRuntime(Options{}, fakeRuntimeOptions(t, ""))
	if err := client.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	tree := client.SubscribeSessionTree("root")
	defer tree.Close()
	client.dispatchNotification(Notification{Method: protocol.NotificationSessionEvent,
		Params: json.RawMessage(`{"sessionId":"other"}`)})
	client.dispatchNotification(Notification{Method: protocol.NotificationSubagentStarted,
		Params: json.RawMessage(`{"parentSessionId":"root","childSessionId":"child-1"}`)})
	client.dispatchNotification(Notification{Method: protocol.NotificationSessionEvent,
		Params: json.RawMessage(`{"sessionId":"child-1"}`)})
	if _, ok := tree.TryNext(); !ok {
		t.Fatal("descendant notification was filtered out")
	}
	if _, ok := tree.TryNext(); !ok {
		t.Fatal("subagent.started notification was filtered out")
	}
	if _, ok := tree.TryNext(); ok {
		t.Fatal("foreign session notification reached the tree subscription")
	}
}

// spawnForTest starts a runtime process without a client (the dispose ladder
// takes a process state directly).
func spawnForTest(executable string, options RuntimeProcessOptions) (*processState, error) {
	state, err := spawnProcess(executable, options)
	return state, err
}
