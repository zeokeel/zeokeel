// Port of DSH packages/sdk/client/tests/run.spec.ts: unified input receipt and
// observation over an independently running protocol peer.
//
// Every case drives the real client against the query fixture
// (query_fixture_test.go), which is this test binary re-executed in "query"
// mode and speaks the real SDK protocol on stdio.

package sdkclient

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sdk/protocol"
)

// queryRuntimeOptions builds the runtime specification pointing at this test
// binary in query-fixture mode with the test's script environment.
func queryRuntimeOptions(t *testing.T, environment map[string]string, requestTimeoutMs int) RuntimeProcessOptions {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if requestTimeoutMs == 0 {
		requestTimeoutMs = 5_000
	}
	return RuntimeProcessOptions{
		Command: executable,
		Environment: func() []string {
			out := make([]string, 0, len(os.Environ())+len(environment)+2)
			for _, entry := range os.Environ() {
				if strings.HasPrefix(entry, queryResultEnv+"=") || strings.HasPrefix(entry, queryLifecycleEnv+"=") ||
					strings.HasPrefix(entry, queryCompletionEnv+"=") || strings.HasPrefix(entry, queryErrorTextEnv+"=") ||
					strings.HasPrefix(entry, queryHoldCommandEnv+"=") || strings.HasPrefix(entry, queryDisconnectEnv+"=") {
					continue
				}
				out = append(out, entry)
			}
			out = append(out, fakeRuntimeEnv+"=1", fakeModeEnv+"=query")
			for key, value := range environment {
				out = append(out, key+"="+value)
			}
			return out
		},
		Description:         "query protocol fixture",
		InitializeTimeoutMs: 5_000,
		RequestTimeoutMs:    requestTimeoutMs,
		ShutdownTimeoutMs:   1_000,
		DisposeEOFGraceMs:   2_000,
		DisposeGraceMs:      2_000,
	}
}

// newQueryHarness builds the high-level API over the query fixture.
func newQueryHarness(t *testing.T, environment map[string]string, requestTimeoutMs int) *Harness {
	t.Helper()
	harness, err := NewHarnessWithRuntime(queryRuntimeOptions(t, environment, requestTimeoutMs),
		HarnessOptions{Provider: "fake", Model: "fake"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = harness.Close() })
	return harness
}

// fixtureState reads the fixture's recorded state over the wire.
func fixtureState(t *testing.T, harness *Harness, timeoutMs *int) map[string]any {
	t.Helper()
	raw, err := harness.Client().Request(context.Background(), "test/state", nil, timeoutMs)
	if err != nil {
		t.Fatalf("test/state: %v", err)
	}
	var state map[string]any
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatalf("test/state decode: %v", err)
	}
	return state
}

// releaseFixture settles every held prompt and command.
func releaseFixture(t *testing.T, harness *Harness) {
	t.Helper()
	if _, err := harness.Client().Request(context.Background(), "test/release", nil, nil); err != nil {
		t.Fatalf("test/release: %v", err)
	}
}

// assertStateField compares one decoded fixture field with expected JSON.
func assertStateField(t *testing.T, state map[string]any, field, wantJSON string) {
	t.Helper()
	var want any
	if err := json.Unmarshal([]byte(wantJSON), &want); err != nil {
		t.Fatalf("expected %s: %v", field, err)
	}
	if !reflect.DeepEqual(state[field], want) {
		t.Fatalf("%s = %#v, want %#v", field, state[field], want)
	}
}

// eventTypes lists the session.event types a run observed.
func eventTypes(t *testing.T, notifications []Notification) []string {
	t.Helper()
	types := []string{}
	for _, notification := range notifications {
		if notification.Method != protocol.NotificationSessionEvent {
			continue
		}
		var params struct {
			Event struct {
				Type string `json:"type"`
			} `json:"event"`
		}
		if err := json.Unmarshal(notification.Params, &params); err != nil {
			t.Fatalf("decode event: %v", err)
		}
		types = append(types, params.Event.Type)
	}
	return types
}

// images are the two encoded blocks the run spec forwards (name present and
// absent).
func testImages(name *string) []protocol.SdkPromptContentBlock {
	return []protocol.SdkPromptContentBlock{
		protocol.NewPromptContentBlockImage(protocol.SdkEncodedImageBlock{
			Type: "image", Data: "aW1hZ2U=", MimeType: "image/png", Name: name,
		}),
		protocol.NewPromptContentBlockImage(protocol.SdkEncodedImageBlock{
			Type: "image", Data: "c2Vjb25k", MimeType: "image/jpeg",
		}),
	}
}

// TestRunExposesRunWhileKeepingRoutingInternal is the Go half of the spec's
// surface assertion: the high-level run API is exported and the routing helper
// is not a public method.
func TestRunExposesRunWhileKeepingRoutingInternal(t *testing.T) {
	harnessType := reflect.TypeOf((*Harness)(nil))
	if _, ok := harnessType.MethodByName("Run"); !ok {
		t.Fatal("Harness.Run is not exported")
	}
	if _, ok := reflect.TypeOf((*Client)(nil)).MethodByName("Query"); ok {
		t.Fatal("Client exposes a public query method")
	}
	if _, ok := harnessType.MethodByName("QueryInput"); ok {
		t.Fatal("Harness exposes the routing helper")
	}
}

// TestRunReturnsGeneratedSessionIdentities covers the spec's identity case: a
// fresh run mints an id, a named run reuses it.
func TestRunReturnsGeneratedSessionIdentities(t *testing.T) {
	harness := newQueryHarness(t, nil, 0)
	first, err := harness.Run("/compact", nil)
	if err != nil {
		t.Fatalf("first run: %v", err)
	}
	second, err := harness.Run("/compact", nil)
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	if first.SessionID == "" || second.SessionID == "" {
		t.Fatalf("session ids = %q, %q", first.SessionID, second.SessionID)
	}
	if first.SessionID == second.SessionID {
		t.Fatalf("both runs reused %q", first.SessionID)
	}
	continued, err := harness.Run("continue", &RunOptions{SessionID: first.SessionID})
	if err != nil {
		t.Fatalf("continued run: %v", err)
	}
	if continued.SessionID != first.SessionID || continued.FinalResponse != "reply:continue" {
		t.Fatalf("continued = %+v", continued)
	}
	state := fixtureState(t, harness, nil)
	assertStateField(t, state, "queries", `[
		{"sessionId":"`+first.SessionID+`","contentBlocks":[{"type":"text","text":"/compact"}]},
		{"sessionId":"`+second.SessionID+`","contentBlocks":[{"type":"text","text":"/compact"}]},
		{"sessionId":"`+first.SessionID+`","contentBlocks":[{"type":"text","text":"continue"}]}
	]`)
}

// TestRunNativeCommandThroughBothEntries runs `/compact` through the Session and
// Harness entries without waiting for idle.
func TestRunNativeCommandThroughBothEntries(t *testing.T) {
	for _, entry := range []string{"session", "harness"} {
		t.Run(entry, func(t *testing.T) {
			harness := newQueryHarness(t, nil, 0)
			var observed []Notification
			observer := func(notification Notification) { observed = append(observed, notification) }
			var result *RunResult
			var err error
			if entry == "session" {
				result, err = harness.Session("main").Run("/compact", &RunOptions{OnNotification: observer})
			} else {
				result, err = harness.Run("/compact", &RunOptions{SessionID: "main", OnNotification: observer})
			}
			if err != nil {
				t.Fatalf("run: %v", err)
			}
			if result.SessionID != "main" || result.FinalResponse != "compacted" ||
				result.FinishReason == nil || *result.FinishReason != "completed" {
				t.Fatalf("result = %+v", result)
			}
			types := eventTypes(t, result.Notifications)
			if !reflect.DeepEqual(types, []string{"command/run", "command/done"}) {
				t.Fatalf("event types = %v", types)
			}
		})
	}
}

// TestRunPreservesPromptTextAndObservesActivity keeps the prompt text verbatim
// and folds only the interval that follows its receipt.
func TestRunPreservesPromptTextAndObservesActivity(t *testing.T) {
	harness := newQueryHarness(t, nil, 0)
	var observed []Notification
	result, err := harness.Session("main").Run(" first\n", &RunOptions{
		OnNotification: func(notification Notification) { observed = append(observed, notification) },
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if result.FinalResponse != "reply: first\n" {
		t.Fatalf("final response = %q", result.FinalResponse)
	}
	if !reflect.DeepEqual(result.Notifications, observed) {
		t.Fatalf("notifications = %d, observed = %d", len(result.Notifications), len(observed))
	}
	for _, event := range result.Events {
		if event.Type != session.EventAssistantMessage {
			continue
		}
		var data session.AssistantMessageData
		if event.DecodeData(&data) != nil {
			continue
		}
		if text := llm.ExtractTextContent(data.Message.Content); text == "before receipt" {
			t.Fatal("pre-receipt assistant message leaked into the run")
		}
	}
}

// TestRunForwardsNativeCommandContentBlocks forwards text plus image blocks
// through either entry.
func TestRunForwardsNativeCommandContentBlocks(t *testing.T) {
	execution := `{"commandId":"plan-command","result":{"kind":"success"}}`
	name := "diagram.png"
	for _, entry := range []string{"session", "harness"} {
		t.Run(entry, func(t *testing.T) {
			harness := newQueryHarness(t, map[string]string{queryResultEnv: `{"kind":"command","execution":` + execution + `}`}, 0)
			blocks := append([]protocol.SdkPromptContentBlock{
				protocol.NewPromptContentBlock(llm.TextBlock("/plan explain the diagram")),
			}, testImages(&name)...)
			var result *RunResult
			var err error
			if entry == "session" {
				result, err = harness.Session("images").Run(blocks, nil)
			} else {
				result, err = harness.Run(blocks, &RunOptions{SessionID: "images"})
			}
			if err != nil {
				t.Fatalf("run: %v", err)
			}
			if result.SessionID != "images" || result.FinalResponse != "" ||
				result.FinishReason == nil || *result.FinishReason != "completed" {
				t.Fatalf("result = %+v", result)
			}
			state := fixtureState(t, harness, nil)
			assertStateField(t, state, "queries", `[{"sessionId":"images","contentBlocks":[
				{"type":"text","text":"/plan explain the diagram"},
				{"type":"image","data":"aW1hZ2U=","mimeType":"image/png","name":"diagram.png"},
				{"type":"image","data":"c2Vjb25k","mimeType":"image/jpeg"}]}]`)
		})
	}
}

// TestRunPreservesImageContent covers the spec's four entry/text combinations:
// image content is preserved for every prompt shape.
func TestRunPreservesImageContent(t *testing.T) {
	cases := []struct {
		name  string
		entry string
		text  *string
	}{
		{"session text", "session", strPtr(" explain the diagram\n")},
		{"harness text", "harness", strPtr("explain the diagram")},
		{"harness unknown command", "harness", strPtr("/unknown explain the diagram")},
		{"session image only", "session", nil},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			harness := newQueryHarness(t, nil, 0)
			var blocks []protocol.SdkPromptContentBlock
			text := ""
			if testCase.text != nil {
				text = *testCase.text
				blocks = append(blocks, protocol.NewPromptContentBlock(llm.TextBlock(text)))
			}
			blocks = append(blocks, testImages(nil)...)
			var result *RunResult
			var err error
			if testCase.entry == "session" {
				result, err = harness.Session("images").Run(blocks, nil)
			} else {
				result, err = harness.Run(blocks, &RunOptions{SessionID: "images"})
			}
			if err != nil {
				t.Fatalf("run: %v", err)
			}
			if result.FinalResponse != "reply:"+text {
				t.Fatalf("final response = %q", result.FinalResponse)
			}
			want := `[{"sessionId":"images","contentBlocks":[`
			if testCase.text != nil {
				encoded, _ := json.Marshal(text)
				want += `{"type":"text","text":` + string(encoded) + `},`
			}
			want += `{"type":"image","data":"aW1hZ2U=","mimeType":"image/png"},` +
				`{"type":"image","data":"c2Vjb25k","mimeType":"image/jpeg"}]}]`
			state := fixtureState(t, harness, nil)
			assertStateField(t, state, "queries", want)
		})
	}
}

// strPtr returns a pointer to value.
func strPtr(value string) *string { return &value }

// TestRunNormalizesTextAndPreservesBlockOrder sends text and ordered blocks
// through one Session.
func TestRunNormalizesTextAndPreservesBlockOrder(t *testing.T) {
	harness := newQueryHarness(t, nil, 0)
	if err := harness.Start(); err != nil {
		t.Fatal(err)
	}
	name := "diagram.png"
	images := testImages(&name)
	blocks := []protocol.SdkPromptContentBlock{
		images[0],
		protocol.NewPromptContentBlock(llm.TextBlock("inspect ")),
		images[1],
		protocol.NewPromptContentBlock(llm.TextBlock("both")),
	}
	first, err := harness.Run(" inspect\n", &RunOptions{SessionID: "images"})
	if err != nil {
		t.Fatalf("text run: %v", err)
	}
	if first.FinalResponse != "reply: inspect\n" {
		t.Fatalf("text response = %q", first.FinalResponse)
	}
	second, err := harness.Run(blocks, &RunOptions{SessionID: "images"})
	if err != nil {
		t.Fatalf("block run: %v", err)
	}
	if second.FinalResponse != "reply:inspect \nboth" {
		t.Fatalf("block response = %q", second.FinalResponse)
	}
	state := fixtureState(t, harness, nil)
	assertStateField(t, state, "queries", `[
		{"sessionId":"images","contentBlocks":[{"type":"text","text":" inspect\n"}]},
		{"sessionId":"images","contentBlocks":[
			{"type":"image","data":"aW1hZ2U=","mimeType":"image/png","name":"diagram.png"},
			{"type":"text","text":"inspect "},
			{"type":"image","data":"c2Vjb25k","mimeType":"image/jpeg"},
			{"type":"text","text":"both"}]}
	]`)
}

// TestRunForwardsTimeZone forwards a prompt time zone as the wire field.
func TestRunForwardsTimeZone(t *testing.T) {
	for _, entry := range []string{"session", "harness"} {
		t.Run(entry, func(t *testing.T) {
			harness := newQueryHarness(t, nil, 0)
			var result *RunResult
			var err error
			if entry == "session" {
				result, err = harness.Session("zone").Run("when is noon?", &RunOptions{TimeZone: "Asia/Shanghai"})
			} else {
				result, err = harness.Run("when is noon?", &RunOptions{SessionID: "zone", TimeZone: "Asia/Shanghai"})
			}
			if err != nil {
				t.Fatalf("run: %v", err)
			}
			if result.FinalResponse != "reply:when is noon?" {
				t.Fatalf("response = %q", result.FinalResponse)
			}
			if _, err := harness.Session("zone").Run("no zone", nil); err != nil {
				t.Fatalf("zone-less run: %v", err)
			}
			state := fixtureState(t, harness, nil)
			assertStateField(t, state, "queries", `[
				{"sessionId":"zone","contentBlocks":[{"type":"text","text":"when is noon?"}],"timeZone":"Asia/Shanghai"},
				{"sessionId":"zone","contentBlocks":[{"type":"text","text":"no zone"}]}
			]`)
		})
	}
}

// TestRunReturnsNativeCommandResultsForTextOnlyBlocks settles a text-only
// `/compact` as a native command.
func TestRunReturnsNativeCommandResultsForTextOnlyBlocks(t *testing.T) {
	harness := newQueryHarness(t, nil, 0)
	blocks := []protocol.SdkPromptContentBlock{protocol.NewPromptContentBlock(llm.TextBlock("/compact"))}
	result, err := harness.Session("blocks").Run(blocks, nil)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if result.SessionID != "blocks" || result.FinalResponse != "compacted" ||
		result.FinishReason == nil || *result.FinishReason != "completed" {
		t.Fatalf("result = %+v", result)
	}
	state := fixtureState(t, harness, nil)
	assertStateField(t, state, "queries", `[{"sessionId":"blocks","contentBlocks":[{"type":"text","text":"/compact"}]}]`)
}

// TestRunRetainsRejectedCommandOutcome keeps a rejected command result without
// retrying its content as a prompt.
func TestRunRetainsRejectedCommandOutcome(t *testing.T) {
	harness := newQueryHarness(t, map[string]string{queryResultEnv: `{"kind":"command","execution":
		{"commandId":"rejected-command","result":{"kind":"error","text":"command rejected images"}}}`}, 0)
	name := "diagram.png"
	blocks := append([]protocol.SdkPromptContentBlock{
		protocol.NewPromptContentBlock(llm.TextBlock("/plan off")),
	}, testImages(&name)...)
	result, err := harness.Session("images").Run(blocks, nil)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if result.SessionID != "images" || result.FinalResponse != "command rejected images" ||
		result.FinishReason == nil || *result.FinishReason != "error" {
		t.Fatalf("result = %+v", result)
	}
	state := fixtureState(t, harness, nil)
	assertStateField(t, state, "methods", `["initialize","session/query","test/state"]`)
}

// TestRunKeepsRootEventsSeparateFromDescendantNotifications folds only root
// events while the observer still sees the session tree.
func TestRunKeepsRootEventsSeparateFromDescendantNotifications(t *testing.T) {
	harness := newQueryHarness(t, nil, 0)
	result, err := harness.Session("main").Run("with-child", nil)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if result.FinalResponse != "reply:with-child" {
		t.Fatalf("final response = %q", result.FinalResponse)
	}
	sawChild, sawUnrelated := false, false
	for _, notification := range result.Notifications {
		var params struct {
			SessionID string `json:"sessionId"`
			ParentID  string `json:"parentSessionId"`
			ChildID   string `json:"childSessionId"`
		}
		_ = json.Unmarshal(notification.Params, &params)
		if params.SessionID == "child" || params.ChildID == "child" {
			sawChild = true
		}
		if params.SessionID == "unrelated" {
			sawUnrelated = true
		}
	}
	if !sawChild {
		t.Fatal("descendant notifications were not forwarded")
	}
	if sawUnrelated {
		t.Fatal("an unrelated session reached the tree subscription")
	}
	assistant := 0
	for _, event := range result.Events {
		if event.Type == session.EventAssistantMessage {
			assistant++
		}
	}
	if assistant != 1 {
		t.Fatalf("assistant events = %d", assistant)
	}
}

// TestRunRetainsIndependentResultsForConcurrentCalls runs two inputs on one
// Session at the same time.
func TestRunRetainsIndependentResultsForConcurrentCalls(t *testing.T) {
	harness := newQueryHarness(t, nil, 0)
	sessionHandle := harness.Session("main")
	type outcome struct {
		result *RunResult
		err    error
	}
	texts := []string{"first", "second"}
	results := make([]chan outcome, len(texts))
	for index, text := range texts {
		settled := make(chan outcome, 1)
		results[index] = settled
		go func(index int, text string) {
			result, err := sessionHandle.Run(text, nil)
			settled <- outcome{result, err}
		}(index, text)
	}
	responses := []string{}
	for _, settled := range results {
		select {
		case received := <-settled:
			if received.err != nil {
				t.Fatalf("run: %v", received.err)
			}
			responses = append(responses, received.result.FinalResponse)
		case <-time.After(20 * time.Second):
			t.Fatal("concurrent runs never settled")
		}
	}
	if !reflect.DeepEqual(responses, []string{"reply:first", "reply:second"}) {
		t.Fatalf("responses = %v", responses)
	}
}

// TestRunReturnsBusyWhileAnotherRunWaits reports the busy command result while
// another run waits for model activity.
func TestRunReturnsBusyWhileAnotherRunWaits(t *testing.T) {
	harness := newQueryHarness(t, nil, 0)
	sessionHandle := harness.Session("main")
	entered := make(chan struct{}, 1)
	running := make(chan outcomeOfRun, 1)
	go func() {
		result, err := sessionHandle.Run("hold", &RunOptions{
			OnNotification: func(notification Notification) {
				if notification.Method != protocol.NotificationSessionStatus {
					return
				}
				var params struct {
					Status string `json:"status"`
				}
				_ = json.Unmarshal(notification.Params, &params)
				if params.Status == "running" {
					select {
					case entered <- struct{}{}:
					default:
					}
				}
			},
		})
		running <- outcomeOfRun{result, err}
	}()
	select {
	case <-entered:
	case <-time.After(20 * time.Second):
		t.Fatal("the held prompt never started")
	}
	busy, err := sessionHandle.Run("/compact", nil)
	if err != nil {
		t.Fatalf("busy run: %v", err)
	}
	if busy.SessionID != "main" || busy.FinalResponse != "busy" ||
		busy.FinishReason == nil || *busy.FinishReason != "error" {
		t.Fatalf("busy = %+v", busy)
	}
	releaseFixture(t, harness)
	select {
	case held := <-running:
		if held.err != nil {
			t.Fatalf("held run: %v", held.err)
		}
		if held.result.FinalResponse != "reply:hold" {
			t.Fatalf("held response = %q", held.result.FinalResponse)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the held run never settled")
	}
}

// outcomeOfRun carries one asynchronous run settlement.
type outcomeOfRun struct {
	result *RunResult
	err    error
}

// TestRunKeepsPlanRunPending keeps a plan run pending when another command
// completes on the same Session.
func TestRunKeepsPlanRunPending(t *testing.T) {
	harness := newQueryHarness(t, nil, 0)
	sessionHandle := harness.Session("main")
	admitted := make(chan struct{}, 1)
	finished := make(chan struct{})
	running := make(chan outcomeOfRun, 1)
	go func() {
		result, err := sessionHandle.Run("/plan hold", &RunOptions{
			OnNotification: func(notification Notification) {
				if notification.Method != protocol.NotificationSessionEvent {
					return
				}
				var params struct {
					Event struct {
						Type string `json:"type"`
					} `json:"event"`
				}
				_ = json.Unmarshal(notification.Params, &params)
				if params.Event.Type == "command/done" {
					select {
					case admitted <- struct{}{}:
					default:
					}
				}
			},
		})
		close(finished)
		running <- outcomeOfRun{result, err}
	}()
	select {
	case <-admitted:
	case <-time.After(20 * time.Second):
		t.Fatal("the plan command never completed")
	}
	busy, err := sessionHandle.Run("/compact", nil)
	if err != nil {
		t.Fatalf("busy run: %v", err)
	}
	if busy.FinalResponse != "busy" || busy.FinishReason == nil || *busy.FinishReason != "error" {
		t.Fatalf("busy = %+v", busy)
	}
	state := fixtureState(t, harness, nil)
	if waiting, _ := state["waitingPrompts"].(float64); waiting != 1 {
		t.Fatalf("waitingPrompts = %v", state["waitingPrompts"])
	}
	select {
	case <-finished:
		t.Fatal("the plan run returned before its model output")
	default:
	}
	releaseFixture(t, harness)
	select {
	case held := <-running:
		if held.err != nil {
			t.Fatalf("plan run: %v", held.err)
		}
		if held.result.FinalResponse != "the generated plan" ||
			held.result.FinishReason == nil || *held.result.FinishReason != "completed" {
			t.Fatalf("plan result = %+v", held.result)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the plan run never settled")
	}
}

// TestRunPreservesUnsupportedCommandInputAsText leaves unknown commands as
// ordinary prompts.
func TestRunPreservesUnsupportedCommandInputAsText(t *testing.T) {
	for _, text := range []string{"/model", " /compact extra "} {
		harness := newQueryHarness(t, nil, 0)
		result, err := harness.Session("main").Run(text, nil)
		if err != nil {
			t.Fatalf("run %q: %v", text, err)
		}
		if result.FinalResponse != "reply:"+text {
			t.Fatalf("response = %q", result.FinalResponse)
		}
	}
}

// TestRunRejectsIncompleteCommandLifecycle rejects every incomplete native
// command lifecycle and releases the tree subscription.
func TestRunRejectsIncompleteCommandLifecycle(t *testing.T) {
	for _, lifecycle := range []string{"missing-run", "missing-done", "missing-both", "unrelated-done", "invalid-done"} {
		t.Run(lifecycle, func(t *testing.T) {
			harness := newQueryHarness(t, map[string]string{
				queryResultEnv:    `{"kind":"command","execution":{"commandId":"command-no-events","result":{"kind":"success"}}}`,
				queryLifecycleEnv: lifecycle,
			}, 0)
			_, err := harness.Session("main").Run("/compact", nil)
			var protocolErr *SdkProtocolError
			if !errors.As(err, &protocolErr) {
				t.Fatalf("error = %v, want SdkProtocolError", err)
			}
			if subscriptions := liveSubscriptionCount(harness.Client()); subscriptions != 0 {
				t.Fatalf("live subscriptions = %d", subscriptions)
			}
			state := fixtureState(t, harness, nil)
			if queries, _ := state["queries"].([]any); len(queries) != 1 {
				t.Fatalf("queries = %v", state["queries"])
			}
		})
	}
}

// liveSubscriptionCount reports the client's attached subscription count.
func liveSubscriptionCount(client *Client) int {
	client.mu.Lock()
	defer client.mu.Unlock()
	return len(client.subscriptions)
}

// TestRunRetainsFailureCompletionBeforeRPCResponse keeps the failure completion
// the runtime settles before its RPC response.
func TestRunRetainsFailureCompletionBeforeRPCResponse(t *testing.T) {
	harness := newQueryHarness(t, map[string]string{
		queryResultEnv: `{"kind":"command","execution":
			{"commandId":"early-failure","result":{"kind":"success"}}}`,
		queryCompletionEnv: `{"finalResponse":"goal service unloaded","finishReason":"error"}`,
		queryLifecycleEnv:  "late-done",
	}, 0)
	result, err := harness.Session("main").Run("/goal task", nil)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if result.FinalResponse != "goal service unloaded" ||
		result.FinishReason == nil || *result.FinishReason != "error" {
		t.Fatalf("result = %+v", result)
	}
	types := []string{}
	for _, event := range result.Events {
		types = append(types, event.Type)
	}
	if !reflect.DeepEqual(types, []string{"command/run", "command/done"}) {
		t.Fatalf("events = %v", types)
	}
}

// TestRunReleasesSubscriptionAfterObserverFailure releases the subscription
// when the observer fails (DSH's throwing onNotification).
func TestRunReleasesSubscriptionAfterObserverFailure(t *testing.T) {
	for _, text := range []string{"ordinary", "/compact"} {
		t.Run(text, func(t *testing.T) {
			harness := newQueryHarness(t, nil, 0)
			_, err := harness.Session("main").Run(text, &RunOptions{
				OnNotification: func(Notification) { panic(errors.New("observer failed")) },
			})
			if err == nil || !strings.Contains(err.Error(), "observer failed") {
				t.Fatalf("error = %v", err)
			}
			if subscriptions := liveSubscriptionCount(harness.Client()); subscriptions != 0 {
				t.Fatalf("live subscriptions = %d", subscriptions)
			}
			after, err := harness.Session("main").Run("after", nil)
			if err != nil {
				t.Fatalf("follow-up run: %v", err)
			}
			if after.FinalResponse != "reply:after" {
				t.Fatalf("follow-up response = %q", after.FinalResponse)
			}
		})
	}
}

// TestRunPropagatesRoutingRejection surfaces a routing error without retrying
// the input as a prompt.
func TestRunPropagatesRoutingRejection(t *testing.T) {
	harness := newQueryHarness(t, map[string]string{queryErrorTextEnv: "reject this input"}, 0)
	_, err := harness.Session("main").Run("reject this input", nil)
	var response *protocol.ResponseError
	if !errors.As(err, &response) {
		t.Fatalf("error = %v, want a JSON-RPC response error", err)
	}
	if response.Message != "scripted query failure" {
		t.Fatalf("message = %q", response.Message)
	}
	state := fixtureState(t, harness, nil)
	assertStateField(t, state, "methods", `["initialize","session/query","test/state"]`)
}

// TestRunRejectsMalformedRoutingResults rejects routing answers outside the
// documented shapes.
func TestRunRejectsMalformedRoutingResults(t *testing.T) {
	results := []string{
		`null`,
		`{}`,
		`{"kind":"unknown"}`,
		`{"kind":"prompt"}`,
		`{"kind":"prompt","messageId":""}`,
		`{"kind":"command","execution":{"commandId":"c","result":{"kind":"error"}}}`,
	}
	for _, scripted := range results {
		t.Run(scripted, func(t *testing.T) {
			harness := newQueryHarness(t, map[string]string{queryResultEnv: scripted}, 0)
			_, err := harness.Session("main").Run("input", nil)
			var protocolErr *SdkProtocolError
			if !errors.As(err, &protocolErr) {
				t.Fatalf("error = %v, want SdkProtocolError", err)
			}
		})
	}
}

// TestRunRejectsInvalidNativeResults rejects command executions outside the
// documented result shapes.
func TestRunRejectsInvalidNativeResults(t *testing.T) {
	executions := []string{
		`null`,
		`{}`,
		`{"commandId":"","result":{"kind":"success"}}`,
		`{"commandId":"c","result":{"kind":"unknown"}}`,
		`{"commandId":"c","result":{"kind":"success","text":1}}`,
		`{"commandId":"c","result":{"kind":"success","text":null}}`,
		`{"commandId":"c","result":{"kind":"success","sourceEventSeq":-1}}`,
		`{"commandId":"c","result":{"kind":"success","sourceEventSeq":"1"}}`,
		`{"commandId":"c","result":{"kind":"success","sourceEventSeq":null}}`,
		`{"commandId":"c","result":{"kind":"success","sourceEventSeq":9007199254740992}}`,
		`{"commandId":"c","result":{"kind":"error","text":"  "}}`,
	}
	for _, execution := range executions {
		t.Run(execution, func(t *testing.T) {
			harness := newQueryHarness(t, map[string]string{
				queryResultEnv: `{"kind":"command","execution":` + execution + `}`,
			}, 0)
			_, err := harness.Session("main").Run("/compact", nil)
			var protocolErr *SdkProtocolError
			if !errors.As(err, &protocolErr) {
				t.Fatalf("error = %v, want SdkProtocolError", err)
			}
		})
	}
}

// TestRunReportsCommandTimeoutWithoutCancelling reports the per-call timeout
// without cancelling the runtime operation.
func TestRunReportsCommandTimeoutWithoutCancelling(t *testing.T) {
	harness := newQueryHarness(t, map[string]string{queryHoldCommandEnv: "1"}, 50)
	sessionHandle := harness.Session("main")
	_, err := sessionHandle.Run("/compact", nil)
	var timeoutErr *RequestTimeoutError
	if !errors.As(err, &timeoutErr) {
		t.Fatalf("error = %v, want RequestTimeoutError", err)
	}
	timeout := 5_000
	state := fixtureState(t, harness, &timeout)
	if waiting, _ := state["waitingCommands"].(float64); waiting != 1 {
		t.Fatalf("waitingCommands = %v", state["waitingCommands"])
	}
	releaseFixture(t, harness)
}

// TestRunReportsRuntimeLoss fails the run when the runtime dies mid-query.
func TestRunReportsRuntimeLoss(t *testing.T) {
	harness := newQueryHarness(t, map[string]string{queryDisconnectEnv: "1"}, 0)
	_, err := harness.Session("main").Run("disconnect", nil)
	if !IsTransportClosed(err) {
		t.Fatalf("error = %v, want TransportClosedError", err)
	}
}

// TestRunKeepsPlanRunPendingAfterCommand keeps the run pending after the plan
// command until its model output arrives.
func TestRunKeepsPlanRunPendingAfterCommand(t *testing.T) {
	harness := newQueryHarness(t, nil, 0)
	admitted := make(chan struct{}, 1)
	returned := make(chan struct{})
	result := make(chan outcomeOfRun, 1)
	go func() {
		settled, err := harness.Session("plan").Run("/plan hold", &RunOptions{
			OnNotification: func(notification Notification) {
				if notification.Method != protocol.NotificationSessionEvent {
					return
				}
				var params struct {
					Event struct {
						Type string `json:"type"`
					} `json:"event"`
				}
				_ = json.Unmarshal(notification.Params, &params)
				if params.Event.Type == "command/done" {
					select {
					case admitted <- struct{}{}:
					default:
					}
				}
			},
		})
		close(returned)
		result <- outcomeOfRun{settled, err}
	}()
	select {
	case <-admitted:
	case <-time.After(20 * time.Second):
		t.Fatal("the plan command never completed")
	}
	select {
	case <-returned:
		t.Fatal("the run returned before its model output")
	default:
	}
	releaseFixture(t, harness)
	select {
	case settled := <-result:
		if settled.err != nil {
			t.Fatalf("run: %v", settled.err)
		}
		if settled.result.SessionID != "plan" || settled.result.FinalResponse != "the generated plan" ||
			settled.result.FinishReason == nil || *settled.result.FinishReason != "completed" {
			t.Fatalf("result = %+v", settled.result)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the plan run never settled")
	}
}

// TestRunRejectsMalformedCommandCompletion rejects completion notifications
// outside the documented shape.
func TestRunRejectsMalformedCommandCompletion(t *testing.T) {
	completions := []string{
		`{"commandId":null}`,
		`{"finalResponse":1}`,
		`{"finishReason":null}`,
		`{"finishReason":""}`,
	}
	for _, completion := range completions {
		t.Run(completion, func(t *testing.T) {
			harness := newQueryHarness(t, map[string]string{
				queryResultEnv:     `{"kind":"command","execution":{"commandId":"c","result":{"kind":"success"}}}`,
				queryCompletionEnv: completion,
			}, 0)
			_, err := harness.Session("plan").Run("/plan", nil)
			var protocolErr *SdkProtocolError
			if !errors.As(err, &protocolErr) {
				t.Fatalf("error = %v, want SdkProtocolError", err)
			}
		})
	}
}

// TestRunReportsTransportLossAfterModelWork reports transport loss after the
// command acknowledged its model work.
func TestRunReportsTransportLossAfterModelWork(t *testing.T) {
	harness := newQueryHarness(t, nil, 0)
	_, err := harness.Session("plan").Run("/plan disconnect", nil)
	if !IsTransportClosed(err) {
		t.Fatalf("error = %v, want TransportClosedError", err)
	}
}
