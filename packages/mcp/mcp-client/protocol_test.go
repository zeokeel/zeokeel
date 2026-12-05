// Go-only unit tests for the protocol-level pieces: public tool names, the
// reconnect policy, secret redaction, credential templates, diagnostics, and
// the one-shot probe.

package mcpclient

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestPublicToolName asserts the naming contract, including the lossy
// normalization hash.
func TestPublicToolName(t *testing.T) {
	if got := PublicToolName("docs", "search"); got != "mcp__docs__search" {
		t.Fatalf("clean name = %q", got)
	}
	long := strings.Repeat("x", 80)
	got := PublicToolName("docs", long)
	if len(got) != MaxPublicNameLength || !strings.HasSuffix(got, PublicToolName("docs", long)[MaxPublicNameLength-PublicNameHashLength:]) {
		t.Fatalf("truncated name = %q (%d)", got, len(got))
	}
	first := PublicToolName("docs", long)
	second := PublicToolName("docs", long)
	if first != second {
		t.Fatalf("not deterministic: %q vs %q", first, second)
	}
	if PublicToolName("docs", long+"y") == first {
		t.Fatal("distinct identities collapsed")
	}
	dotted := PublicToolName("srv", "a.b")
	if strings.ContainsAny(dotted, ".") || dotted == "mcp__srv__a.b" {
		t.Fatalf("invalid characters survived: %q", dotted)
	}
}

// TestResolveReconnectPolicy asserts the defaults and the refusals.
func TestResolveReconnectPolicy(t *testing.T) {
	policy, err := ResolveReconnectPolicy(nil, "p")
	if err != nil || !policy.Enabled || policy.InitialDelayMs != 500 || policy.MaxDelayMs != 30000 || policy.MaxAttempts != 10 {
		t.Fatalf("defaults = %+v err=%v", policy, err)
	}
	zero := 0.0
	if _, err := ResolveReconnectPolicy(&ReconnectConfig{InitialDelayMs: &zero}, "p"); err == nil {
		t.Fatal("zero delay accepted")
	}
	attempts := 1.5
	if _, err := ResolveReconnectPolicy(&ReconnectConfig{MaxAttempts: &attempts}, "p"); err == nil {
		t.Fatal("fractional attempts accepted")
	}
	big, small := 100.0, 10.0
	if _, err := ResolveReconnectPolicy(&ReconnectConfig{InitialDelayMs: &big, MaxDelayMs: &small}, "p"); err == nil {
		t.Fatal("inverted delays accepted")
	}
}

// TestRedaction asserts template resolution, secret capture, and diagnostics.
func TestRedaction(t *testing.T) {
	if err := AssertTemplateSyntax("ok ${credential:TOKEN}", "p"); err != nil {
		t.Fatalf("valid token refused: %v", err)
	}
	if err := AssertTemplateSyntax("bad ${TOKEN}", "p"); err == nil {
		t.Fatal("malformed token accepted")
	}
	resolved, err := ResolveTemplateString("a ${credential:TOKEN} b", "p", func(ref string) (string, bool) {
		if ref == "TOKEN" {
			return "secret", true
		}
		return "", false
	})
	if err != nil || resolved != "a secret b" {
		t.Fatalf("resolved = %q err=%v", resolved, err)
	}
	if _, err := ResolveTemplateString("${credential:MISSING}", "p", func(string) (string, bool) { return "", false }); !IsMissingTemplateValue(err) {
		t.Fatalf("missing credential = %v", err)
	}
	secrets := map[string]bool{"secret": true, "longer-secret": true}
	if got := RedactSecrets("a secret and longer-secret", secrets); got != "a [redacted] and [redacted]" {
		t.Fatalf("redacted = %q", got)
	}
}

// TestDescribeError asserts the cause chain flattening.
func TestDescribeError(t *testing.T) {
	inner := errors.New("inner")
	outer := errors.Join(errors.New("outer"), inner)
	described := DescribeError(outer)
	if !strings.Contains(described, "outer") || !strings.Contains(described, "inner") {
		t.Fatalf("described = %q", described)
	}
	if got := DescribeError(nil); got != "nil" {
		t.Fatalf("nil = %q", got)
	}
}

// TestMcpRequestErrorMapping asserts the JSON-RPC and transport mappings.
func TestMcpRequestErrorMapping(t *testing.T) {
	protocol := &ProtocolError{Code: -32602, Message: "bad args"}
	err := McpRequestError(protocol, `tool "x"`, nil)
	toolErr, ok := err.(*McpToolError)
	if !ok || toolErr.Code != CodeRequestFailed || !strings.Contains(toolErr.Error(), "JSON-RPC error -32602") {
		t.Fatalf("protocol mapping = %v", err)
	}
	local := NewMcpLocalError("closed", CodeConnectionClosed, nil)
	if mapped := McpRequestError(local, "op", nil); mapped != error(local) {
		t.Fatalf("local identity lost: %v", mapped)
	}
	timeout := McpRequestError(&RequestTimeoutError{Message: "late"}, "op", nil)
	if toolErr, ok := timeout.(*McpToolError); !ok || toolErr.Code != CodeTimeout {
		t.Fatalf("timeout mapping = %v", timeout)
	}
	redacted := McpRequestError(protocol, `tool "x"`, func(text string) string { return "[redacted]" })
	if redacted.Error() != "[redacted]" || redacted.(*McpToolError).Unwrap() != nil {
		t.Fatalf("redacted mapping = %v", redacted)
	}
}

// TestOAuthFailureClassification asserts the authorization reasons.
func TestOAuthFailureClassification(t *testing.T) {
	if failure, ok := OAuthFailure(&HTTPError{Status: 401, Kind: HTTPKindAuthentication}); !ok || failure.Reason != ReasonRejected {
		t.Fatalf("401 = %v", failure)
	}
	if failure, ok := OAuthFailure(&OAuthResponseError{Code: OAuthInvalidGrant}); !ok || failure.Reason != ReasonRejected {
		t.Fatalf("invalid_grant = %v", failure)
	}
	if _, ok := OAuthFailure(errors.New("boom")); ok {
		t.Fatal("ordinary failure classified as authorization")
	}
}

// TestProbeStdio asserts the probe path: identity, tool names, duration, and
// confirmed closure.
func TestProbeStdio(t *testing.T) {
	composition := boot(t)
	config, err := ParseConfig(stdioConfig("probe-me", fakeModeBasic, nil))
	if err != nil {
		t.Fatal(err)
	}
	timeoutMs := 10_000.0
	result, err := ProbeServer(composition.root, config, McpProbeOptions{TimeoutMs: &timeoutMs})
	if err != nil {
		t.Fatalf("probe: %v", err)
	}
	if result.Success == nil {
		t.Fatalf("probe failed: %+v", result.Failure)
	}
	if result.Success.ServerInfo == nil || result.Success.ServerInfo.Name != "fake-everything" {
		t.Fatalf("serverInfo = %+v", result.Success.ServerInfo)
	}
	if len(result.Success.ToolNames) != 6 || result.Success.Truncated {
		t.Fatalf("toolNames = %v truncated=%v", result.Success.ToolNames, result.Success.Truncated)
	}
	if !result.Close.CloseConfirmed {
		t.Fatalf("close = %+v", result.Close)
	}
}

// TestProbeFailureIsClassified asserts a missing executable reports a
// connect-stage failure instead of throwing.
func TestProbeFailureIsClassified(t *testing.T) {
	composition := boot(t)
	config := stdioConfig("broken", fakeModeBasic, nil)
	config["command"] = "/nonexistent/never-an-mcp-server"
	parsed, err := ParseConfig(config)
	if err != nil {
		t.Fatal(err)
	}
	timeoutMs := 5_000.0
	result, err := ProbeServer(composition.root, parsed, McpProbeOptions{TimeoutMs: &timeoutMs})
	if err != nil {
		t.Fatalf("probe threw: %v", err)
	}
	if result.Failure == nil || result.Failure.Stage != ProbeStageConnect {
		t.Fatalf("failure = %+v", result.Failure)
	}
}

// TestProbeTruncatesToolNames asserts the name cap.
func TestProbeTruncatesToolNames(t *testing.T) {
	composition := boot(t)
	config, err := ParseConfig(stdioConfig("cap", fakeModeBasic, nil))
	if err != nil {
		t.Fatal(err)
	}
	limit := 2
	timeoutMs := 10_000.0
	result, err := ProbeServer(composition.root, config, McpProbeOptions{TimeoutMs: &timeoutMs, MaxToolNames: &limit})
	if err != nil || result.Success == nil {
		t.Fatalf("probe: %v %+v", err, result.Failure)
	}
	if len(result.Success.ToolNames) != 2 || !result.Success.Truncated {
		t.Fatalf("toolNames = %v truncated=%v", result.Success.ToolNames, result.Success.Truncated)
	}
}

// TestConfigSchemaRefusals asserts the union's field-level refusals.
func TestConfigSchemaRefusals(t *testing.T) {
	if _, err := ParseConfig(map[string]any{"transport": "stdio", "serverName": "bad name!", "command": "x"}); err == nil {
		t.Fatal("invalid serverName accepted")
	}
	if _, err := ParseConfig(map[string]any{"transport": "stdio", "serverName": "ok"}); err == nil {
		t.Fatal("missing command accepted")
	}
	if _, err := ParseConfig(map[string]any{"transport": "streamable-http", "serverName": "ok"}); err == nil {
		t.Fatal("missing url accepted")
	}
	config, err := ParseConfig(map[string]any{"transport": "stdio", "serverName": "ok", "command": "x"})
	if err != nil {
		t.Fatal(err)
	}
	if config.ToolCallTimeoutMs != DefaultToolCallTimeoutMs || config.CloseTimeoutMs != DefaultCloseTimeoutMs ||
		config.MaxInstructionBytes != DefaultMaxInstructionBytes || config.ToolLoading != ToolLoadingEager ||
		config.CatalogDescriptionMaxLength != DefaultCatalogDescriptionMaxLength {
		t.Fatalf("defaults = %+v", config)
	}
}

// TestOAuthWithAuthorizationHeader asserts the mutual exclusion.
func TestOAuthWithAuthorizationHeader(t *testing.T) {
	config := Config{Transport: TransportHTTP, Headers: map[string]string{"authorization": "Bearer x"},
		OAuth: &McpOAuthConfig{CredentialKey: "mcp-client/x"}}
	if !HasOAuthWithAuthorizationHeader(config) {
		t.Fatal("not detected")
	}
	config.Headers = map[string]string{"Accept": "application/json"}
	if HasOAuthWithAuthorizationHeader(config) {
		t.Fatal("false positive")
	}
}

// TestWithDeadline asserts the timeout mapping.
func TestWithDeadline(t *testing.T) {
	_, err := WithDeadline(func(ctx context.Context) (int, error) {
		<-ctx.Done()
		return 0, ctx.Err()
	}, 10, "budget elapsed")
	if err == nil || !strings.Contains(err.Error(), "budget elapsed") {
		t.Fatalf("deadline = %v", err)
	}
	value, err := WithDeadline(func(context.Context) (int, error) { return 7, nil }, 1000, "unused")
	if err != nil || value != 7 {
		t.Fatalf("value = %d err=%v", value, err)
	}
	_ = time.Now
}

// scriptedTransport is a Transport whose peer answers through the test.
type scriptedTransport struct {
	mu       sync.Mutex
	frames   []rpcMessage
	receiver func([]byte)
	onClose  func()
	onError  func(error)
	protocol string
}

func (t *scriptedTransport) Start(context.Context) error { return nil }
func (t *scriptedTransport) Send(_ context.Context, frame []byte) error {
	var message rpcMessage
	if err := json.Unmarshal(frame, &message); err != nil {
		return err
	}
	t.mu.Lock()
	t.frames = append(t.frames, message)
	t.mu.Unlock()
	if message.Method == "initialize" && len(message.ID) > 0 {
		t.push(`{"jsonrpc":"2.0","id":` + string(message.ID) +
			`,"result":{"protocolVersion":"2025-06-18","capabilities":{},"serverInfo":{"name":"scripted","version":"1"}}}`)
	}
	return nil
}
func (t *scriptedTransport) Close() error                    { return nil }
func (t *scriptedTransport) SessionID() string               { return "" }
func (t *scriptedTransport) SetProtocolVersion(v string)     { t.protocol = v }
func (t *scriptedTransport) OnMessage(receiver func([]byte)) { t.receiver = receiver }
func (t *scriptedTransport) OnClose(observer func())         { t.onClose = observer }
func (t *scriptedTransport) OnError(observer func(error))    { t.onError = observer }

// push delivers one server-to-client frame.
func (t *scriptedTransport) push(frame string) {
	if t.receiver != nil {
		t.receiver([]byte(frame))
	}
}

// framesSent lists the frames the client wrote.
func (t *scriptedTransport) framesSent() []rpcMessage {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]rpcMessage(nil), t.frames...)
}

// lastReply finds the reply frame the client wrote for one id.
func (x *scriptedTransport) lastReply(t *testing.T, id string) rpcMessage {
	t.Helper()
	for _, frame := range x.framesSent() {
		if string(frame.ID) == id && frame.Method == "" {
			return frame
		}
	}
	t.Fatalf("no reply frame for id %s", id)
	return rpcMessage{}
}

// TestClientAnswersOnlyPingToServerRequests pins the client's declared
// capability set: `initialize` sends `capabilities: {}`, so a server-initiated
// `roots/list`, `sampling/createMessage`, or `elicitation/create` has no
// handler and answers `-32601 Method not found`, exactly as the SDK's Protocol
// does. Only `ping` answers `{}`.
func TestClientAnswersOnlyPingToServerRequests(t *testing.T) {
	transport := &scriptedTransport{}
	client := NewClient(ClientName, ClientVersion)
	if err := client.Connect(context.Background(), transport); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	initialize := transport.framesSent()[0]
	var params struct {
		Capabilities map[string]any `json:"capabilities"`
	}
	if err := json.Unmarshal(initialize.Params, &params); err != nil {
		t.Fatalf("initialize params: %v", err)
	}
	if len(params.Capabilities) != 0 {
		t.Fatalf("initialize capabilities = %v, want an empty object", params.Capabilities)
	}
	for _, method := range []string{"roots/list", "sampling/createMessage", "elicitation/create"} {
		transport.push(`{"jsonrpc":"2.0","id":"req","method":"` + method + `"}`)
		reply := transport.lastReply(t, `"req"`)
		if reply.Error == nil || reply.Error.Code != rpcMethodNotFound || reply.Error.Message != "Method not found" {
			t.Fatalf("%s reply = %+v, want -32601 Method not found", method, reply)
		}
		if reply.Method != "" || len(reply.Result) != 0 {
			t.Fatalf("%s reply = %+v, want an error frame", method, reply)
		}
	}
	transport.push(`{"jsonrpc":"2.0","id":"ping","method":"ping"}`)
	ping := transport.lastReply(t, `"ping"`)
	if ping.Error != nil || string(ping.Result) != `{}` {
		t.Fatalf("ping reply = %+v, want {}", ping)
	}
}
