// Port of DSH packages/experimental/browser-use-stagehand-native/tests/native.spec.ts
// and the browser-facing assertions of tests/worker.spec.ts: the native
// runtime's tab bookkeeping, screenshots, and the natural-language operations.

package browserusestagehandnative

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// openFixtureNative opens one runtime against the fake browser.
func openFixtureNative(t *testing.T, fake *fakeCDP, adapter *scriptedAdapter) *nativeRuntime {
	t.Helper()
	ctx := mountLLM(t, "stagehand", adapter)
	runtime, err := OpenNativeBrowser(context.Background(), fixtureNativeConfig(fake.Endpoint()), newLLMLookup(ctx))
	if err != nil {
		t.Fatal(err)
	}
	native, ok := runtime.(*nativeRuntime)
	if !ok {
		t.Fatalf("runtime = %T", runtime)
	}
	t.Cleanup(func() { _ = native.Close(context.Background()) })
	return native
}

// TestNavigateReportsTheTabFacts covers DSH's navigate result.
func TestNavigateReportsTheTabFacts(t *testing.T) {
	fake := newFakeCDP(t)
	native := openFixtureNative(t, fake, &scriptedAdapter{})
	value, err := native.Execute(context.Background(), MethodNavigate, mustArguments(t, map[string]any{"url": "https://fixture.example"}))
	if err != nil {
		t.Fatal(err)
	}
	decoded := decodeTextResult(t, value)
	if decoded["pageId"] != "tab-1" || decoded["url"] != "https://fixture.example" || decoded["title"] != "Fixture page" {
		t.Fatalf("navigate = %v", decoded)
	}
	if len(fake.urls()) != 1 || fake.urls()[0] != "https://fixture.example" {
		t.Fatalf("urls = %v", fake.urls())
	}
}

// TestTabsManageTheSessionTabs covers DSH's exact tab list text.
func TestTabsManageTheSessionTabs(t *testing.T) {
	fake := newFakeCDP(t)
	native := openFixtureNative(t, fake, &scriptedAdapter{})
	call := func(args map[string]any) string {
		t.Helper()
		value, err := native.Execute(context.Background(), MethodTabs, mustArguments(t, args))
		if err != nil {
			t.Fatal(err)
		}
		return resultText(t, value)
	}
	call(map[string]any{"action": "new", "url": "https://new.example"})
	call(map[string]any{"action": "select", "pageId": "tab-1"})
	call(map[string]any{"action": "close", "pageId": "tab-2"})
	listed := call(map[string]any{"action": "list"})
	want := `{"tabs":[{"pageId":"tab-1","url":"about:blank","title":"Fixture page","active":true}]}`
	if listed != want {
		t.Fatalf("tabs = %s", listed)
	}
}

// TestUnavailableTabsAreTabNotFound covers DSH's selectPage failure.
func TestUnavailableTabsAreTabNotFound(t *testing.T) {
	fake := newFakeCDP(t)
	native := openFixtureNative(t, fake, &scriptedAdapter{})
	_, err := native.Execute(context.Background(), MethodNavigate, mustArguments(t, map[string]any{
		"url": "https://fixture.example", "pageId": "missing",
	}))
	var stagehand *StagehandError
	if !errors.As(err, &stagehand) || stagehand.Code != CodeTabNotFound {
		t.Fatalf("error = %v", err)
	}
	if !strings.Contains(stagehand.Message, "tab is unavailable") {
		t.Fatalf("message = %q", stagehand.Message)
	}
}

// TestScreenshotReturnsTextAndImageContent covers DSH's screenshot result.
func TestScreenshotReturnsTextAndImageContent(t *testing.T) {
	fake := newFakeCDP(t)
	native := openFixtureNative(t, fake, &scriptedAdapter{})
	value, err := native.Execute(context.Background(), MethodScreenshot, mustArguments(t, map[string]any{"fullPage": true}))
	if err != nil {
		t.Fatal(err)
	}
	result := value.(map[string]any)
	content := result["content"].([]any)
	if len(content) != 2 {
		t.Fatalf("content = %v", content)
	}
	text := content[0].(map[string]any)
	if text["type"] != "text" || text["text"] != "Screenshot of tab tab-1." {
		t.Fatalf("text = %v", text)
	}
	image := content[1].(map[string]any)
	if image["type"] != "image" || image["mimeType"] != "image/png" || image["data"] != fixturePNGBase64 {
		t.Fatalf("image = %v", image)
	}
	if fake.screenshots != 1 {
		t.Fatalf("screenshots = %d", fake.screenshots)
	}
}

// TestInvalidArgumentsFailBeforeThePageIsTouched covers the worker's own
// argument validation (the provider validates earlier).
func TestInvalidArgumentsFailBeforeThePageIsTouched(t *testing.T) {
	fake := newFakeCDP(t)
	native := openFixtureNative(t, fake, &scriptedAdapter{})
	_, err := native.Execute(context.Background(), MethodNavigate, mustArguments(t, map[string]any{"url": "invalid"}))
	var stagehand *StagehandError
	if !errors.As(err, &stagehand) || stagehand.Code != CodeOperationFailed {
		t.Fatalf("error = %v", err)
	}
	if !strings.Contains(stagehand.Message, "arguments.url: Invalid URL") {
		t.Fatalf("message = %q", stagehand.Message)
	}
	if len(fake.navigations) != 0 {
		t.Fatalf("navigations = %v", fake.navigations)
	}
}

// TestUnknownOperationsAreOperationFailures covers DSH's method narrowing.
func TestUnknownOperationsAreOperationFailures(t *testing.T) {
	fake := newFakeCDP(t)
	native := openFixtureNative(t, fake, &scriptedAdapter{})
	_, err := native.Execute(context.Background(), BrowserMethod("unavailable"), nil)
	var stagehand *StagehandError
	if !errors.As(err, &stagehand) || stagehand.Code != CodeOperationFailed {
		t.Fatalf("error = %v", err)
	}
}

// TestActDrivesThePageThroughItsOwnModel covers DSH's act: the configured model
// plans, the page receives the click, and the outcome is reported.
func TestActDrivesThePageThroughItsOwnModel(t *testing.T) {
	fake := newFakeCDP(t)
	adapter := &scriptedAdapter{script: [][]llm.StreamChunk{
		toolTurn("click-1", actionToolClick, `{"uid":"1_3"}`),
		toolTurn("done-1", actionToolDone, `{"success":true,"message":"Clicked the fixture button"}`),
	}}
	native := openFixtureNative(t, fake, adapter)
	value, err := native.Execute(context.Background(), MethodAct, mustArguments(t, map[string]any{"instruction": "Click the fixture button"}))
	if err != nil {
		t.Fatal(err)
	}
	decoded := decodeTextResult(t, value)
	data, _ := decoded["data"].(map[string]any)
	if data["success"] != true || data["message"] != "Clicked the fixture button" {
		t.Fatalf("act = %v", decoded)
	}
	if len(fake.clicks) == 0 {
		t.Fatal("the model's click never reached the page")
	}
	requests := adapter.Requests()
	if len(requests) != 2 {
		t.Fatalf("model requests = %d", len(requests))
	}
	first := resultJSON(t, requests[0])
	if !strings.Contains(first, "Click the fixture button") || !strings.Contains(first, "uid=1_3") {
		t.Fatalf("first request = %s", first)
	}
	if requests[0].Provider != "stagehand" || requests[0].Model != "fixture" {
		t.Fatalf("route = %s/%s", requests[0].Provider, requests[0].Model)
	}
	if !offeredTool(requests[0], actionToolClick) || !offeredTool(requests[0], actionToolDone) {
		t.Fatalf("tools = %v", requests[0].Tools)
	}
}

// TestActReportsAnUnsuccessfulActionAsActFailed covers DSH's
// STAGEHAND_ACT_FAILED.
func TestActReportsAnUnsuccessfulActionAsActFailed(t *testing.T) {
	fake := newFakeCDP(t)
	adapter := &scriptedAdapter{script: [][]llm.StreamChunk{
		toolTurn("done-1", actionToolDone, `{"success":false,"message":"Fixture button unavailable"}`),
	}}
	native := openFixtureNative(t, fake, adapter)
	_, err := native.Execute(context.Background(), MethodAct, mustArguments(t, map[string]any{"instruction": "Click the missing button"}))
	var stagehand *StagehandError
	if !errors.As(err, &stagehand) || stagehand.Code != CodeActFailed {
		t.Fatalf("error = %v", err)
	}
	if stagehand.Message != "Fixture button unavailable" {
		t.Fatalf("message = %q", stagehand.Message)
	}
}

// TestExtractValidatesTheReplyAgainstTheCallerSchema covers DSH's extract with
// a caller-selected schema.
func TestExtractValidatesTheReplyAgainstTheCallerSchema(t *testing.T) {
	fake := newFakeCDP(t)
	adapter := &scriptedAdapter{script: [][]llm.StreamChunk{
		textTurn("{\"heading\":\"Fixture heading\"}"),
	}}
	native := openFixtureNative(t, fake, adapter)
	value, err := native.Execute(context.Background(), MethodExtract, mustArguments(t, map[string]any{
		"instruction": "Extract the heading",
		"schema": map[string]any{
			"type":       "object",
			"properties": map[string]any{"heading": map[string]any{"type": "string"}},
			"required":   []any{"heading"},
		},
	}))
	if err != nil {
		t.Fatal(err)
	}
	decoded := decodeTextResult(t, value)
	data, _ := decoded["data"].(map[string]any)
	if data["heading"] != "Fixture heading" {
		t.Fatalf("extract = %v", decoded)
	}
	if !strings.Contains(resultJSON(t, adapter.Requests()[0]), "Extract the heading") {
		t.Fatal("the instruction did not reach the model")
	}
}

// TestExtractRetriesAnUnusableReply covers the extraction retry budget.
func TestExtractRetriesAnUnusableReply(t *testing.T) {
	fake := newFakeCDP(t)
	adapter := &scriptedAdapter{script: [][]llm.StreamChunk{
		textTurn("I cannot read the page"),
		textTurn("```json\n{\"extraction\":\"Fixture heading\"}\n```"),
	}}
	native := openFixtureNative(t, fake, adapter)
	value, err := native.Execute(context.Background(), MethodExtract, mustArguments(t, map[string]any{"instruction": "Read the heading"}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(resultText(t, value), "Fixture heading") {
		t.Fatalf("extract = %s", resultText(t, value))
	}
	if len(adapter.Requests()) != 2 {
		t.Fatalf("model requests = %d", len(adapter.Requests()))
	}
}

// TestObserveListsCandidateActions covers DSH's observe result.
func TestObserveListsCandidateActions(t *testing.T) {
	fake := newFakeCDP(t)
	adapter := &scriptedAdapter{script: [][]llm.StreamChunk{
		textTurn(`{"actions":[{"description":"Click the fixture button","method":"click","arguments":{"uid":"1_3"}}]}`),
	}}
	native := openFixtureNative(t, fake, adapter)
	value, err := native.Execute(context.Background(), MethodObserve, mustArguments(t, map[string]any{"instruction": "Find the fixture button"}))
	if err != nil {
		t.Fatal(err)
	}
	decoded := decodeTextResult(t, value)
	actions, _ := decoded["data"].([]any)
	if len(actions) != 1 {
		t.Fatalf("observe = %v", decoded)
	}
	action, _ := actions[0].(map[string]any)
	if action["method"] != "click" {
		t.Fatalf("action = %v", action)
	}
}

// blockingAdapter holds its request open until release, or until the request's
// own cancellation (which is the operation deadline; a caller's cancellation
// never reaches inference, exactly as in DSH).
type blockingAdapter struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

// Stream implements llm.LlmAdapter.
func (a *blockingAdapter) Stream(options *llm.GenerateOptions) llm.ChunkStream {
	a.once.Do(func() { close(a.entered) })
	return func(yield func(llm.StreamChunk, error) bool) {
		signal := options.Signal
		if signal == nil {
			signal = context.Background()
		}
		select {
		case <-a.release:
			yield(llm.StreamChunk{}, errors.New("the fixture released the request"))
		case <-signal.Done():
			yield(llm.StreamChunk{}, context.Cause(signal))
		}
	}
}

// ResolveModel implements llm.ModelResolverAdapter.
func (*blockingAdapter) ResolveModel(_ context.Context, provider, model string) (llm.LlmResolvedModelInfo, error) {
	return llm.LlmResolvedModelInfo{LlmModelInfo: llm.LlmModelInfo{Provider: provider, ID: model, Name: model}}, nil
}

// TestTheOperationDeadlineCancelsInference covers the configured per-operation
// deadline.
func TestTheOperationDeadlineCancelsInference(t *testing.T) {
	fake := newFakeCDP(t)
	adapter := &blockingAdapter{entered: make(chan struct{})}
	ctx := mountLLM(t, "blocking", adapter)
	runtime, err := OpenNativeBrowser(context.Background(), NativeBrowserConfig{
		Model:              StagehandModelConfig{ModelName: "blocking/fixture", APIKey: "k"},
		Mode:               ModeAttach,
		CDPEndpoint:        fake.Endpoint(),
		OperationTimeoutMs: 30,
	}, newLLMLookup(ctx))
	if err != nil {
		t.Fatal(err)
	}
	native := runtime.(*nativeRuntime)
	t.Cleanup(func() { _ = native.Close(context.Background()) })
	_, err = native.Execute(context.Background(), MethodExtract, mustArguments(t, map[string]any{"instruction": "Read the heading"}))
	if err == nil {
		t.Fatal("the operation outlived its deadline")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v", err)
	}
	select {
	case <-adapter.entered:
	default:
		t.Fatal("the model was never called")
	}
}

// resultJSON renders one generate request for substring assertions.
func resultJSON(t *testing.T, options *llm.GenerateOptions) string {
	t.Helper()
	encoded, err := json.Marshal(options)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

// offeredTool reports whether one request offered a tool.
func offeredTool(options *llm.GenerateOptions, name string) bool {
	for _, tool := range options.Tools {
		if tool.Name == name {
			return true
		}
	}
	return false
}
