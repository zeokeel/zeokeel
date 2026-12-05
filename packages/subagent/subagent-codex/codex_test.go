// Port of DSH packages/subagent/subagent-codex/tests/*.spec.ts against the Go
// port. The product protocol is driven two ways:
//
//   - in-memory pipes for the wire state machine (handshake payloads, answer
//     selection, failure categories, unattended approvals), and
//   - a real subprocess speaking the same protocol for the lifecycle: the test
//     binary re-executes itself as a fake `codex app-server` (the "fake
//     binary" required for external adapters), so spawn, stdin/stdout framing,
//     cancellation and whole-range disposal are exercised for real.

package subagentcodex_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	subagentcodex "github.com/zeokeel/zeokeel/packages/subagent/subagent-codex"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
)

// ---------------------------------------------------------------- fake binary

// TestFakeCodexAppServerMain is the fake `codex app-server --stdio` process.
// It runs only when re-executed by this test file with DSH_FAKE_CODEX set.
func TestFakeCodexAppServerMain(t *testing.T) {
	if os.Getenv("DSH_FAKE_CODEX") != "1" {
		t.Skip("fake codex app-server helper")
	}
	os.Exit(runFakeAppServer(os.Getenv("DSH_FAKE_CODEX_BEHAVIOR")))
}

// runFakeAppServer answers the product protocol for one behavior and returns
// the process exit code.
func runFakeAppServer(behavior string) int {
	reader := bufio.NewReader(os.Stdin)
	out := bufio.NewWriter(os.Stdout)
	send := func(frame map[string]any) {
		payload, err := json.Marshal(frame)
		if err != nil {
			os.Exit(70)
		}
		_, _ = out.Write(append(payload, '\n'))
		if err := out.Flush(); err != nil {
			os.Exit(70)
		}
	}
	next := func() (map[string]any, bool) {
		line, err := reader.ReadString('\n')
		if err != nil && strings.TrimSpace(line) == "" {
			return nil, false
		}
		var frame map[string]any
		if json.Unmarshal([]byte(strings.TrimSpace(line)), &frame) != nil {
			return nil, false
		}
		return frame, true
	}
	if behavior == "exit-early" {
		return 9
	}
	recordPath := os.Getenv("DSH_FAKE_CODEX_RECORD")
	record := func(method string, params any) {
		if recordPath == "" {
			return
		}
		payload, err := json.Marshal(map[string]any{"method": method, "params": params})
		if err != nil {
			return
		}
		file, err := os.OpenFile(recordPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return
		}
		defer file.Close()
		_, _ = file.Write(append(payload, '\n'))
	}
	var threadID string
	var turnID string
	for {
		frame, ok := next()
		if !ok {
			return 0
		}
		method, _ := frame["method"].(string)
		id, isRequest := frame["id"]
		if !isRequest {
			continue
		}
		record(method, frame["params"])
		switch method {
		case "initialize":
			if behavior == "init-invalid" {
				// The handshake reply is not a JSON object.
				send(map[string]any{"jsonrpc": "2.0", "id": id, "result": nil})
				continue
			}
			send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"ok": true}})
			if behavior == "stderr-closed" {
				// The diagnostic stream dies during startup; the protocol does not.
				_ = os.Stderr.Close()
			}
		case "thread/start":
			switch behavior {
			case "thread-exit":
				// The child dies instead of answering thread/start.
				return 23
			case "thread-invalid-id":
				send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{
					"thread": map[string]any{"id": "", "ephemeral": true},
				}})
				continue
			case "thread-missing":
				send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{}})
				continue
			case "bad-thread":
				send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"thread": map[string]any{"id": "t1", "ephemeral": false}}})
				continue
			}
			threadID = "thread-1"
			send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{
				"thread": map[string]any{"id": threadID, "ephemeral": true},
			}})
		case "turn/start":
			turnID = "turn-1"
			send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"turn": map[string]any{"id": turnID}}})
			if line := os.Getenv("DSH_FAKE_CODEX_STDERR"); line != "" {
				// stderr is forwarded to the host verbatim and never classified.
				fmt.Fprintln(os.Stderr, line)
			}
			switch behavior {
			case "no-answer":
				send(map[string]any{"jsonrpc": "2.0", "method": "turn/completed", "params": map[string]any{
					"threadId": threadID,
					"turn":     map[string]any{"id": turnID, "status": "completed"},
				}})
			case "max-tokens":
				send(map[string]any{"jsonrpc": "2.0", "method": "item/completed", "params": map[string]any{
					"threadId": threadID, "turnId": turnID,
					"item": map[string]any{"type": "agentMessage", "text": "partial", "phase": nil},
				}})
				send(map[string]any{"jsonrpc": "2.0", "method": "turn/completed", "params": map[string]any{
					"threadId": threadID,
					"turn": map[string]any{"id": turnID, "status": "failed", "error": map[string]any{
						"codexErrorInfo": "contextWindowExceeded",
					}},
				}})
			case "approval":
				send(map[string]any{"jsonrpc": "2.0", "id": "srv-1", "method": "item/commandExecution/requestApproval",
					"params": map[string]any{
						"threadId": threadID, "turnId": turnID,
						"availableDecisions": []any{"accept", "decline"},
					}})
				answer, ok := next()
				if !ok {
					return 0
				}
				decision := ""
				if result, ok := answer["result"].(map[string]any); ok {
					decision, _ = result["decision"].(string)
				}
				send(map[string]any{"jsonrpc": "2.0", "method": "item/completed", "params": map[string]any{
					"threadId": threadID, "turnId": turnID,
					"item": map[string]any{"type": "agentMessage", "text": "decision=" + decision, "phase": "final_answer"},
				}})
				send(map[string]any{"jsonrpc": "2.0", "method": "turn/completed", "params": map[string]any{
					"threadId": threadID,
					"turn":     map[string]any{"id": turnID, "status": "completed"},
				}})
			case "hold":
				// Never complete: the run stays published until disposal.
			default:
				send(map[string]any{"jsonrpc": "2.0", "method": "item/completed", "params": map[string]any{
					"threadId": threadID, "turnId": turnID,
					"item": map[string]any{"type": "agentMessage", "text": "child done", "phase": "final_answer"},
				}})
				send(map[string]any{"jsonrpc": "2.0", "method": "turn/completed", "params": map[string]any{
					"threadId": threadID,
					"turn":     map[string]any{"id": turnID, "status": "completed"},
				}})
			}
		case "turn/interrupt":
			send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{}})
			send(map[string]any{"jsonrpc": "2.0", "method": "turn/completed", "params": map[string]any{
				"threadId": threadID,
				"turn":     map[string]any{"id": turnID, "status": "interrupted"},
			}})
		default:
			send(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32601, "message": "nope"}})
		}
	}
}

// ------------------------------------------------------------- wire harness

// wirePeer is one in-memory app-server peer: it reads the frames the wire
// writes and writes the frames the wire reads.
type wirePeer struct {
	mu      sync.Mutex
	toWire  *io.PipeWriter
	frames  []map[string]any
	changed chan struct{}
}

// newWirePeer builds a peer plus the wire endpoints.
func newWirePeer() (*wirePeer, *io.PipeReader, *io.PipeWriter) {
	wireIn, peerOut := io.Pipe()
	peerIn, wireOut := io.Pipe()
	peer := &wirePeer{toWire: peerOut, changed: make(chan struct{}, 1)}
	go func() {
		reader := bufio.NewReader(peerIn)
		for {
			line, err := reader.ReadString('\n')
			line = strings.TrimSpace(line)
			if line != "" {
				var frame map[string]any
				if json.Unmarshal([]byte(line), &frame) == nil {
					peer.mu.Lock()
					peer.frames = append(peer.frames, frame)
					peer.mu.Unlock()
					select {
					case peer.changed <- struct{}{}:
					default:
					}
				}
			}
			if err != nil {
				return
			}
		}
	}()
	return peer, wireIn, wireOut
}

// send writes one frame to the wire.
func (p *wirePeer) send(t *testing.T, frames ...map[string]any) {
	t.Helper()
	for _, frame := range frames {
		payload, err := json.Marshal(frame)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.toWire.Write(append(payload, '\n')); err != nil {
			t.Fatalf("write frame: %v", err)
		}
	}
}

// await returns the first frame matching the predicate.
func (p *wirePeer) await(t *testing.T, predicate func(map[string]any) bool) map[string]any {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		p.mu.Lock()
		for index, frame := range p.frames {
			if predicate(frame) {
				p.frames = append(p.frames[:index], p.frames[index+1:]...)
				p.mu.Unlock()
				return frame
			}
		}
		p.mu.Unlock()
		if time.Now().After(deadline) {
			t.Fatal("frame never arrived")
		}
		select {
		case <-p.changed:
		case <-time.After(5 * time.Millisecond):
		}
	}
}

// awaitMethod waits for one outbound request by method.
func (p *wirePeer) awaitMethod(t *testing.T, method string) map[string]any {
	t.Helper()
	return p.await(t, func(frame map[string]any) bool { return frame["method"] == method })
}

// noFrameWithin asserts no matching frame arrives in the window.
func (p *wirePeer) noFrameWithin(t *testing.T, window time.Duration, predicate func(map[string]any) bool) {
	t.Helper()
	time.Sleep(window)
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, frame := range p.frames {
		if predicate(frame) {
			t.Fatalf("unexpected frame %v", frame)
		}
	}
}

// startWire starts one wire over a fake peer.
func startWire(t *testing.T, mode subagentcodex.PermissionMode, model string) (*subagentcodex.CodexAppServerWire, *wirePeer) {
	t.Helper()
	peer, input, output := newWirePeer()
	wire := subagentcodex.NewCodexAppServerWire(input, output, mode, model, model != "")
	wire.Start()
	t.Cleanup(wire.Close)
	return wire, peer
}

// ---------------------------------------------------------------- task tests

// TestTextTaskAcceptsTextBlocksAndRejectsOthers covers the admission rules.
func TestTextTaskAcceptsTextBlocksAndRejectsOthers(t *testing.T) {
	texts, err := subagentcodex.TextTask([]llm.ContentBlock{llm.TextBlock("one"), llm.TextBlock("two")})
	if err != nil || len(texts) != 2 || texts[0] != "one" || texts[1] != "two" {
		t.Fatalf("texts = %v, %v", texts, err)
	}
	if _, err := subagentcodex.TextTask(nil); err == nil || !strings.Contains(err.Error(), "must contain only text blocks") {
		t.Fatalf("empty prompt error = %v", err)
	}
	if _, err := subagentcodex.TextTask([]llm.ContentBlock{{Type: llm.BlockImage}}); err == nil ||
		!strings.Contains(err.Error(), "must contain only text blocks") {
		t.Fatalf("non-text error = %v", err)
	}
	if _, err := subagentcodex.TextTask([]llm.ContentBlock{llm.TextBlock("   ")}); err == nil ||
		!strings.Contains(err.Error(), "must not be empty") {
		t.Fatalf("blank error = %v", err)
	}
}

// TestHandshakeSendsFixedPayloads proves the initialize / initialized /
// thread/start / turn/start payloads.
func TestHandshakeSendsFixedPayloads(t *testing.T) {
	wire, peer := startWire(t, subagentcodex.PermissionApproveForMe, "gpt-5-codex")
	done := make(chan error, 1)
	go func() {
		if err := wire.Initialize(context.Background()); err != nil {
			done <- err
			return
		}
		done <- wire.StartThread(context.Background(), "/workspace")
	}()

	initialize := peer.awaitMethod(t, "initialize")
	params := initialize["params"].(map[string]any)
	client := params["clientInfo"].(map[string]any)
	if client["name"] != "deepseek-harness" || client["title"] != "DeepSeek Harness" || client["version"] != "0.0.1" {
		t.Fatalf("clientInfo = %v", client)
	}
	capabilities := params["capabilities"].(map[string]any)
	if capabilities["experimentalApi"] != false || capabilities["requestAttestation"] != false {
		t.Fatalf("capabilities = %v", capabilities)
	}
	peer.send(t, map[string]any{"jsonrpc": "2.0", "id": initialize["id"], "result": map[string]any{}})
	initialized := peer.awaitMethod(t, "initialized")
	if _, ok := initialized["params"]; ok {
		t.Fatalf("initialized must omit params: %v", initialized)
	}

	threadStart := peer.awaitMethod(t, "thread/start")
	threadParams := threadStart["params"].(map[string]any)
	if threadParams["cwd"] != "/workspace" || threadParams["ephemeral"] != true || threadParams["model"] != "gpt-5-codex" {
		t.Fatalf("thread/start params = %v", threadParams)
	}
	if threadParams["approvalPolicy"] != "on-request" || threadParams["approvalsReviewer"] != "auto_review" ||
		threadParams["sandbox"] != "workspace-write" {
		t.Fatalf("thread/start permission params = %v", threadParams)
	}
	peer.send(t, map[string]any{"jsonrpc": "2.0", "id": threadStart["id"], "result": map[string]any{
		"thread": map[string]any{"id": "thread-1", "ephemeral": true},
	}})
	if err := <-done; err != nil {
		t.Fatalf("startup: %v", err)
	}

	turnDone := make(chan subagent.Result, 1)
	turnErr := make(chan error, 1)
	go func() {
		result, err := wire.RunTurn(context.Background(), []string{"hello"})
		turnDone <- result
		turnErr <- err
	}()
	turnStart := peer.awaitMethod(t, "turn/start")
	turnParams := turnStart["params"].(map[string]any)
	if turnParams["threadId"] != "thread-1" {
		t.Fatalf("turn/start threadId = %v", turnParams)
	}
	input := turnParams["input"].([]any)
	block := input[0].(map[string]any)
	if block["type"] != "text" || block["text"] != "hello" {
		t.Fatalf("turn/start input = %v", input)
	}
	if elements, ok := block["text_elements"].([]any); !ok || len(elements) != 0 {
		t.Fatalf("turn/start text_elements = %v", block["text_elements"])
	}
	peer.send(t, map[string]any{"jsonrpc": "2.0", "id": turnStart["id"], "result": map[string]any{
		"turn": map[string]any{"id": "turn-1"},
	}})
	peer.send(t, map[string]any{"jsonrpc": "2.0", "method": "item/completed", "params": map[string]any{
		"threadId": "thread-1", "turnId": "turn-1",
		"item": map[string]any{"type": "agentMessage", "text": "answer", "phase": "final_answer"},
	}})
	peer.send(t, map[string]any{"jsonrpc": "2.0", "method": "turn/completed", "params": map[string]any{
		"threadId": "thread-1", "turn": map[string]any{"id": "turn-1", "status": "completed"},
	}})
	if err := <-turnErr; err != nil {
		t.Fatalf("turn: %v", err)
	}
	result := <-turnDone
	if result.StopReason != subagent.StopCompleted || len(result.Output) != 1 || result.Output[0].Text != "answer" {
		t.Fatalf("result = %+v", result)
	}
}

// TestAnswerSelectionRanksPhases proves final > partial > unphased and that
// commentary is never selected.
func TestAnswerSelectionRanksPhases(t *testing.T) {
	cases := []struct {
		name   string
		items  []map[string]any
		expect string
	}{
		{
			name: "final wins over partial and unphased",
			items: []map[string]any{
				{"text": "unphased", "phase": nil},
				{"text": "partial", "phase": "partial_answer"},
				{"text": "final", "phase": "final_answer"},
			},
			expect: "final",
		},
		{
			name: "partial wins over unphased",
			items: []map[string]any{
				{"text": "unphased", "phase": nil},
				{"text": "partial", "phase": "partial_answer"},
			},
			expect: "partial",
		},
		{
			name:   "unphased is the fallback",
			items:  []map[string]any{{"text": "unphased", "phase": nil}},
			expect: "unphased",
		},
		{
			name:   "commentary never selected",
			items:  []map[string]any{{"text": "thinking", "phase": "commentary"}},
			expect: "",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			wire, peer := startWire(t, subagentcodex.PermissionNever, "")
			startThread(t, wire, peer)
			result, err := runTurn(t, wire, peer, testCase.items...)
			if testCase.expect == "" {
				if err == nil || !strings.Contains(err.Error(), "completed without an answer") {
					t.Fatalf("an answerless completion must fail: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("turn: %v", err)
			}
			if len(result.Output) != 1 || result.Output[0].Text != testCase.expect {
				t.Fatalf("output = %+v", result.Output)
			}
		})
	}
}

// startThread performs the handshake and thread creation for a wire test.
func startThread(t *testing.T, wire *subagentcodex.CodexAppServerWire, peer *wirePeer) {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		if err := wire.Initialize(context.Background()); err != nil {
			done <- err
			return
		}
		done <- wire.StartThread(context.Background(), "/workspace")
	}()
	initialize := peer.awaitMethod(t, "initialize")
	peer.send(t, map[string]any{"jsonrpc": "2.0", "id": initialize["id"], "result": map[string]any{}})
	peer.awaitMethod(t, "initialized")
	threadStart := peer.awaitMethod(t, "thread/start")
	peer.send(t, map[string]any{"jsonrpc": "2.0", "id": threadStart["id"], "result": map[string]any{
		"thread": map[string]any{"id": "thread-1", "ephemeral": true},
	}})
	if err := <-done; err != nil {
		t.Fatalf("startup: %v", err)
	}
}

// runTurn drives one turn whose items complete and then completes it.
func runTurn(t *testing.T, wire *subagentcodex.CodexAppServerWire, peer *wirePeer, items ...map[string]any) (subagent.Result, error) {
	t.Helper()
	type outcome struct {
		result subagent.Result
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := wire.RunTurn(context.Background(), []string{"do the task"})
		done <- outcome{result: result, err: err}
	}()
	turnStart := peer.awaitMethod(t, "turn/start")
	peer.send(t, map[string]any{"jsonrpc": "2.0", "id": turnStart["id"], "result": map[string]any{
		"turn": map[string]any{"id": "turn-1"},
	}})
	for _, item := range items {
		peer.send(t, map[string]any{"jsonrpc": "2.0", "method": "item/completed", "params": map[string]any{
			"threadId": "thread-1", "turnId": "turn-1",
			"item": map[string]any{"type": "agentMessage", "text": item["text"], "phase": item["phase"]},
		}})
	}
	peer.send(t, map[string]any{"jsonrpc": "2.0", "method": "turn/completed", "params": map[string]any{
		"threadId": "thread-1", "turn": map[string]any{"id": "turn-1", "status": "completed"},
	}})
	settled := <-done
	return settled.result, settled.err
}

// TestFailureCategoriesGroupsTerminalErrors proves the string and object error
// vocabularies keep their stop reasons and diagnostics.
func TestFailureCategoriesGroupsTerminalErrors(t *testing.T) {
	type want struct {
		stopReason subagent.StopReason
		category   string
		httpStatus int
	}
	cases := []struct {
		name  string
		error any
		want  want
	}{
		{"limit without tokens", "sessionBudgetExceeded", want{subagent.StopError, "limit", 0}},
		{"service", "serverOverloaded", want{subagent.StopError, "service", 0}},
		{"access policy", "cyberPolicy", want{subagent.StopError, "access-policy", 0}},
		{"product error", "badRequest", want{subagent.StopError, "product-error", 0}},
		{"context window maps to max tokens", "contextWindowExceeded", want{subagent.StopMaxTokens, "limit", 0}},
		{"unknown string", "someFutureCodexError", want{subagent.StopError, "unknown", 0}},
		{"transport with status", map[string]any{"httpConnectionFailed": map[string]any{"httpStatusCode": 502}},
			want{subagent.StopError, "transport", 502}},
		{"transport without status", map[string]any{"responseStreamDisconnected": map[string]any{}},
			want{subagent.StopError, "transport", 0}},
		{"non numeric status", map[string]any{"httpConnectionFailed": map[string]any{"httpStatusCode": "502"}},
			want{subagent.StopError, "transport", 0}},
		{"multi-key object", map[string]any{"httpConnectionFailed": map[string]any{}, "other": map[string]any{}},
			want{subagent.StopError, "unknown", 0}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			wire, peer := startWire(t, subagentcodex.PermissionNever, "")
			startThread(t, wire, peer)
			type outcome struct {
				result subagent.Result
				err    error
			}
			done := make(chan outcome, 1)
			go func() {
				result, err := wire.RunTurn(context.Background(), []string{"do the task"})
				done <- outcome{result, err}
			}()
			turnStart := peer.awaitMethod(t, "turn/start")
			peer.send(t, map[string]any{"jsonrpc": "2.0", "id": turnStart["id"], "result": map[string]any{
				"turn": map[string]any{"id": "turn-1"},
			}})
			peer.send(t, map[string]any{"jsonrpc": "2.0", "method": "turn/completed", "params": map[string]any{
				"threadId": "thread-1",
				"turn": map[string]any{"id": "turn-1", "status": "failed", "error": map[string]any{
					"codexErrorInfo": testCase.error,
				}},
			}})
			settled := <-done
			failure := wire.CollectFailure()
			if failure.Category != testCase.want.category {
				t.Fatalf("category = %q, want %q", failure.Category, testCase.want.category)
			}
			if testCase.want.httpStatus == 0 {
				if failure.HTTPStatus != nil {
					t.Fatalf("unexpected HTTP status %d", *failure.HTTPStatus)
				}
			} else if failure.HTTPStatus == nil || *failure.HTTPStatus != testCase.want.httpStatus {
				t.Fatalf("HTTP status = %v", failure.HTTPStatus)
			}
			if testCase.want.stopReason == subagent.StopMaxTokens {
				if settled.err != nil || settled.result.StopReason != subagent.StopMaxTokens {
					t.Fatalf("max-token outcome = %+v, %v", settled.result, settled.err)
				}
				return
			}
			if settled.err == nil {
				t.Fatal("a failed turn must reject")
			}
			if !strings.Contains(settled.err.Error(), "Codex turn ended with status failed: "+testCase.want.category) {
				t.Fatalf("error = %v", settled.err)
			}
		})
	}
}

// TestUnattendedRequestsAnswerWithoutAuthority proves all five request classes
// answer safely and record one fixed diagnostic fact.
func TestUnattendedRequestsAnswerWithoutAuthority(t *testing.T) {
	cases := []struct {
		method   string
		params   map[string]any
		expected map[string]any
		decision string
	}{
		{
			method:   "item/commandExecution/requestApproval",
			params:   map[string]any{"availableDecisions": []any{"accept", "decline"}},
			expected: map[string]any{"decision": "decline"},
			decision: "command approval",
		},
		{
			method:   "item/fileChange/requestApproval",
			params:   map[string]any{"availableDecisions": []any{"cancel", "decline"}},
			expected: map[string]any{"decision": "cancel"},
			decision: "file approval",
		},
		{
			method:   "item/permissions/requestApproval",
			params:   map[string]any{},
			expected: map[string]any{"permissions": map[string]any{}, "scope": "turn"},
			decision: "permission grant",
		},
		{
			method:   "item/tool/requestUserInput",
			params:   map[string]any{},
			expected: map[string]any{"answers": map[string]any{}},
			decision: "user input",
		},
		{
			method:   "mcpServer/elicitation/request",
			params:   map[string]any{"turnId": nil},
			expected: map[string]any{"action": "decline", "content": nil, "_meta": nil},
			decision: "MCP elicitation",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.method, func(t *testing.T) {
			wire, peer := startWire(t, subagentcodex.PermissionNever, "")
			startThread(t, wire, peer)
			type outcome struct {
				result subagent.Result
				err    error
			}
			done := make(chan outcome, 1)
			go func() {
				result, err := wire.RunTurn(context.Background(), []string{"do the task"})
				done <- outcome{result, err}
			}()
			turnStart := peer.awaitMethod(t, "turn/start")
			peer.send(t, map[string]any{"jsonrpc": "2.0", "id": turnStart["id"], "result": map[string]any{
				"turn": map[string]any{"id": "turn-1"},
			}})
			params := map[string]any{"threadId": "thread-1", "turnId": "turn-1"}
			for key, value := range testCase.params {
				params[key] = value
			}
			peer.send(t, map[string]any{"jsonrpc": "2.0", "id": "srv-1", "method": testCase.method, "params": params})
			answer := peer.await(t, func(frame map[string]any) bool { return frame["id"] == "srv-1" })
			result, _ := answer["result"].(map[string]any)
			for key, value := range testCase.expected {
				if fmt.Sprint(result[key]) != fmt.Sprint(value) {
					t.Fatalf("result[%s] = %v, want %v", key, result[key], value)
				}
			}
			peer.send(t, map[string]any{"jsonrpc": "2.0", "method": "item/completed", "params": map[string]any{
				"threadId": "thread-1", "turnId": "turn-1",
				"item": map[string]any{"type": "agentMessage", "text": "done", "phase": "final_answer"},
			}})
			peer.send(t, map[string]any{"jsonrpc": "2.0", "method": "turn/completed", "params": map[string]any{
				"threadId": "thread-1", "turn": map[string]any{"id": "turn-1", "status": "completed"},
			}})
			<-done
			diagnostic, ok := wire.CollectDiagnostic()
			if !ok || !strings.Contains(diagnostic, "request: "+testCase.decision) ||
				!strings.Contains(diagnostic, "mode: never") {
				t.Fatalf("diagnostic = %q", diagnostic)
			}
		})
	}
}

// TestInvalidShapesFailClosed covers the strict response validation.
func TestInvalidShapesFailClosed(t *testing.T) {
	t.Run("initialize result is not an object", func(t *testing.T) {
		wire, peer := startWire(t, subagentcodex.PermissionNever, "")
		done := make(chan error, 1)
		go func() { done <- wire.Initialize(context.Background()) }()
		initialize := peer.awaitMethod(t, "initialize")
		peer.send(t, map[string]any{"jsonrpc": "2.0", "id": initialize["id"], "result": "nope"})
		if err := <-done; err == nil || !strings.Contains(err.Error(), "invalid initialize response") {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("thread is not ephemeral", func(t *testing.T) {
		wire, peer := startWire(t, subagentcodex.PermissionNever, "")
		done := make(chan error, 1)
		go func() { done <- wire.StartThread(context.Background(), "/workspace") }()
		threadStart := peer.awaitMethod(t, "thread/start")
		peer.send(t, map[string]any{"jsonrpc": "2.0", "id": threadStart["id"], "result": map[string]any{
			"thread": map[string]any{"id": "thread-1", "ephemeral": false},
		}})
		if err := <-done; err == nil || !strings.Contains(err.Error(), "did not create an ephemeral thread") {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("turn response omits the turn id", func(t *testing.T) {
		wire, peer := startWire(t, subagentcodex.PermissionNever, "")
		done := make(chan error, 1)
		go func() {
			_, err := wire.RunTurn(context.Background(), []string{"task"})
			done <- err
		}()
		turnStart := peer.awaitMethod(t, "turn/start")
		peer.send(t, map[string]any{"jsonrpc": "2.0", "id": turnStart["id"], "result": map[string]any{
			"turn": map[string]any{},
		}})
		if err := <-done; err == nil || !strings.Contains(err.Error(), "turn/start turn id") {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("unknown notification phase fails the run", func(t *testing.T) {
		wire, peer := startWire(t, subagentcodex.PermissionNever, "")
		startThread(t, wire, peer)
		done := make(chan error, 1)
		go func() {
			_, err := wire.RunTurn(context.Background(), []string{"task"})
			done <- err
		}()
		turnStart := peer.awaitMethod(t, "turn/start")
		peer.send(t, map[string]any{"jsonrpc": "2.0", "id": turnStart["id"], "result": map[string]any{
			"turn": map[string]any{"id": "turn-1"},
		}})
		peer.send(t, map[string]any{"jsonrpc": "2.0", "method": "item/completed", "params": map[string]any{
			"threadId": "thread-1", "turnId": "turn-1",
			"item": map[string]any{"type": "agentMessage", "text": "x", "phase": "future_phase"},
		}})
		if err := <-done; err == nil || !strings.Contains(err.Error(), "unknown agent message phase") {
			t.Fatalf("error = %v", err)
		}
	})
}

// ------------------------------------------------------- lifecycle over pipes

// spawnRuntime mounts the real local subprocess service.
func spawnRuntime(t *testing.T) subprocess.Runtime {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { ctx.DisposeAll() })
	fiber, err := ctx.Plugin(subprocesslocal.Plugin{}, nil)
	if err != nil || fiber.State() != cordis.Active {
		t.Fatalf("mount subprocess-local: %v", err)
	}
	service, ok := cordis.Get(ctx, subprocess.Key)
	if !ok {
		t.Fatal("subprocess service is unavailable")
	}
	return service
}

// fakeCodex overrides the app-server argv with this test binary in its fake
// role.
func fakeCodex(t *testing.T, behavior string) func() {
	t.Helper()
	previous := subagentcodex.CodexAppServerArgv
	subagentcodex.CodexAppServerArgv = func() ([]string, error) {
		return []string{os.Args[0], "-test.run=TestFakeCodexAppServerMain"}, nil
	}
	t.Setenv("DSH_FAKE_CODEX", "1")
	t.Setenv("DSH_FAKE_CODEX_BEHAVIOR", behavior)
	return func() { subagentcodex.CodexAppServerArgv = previous }
}

// spec builds one run spec over the real subprocess service.
func spec(t *testing.T, service subprocess.Runtime, behavior string) subagentcodex.CodexRunSpec {
	t.Helper()
	restore := fakeCodex(t, behavior)
	t.Cleanup(restore)
	env := map[string]string{
		"DSH_FAKE_CODEX":          "1",
		"DSH_FAKE_CODEX_BEHAVIOR": behavior,
	}
	return subagentcodex.CodexRunSpec{
		Cwd:            t.TempDir(),
		PermissionMode: subagentcodex.PermissionNever,
		Env:            env,
		DisposeGraceMs: 500,
		Spawn:          service.Spawn,
	}
}

// request builds one start request with the given prompt.
func request(t *testing.T, prompt ...llm.ContentBlock) subagent.StartRequest {
	t.Helper()
	return subagent.StartRequest{
		Prompt: prompt,
		Signal: context.Background(),
	}
}

// TestStartCodexRunCompletesAndDisposesIsIdempotent drives the whole lifecycle
// through a real child process.
func TestStartCodexRunCompletesAndDisposesIsIdempotent(t *testing.T) {
	service := spawnRuntime(t)
	run, err := subagentcodex.StartCodexRun(request(t, llm.TextBlock("do it")), spec(t, service, "happy"))
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if run.ID == "" {
		t.Fatal("the run has no id")
	}
	result, err := run.Result.Wait(waitCtx(t))
	if err != nil {
		t.Fatalf("result: %v", err)
	}
	if result.StopReason != subagent.StopCompleted || len(result.Output) != 1 || result.Output[0].Text != "child done" {
		t.Fatalf("result = %+v", result)
	}
	if err := run.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	if err := run.Dispose(); err != nil {
		t.Fatalf("a repeated dispose must be idempotent: %v", err)
	}
}

// TestStartCodexRunMaxTokensCarriesDiagnostic proves the max-token path and
// its structured diagnostic.
func TestStartCodexRunMaxTokensCarriesDiagnostic(t *testing.T) {
	service := spawnRuntime(t)
	run, err := subagentcodex.StartCodexRun(request(t, llm.TextBlock("do it")), spec(t, service, "max-tokens"))
	if err != nil {
		t.Fatal(err)
	}
	defer run.Dispose()
	result, err := run.Result.Wait(waitCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	if result.StopReason != subagent.StopMaxTokens {
		t.Fatalf("stop = %q", result.StopReason)
	}
	if len(result.Output) != 1 || result.Output[0].Text != "partial" {
		t.Fatalf("output = %+v", result.Output)
	}
	if !strings.Contains(result.Diagnostic, "stage: turn; category: limit") {
		t.Fatalf("diagnostic = %q", result.Diagnostic)
	}
}

// TestStartCodexRunNoAnswerFailsClosed proves an empty completion is an error
// with safe facts.
func TestStartCodexRunNoAnswerFailsClosed(t *testing.T) {
	service := spawnRuntime(t)
	run, err := subagentcodex.StartCodexRun(request(t, llm.TextBlock("do it")), spec(t, service, "no-answer"))
	if err != nil {
		t.Fatal(err)
	}
	defer run.Dispose()
	result, err := run.Result.Wait(waitCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	if result.StopReason != subagent.StopError {
		t.Fatalf("stop = %q", result.StopReason)
	}
	if !strings.Contains(result.Diagnostic, "stage: turn; category: invalid-result") {
		t.Fatalf("diagnostic = %q", result.Diagnostic)
	}
}

// TestStartCodexRunAnswersUnattendedApproval proves the published run answers
// an approval request without granting it.
func TestStartCodexRunAnswersUnattendedApproval(t *testing.T) {
	service := spawnRuntime(t)
	run, err := subagentcodex.StartCodexRun(request(t, llm.TextBlock("do it")), spec(t, service, "approval"))
	if err != nil {
		t.Fatal(err)
	}
	defer run.Dispose()
	result, err := run.Result.Wait(waitCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Output) != 1 || result.Output[0].Text != "decision=decline" {
		t.Fatalf("output = %+v", result.Output)
	}
}

// TestStartCodexRunEarlyExitFailsStartup proves a child that dies before the
// handshake rejects with fixed initialize facts.
func TestStartCodexRunEarlyExitFailsStartup(t *testing.T) {
	service := spawnRuntime(t)
	_, err := subagentcodex.StartCodexRun(request(t, llm.TextBlock("do it")), spec(t, service, "exit-early"))
	if err == nil {
		t.Fatal("a child that never handshakes must reject")
	}
	if !strings.Contains(err.Error(), "stage: initialize") {
		t.Fatalf("error = %v", err)
	}
}

// TestStartCodexRunPreAbortedRejectsBeforeSpawn proves pre-acceptance
// cancellation costs no process.
func TestStartCodexRunPreAbortedRejectsBeforeSpawn(t *testing.T) {
	service := spawnRuntime(t)
	runSpec := spec(t, service, "happy")
	spawned := false
	spawn := runSpec.Spawn
	runSpec.Spawn = func(spec subprocess.SpawnSpec) (subprocess.Handle, error) {
		spawned = true
		return spawn(spec)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := subagentcodex.StartCodexRun(subagent.StartRequest{
		Prompt: []llm.ContentBlock{llm.TextBlock("do it")},
		Signal: ctx,
	}, runSpec)
	if err == nil || !strings.Contains(err.Error(), "aborted before app-server startup") {
		t.Fatalf("error = %v", err)
	}
	if spawned {
		t.Fatal("no process may start after cancellation")
	}
}

// TestStartCodexRunLocalCancelSettlesAborted proves local cancellation settles
// the result without waiting for the child.
func TestStartCodexRunLocalCancelSettlesAborted(t *testing.T) {
	service := spawnRuntime(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runSpec := spec(t, service, "hold")
	run, err := subagentcodex.StartCodexRun(subagent.StartRequest{
		Prompt: []llm.ContentBlock{llm.TextBlock("do it")},
		Signal: ctx,
	}, runSpec)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	cancel()
	result, err := run.Result.Wait(waitCtx(t))
	if err != nil {
		t.Fatalf("result: %v", err)
	}
	if result.StopReason != subagent.StopAborted {
		t.Fatalf("stop = %q", result.StopReason)
	}
	if err := run.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
}

// TestStartCodexRunRejectsUnusableCwd proves the workspace check precedes
// spawn.
func TestStartCodexRunRejectsUnusableCwd(t *testing.T) {
	service := spawnRuntime(t)
	runSpec := spec(t, service, "happy")
	runSpec.Cwd = "relative/path"
	_, err := subagentcodex.StartCodexRun(request(t, llm.TextBlock("do it")), runSpec)
	if err == nil {
		t.Fatal("a relative cwd must be rejected by the provider, not the spawn")
	}
}

// mountHost mounts the services the subagent runtime and this provider need.
func mountHost(t *testing.T, ctx cordis.Context) {
	t.Helper()
	for _, step := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{&session.Plugin{}, nil},
		{&sessionprojection.Plugin{}, nil},
		{&agent.Plugin{}, nil},
		{&systemprompt.Plugin{}, nil},
		{fslocal.Plugin{}, nil},
		{&workingdirectory.Plugin{}, map[string]any{"defaultDirectory": t.TempDir()}},
		{&subagent.Plugin{}, map[string]any{"maxDepth": 2, "maxActiveSubagents": 2}},
		{subprocesslocal.Plugin{}, nil},
	} {
		fiber, err := ctx.Plugin(step.plugin, step.config)
		if err != nil || fiber.State() != cordis.Active {
			detail := err
			if detail == nil && fiber != nil {
				detail = fiber.Error()
			}
			t.Fatalf("%s: %v", step.plugin.Name(), detail)
		}
	}
}

// waitCtx is a bounded wait context.
func waitCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// ------------------------------------------------------------ plugin surface

// TestPluginRegistersTheDocumentedProvider proves the loader row shape: the
// default provider name, no start capabilities, and no parent context.
func TestPluginRegistersTheDocumentedProvider(t *testing.T) {
	ctx := cordis.Root()
	t.Cleanup(func() { ctx.DisposeAll() })
	mountHost(t, ctx)
	fiber, err := ctx.Plugin(&subagentcodex.Plugin{}, nil)
	if err != nil || fiber.State() != cordis.Active {
		t.Fatalf("codex plugin: %v", err)
	}
	runtime, ok := cordis.Get(ctx, subagent.Key)
	if !ok {
		t.Fatal("subagents service is unavailable")
	}
	provider, ok := runtime.GetProvider("codex")
	if !ok {
		t.Fatal("the default provider name must be codex")
	}
	if provider.Name() != "codex" {
		t.Fatalf("provider name = %q", provider.Name())
	}
	capabilities := provider.Capabilities()
	if capabilities.AgentOptions || capabilities.AgentPreset || capabilities.OutputSchema || capabilities.DepthLimit {
		t.Fatalf("out-of-process capabilities = %+v", capabilities)
	}
	if provider.InheritsParentContext() {
		t.Fatal("an external child never inherits parent context")
	}
	if _, isStarter := provider.(subagent.ProviderStarter); !isStarter {
		t.Fatal("the provider must implement start")
	}
	// Unloading the plugin unregisters the provider.
	fiber.Dispose()
	if _, ok := runtime.GetProvider("codex"); ok {
		t.Fatal("the provider survived its plugin fiber")
	}
}

// TestPluginRejectsInvalidGrace proves config validation.
func TestPluginRejectsInvalidGrace(t *testing.T) {
	ctx := cordis.Root()
	t.Cleanup(func() { ctx.DisposeAll() })
	mountHost(t, ctx)
	fiber, err := ctx.Plugin(&subagentcodex.Plugin{}, map[string]any{"disposeGraceMs": 0})
	if err == nil && fiber.State() == cordis.Active {
		t.Fatal("a zero grace must be rejected")
	}
	if err != nil && !strings.Contains(err.Error(), "positive finite number") {
		t.Fatalf("error = %v", err)
	}
}

// TestErrorsCarryFixedSafeFacts proves the failure type keeps only provider
// facts.
func TestErrorsCarryFixedSafeFacts(t *testing.T) {
	err := subagentcodex.CodexStartupFailure(errors.New("secret detail"))
	var failure *subagentcodex.CodexRunFailure
	if !errors.As(err, &failure) {
		t.Fatalf("error type = %T", err)
	}
	if strings.Contains(err.Error(), "secret detail") {
		t.Fatalf("the message must not carry the original detail: %v", err)
	}
	if failure.Cause == nil {
		t.Fatal("the original failure must stay on the cause chain")
	}
}
