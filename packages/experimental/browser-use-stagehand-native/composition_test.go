// Port of DSH
// packages/experimental/browser-use-stagehand-native/tests/loader-composition.spec.ts:
// a real AgentLoop and a scripted model exercise the separately configured
// browser model, the natural-language tools, and a durable screenshot. The
// browser is the fake CDP stand-in; the page layer is `internal/browsermcp`.

package browserusestagehandnative

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	attachment "github.com/zeokeel/zeokeel/packages/attachment/attachment"
	attachmentlocal "github.com/zeokeel/zeokeel/packages/attachment/attachment-local"
	browseruse "github.com/zeokeel/zeokeel/packages/browser-use/browser-use"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// TestTheAgentSeesTheGuidanceAndThePageResultsLogAScreenshot is the DSH
// composition journey: the first request carries the provider guidance and the
// tool schemas, the Agent's tools drive the page through the separately
// configured model, and the screenshot reaches the next request as a durable
// attachment rather than raw base64.
func TestTheAgentSeesTheGuidanceAndThePageResultsLogAScreenshot(t *testing.T) {
	fake := newFakeCDP(t)
	launcher := (&fakeLauncher{endpoints: []string{fake.Endpoint()}}).install(t)

	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Plugin(attachmentlocal.Plugin{}, map[string]any{"dshHome": t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Plugin(browseruse.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Plugin(&Plugin{}, resolvedConfig()); err != nil {
		t.Fatalf("provider: %v", err)
	}
	llmRuntime, ok := cordis.Get(ctx, llm.Key)
	if !ok {
		t.Fatal("the llm service is unavailable")
	}
	// The Session model plans the browser tools; the browser model serves
	// act/observe/extract. They are independent routes, as in DSH.
	agentModel := &scriptedAdapter{script: [][]llm.StreamChunk{
		toolTurn("act-1", "stagehand_act", `{"instruction":"Click the fixture button"}`),
		toolTurn("observe-1", "stagehand_observe", `{"instruction":"Find the fixture button"}`),
		toolTurn("screenshot-1", "stagehand_screenshot", `{}`),
		textTurn("Observed the fixture heading."),
	}}
	browserModel := &scriptedAdapter{script: [][]llm.StreamChunk{
		toolTurn("click-1", actionToolClick, `{"uid":"1_3"}`),
		toolTurn("done-1", actionToolDone, `{"success":true,"message":"Clicked the fixture button"}`),
		textTurn(`{"actions":[{"description":"Click the fixture button","method":"click","arguments":{"uid":"1_3"}}]}`),
	}}
	if _, err := llmRuntime.RegisterAdapter(ctx, []string{"fixture"}, agentModel); err != nil {
		t.Fatal(err)
	}
	if _, err := llmRuntime.RegisterAdapter(ctx, []string{"stagehand"}, browserModel); err != nil {
		t.Fatal(err)
	}
	harness, err := agentlooptestkit.MountHarness(ctx)
	if err != nil {
		t.Fatal(err)
	}
	agent, err := harness.Create(session.SessionID("stagehand-loader"), &coreagent.AgentOptions{Provider: "fixture", Model: "vision"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{
		llm.TextBlock("Click the fixture button and take a screenshot."),
	}, llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		t.Fatal(err)
	}
	idle, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := agent.WhenIdle(idle); err != nil {
		t.Fatalf("agent did not settle: %v", err)
	}

	requests := agentModel.Requests()
	if len(requests) != 4 {
		t.Fatalf("agent model requests = %d", len(requests))
	}
	first := requests[0]
	offered := map[string]bool{}
	for _, schema := range first.Tools {
		offered[schema.Name] = true
	}
	for _, name := range ToolNames() {
		if !offered[name] {
			t.Fatalf("%s is missing from the first request: %v", name, first.Tools)
		}
	}
	if !strings.Contains(resultJSON(t, first), "Stagehand browser tools control a browser owned by this Session") {
		t.Fatal("the provider guidance did not reach the first request")
	}
	// act and observe each called the separately configured browser model.
	browserRequests := browserModel.Requests()
	if len(browserRequests) != 3 {
		t.Fatalf("browser model requests = %d", len(browserRequests))
	}
	for _, request := range browserRequests {
		if request.Provider != "stagehand" || request.Model != "fixture" {
			t.Fatalf("browser route = %s/%s", request.Provider, request.Model)
		}
	}
	if !fake.saw("Accessibility.getFullAXTree") {
		t.Fatal("the browser model never received a page snapshot")
	}
	if len(fake.clicks) == 0 {
		t.Fatal("the action never reached the page")
	}

	// The screenshot is admitted as a durable attachment on the last request.
	messages := agent.Session().Events()
	var image *llm.ImageAttachmentRef
	for _, event := range messages {
		if event.Type != session.EventToolResult {
			continue
		}
		encoded := string(mustJSONFor(t, event.Data))
		if strings.Contains(encoded, fixturePNGBase64) {
			t.Fatal("raw base64 leaked into the durable tool result")
		}
	}
	for _, message := range mustDerivedMessages(t, agent) {
		for _, block := range message.Content {
			if block.Type == llm.BlockImage {
				image = block.Image
			}
		}
	}
	if image == nil {
		t.Fatal("the screenshot did not reach the model-facing messages")
	}
	if image.MediaType != "image/png" || image.Width != 1 || image.Height != 1 {
		t.Fatalf("image ref = %+v", image)
	}
	last := resultJSON(t, requests[len(requests)-1])
	if !strings.Contains(last, string(mustJSONFor(t, image))) {
		t.Fatal("the last request does not carry the durable image reference")
	}
	if strings.Contains(last, fixturePNGBase64) {
		t.Fatal("raw base64 leaked into the next model request")
	}
	store, ok := cordis.Get(ctx, attachment.Key)
	if !ok {
		t.Fatal("the attachment service is unavailable")
	}
	stored, err := store.ReadImage(context.Background(), *image)
	if err != nil {
		t.Fatal(err)
	}
	if base64.StdEncoding.EncodeToString(stored.Data) != fixturePNGBase64 {
		t.Fatal("the durable attachment does not hold the captured screenshot")
	}
	if launches := launcher.launchOptions(); len(launches) != 1 {
		t.Fatalf("launches = %d", len(launches))
	}
}

// TestTheBrowserGuidanceIsOneFixedPromptSection covers DSH's prompt section
// registration.
func TestTheBrowserGuidanceIsOneFixedPromptSection(t *testing.T) {
	fixture := setupProvider(t, providerOptions{attach: true})
	if result := fixture.execute("tabs", map[string]any{"action": "list"}); result.IsError {
		t.Fatalf("tabs: %v", result.Content)
	}
	agentModel := &scriptedAdapter{script: [][]llm.StreamChunk{textTurn("done")}}
	llmRuntime, ok := cordis.Get(fixture.ctx, llm.Key)
	if !ok {
		t.Fatal("the llm service is unavailable")
	}
	if _, err := llmRuntime.RegisterAdapter(fixture.ctx, []string{"fixture"}, agentModel); err != nil {
		t.Fatal(err)
	}
	if err := fixture.agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{
		llm.TextBlock("List the browser tabs."),
	}, llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		t.Fatal(err)
	}
	idle, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := fixture.agent.WhenIdle(idle); err != nil {
		t.Fatalf("agent did not settle: %v", err)
	}
	requests := agentModel.Requests()
	if len(requests) != 1 {
		t.Fatalf("model requests = %d", len(requests))
	}
	encoded := resultJSON(t, requests[0])
	if !strings.Contains(encoded, "browser-use:stagehand-native") && !strings.Contains(encoded, Guidance) {
		t.Fatalf("the guidance is missing from the request: %s", encoded)
	}
}

// mustDerivedMessages derives the Session's model-facing messages.
func mustDerivedMessages(t *testing.T, agent coreagent.Agent) []llm.Message {
	t.Helper()
	messages, err := agent.Session().DeriveMessages()
	if err != nil {
		t.Fatal(err)
	}
	return messages
}

// mustJSONFor encodes one value for substring assertions.
func mustJSONFor(t *testing.T, value any) []byte {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}
