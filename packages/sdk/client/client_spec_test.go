// Port of the remaining DSH packages/sdk/client/tests/sdk-client.spec.ts cases
// (the low-level journeys client_test.go does not already cover). The runtime is
// the scripted env-driven fixture in fake_runtime_dsh_test.go — this test binary
// re-executed in "dsh" mode speaking the real protocol on stdio.

package sdkclient

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sdk/protocol"
)

// dshEnvironment materializes the fixture environment, dropping inherited FAKE_*
// variables so one test's script never leaks into another.
func dshEnvironment(environment map[string]string) func() []string {
	return func() []string {
		out := make([]string, 0, len(os.Environ())+len(environment)+2)
		for _, entry := range os.Environ() {
			if strings.HasPrefix(entry, "FAKE_") || strings.HasPrefix(entry, fakeRuntimeEnv+"=") ||
				strings.HasPrefix(entry, fakeModeEnv+"=") {
				continue
			}
			out = append(out, entry)
		}
		out = append(out, fakeRuntimeEnv+"=1", fakeModeEnv+"="+dshFakeRuntimeMode)
		for key, value := range environment {
			out = append(out, key+"="+value)
		}
		return out
	}
}

// dshRuntimeOptions builds the scripted runtime specification.
func dshRuntimeOptions(t *testing.T, environment map[string]string, configure func(*RuntimeProcessOptions)) RuntimeProcessOptions {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	options := RuntimeProcessOptions{
		Command:             executable,
		Environment:         dshEnvironment(environment),
		Description:         "scripted fake runtime",
		InitializeTimeoutMs: 5_000,
		ShutdownTimeoutMs:   1_000,
		DisposeEOFGraceMs:   1_000,
		DisposeGraceMs:      3_000,
	}
	if configure != nil {
		configure(&options)
	}
	return options
}

// newDSHClient builds a low-level client over the scripted runtime.
func newDSHClient(t *testing.T, environment map[string]string, configure func(*RuntimeProcessOptions)) *Client {
	t.Helper()
	client := NewClientWithRuntime(Options{}, dshRuntimeOptions(t, environment, configure))
	t.Cleanup(func() { _ = client.Close() })
	return client
}

// newDSHHarness builds the high-level API over the scripted runtime.
func newDSHHarness(t *testing.T, environment map[string]string, configure func(*RuntimeProcessOptions), options HarnessOptions) *Harness {
	t.Helper()
	if options.Provider == "" {
		options.Provider = "fake"
	}
	if options.Model == "" {
		options.Model = "fake"
	}
	harness, err := NewHarnessWithRuntime(dshRuntimeOptions(t, environment, configure), options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = harness.Close() })
	return harness
}

// recordLines decodes a newline-delimited JSON record file.
func recordLines(t *testing.T, path string) []map[string]any {
	t.Helper()
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var records []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(text)), "\n") {
		if line == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("decode %q: %v", line, err)
		}
		records = append(records, record)
	}
	return records
}

// assertJSONEqual compares a decoded value with expected JSON.
func assertJSONEqual(t *testing.T, label string, got any, wantJSON string) {
	t.Helper()
	var want any
	if err := json.Unmarshal([]byte(wantJSON), &want); err != nil {
		t.Fatalf("expected %s: %v", label, err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s = %#v, want %#v", label, got, want)
	}
}

// TestClientLowLevelPromptQueuesLiteralSlashTextAndImages sends literal slash
// text and image blocks through the low-level prompt method.
func TestClientLowLevelPromptQueuesLiteralSlashTextAndImages(t *testing.T) {
	directory := t.TempDir()
	record := filepath.Join(directory, "requests.jsonl")
	harness := newDSHHarness(t, map[string]string{"FAKE_RECORD_REQUESTS": record}, nil, HarnessOptions{})
	if err := harness.Start(); err != nil {
		t.Fatal(err)
	}
	blocks := []protocol.SdkPromptContentBlock{
		protocol.NewPromptContentBlock(llm.TextBlock("/compact")),
		protocol.NewPromptContentBlockImage(protocol.SdkEncodedImageBlock{
			Type: "image", Data: "aW1hZ2U=", MimeType: "image/png",
		}),
	}
	messageID, err := harness.Client().Prompt("literal", blocks, "")
	if err != nil {
		t.Fatalf("prompt: %v", err)
	}
	if !strings.HasPrefix(messageID, "fake-user-") {
		t.Fatalf("message id = %q", messageID)
	}
	records := recordLines(t, record)
	var prompt map[string]any
	for _, entry := range records {
		if entry["method"] == protocol.MethodSessionPrompt {
			prompt = entry
		}
	}
	if prompt == nil {
		t.Fatalf("no session/prompt record in %v", records)
	}
	assertJSONEqual(t, "params", prompt["params"], `{"sessionId":"literal","contentBlocks":[
		{"type":"text","text":"/compact"},
		{"type":"image","data":"aW1hZ2U=","mimeType":"image/png"}]}`)
}

// TestClientLowLevelPromptSendsTimeZoneAsWireField sends the prompt time zone
// as the timeZone field only when one is given.
func TestClientLowLevelPromptSendsTimeZoneAsWireField(t *testing.T) {
	directory := t.TempDir()
	record := filepath.Join(directory, "requests.jsonl")
	harness := newDSHHarness(t, map[string]string{"FAKE_RECORD_REQUESTS": record}, nil, HarnessOptions{})
	if err := harness.Start(); err != nil {
		t.Fatal(err)
	}
	blocks := []protocol.SdkPromptContentBlock{protocol.NewPromptContentBlock(llm.TextBlock("when is noon?"))}
	if _, err := harness.Client().Prompt("zone", blocks, "UTC"); err != nil {
		t.Fatal(err)
	}
	if _, err := harness.Client().Prompt("zone", blocks, ""); err != nil {
		t.Fatal(err)
	}
	var prompts []any
	for _, entry := range recordLines(t, record) {
		if entry["method"] == protocol.MethodSessionPrompt {
			prompts = append(prompts, entry["params"])
		}
	}
	assertJSONEqual(t, "prompts", prompts, `[
		{"sessionId":"zone","contentBlocks":[{"type":"text","text":"when is noon?"}],"timeZone":"UTC"},
		{"sessionId":"zone","contentBlocks":[{"type":"text","text":"when is noon?"}]}
	]`)
}

// TestClientReturnsACommandResultWithoutStatusNotifications settles `/compact`
// without waiting for turn or idle notifications.
func TestClientReturnsACommandResultWithoutStatusNotifications(t *testing.T) {
	harness := newDSHHarness(t, nil, nil, HarnessOptions{})
	result, err := harness.Session("commands").Run("/compact", nil)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if result.FinalResponse != "/compact" || result.FinishReason == nil || *result.FinishReason != "completed" {
		t.Fatalf("result = %+v", result)
	}
	types := []string{}
	for _, event := range result.Events {
		types = append(types, event.Type)
	}
	if !reflect.DeepEqual(types, []string{"command/run", "command/done"}) {
		t.Fatalf("event types = %v", types)
	}
	for _, notification := range result.Notifications {
		if notification.Method == protocol.NotificationSessionStatus {
			t.Fatalf("session.status reached a settled command")
		}
	}
}

// TestClientRestoresAHandleWithOptionalPermissions restores a handle with and
// without an explicit permission preset.
func TestClientRestoresAHandleWithOptionalPermissions(t *testing.T) {
	for _, permissionMode := range []string{"", "danger-full-access"} {
		name := permissionMode
		if name == "" {
			name = "absent"
		}
		t.Run(name, func(t *testing.T) {
			directory := t.TempDir()
			record := filepath.Join(directory, "requests.jsonl")
			harness := newDSHHarness(t, map[string]string{"FAKE_RECORD_REQUESTS": record}, nil, HarnessOptions{})
			sessionHandle, err := harness.ResumeSession("saved-session", permissionMode)
			if err != nil {
				t.Fatalf("resume: %v", err)
			}
			if sessionHandle.ID() != "saved-session" {
				t.Fatalf("session id = %q", sessionHandle.ID())
			}
			result, err := sessionHandle.Run([]protocol.SdkPromptContentBlock{
				protocol.NewPromptContentBlock(llm.TextBlock("continue"))}, nil)
			if err != nil {
				t.Fatalf("run: %v", err)
			}
			if result.SessionID != "saved-session" {
				t.Fatalf("result session = %q", result.SessionID)
			}
			want := `{"sessionId":"saved-session"}`
			if permissionMode != "" {
				want = `{"sessionId":"saved-session","permissionMode":"` + permissionMode + `"}`
			}
			for _, entry := range recordLines(t, record) {
				if entry["method"] == protocol.MethodSessionResume {
					assertJSONEqual(t, "resume params", entry["params"], want)
					return
				}
			}
			t.Fatal("no session/resume record")
		})
	}
}

// TestClientPropagatesResumeFailures surfaces a failed session resume.
func TestClientPropagatesResumeFailures(t *testing.T) {
	harness := newDSHHarness(t, map[string]string{"FAKE_RESUME_ERROR": "1"}, nil, HarnessOptions{})
	_, err := harness.ResumeSession("missing", "")
	if err == nil || !strings.Contains(err.Error(), "session not found") {
		t.Fatalf("error = %v", err)
	}
}

// TestClientReadsAndChangesDirectoriesPerSession keeps working directories per
// lazy Session.
func TestClientReadsAndChangesDirectoriesPerSession(t *testing.T) {
	harness := newDSHHarness(t, nil, nil, HarnessOptions{})
	first := harness.Session("directory-first")
	second := harness.Session("directory-second")
	origin, err := first.GetWorkingDirectory()
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	child, err := first.SetWorkingDirectory("child")
	if err != nil {
		t.Fatalf("set: %v", err)
	}
	if child != filepath.Join(origin, "child") {
		t.Fatalf("child = %q, want %q", child, filepath.Join(origin, "child"))
	}
	current, err := first.GetWorkingDirectory()
	if err != nil || current != child {
		t.Fatalf("get after set = %q, %v", current, err)
	}
	other, err := second.GetWorkingDirectory()
	if err != nil || other != origin {
		t.Fatalf("second = %q, %v", other, err)
	}
}

// TestClientRejectsAMalformedDirectoryResponse rejects a non-string cwd.
func TestClientRejectsAMalformedDirectoryResponse(t *testing.T) {
	harness := newDSHHarness(t, map[string]string{"FAKE_MALFORMED_DIRECTORY": "1"}, nil, HarnessOptions{})
	if _, err := harness.Session("").GetWorkingDirectory(); err == nil ||
		!strings.Contains(err.Error(), "returned no working directory") {
		t.Fatalf("get error = %v", err)
	}
	if _, err := harness.Session("").SetWorkingDirectory("."); err == nil ||
		!strings.Contains(err.Error(), "returned no working directory") {
		t.Fatalf("set error = %v", err)
	}
}

// TestClientPreservesToolDenialDetails passes native and PTC denial events
// through unchanged: their data meta survives and no schema fields are added.
func TestClientPreservesToolDenialDetails(t *testing.T) {
	extra := `[
		{"type":"tool/result","data":{"turn":1,"step":1,"message":{
			"source":{"kind":"tool","callId":"native-call"},
			"content":[{"type":"tool-result","toolCallId":"native-call",
				"content":[{"type":"text","text":"Error: blocked by policy"}],"isError":true}],
			"role":"user","id":"native-result"},
			"error":{"name":"AutoReviewDeniedError","code":"AUTO_REVIEW_DENIED","reason":" native raw\nreason "}}},
		{"type":"tool/ptc-dispatch-start","data":{"rootCallId":"run-code-call","parentCallId":"run-code-call",
			"subCallId":"run-code-call:ptc:1","name":"bash","arguments":{"command":"git push --force"}}},
		{"type":"tool/ptc-dispatch","data":{"rootCallId":"run-code-call","parentCallId":"run-code-call",
			"subCallId":"run-code-call:ptc:1","name":"bash","arguments":{"command":"git push --force"},
			"isError":true,"content":[{"type":"text","text":"Error: blocked by policy"}],
			"meta":{"cwd":"/selected","path":"/selected/note.txt","view":{"line":3}},
			"error":{"name":"AutoReviewDeniedError","code":"AUTO_REVIEW_DENIED","reason":" ptc raw\nreason "}}}
	]`
	harness := newQueryHarness(t, map[string]string{queryExtraEventsEnv: extra}, 0)
	result, err := harness.Session("owned").Run("go", nil)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	types := []string{}
	for _, event := range result.Events {
		types = append(types, event.Type)
	}
	if !reflect.DeepEqual(types, []string{"agent/inbox/spliced", "tool/result", "tool/ptc-dispatch-start",
		"tool/ptc-dispatch", "assistant/message", "turn/end"}) {
		t.Fatalf("types = %v", types)
	}
	for _, event := range result.Events {
		if event.Type != "tool/ptc-dispatch" {
			continue
		}
		var data map[string]any
		if err := event.DecodeData(&data); err != nil {
			t.Fatalf("decode: %v", err)
		}
		assertJSONEqual(t, "meta", data["meta"], `{"cwd":"/selected","path":"/selected/note.txt","view":{"line":3}}`)
		for _, forbidden := range []string{"description", "parameters", "schema"} {
			if _, present := data[forbidden]; present {
				t.Fatalf("ptc data gained %q: %v", forbidden, data)
			}
		}
	}
}

// TestClientRunsATurnEndToEnd reuses one runtime across two sessions and keeps
// the committed stream shape.
func TestClientRunsATurnEndToEnd(t *testing.T) {
	harness := newDSHHarness(t, map[string]string{"FAKE_TEXT": "turn answer"}, nil, HarnessOptions{})
	first, err := harness.Run([]protocol.SdkPromptContentBlock{
		protocol.NewPromptContentBlock(llm.TextBlock("say hi"))}, nil)
	if err != nil {
		t.Fatalf("first run: %v", err)
	}
	if first.FinalResponse != "turn answer" {
		t.Fatalf("final response = %q", first.FinalResponse)
	}
	types := []string{}
	for _, event := range first.Events {
		types = append(types, event.Type)
	}
	if !reflect.DeepEqual(types, []string{"agent/inbox/spliced", "turn/start", "assistant/message", "turn/end"}) {
		t.Fatalf("types = %v", types)
	}
	second, err := harness.Run([]protocol.SdkPromptContentBlock{
		protocol.NewPromptContentBlock(llm.TextBlock("again"))}, nil)
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	if second.SessionID == first.SessionID {
		t.Fatal("both runs reused one session")
	}
}

// TestClientComparesTurnEventTypes pins the fake runtime's committed stream to
// the DSH fixture shape the spec asserts verbatim.
func TestClientComparesTurnEventTypes(t *testing.T) {
	encoded, err := json.Marshal(textStream("turn answer"))
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"type":"chunk","time":0,"chunk":{"type":"block-start","index":0,"blockType":"text"}},` +
		`{"type":"text-chunks","time0":0,"index":0,"dt":[],"texts":["turn answer"]},` +
		`{"type":"chunk","time":0,"chunk":{"type":"block-end","index":0,"block":{"type":"text","text":"turn answer"}}},` +
		`{"type":"chunk","time":0,"chunk":{"type":"finish","reason":{"kind":"stop"}}}]`
	var got, expected any
	if err := json.Unmarshal(encoded, &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(want), &expected); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, expected) {
		t.Fatalf("stream = %s", encoded)
	}
}

// TestClientKeepsEventsRootScopedWhileStreamingTheTree forwards descendant
// notifications but folds only root events.
func TestClientKeepsEventsRootScopedWhileStreamingTheTree(t *testing.T) {
	harness := newDSHHarness(t, map[string]string{"FAKE_SUBAGENT": "1"}, nil, HarnessOptions{})
	var seen []Notification
	result, err := harness.Run([]protocol.SdkPromptContentBlock{
		protocol.NewPromptContentBlock(llm.TextBlock("delegate"))}, &RunOptions{
		SessionID:      "parent-1",
		OnNotification: func(notification Notification) { seen = append(seen, notification) },
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	methods := map[string]bool{}
	childEvents := 0
	for _, notification := range seen {
		methods[notification.Method] = true
		var params struct {
			SessionID string `json:"sessionId"`
		}
		_ = json.Unmarshal(notification.Params, &params)
		if notification.Method == protocol.NotificationSessionEvent && params.SessionID == "parent-1-child" {
			childEvents++
		}
	}
	if !methods[protocol.NotificationSubagentStarted] || !methods[protocol.NotificationSubagentFinished] {
		t.Fatalf("methods = %v", methods)
	}
	if childEvents == 0 {
		t.Fatal("child session events were not forwarded")
	}
	for _, event := range result.Events {
		if event.Type != session.EventAssistantMessage {
			continue
		}
		var data session.AssistantMessageData
		if event.DecodeData(&data) != nil {
			continue
		}
		if text := llm.ExtractTextContent(data.Message.Content); text == "child says hi" {
			t.Fatal("a descendant message entered the root event stream")
		}
	}
}

// TestClientSendsTheConfiguredHandshakeExactlyOnce sends the configured
// cwd/provider/model/effort/cap and approval flags in one handshake.
func TestClientSendsTheConfiguredHandshakeExactlyOnce(t *testing.T) {
	directory := t.TempDir()
	record := filepath.Join(directory, "init.jsonl")
	maxTokens := 4096
	approval := true
	harness := newDSHHarness(t, map[string]string{"FAKE_RECORD_INIT": record}, nil, HarnessOptions{
		Cwd:              directory,
		Provider:         "custom-provider",
		Model:            "custom-model",
		ReasoningEffort:  llm.ReasoningEffortID("max"),
		MaxTokens:        &maxTokens,
		ApprovalRequests: &approval,
	})
	for _, text := range []string{"one", "two"} {
		if _, err := harness.Run([]protocol.SdkPromptContentBlock{
			protocol.NewPromptContentBlock(llm.TextBlock(text))}, nil); err != nil {
			t.Fatalf("run %q: %v", text, err)
		}
	}
	records := recordLines(t, record)
	if len(records) != 1 {
		t.Fatalf("handshakes = %d", len(records))
	}
	assertJSONEqual(t, "handshake", records[0], `{
		"cwd":"`+directory+`","provider":"custom-provider","model":"custom-model",
		"reasoningEffort":"max","maxTokens":4096,"approvalRequests":true}`)
}

// TestClientResolvesARelativeLaunchCwd sends an absolute handshake cwd so the
// child cannot double-resolve a relative path.
func TestClientResolvesARelativeLaunchCwd(t *testing.T) {
	directory := t.TempDir()
	inner := filepath.Join(directory, "worker")
	if err := os.Mkdir(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	current, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	relativeCwd, err := filepath.Rel(current, inner)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.IsAbs(relativeCwd) {
		t.Fatalf("expected a relative path, got %q", relativeCwd)
	}
	record := filepath.Join(directory, "init.jsonl")
	harness := newDSHHarness(t, map[string]string{
		"FAKE_RECORD_INIT": record, "FAKE_ECHO_CWD_IN_INIT": "1",
	}, func(options *RuntimeProcessOptions) { options.Cwd = relativeCwd }, HarnessOptions{})
	if err := harness.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	identity, err := harness.Client().Initialize(protocol.InitializeParams{
		CWD: inner, Provider: "p", Model: "m",
	})
	if err != nil {
		t.Fatalf("initialize: %v", err)
	}
	resolved, err := filepath.EvalSymlinks(inner)
	if err != nil {
		t.Fatal(err)
	}
	if identity.ServerInfo.Version != resolved {
		t.Fatalf("child cwd = %q, want %q", identity.ServerInfo.Version, resolved)
	}
	records := recordLines(t, record)
	cwds := []any{}
	for _, entry := range records {
		cwds = append(cwds, entry["cwd"])
	}
	absoluteInner, err := filepath.Abs(relativeCwd)
	if err != nil {
		t.Fatal(err)
	}
	assertJSONEqual(t, "cwds", cwds, `["`+absoluteInner+`","`+inner+`"]`)
}

// TestClientPropagatesInitializeErrorsAndKeepsRetrying surfaces a JSON-RPC
// handshake error and keeps the retry path alive.
func TestClientPropagatesInitializeErrorsAndKeepsRetrying(t *testing.T) {
	harness := newDSHHarness(t, map[string]string{"FAKE_INIT_ERROR": "1"}, nil, HarnessOptions{})
	_, err := harness.Run([]string{}, nil)
	var response *protocol.ResponseError
	if !errors.As(err, &response) {
		t.Fatalf("error = %v, want a JSON-RPC response error", err)
	}
	if response.Message != "scripted init failure" || response.Code == nil {
		// The fixture speaks through the production transport, whose server side
		// writes -32603 for a handler error (DSH's raw fixture writes 7); the
		// observable contract is that the handshake rejection reaches the caller
		// as a JSON-RPC response error with the runtime's message.
		t.Fatalf("response = %#v", response)
	}
	if _, err := harness.Run([]protocol.SdkPromptContentBlock{
		protocol.NewPromptContentBlock(llm.TextBlock("later"))}, nil); err == nil {
		t.Fatal("the retry unexpectedly succeeded")
	}
}

// TestClientDoesNotReplaceTheClientWhenCloseWinsAFailedHandshake keeps the
// original client when a terminal close races a pending handshake.
func TestClientDoesNotReplaceTheClientWhenCloseWinsAFailedHandshake(t *testing.T) {
	harness, err := NewHarnessWithRuntime(dshRuntimeOptions(t,
		map[string]string{"FAKE_HANG_INIT": "1"}, func(options *RuntimeProcessOptions) {
			options.InitializeTimeoutMs = 60_000
		}), HarnessOptions{Provider: "fake", Model: "fake"})
	if err != nil {
		t.Fatal(err)
	}
	original := harness.Client()
	settled := make(chan error, 1)
	go func() { settled <- harness.Start() }()
	// Give the handshake time to reach the hanging runtime.
	time.Sleep(50 * time.Millisecond)
	if err := harness.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	select {
	case err := <-settled:
		if err == nil {
			t.Fatal("the handshake unexpectedly succeeded")
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the handshake never settled")
	}
	if harness.Client() != original {
		t.Fatal("the failed handshake replaced a closed client")
	}
}

// TestClientRetriesAFailedHandshakeWithAFreshProcess retries the handshake with
// a new subprocess and treats close as terminal.
func TestClientRetriesAFailedHandshakeWithAFreshProcess(t *testing.T) {
	directory := t.TempDir()
	marker := filepath.Join(directory, "first-boot-failed")
	harness := newDSHHarness(t, map[string]string{
		"FAKE_INIT_ERROR_ONCE_FILE": marker, "FAKE_TEXT": "second boot answer",
	}, nil, HarnessOptions{})
	firstClient := harness.Client()
	if err := harness.Start(); err == nil || !strings.Contains(err.Error(), "scripted first-boot failure") {
		t.Fatalf("first start error = %v", err)
	}
	if _, statErr := os.Stat(marker); statErr != nil {
		t.Fatalf("marker was not written: %v", statErr)
	}
	result, err := harness.Run([]protocol.SdkPromptContentBlock{
		protocol.NewPromptContentBlock(llm.TextBlock("again"))}, nil)
	if err != nil {
		t.Fatalf("retry run: %v", err)
	}
	if harness.Client() == firstClient {
		t.Fatal("the retry reused the failed client")
	}
	if result.FinalResponse != "second boot answer" {
		t.Fatalf("final response = %q", result.FinalResponse)
	}
	if err := harness.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, err := harness.Run([]protocol.SdkPromptContentBlock{
		protocol.NewPromptContentBlock(llm.TextBlock("after-close"))}, nil); !IsTransportClosed(err) {
		t.Fatalf("post-close error = %v, want TransportClosedError", err)
	}
}

// TestClientRejectsAMalformedInitializeResult rejects a handshake with no
// server identity.
func TestClientRejectsAMalformedInitializeResult(t *testing.T) {
	harness := newDSHHarness(t, map[string]string{"FAKE_MALFORMED": "1"}, nil, HarnessOptions{})
	_, err := harness.Run([]protocol.SdkPromptContentBlock{
		protocol.NewPromptContentBlock(llm.TextBlock("bad"))}, nil)
	var protocolErr *SdkProtocolError
	if !errors.As(err, &protocolErr) {
		t.Fatalf("error = %v, want SdkProtocolError", err)
	}
}

// TestClientCloseIsTerminalAfterScopeExit fails reuse after a close.
func TestClientCloseIsTerminalAfterScopeExit(t *testing.T) {
	harness := newDSHHarness(t, nil, nil, HarnessOptions{})
	if _, err := harness.Run([]protocol.SdkPromptContentBlock{
		protocol.NewPromptContentBlock(llm.TextBlock("scoped"))}, nil); err != nil {
		t.Fatalf("run: %v", err)
	}
	if err := harness.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, err := harness.Run([]protocol.SdkPromptContentBlock{
		protocol.NewPromptContentBlock(llm.TextBlock("after"))}, nil); !IsTransportClosed(err) {
		t.Fatalf("error = %v, want TransportClosedError", err)
	}
}

// TestClientConstructsThePublicClientLazily exposes a client without spawning a
// runtime.
func TestClientConstructsThePublicClientLazily(t *testing.T) {
	harness, err := NewHarness(HarnessOptions{ProcessCwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if harness.Client() == nil {
		t.Fatal("no client")
	}
	if err := harness.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}

// TestClientBoundsProfileInitialization names the selected profile in the
// handshake diagnostic.
func TestClientBoundsProfileInitialization(t *testing.T) {
	client := newDSHClient(t, map[string]string{"FAKE_HANG_INIT": "1"}, func(options *RuntimeProcessOptions) {
		options.Description = `dsh profile "profile-without-sdk-server"`
		options.InitializeTimeoutMs = 50
		options.DisposeEOFGraceMs = 100
	})
	_, err := client.Initialize(protocol.InitializeParams{CWD: processCwd(), Provider: "p", Model: "m"})
	var timeoutErr *RequestTimeoutError
	if !errors.As(err, &timeoutErr) {
		t.Fatalf("error = %v, want RequestTimeoutError", err)
	}
	if !strings.Contains(timeoutErr.Message, `initialize timed out after 50ms waiting for dsh profile "profile-without-sdk-server"`) {
		t.Fatalf("message = %q", timeoutErr.Message)
	}
}

// TestClientTimesOutAHungRequest names the stderr tail at the per-call bound.
func TestClientTimesOutAHungRequest(t *testing.T) {
	client := newDSHClient(t, map[string]string{
		"FAKE_HANG_PROMPT": "1",
		"FAKE_STDERR":      "runtime accepted initialize but hung the prompt",
	}, nil)
	if _, err := client.Initialize(protocol.InitializeParams{CWD: processCwd(), Provider: "p", Model: "m"}); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	timeout := 200
	_, err := client.Request(context.Background(), protocol.MethodSessionPrompt,
		protocol.SessionPromptParams{SessionID: "s", ContentBlocks: normalizeOne("hi")}, &timeout)
	var timeoutErr *RequestTimeoutError
	if !errors.As(err, &timeoutErr) {
		t.Fatalf("error = %v, want RequestTimeoutError", err)
	}
	if !strings.Contains(timeoutErr.Message, "session/prompt timed out") ||
		!strings.Contains(timeoutErr.Message, "stderr tail:\nruntime accepted initialize but hung the prompt") {
		t.Fatalf("message = %q", timeoutErr.Message)
	}
}

// normalizeOne wraps one text block.
func normalizeOne(text string) []protocol.SdkPromptContentBlock {
	blocks, _ := normalizeInput(text)
	return blocks
}

// TestClientAppliesTheClientWideRequestTimeout uses the configured bound when no
// per-call timeout is given.
func TestClientAppliesTheClientWideRequestTimeout(t *testing.T) {
	client := newDSHClient(t, map[string]string{"FAKE_HANG_PROMPT": "1"}, func(options *RuntimeProcessOptions) {
		options.RequestTimeoutMs = 400
	})
	_, err := client.Prompt("s", normalizeOne("hi"), "")
	var timeoutErr *RequestTimeoutError
	if !errors.As(err, &timeoutErr) {
		t.Fatalf("error = %v, want RequestTimeoutError", err)
	}
}

// TestClientRejectsAMalformedPromptAcceptance rejects an accepted-prompt answer
// without a message id.
func TestClientRejectsAMalformedPromptAcceptance(t *testing.T) {
	client := newDSHClient(t, map[string]string{"FAKE_MALFORMED_PROMPT": "1"}, nil)
	_, err := client.Prompt("s", normalizeOne("hi"), "")
	var protocolErr *SdkProtocolError
	if !errors.As(err, &protocolErr) {
		t.Fatalf("error = %v, want SdkProtocolError", err)
	}
}

// TestClientFailsPendingRequestsWhenTheRuntimeDies reports the exit code and
// stderr tail for a runtime that died before the handshake.
func TestClientFailsPendingRequestsWhenTheRuntimeDies(t *testing.T) {
	client := newDSHClient(t, map[string]string{
		"FAKE_EXIT_BEFORE_INIT": "1", "FAKE_STDERR": "fatal: scripted death",
	}, nil)
	_, err := client.Initialize(protocol.InitializeParams{CWD: processCwd(), Provider: "p", Model: "m"})
	if !IsTransportClosed(err) {
		t.Fatalf("error = %v, want TransportClosedError", err)
	}
	if !strings.Contains(err.Error(), "exit code: 3") || !strings.Contains(err.Error(), "fatal: scripted death") {
		t.Fatalf("message = %q", err.Error())
	}
	if _, err := client.Request(context.Background(), protocol.MethodInitialize, nil, nil); !IsTransportClosed(err) {
		t.Fatalf("post-death error = %v", err)
	}
}

// TestClientFlushesAnUnterminatedStderrLine keeps a trailing partial stderr line
// in the tail.
func TestClientFlushesAnUnterminatedStderrLine(t *testing.T) {
	client := newDSHClient(t, map[string]string{
		"FAKE_STDERR_NO_NEWLINE": "no trailing newline", "FAKE_EXIT_BEFORE_INIT": "1",
	}, nil)
	_, err := client.Initialize(protocol.InitializeParams{CWD: processCwd(), Provider: "p", Model: "m"})
	if err == nil || !strings.Contains(err.Error(), "no trailing newline") {
		t.Fatalf("error = %v", err)
	}
}

// TestClientReportsASpawnFailure surfaces a spawn error through the transport.
func TestClientReportsASpawnFailure(t *testing.T) {
	client := newDSHClient(t, nil, func(options *RuntimeProcessOptions) {
		options.Command = filepath.Join(os.TempDir(), "dsh-no-such-process-command")
		options.Args = nil
	})
	timeout := 1_000
	_, err := client.Request(context.Background(), protocol.MethodInitialize, nil, &timeout)
	if !IsTransportClosed(err) {
		t.Fatalf("error = %v, want TransportClosedError", err)
	}
	if !strings.Contains(err.Error(), "spawn error") {
		t.Fatalf("message = %q", err.Error())
	}
}

// TestClientCloseIsIdempotentAndTerminal reaps the child once and fails later
// use; a never-started client closes as a no-op.
func TestClientCloseIsIdempotentAndTerminal(t *testing.T) {
	client := newDSHClient(t, nil, nil)
	if _, err := client.Initialize(protocol.InitializeParams{CWD: processCwd(), Provider: "p", Model: "m"}); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	first, second := make(chan error, 1), make(chan error, 1)
	go func() { first <- client.Close() }()
	go func() { second <- client.Close() }()
	if err := <-first; err != nil {
		t.Fatalf("first close: %v", err)
	}
	if err := <-second; err != nil {
		t.Fatalf("second close: %v", err)
	}
	if err := client.Start(); !IsTransportClosed(err) {
		t.Fatalf("start after close = %v", err)
	}
	if _, err := client.Request(context.Background(), "anything", nil, nil); !IsTransportClosed(err) {
		t.Fatalf("request after close = %v", err)
	}
	untouched := NewClientWithRuntime(Options{}, dshRuntimeOptions(t, nil, nil))
	if err := untouched.Close(); err != nil {
		t.Fatalf("close without a child: %v", err)
	}
}

// TestClientEscalatesThroughSIGTERM records the graceful rung for a runtime that
// ignores EOF.
func TestClientEscalatesThroughSIGTERM(t *testing.T) {
	if isWindows() {
		t.Skip("Windows maps every signal to TerminateProcess; the ladder skips the graceful tier")
	}
	directory := t.TempDir()
	sigtermFile := filepath.Join(directory, "sigterm.txt")
	client := newDSHClient(t, map[string]string{
		"FAKE_IGNORE_EOF": "1", "FAKE_SIGTERM_FILE": sigtermFile,
	}, func(options *RuntimeProcessOptions) {
		options.ShutdownTimeoutMs = 100
		options.DisposeEOFGraceMs = 100
	})
	if _, err := client.Initialize(protocol.InitializeParams{CWD: processCwd(), Provider: "p", Model: "m"}); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, err := os.Stat(sigtermFile); err != nil {
		t.Fatalf("SIGTERM marker: %v", err)
	}
}

// TestClientEscalatesToSIGKILLWhenTheRuntimeTrapsSIGTERM reaps a runtime that
// survives SIGTERM.
func TestClientEscalatesToSIGKILLWhenTheRuntimeTrapsSIGTERM(t *testing.T) {
	if isWindows() {
		t.Skip("Windows has no graceful tier to trap")
	}
	client := newDSHClient(t, map[string]string{
		"FAKE_IGNORE_EOF": "1", "FAKE_TRAP_SIGTERM": "1",
	}, func(options *RuntimeProcessOptions) {
		options.ShutdownTimeoutMs = 100
		options.DisposeEOFGraceMs = 100
	})
	if _, err := client.Initialize(protocol.InitializeParams{CWD: processCwd(), Provider: "p", Model: "m"}); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}

// TestClientDeliversNotificationsInWireOrder feeds unfiltered and filtered
// subscriptions in wire order and sends an empty params object for a bare
// request.
func TestClientDeliversNotificationsInWireOrder(t *testing.T) {
	client := newDSHClient(t, nil, nil)
	if _, err := client.Initialize(protocol.InitializeParams{CWD: processCwd(), Provider: "p", Model: "m"}); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	all := client.Subscribe(nil)
	defer all.Close()
	idleOnly := client.Subscribe(func(notification Notification) bool {
		return notification.Method == protocol.NotificationSessionStatus &&
			strings.Contains(string(notification.Params), `"idle"`)
	})
	defer idleOnly.Close()
	firstPending := make(chan Notification, 1)
	go func() {
		notification, err := all.Next(context.Background())
		if err == nil {
			firstPending <- notification
		}
	}()
	if _, err := client.Prompt("sub-test", normalizeOne("go"), ""); err != nil {
		t.Fatalf("prompt: %v", err)
	}
	select {
	case first := <-firstPending:
		if first.Method != protocol.NotificationSessionEvent {
			t.Fatalf("first notification = %s", first.Method)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("no notification arrived")
	}
	idle, err := idleOnly.Next(context.Background())
	if err != nil || idle.Method != protocol.NotificationSessionStatus {
		t.Fatalf("idle = %v, %v", idle, err)
	}
	if _, ok := idleOnly.TryNext(); ok {
		t.Fatal("the filtered subscription retained an extra notification")
	}
	raw, err := client.Request(context.Background(), protocol.MethodInitialize, nil, nil)
	if err != nil {
		t.Fatalf("bare initialize: %v", err)
	}
	var identity protocol.InitializeResult
	if err := json.Unmarshal(raw, &identity); err != nil || identity.ServerInfo.Name != "deepseek-harness-sdk-runtime" {
		t.Fatalf("identity = %s (%v)", raw, err)
	}
	// Drain the queued turn, then detach.
	for {
		notification, err := all.Next(context.Background())
		if err != nil {
			t.Fatalf("drain: %v", err)
		}
		if notification.Method == protocol.NotificationSessionStatus &&
			strings.Contains(string(notification.Params), `"idle"`) {
			break
		}
	}
	all.Close()
	if _, err := all.Next(context.Background()); err == nil ||
		!strings.Contains(err.Error(), "notification subscription closed") {
		t.Fatalf("closed subscription error = %v", err)
	}
}

// TestClientContainsAThrowingFilter contains a filter failure to its own
// subscription.
func TestClientContainsAThrowingFilter(t *testing.T) {
	client := newDSHClient(t, nil, nil)
	if _, err := client.Initialize(protocol.InitializeParams{CWD: processCwd(), Provider: "p", Model: "m"}); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	broken := client.Subscribe(func(Notification) bool { panic(errors.New("filter exploded")) })
	brokenNonError := client.Subscribe(func(Notification) bool { panic("string boom") })
	healthy := client.Subscribe(func(notification Notification) bool {
		return notification.Method == protocol.NotificationSessionStatus &&
			strings.Contains(string(notification.Params), `"idle"`)
	})
	defer healthy.Close()
	if _, err := client.Prompt("filter-contain", normalizeOne("go"), ""); err != nil {
		t.Fatalf("prompt: %v", err)
	}
	if _, err := healthy.Next(context.Background()); err != nil {
		t.Fatalf("healthy subscription: %v", err)
	}
	if _, err := broken.Next(context.Background()); err == nil ||
		!strings.Contains(err.Error(), "filter exploded") {
		t.Fatalf("broken filter error = %v", err)
	}
	if _, err := brokenNonError.Next(context.Background()); err == nil ||
		!strings.Contains(err.Error(), "string boom") {
		t.Fatalf("non-error filter failure = %v", err)
	}
}

// TestClientCloseDropsQueuedNotificationsWhileDeathKeepsThemDrainable keeps
// already-delivered notifications drainable after runtime teardown.
func TestClientCloseDropsQueuedNotificationsWhileDeathKeepsThemDrainable(t *testing.T) {
	client := newDSHClient(t, nil, nil)
	if _, err := client.Initialize(protocol.InitializeParams{CWD: processCwd(), Provider: "p", Model: "m"}); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	closed := client.Subscribe(nil)
	drainable := client.Subscribe(nil)
	if _, err := client.Prompt("queue-drop", normalizeOne("go"), ""); err != nil {
		t.Fatalf("prompt: %v", err)
	}
	if _, ok := closed.TryNext(); !ok {
		t.Fatal("no notification was delivered")
	}
	closed.Close()
	if _, ok := closed.TryNext(); ok {
		t.Fatal("manual close kept the queue")
	}
	if _, err := closed.Next(context.Background()); err == nil ||
		!strings.Contains(err.Error(), "notification subscription closed") {
		t.Fatalf("closed error = %v", err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, ok := drainable.TryNext(); !ok {
		t.Fatal("runtime teardown dropped already-delivered notifications")
	}
}

// TestClientSubscriptionsBornAfterTerminationFail immediately fails a
// subscription created after termination.
func TestClientSubscriptionsBornAfterTerminationFail(t *testing.T) {
	client := newDSHClient(t, nil, nil)
	if _, err := client.Initialize(protocol.InitializeParams{CWD: processCwd(), Provider: "p", Model: "m"}); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, err := client.Subscribe(nil).Next(context.Background()); !IsTransportClosed(err) {
		t.Fatalf("error = %v, want TransportClosedError", err)
	}
	dead := newDSHClient(t, map[string]string{"FAKE_EXIT_BEFORE_INIT": "1"}, nil)
	_, _ = dead.Initialize(protocol.InitializeParams{CWD: processCwd(), Provider: "p", Model: "m"})
	if _, err := dead.Subscribe(nil).Next(context.Background()); !IsTransportClosed(err) {
		t.Fatalf("dead runtime error = %v", err)
	}
}

// TestClientClosesSubscriptionsWithTheRuntime rejects a parked waiter.
func TestClientClosesSubscriptionsWithTheRuntime(t *testing.T) {
	client := newDSHClient(t, nil, nil)
	if _, err := client.Initialize(protocol.InitializeParams{CWD: processCwd(), Provider: "p", Model: "m"}); err != nil {
		t.Fatalf("initialize")
	}
	subscription := client.Subscribe(nil)
	parked := make(chan error, 1)
	go func() {
		_, err := subscription.Next(context.Background())
		parked <- err
	}()
	time.Sleep(20 * time.Millisecond)
	if err := client.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	select {
	case err := <-parked:
		if !IsTransportClosed(err) {
			t.Fatalf("error = %v, want TransportClosedError", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the parked waiter was never rejected")
	}
}

// TestClientScopesTheSessionTreeAcrossMultiHopLineage scopes lineage edges and
// ignores foreign sessions, self-loops and empty parents.
func TestClientScopesTheSessionTreeAcrossMultiHopLineage(t *testing.T) {
	client := newDSHClient(t, nil, nil)
	if _, err := client.Initialize(protocol.InitializeParams{CWD: processCwd(), Provider: "p", Model: "m"}); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	tree := client.SubscribeSessionTree("root")
	defer tree.Close()
	inject := func(method, params string) {
		client.dispatchNotification(Notification{Method: method, Params: json.RawMessage(params)})
	}
	unknownChild := `{"type":"subagent/catalog","seq":0,"time":1,"data":{"version":1,"childId":"unreadable-child","childCreatedAt":1,"mode":"unknown"}}`
	inject(protocol.NotificationSessionEvent, `{"sessionId":"root","event":`+unknownChild+`}`)
	inject(protocol.NotificationSubagentStarted, `{"parentSessionId":"root","childSessionId":"child"}`)
	inject(protocol.NotificationSubagentStarted, `{"parentSessionId":"child","childSessionId":"grandchild"}`)
	inject(protocol.NotificationSessionEvent, `{"sessionId":"grandchild","event":{"type":"noop"}}`)
	inject(protocol.NotificationSessionEvent, `{"sessionId":"stranger","event":{"type":"noop"}}`)
	inject(protocol.NotificationSubagentStarted, `{"parentSessionId":"other-root","childSessionId":"other-child"}`)
	subtree := client.SubscribeSessionTree("child")
	defer subtree.Close()
	inject(protocol.NotificationSubagentFinished, `{"parentSessionId":"root","childSessionId":"child"}`)
	inject(protocol.NotificationSubagentFinished, `{"parentSessionId":"child","childSessionId":"grandchild"}`)
	first, ok := subtree.TryNext()
	if !ok || !strings.Contains(string(first.Params), `"childSessionId":"child"`) {
		t.Fatalf("subtree first = %s", first.Params)
	}
	second, ok := subtree.TryNext()
	if !ok || !strings.Contains(string(second.Params), `"childSessionId":"grandchild"`) {
		t.Fatalf("subtree second = %s", second.Params)
	}
	inject(protocol.NotificationSubagentStarted, `{"parentSessionId":"loop","childSessionId":"loop"}`)
	inject(protocol.NotificationSubagentStarted, `{"parentSessionId":"","childSessionId":"x"}`)
	inject(protocol.NotificationSubagentFinished, `{"childSessionId":"root"}`)
	expectRootTreeNotification(t, tree, "session.event")
	expectRootTreeNotification(t, tree, protocol.NotificationSubagentStarted)
	expectRootTreeNotification(t, tree, protocol.NotificationSubagentStarted)
	expectRootTreeNotification(t, tree, "session.event")
	expectRootTreeNotification(t, tree, protocol.NotificationSubagentFinished)
	expectRootTreeNotification(t, tree, protocol.NotificationSubagentFinished)
	expectRootTreeNotification(t, tree, protocol.NotificationSubagentFinished)
}

// expectRootTreeNotification asserts the next tree notification's method.
func expectRootTreeNotification(t *testing.T, subscription *NotificationSubscription, method string) {
	t.Helper()
	notification, ok := subscription.TryNext()
	if !ok {
		t.Fatalf("no queued notification, want %s", method)
	}
	if notification.Method != method {
		t.Fatalf("method = %s, want %s", notification.Method, method)
	}
}

// TestClientRejectsMalformedWireEvents rejects the malformed consumed event
// shapes.
func TestClientRejectsMalformedWireEvents(t *testing.T) {
	cases := map[string]map[string]string{
		"non-object event":           {"FAKE_MALFORMED_EVENT": "1"},
		"assistant without content":  {"FAKE_MALFORMED_MESSAGE": "1"},
		"assistant without data":     {"FAKE_MESSAGE_WITHOUT_DATA": "1"},
		"turn/end literal reason":    {"FAKE_MALFORMED_REASON": "1"},
		"turn/end aborted cause":     {"FAKE_MALFORMED_REASON": "aborted"},
		"turn/end unknown abort":     {"FAKE_MALFORMED_REASON": "abort-unknown"},
		"turn/end hook without text": {"FAKE_MALFORMED_REASON": "hook"},
		"turn/end without data":      {"FAKE_MALFORMED_REASON": "no-data"},
	}
	for name, environment := range cases {
		t.Run(name, func(t *testing.T) {
			harness := newDSHHarness(t, environment, nil, HarnessOptions{})
			_, err := harness.Run([]protocol.SdkPromptContentBlock{
				protocol.NewPromptContentBlock(llm.TextBlock("bad"))}, nil)
			var protocolErr *SdkProtocolError
			if !errors.As(err, &protocolErr) {
				t.Fatalf("error = %v, want SdkProtocolError", err)
			}
		})
	}
}

// TestClientAcceptsTheCompleteHookCancellationCause keeps a scripted hook abort
// with its reason.
func TestClientAcceptsTheCompleteHookCancellationCause(t *testing.T) {
	harness := newDSHHarness(t, map[string]string{
		"FAKE_REASON_KIND": "aborted", "FAKE_ABORT_REASON_KIND": "hook",
	}, nil, HarnessOptions{})
	result, err := harness.Run([]protocol.SdkPromptContentBlock{
		protocol.NewPromptContentBlock(llm.TextBlock("hook-abort"))}, nil)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	var reason session.TurnEndReason
	found := false
	for _, event := range result.Events {
		if event.Type != session.EventTurnEnd {
			continue
		}
		var data session.TurnEndData
		if err := event.DecodeData(&data); err != nil {
			t.Fatalf("decode: %v", err)
		}
		reason = data.Reason
		found = true
	}
	if !found || reason.Kind != "aborted" || reason.Reason == nil ||
		reason.Reason.Kind != "hook" || reason.Reason.Reason != "scripted hook abort" {
		t.Fatalf("reason = %+v", reason)
	}
}

// TestClientKeepsOnlyTheNewestStderrLines bounds the stderr tail at 400 lines.
func TestClientKeepsOnlyTheNewestStderrLines(t *testing.T) {
	lines := make([]string, 450)
	for index := range lines {
		lines[index] = "line-" + strconv.Itoa(index)
	}
	client := newDSHClient(t, map[string]string{
		"FAKE_STDERR": strings.Join(lines, "\n"), "FAKE_EXIT_BEFORE_INIT": "1",
	}, nil)
	_, err := client.Initialize(protocol.InitializeParams{CWD: processCwd(), Provider: "p", Model: "m"})
	if err == nil {
		t.Fatal("initialize unexpectedly succeeded")
	}
	if !strings.Contains(err.Error(), "line-449") || strings.Contains(err.Error(), "line-0\n") {
		t.Fatalf("tail is not bounded: %q", err.Error())
	}
}

// TestClientPureHelpers covers input normalization and final-response folding.
func TestClientPureHelpers(t *testing.T) {
	blocks, err := normalizeInput("x")
	if err != nil || len(blocks) != 1 || blocks[0].Block.Type != llm.BlockText || blocks[0].Block.Text != "x" {
		t.Fatalf("normalizeInput = %+v, %v", blocks, err)
	}
	passed := []protocol.SdkPromptContentBlock{protocol.NewPromptContentBlock(llm.TextBlock("y"))}
	same, err := normalizeInput(passed)
	if err != nil || len(same) != 1 || same[0].Block.Text != "y" {
		t.Fatalf("blocks = %+v, %v", same, err)
	}
	if FinalResponse(nil) != "" {
		t.Fatal("empty events have a final response")
	}
	events := []session.SessionEvent{
		sessionEventForTest(t, `{"type":"turn/start","seq":0,"time":0,"data":{"turn":0}}`),
		sessionEventForTest(t, `{"type":"assistant/message","seq":1,"time":0,"data":{"message":{"content":[
			{"type":"text","text":"first"}]}}}`),
		sessionEventForTest(t, `{"type":"assistant/message","seq":2,"time":0,"data":{"message":{"content":[
			{"type":"text","text":"a"},{"type":"tool-call"},{"type":"text","text":"b"}]}}}`),
	}
	if got := FinalResponse(events); got != "ab" {
		t.Fatalf("final response = %q", got)
	}
}

// sessionEventForTest decodes one wire event.
func sessionEventForTest(t *testing.T, raw string) session.SessionEvent {
	t.Helper()
	var value session.SessionEvent
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		t.Fatalf("decode event: %v", err)
	}
	return value
}

// TestClientRequiresAStartedClientForServerRequests installs request handlers
// only after start and answers a server approval request over the wire.
func TestClientRequiresAStartedClientForServerRequests(t *testing.T) {
	client := newDSHClient(t, map[string]string{"FAKE_APPROVAL": "1"}, nil)
	handler := func(context.Context, string, json.RawMessage) (any, error) {
		return map[string]any{"outcome": "rejected"}, nil
	}
	if err := client.OnRequest(handler); err == nil ||
		!strings.Contains(err.Error(), "start the SDK client") {
		t.Fatalf("pre-start error = %v", err)
	}
	notifications := client.Subscribe(nil)
	defer notifications.Close()
	if err := client.Start(); err != nil {
		t.Fatal(err)
	}
	var seen sync.Map
	if err := client.OnRequest(func(_ context.Context, method string, params json.RawMessage) (any, error) {
		seen.Store("method", method)
		seen.Store("params", string(params))
		return map[string]any{"outcome": "rejected"}, nil
	}); err != nil {
		t.Fatalf("onRequest: %v", err)
	}
	approval := true
	if _, err := client.Initialize(protocol.InitializeParams{
		CWD: processCwd(), Provider: "mock", Model: "mock", ApprovalRequests: &approval,
	}); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		notification, ok := notifications.TryNext()
		if !ok {
			time.Sleep(5 * time.Millisecond)
			continue
		}
		if notification.Method != "approval/response" {
			continue
		}
		if !strings.Contains(string(notification.Params), `"outcome":"rejected"`) {
			t.Fatalf("response = %s", notification.Params)
		}
		value, _ := seen.Load("method")
		if value != protocol.MethodApprovalRequest {
			t.Fatalf("handler method = %v", value)
		}
		if err := client.Close(); err != nil {
			t.Fatalf("close: %v", err)
		}
		if err := client.OnRequest(handler); err == nil ||
			!strings.Contains(err.Error(), "client is closed; create a new client") {
			t.Fatalf("post-close error = %v", err)
		}
		return
	}
	t.Fatal("no approval response arrived")
}

// TestClientRetainsCancellationReasons keeps every aborted cause.
func TestClientRetainsCancellationReasons(t *testing.T) {
	for _, kind := range []string{"user", "parent", "disposed", "legacy"} {
		t.Run(kind, func(t *testing.T) {
			harness := newDSHHarness(t, map[string]string{
				"FAKE_REASON_KIND": "aborted", "FAKE_ABORT_REASON_KIND": kind,
			}, nil, HarnessOptions{})
			result, err := harness.Run([]protocol.SdkPromptContentBlock{
				protocol.NewPromptContentBlock(llm.TextBlock("cancelled"))}, nil)
			if err != nil {
				t.Fatalf("run: %v", err)
			}
			found := false
			for _, event := range result.Events {
				if event.Type != session.EventTurnEnd {
					continue
				}
				var data session.TurnEndData
				if err := event.DecodeData(&data); err != nil {
					t.Fatalf("decode: %v", err)
				}
				if data.Reason.Kind != "aborted" || data.Reason.Reason == nil || data.Reason.Reason.Kind != kind {
					t.Fatalf("reason = %+v", data.Reason)
				}
				found = true
			}
			if !found {
				t.Fatal("no turn/end event")
			}
		})
	}
}
