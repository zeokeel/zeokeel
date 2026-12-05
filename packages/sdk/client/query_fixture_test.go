// Port of DSH packages/sdk/client/tests/fixtures/query.ts: a scripted protocol
// peer with controllable query settlement and independently serviced requests.
//
// Like the older fake runtime (client_test.go) it is this test binary
// re-executed with ZEOKEEL_FAKE_SDK_RUNTIME=1 and mode "query"; unlike it, the
// fixture keeps per-run state (recorded queries and methods, held prompt and
// command settlements) and exposes `test/state`, `test/release` and
// `test/disconnect` so a test can drive one run while another waits.

package sdkclient

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	"github.com/zeokeel/zeokeel/packages/sdk/protocol"
)

// queryFixtureEnv is the environment variable namespace of the query fixture
// (DSH's QUERY_* script vocabulary).
const (
	queryResultEnv      = "QUERY_RESULT"
	queryCompletionEnv  = "QUERY_COMPLETION"
	queryLifecycleEnv   = "QUERY_LIFECYCLE"
	queryErrorTextEnv   = "QUERY_ERROR_TEXT"
	queryHoldCommandEnv = "QUERY_HOLD_COMMAND"
	queryDisconnectEnv  = "QUERY_DISCONNECT"
	queryExtraEventsEnv = "QUERY_EXTRA_EVENTS"
)

// queryFixture is the stateful stand-in for the runtime's session/query route.
type queryFixture struct {
	transport *protocol.LineTransport

	mu sync.Mutex
	// serveMu serializes query handling: DSH's fixture is single-threaded, so
	// two concurrent runs must not interleave one turn's notifications.
	serveMu         sync.Mutex
	queries         []json.RawMessage
	methods         []string
	promptFinishes  map[string]func()
	commandFinishes map[string]func()
	seq             int
}

// runQueryFixture serves the query fixture on stdio until shutdown.
func runQueryFixture() {
	fixture := &queryFixture{
		promptFinishes:  map[string]func(){},
		commandFinishes: map[string]func(){},
	}
	fixture.transport = protocol.NewLineTransport(os.Stdin, os.Stdout)
	done := make(chan struct{})
	var once sync.Once
	fixture.transport.OnRequest(func(method string, params json.RawMessage) (any, error) {
		return fixture.handle(method, params, func() { once.Do(func() { close(done) }) })
	})
	fixture.transport.Start()
	<-done
	_ = fixture.transport.Flush()
	os.Exit(0)
}

// notify publishes one notification with a caller-supplied params value.
func (f *queryFixture) notify(method string, params any) {
	f.transport.Notify(method, params)
}

// emitEvent publishes one session event with the fixture's owned sequence.
func (f *queryFixture) emitEvent(sessionID, eventType string, data any) {
	f.mu.Lock()
	seq := f.seq
	f.seq++
	f.mu.Unlock()
	f.notify(protocol.NotificationSessionEvent, map[string]any{
		"sessionId": sessionID,
		"event": map[string]any{
			"type": eventType, "seq": seq, "time": 0, "data": data,
		},
	})
}

// promptText joins the query's text blocks exactly like the fixture (DSH
// `blocks.filter(type === 'text').map(text).join('\n')`).
func promptText(blocks json.RawMessage) string {
	var decoded []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(blocks, &decoded); err != nil {
		return ""
	}
	var parts []string
	for _, block := range decoded {
		if block.Type == "text" {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// sessionIDOf reads the query's session identity.
func sessionIDOf(params json.RawMessage) string {
	var envelope struct {
		SessionID string `json:"sessionId"`
	}
	_ = json.Unmarshal(params, &envelope)
	return envelope.SessionID
}

// completionParams builds the `session.query.completed` notification, merging
// the test's QUERY_COMPLETION overrides.
func (f *queryFixture) completionParams(sessionID, commandID, finalResponse, finishReason string) map[string]any {
	params := map[string]any{
		"sessionId": sessionID, "commandId": commandID,
		"finalResponse": finalResponse, "finishReason": finishReason,
	}
	if override := os.Getenv(queryCompletionEnv); override != "" {
		var extra map[string]any
		if err := json.Unmarshal([]byte(override), &extra); err == nil {
			for key, value := range extra {
				params[key] = value
			}
		}
	}
	return params
}

// handle answers one request.
func (f *queryFixture) handle(method string, params json.RawMessage, shutdown func()) (any, error) {
	f.mu.Lock()
	f.methods = append(f.methods, method)
	f.mu.Unlock()
	switch method {
	case protocol.MethodInitialize:
		return map[string]any{"serverInfo": map[string]any{
			"name": "query-fixture", "version": "1",
		}}, nil
	case protocol.MethodSessionQuery:
		f.serveMu.Lock()
		defer f.serveMu.Unlock()
		f.mu.Lock()
		f.queries = append(f.queries, params)
		queryIndex := len(f.queries)
		f.mu.Unlock()
		return f.query(params, queryIndex)
	case "test/state":
		return f.state(), nil
	case "test/release":
		f.release()
		return struct{}{}, nil
	case "test/disconnect":
		go func() { os.Exit(13) }()
		return struct{}{}, nil
	case protocol.MethodShutdown:
		shutdown()
		return struct{}{}, nil
	default:
		return nil, protocol.UnknownMethodError(method)
	}
}

// state reports what the fixture recorded so far.
func (f *queryFixture) state() map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	queries := make([]any, 0, len(f.queries))
	for _, raw := range f.queries {
		var decoded any
		if err := json.Unmarshal(raw, &decoded); err != nil {
			decoded = nil
		}
		queries = append(queries, decoded)
	}
	methods := append([]string{}, f.methods...)
	return map[string]any{
		"queries": queries, "methods": methods,
		"waitingPrompts": len(f.promptFinishes), "waitingCommands": len(f.commandFinishes),
	}
}

// release settles every held prompt and command.
func (f *queryFixture) release() {
	f.mu.Lock()
	finishes := make([]func(), 0, len(f.promptFinishes)+len(f.commandFinishes))
	for _, finish := range f.promptFinishes {
		finishes = append(finishes, finish)
	}
	for _, finish := range f.commandFinishes {
		finishes = append(finishes, finish)
	}
	f.mu.Unlock()
	for _, finish := range finishes {
		finish()
	}
}

// promptHeld reports whether the session already holds an unsettled prompt.
func (f *queryFixture) promptHeld(sessionID string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, held := f.promptFinishes[sessionID]
	return held
}

// holdPrompt stores one prompt settlement.
func (f *queryFixture) holdPrompt(sessionID string, finish func()) {
	f.mu.Lock()
	f.promptFinishes[sessionID] = finish
	f.mu.Unlock()
}

// dropPrompt clears one prompt settlement.
func (f *queryFixture) dropPrompt(sessionID string) {
	f.mu.Lock()
	delete(f.promptFinishes, sessionID)
	f.mu.Unlock()
}

// holdCommand stores one command settlement.
func (f *queryFixture) holdCommand(sessionID string, finish func()) {
	f.mu.Lock()
	f.commandFinishes[sessionID] = finish
	f.mu.Unlock()
}

// dropCommand clears one command settlement.
func (f *queryFixture) dropCommand(sessionID string) {
	f.mu.Lock()
	delete(f.commandFinishes, sessionID)
	f.mu.Unlock()
}

// query routes one session/query exactly like DSH's query fixture.
func (f *queryFixture) query(params json.RawMessage, queryIndex int) (any, error) {
	sessionID := sessionIDOf(params)
	var envelope struct {
		ContentBlocks json.RawMessage `json:"contentBlocks"`
	}
	_ = json.Unmarshal(params, &envelope)
	text := promptText(envelope.ContentBlocks)
	if os.Getenv(queryDisconnectEnv) != "" {
		// DSH exits before answering, so the pending request sees the transport
		// close instead of a malformed routing result.
		os.Exit(13)
	}
	if scripted := os.Getenv(queryResultEnv); scripted != "" {
		return f.scriptedQuery(sessionID, scripted)
	}
	if scripted := os.Getenv(queryErrorTextEnv); scripted != "" && text == scripted {
		code := -32603
		return nil, &protocol.ResponseError{Code: &code, Message: "scripted query failure"}
	}
	switch text {
	case "/compact":
		return f.compactCommand(sessionID, queryIndex)
	case "/plan hold", "/plan disconnect":
		return f.planCommand(sessionID, queryIndex, text)
	}
	return f.promptTurn(sessionID, queryIndex, text)
}

// scriptedQuery answers a test-supplied routing result and its command
// lifecycle.
func (f *queryFixture) scriptedQuery(sessionID, scripted string) (any, error) {
	var response map[string]any
	if err := json.Unmarshal([]byte(scripted), &response); err != nil {
		return json.RawMessage(scripted), nil
	}
	execution, hasExecution := response["execution"].(map[string]any)
	result, _ := execution["result"].(map[string]any)
	if response["kind"] == "command" && result != nil {
		commandID, _ := execution["commandId"].(string)
		lifecycle := os.Getenv(queryLifecycleEnv)
		if lifecycle != "missing-run" && lifecycle != "missing-both" {
			f.emitEvent(sessionID, commands.EventCommandRun, map[string]any{"commandId": commandID})
		}
		if lifecycle == "invalid-done" {
			f.notify(protocol.NotificationSessionEvent, map[string]any{
				"sessionId": sessionID,
				"event": map[string]any{
					"type": commands.EventCommandDone, "seq": f.nextSeq(), "time": 0, "data": nil,
				},
			})
		} else if lifecycle != "missing-done" && lifecycle != "missing-both" && lifecycle != "late-done" {
			eventCommandID := commandID
			if lifecycle == "unrelated-done" {
				eventCommandID = "another-command"
			}
			done := map[string]any{"commandId": eventCommandID}
			for key, value := range result {
				done[key] = value
			}
			f.emitEvent(sessionID, commands.EventCommandDone, done)
		}
		finalResponse, _ := result["text"].(string)
		finishReason := "completed"
		if result["kind"] == "error" {
			finishReason = "error"
		}
		f.notify(protocol.NotificationSessionQueryCompleted,
			f.completionParams(sessionID, commandID, finalResponse, finishReason))
		if lifecycle == "late-done" {
			done := map[string]any{"commandId": commandID}
			for key, value := range result {
				done[key] = value
			}
			f.emitEvent(sessionID, commands.EventCommandDone, done)
		}
	}
	_ = hasExecution
	return json.RawMessage(scripted), nil
}

// rawNotifyEvent forwards one verbatim event payload with the fixture's
// sequence, preserving the caller's object exactly.
func (f *queryFixture) rawNotifyEvent(sessionID string, event any) {
	object, ok := event.(map[string]any)
	if !ok {
		return
	}
	object["seq"] = f.nextSeq()
	object["time"] = 0
	f.notify(protocol.NotificationSessionEvent, map[string]any{"sessionId": sessionID, "event": object})
}

// nextSeq mints one wire sequence number.
func (f *queryFixture) nextSeq() int {
	f.mu.Lock()
	seq := f.seq
	f.seq++
	f.mu.Unlock()
	return seq
}

// compactCommand settles a state-only `/compact` (or reports the session busy
// while a prompt is still held).
func (f *queryFixture) compactCommand(sessionID string, queryIndex int) (any, error) {
	commandID := fmt.Sprintf("command-%d", queryIndex)
	resultKind, resultText := "success", "compacted"
	busy := f.promptHeld(sessionID)
	if busy {
		resultKind, resultText = "error", "busy"
	}
	f.emitEvent(sessionID, commands.EventCommandRun, map[string]any{
		"commandId": commandID, "name": "compact", "args": "", "source": map[string]any{"kind": "user"},
	})
	released := make(chan struct{})
	finish := func() {
		f.dropCommand(sessionID)
		result := map[string]any{"kind": resultKind}
		result["text"] = resultText
		if resultKind == "success" {
			result["sourceEventSeq"] = 0
		}
		done := map[string]any{"commandId": commandID}
		for key, value := range result {
			done[key] = value
		}
		f.emitEvent(sessionID, commands.EventCommandDone, done)
		finishReason := "completed"
		if resultKind == "error" {
			finishReason = "error"
		}
		f.notify(protocol.NotificationSessionQueryCompleted,
			f.completionParams(sessionID, commandID, resultText, finishReason))
	}
	held := os.Getenv(queryHoldCommandEnv) != "" && !busy
	if held {
		// DSH settles the held command's lifecycle and its RPC response
		// together on release, so the client's request bound fires first.
		f.holdCommand(sessionID, func() {
			finish()
			close(released)
		})
		<-released
	} else {
		finish()
	}
	execution := map[string]any{"commandId": commandID, "result": map[string]any{
		"kind": resultKind, "text": resultText,
	}}
	if resultKind == "success" {
		execution["result"].(map[string]any)["sourceEventSeq"] = 0
	}
	return map[string]any{"kind": "command", "execution": execution}, nil
}

// planCommand settles `/plan hold` and defers the model output until release.
func (f *queryFixture) planCommand(sessionID string, queryIndex int, text string) (any, error) {
	commandID := fmt.Sprintf("command-%d", queryIndex)
	f.emitEvent(sessionID, commands.EventCommandRun, map[string]any{
		"commandId": commandID, "name": "plan",
	})
	f.emitEvent(sessionID, "agent/inbox/spliced", map[string]any{
		"inserted": []any{map[string]any{"id": fmt.Sprintf("input-%d", queryIndex)}},
	})
	f.emitEvent(sessionID, commands.EventCommandDone, map[string]any{
		"commandId": commandID, "kind": "success", "text": "plan enabled",
	})
	// Hold the settlement before the response so a concurrent run observes the
	// same window DSH's single-threaded handler does.
	f.holdPrompt(sessionID, func() {
		f.dropPrompt(sessionID)
		f.emitEvent(sessionID, session.EventAssistantMessage, map[string]any{
			"message": map[string]any{"content": []any{map[string]any{"type": "text", "text": "the generated plan"}}},
		})
		f.emitEvent(sessionID, session.EventTurnEnd, map[string]any{"reason": map[string]any{"kind": "completed"}})
		f.notify(protocol.NotificationSessionStatus, map[string]any{"sessionId": sessionID, "status": "idle"})
		f.notify(protocol.NotificationSessionQueryCompleted,
			f.completionParams(sessionID, commandID, "the generated plan", "completed"))
	})
	if text == "/plan disconnect" {
		// The response above must reach the client before the death.
		go func() {
			time.Sleep(50 * time.Millisecond)
			os.Exit(13)
		}()
	}
	return map[string]any{"kind": "command", "execution": map[string]any{
		"commandId": commandID, "result": map[string]any{"kind": "success", "text": "plan enabled"},
	}}, nil
}

// promptTurn queues one ordinary prompt turn.
func (f *queryFixture) promptTurn(sessionID string, queryIndex int, text string) (any, error) {
	messageID := fmt.Sprintf("input-%d", queryIndex)
	f.emitEvent(sessionID, session.EventAssistantMessage, map[string]any{
		"message": map[string]any{"content": []any{map[string]any{"type": "text", "text": "before receipt"}}},
	})
	f.emitEvent(sessionID, "agent/inbox/spliced", map[string]any{
		"target": "next-turn", "start": 0,
		"inserted": []any{map[string]any{
			"id": messageID, "role": "user", "source": map[string]any{"kind": "user"},
			"content": []any{map[string]any{"type": "text", "text": text}},
		}},
	})
	f.notify(protocol.NotificationSessionStatus, map[string]any{"sessionId": sessionID, "status": "running"})
	if scripted := os.Getenv(queryExtraEventsEnv); scripted != "" {
		var values []json.RawMessage
		if err := json.Unmarshal([]byte(scripted), &values); err == nil {
			for _, value := range values {
				var event any
				if err := json.Unmarshal(value, &event); err != nil {
					continue
				}
				f.rawNotifyEvent(sessionID, event)
			}
		}
	}
	finish := func() {
		f.dropPrompt(sessionID)
		if text == "with-child" {
			f.notify(protocol.NotificationSubagentStarted, map[string]any{
				"parentSessionId": sessionID, "childSessionId": "child",
			})
			f.emitEvent("child", session.EventAssistantMessage, map[string]any{
				"message": map[string]any{"content": []any{map[string]any{"type": "text", "text": "child answer"}}},
			})
			f.emitEvent("unrelated", session.EventAssistantMessage, map[string]any{
				"message": map[string]any{"content": []any{map[string]any{"type": "text", "text": "unrelated answer"}}},
			})
		}
		f.emitEvent(sessionID, session.EventAssistantMessage, map[string]any{
			"message": map[string]any{"content": []any{map[string]any{"type": "text", "text": "reply:" + text}}},
		})
		f.emitEvent(sessionID, session.EventTurnEnd, map[string]any{
			"turn": queryIndex, "reason": map[string]any{"kind": "completed"},
		})
		f.notify(protocol.NotificationSessionStatus, map[string]any{"sessionId": sessionID, "status": "idle"})
	}
	if text == "hold" {
		f.holdPrompt(sessionID, finish)
	} else {
		finish()
	}
	return map[string]any{"kind": "prompt", "messageId": messageID}, nil
}
