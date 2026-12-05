// Port of DSH packages/sdk/client/tests/fake-runtime.ts: a scripted stand-in
// for the DeepSeek Harness SDK runtime, driven entirely by env vars — no model,
// no network, no harness imports. It speaks the runtime's newline-delimited
// JSON-RPC protocol on stdio and answers initialize, session/prompt,
// session/query, session/resume, working-directory requests and shutdown.
//
// The Go test binary serves it when re-executed with
// ZEOKEEL_FAKE_SDK_RUNTIME=1 and mode "dsh"; every scenario is selected by the
// same FAKE_* variables the DSH spec uses.

package sdkclient

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	"github.com/zeokeel/zeokeel/packages/sdk/protocol"
)

// dshFakeRuntimeMode is the mode value selecting this fixture.
const dshFakeRuntimeMode = "dsh"

// dshFake is the scripted runtime's state.
type dshFake struct {
	transport *protocol.LineTransport

	mu                 sync.Mutex
	seq                int
	originCwd          string
	workingDirectories map[string]string
	settled            map[string]bool
	shutdown           chan struct{}
}

// env returns one script variable.
func env(name string) (string, bool) {
	value, ok := os.LookupEnv(name)
	return value, ok
}

// runDSHFakeRuntime serves the scripted runtime on stdio.
func runDSHFakeRuntime() {
	fake := &dshFake{
		originCwd:          mustGetwd(),
		workingDirectories: map[string]string{},
		settled:            map[string]bool{},
		shutdown:           make(chan struct{}),
	}
	if line, ok := env("FAKE_STDERR"); ok {
		fmt.Fprintln(os.Stderr, line)
	}
	if line, ok := env("FAKE_STDERR_NO_NEWLINE"); ok {
		fmt.Fprint(os.Stderr, line)
	}
	if _, ok := env("FAKE_EXIT_BEFORE_INIT"); ok {
		os.Exit(3)
	}
	ignoreEOF := false
	if _, ok := env("FAKE_IGNORE_EOF"); ok {
		ignoreEOF = true
	}
	fake.transport = protocol.NewLineTransport(os.Stdin, os.Stdout)
	fake.transport.OnRequest(func(method string, params json.RawMessage) (any, error) {
		return fake.handle(method, params)
	})
	fake.transport.Start()
	if ignoreEOF {
		// Simulate a runtime that never quiesces from EOF so the dispose ladder
		// must escalate; record which rung fired.
		installTerminationTrap()
		select {}
	}
	<-fake.shutdown
	_ = fake.transport.Flush()
}

// mustGetwd is the process working directory (the runtime's spawn cwd).
func mustGetwd() string {
	cwd, err := os.Getwd()
	if err != nil {
		return "."
	}
	return cwd
}

// notify publishes one notification.
func (f *dshFake) notify(method string, params any) {
	f.transport.Notify(method, params)
}

// event publishes one session event with the fixture's owned sequence.
func (f *dshFake) event(sessionID, eventType string, data any) {
	f.mu.Lock()
	seq := f.seq
	f.seq++
	f.mu.Unlock()
	f.notify(protocol.NotificationSessionEvent, map[string]any{
		"sessionId": sessionID,
		"event":     map[string]any{"type": eventType, "seq": seq, "time": 0, "data": data},
	})
}

// rawEvent publishes one verbatim session event payload.
func (f *dshFake) rawEvent(sessionID string, event any) {
	f.notify(protocol.NotificationSessionEvent, map[string]any{"sessionId": sessionID, "event": event})
}

// assistantText builds the scripted answer text.
func assistantText() string {
	parts := []string{}
	if _, ok := env("FAKE_ECHO_CWD"); ok {
		parts = append(parts, "cwd="+mustGetwd())
	}
	if names, ok := env("FAKE_ECHO_ENV"); ok {
		for _, name := range strings.Split(names, ",") {
			if name == "" {
				continue
			}
			parts = append(parts, name+"="+os.Getenv(name))
		}
	}
	text, ok := env("FAKE_TEXT")
	if !ok {
		text = "hello from fake runtime"
	}
	parts = append(parts, text)
	return strings.Join(parts, "\n")
}

// textStream is the committed assistant message's stream (DSH fixture shape).
func textStream(text string) []any {
	return []any{
		map[string]any{"type": "chunk", "time": 0, "chunk": map[string]any{
			"type": "block-start", "index": 0, "blockType": "text"}},
		map[string]any{"type": "text-chunks", "time0": 0, "index": 0, "dt": []any{}, "texts": []any{text}},
		map[string]any{"type": "chunk", "time": 0, "chunk": map[string]any{
			"type": "block-end", "index": 0, "block": map[string]any{"type": "text", "text": text}}},
		map[string]any{"type": "chunk", "time": 0, "chunk": map[string]any{
			"type": "finish", "reason": map[string]any{"kind": "stop"}}},
	}
}

// usageOnlyStream is the stream of a max-tokens step that committed no blocks.
func usageOnlyStream() []any {
	return []any{
		map[string]any{"type": "chunk", "time": 0, "chunk": map[string]any{
			"type": "usage", "usage": map[string]any{"inputTokens": 1, "outputTokens": 0, "totalTokens": 1}}},
		map[string]any{"type": "chunk", "time": 0, "chunk": map[string]any{
			"type": "finish", "reason": map[string]any{"kind": "max-tokens"}}},
	}
}

// runTurn publishes a full prompt turn's scripted events.
func (f *dshFake) runTurn(sessionID string) {
	text := assistantText()
	if _, ok := env("FAKE_MALFORMED_EVENT"); ok {
		f.rawEvent(sessionID, 42)
		return
	}
	f.event(sessionID, session.EventTurnStart, map[string]any{"turn": 0})
	if _, ok := env("FAKE_MALFORMED_MESSAGE"); ok {
		f.event(sessionID, session.EventAssistantAttempt, map[string]any{
			"turn": 0, "step": 0, "stream": textStream(text),
		})
		f.event(sessionID, session.EventAssistantMessage, map[string]any{
			"turn": 0, "step": 0,
			"message": map[string]any{
				"id": "fake-malformed-message", "role": "assistant", "content": "not-an-array",
				"source": map[string]any{"kind": "model", "provider": "fake", "model": "fake"},
			},
			"stream": textStream(text),
		})
		return
	}
	if _, ok := env("FAKE_MESSAGE_WITHOUT_DATA"); ok {
		f.mu.Lock()
		seq := f.seq
		f.seq++
		f.mu.Unlock()
		f.rawEvent(sessionID, map[string]any{
			"type": session.EventAssistantMessage, "seq": seq, "time": 0,
		})
		return
	}
	if _, ok := env("FAKE_EMPTY_MESSAGE"); ok {
		f.event(sessionID, session.EventAssistantAttempt, map[string]any{
			"turn": 0, "step": 0, "stream": textStream(text),
		})
	}
	content := []any{map[string]any{"type": "text", "text": text}}
	stream := textStream(text)
	if _, ok := env("FAKE_EMPTY_MESSAGE"); ok {
		content = []any{}
		stream = usageOnlyStream()
	}
	f.mu.Lock()
	messageSeq := f.seq
	f.seq++
	f.mu.Unlock()
	f.event(sessionID, session.EventAssistantMessage, map[string]any{
		"turn": 0, "step": 0,
		"message": map[string]any{
			"id": fmt.Sprintf("fake-assistant-%d", messageSeq), "role": "assistant",
			"content": content,
			"source":  map[string]any{"kind": "model", "provider": "fake", "model": "fake"},
		},
		"stream": stream,
	})
	if scripted, ok := env("FAKE_SESSION_EVENT"); ok {
		var value any
		if err := json.Unmarshal([]byte(scripted), &value); err == nil {
			f.forwardScripted(sessionID, value)
		}
	}
	if scripted, ok := env("FAKE_SESSION_EVENTS"); ok {
		var values []any
		if err := json.Unmarshal([]byte(scripted), &values); err == nil {
			for _, value := range values {
				f.forwardScripted(sessionID, value)
			}
		}
	}
	reasonKind, hasReason := env("FAKE_REASON_KIND")
	if !hasReason {
		reasonKind = "completed"
	}
	if reasonKind != "none" {
		if malformed, ok := env("FAKE_MALFORMED_REASON"); ok && malformed == "no-data" {
			f.mu.Lock()
			seq := f.seq
			f.seq++
			f.mu.Unlock()
			f.rawEvent(sessionID, map[string]any{"type": session.EventTurnEnd, "seq": seq, "time": 0})
			return
		}
		var reason any
		if malformed, ok := env("FAKE_MALFORMED_REASON"); ok {
			switch malformed {
			case "aborted":
				reason = map[string]any{"kind": "aborted"}
			case "abort-unknown":
				reason = map[string]any{"kind": "aborted", "reason": map[string]any{"kind": "future"}}
			case "hook":
				reason = map[string]any{"kind": "aborted", "reason": map[string]any{"kind": "hook"}}
			default:
				reason = "not-a-reason-envelope"
			}
		} else if reasonKind == "aborted" {
			causeKind, ok := env("FAKE_ABORT_REASON_KIND")
			if !ok {
				causeKind = "user"
			}
			if causeKind == "hook" {
				reason = map[string]any{"kind": "aborted", "reason": map[string]any{
					"kind": "hook", "reason": "scripted hook abort"}}
			} else {
				reason = map[string]any{"kind": "aborted", "reason": map[string]any{"kind": causeKind}}
			}
		} else if reasonKind == "error" {
			reason = map[string]any{"kind": "error", "error": map[string]any{
				"message": "scripted child error", "code": "UNKNOWN"}}
		} else {
			reason = map[string]any{"kind": reasonKind}
		}
		f.event(sessionID, session.EventTurnEnd, map[string]any{"turn": 0, "reason": reason})
	}
	if _, ok := env("FAKE_SUBAGENT"); ok {
		childID := sessionID + "-child"
		f.notify(protocol.NotificationSubagentStarted, map[string]any{
			"parentSessionId": sessionID, "childSessionId": childID,
		})
		f.event(childID, session.EventAssistantMessage, map[string]any{
			"turn": 0, "step": 0,
			"message": map[string]any{
				"id": "fake-child-message", "role": "assistant",
				"content": []any{map[string]any{"type": "text", "text": "child says hi"}},
				"source":  map[string]any{"kind": "model", "provider": "fake", "model": "fake"},
			},
			"stream": textStream("child says hi"),
		})
		f.notify(protocol.NotificationSubagentFinished, map[string]any{
			"provider": "spawn", "agentId": childID, "parentSessionId": sessionID,
			"childSessionId": childID, "status": "ok", "stopReason": "completed",
			"lastAssistantMessage": []any{map[string]any{"type": "text", "text": "child says hi"}},
		})
	}
}

// forwardScripted forwards one scripted event with the fixture's sequence.
func (f *dshFake) forwardScripted(sessionID string, value any) {
	object, ok := value.(map[string]any)
	if !ok {
		return
	}
	f.mu.Lock()
	seq := f.seq
	f.seq++
	f.mu.Unlock()
	copied := map[string]any{}
	for key, entry := range object {
		copied[key] = entry
	}
	copied["seq"] = seq
	copied["time"] = 0
	f.rawEvent(sessionID, copied)
}

// sessionIDOf reads a params object's session id.
func sessionIDOfRaw(params json.RawMessage) string {
	var envelope struct {
		SessionID json.RawMessage `json:"sessionId"`
	}
	if json.Unmarshal(params, &envelope) != nil {
		return ""
	}
	var sessionID string
	if json.Unmarshal(envelope.SessionID, &sessionID) != nil {
		return ""
	}
	return sessionID
}

// contentText joins the text blocks of a prompt.
func contentText(params json.RawMessage) string {
	var envelope struct {
		ContentBlocks []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"contentBlocks"`
	}
	if json.Unmarshal(params, &envelope) != nil {
		return ""
	}
	parts := []string{}
	for _, block := range envelope.ContentBlocks {
		if block.Type == "text" {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// handle answers one scripted request.
func (f *dshFake) handle(method string, params json.RawMessage) (any, error) {
	if recordFile, ok := env("FAKE_RECORD_REQUESTS"); ok {
		f.recordRequest(recordFile, method, params)
	}
	switch method {
	case protocol.MethodInitialize:
		return f.initialize(params)
	case protocol.MethodSessionResume:
		if _, ok := env("FAKE_RESUME_ERROR"); ok {
			code := -32603
			return nil, &protocol.ResponseError{Code: &code, Message: "session not found"}
		}
		return struct{}{}, nil
	case protocol.MethodSessionWorkingDirectoryGet, protocol.MethodSessionWorkingDirectorySet:
		if _, ok := env("FAKE_MALFORMED_DIRECTORY"); ok {
			return map[string]any{"cwd": 17}, nil
		}
		var envelope struct {
			SessionID string `json:"sessionId"`
			Path      string `json:"path"`
		}
		_ = json.Unmarshal(params, &envelope)
		f.mu.Lock()
		previous, ok := f.workingDirectories[envelope.SessionID]
		if !ok {
			previous = f.originCwd
		}
		cwd := previous
		if method == protocol.MethodSessionWorkingDirectorySet {
			if filepath.IsAbs(envelope.Path) {
				cwd = filepath.Clean(envelope.Path)
			} else {
				cwd = filepath.Join(previous, envelope.Path)
			}
		}
		f.workingDirectories[envelope.SessionID] = cwd
		f.mu.Unlock()
		return map[string]any{"cwd": cwd}, nil
	case protocol.MethodSessionQuery, protocol.MethodSessionPrompt:
		return f.query(method, params)
	case protocol.MethodSessionWait:
		if f.isSettled(sessionIDOfRaw(params)) {
			return struct{}{}, nil
		}
		time.Sleep(30 * time.Second)
		return struct{}{}, nil
	case protocol.MethodShutdown:
		close(f.shutdown)
		if _, ok := env("FAKE_IGNORE_EOF"); !ok {
			go func() {
				time.Sleep(time.Millisecond)
				os.Exit(0)
			}()
		}
		return struct{}{}, nil
	default:
		return nil, protocol.UnknownMethodError(method)
	}
}

// recordRequest appends one request's method and params to the probe file.
func (f *dshFake) recordRequest(path, method string, params json.RawMessage) {
	payload, err := json.Marshal(map[string]any{"method": method, "params": json.RawMessage(params)})
	if err != nil {
		return
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer file.Close()
	_, _ = file.Write(append(payload, '\n'))
}

// isSettled reports whether one session already reached idle.
func (f *dshFake) isSettled(sessionID string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.settled[sessionID]
}

// settle records one session's idle edge.
func (f *dshFake) settle(sessionID string) {
	f.mu.Lock()
	f.settled[sessionID] = true
	f.mu.Unlock()
}

// initialize answers the handshake.
func (f *dshFake) initialize(params json.RawMessage) (any, error) {
	var envelope struct {
		Cwd string `json:"cwd"`
	}
	_ = json.Unmarshal(params, &envelope)
	if envelope.Cwd != "" {
		f.mu.Lock()
		f.originCwd = envelope.Cwd
		f.mu.Unlock()
	}
	if recordFile, ok := env("FAKE_RECORD_INIT"); ok {
		f.AppendRecord(recordFile, params)
	}
	if _, ok := env("FAKE_HANG_INIT"); ok {
		time.Sleep(30 * time.Second)
		return struct{}{}, nil
	}
	if _, ok := env("FAKE_INIT_ERROR"); ok {
		code := 7
		return nil, &protocol.ResponseError{Code: &code, Message: "scripted init failure",
			Data: json.RawMessage(`{"hint":"fake"}`)}
	}
	if marker, ok := env("FAKE_INIT_ERROR_ONCE_FILE"); ok {
		if _, statErr := os.Stat(marker); os.IsNotExist(statErr) {
			_ = os.WriteFile(marker, []byte("failed-once\n"), 0o644)
			code := 7
			return nil, &protocol.ResponseError{Code: &code, Message: "scripted first-boot failure"}
		}
	}
	if _, ok := env("FAKE_MALFORMED"); ok {
		return struct{}{}, nil
	}
	if _, ok := env("FAKE_ECHO_CWD_IN_INIT"); ok {
		return map[string]any{"serverInfo": map[string]any{
			"name": "deepseek-harness-sdk-runtime", "version": mustGetwd(),
		}}, nil
	}
	if _, ok := env("FAKE_APPROVAL"); ok {
		go f.askApproval()
	}
	return map[string]any{"serverInfo": map[string]any{
		"name": "deepseek-harness-sdk-runtime", "version": "0.0.1",
	}}, nil
}

// AppendRecord appends one initialize payload to the handshake probe file.
func (f *dshFake) AppendRecord(path string, params json.RawMessage) {
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer file.Close()
	_, _ = file.Write(append(params, '\n'))
}

// askApproval sends one server approval request and echoes its answer.
func (f *dshFake) askApproval() {
	raw, err := f.transport.Request(context.Background(), "approval/request",
		map[string]any{"sessionId": "main", "toolName": "bash"})
	params := map[string]any{"result": nil, "error": nil}
	if err != nil {
		params["error"] = map[string]any{"message": err.Error()}
	} else {
		var result any
		_ = json.Unmarshal(raw, &result)
		params["result"] = result
	}
	f.notify("approval/response", params)
}

// query answers session/query and session/prompt.
func (f *dshFake) query(method string, params json.RawMessage) (any, error) {
	sessionID := sessionIDOfRaw(params)
	text := contentText(params)
	if method == protocol.MethodSessionQuery && text == "/compact" {
		execution := commands.CommandExecution{CommandID: "command-1", Result: commands.Success("/compact")}
		f.event(sessionID, commands.EventCommandRun, map[string]any{"commandId": execution.CommandID})
		f.event(sessionID, commands.EventCommandDone, map[string]any{
			"commandId": execution.CommandID, "kind": "success", "text": "/compact",
		})
		f.notify(protocol.NotificationSessionQueryCompleted, map[string]any{
			"sessionId": sessionID, "commandId": execution.CommandID,
			"finalResponse": "/compact", "finishReason": "completed",
		})
		return map[string]any{"kind": "command", "execution": map[string]any{
			"commandId": execution.CommandID,
			"result":    map[string]any{"kind": "success", "text": "/compact"},
		}}, nil
	}
	promptResult := func(messageID string) any {
		if method == protocol.MethodSessionQuery {
			return map[string]any{"kind": "prompt", "messageId": messageID}
		}
		return map[string]any{"messageId": messageID}
	}
	f.mu.Lock()
	messageSeq := f.seq
	f.seq++
	f.mu.Unlock()
	messageID := fmt.Sprintf("fake-user-%d", messageSeq)
	f.event(sessionID, "agent/inbox/spliced", map[string]any{
		"target": "next-turn", "start": 0,
		"inserted": []any{map[string]any{
			"id": messageID, "role": "user", "content": []any{}, "source": map[string]any{"kind": "user"},
		}},
	})
	f.notify(protocol.NotificationSessionStatus, map[string]any{"sessionId": sessionID, "status": "running"})
	if _, ok := env("FAKE_STREAM_THEN_MALFORMED"); ok {
		f.event(sessionID, session.EventAssistantAttempt, map[string]any{
			"turn": 0, "step": 0, "stream": textStream("streamed then cut short"),
		})
		return struct{}{}, nil
	}
	if _, ok := env("FAKE_EXIT_DURING_PROMPT"); ok {
		partial, ok := env("FAKE_TEXT")
		if !ok {
			partial = "partial before exit"
		}
		f.event(sessionID, session.EventAssistantMessage, map[string]any{
			"turn": 0, "step": 0,
			"message": map[string]any{
				"id": "fake-partial-message", "role": "assistant",
				"content": []any{map[string]any{"type": "text", "text": partial}},
				"source":  map[string]any{"kind": "model", "provider": "fake", "model": "fake"},
			},
			"stream": textStream(partial), "interrupted": true,
		})
		go func() {
			time.Sleep(time.Millisecond)
			os.Exit(17)
		}()
		return promptResult(messageID), nil
	}
	if _, ok := env("FAKE_HANG_PROMPT"); ok {
		time.Sleep(30 * time.Second)
		return struct{}{}, nil
	}
	if _, ok := env("FAKE_MALFORMED"); ok {
		return struct{}{}, nil
	}
	if _, ok := env("FAKE_MALFORMED_PROMPT"); ok {
		return struct{}{}, nil
	}
	f.runTurn(sessionID)
	f.notify(protocol.NotificationSessionStatus, map[string]any{"sessionId": sessionID, "status": "idle"})
	f.settle(sessionID)
	return promptResult(messageID), nil
}
