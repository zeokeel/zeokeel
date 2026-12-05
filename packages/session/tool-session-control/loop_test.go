// Port of the loop-driven half of DSH
// packages/session/tool-session-control/tests/tool-session-control.spec.ts:
// the recipient is a REAL Agent created by the mounted AgentLoop, so
// `target.whenIdle()` observes the delivery being consumed by a real turn.
//
// DSH's spec replaced its `sessionController` fake with `resolveAgent` over
// `ctx.agents.get`; here the same value is read from the harness directly,
// which is the only difference. Everything else — the tool, the inbox, the
// `agent/inbox/inserted` edge, the loop's turn and the session log — is real.

package toolsessioncontrol

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	sessioncontroller "github.com/zeokeel/zeokeel/packages/api/session-controller"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// loopEnv is one real-loop composition: the standard dependencies, the
// production AgentLoop, a scripted adapter and the `session_send_message` tool
// registered over the two spec fakes.
type loopEnv struct {
	t       *testing.T
	root    cordis.Context
	svc     *tools.ToolsService
	adapter *agentlooptestkit.MockAdapter
	caller  coreagent.Agent
	target  coreagent.Agent
	// inboxed receives every `agent/inbox/inserted` subject id; the listener
	// also runs the pending abort synchronously, exactly where DSH's spec
	// aborts (inside the event handler, before `steer` returns).
	inboxed chan session.SessionID
	// abort is invoked synchronously when the target's inbox accepts the
	// message; nil means "no abort".
	abort func()
	n     int
}

func newLoopEnv(t *testing.T, entries ...agentlooptestkit.ScriptEntry) *loopEnv {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(root, &agentlooptestkit.DependenciesOptions{WorkingDirectory: true}); err != nil {
		t.Fatal(err)
	}
	harness, err := agentlooptestkit.MountHarness(root)
	if err != nil {
		t.Fatal(err)
	}
	adapter := agentlooptestkit.NewMockAdapter(entries...)
	runtime, _ := cordis.Get(root, llm.Key)
	if _, err := runtime.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	options := &coreagent.AgentOptions{Provider: "mock", Model: "mock"}
	// DSH's fixture answers with the Session header's cwd regardless of the
	// disk; the port mounts the real working-directory owner, so the two
	// Sessions live in real (distinct) directories.
	senderRoot, targetRoot := t.TempDir(), t.TempDir()
	caller, err := harness.Create(session.SessionID("sender"), options, &session.SessionHeaderMeta{Cwd: senderRoot})
	if err != nil {
		t.Fatal(err)
	}
	target, err := harness.Create(session.SessionID("recipient"), options, &session.SessionHeaderMeta{Cwd: targetRoot})
	if err != nil {
		t.Fatal(err)
	}
	svc, _ := cordis.Get(root, tools.Key)
	env := &loopEnv{t: t, root: root, svc: svc, adapter: adapter, caller: caller, target: target, inboxed: make(chan session.SessionID, 8)}
	// DSH's spec listens on `agent/inbox/inserted`; the production loop emits
	// it from the inbox, so the port asserts the same edge.
	if _, err := coreagent.OnInboxInserted(root, func(payload coreagent.InboxInsertedPayload) error {
		select {
		case env.inboxed <- payload.Agent.ID():
		default:
		}
		if env.abort != nil && payload.Agent.ID() == target.ID() {
			env.abort()
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	controller := &fakeController{respond: func(session.SessionID) sessioncontroller.ApiSessionAgentResult {
		return sessioncontroller.ApiSessionAgentResult{Agent: target}
	}}
	if err := apply(root, bindings{controller: controller, registry: &fakeRegistry{}}); err != nil {
		t.Fatal(err)
	}
	return env
}

// call runs one tool call through the real ToolsService batch, attributed to
// the calling Agent.
func (e *loopEnv) call(signal context.Context, args any) tools.ToolExecutionResult {
	e.t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		e.t.Fatal(err)
	}
	e.n++
	input := tools.ToolBatchInput{
		Calls:  []llm.ContentBlock{{Type: "tool-call", ID: llm.ToolCallID(fmt.Sprintf("send-%d", e.n)), Name: ToolName, Arguments: string(raw)}},
		Signal: signal,
		Agent:  e.caller,
	}
	if input.Signal == nil {
		input.Signal = context.Background()
	}
	batch, err := e.svc.Execute(input)
	if err != nil {
		e.t.Fatal(err)
	}
	if len(batch.Results) != 1 {
		e.t.Fatalf("results = %+v", batch.Results)
	}
	return batch.Results[0].Result
}

// relayed is DSH's `agentMessages(target)`: the agent-message user events.
func (e *loopEnv) relayed() []llm.Message {
	e.t.Helper()
	out := []llm.Message{}
	for _, event := range e.target.Session().SnapshotEvents(0, -1) {
		if event.Type != session.EventUserMessage {
			continue
		}
		message, err := session.DecodeData[llm.Message](event)
		if err != nil {
			e.t.Fatal(err)
		}
		if message.Source.Kind == "agent-message" {
			out = append(out, message)
		}
	}
	return out
}

// waitForTurn waits for the target's `want`-th assistant message, then for the
// target to be idle: DSH's `await target.whenIdle()`.
func (e *loopEnv) waitForTurn(want int) []llm.Message {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for {
		out := []llm.Message{}
		for _, event := range e.target.Session().SnapshotEvents(0, -1) {
			if event.Type != session.EventAssistantMessage {
				continue
			}
			data, err := session.DecodeData[session.AssistantMessageData](event)
			if err != nil {
				e.t.Fatal(err)
			}
			out = append(out, data.Message)
		}
		if len(out) >= want {
			if err := e.target.WhenIdle(ctx); err != nil {
				e.t.Fatalf("target did not become idle: %v", err)
			}
			return out
		}
		select {
		case <-ctx.Done():
			e.t.Fatalf("the target produced %d assistant messages, want %d", len(out), want)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// TestTheDeliveredMessageDrivesTheTargetsRealTurn is DSH's `delivers to an
// ordinary Session in another directory under the real sender` with the real
// `target.whenIdle()`: the delivered message is claimed by the target's turn,
// the model answers, and the caller receives nothing.
func TestTheDeliveredMessageDrivesTheTargetsRealTurn(t *testing.T) {
	env := newLoopEnv(t, agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("received")))
	result := env.call(nil, map[string]any{
		"session_id": "recipient",
		"message":    "  Please review.\nKeep the context.  ",
		"sender":     "forged",
	})
	if result.IsError {
		t.Fatalf("%s", text(result))
	}
	assistants := env.waitForTurn(1)
	if len(assistants) != 1 || len(assistants[0].Content) != 1 || assistants[0].Content[0].Text != "received" {
		t.Fatalf("assistant messages = %+v", assistants)
	}
	messages := env.relayed()
	if len(messages) != 1 {
		t.Fatalf("relayed messages = %d", len(messages))
	}
	if len(messages[0].Content) != 2 || messages[0].Content[0].Text != "Session sender sent a message: " ||
		messages[0].Content[1].Text != "  Please review.\nKeep the context.  " {
		t.Fatalf("content = %+v", messages[0].Content)
	}
	if got, want := text(result), `{"message_id":"`+string(messages[0].ID)+`"}`; got != want {
		t.Fatalf("%q != %q", got, want)
	}
	if got, want := string(messages[0].Source.Raw), `{"kind":"agent-message","form":"relay","senderSessionId":"sender"}`; !sameJSON(t, got, want) {
		t.Fatalf("source = %s", got)
	}
	for _, event := range env.caller.Session().SnapshotEvents(0, -1) {
		if event.Type != session.EventUserMessage {
			continue
		}
		message, err := session.DecodeData[llm.Message](event)
		if err != nil {
			t.Fatal(err)
		}
		if message.Source.Kind == "agent-message" {
			t.Fatal("the caller received its own message")
		}
	}
	// The turn that consumed the relay was opened by the delivery, and the
	// model saw the relay text in its request history.
	requests := env.adapter.Requests()
	if len(requests) == 0 {
		t.Fatal("the target never called the model")
	}
	found := false
	for _, message := range requests[0].Messages {
		for _, block := range message.Content {
			if block.Type == llm.BlockText && block.Text == "  Please review.\nKeep the context.  " {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("the first request lacks the relayed text: %+v", requests[0].Messages)
	}
}

// TestCancellationAfterTheInboxAcceptedKeepsTheDelivery is DSH's `reports
// cancellation after acceptance without retracting the delivered message`
// with the production `agent/inbox/inserted` event rather than a spy: the
// abort lands as the inbox accepts, the message is still consumed by the
// target's turn, and the result reports ABORTED with no canonical value.
func TestCancellationAfterTheInboxAcceptedKeepsTheDelivery(t *testing.T) {
	env := newLoopEnv(t, agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("received")))
	signal, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	var once sync.Once
	env.abort = func() { once.Do(cancel) }
	result := env.call(signal, map[string]any{"session_id": "recipient", "message": "Hello"})
	assistants := env.waitForTurn(1)
	if len(assistants) != 1 {
		t.Fatalf("assistant messages = %d", len(assistants))
	}
	messages := env.relayed()
	if len(messages) != 1 {
		t.Fatalf("relayed messages = %d", len(messages))
	}
	if len(messages[0].Content) != 2 || messages[0].Content[0].Text != "Session sender sent a message: " ||
		messages[0].Content[1].Text != "Hello" {
		t.Fatalf("content = %+v", messages[0].Content)
	}
	if !result.IsError || info(result).Name != "AbortError" || info(result).Code != tools.ToolAborted {
		t.Fatalf("result = %+v %s", result.Error, text(result))
	}
	if got, want := text(result), "Error: tool call aborted"; got != want {
		t.Fatalf("%q != %q", got, want)
	}
	if len(result.Value) != 0 {
		t.Fatalf("value = %s", result.Value)
	}
}
