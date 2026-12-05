// Port of DSH packages/acp/acp/tests/bridge.spec.ts.
//
// The automation-only ACP bridge: handshake, workspace, session lifecycle,
// listing/pagination, and model configuration.

package acp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// TestBridgeAdvertisesTheStandardAutomationControls is DSH's `advertises the
// standard automation controls without private metadata`.
func TestBridgeAdvertisesTheStandardAutomationControls(t *testing.T) {
	h := newACPHarness(t, harnessOptions{})
	response := h.client.mustRequest(MethodInitialize, map[string]any{
		"protocolVersion": ProtocolVersion,
		"clientCapabilities": map[string]any{
			"_meta": map[string]any{"terminal_output": true},
		},
	})
	want := map[string]any{
		"protocolVersion": float64(ProtocolVersion),
		"agentInfo":       map[string]any{"name": AgentName, "version": AgentVersion},
		"agentCapabilities": map[string]any{
			"mcpCapabilities":    map[string]any{"http": true},
			"promptCapabilities": map[string]any{"image": false, "audio": false, "embeddedContext": false},
			"sessionCapabilities": map[string]any{
				"close": map[string]any{}, "list": map[string]any{}, "resume": map[string]any{},
			},
		},
		"authMethods": []any{},
	}
	got, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	expected, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(expected) {
		t.Fatalf("initialize = %s\nwant %s", got, expected)
	}
}

// TestBridgeAdvertisesImagePromptsOnlyWhenEveryPrerequisiteHolds is DSH's
// `advertises image prompts only with an exact capable route and attachment
// store`.
func TestBridgeAdvertisesImagePromptsOnlyWhenEveryPrerequisiteHolds(t *testing.T) {
	capable := newACPHarness(t, harnessOptions{imageCapable: true})
	response := capable.client.initialize()
	promptCapabilities := response["agentCapabilities"].(map[string]any)["promptCapabilities"].(map[string]any)
	if promptCapabilities["image"] != true {
		t.Fatalf("image = %v with a capable route", promptCapabilities["image"])
	}

	noStore := newACPHarness(t, harnessOptions{imageCapable: true, noAttachments: true})
	response = noStore.client.initialize()
	promptCapabilities = response["agentCapabilities"].(map[string]any)["promptCapabilities"].(map[string]any)
	if promptCapabilities["image"] != false {
		t.Fatalf("image = %v without an attachment store", promptCapabilities["image"])
	}
}

// TestBridgeNegotiatesAnUnsupportedVersionAndAcceptsAuthentication is DSH's
// `negotiates an unsupported version and accepts the required no-op
// authentication call`.
func TestBridgeNegotiatesAnUnsupportedVersionAndAcceptsAuthentication(t *testing.T) {
	h := newACPHarness(t, harnessOptions{})
	response := h.client.mustRequest(MethodInitialize, map[string]any{
		"protocolVersion": 0, "clientCapabilities": map[string]any{},
	})
	if response["protocolVersion"] != float64(ProtocolVersion) {
		t.Fatalf("protocolVersion = %v", response["protocolVersion"])
	}
	if authenticated := h.client.mustRequest(MethodAuthenticate, map[string]any{"methodId": "unused"}); len(authenticated) != 0 {
		t.Fatalf("authenticate = %v", authenticated)
	}
}

// TestBridgeCreatesASessionAndEmitsOneCommittedAnswer is DSH's `creates a
// session, emits one committed answer, and settles the prompt`.
func TestBridgeCreatesASessionAndEmitsOneCommittedAnswer(t *testing.T) {
	h := newACPHarness(t, harnessOptions{
		script: fixedScript(agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("hello there"))),
	})
	h.client.initialize()
	id := h.client.newSession(h.workspace)
	response, err := h.client.prompt(context.Background(), id, "say hello")
	if err != nil {
		t.Fatalf("prompt: %v", err)
	}
	if response["stopReason"] != StopEndTurn {
		t.Fatalf("stopReason = %v", response["stopReason"])
	}
	updates := h.client.snapshot()
	first := updates[0].Update
	if first["sessionUpdate"] != UpdateAgentMessageChunk || updateContent(first)["text"] != "hello there" {
		t.Fatalf("first update = %+v", first)
	}
	if messageID, ok := first["messageId"].(string); !ok || messageID == "" {
		t.Fatalf("messageId = %v", first["messageId"])
	}
	agent := h.agent(id)
	if agent.Session().Header().Cwd != h.workspace {
		t.Fatalf("header cwd = %q, want %q", agent.Session().Header().Cwd, h.workspace)
	}
	requests := h.adapter.Requests()
	if len(requests) != 1 {
		t.Fatalf("model requests = %d", len(requests))
	}
	if !requestHasText(requests[0], "say hello") {
		t.Fatalf("prompt content = %+v", requests[0].Messages[len(requests[0].Messages)-1].Content)
	}
}

// TestBridgeRecordsTheCanonicalWorkspaceDirectory is DSH's `records the
// canonical workspace directory in the Session header`.
func TestBridgeRecordsTheCanonicalWorkspaceDirectory(t *testing.T) {
	h := newACPHarness(t, harnessOptions{
		script: fixedScript(agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("ok"))),
	})
	scratch := t.TempDir()
	real := filepath.Join(scratch, "real")
	link := filepath.Join(scratch, "link")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	h.client.initialize()
	created := h.client.mustRequest(MethodSessionNew, map[string]any{"cwd": link, "mcpServers": []any{}})
	id, _ := created["sessionId"].(string)
	agent := h.agent(id)
	resolved, err := filepath.EvalSymlinks(real)
	if err != nil {
		t.Fatal(err)
	}
	if agent.Session().Header().Cwd != resolved {
		t.Fatalf("header cwd = %q, want %q", agent.Session().Header().Cwd, resolved)
	}
}

// TestBridgeClosesOneActiveSessionWithoutAffectingItsNeighbor is DSH's `closes
// one active session without affecting its neighbor`.
func TestBridgeClosesOneActiveSessionWithoutAffectingItsNeighbor(t *testing.T) {
	h := newACPHarness(t, harnessOptions{})
	h.client.initialize()
	first := h.client.newSession(h.workspace)
	second := h.client.newSession(h.workspace)

	h.client.mustRequest(MethodSessionClose, map[string]any{"sessionId": first})
	waitFor(t, 5*time.Second, func() bool { return !h.agentLive(first) },
		func() string { return "the closed session stayed live" })
	if !h.agentLive(second) {
		t.Fatal("closing one session disposed its neighbor")
	}
	_, err := h.client.prompt(context.Background(), first, "closed")
	requireRequestError(t, err, "unknown session")
}

// TestBridgeCancelDuringCloseMakesTheSessionResumable is DSH's `cancels a
// running prompt and makes its session resumable before close returns`.
func TestBridgeCancelDuringCloseMakesTheSessionResumable(t *testing.T) {
	h := newACPHarness(t, harnessOptions{script: fixedScript(
		agentlooptestkit.HangEntry(),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("resumed")),
	)})
	h.client.initialize()
	id := h.client.newSession(h.workspace)
	prompted := make(chan map[string]any, 1)
	go func() {
		response, err := h.client.prompt(context.Background(), id, "hang")
		if err == nil {
			prompted <- response
		}
	}()
	h.waitForStatus(id, "running")
	h.waitForRequests(1)

	h.client.mustRequest(MethodSessionClose, map[string]any{"sessionId": id})

	select {
	case response := <-prompted:
		if response["stopReason"] != StopCancelled {
			t.Fatalf("stopReason = %v", response["stopReason"])
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the cancelled prompt never settled")
	}
	listed := h.client.mustRequest(MethodSessionList, map[string]any{})
	sessions, _ := listed["sessions"].([]any)
	if len(sessions) != 1 {
		t.Fatalf("listed = %v", sessions)
	}
	entry, _ := sessions[0].(map[string]any)
	if entry["sessionId"] != id || entry["cwd"] != h.workspace {
		t.Fatalf("listed entry = %v", entry)
	}
	resumed := h.client.mustRequest(MethodSessionResume, map[string]any{
		"sessionId": id, "cwd": h.workspace, "mcpServers": []any{},
	})
	if _, ok := resumed["configOptions"].([]any); !ok {
		t.Fatalf("resume = %v", resumed)
	}
}

// TestBridgeResumesAClosedSessionWithoutReplayingItsHistory is DSH's `resumes a
// closed persisted session without replaying its history`.
func TestBridgeResumesAClosedSessionWithoutReplayingItsHistory(t *testing.T) {
	h := newACPHarness(t, harnessOptions{script: fixedScript(
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("first answer")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("second answer")),
	)})
	h.client.initialize()
	id := h.client.newSession(h.workspace)
	if _, err := h.client.prompt(context.Background(), id, "first prompt"); err != nil {
		t.Fatalf("first prompt: %v", err)
	}
	h.client.mustRequest(MethodSessionClose, map[string]any{"sessionId": id})
	updatesBefore := len(h.client.snapshot())

	h.client.mustRequest(MethodSessionResume, map[string]any{
		"sessionId": id, "cwd": h.workspace, "mcpServers": []any{},
	})
	if got := len(h.client.snapshot()); got != updatesBefore {
		t.Fatalf("resume replayed history: %d updates, want %d", got, updatesBefore)
	}
	if _, err := h.client.prompt(context.Background(), id, "second prompt"); err != nil {
		t.Fatalf("second prompt: %v", err)
	}
	requests := h.adapter.Requests()
	if len(requests) != 2 {
		t.Fatalf("model requests = %d", len(requests))
	}
	found := false
	for _, message := range requests[1].Messages {
		if len(message.Content) == 1 && message.Content[0].Text == "first prompt" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("the resumed request did not carry the earlier prompt")
	}
}

// TestBridgeRejectsActiveOrWrongWorkspaceResume is DSH's `rejects active or
// wrong-workspace resume before composing another Agent`.
func TestBridgeRejectsActiveOrWrongWorkspaceResume(t *testing.T) {
	h := newACPHarness(t, harnessOptions{
		script: fixedScript(agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("persisted"))),
	})
	h.client.initialize()
	id := h.client.newSession(h.workspace)
	_, err := h.client.request(context.Background(), MethodSessionResume, map[string]any{
		"sessionId": id, "cwd": h.workspace, "mcpServers": []any{},
	})
	requireRequestError(t, err, "already active")
	if _, promptErr := h.client.prompt(context.Background(), id, "persist"); promptErr != nil {
		t.Fatalf("prompt: %v", promptErr)
	}
	h.client.mustRequest(MethodSessionClose, map[string]any{"sessionId": id})

	other := t.TempDir()
	_, err = h.client.request(context.Background(), MethodSessionResume, map[string]any{
		"sessionId": id, "cwd": other, "mcpServers": []any{},
	})
	requireRequestError(t, err, "cwd does not match")
	if h.agentLive(id) {
		t.Fatal("a wrong-workspace resume composed an Agent")
	}
}

// TestBridgeRejectsAnUnknownResumeID is DSH's `rejects unknown resume ids`.
func TestBridgeRejectsAnUnknownResumeID(t *testing.T) {
	h := newACPHarness(t, harnessOptions{})
	h.client.initialize()
	_, err := h.client.request(context.Background(), MethodSessionResume, map[string]any{
		"sessionId": "missing", "cwd": h.workspace, "mcpServers": []any{},
	})
	requireRequestError(t, err, "not resumable")
}

// TestBridgeListsClosedSessionsAndPaginatesWithACursor is DSH's `paginates
// resumable sessions with an opaque deterministic cursor`.
func TestBridgeListsClosedSessionsAndPaginatesWithACursor(t *testing.T) {
	h := newACPHarness(t, harnessOptions{
		config: map[string]any{"sessionListPageSize": 1},
		script: fixedScript(
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("first")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("second")),
		),
	})
	h.client.initialize()
	first := h.client.newSession(h.workspace)
	if _, err := h.client.prompt(context.Background(), first, "first"); err != nil {
		t.Fatalf("first prompt: %v", err)
	}
	h.client.mustRequest(MethodSessionClose, map[string]any{"sessionId": first})
	second := h.client.newSession(h.workspace)
	if _, err := h.client.prompt(context.Background(), second, "second"); err != nil {
		t.Fatalf("second prompt: %v", err)
	}
	h.client.mustRequest(MethodSessionClose, map[string]any{"sessionId": second})

	page := h.client.mustRequest(MethodSessionList, map[string]any{})
	sessions, _ := page["sessions"].([]any)
	if len(sessions) != 1 {
		t.Fatalf("first page = %v", page)
	}
	cursor, _ := page["nextCursor"].(string)
	if cursor == "" {
		t.Fatalf("first page has no cursor: %v", page)
	}
	next := h.client.mustRequest(MethodSessionList, map[string]any{"cursor": cursor})
	if entries, _ := next["sessions"].([]any); len(entries) != 1 {
		t.Fatalf("second page = %v", next)
	}
	if _, ok := next["nextCursor"]; ok {
		t.Fatalf("second page still has a cursor: %v", next)
	}
	seen := map[string]bool{}
	for _, page := range []map[string]any{page, next} {
		entries, _ := page["sessions"].([]any)
		for _, entry := range entries {
			record, _ := entry.(map[string]any)
			seen[record["sessionId"].(string)] = true
		}
	}
	if !seen[first] || !seen[second] || len(seen) != 2 {
		t.Fatalf("pages covered %v", seen)
	}
	_, err := h.client.request(context.Background(), MethodSessionList, map[string]any{"cursor": "not-a-cursor"})
	requireRequestError(t, err, "cursor is invalid")
	_, err = h.client.request(context.Background(), MethodSessionList, map[string]any{"cursor": "*"})
	requireRequestError(t, err, "cursor is invalid")
	// A canonical base64url payload with the wrong shape is rejected too.
	_, err = h.client.request(context.Background(), MethodSessionList, map[string]any{"cursor": cursorOf(`[null]`)})
	requireRequestError(t, err, "cursor is invalid")
}

// cursorOf base64url-encodes one literal JSON cursor payload.
func cursorOf(payload string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(payload))
}

// TestBridgeRejectsARequirementOfOneAbsoluteWorkspace is DSH's `requires one
// absolute primary workspace`.
func TestBridgeRejectsARequirementOfOneAbsoluteWorkspace(t *testing.T) {
	h := newACPHarness(t, harnessOptions{})
	h.client.initialize()
	_, err := h.client.request(context.Background(), MethodSessionNew, map[string]any{
		"cwd": "relative", "mcpServers": []any{},
	})
	requireRequestError(t, err, "cwd must be an absolute path")
	_, err = h.client.request(context.Background(), MethodSessionNew, map[string]any{
		"cwd": "", "mcpServers": []any{},
	})
	requireRequestError(t, err, "cwd must be an absolute path")
}

// TestBridgeDiscoversAndSelectsASessionModel is DSH's `discovers and selects a
// session model through standard config options`.
func TestBridgeDiscoversAndSelectsASessionModel(t *testing.T) {
	h := newACPHarness(t, harnessOptions{})
	h.client.initialize()
	created := h.client.mustRequest(MethodSessionNew, map[string]any{"cwd": h.workspace, "mcpServers": []any{}})
	id, _ := created["sessionId"].(string)
	options, _ := created["configOptions"].([]any)
	if len(options) == 0 {
		t.Fatalf("configOptions = %v", created["configOptions"])
	}
	model, _ := options[0].(map[string]any)
	if model["id"] != "model" || model["type"] != "select" || model["currentValue"] != `["mock","mock"]` {
		t.Fatalf("model option = %v", model)
	}
	// The advertised value for the plain route is the JSON-encoded pair.
	plainValue := ""
	optionsList, _ := model["options"].([]any)
	for _, group := range optionsList {
		record, _ := group.(map[string]any)
		choices, _ := record["options"].([]any)
		for _, choice := range choices {
			entry, _ := choice.(map[string]any)
			if entry["name"] == "Mock Plain" {
				plainValue, _ = entry["value"].(string)
			}
		}
	}
	if plainValue == "" {
		t.Fatalf("the plain route was not advertised: %v", model["options"])
	}
	selected := h.client.mustRequest(MethodSessionSetConfg, map[string]any{
		"sessionId": id, "configId": "model", "value": plainValue,
	})
	updated, _ := selected["configOptions"].([]any)
	if len(updated) == 0 {
		t.Fatalf("set config = %v", selected)
	}
	first, _ := updated[0].(map[string]any)
	if first["currentValue"] != `["mock","plain"]` {
		t.Fatalf("currentValue = %v", first["currentValue"])
	}
	// The plain route advertises no reasoning efforts, so the dependent option
	// disappears.
	for _, option := range updated {
		record, _ := option.(map[string]any)
		if record["id"] == "reasoning_effort" {
			t.Fatalf("reasoning option survived a plain selection: %v", record)
		}
	}
	current := h.agent(id).Model().Current()
	if current == nil || current.Model != "plain" {
		t.Fatalf("selection = %+v", current)
	}
}

// TestBridgeRejectsAnUnknownConfigChoice is DSH's `rejects unknown config
// choices without changing the selected route`.
func TestBridgeRejectsAnUnknownConfigChoice(t *testing.T) {
	h := newACPHarness(t, harnessOptions{})
	h.client.initialize()
	id := h.client.newSession(h.workspace)
	_, err := h.client.request(context.Background(), MethodSessionSetConfg, map[string]any{
		"sessionId": id, "configId": "model", "value": "mock/unknown",
	})
	requireRequestError(t, err, "unknown model option")
	current := h.agent(id).Model().Current()
	if current == nil || current.Model != "mock" {
		t.Fatalf("selection changed to %+v", current)
	}
}

// TestBridgeRejectsEmptyAndUnadvertisedImagePrompts is DSH's `rejects empty and
// unadvertised image prompts before a turn starts`.
func TestBridgeRejectsEmptyAndUnadvertisedImagePrompts(t *testing.T) {
	h := newACPHarness(t, harnessOptions{script: fixedScript(
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("must not run")),
	)})
	h.client.initialize()
	id := h.client.newSession(h.workspace)

	_, err := h.client.promptBlocks(context.Background(), id, []any{})
	requireRequestError(t, err, "empty prompt")
	_, err = h.client.promptBlocks(context.Background(), id, []any{
		map[string]any{"type": "image", "data": "AQ==", "mimeType": "image/png"},
	})
	requireRequestError(t, err, "inline image prompts were not advertised")
	if requests := h.adapter.Requests(); len(requests) != 0 {
		t.Fatalf("a rejected prompt reached the model: %d", len(requests))
	}
	// The prompt slot was released.
	h.adapter.AppendScript(agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("ok")))
	response, promptErr := h.client.prompt(context.Background(), id, "text")
	if promptErr != nil {
		t.Fatalf("prompt: %v", promptErr)
	}
	if response["stopReason"] != StopEndTurn {
		t.Fatalf("stopReason = %v", response["stopReason"])
	}
}

// TestBridgeRendersBaselineResourceLinksAsText is DSH's `renders baseline
// resource links as textual references in the user message`.
func TestBridgeRendersBaselineResourceLinksAsText(t *testing.T) {
	h := newACPHarness(t, harnessOptions{
		script: fixedScript(agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("ok"))),
	})
	h.client.initialize()
	id := h.client.newSession(h.workspace)
	if _, err := h.client.promptBlocks(context.Background(), id, []any{
		map[string]any{"type": "text", "text": "look at "},
		map[string]any{"type": "resource_link", "name": "a.txt", "uri": "file:///a.txt"},
		map[string]any{"type": "text", "text": "now"},
	}); err != nil {
		t.Fatalf("prompt: %v", err)
	}
	requests := h.adapter.Requests()
	if len(requests) != 1 {
		t.Fatalf("model requests = %d", len(requests))
	}
	want := "look at \n[resource_link name=\"a.txt\" uri=\"file:///a.txt\"]\nnow"
	if !requestHasText(requests[0], want) {
		t.Fatalf("the prompt text %q never reached the model", want)
	}
}

// requestHasText reports whether any message of the request carries text.
func requestHasText(request *llm.GenerateOptions, text string) bool {
	for _, message := range request.Messages {
		for _, block := range message.Content {
			if block.Type == llm.BlockText && block.Text == text {
				return true
			}
		}
	}
	return false
}

var _ = session.SessionID("")
