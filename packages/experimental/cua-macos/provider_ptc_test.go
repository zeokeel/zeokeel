// Ports of the PTC cases of DSH
// packages/experimental/cua-macos/tests/provider-lifecycle.spec.ts: programs
// run in a real Node PTC runtime against the macOS provider's fake helper.

package cuamacos

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/testenv"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistryptc "github.com/zeokeel/zeokeel/packages/core/tool-registry-ptc"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/experimental/cua"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	ptcruntimenode "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime-node"
	sandboxlocal "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-local"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
	tooltestkit "github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
)

// ptcMode is one DSH PTC_MODES row.
type ptcMode struct {
	mode     string
	config   map[string]any
	complete func(expression string) string
}

var ptcModes = []ptcMode{
	{"per-call", map[string]any{"executionMode": "per-call"}, func(expression string) string { return "return " + expression + ";" }},
	{"scoped REPL", map[string]any{"executionMode": "persistent-in-memory", "replScoped": true}, func(expression string) string { return expression + ";" }},
}

// requireNode skips when the host has no Node for the PTC runtime and
// returns its locator; like the cua package tests it accepts the host's Node
// without the release-line check.
func requireNode(t *testing.T) func() (string, error) {
	t.Helper()
	path, err := exec.LookPath("node")
	if err != nil {
		testenv.SkipDependency(t, "the Node runtime", err)
	}
	return func() (string, error) { return path, nil }
}

func mountPlugin(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := ctx.Plugin(plugin, config)
	if err != nil || fiber.State() != cordis.Active {
		t.Fatalf("%s: %v %v", plugin.Name(), err, fiber.Error())
	}
	return fiber
}

// mountPtcDependencies is DSH `mountAgentLoopTestDependencies(ctx, {
// workingDirectory: true, tools: { mode: 'ptc' } })` plus the PTC branch of
// `setup` (real subprocess, sandbox and Node runtime). The PTC root registry
// activates once its runtime is present, so the runtime mounts first.
func mountPtcDependencies(t *testing.T, ctx cordis.Context, config map[string]any) {
	t.Helper()
	locate := requireNode(t)
	dir := t.TempDir()
	for _, step := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{llm.Plugin{}, nil},
		{session.Plugin{}, nil},
		{sessionprojection.Plugin{}, nil},
		{&systemprompt.Plugin{}, map[string]any{}},
		{fslocal.Plugin{}, nil},
		{&workingdirectory.Plugin{}, map[string]any{"defaultDirectory": dir}},
		{subprocesslocal.Plugin{}, nil},
		{&sandboxlocal.Plugin{}, map[string]any{}},
		{&sandboxpolicy.Plugin{}, map[string]any{"mode": "danger-full-access", "workspaceRoot": dir}},
		{&ptcruntimenode.Plugin{LocateNode: locate}, config},
		{&tools.Plugin{}, nil},
		{&toolregistryptc.Plugin{}, map[string]any{}},
		{&coreagent.Plugin{}, nil},
	} {
		if _, err := ctx.Plugin(step.plugin, step.config); err != nil {
			t.Fatalf("%s: %v", step.plugin.Name(), err)
		}
	}
	ctx.WhenIdle()
}

// waitingModel holds each request until it is aborted (DSH `WaitingModel`).
type waitingModel struct{ entered chan struct{} }

func (m *waitingModel) Stream(options *llm.GenerateOptions) llm.ChunkStream {
	return func(yield func(llm.StreamChunk, error) bool) {
		select {
		case m.entered <- struct{}{}:
		default:
		}
		if options.Signal != nil {
			<-options.Signal.Done()
		}
		yield(llm.FinishChunk(llm.FinishReason{Kind: llm.FinishAborted, Failure: &llm.LlmFailure{Code: "ABORTED", Message: "Fixture cancelled"}}, nil), nil)
	}
}

var thinkingProviders atomic.Int64

// thinkingTurn starts a turn whose model call waits until cancellation (DSH
// `thinkingTurn`).
func (f *providerFixture) thinkingTurn() {
	f.t.Helper()
	model := &waitingModel{entered: make(chan struct{}, 1)}
	provider := fmt.Sprintf("thinking-%d", thinkingProviders.Add(1))
	runtime, ok := cordis.Get(f.ctx, llm.Key)
	if !ok {
		f.t.Fatal("llm service missing")
	}
	_, err := runtime.RegisterAdapter(f.ctx, []string{provider}, model)
	mustDo(f.t, err)
	agent := f.agent
	options := agent.Options()
	options.Provider, options.Model = provider, "fixture"
	mustDo(f.t, agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("Wait for input")}, llm.MessageSource{Kind: "user"})))
	f.t.Cleanup(func() {
		_ = agent.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
		_ = agent.WhenIdle(context.Background())
	})
	select {
	case <-model.entered:
	case <-time.After(10 * time.Second):
		f.t.Fatal("the thinking turn did not start")
	}
}

// recordBindings records the `cua` definition the first program call runs
// (DSH `ctx.on('tools/execute')`).
func (f *providerFixture) recordBindings() func() *tools.ToolDefinition {
	var mu sync.Mutex
	var definition *tools.ToolDefinition
	_, err := tools.OnExecute(f.ctx, func(_ context.Context, exec *tools.ToolExecution, next func() (tools.ToolExecutionResult, error)) (tools.ToolExecutionResult, error) {
		if exec.Name == "cua" && exec.Definition != nil {
			mu.Lock()
			if definition == nil {
				definition = exec.Definition
			}
			mu.Unlock()
		}
		return next()
	})
	mustDo(f.t, err)
	return func() *tools.ToolDefinition {
		mu.Lock()
		defer mu.Unlock()
		return definition
	}
}

// executeProgram is DSH `executeProgram`.
func (f *providerFixture) executeProgram(name, code, description string, cuaBinding *tools.ToolDefinition) tools.ToolExecutionResult {
	f.t.Helper()
	arguments, _ := json.Marshal(map[string]any{"code": code, "description": description})
	callID := llm.ToolCallID("keyboard-" + name)
	if name == "run_code" {
		result, err := tooltestkit.ExecuteModelToolFixture(f.ctx, tooltestkit.ModelToolFixtureInput{
			CallID: callID, Name: name, Arguments: arguments, Signal: context.Background(), Agent: f.agent})
		mustDo(f.t, err)
		return result
	}
	if cuaBinding == nil {
		f.t.Fatal("a run_code program must call cua before a cua_run_code program")
	}
	description2 := "Run a computer use program."
	programs, err := toolregistryptc.NewPtcToolRegistry(f.ctx, toolregistryptc.PtcToolRegistryOptions{Name: name, Description: &description2})
	mustDo(f.t, err)
	_, err = programs.Register(cuaBinding)
	mustDo(f.t, err)
	result, err := tooltestkit.ExecuteDefinitionFixture(f.ctx, programs.Entry(), tools.ToolExecutionInput{
		CallID: callID, Name: name, Arguments: arguments, Agent: f.agent, Signal: context.Background()})
	mustDo(f.t, err)
	return result
}

func TestHoldsAKeyAcrossProgramsInTheSameTurn(t *testing.T) {
	for _, mode := range ptcModes {
		t.Run(mode.mode, func(t *testing.T) {
			f := setupWith(t, setupOptions{ptc: mode.config})
			binding := f.recordBindings()
			f.thinkingTurn()
			f.answerQuestions(func(context.Context) (userAnswer, error) { return accessAnswer("Allow for this session"), nil })
			f.native.resolve(map[string]any{"appHandle": "app-one", "name": "Fixture", "running": true, "authorization": pendingAuthorization})
			selected := f.executeProgram("run_code", mode.complete("await tools.cua({ method: 'getApp', params: { selector: 'Fixture' } })"), "Select Fixture", nil)
			if selected.IsError {
				t.Fatalf("select: %s", contentText(selected))
			}
			var mu sync.Mutex
			held := map[string]bool{}
			unexpected := ""
			f.native.clear()
			f.native.setFallback(func(method string, params map[string]any) (any, error) {
				mu.Lock()
				defer mu.Unlock()
				if method == "getHeldInputs" {
					rows := []any{}
					for key := range held {
						rows = append(rows, map[string]any{"kind": "key", "key": key, "appHandle": "app-one", "mode": "application"})
					}
					return rows, nil
				}
				key, _ := params["key"].(string)
				if method != "sendKeyEvent" || key == "" {
					unexpected = method
					return nil, fmt.Errorf("The native fixture requires a key name")
				}
				if params["direction"] == "down" {
					held[key] = true
				} else if !held[key] {
					unexpected = "release of " + key
				} else {
					delete(held, key)
				}
				return map[string]any{"dispatched": true}, nil
			})
			heldKeys := func() []string {
				mu.Lock()
				defer mu.Unlock()
				keys := []string{}
				for key := range held {
					keys = append(keys, key)
				}
				return keys
			}
			if result := f.executeProgram("run_code", mode.complete("await tools.cua({ method: 'sendKeyEvent', params: { appHandle: 'app-one', key: 'w', direction: 'down' } })"), "Hold W", nil); result.IsError {
				t.Fatalf("hold: %s", contentText(result))
			}
			if keys := heldKeys(); len(keys) != 1 || keys[0] != "w" {
				t.Fatalf("held: %v", keys)
			}
			if calls := f.native.cleanupCalls(); len(calls) != 0 {
				t.Fatalf("cleanup after the hold: %v", calls)
			}
			if result := f.executeProgram("cua_run_code", mode.complete("await tools.cua({ method: 'sendKeyEvent', params: { appHandle: 'app-one', key: 'w', direction: 'up' } })"), "Release W", binding()); result.IsError {
				t.Fatalf("release: %s", contentText(result))
			}
			if keys := heldKeys(); len(keys) != 0 || unexpected != "" {
				t.Fatalf("held %v unexpected %q", keys, unexpected)
			}
			mustDo(t, f.agent.Cancel(session.AgentCancelCause{Kind: "user"}, nil))
			mustDo(t, f.agent.WhenIdle(context.Background()))
			if calls := f.native.cleanupCalls(); len(calls) != 0 {
				t.Fatalf("cleanup after the turn: %v", calls)
			}
		})
	}
}

func TestAddsAnInstallationOwnedBridgeURLWhenPersistentPTCIsAvailable(t *testing.T) {
	f := setupProvider(t, nil)
	if text := promptSection(t, f.ctx); !strings.Contains(text, "Accessibility tree defaults: maxElements=64, maxDepth=8.") ||
		strings.Contains(text, "Persistent PTC initialization:") {
		t.Fatalf("prompt before PTC: %s", text)
	}
	locate := requireNode(t)
	mountPlugin(t, f.ctx, fslocal.Plugin{}, nil)
	mountPlugin(t, f.ctx, &sandboxlocal.Plugin{}, map[string]any{})
	mountPlugin(t, f.ctx, &sandboxpolicy.Plugin{}, map[string]any{})
	mountPlugin(t, f.ctx, &ptcruntimenode.Plugin{LocateNode: locate}, map[string]any{"executionMode": "persistent-in-memory"})
	bridge, err := cua.BridgeURL()
	mustDo(t, err)
	if text := promptSection(t, f.ctx); !strings.Contains(text, bridge) {
		t.Fatalf("prompt lacks the bridge %s:\n%s", bridge, text)
	}
}
