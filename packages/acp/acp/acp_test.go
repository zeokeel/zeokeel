// Port of the ACP specs' pure-translation coverage (codec, content, mcp) plus an
// end-to-end bridge run: a real context tree (llm, session, projections, fs,
// tools, agents, the production AgentLoop, JSONL persistence) with only the model
// scripted, driven by a local ACP client over in-memory pipes.

package acp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sdk/protocol"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

func TestTurnEndToStopReason(t *testing.T) {
	cases := map[string]StopReason{
		"completed":   StopEndTurn,
		"max-tokens":  StopMaxTokens,
		"aborted":     StopEndTurn,
		"interrupted": StopCancelled,
		"blocked":     StopEndTurn,
		"error":       StopEndTurn,
		"forked":      StopEndTurn,
	}
	for kind, want := range cases {
		if got := TurnEndToStopReason(session.TurnEndReason{Kind: kind}); got != want {
			t.Fatalf("TurnEndToStopReason(%q) = %q, want %q", kind, got, want)
		}
	}
}

func TestAdmitACPPromptValidation(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })

	// Unsupported content variants are rejected before any write.
	if _, err := AdmitACPPrompt(root, nil, []ACPContentBlock{{Type: "audio"}}, true, context.Background()); err == nil {
		t.Fatal("audio prompt accepted")
	} else if content, ok := asContentError(err); !ok || content.Message != "audio prompt content is not supported" {
		t.Fatalf("audio error = %v", err)
	}
	if _, err := AdmitACPPrompt(root, nil, []ACPContentBlock{{Type: "resource"}}, true, context.Background()); err == nil {
		t.Fatal("resource prompt accepted")
	}
	// Inline images require the advertised capability.
	if _, err := AdmitACPPrompt(root, nil, []ACPContentBlock{
		{Type: "image", Data: "AAAA", MimeType: "image/png"},
	}, false, context.Background()); err == nil ||
		err.Error() != "inline image prompts were not advertised by this connection" {
		t.Fatalf("image capability error = %v", err)
	}
	// Only canonical base64 and the raster vocabulary are accepted.
	if _, err := AdmitACPPrompt(root, nil, []ACPContentBlock{
		{Type: "image", Data: "AA", MimeType: "image/png"},
	}, true, context.Background()); err == nil || err.Error() != "image data must be canonical base64" {
		t.Fatalf("base64 error = %v", err)
	}
	if _, err := AdmitACPPrompt(root, nil, []ACPContentBlock{
		{Type: "image", Data: "AAAA", MimeType: "image/bmp"},
	}, true, context.Background()); err == nil ||
		err.Error() != "image mimeType must be image/png, image/jpeg, image/webp, or image/gif" {
		t.Fatalf("mime error = %v", err)
	}
	// Empty prompts are rejected after the text aggregation rule.
	if _, err := AdmitACPPrompt(root, nil, []ACPContentBlock{{Type: "text", Text: "   "}}, true, context.Background()); err == nil ||
		err.Error() != "empty prompt" {
		t.Fatalf("empty prompt error = %v", err)
	}
	// Resource links render into the text vocabulary; text blocks concatenate.
	content, err := AdmitACPPrompt(root, nil, []ACPContentBlock{
		{Type: "text", Text: "look at "},
		{Type: "resource_link", Name: "a.txt", URI: "file:///a.txt"},
		{Type: "text", Text: "now"},
	}, true, context.Background())
	if err != nil {
		t.Fatalf("admit: %v", err)
	}
	if len(content) != 1 || content[0].Type != llm.BlockText {
		t.Fatalf("content = %+v", content)
	}
	want := "look at \n[resource_link name=\"a.txt\" uri=\"file:///a.txt\"]\nnow"
	if content[0].Text != want {
		t.Fatalf("text = %q, want %q", content[0].Text, want)
	}
	if SupportsACPImagePrompts(root, "m", "m") {
		t.Fatal("image prompts advertised without services")
	}
}

func TestMCPServerValidation(t *testing.T) {
	if name, err := normalizeServerName("plain-name"); err != nil || name != "plain-name" {
		t.Fatalf("normalize = %q, %v", name, err)
	}
	if _, err := normalizeServerName("  "); err == nil {
		t.Fatal("blank name accepted")
	}
	normalized, err := normalizeServerName("My Server!")
	if err != nil || !strings.HasPrefix(normalized, "My_Server") || len(normalized) > 32 {
		t.Fatalf("normalized = %q, %v", normalized, err)
	}
	if _, err := resolveMCPConfigs([]MCPServer{{Name: "a", Command: "relative"}}, "/tmp"); err == nil ||
		!strings.Contains(err.Error(), "command must be an absolute path") {
		t.Fatalf("relative command error = %v", err)
	}
	if _, err := resolveMCPConfigs([]MCPServer{
		{Name: "a", Command: "/bin/a"}, {Name: "a", Command: "/bin/b"},
	}, "/tmp"); err == nil || !strings.Contains(err.Error(), "duplicate normalized name") {
		t.Fatalf("duplicate error = %v", err)
	}
	if _, err := resolveMCPConfigs([]MCPServer{{Name: "a", Type: "sse", URL: "http://x"}}, "/tmp"); err == nil ||
		!strings.Contains(err.Error(), "transport sse is not supported") {
		t.Fatalf("transport error = %v", err)
	}
	if _, err := resolveMCPConfigs([]MCPServer{{Name: "a", Type: "http", URL: "ftp://x"}}, "/tmp"); err == nil ||
		!strings.Contains(err.Error(), "must be an absolute HTTP(S) URL") {
		t.Fatalf("url error = %v", err)
	}
	if _, err := resolveMCPConfigs([]MCPServer{{
		Name: "a", Command: "/bin/a",
		Env: []ACPEntry{{Name: "A", Value: "1"}, {Name: "A", Value: "2"}},
	}}, "/tmp"); err == nil || !strings.Contains(err.Error(), "duplicate name") {
		t.Fatalf("duplicate env error = %v", err)
	}
}

func TestSessionListCursorRoundTrip(t *testing.T) {
	encoded := encodeSessionListCursor(1234, "session-a")
	cursor, err := decodeSessionListCursor(&encoded)
	if err != nil || cursor == nil || cursor.createdAt != 1234 || cursor.sessionID != "session-a" {
		t.Fatalf("cursor = %+v, %v", cursor, err)
	}
	if _, err := decodeSessionListCursor(&[]string{"not base64!"}[0]); err == nil {
		t.Fatal("invalid cursor accepted")
	}
	if !isAfterSessionListCursor(1000, "a", *cursor) {
		t.Fatal("older entry did not sort after the cursor")
	}
	if isAfterSessionListCursor(1234, "session-a", *cursor) {
		t.Fatal("cursor entry sorted after itself")
	}
}

// --- end-to-end bridge ---------------------------------------------------

// acpClient is a minimal ACP client over one line transport.
type acpClient struct {
	transport     *protocol.LineTransport
	mu            sync.Mutex
	requests      []string
	notifications []Notification
}

type Notification struct {
	method string
	params json.RawMessage
}

func newACPClient(t *testing.T, input io.Reader, output io.Writer) *acpClient {
	t.Helper()
	client := &acpClient{transport: protocol.NewLineTransport(input, output)}
	client.transport.OnNotification(func(method string, params json.RawMessage) {
		client.mu.Lock()
		client.notifications = append(client.notifications, Notification{method: method, params: params})
		client.mu.Unlock()
	})
	client.transport.Start()
	t.Cleanup(func() { client.transport.Close() })
	return client
}

func (c *acpClient) call(t *testing.T, method string, params any) map[string]any {
	t.Helper()
	raw, err := c.transport.Request(context.Background(), method, params)
	if err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("%s result: %v", method, err)
	}
	c.mu.Lock()
	c.requests = append(c.requests, method)
	c.mu.Unlock()
	return out
}

func (c *acpClient) updates() []SessionUpdate {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]SessionUpdate, 0, len(c.notifications))
	for _, notification := range c.notifications {
		if notification.method != ClientMethodSessionUpdate {
			continue
		}
		var payload struct {
			SessionID string        `json:"sessionId"`
			Update    SessionUpdate `json:"update"`
		}
		if json.Unmarshal(notification.params, &payload) == nil {
			out = append(out, payload.Update)
		}
	}
	return out
}

func TestAcpBridgeEndToEnd(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(root, &agentlooptestkit.DependenciesOptions{WorkingDirectory: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := agentlooptestkit.MountHarness(root); err != nil {
		t.Fatal(err)
	}
	adapter := agentlooptestkit.NewMockAdapter(agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("acp reply")))
	runtime, _ := cordis.Get(root, llm.Key)
	if _, err := runtime.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	workspace := realTempDir(t)
	if _, err := root.Plugin(&sessionpersistencejsonl.Plugin{}, map[string]any{
		"root": workspace, "compression": "none",
	}); err != nil {
		t.Fatal(err)
	}

	clientToAgentR, clientToAgentW := io.Pipe()
	agentToClientR, agentToClientW := io.Pipe()
	if _, err := root.Plugin(&Plugin{Hooks: &Hooks{Input: clientToAgentR, Output: agentToClientW}},
		map[string]any{"provider": "mock", "model": "mock"}); err != nil {
		t.Fatal(err)
	}
	client := newACPClient(t, agentToClientR, clientToAgentW)

	// initialize advertises the automation capabilities.
	init := client.call(t, MethodInitialize, map[string]any{"protocolVersion": ProtocolVersion})
	if init["protocolVersion"] != float64(ProtocolVersion) {
		t.Fatalf("protocolVersion = %v", init["protocolVersion"])
	}
	info, _ := init["agentInfo"].(map[string]any)
	if info["name"] != AgentName {
		t.Fatalf("agentInfo = %v", info)
	}
	capabilities, _ := init["agentCapabilities"].(map[string]any)
	sessionCapabilities, _ := capabilities["sessionCapabilities"].(map[string]any)
	for _, key := range []string{"close", "list", "resume"} {
		if _, ok := sessionCapabilities[key]; !ok {
			t.Fatalf("sessionCapabilities = %v", sessionCapabilities)
		}
	}

	// session/new returns the model config options.
	created := client.call(t, MethodSessionNew, map[string]any{"cwd": workspace, "mcpServers": []any{}})
	sessionID, _ := created["sessionId"].(string)
	if sessionID == "" {
		t.Fatalf("session/new = %v", created)
	}
	options, _ := created["configOptions"].([]any)
	if len(options) == 0 {
		t.Fatalf("configOptions = %v", created["configOptions"])
	}
	first, _ := options[0].(map[string]any)
	if first["id"] != "model" || first["type"] != "select" {
		t.Fatalf("model option = %v", first)
	}

	// session/prompt drives a real turn and streams ordered updates.
	response := client.call(t, MethodSessionPrompt, map[string]any{
		"sessionId": sessionID,
		"prompt":    []any{map[string]any{"type": "text", "text": "hello"}},
	})
	if response["stopReason"] != StopEndTurn {
		t.Fatalf("stopReason = %v", response["stopReason"])
	}
	updates := client.updates()
	messageText := ""
	for _, update := range updates {
		if update.SessionUpdate != UpdateAgentMessageChunk {
			continue
		}
		if content, ok := update.Content.(map[string]any); ok {
			if text, ok := content["text"].(string); ok {
				messageText += text
			}
		}
	}
	if messageText != "acp reply" {
		t.Fatalf("assistant chunks = %q (updates=%d)", messageText, len(updates))
	}

	// The session is listed while nothing else is active; the active one is not.
	listed := client.call(t, MethodSessionList, map[string]any{"cwd": workspace})
	if sessions, _ := listed["sessions"].([]any); len(sessions) != 0 {
		t.Fatalf("active session was listed: %v", sessions)
	}

	// session/close disposes the agent and the session becomes listable.
	client.call(t, MethodSessionClose, map[string]any{"sessionId": sessionID})
	listed = client.call(t, MethodSessionList, map[string]any{"cwd": workspace})
	sessions, _ := listed["sessions"].([]any)
	if len(sessions) != 1 {
		t.Fatalf("listed sessions = %v", sessions)
	}
	entry, _ := sessions[0].(map[string]any)
	if entry["sessionId"] != sessionID || entry["cwd"] != workspace {
		t.Fatalf("listed entry = %v", entry)
	}

	// session/resume restores it and returns the configuration options again.
	resumed := client.call(t, MethodSessionResume, map[string]any{"sessionId": sessionID, "cwd": workspace, "mcpServers": []any{}})
	if options, _ := resumed["configOptions"].([]any); len(options) == 0 {
		t.Fatalf("resume configOptions = %v", resumed)
	}
	client.call(t, MethodSessionClose, map[string]any{"sessionId": sessionID})
	_ = adapter
}

func TestAcpBridgeRejectsInvalidWorkspace(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(root, &agentlooptestkit.DependenciesOptions{WorkingDirectory: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := agentlooptestkit.MountHarness(root); err != nil {
		t.Fatal(err)
	}
	runtime, _ := cordis.Get(root, llm.Key)
	if _, err := runtime.RegisterAdapter(root, []string{"mock"}, agentlooptestkit.NewMockAdapter()); err != nil {
		t.Fatal(err)
	}
	workspace := realTempDir(t)
	if _, err := root.Plugin(&sessionpersistencejsonl.Plugin{}, map[string]any{
		"root": workspace, "compression": "none",
	}); err != nil {
		t.Fatal(err)
	}
	clientToAgentR, clientToAgentW := io.Pipe()
	agentToClientR, agentToClientW := io.Pipe()
	if _, err := root.Plugin(&Plugin{Hooks: &Hooks{Input: clientToAgentR, Output: agentToClientW}}, nil); err != nil {
		t.Fatal(err)
	}
	client := newACPClient(t, agentToClientR, clientToAgentW)
	if _, err := client.transport.Request(context.Background(), MethodSessionNew,
		map[string]any{"cwd": "relative", "mcpServers": []any{}}); err == nil {
		t.Fatal("relative cwd accepted")
	} else {
		var response *protocol.ResponseError
		if !errors.As(err, &response) || response.Message != "cwd must be an absolute path: relative" {
			t.Fatalf("error = %v", err)
		}
	}
	if _, err := client.transport.Request(context.Background(), MethodSessionPrompt,
		map[string]any{"sessionId": "missing", "prompt": []any{}}); err == nil {
		t.Fatal("unknown session accepted")
	} else if !strings.Contains(err.Error(), "unknown session: missing") {
		t.Fatalf("error = %v", err)
	}
}
