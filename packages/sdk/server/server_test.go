// End-to-end SDK server test: a real context tree (llm, session, projections,
// working directory, local fs, tools, agent registry, the production AgentLoop)
// with only the model scripted, driven over an in-memory transport peer. This is
// the create → prompt → event-stream → wait → shutdown journey the SDK protocol
// exists for.

package sdkserver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sdk/protocol"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// recordingTransport is the in-memory JSON-RPC peer: it records every
// notification and answers server-initiated requests from a per-method handler.
type recordingTransport struct {
	mu            sync.Mutex
	notifications []recordedNotification
	requests      []recordedRequest
	answers       map[string]func(ctx context.Context, params json.RawMessage) (any, error)
	requestErr    error
}

type recordedNotification struct {
	method string
	params json.RawMessage
}

type recordedRequest struct {
	method string
	params json.RawMessage
}

func newRecordingTransport() *recordingTransport {
	return &recordingTransport{answers: map[string]func(context.Context, json.RawMessage) (any, error){}}
}

// Request implements protocol.Peer.
func (t *recordingTransport) Request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	encoded, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	t.mu.Lock()
	t.requests = append(t.requests, recordedRequest{method: method, params: encoded})
	handler := t.answers[method]
	t.mu.Unlock()
	if handler == nil {
		if t.requestErr != nil {
			return nil, t.requestErr
		}
		return json.RawMessage(`{}`), nil
	}
	result, err := handler(ctx, encoded)
	if err != nil {
		return nil, err
	}
	return json.Marshal(result)
}

// Notify implements protocol.Peer.
func (t *recordingTransport) Notify(method string, params any) {
	encoded, err := json.Marshal(params)
	if err != nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.notifications = append(t.notifications, recordedNotification{method: method, params: encoded})
}

// Answer installs a handler for one server-initiated request method.
func (t *recordingTransport) Answer(method string, handler func(ctx context.Context, params json.RawMessage) (any, error)) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.answers[method] = handler
}

// Notifications returns the notifications for one method in arrival order.
func (t *recordingTransport) Notifications(method string) []json.RawMessage {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]json.RawMessage, 0, len(t.notifications))
	for _, notification := range t.notifications {
		if notification.method == method {
			out = append(out, notification.params)
		}
	}
	return out
}

// Methods returns every notified method in arrival order.
func (t *recordingTransport) Methods() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]string, 0, len(t.notifications))
	for _, notification := range t.notifications {
		out = append(out, notification.method)
	}
	return out
}

// sdkBench boots the shared dependencies, the production loop, and the scripted
// model.
func sdkBench(t *testing.T, entries ...agentlooptestkit.ScriptEntry) (cordis.Context, *agentlooptestkit.MockAdapter) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(root, &agentlooptestkit.DependenciesOptions{WorkingDirectory: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := agentlooptestkit.MountHarness(root); err != nil {
		t.Fatal(err)
	}
	adapter := agentlooptestkit.NewMockAdapter(entries...)
	runtime, ok := cordis.Get(root, llm.Key)
	if !ok || runtime == nil {
		t.Fatal("llm service missing")
	}
	if _, err := runtime.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	return root, adapter
}

// startServer boots a server over the bench context.
func startServer(t *testing.T, root cordis.Context, transport protocol.Peer, options Options) *Server {
	t.Helper()
	server, err := NewServer(root, transport, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Shutdown() })
	return server
}

func TestEndToEndCreatePromptEventsWaitShutdown(t *testing.T) {
	root, adapter := sdkBench(t, agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("hello from the scripted model")))
	transport := newRecordingTransport()
	server := startServer(t, root, transport, Options{})
	workspace := realTempDir(t)

	result, err := server.Initialize(protocol.InitializeParams{CWD: workspace, Provider: "mock", Model: "mock"})
	if err != nil {
		t.Fatalf("initialize: %v", err)
	}
	if result.ServerInfo.Name != protocol.ServerName || result.ServerInfo.Version != protocol.ServerVersion {
		t.Fatalf("serverInfo = %+v", result.ServerInfo)
	}

	receipt, err := server.Prompt(protocol.SessionPromptParams{
		SessionID:     "main",
		ContentBlocks: []protocol.SdkPromptContentBlock{protocol.NewPromptContentBlock(llm.TextBlock("start"))},
	})
	if err != nil {
		t.Fatalf("prompt: %v", err)
	}
	if receipt.MessageID == "" {
		t.Fatal("prompt receipt has no messageId")
	}
	if err := server.Wait(protocol.SessionWaitParams{SessionID: "main"}); err != nil {
		t.Fatalf("wait: %v", err)
	}
	if len(adapter.Requests()) != 1 {
		t.Fatalf("model calls = %d, want 1", len(adapter.Requests()))
	}

	// The session event stream carries the durable log in order.
	events := transport.Notifications(protocol.NotificationSessionEvent)
	if len(events) == 0 {
		t.Fatal("no session.event notifications")
	}
	types := make([]string, 0, len(events))
	assistantText := ""
	for _, raw := range events {
		var notification protocol.SessionEventNotification
		if err := json.Unmarshal(raw, &notification); err != nil {
			t.Fatalf("decode session.event: %v", err)
		}
		if notification.SessionID != "main" {
			t.Fatalf("sessionId = %q", notification.SessionID)
		}
		types = append(types, notification.Event.Type)
		if notification.Event.Type == session.EventAssistantMessage {
			var data session.AssistantMessageData
			if err := notification.Event.DecodeData(&data); err != nil {
				t.Fatalf("decode assistant message: %v", err)
			}
			assistantText = llm.ExtractTextContent(data.Message.Content)
		}
	}
	joined := strings.Join(types, ",")
	for _, want := range []string{session.EventUserMessage, session.EventAssistantMessage, session.EventTurnEnd} {
		if !strings.Contains(joined, want) {
			t.Fatalf("session events %s missing %s", joined, want)
		}
	}
	if assistantText != "hello from the scripted model" {
		t.Fatalf("assistant text = %q", assistantText)
	}

	// Whole-agent status transitions are reported per session.
	statuses := transport.Notifications(protocol.NotificationSessionStatus)
	if len(statuses) < 2 {
		t.Fatalf("status notifications = %d, want running and idle", len(statuses))
	}
	first, last := statuses[0], statuses[len(statuses)-1]
	if !strings.Contains(string(first), `"status":"running"`) || !strings.Contains(string(last), `"status":"idle"`) {
		t.Fatalf("statuses = %s … %s", first, last)
	}

	// The durable log is readable through the session service.
	agents, _ := cordis.Get(root, coreagent.Key)
	agent, ok := agents.Get(session.SessionID("main"))
	if !ok || agent == nil {
		t.Fatal("agent missing")
	}
	titles := 0
	for _, event := range agent.Session().Events() {
		if event.Type == session.EventAssistantMessage {
			titles++
		}
	}
	if titles != 1 {
		t.Fatalf("assistant messages = %d, want 1", titles)
	}

	if err := server.Shutdown(); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	// Shutdown is idempotent and the Agent left the registry.
	if err := server.Shutdown(); err != nil {
		t.Fatalf("second shutdown: %v", err)
	}
	if _, ok := agents.Get(session.SessionID("main")); ok {
		t.Fatal("agent survived shutdown")
	}
}

func TestWorkingDirectoryRoundTrip(t *testing.T) {
	root, _ := sdkBench(t, agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("ok")))
	transport := newRecordingTransport()
	server := startServer(t, root, transport, Options{})
	workspace := realTempDir(t)
	if _, err := server.Initialize(protocol.InitializeParams{CWD: workspace, Provider: "mock", Model: "mock"}); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	// An unknown id creates the Session and reports its effective directory.
	read, err := server.GetWorkingDirectory(protocol.SessionWorkingDirectoryParams{SessionID: "cwd-session"})
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if read.CWD != workspace {
		t.Fatalf("cwd = %q, want %q", read.CWD, workspace)
	}
	sub := filepath.Join(workspace, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	set, err := server.SetWorkingDirectory(protocol.SessionWorkingDirectorySetParams{SessionID: "cwd-session", Path: "sub"})
	if err != nil {
		t.Fatalf("set: %v", err)
	}
	if set.CWD != sub {
		t.Fatalf("set cwd = %q, want %q", set.CWD, sub)
	}
	again, err := server.GetWorkingDirectory(protocol.SessionWorkingDirectoryParams{SessionID: "cwd-session"})
	if err != nil {
		t.Fatalf("get again: %v", err)
	}
	if again.CWD != sub {
		t.Fatalf("cwd after set = %q, want %q", again.CWD, sub)
	}
}

func TestPromptRequiresInitialization(t *testing.T) {
	root, _ := sdkBench(t)
	server := startServer(t, root, newRecordingTransport(), Options{})
	_, err := server.Prompt(protocol.SessionPromptParams{
		SessionID:     "main",
		ContentBlocks: []protocol.SdkPromptContentBlock{protocol.NewPromptContentBlock(llm.TextBlock("hi"))},
	})
	if err == nil || err.Error() != "SDK server is not initialized" {
		t.Fatalf("error = %v", err)
	}
}

func TestInitializeRejectsUnknownProviderAndBadOptions(t *testing.T) {
	root, _ := sdkBench(t)
	server := startServer(t, root, newRecordingTransport(), Options{})
	if _, err := server.Initialize(protocol.InitializeParams{CWD: realTempDir(t), Provider: "nope", Model: "m"}); err == nil ||
		err.Error() != `no adapter registered for provider "nope"` {
		t.Fatalf("unknown provider error = %v", err)
	}
	zero := 0
	if _, err := server.Initialize(protocol.InitializeParams{
		CWD: realTempDir(t), Provider: "mock", Model: "mock", MaxTokens: &zero,
	}); err == nil || err.Error() != "initialize maxTokens must be a positive safe integer" {
		t.Fatalf("maxTokens error = %v", err)
	}
}

func TestWaitRejectsUnknownSession(t *testing.T) {
	root, _ := sdkBench(t)
	server := startServer(t, root, newRecordingTransport(), Options{})
	if _, err := server.Initialize(protocol.InitializeParams{CWD: realTempDir(t), Provider: "mock", Model: "mock"}); err != nil {
		t.Fatal(err)
	}
	if err := server.Wait(protocol.SessionWaitParams{SessionID: "nope"}); err == nil ||
		err.Error() != "unknown SDK session: nope" {
		t.Fatalf("error = %v", err)
	}
}

func TestHandleRequestValidatesTheWireShape(t *testing.T) {
	root, _ := sdkBench(t)
	server := startServer(t, root, newRecordingTransport(), Options{})

	if _, err := server.HandleRequest("nope", json.RawMessage(`{}`)); err == nil ||
		err.Error() != "unknown DeepSeek Harness SDK runtime method: nope" {
		t.Fatalf("unknown method error = %v", err)
	}
	if _, err := server.HandleRequest(protocol.MethodSessionQuery, json.RawMessage(`{"sessionId":""}`)); err == nil ||
		!strings.Contains(err.Error(), "requires a non-empty sessionId") {
		t.Fatalf("session/query error = %v", err)
	}
	if _, err := server.HandleRequest(protocol.MethodSessionQuery,
		json.RawMessage(`{"sessionId":"s","contentBlocks":[{"type":"text","text":"x"}],"extra":1}`)); err == nil ||
		!strings.Contains(err.Error(), "requires a non-empty sessionId") {
		t.Fatalf("session/query extra key error = %v", err)
	}
	if _, err := server.HandleRequest(protocol.MethodSessionQuery,
		json.RawMessage(`{"sessionId":"s","contentBlocks":[]}`)); err == nil ||
		err.Error() != ErrQueryContentEmpty.Error() {
		t.Fatalf("empty contentBlocks error = %v", err)
	}
	if _, err := server.HandleRequest(protocol.MethodSessionQuery,
		json.RawMessage(`{"sessionId":"s","contentBlocks":[{"type":"text","text":"   "}]}`)); err == nil ||
		err.Error() != ErrQueryContentBlank.Error() {
		t.Fatalf("blank contentBlocks error = %v", err)
	}
	if _, err := server.HandleRequest(protocol.MethodSessionQuery,
		json.RawMessage(`{"sessionId":"s","contentBlocks":[{"type":"image","data":"AA","mimeType":"image/bmp"}]}`)); err == nil ||
		err.Error() != ErrEncodedImageShape.Error() {
		t.Fatalf("mime error = %v", err)
	}
	if _, err := server.HandleRequest(protocol.MethodSessionResume, json.RawMessage(`{"sessionId":"s","mode":"x"}`)); err == nil ||
		!strings.Contains(err.Error(), "unknown session/resume parameter") {
		t.Fatalf("resume unknown key error = %v", err)
	}
	if _, err := server.HandleRequest(protocol.MethodSessionWorkingDirectorySet,
		json.RawMessage(`{"sessionId":"s"}`)); err == nil ||
		err.Error() != "working-directory set requires a path string" {
		t.Fatalf("working-directory set error = %v", err)
	}
}

func TestQueryPromptBranchRecordsTheTimeZone(t *testing.T) {
	root, _ := sdkBench(t, agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("done")))
	transport := newRecordingTransport()
	server := startServer(t, root, transport, Options{})
	if _, err := server.Initialize(protocol.InitializeParams{CWD: realTempDir(t), Provider: "mock", Model: "mock"}); err != nil {
		t.Fatal(err)
	}
	zone := "Asia/Shanghai"
	result, err := server.Query(protocol.SessionQueryParams{
		SessionID:     "query-session",
		ContentBlocks: []protocol.SdkPromptContentBlock{protocol.NewPromptContentBlock(llm.TextBlock("hello"))},
		TimeZone:      &zone,
	})
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if result.Kind != protocol.QueryKindPrompt || result.MessageID == "" {
		t.Fatalf("result = %+v", result)
	}
	if err := server.Wait(protocol.SessionWaitParams{SessionID: "query-session"}); err != nil {
		t.Fatalf("wait: %v", err)
	}
	// The durable user message carries the sdk-user source with its zone.
	agents, _ := cordis.Get(root, coreagent.Key)
	agent, _ := agents.Get(session.SessionID("query-session"))
	found := false
	for _, event := range agent.Session().Events() {
		if event.Type != session.EventUserMessage {
			continue
		}
		var message llm.Message
		if err := event.DecodeData(&message); err != nil {
			t.Fatal(err)
		}
		if message.Source.Kind != llm.SourceUser {
			// The loop also records runtime-context user messages.
			continue
		}
		if !strings.Contains(string(message.Source.Raw), `"clientTimeZone":"Asia/Shanghai"`) {
			t.Fatalf("source = %s", message.Source.Raw)
		}
		found = true
	}
	if !found {
		t.Fatal("no user message event")
	}

	if _, err := server.Query(protocol.SessionQueryParams{
		SessionID:     "query-session",
		ContentBlocks: []protocol.SdkPromptContentBlock{protocol.NewPromptContentBlock(llm.TextBlock("hi"))},
		TimeZone:      ptr("Mars/Olympus"),
	}); err == nil || !strings.Contains(err.Error(), "timeZone must be UTC or a valid IANA") {
		t.Fatalf("bad zone error = %v", err)
	}
}

func TestDefaultStatusMapping(t *testing.T) {
	if got := successStatus("completed", Options{}); got != protocol.RunStatusOK {
		t.Fatalf("completed = %q", got)
	}
	if got := successStatus("max-tokens", Options{}); got != protocol.RunStatusError {
		t.Fatalf("max-tokens = %q", got)
	}
	if got := successStatus("max-tokens", Options{MaxTokensAsSuccess: true}); got != protocol.RunStatusOK {
		t.Fatalf("max-tokens as success = %q", got)
	}
	if got := successStatus("aborted", Options{MaxTokensAsSuccess: true}); got != protocol.RunStatusError {
		t.Fatalf("aborted = %q", got)
	}
}

// ptr returns a pointer to value (Go has no address-of literal).
func ptr[T any](value T) *T { return &value }

// waitForTurnEnd waits until the event feed contains a turn/end for the session.
func waitForTurnEnd(t *testing.T, transport *recordingTransport, sessionID string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, raw := range transport.Notifications(protocol.NotificationSessionEvent) {
			var notification protocol.SessionEventNotification
			if json.Unmarshal(raw, &notification) != nil {
				continue
			}
			if notification.SessionID == sessionID && notification.Event.Type == session.EventTurnEnd {
				return
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("no turn/end for %s", sessionID)
}
