// Ports DSH packages/session/tool-session-control/tests/tool-session-control.spec.ts.
//
// The suite drives the tool through the real ToolsService batch over
// controller/registry fakes (the DSH spec's `ctx.provide` seams) and real
// Sessions; `Steer` appends the same `user/message` event the agent loop
// records for a delivered message.

package toolsessioncontrol

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	sessioncontroller "github.com/zeokeel/zeokeel/packages/api/session-controller"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/typert/protocol"
)

func mount(t *testing.T, root cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := root.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
		if err == nil {
			err = fmt.Errorf("%s did not activate", plugin.Name())
		}
	}
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	return fiber
}

// env is one mounted composition.
type env struct {
	t        *testing.T
	root     cordis.Context
	svc      *tools.ToolsService
	sessions *session.SessionStore
	n        int
}

// base mounts session, projections, the system prompt, tools and the native
// root, then registers the tool over the given fakes.
func base(t *testing.T, controller SessionController, registry WorkspaceRegistry) *env {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mount(t, root, session.Plugin{}, nil)
	mount(t, root, sessionprojection.Plugin{}, nil)
	mount(t, root, &systemprompt.Plugin{}, map[string]any{"includeHarnessIdentity": false})
	mount(t, root, &tools.Plugin{}, nil)
	mount(t, root, toolregistrynative.Plugin{}, nil)
	e := &env{t: t, root: root}
	e.svc, _ = cordis.Get(root, tools.Key)
	e.sessions, _ = cordis.Get(root, session.Key)
	if err := apply(root, bindings{controller: controller, registry: registry}); err != nil {
		t.Fatal(err)
	}
	return e
}

// agent builds a recording Agent over a real Session.
func (e *env) agent(id string) *recordingAgent {
	e.t.Helper()
	e.n++
	s, err := e.sessions.Create(e.root, session.SessionID(id), nil)
	if err != nil {
		e.t.Fatal(err)
	}
	return &recordingAgent{Stub: agenttest.WithSession(e.root, s)}
}

// call runs one tool call through the ToolsService.
func (e *env) call(signal context.Context, caller *recordingAgent, args any) tools.ToolExecutionResult {
	e.t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		e.t.Fatal(err)
	}
	e.n++
	id := llm.ToolCallID(fmt.Sprintf("call-%d", e.n))
	input := tools.ToolBatchInput{Calls: []llm.ContentBlock{{Type: "tool-call", ID: id, Name: ToolName, Arguments: string(raw)}}, Signal: signal}
	if input.Signal == nil {
		input.Signal = context.Background()
	}
	if caller != nil {
		input.Agent = caller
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

// text joins the model-facing text blocks of one result.
func text(result tools.ToolExecutionResult) string {
	var parts []string
	for _, block := range result.Content {
		if block.Type == llm.BlockText {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "")
}

// info is the structured error metadata of one result.
func info(result tools.ToolExecutionResult) tools.ToolErrorInfo {
	if result.Error == nil || result.Error.Info == nil {
		return tools.ToolErrorInfo{}
	}
	return *result.Error.Info
}

// recordingAgent is an Agent whose Steer records the delivery and appends the
// loop's `user/message` event.
type recordingAgent struct {
	*agenttest.Stub
	mu       sync.Mutex
	steered  []llm.Message
	failWith error
	onSteer  func()
}

func (a *recordingAgent) Steer(message llm.Message) error {
	a.mu.Lock()
	failWith := a.failWith
	hook := a.onSteer
	a.mu.Unlock()
	if hook != nil {
		hook()
	}
	if failWith != nil {
		return failWith
	}
	intent := &session.SurfaceIntent{SurfaceOp: session.AppendOp}
	if _, err := a.Session().Append(session.EventUserMessage, message, intent); err != nil {
		return err
	}
	a.mu.Lock()
	a.steered = append(a.steered, message)
	a.mu.Unlock()
	return nil
}

// messages returns the delivered messages.
func (a *recordingAgent) messages() []llm.Message {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]llm.Message{}, a.steered...)
}

// fail makes every Steer return err.
func (a *recordingAgent) fail(err error) {
	a.mu.Lock()
	a.failWith = err
	a.mu.Unlock()
}

// on makes every Steer run hook first.
func (a *recordingAgent) on(hook func()) {
	a.mu.Lock()
	a.onSteer = hook
	a.mu.Unlock()
}

// agentMessages returns the relayed agent-message payloads of one Session.
func agentMessages(t *testing.T, a *recordingAgent) []llm.Message {
	t.Helper()
	var out []llm.Message
	for _, event := range a.Session().Events() {
		if event.Type != session.EventUserMessage {
			continue
		}
		decoded, err := session.DecodeData[llm.Message](event)
		if err != nil {
			t.Fatalf("user/message payload: %v", err)
		}
		if decoded.Source.Kind == "agent-message" {
			out = append(out, decoded)
		}
	}
	return out
}

// fakeController is the `sessionController` fake: it records the ids resolved
// and answers through respond.
type fakeController struct {
	mu      sync.Mutex
	calls   []session.SessionID
	respond func(id session.SessionID) sessioncontroller.ApiSessionAgentResult
}

func (f *fakeController) ResolveAgent(id session.SessionID) sessioncontroller.ApiSessionAgentResult {
	f.mu.Lock()
	f.calls = append(f.calls, id)
	respond := f.respond
	f.mu.Unlock()
	if respond == nil {
		return sessioncontroller.ApiSessionAgentResult{Error: protocol.NewRemoteError("session/not-found", fmt.Sprintf("session %q not found", id), map[string]any{"sessionId": string(id)})}
	}
	return respond(id)
}

func (f *fakeController) Calls() []session.SessionID {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]session.SessionID{}, f.calls...)
}

// fakeRegistry is the `workspaceRegistry` fake.
type fakeRegistry struct {
	mu       sync.Mutex
	archived []session.SessionID
}

func (f *fakeRegistry) ArchivedSessionIDs() []session.SessionID {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]session.SessionID{}, f.archived...)
}

func (f *fakeRegistry) archive(id session.SessionID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.archived = append(f.archived, id)
}

func (f *fakeRegistry) clear() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.archived = nil
}

func TestDeliversToAnOrdinarySessionUnderTheRealSender(t *testing.T) {
	controller, registry := &fakeController{}, &fakeRegistry{}
	e := base(t, controller, registry)
	caller, target := e.agent("sender"), e.agent("recipient")
	controller.respond = func(session.SessionID) sessioncontroller.ApiSessionAgentResult {
		return sessioncontroller.ApiSessionAgentResult{Agent: target}
	}
	result := e.call(nil, caller, map[string]any{
		"session_id": "recipient",
		"message":    "  Please review.\nKeep the context.  ",
		"sender":     "forged",
	})
	if result.IsError {
		t.Fatalf("%s", text(result))
	}
	calls := controller.Calls()
	if len(calls) != 1 || calls[0] != session.SessionID("recipient") {
		t.Fatalf("calls = %v", calls)
	}
	messages := target.messages()
	if len(messages) != 1 {
		t.Fatalf("delivered = %d", len(messages))
	}
	message := messages[0]
	if message.Source.Kind != "agent-message" {
		t.Fatalf("source = %+v", message.Source)
	}
	if got, want := string(message.Source.Raw), `{"form":"relay","kind":"agent-message","senderSessionId":"sender"}`; !sameJSON(t, got, want) {
		t.Fatalf("source = %s", got)
	}
	if len(message.Content) != 2 || message.Content[0].Text != "Session sender sent a message: " ||
		message.Content[1].Text != "  Please review.\nKeep the context.  " {
		t.Fatalf("%+v", message.Content)
	}
	if got, want := text(result), `{"message_id":"`+string(message.ID)+`"}`; got != want {
		t.Fatalf("%q != %q", got, want)
	}
	if len(agentMessages(t, caller)) != 0 {
		t.Fatal("the caller received its own message")
	}
}

func TestRejectsABlankMessageBeforeActivation(t *testing.T) {
	for _, message := range []string{"", " ", "\t\n"} {
		controller, registry := &fakeController{}, &fakeRegistry{}
		e := base(t, controller, registry)
		caller := e.agent("sender")
		result := e.call(nil, caller, map[string]any{"session_id": "recipient", "message": message})
		if !result.IsError || info(result).Name != "ToolArgsError" || info(result).Code != "INVALID_ARGS" {
			t.Fatalf("%q: %s %+v", message, text(result), info(result))
		}
		if len(controller.Calls()) != 0 {
			t.Fatalf("%q: resolveAgent was called", message)
		}
	}
}

func TestRequiresACallingAgentAndRefusesToMessageItself(t *testing.T) {
	controller, registry := &fakeController{}, &fakeRegistry{}
	e := base(t, controller, registry)
	caller := e.agent("sender")
	if result := e.call(nil, nil, map[string]any{"session_id": "recipient", "message": "Hello"}); !result.IsError ||
		info(result).Name != "ToolContextUnavailableError" || info(result).Code != "TOOL_CONTEXT_UNAVAILABLE" {
		t.Fatalf("%s %+v", text(result), info(result))
	}
	if result := e.call(nil, caller, map[string]any{"session_id": "sender", "message": "Hello"}); !result.IsError ||
		info(result).Name != "SessionMessageError" || info(result).Code != CodeSelf {
		t.Fatalf("%s %+v", text(result), info(result))
	}
	if len(controller.Calls()) != 0 {
		t.Fatal("resolveAgent was called")
	}
}

func TestRejectsArchivedTargetsBeforeActivationAndAfterAnActivationWait(t *testing.T) {
	controller, registry := &fakeController{}, &fakeRegistry{}
	e := base(t, controller, registry)
	caller, target := e.agent("sender"), e.agent("recipient")
	registry.archive("recipient")
	result := e.call(nil, caller, map[string]any{"session_id": "recipient", "message": "Hello"})
	if !result.IsError || info(result).Code != CodeArchived {
		t.Fatalf("%s %+v", text(result), info(result))
	}
	if len(controller.Calls()) != 0 {
		t.Fatal("resolveAgent was called for an archived target")
	}

	registry.clear()
	controller.respond = func(session.SessionID) sessioncontroller.ApiSessionAgentResult {
		registry.archive("recipient")
		return sessioncontroller.ApiSessionAgentResult{Agent: target}
	}
	result = e.call(nil, caller, map[string]any{"session_id": "recipient", "message": "Hello"})
	if !result.IsError || info(result).Code != CodeArchived {
		t.Fatalf("%s %+v", text(result), info(result))
	}
	if len(target.messages()) != 0 {
		t.Fatal("an archived target received the message")
	}
}

func TestReportsSubagentTargetsAsUnavailableAndKeepsOtherControllerFailures(t *testing.T) {
	controller, registry := &fakeController{}, &fakeRegistry{}
	e := base(t, controller, registry)
	caller := e.agent("sender")
	controller.respond = func(session.SessionID) sessioncontroller.ApiSessionAgentResult {
		return sessioncontroller.ApiSessionAgentResult{Error: protocol.NewRemoteError(
			"session/agent-busy", `session "child" is owned by subagent routing`,
			map[string]any{"reason": "use subagent delivery for this child session"})}
	}
	subagent := e.call(nil, caller, map[string]any{"session_id": "child", "message": "Hello"})
	if !subagent.IsError || info(subagent).Name != "SessionMessageError" || info(subagent).Code != CodeSubagentOwned {
		t.Fatalf("%s %+v", text(subagent), info(subagent))
	}
	if got, want := text(subagent), `Error: session "child" is not available to session_send_message`; got != want {
		t.Fatalf("%q != %q", got, want)
	}
	controller.respond = nil
	missing := e.call(nil, caller, map[string]any{"session_id": "missing", "message": "Hello"})
	if !missing.IsError || info(missing).Code != "session/not-found" {
		t.Fatalf("%s %+v", text(missing), info(missing))
	}
}

func TestStopsWaitingAtCancellationAndNeverDeliversAfterActivation(t *testing.T) {
	controller, registry := &fakeController{}, &fakeRegistry{}
	e := base(t, controller, registry)
	caller, target := e.agent("sender"), e.agent("recipient")
	activation := make(chan sessioncontroller.ApiSessionAgentResult, 1)
	resolved := make(chan struct{})
	controller.respond = func(session.SessionID) sessioncontroller.ApiSessionAgentResult {
		close(resolved)
		return <-activation
	}
	signal, cancel := context.WithCancel(context.Background())
	done := make(chan tools.ToolExecutionResult, 1)
	go func() { done <- e.call(signal, caller, map[string]any{"session_id": "recipient", "message": "Hello"}) }()
	<-resolved
	cancel()
	result := <-done
	if !result.IsError || info(result).Name != "AbortError" || info(result).Code != tools.ToolAborted {
		t.Fatalf("%s %+v", text(result), info(result))
	}
	activation <- sessioncontroller.ApiSessionAgentResult{Agent: target}
	if len(target.messages()) != 0 {
		t.Fatal("a message was delivered after cancellation")
	}
}

func TestReportsAnInboxWriteFailure(t *testing.T) {
	controller, registry := &fakeController{}, &fakeRegistry{}
	e := base(t, controller, registry)
	caller, target := e.agent("sender"), e.agent("recipient")
	controller.respond = func(session.SessionID) sessioncontroller.ApiSessionAgentResult {
		return sessioncontroller.ApiSessionAgentResult{Agent: target}
	}
	target.fail(errors.New("inbox write failed"))
	result := e.call(nil, caller, map[string]any{"session_id": "recipient", "message": "Hello"})
	if !result.IsError || result.Error == nil || result.Error.Message != "inbox write failed" {
		t.Fatalf("%s %+v", text(result), result.Error)
	}
}

func TestReportsCancellationAfterAcceptanceWithoutRetractingTheDelivery(t *testing.T) {
	controller, registry := &fakeController{}, &fakeRegistry{}
	e := base(t, controller, registry)
	caller, target := e.agent("sender"), e.agent("recipient")
	controller.respond = func(session.SessionID) sessioncontroller.ApiSessionAgentResult {
		return sessioncontroller.ApiSessionAgentResult{Agent: target}
	}
	signal, cancel := context.WithCancel(context.Background())
	target.on(func() { cancel() })
	result := e.call(signal, caller, map[string]any{"session_id": "recipient", "message": "Hello"})
	messages := target.messages()
	if len(messages) != 1 {
		t.Fatalf("delivered = %d", len(messages))
	}
	if messages[0].Content[0].Text != "Session sender sent a message: " || messages[0].Content[1].Text != "Hello" {
		t.Fatalf("%+v", messages[0].Content)
	}
	if !result.IsError || info(result).Name != "AbortError" || info(result).Code != tools.ToolAborted {
		t.Fatalf("%s %+v", text(result), info(result))
	}
	if got, want := text(result), "Error: tool call aborted"; got != want {
		t.Fatalf("%q != %q", got, want)
	}
	if len(result.Value) != 0 {
		t.Fatalf("value = %s", result.Value)
	}
}

func TestKeepsThePureHostPresentationAndRemovesTheToolOnUnload(t *testing.T) {
	controller, registry := &fakeController{}, &fakeRegistry{}
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mount(t, root, session.Plugin{}, nil)
	mount(t, root, sessionprojection.Plugin{}, nil)
	mount(t, root, &systemprompt.Plugin{}, map[string]any{"includeHarnessIdentity": false})
	mount(t, root, &tools.Plugin{}, nil)
	mount(t, root, toolregistrynative.Plugin{}, nil)
	if err := apply(root, bindings{controller: controller, registry: registry}); err != nil {
		t.Fatal(err)
	}
	svc, _ := cordis.Get(root, tools.Key)
	definition, err := svc.Get(ToolName, nil)
	if err != nil || definition == nil {
		t.Fatalf("%v", err)
	}
	view := definition.PresentCall(json.RawMessage(`{"session_id":"recipient","message":"Review this"}`))
	encoded, _ := json.Marshal(view)
	if got, want := string(encoded), `{"card":"generic","title":"Send message","kind":"other","rawInput":"recipient","content":[{"type":"text","text":"Review this"}]}`; !sameJSON(t, got, want) {
		t.Fatalf("%s != %s", got, want)
	}
	var parameters struct {
		Properties map[string]any `json:"properties"`
		Required   []string       `json:"required"`
	}
	if err := json.Unmarshal(definition.Parameters, &parameters); err != nil {
		t.Fatal(err)
	}
	if len(parameters.Properties) != 2 {
		t.Fatalf("properties = %v", parameters.Properties)
	}
	if strings.Join(parameters.Required, ",") != "session_id,message" {
		t.Fatalf("required = %v", parameters.Required)
	}
}

func TestPluginRequiresTheControllerAndWorkspaceServices(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mount(t, root, session.Plugin{}, nil)
	mount(t, root, sessionprojection.Plugin{}, nil)
	mount(t, root, &systemprompt.Plugin{}, map[string]any{"includeHarnessIdentity": false})
	mount(t, root, &tools.Plugin{}, nil)
	mount(t, root, toolregistrynative.Plugin{}, nil)
	fiber, err := root.Plugin(&Plugin{}, nil)
	if err == nil && fiber.State() == cordis.Active {
		t.Fatal("the plugin activated without ctx.sessionController and ctx.workspaceRegistry")
	}
}

// sameJSON compares two JSON documents semantically.
func sameJSON(t *testing.T, got, want string) bool {
	t.Helper()
	var left, right any
	if err := json.Unmarshal([]byte(got), &left); err != nil {
		t.Fatalf("%s: %v", got, err)
	}
	if err := json.Unmarshal([]byte(want), &right); err != nil {
		t.Fatalf("%s: %v", want, err)
	}
	leftJSON, _ := json.Marshal(left)
	rightJSON, _ := json.Marshal(right)
	return string(leftJSON) == string(rightJSON)
}
