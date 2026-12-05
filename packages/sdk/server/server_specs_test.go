// Port of client-visible cases from DSH packages/sdk/server/tests/server.spec.ts
// and tests/time-zone.spec.ts that do not need the DSH harness's injected
// registry/loop doubles.

package sdkserver

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sdk/protocol"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// rejectingAdapter resolves no model, so initialize fails like DSH's
// `RejectingAdapter`.
type rejectingAdapter struct {
	*agentlooptestkit.MockAdapter
}

// ResolveModel implements the adapter resolution.
func (a rejectingAdapter) ResolveModel(context.Context, string, string) (llm.LlmResolvedModelInfo, error) {
	return llm.LlmResolvedModelInfo{}, errors.New("model unavailable: private/missing")
}

// TestInitializeRejectsMalformedReasoningEffortAtTheWireBoundary is DSH's
// `rejects malformed initialize reasoningEffort values at the wire boundary`.
func TestInitializeRejectsMalformedReasoningEffortAtTheWireBoundary(t *testing.T) {
	root, _ := sdkBench(t)
	server := startServer(t, root, newRecordingTransport(), Options{})
	for _, params := range []string{
		`{"cwd":".","provider":"deepseek-official","model":"model","reasoningEffort":""}`,
		`{"cwd":".","provider":"deepseek-official","model":"model","reasoningEffort":42}`,
	} {
		if _, err := server.HandleRequest(protocol.MethodInitialize, []byte(params)); err == nil ||
			err.Error() != "initialize reasoningEffort must be a non-empty string" {
			t.Fatalf("initialize %s error = %v", params, err)
		}
	}
}

// TestInitializeRejectsAnUnavailableExactModel is DSH's `rejects an unavailable
// exact model during initialize`.
func TestInitializeRejectsAnUnavailableExactModel(t *testing.T) {
	root, _ := sdkBench(t)
	runtime, _ := cordis.Get(root, llm.Key)
	if _, err := runtime.RegisterAdapter(root, []string{"private"},
		rejectingAdapter{MockAdapter: agentlooptestkit.NewMockAdapter()}); err != nil {
		t.Fatal(err)
	}
	server := startServer(t, root, newRecordingTransport(), Options{})
	workspace := t.TempDir()
	if _, err := server.Initialize(protocol.InitializeParams{
		CWD: workspace, Provider: "private", Model: "missing",
	}); err == nil || !strings.Contains(err.Error(), "model unavailable: private/missing") {
		t.Fatalf("initialize error = %v", err)
	}
	if _, err := server.Prompt(protocol.SessionPromptParams{
		SessionID:     "invalid-route",
		ContentBlocks: []protocol.SdkPromptContentBlock{protocol.NewPromptContentBlock(llm.TextBlock("must not run"))},
	}); err == nil || err.Error() != "SDK server is not initialized" {
		t.Fatalf("prompt error = %v", err)
	}
	server.mu.Lock()
	sessions := len(server.sessions)
	server.mu.Unlock()
	if sessions != 0 {
		t.Fatalf("sessions = %d", sessions)
	}
}

// TestRejectsInlineImagesWithoutAnAttachmentStore is DSH's `rejects inline SDK
// images when the composition has no attachment store`.
func TestRejectsInlineImagesWithoutAnAttachmentStore(t *testing.T) {
	root, adapter := sdkBench(t)
	server := startServer(t, root, newRecordingTransport(), Options{})
	workspace := t.TempDir()
	if _, err := server.Initialize(protocol.InitializeParams{CWD: workspace, Provider: "mock", Model: "mock"}); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	_, err := server.Prompt(protocol.SessionPromptParams{
		SessionID: "image",
		ContentBlocks: []protocol.SdkPromptContentBlock{
			protocol.NewPromptContentBlockImage(protocol.NewEncodedImageBlock("AQ==", "image/png")),
		},
	})
	if err == nil || err.Error() != "SDK image prompt requires an attachment store" {
		t.Fatalf("image prompt error = %v", err)
	}
	if requests := adapter.Requests(); len(requests) != 0 {
		t.Fatalf("model requests = %d", len(requests))
	}
}

// TestRecordsExplicitPromptTimeZonesAndRejectsInvalidOnes is DSH's prompt
// time-zone cases that do not need a process-zone double.
func TestRecordsExplicitPromptTimeZonesAndRejectsInvalidOnes(t *testing.T) {
	for _, testCase := range []struct {
		requested string
		canonical string
	}{
		{"UTC", "UTC"},
		{"Asia/Shanghai", "Asia/Shanghai"},
		{"Europe/London", "Europe/London"},
	} {
		t.Run(testCase.requested, func(t *testing.T) {
			root, _ := sdkBench(t, agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("READY")))
			server := startServer(t, root, newRecordingTransport(), Options{})
			workspace := t.TempDir()
			if _, err := server.Initialize(protocol.InitializeParams{CWD: workspace, Provider: "mock", Model: "mock"}); err != nil {
				t.Fatalf("initialize: %v", err)
			}
			zone := testCase.requested
			if _, err := server.Prompt(protocol.SessionPromptParams{
				SessionID:     "zone",
				ContentBlocks: []protocol.SdkPromptContentBlock{protocol.NewPromptContentBlock(llm.TextBlock("when is noon?"))},
				TimeZone:      &zone,
			}); err != nil {
				t.Fatalf("prompt: %v", err)
			}
			if err := server.Wait(protocol.SessionWaitParams{SessionID: "zone"}); err != nil {
				t.Fatalf("wait: %v", err)
			}
			zones := userZones(t, root, "zone")
			if len(zones) != 1 || zones[0] != testCase.canonical {
				t.Fatalf("zones = %v", zones)
			}
		})
	}

	root, _ := sdkBench(t)
	server := startServer(t, root, newRecordingTransport(), Options{})
	workspace := t.TempDir()
	if _, err := server.Initialize(protocol.InitializeParams{CWD: workspace, Provider: "mock", Model: "mock"}); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	for _, zone := range []string{"", " UTC", "CST", "+08:00", "Not/A_Real_Zone"} {
		requested := zone
		_, err := server.Prompt(protocol.SessionPromptParams{
			SessionID:     "rejected",
			ContentBlocks: []protocol.SdkPromptContentBlock{protocol.NewPromptContentBlock(llm.TextBlock("x"))},
			TimeZone:      &requested,
		})
		want := "timeZone must be UTC or a valid IANA Area/Location name: " + jsonQuote(zone)
		if err == nil || err.Error() != want {
			t.Fatalf("timeZone %q error = %v", zone, err)
		}
	}
	// A rejected zone never creates its Session.
	if _, live := liveAgent(root, "rejected"); live {
		t.Fatal("an invalid zone created a Session")
	}
	// session/query forwards its zone the same way.
	zone := "Asia/Shanghai"
	result, err := server.Query(protocol.SessionQueryParams{
		SessionID:     "query-zone",
		ContentBlocks: []protocol.SdkPromptContentBlock{protocol.NewPromptContentBlock(llm.TextBlock("x"))},
		TimeZone:      &zone,
	})
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if result.Kind != "prompt" {
		t.Fatalf("query kind = %q", result.Kind)
	}
	if err := server.Wait(protocol.SessionWaitParams{SessionID: "query-zone"}); err != nil {
		t.Fatalf("wait: %v", err)
	}
	zones := userZones(t, root, "query-zone")
	if len(zones) != 1 || zones[0] != "Asia/Shanghai" {
		t.Fatalf("query zones = %v", zones)
	}
}

// TestRejectsNonStringTimeZone is DSH's `rejects a non-string session/prompt
// timeZone`.
func TestRejectsNonStringTimeZone(t *testing.T) {
	root, _ := sdkBench(t)
	server := startServer(t, root, newRecordingTransport(), Options{})
	if _, err := server.Initialize(protocol.InitializeParams{CWD: t.TempDir(), Provider: "mock", Model: "mock"}); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	_, err := server.HandleRequest(protocol.MethodSessionPrompt,
		[]byte(`{"sessionId":"zone","contentBlocks":[{"type":"text","text":"x"}],"timeZone":8}`))
	if err == nil || err.Error() != "session/prompt timeZone must be a string" {
		t.Fatalf("prompt timeZone error = %v", err)
	}
	_, err = server.HandleRequest(protocol.MethodSessionQuery,
		[]byte(`{"sessionId":"zone","contentBlocks":[{"type":"text","text":"x"}],"timeZone":8}`))
	if err == nil || err.Error() != "session/query timeZone must be a string" {
		t.Fatalf("query timeZone error = %v", err)
	}
}

// TestResolvesARelativeCwdBeforeCreatingTheSession is DSH's `resolves a
// relative cwd before creating the session`.
func TestResolvesARelativeCwdBeforeCreatingTheSession(t *testing.T) {
	root, _ := sdkBench(t, agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("ok")))
	server := startServer(t, root, newRecordingTransport(), Options{})
	processDir, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	relative, err := filepath.Rel(processDir, t.TempDir())
	if err != nil || strings.HasPrefix(relative, "..") {
		t.Skipf("the temporary directory is not under the process working directory: %v", err)
	}
	if _, err := server.Initialize(protocol.InitializeParams{CWD: relative, Provider: "mock", Model: "mock"}); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	if _, err := server.Prompt(protocol.SessionPromptParams{
		SessionID:     "relative",
		ContentBlocks: []protocol.SdkPromptContentBlock{protocol.NewPromptContentBlock(llm.TextBlock("x"))},
	}); err != nil {
		t.Fatalf("prompt: %v", err)
	}
	agent, live := liveAgent(root, "relative")
	if !live {
		t.Fatal("the session was not created")
	}
	if !filepath.IsAbs(agent.Session().Header().Cwd) {
		t.Fatalf("header cwd = %q", agent.Session().Header().Cwd)
	}
}

// userZones returns the recorded client time zone of every committed user
// message ("" when the prompt carried none).
func userZones(t *testing.T, root cordis.Context, sessionID string) []string {
	t.Helper()
	agent, live := liveAgent(root, sessionID)
	if !live {
		t.Fatalf("no live agent for %q", sessionID)
	}
	zones := []string{}
	for _, event := range agent.Session().Events() {
		if event.Type != session.EventUserMessage {
			continue
		}
		var data struct {
			Source json.RawMessage `json:"source"`
		}
		if err := event.DecodeData(&data); err != nil {
			t.Fatalf("decode user/message: %v", err)
		}
		var source struct {
			Kind           string `json:"kind"`
			ClientTimeZone string `json:"clientTimeZone"`
		}
		if err := json.Unmarshal(data.Source, &source); err != nil {
			t.Fatalf("decode user message source: %v", err)
		}
		if source.Kind != llm.SourceUser {
			continue
		}
		zones = append(zones, source.ClientTimeZone)
	}
	return zones
}

// liveAgent returns one live registry agent.
func liveAgent(root cordis.Context, sessionID string) (coreagent.Agent, bool) {
	registry, ok := cordis.Get(root, coreagent.Key)
	if !ok || registry == nil {
		return nil, false
	}
	return registry.Get(session.SessionID(sessionID))
}

// jsonQuote is DSH's JSON.stringify of a string.
func jsonQuote(value string) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		return `""`
	}
	return string(encoded)
}
