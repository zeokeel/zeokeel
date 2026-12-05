// Port of DSH packages/experimental/browser-use-stagehand-native/tests/native.e2e.ts:
// the opt-in installed-browser smoke. It launches a real Chromium, drives a
// controlled local page, and admits a real screenshot. The native model half of
// DSH's e2e is the scripted browser model here, because this port's inference
// runs through the locally configured llm provider (PARITY.md `## 偏差`).

package browserusestagehandnative

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	attachmentlocal "github.com/zeokeel/zeokeel/packages/attachment/attachment-local"
	browseruse "github.com/zeokeel/zeokeel/packages/browser-use/browser-use"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
	tooltestkit "github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
)

// TestRealChromiumJourney launches an installed Chromium, navigates a local
// page, lists tabs, captures a screenshot, and drives one action through the
// scripted browser model. Set ZEOKEEL_CHROMIUM to an installed Chromium or
// Chrome to run it.
func TestRealChromiumJourney(t *testing.T) {
	executable := os.Getenv("ZEOKEEL_CHROMIUM")
	if executable == "" {
		t.Skip("set ZEOKEEL_CHROMIUM to an installed Chromium to run the real browser journey")
	}
	if _, err := os.Stat(executable); err != nil {
		t.Skipf("ZEOKEEL_CHROMIUM=%s is not executable: %v", executable, err)
	}
	page := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {}))
	page.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "text/html")
		_, _ = w.Write([]byte(`<!doctype html><title>Stagehand fixture</title><h1>Stagehand local smoke</h1><button>Click fixture</button>`))
	})
	defer page.Close()

	ctx := cordis.Root()
	defer func() { _ = ctx.DisposeAll() }()
	if err := agentlooptestkit.MountDependencies(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Plugin(attachmentlocal.Plugin{}, map[string]any{"dshHome": t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Plugin(browseruse.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	config := map[string]any{
		"model":              map[string]any{"modelName": "stagehand/fixture", "apiKey": "offline-browser-smoke"},
		"mode":               ModeLaunch,
		"executablePath":     executable,
		"headless":           true,
		"operationTimeoutMs": 30000,
		"shutdownGraceMs":    5000,
	}
	if _, err := ctx.Plugin(&Plugin{}, config); err != nil {
		t.Fatalf("provider: %v", err)
	}
	llmRuntime, ok := cordis.Get(ctx, llm.Key)
	if !ok {
		t.Fatal("the llm service is unavailable")
	}
	browserModel := &scriptedAdapter{script: [][]llm.StreamChunk{
		toolTurn("click-1", actionToolSnapshot, `{}`),
		toolTurn("done-1", actionToolDone, `{"success":true,"message":"Inspected the page"}`),
	}}
	if _, err := llmRuntime.RegisterAdapter(ctx, []string{"stagehand"}, browserModel); err != nil {
		t.Fatal(err)
	}
	harness, err := agentlooptestkit.MountHarness(ctx)
	if err != nil {
		t.Fatal(err)
	}
	agent, err := harness.Create(session.SessionID("stagehand-live"), &coreagent.AgentOptions{Provider: "stagehand", Model: "fixture"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	call := func(method string, arguments any) tools.ToolExecutionResult {
		t.Helper()
		result, callErr := tooltestkit.ExecuteToolFixture(ctx, tools.ToolExecutionInput{
			CallID:    llm.ToolCallID("live-" + method),
			Name:      "stagehand_" + method,
			Arguments: mustArguments(t, arguments),
			Agent:     agent,
			Signal:    context.Background(),
		})
		if callErr != nil {
			t.Fatal(callErr)
		}
		if result.IsError {
			t.Fatalf("%s: %v", method, result.Content)
		}
		return result
	}
	navigation := call("navigate", map[string]any{"url": page.URL})
	if !strings.Contains(resultTextOf(t, navigation), "Stagehand fixture") {
		t.Fatalf("navigate = %s", resultTextOf(t, navigation))
	}
	listed := call("tabs", map[string]any{"action": "list"})
	if !strings.Contains(resultTextOf(t, listed), page.URL) {
		t.Fatalf("tabs = %s", resultTextOf(t, listed))
	}
	screenshot := call("screenshot", map[string]any{})
	if !strings.Contains(resultTextOf(t, screenshot), "Screenshot of tab tab-1.") {
		t.Fatalf("screenshot = %s", resultTextOf(t, screenshot))
	}
	screenshotJSON, err := json.Marshal(screenshot.Content)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(screenshotJSON), `"type":"image"`) {
		t.Fatal("the real screenshot was not reported as an image block")
	}
	action := call("act", map[string]any{"instruction": "Inspect the fixture heading"})
	if !strings.Contains(resultTextOf(t, action), "Inspected the page") {
		t.Fatalf("act = %s", resultTextOf(t, action))
	}
	// Disposing the root stops the owned browser.
	disposed := make(chan error, 1)
	go func() { disposed <- ctx.DisposeAll() }()
	select {
	case err := <-disposed:
		if err != nil {
			t.Fatalf("dispose: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the provider did not finish disposing")
	}
}
