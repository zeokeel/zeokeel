// Ports of the system-input approval cases of DSH
// packages/experimental/cua-macos/tests/provider-lifecycle.spec.ts.

package cuamacos

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/experimental/cua"
	userquestions "github.com/zeokeel/zeokeel/packages/interaction/user-questions"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	tooltestkit "github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
)

func hoverTarget() map[string]any {
	return map[string]any{"appHandle": "app-one", "snapshotId": "snapshot", "elementId": "0"}
}

func physicalHover() map[string]any { return with(hoverTarget(), "useSystemInput", true) }

// with copies params with one more field.
func with(params map[string]any, key string, value any) map[string]any {
	out := map[string]any{key: value}
	for k, v := range params {
		if k != key {
			out[k] = v
		}
	}
	return out
}

// jsonSame compares two values by their JSON encoding.
func jsonSame(left, right any) bool {
	a, _ := json.Marshal(left)
	b, _ := json.Marshal(right)
	var x, y any
	_ = json.Unmarshal(a, &x)
	_ = json.Unmarshal(b, &y)
	return reflect.DeepEqual(x, y)
}

func jsonUnmarshal(text string, out any) error { return json.Unmarshal([]byte(text), out) }

const systemInputQuestion = "cua-system-input"

func approvedInput() userAnswer {
	return userAnswer{Answers: []userquestions.AskUserQuestionAnswerItem{{ID: systemInputQuestion, Selected: []string{"Allow for this session"}}}}
}

func deniedInput() userAnswer {
	return userAnswer{Answers: []userquestions.AskUserQuestionAnswerItem{{ID: systemInputQuestion, Selected: []string{"Deny"}}}}
}

// askFunc answers one system-input question (DSH `ask`).
type askFunc func(c context.Context) (userAnswer, error)

// hoverFixtureT is DSH `hoverFixture`.
type hoverFixtureT struct {
	*providerFixture
	mu        sync.Mutex
	queue     []askFunc
	fallback  askFunc
	asks      int
	appAsks   int
	questions *cordis.Fiber
	calls     int
}

func (h *hoverFixtureT) nextAsk(answer askFunc) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.queue = append(h.queue, answer)
}

func (h *hoverFixtureT) askCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.asks
}

func (h *hoverFixtureT) appAskCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.appAsks
}

func newHoverFixture(t *testing.T, requireApproval bool) *hoverFixtureT {
	t.Helper()
	return newHoverFixtureWith(t, map[string]any{"requireSystemInputApproval": requireApproval})
}

func newHoverFixtureWith(t *testing.T, overrides map[string]any) *hoverFixtureT {
	t.Helper()
	f := setupProvider(t, overrides)
	f.thinkingTurn()
	h := &hoverFixtureT{providerFixture: f, fallback: func(context.Context) (userAnswer, error) { return approvedInput(), nil }}
	questions, err := f.ctx.Plugin(&userquestions.Plugin{}, nil)
	if err != nil || questions.State() != cordis.Active {
		t.Fatalf("user questions: %v", err)
	}
	h.questions = questions
	_, err = userquestions.OnRequest(f.ctx, func(c context.Context, request userquestions.AskUserQuestionRequestEvent, _ func() (userAnswer, error)) (userAnswer, error) {
		if len(request.Questions) > 0 && request.Questions[0].ID == systemInputQuestion {
			h.mu.Lock()
			h.asks++
			answer := h.fallback
			if len(h.queue) > 0 {
				answer, h.queue = h.queue[0], h.queue[1:]
			}
			h.mu.Unlock()
			return answer(c)
		}
		h.mu.Lock()
		h.appAsks++
		h.mu.Unlock()
		return accessAnswer("Allow for this session"), nil
	})
	mustDo(t, err)
	h.selectFor(f.agent)
	f.native.clear()
	return h
}

// selectFor is DSH `select(agent)`.
func (h *hoverFixtureT) selectFor(agent coreagent.Agent) {
	h.t.Helper()
	h.native.resolve(map[string]any{"appHandle": "app-one", "name": "Fixture", "running": true,
		"authorization": map[string]any{"id": strings.Repeat("a", 64), "name": "Fixture", "persistable": false}})
	if result := h.call(agent, "getApp", map[string]any{"selector": "Fixture"}); result.IsError {
		h.t.Fatalf("select: %s", contentText(result))
	}
}

// call is DSH `call(agent, method, params)`.
func (h *hoverFixtureT) call(agent coreagent.Agent, method string, params map[string]any) tools.ToolExecutionResult {
	h.t.Helper()
	h.mu.Lock()
	h.calls++
	id := h.calls
	h.mu.Unlock()
	arguments, _ := json.Marshal(map[string]any{"method": method, "params": params})
	result, err := tooltestkit.ExecuteToolFixture(h.ctx, tools.ToolExecutionInput{
		CallID: llm.ToolCallID(fmt.Sprintf("hover-%d", id)), Name: "cua", Arguments: arguments, Agent: agent, Signal: context.Background(),
	})
	mustDo(h.t, err)
	return result
}

// lastCall is the last native request, or a zero call.
func (n *fakeNative) lastCall() nativeCall {
	calls := n.recorded()
	if len(calls) == 0 {
		return nativeCall{}
	}
	return calls[len(calls)-1]
}

func expectLast(t *testing.T, n *fakeNative, method string, params map[string]any) {
	t.Helper()
	last := n.lastCall()
	if last.method != method || !jsonSame(last.params, params) {
		t.Fatalf("last native call %s %v, want %s %v", last.method, last.params, method, params)
	}
}

func dispatched() nativeAnswer {
	return func(string, map[string]any) (any, error) { return map[string]any{"dispatched": true}, nil }
}

func hoverAnswer() nativeAnswer {
	return func(_ string, params map[string]any) (any, error) {
		physical := params["useSystemInput"] == true
		route := "accessibility"
		if physical {
			route = "system-pointer"
		}
		return map[string]any{"dispatched": true, "hoverRoute": route, "systemPointerMoved": physical}, nil
	}
}

func TestRequiresAnExplicitSystemPointerRequestOnEveryMoveAndAsksOnlyOncePerSession(t *testing.T) {
	h := newHoverFixture(t, true)
	h.native.next(func(string, map[string]any) (any, error) {
		return nil, &wireFailure{"HOVER_UNAVAILABLE", "No AX alternate UI at this target"}
	})
	if result := h.execute("mouseMove", hoverTarget()); !strings.Contains(contentText(result), "HOVER_UNAVAILABLE") {
		t.Fatalf("hover: %s", contentText(result))
	}
	if h.askCount() != 0 {
		t.Fatal("an accessibility move asked for system input")
	}
	h.native.setFallback(hoverAnswer())
	entered, answer := newGate(), newGate()
	t.Cleanup(answer.open)
	h.nextAsk(func(context.Context) (userAnswer, error) { entered.open(); answer.wait(); return approvedInput(), nil })
	var first tools.ToolExecutionResult
	pending := async(func() { first = h.execute("mouseMove", physicalHover()) })
	waitGate(t, entered, "the system-input question")
	if got := len(h.native.recorded()); got != 1 {
		t.Fatalf("native calls while asking: %d", got)
	}
	if result := h.execute("mouseMove", physicalHover()); !strings.Contains(contentText(result), "SYSTEM_INPUT_PENDING") {
		t.Fatalf("concurrent move: %s", contentText(result))
	}
	answer.open()
	<-pending
	if first.IsError {
		t.Fatalf("approved move: %s", contentText(first))
	}
	for _, row := range []struct {
		params   map[string]any
		physical bool
	}{{hoverTarget(), false}, {with(hoverTarget(), "useSystemInput", false), false}, {physicalHover(), true}} {
		if result := h.execute("mouseMove", row.params); result.IsError {
			t.Fatalf("move: %s", contentText(result))
		}
		expectLast(t, h.native, "mouseMove", with(hoverTarget(), "useSystemInput", row.physical))
	}
	if calls := h.native.recorded(); !jsonSame(calls[1].params, physicalHover()) {
		t.Fatalf("approved dispatch: %v", calls[1].params)
	}
	if h.askCount() != 1 {
		t.Fatalf("asked %d times", h.askCount())
	}
}

func TestSharesTheSystemInputDecisionForASystemButtonWithPointerMovement(t *testing.T) {
	for _, allow := range []bool{true, false} {
		t.Run(fmt.Sprint(allow), func(t *testing.T) {
			h := newHoverFixture(t, true)
			h.native.setFallback(func(method string, params map[string]any) (any, error) {
				if method == "mouseMove" {
					return hoverAnswer()(method, params)
				}
				return map[string]any{"dispatched": true}, nil
			})
			target := map[string]any{"appHandle": "app-one", "windowId": "7", "mouseButton": "left", "direction": "down"}
			for _, params := range []map[string]any{target, with(target, "useSystemInput", false)} {
				if result := h.execute("toggleMouse", params); result.IsError {
					t.Fatalf("window button: %s", contentText(result))
				}
				if last := h.native.lastCall(); !jsonSame(last.params, target) {
					t.Fatalf("window button params: %v", last.params)
				}
			}
			if h.askCount() != 0 {
				t.Fatal("a window button asked for system input")
			}
			asked, answer := newGate(), newGate()
			t.Cleanup(answer.open)
			h.nextAsk(func(context.Context) (userAnswer, error) {
				asked.open()
				answer.wait()
				if allow {
					return approvedInput(), nil
				}
				return deniedInput(), nil
			})
			h.native.clear()
			var down tools.ToolExecutionResult
			pending := async(func() { down = h.execute("toggleMouse", with(target, "useSystemInput", true)) })
			waitGate(t, asked, "the system-input question")
			if got := len(h.native.recorded()); got != 0 {
				t.Fatalf("dispatched before the answer: %d", got)
			}
			answer.open()
			<-pending
			results := []tools.ToolExecutionResult{down, h.execute("mouseMove", physicalHover()),
				h.execute("toggleMouse", with(with(target, "direction", "up"), "useSystemInput", true))}
			if allow {
				for _, result := range results {
					if result.IsError {
						t.Fatalf("result: %s", contentText(result))
					}
				}
				var routes [][2]any
				for _, call := range h.native.recorded() {
					routes = append(routes, [2]any{call.method, call.params["useSystemInput"]})
				}
				if !jsonSame(routes, [][2]any{{"toggleMouse", true}, {"mouseMove", true}, {"toggleMouse", nil}}) {
					t.Fatalf("routes: %v", routes)
				}
				mustDo(t, h.agent.Cancel(session.AgentCancelCause{Kind: "user"}, nil))
				mustDo(t, h.agent.WhenIdle(context.Background()))
				released := false
				for _, call := range h.native.cleanupCalls() {
					released = released || (call.method == "releaseHeldInputs" && jsonSame(call.params, map[string]any{}))
				}
				if !released {
					t.Fatalf("cleanup: %v", h.native.cleanupCalls())
				}
			} else {
				for _, result := range results[:2] {
					if !strings.Contains(contentText(result), "SYSTEM_INPUT_DENIED") {
						t.Fatalf("denied: %s", contentText(result))
					}
				}
				if results[2].IsError {
					t.Fatalf("release: %s", contentText(results[2]))
				}
				if methods := methodsOf(h.native.recorded()); !reflect.DeepEqual(methods, []string{"toggleMouse"}) {
					t.Fatalf("native methods: %v", methods)
				}
			}
			if h.askCount() != 1 {
				t.Fatalf("asked %d times", h.askCount())
			}
		})
	}
}

func TestAsksBeforeASystemDragAndSharesTheSessionDecisionWithHover(t *testing.T) {
	for _, allow := range []bool{true, false} {
		t.Run(fmt.Sprint(allow), func(t *testing.T) {
			h := newHoverFixture(t, true)
			target := map[string]any{"appHandle": "app-one", "windowId": "7", "relative": true, "fromX": 100, "fromY": 200, "toX": 300, "toY": 400}
			h.native.resolve(map[string]any{"appHandle": "app-one", "windowId": nil, "snapshotId": "s", "tree": "", "truncated": false,
				"windows": []any{map[string]any{"windowId": "7", "appName": "Fixture", "title": "", "bounds": map[string]any{"x": 2, "y": 3, "width": 1, "height": 1}, "isOnScreen": true, "onCurrentSpace": true}}})
			h.execute("getState", map[string]any{"appHandle": "app-one"})
			if !allow {
				h.fallback = func(context.Context) (userAnswer, error) { return deniedInput(), nil }
			}
			h.native.clear()
			h.native.setFallback(func(method string, params map[string]any) (any, error) {
				if method == "mouseMove" {
					return hoverAnswer()(method, params)
				}
				return map[string]any{"dispatched": true}, nil
			})
			drag := h.execute("drag", with(target, "useSystemInput", true))
			hover := h.execute("mouseMove", physicalHover())
			if h.askCount() != 1 {
				t.Fatalf("asked %d times", h.askCount())
			}
			if allow {
				if drag.IsError || hover.IsError {
					t.Fatalf("drag %s hover %s", contentText(drag), contentText(hover))
				}
				var routes [][2]any
				for _, call := range h.native.recorded() {
					routes = append(routes, [2]any{call.method, call.params["useSystemInput"]})
				}
				if !jsonSame(routes, [][2]any{{"drag", true}, {"mouseMove", true}}) {
					t.Fatalf("routes: %v", routes)
				}
			} else {
				for _, result := range []tools.ToolExecutionResult{drag, hover} {
					if !strings.Contains(contentText(result), "SYSTEM_INPUT_DENIED") {
						t.Fatalf("denied: %s", contentText(result))
					}
				}
				if got := len(h.native.recorded()); got != 0 {
					t.Fatalf("native calls: %d", got)
				}
			}
			for _, params := range []map[string]any{target, with(target, "useSystemInput", false)} {
				if result := h.execute("drag", params); result.IsError {
					t.Fatalf("window drag: %s", contentText(result))
				}
				if _, ok := h.native.lastCall().params["useSystemInput"]; ok {
					t.Fatalf("window drag params: %v", h.native.lastCall().params)
				}
			}
			if h.askCount() != 1 {
				t.Fatalf("asked %d times", h.askCount())
			}
		})
	}
}

func TestKeepsRefusalsAndGrantsSeparateAndForgetsAClosedSessionOnReopen(t *testing.T) {
	h := newHoverFixture(t, true)
	h.native.setFallback(hoverAnswer())
	if result := h.execute("mouseMove", physicalHover()); result.IsError {
		t.Fatalf("first session: %s", contentText(result))
	}
	other := h.createAgent("other-mouse-session", nil, t.TempDir())
	if result := h.call(other.Agent, "mouseMove", physicalHover()); !strings.Contains(contentText(result), "APP_ACCESS_REQUIRED") {
		t.Fatalf("other before selection: %s", contentText(result))
	}
	h.selectFor(other.Agent)
	h.nextAsk(func(context.Context) (userAnswer, error) { return deniedInput(), nil })
	h.native.clear()
	for range 2 {
		if result := h.call(other.Agent, "mouseMove", physicalHover()); !strings.Contains(contentText(result), "SYSTEM_INPUT_DENIED") {
			t.Fatalf("other session: %s", contentText(result))
		}
	}
	if got := len(h.native.recorded()); got != 0 {
		t.Fatalf("denied moves reached the helper: %d", got)
	}
	if result := h.call(other.Agent, "mouseMove", hoverTarget()); result.IsError {
		t.Fatalf("other window move: %s", contentText(result))
	}
	expectLast(t, h.native, "mouseMove", with(hoverTarget(), "useSystemInput", false))
	if result := h.execute("mouseMove", physicalHover()); result.IsError {
		t.Fatalf("first session again: %s", contentText(result))
	}
	expectLast(t, h.native, "mouseMove", physicalHover())
	sessionID := h.agent.ID()
	mustDo(t, h.agent.Cancel(session.AgentCancelCause{Kind: "user"}, nil))
	mustDo(t, h.agent.WhenIdle(context.Background()))
	mustDo(t, h.handle.Dispose())
	reopened := h.createAgent(string(sessionID), nil, "")
	h.handle, h.agent = reopened, reopened.Agent
	h.thinkingTurn()
	h.selectFor(reopened.Agent)
	if result := h.call(reopened.Agent, "mouseMove", hoverTarget()); result.IsError {
		t.Fatalf("reopened window move: %s", contentText(result))
	}
	expectLast(t, h.native, "mouseMove", with(hoverTarget(), "useSystemInput", false))
	if result := h.call(reopened.Agent, "mouseMove", physicalHover()); result.IsError {
		t.Fatalf("reopened system move: %s", contentText(result))
	}
	if h.askCount() != 3 {
		t.Fatalf("asked %d times", h.askCount())
	}
}

func TestRechecksTheSelectionAfterAPendingApprovalAndDoesNotDispatchRevokedOrStaleInput(t *testing.T) {
	h := newHoverFixture(t, true)
	access, ok := cordis.Get(h.ctx, cua.CuaAccessKey)
	if !ok {
		t.Fatal("cuaAccess missing")
	}
	h.nextAsk(func(context.Context) (userAnswer, error) {
		mustDo(t, access.Revoke(cua.CuaApplicationId(strings.Repeat("a", 64))))
		return approvedInput(), nil
	})
	if result := h.execute("mouseMove", physicalHover()); !result.IsError {
		t.Fatal("a revoked selection dispatched input")
	}
	if got := len(h.native.recorded()); got != 0 {
		t.Fatalf("native calls: %d", got)
	}
}

func TestRevalidatesWindowCoordinatesAfterTheUserAnswers(t *testing.T) {
	h := newHoverFixture(t, true)
	h.native.resolve([]any{map[string]any{"windowId": "7", "appName": "Fixture", "title": "Window", "bounds": map[string]any{"x": 0, "y": 0, "width": 100, "height": 100},
		"isOnScreen": true, "onCurrentSpace": true}})
	h.execute("listWindows", map[string]any{"appHandle": "app-one"})
	h.nextAsk(func(context.Context) (userAnswer, error) {
		h.native.resolve([]any{})
		h.execute("listWindows", map[string]any{"appHandle": "app-one"})
		return approvedInput(), nil
	})
	result := h.execute("mouseMove", map[string]any{"appHandle": "app-one", "windowId": "7", "x": 500, "y": 500, "relative": true, "useSystemInput": true})
	if !strings.Contains(contentText(result), "STALE_SNAPSHOT") {
		t.Fatalf("result: %s", contentText(result))
	}
	if methods := methodsOf(h.native.recorded()); !reflect.DeepEqual(methods, []string{"listWindows", "listWindows"}) {
		t.Fatalf("native methods: %v", methods)
	}
}

func TestDropsDismissalAbortedAnswersAndMissingHumanAnswerersWithoutAllowingInput(t *testing.T) {
	h := newHoverFixture(t, true)
	h.native.setFallback(hoverAnswer())
	h.nextAsk(func(context.Context) (userAnswer, error) {
		return userAnswer{}, userquestions.NewUserQuestionError("dismissed", "ASK_CANCELLED", nil)
	})
	if result := h.execute("mouseMove", physicalHover()); !strings.Contains(contentText(result), "SYSTEM_INPUT_APPROVAL_CANCELLED") {
		t.Fatalf("dismissed: %s", contentText(result))
	}
	h.nextAsk(func(context.Context) (userAnswer, error) {
		return userAnswer{}, userquestions.NewUserQuestionError("The answer channel disconnected", "ASK_ABORTED", nil)
	})
	if result := h.execute("mouseMove", physicalHover()); !strings.Contains(contentText(result), "The answer channel disconnected") {
		t.Fatalf("aborted: %s", contentText(result))
	}
	signal, cancel := context.WithCancel(context.Background())
	h.nextAsk(func(context.Context) (userAnswer, error) { cancel(); return approvedInput(), nil })
	h.executeWith(h.agent, signal, "mouseMove", physicalHover())
	if got := len(h.native.recorded()); got != 0 {
		t.Fatalf("native calls: %d", got)
	}
	if result := h.execute("mouseMove", physicalHover()); result.IsError {
		t.Fatalf("approved: %s", contentText(result))
	}
	if h.askCount() != 4 {
		t.Fatalf("asked %d times", h.askCount())
	}
	mustDo(t, h.provider.Dispose())
	provider, err := h.ctx.Plugin(&Plugin{}, h.config)
	if err != nil || provider.State() != cordis.Active {
		t.Fatalf("provider: %v", err)
	}
	h.provider = provider
	h.selectFor(h.agent)
	mustDo(t, h.questions.Dispose())
	if result := h.execute("mouseMove", physicalHover()); !strings.Contains(contentText(result), "SYSTEM_INPUT_APPROVAL_UNAVAILABLE") {
		t.Fatalf("without answerer: %s", contentText(result))
	}
}

func TestAllowsOnlyTheExplicitlyRequestedPhysicalMoveWhenApprovalIsDisabled(t *testing.T) {
	h := newHoverFixture(t, false)
	h.native.setFallback(hoverAnswer())
	for _, row := range []struct {
		target   map[string]any
		expected bool
	}{{hoverTarget(), false}, {physicalHover(), true}, {hoverTarget(), false}} {
		if result := h.execute("mouseMove", row.target); result.IsError {
			t.Fatalf("move: %s", contentText(result))
		}
		expectLast(t, h.native, "mouseMove", with(hoverTarget(), "useSystemInput", row.expected))
	}
	if h.askCount() != 0 {
		t.Fatalf("asked %d times", h.askCount())
	}
}

func TestRejectsADelegatedPointerMoveBeforeAskingOrDispatching(t *testing.T) {
	for _, approval := range []bool{true, false} {
		t.Run(fmt.Sprint(approval), func(t *testing.T) {
			// DSH starts the child with application access already granted
			// by stubbing `userQuestions.ask`; a delegated caller cannot reach
			// the Go question service, so the grant is a configured one.
			h := newHoverFixtureWith(t, map[string]any{"requireSystemInputApproval": approval,
				"allowedApps": []any{map[string]any{"id": strings.Repeat("a", 64), "name": "Fixture"}}})
			agents, _ := cordis.Get(h.ctx, coreagent.Key)
			child, err := agents.Create(h.ctx, coreagent.CreateAgentOptions{SessionID: "delegated-mouse-session",
				Meta: &coreagent.CreateAgentMeta{Cwd: t.TempDir(), Origin: session.SessionOrigin("subagent"), ParentSession: h.agent.ID()}})
			mustDo(t, err)
			h.native.resolve(map[string]any{"appHandle": "app-one", "name": "Fixture", "running": true,
				"authorization": map[string]any{"id": strings.Repeat("a", 64), "name": "Fixture", "persistable": true}})
			if result := h.call(child.Agent, "getApp", map[string]any{"selector": "Fixture"}); result.IsError {
				t.Fatalf("child select: %s", contentText(result))
			}
			appAsks := h.appAskCount()
			h.native.clear()
			refused := h.call(child.Agent, "mouseMove", physicalHover())
			if !strings.Contains(contentText(refused), "SYSTEM_INPUT_UNAVAILABLE") {
				t.Fatalf("delegated move: %s", contentText(refused))
			}
			if h.appAskCount() != appAsks || h.askCount() != 0 {
				t.Fatalf("asked: app %d system %d", h.appAskCount()-appAsks, h.askCount())
			}
			if got := len(h.native.recorded()); got != 0 {
				t.Fatalf("native calls: %d", got)
			}
		})
	}
}

// fixtureWindowProvider is DSH's inline `fixture-window-provider` plugin: the
// shared pipeline under a non-macOS platform tag.
type fixtureWindowProvider struct {
	config      map[string]any
	systemInput bool
}

func (*fixtureWindowProvider) Name() string     { return "fixture-window-provider" }
func (*fixtureWindowProvider) Inject() []string { return append([]string(nil), Inject...) }
func (p *fixtureWindowProvider) Activate(ctx cordis.Context, _ cordis.Value) error {
	config, err := cua.ParseCuaConfig(p.config)
	if err != nil {
		return err
	}
	return cua.InstallCua(ctx, config, cua.CuaBackend{
		HelperPath: p.config["helperPath"].(string),
		CreateChannel: func(owner cordis.Context, nativeConfig cua.NativeClientConfig) (cua.NativeChannel, error) {
			return createChannel(owner, nativeConfig, p.config["recentActivityWindowMs"]), nil
		},
		GetGuidance:          func(string) string { return cua.COMMON_GUIDANCE },
		PermissionParameters: func(string, cua.CuaSystemPermission, string) map[string]any { return map[string]any{} },
		Capabilities: cua.CuaStartupCapabilities{Platform: "fixture", Methods: []string{"getApp", "getCapabilities", "mouseMove"},
			SystemInput: p.systemInput, AppLevelAccessibility: true, Keyboard: []string{"app"}, CoordinateSpace: "screenshot-pixels"},
	})
}

func TestUsesTheDeclaredSystemInputCapabilityForANonMacOSProvider(t *testing.T) {
	for _, systemInput := range []bool{true, false} {
		t.Run(fmt.Sprint(systemInput), func(t *testing.T) {
			f := setupProvider(t, nil)
			mustDo(t, f.provider.Dispose())
			config := f.config
			provider, err := f.ctx.Plugin(&fixtureWindowProvider{config: config, systemInput: systemInput}, nil)
			if err != nil || provider.State() != cordis.Active {
				t.Fatalf("provider: %v %v", err, provider.Error())
			}
			f.native.resolve(map[string]any{"systemInput": !systemInput})
			capabilities := valueOf(t, f.execute("getCapabilities", map[string]any{}))
			if value := capabilities.(map[string]any); value["platform"] != "fixture" || value["systemInput"] != systemInput {
				t.Fatalf("capabilities: %v", value)
			}
			prompt, _ := cordis.Get(f.ctx, systemprompt.Key)
			assembly, err := prompt.Assemble(context.Background(), &systemprompt.AssembleContext{Scope: f.agent})
			mustDo(t, err)
			guidance := ""
			for _, section := range assembly.Sections {
				if section.Name == cua.CUA_PROMPT_SECTION_NAME {
					guidance = section.Text
				}
			}
			if strings.Contains(guidance, "relative?: boolean, useSystemInput?: boolean") != systemInput ||
				strings.Contains(guidance, "When approval is enabled, the first explicit system input requests permission;") != systemInput {
				t.Fatalf("guidance:\n%s", guidance)
			}
			service, _ := cordis.Get(f.ctx, tools.Key)
			definition, err := service.Get("cua", f.agent)
			mustDo(t, err)
			parameters, _ := json.Marshal(definition.ToolSchema)
			if strings.Contains(string(parameters), "useSystemInput") != systemInput {
				t.Fatalf("parameters: %s", parameters)
			}
			// DSH answers application access, then stubs `userQuestions.ask`
			// to approve system input.
			systemAsks := 0
			questions, err := f.ctx.Plugin(&userquestions.Plugin{}, nil)
			if err != nil || questions.State() != cordis.Active {
				t.Fatalf("user questions: %v", err)
			}
			_, err = userquestions.OnRequest(f.ctx, func(_ context.Context, request userquestions.AskUserQuestionRequestEvent, _ func() (userAnswer, error)) (userAnswer, error) {
				if len(request.Questions) > 0 && request.Questions[0].ID == systemInputQuestion {
					systemAsks++
					return approvedInput(), nil
				}
				return accessAnswer("Allow for this session"), nil
			})
			mustDo(t, err)
			f.native.resolve(map[string]any{"appHandle": "app-one", "name": "Fixture", "running": true, "authorization": pendingAuthorization})
			if selected := f.execute("getApp", map[string]any{"selector": "Fixture"}); selected.IsError {
				t.Fatalf("select: %s", contentText(selected))
			}
			f.native.clear()
			f.native.setFallback(hoverAnswer())
			if !systemInput {
				denied := f.execute("drag", map[string]any{"appHandle": "app-one", "windowId": "7", "fromX": 1, "fromY": 1, "toX": 2, "toY": 2, "useSystemInput": true})
				if !denied.IsError || !strings.Contains(contentText(denied), "useSystemInput") {
					t.Fatalf("drag: %s", contentText(denied))
				}
				if got := len(f.native.recorded()); got != 0 {
					t.Fatalf("native calls: %d", got)
				}
			}
			physical := f.execute("mouseMove", physicalHover())
			if physical.IsError != !systemInput {
				t.Fatalf("physical move: %s", contentText(physical))
			}
			if want := map[bool]int{true: 1, false: 0}[systemInput]; systemAsks != want {
				t.Fatalf("system input questions: %d", systemAsks)
			}
			if systemInput {
				expectLast(t, f.native, "mouseMove", physicalHover())
			} else if got := len(f.native.recorded()); got != 0 {
				t.Fatalf("native calls: %d", got)
			}
			if result := f.execute("mouseMove", hoverTarget()); result.IsError {
				t.Fatalf("window move: %s", contentText(result))
			}
			if systemInput {
				expectLast(t, f.native, "mouseMove", with(hoverTarget(), "useSystemInput", false))
			} else {
				expectLast(t, f.native, "mouseMove", hoverTarget())
			}
		})
	}
}

func TestSharesApprovalBetweenSystemClicksAndKeyboardChords(t *testing.T) {
	for _, allow := range []bool{true, false} {
		t.Run(fmt.Sprint(allow), func(t *testing.T) {
			h := newHoverFixture(t, true)
			h.fallback = func(context.Context) (userAnswer, error) {
				if allow {
					return approvedInput(), nil
				}
				return deniedInput(), nil
			}
			h.native.setFallback(dispatched())
			click := with(with(hoverTarget(), "modifiers", []any{"shift"}), "useSystemInput", true)
			chord := map[string]any{"appHandle": "app-one", "key": "s", "modifiers": []any{"command"}, "useSystemInput": true}
			for _, row := range []struct {
				method string
				params map[string]any
			}{{"click", click}, {"pressKey", chord}} {
				result := h.execute(row.method, row.params)
				if result.IsError == allow {
					t.Fatalf("%s: %s", row.method, contentText(result))
				}
				if allow {
					expectLast(t, h.native, row.method, row.params)
				} else if !strings.Contains(contentText(result), "SYSTEM_INPUT_DENIED") {
					t.Fatalf("%s: %s", row.method, contentText(result))
				}
			}
			if h.askCount() != 1 {
				t.Fatalf("asked %d times", h.askCount())
			}
			if !allow && len(h.native.recorded()) != 0 {
				t.Fatalf("native calls: %v", h.native.recorded())
			}
		})
	}
}
