// Port of DSH packages/subagent/subagent-dsh-sdk/tests/*.spec.ts against the Go
// port. The product protocol is driven by a real subprocess: this test binary
// re-executes itself as a fake SDK runtime (the package-local fake-runtime
// constructor DSH's own tests use), so spawn, stdio JSON-RPC, notifications,
// cancellation and shutdown all run for real.

package subagentdshsdk_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/system-prompt"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sdkclient "github.com/zeokeel/zeokeel/packages/sdk/client"
	"github.com/zeokeel/zeokeel/packages/sdk/protocol"
	"github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	subagentdshsdk "github.com/zeokeel/zeokeel/packages/subagent/subagent-dsh-sdk"
)

// ------------------------------------------------------------- fake runtime

// TestFakeSdkRuntimeMain is the fake child harness runtime.
func TestFakeSdkRuntimeMain(t *testing.T) {
	if os.Getenv("DSH_FAKE_SDK") != "1" {
		t.Skip("fake SDK runtime helper")
	}
	os.Exit(runFakeRuntime(os.Getenv("DSH_FAKE_SDK_BEHAVIOR"), os.Getenv("DSH_FAKE_SDK_RECORD")))
}

// runFakeRuntime answers the SDK wire for one behavior.
func runFakeRuntime(behavior, recordPath string) int {
	reader := bufio.NewReader(os.Stdin)
	writer := bufio.NewWriter(os.Stdout)
	send := func(frame map[string]any) {
		payload, err := json.Marshal(frame)
		if err != nil {
			os.Exit(70)
		}
		_, _ = writer.Write(append(payload, '\n'))
		if writer.Flush() != nil {
			os.Exit(70)
		}
	}
	next := func() (map[string]any, bool) {
		for {
			line, err := reader.ReadString('\n')
			trimmed := strings.TrimSpace(line)
			if trimmed != "" {
				var frame map[string]any
				if json.Unmarshal([]byte(trimmed), &frame) == nil {
					return frame, true
				}
			}
			if err != nil {
				return nil, false
			}
		}
	}
	if behavior == "exit-early" {
		return 8
	}
	var sessionID string
	seq := 0
	emitTurnEnd := func(reason map[string]any) {
		seq++
		send(map[string]any{"jsonrpc": "2.0", "method": protocol.NotificationSessionEvent, "params": map[string]any{
			"sessionId": sessionID,
			"event": map[string]any{
				"type": session.EventTurnEnd, "seq": seq, "time": 1_700_000_000_000 + seq,
				"data": map[string]any{"turn": 1, "reason": reason},
			},
		}})
	}
	emitAnswer := func(text string) {
		seq++
		send(map[string]any{"jsonrpc": "2.0", "method": protocol.NotificationSessionEvent, "params": map[string]any{
			"sessionId": sessionID,
			"event": map[string]any{
				"type": session.EventAssistantMessage, "seq": seq, "time": 1_700_000_000_000 + seq,
				"data": map[string]any{
					"turn": 1, "step": 1,
					"message": map[string]any{"role": "assistant", "content": []any{
						map[string]any{"type": "text", "text": text},
					}},
				},
			},
		}})
	}
	waiting := false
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
		switch method {
		case protocol.MethodInitialize:
			path := recordPath
			if spec, ok := os.LookupEnv("DSH_FAKE_SDK_RECORD"); ok && spec != "" {
				path = spec
			}
			if path != "" {
				if payload, err := json.Marshal(frame["params"]); err == nil {
					file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
					if err == nil {
						_, _ = file.Write(append(payload, '\n'))
						_ = file.Close()
					}
				}
			}
			send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{
				"serverInfo": map[string]any{"name": "fake-sdk-runtime", "version": "0.0.0"},
			}})
		case protocol.MethodSessionWorkingDirectorySet:
			params := frame["params"].(map[string]any)
			if path, ok := params["path"].(string); ok {
				send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"cwd": path}})
			} else {
				send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"cwd": "/nowhere"}})
			}
		case protocol.MethodSessionPrompt:
			params := frame["params"].(map[string]any)
			sessionID, _ = params["sessionId"].(string)
			send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"messageId": "m1"}})
			switch behavior {
			case "error-turn":
				emitAnswer("partial")
				emitTurnEnd(map[string]any{"kind": "error", "error": map[string]any{"kind": "transport", "message": "boom"}})
			case "blocked":
				emitTurnEnd(map[string]any{"kind": "blocked"})
			case "max-tokens":
				emitTurnEnd(map[string]any{"kind": "max-tokens"})
			case "disposed":
				emitTurnEnd(map[string]any{"kind": "aborted", "reason": map[string]any{"kind": "disposed"}})
			case "unknown-reason":
				emitTurnEnd(map[string]any{"kind": "future_kind"})
			case "no-terminal":
				emitAnswer("only an answer")
			case "hold":
				// The wait never settles: cancellation must settle locally.
			default:
				text := "child answer"
				if names := os.Getenv("DSH_FAKE_SDK_ECHO_ENV"); names != "" {
					parts := []string{}
					for _, name := range strings.Split(names, ",") {
						if value, ok := os.LookupEnv(name); ok {
							parts = append(parts, name+"="+value)
						} else {
							parts = append(parts, name+"=absent")
						}
					}
					text = "|" + strings.Join(parts, ",")
				}
				emitAnswer(text)
				emitTurnEnd(map[string]any{"kind": "completed"})
			}
			waiting = true
		case protocol.MethodSessionWait:
			if behavior == "hold" {
				waiting = true
				continue
			}
			_ = waiting
			send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{}})
		case protocol.MethodShutdown:
			send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{}})
		default:
			send(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32601, "message": "nope"}})
		}
	}
}

// ------------------------------------------------------------- test surface

// installFakeRuntime points the adapter at this test binary as its fake runtime.
func installFakeRuntime(t *testing.T, behavior string, recordPath string) {
	t.Helper()
	t.Setenv("DSH_FAKE_SDK", "1")
	t.Setenv("DSH_FAKE_SDK_BEHAVIOR", behavior)
	t.Setenv("DSH_FAKE_SDK_RECORD", recordPath)
	restore := subagentdshsdk.SetHarnessFactory(func(options sdkclient.HarnessOptions) (*sdkclient.Harness, error) {
		return sdkclient.NewHarnessWithRuntime(sdkclient.RuntimeProcessOptions{
			Command: os.Args[0],
			Args:    []string{"-test.run=TestFakeSdkRuntimeMain"},
			Cwd:     t.TempDir(),
			// The production launch uses the run spec's environment list as the
			// child's base (Options.Env: scrubbed parent + explicit entries), so the
			// fixture layers its own markers on top of it instead of replacing it.
			// A per-run spec env entry wins, which is how the spec's
			// per-child FAKE_* variables reach the child.
			Environment: func() []string {
				environment := map[string]string{}
				for _, entry := range options.Options.Env {
					if name, value, ok := strings.Cut(entry, "="); ok {
						environment[name] = value
					}
				}
				if environment["DSH_FAKE_SDK"] == "" {
					environment["DSH_FAKE_SDK"] = "1"
				}
				if environment["DSH_FAKE_SDK_BEHAVIOR"] == "" {
					environment["DSH_FAKE_SDK_BEHAVIOR"] = behavior
				}
				if environment["DSH_FAKE_SDK_RECORD"] == "" {
					environment["DSH_FAKE_SDK_RECORD"] = recordPath
				}
				entries := make([]string, 0, len(environment))
				for name, value := range environment {
					entries = append(entries, name+"="+value)
				}
				sort.Strings(entries)
				return entries
			},
			Description:         "fake sdk runtime",
			InitializeTimeoutMs: 10_000,
			ShutdownTimeoutMs:   2_000,
			DisposeEOFGraceMs:   2_000,
			DisposeGraceMs:      1_000,
		}, options)
	})
	t.Cleanup(restore)
}

// spec builds one run spec for the fake runtime.
func spec(t *testing.T) subagentdshsdk.SdkRunSpec {
	t.Helper()
	return subagentdshsdk.SdkRunSpec{
		Profile:           "sdk",
		DshHome:           t.TempDir(),
		Cwd:               t.TempDir(),
		OriginCwd:         t.TempDir(),
		Provider:          "deepseek-official",
		Model:             "deepseek-v4-flash",
		Env:               map[string]string{"DSH_FAKE_SDK": "1"},
		ShutdownTimeoutMs: 1000,
		DisposeEofGraceMs: 2000,
		DisposeGraceMs:    1000,
	}
}

// request builds one start request.
func request(t *testing.T) subagent.StartRequest {
	t.Helper()
	return subagent.StartRequest{
		Prompt: []llm.ContentBlock{llm.TextBlock("do the task")},
		Signal: context.Background(),
	}
}

// TestStartSdkRunHappyPath drives the whole lifecycle over a real child.
func TestStartSdkRunHappyPath(t *testing.T) {
	installFakeRuntime(t, "happy", "")
	run, err := subagentdshsdk.StartSdkRun(request(t), spec(t))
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
	if result.StopReason != subagent.StopCompleted {
		t.Fatalf("stop = %q", result.StopReason)
	}
	if len(result.Output) != 1 || result.Output[0].Text != "child answer" {
		t.Fatalf("output = %+v", result.Output)
	}
	if err := run.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	if err := run.Dispose(); err != nil {
		t.Fatalf("a repeated dispose must be idempotent: %v", err)
	}
}

// TestProviderHandshakeCarriesTheRoute proves the resolved route and workspace
// reach the child runtime's initialize handshake.
func TestProviderHandshakeCarriesTheRoute(t *testing.T) {
	record := filepath.Join(t.TempDir(), "initialize.json")
	installFakeRuntime(t, "happy", record)
	ctx := cordis.Root()
	t.Cleanup(func() { ctx.DisposeAll() })
	mountHost(t, ctx)
	if fiber, err := ctx.Plugin(&subagentdshsdk.Plugin{}, map[string]any{
		"dshHome": t.TempDir(), "provider": "deepseek-official", "model": "deepseek-v4-flash",
	}); err != nil || fiber.State() != cordis.Active {
		t.Fatalf("dsh-sdk plugin: %v", err)
	}
	runtime, ok := cordis.Get(ctx, subagent.Key)
	if !ok {
		t.Fatal("subagents service is unavailable")
	}
	provider, ok := runtime.GetProvider("dsh-sdk")
	if !ok {
		t.Fatal("the dsh-sdk provider is not registered")
	}
	starter, ok := provider.(subagent.ProviderStarter)
	if !ok {
		t.Fatal("the provider must implement start")
	}
	cwd := t.TempDir()
	cap := 512
	run, err := starter.Start(subagent.ResolvedStartRequest{
		StartRequest: subagent.StartRequest{
			Prompt:       []llm.ContentBlock{llm.TextBlock("do it")},
			Signal:       context.Background(),
			AgentOptions: &agent.AgentOptions{Provider: "custom-provider", Model: "custom-model", ReasoningEffort: llm.ReasoningEffortID("high"), MaxTokens: &cap},
		},
		Cwd: cwd,
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer run.Dispose()
	if _, err := run.Result.Wait(waitCtx(t)); err != nil {
		t.Fatalf("result: %v", err)
	}
	payload, err := os.ReadFile(record)
	if err != nil {
		t.Fatalf("the child never received initialize: %v", err)
	}
	var params map[string]any
	if err := json.Unmarshal(payload, &params); err != nil {
		t.Fatal(err)
	}
	if params["provider"] != "custom-provider" || params["model"] != "custom-model" {
		t.Fatalf("initialize route = %v", params)
	}
	if params["reasoningEffort"] != "high" {
		t.Fatalf("reasoningEffort = %v", params["reasoningEffort"])
	}
	if maxTokens, _ := params["maxTokens"].(float64); maxTokens != 512 {
		t.Fatalf("maxTokens = %v", params["maxTokens"])
	}
	if params["cwd"] != cwd {
		t.Fatalf("cwd = %v, want %q", params["cwd"], cwd)
	}
}

// TestStartSdkRunTerminalReasons proves each child terminal reason maps to its
// shared outcome.
func TestStartSdkRunTerminalReasons(t *testing.T) {
	cases := []struct {
		behavior   string
		stopReason subagent.StopReason
		diagnostic string
		output     string
	}{
		{"max-tokens", subagent.StopMaxTokens, "", ""},
		{"blocked", subagent.StopRefusal, "", ""},
		{"disposed", subagent.StopAborted, "category: child-disposed", ""},
		{"error-turn", subagent.StopError, "category: child-error", "partial"},
		{"no-terminal", subagent.StopError, "category: missing-terminal", "only an answer"},
	}
	for _, testCase := range cases {
		t.Run(testCase.behavior, func(t *testing.T) {
			installFakeRuntime(t, testCase.behavior, "")
			run, err := subagentdshsdk.StartSdkRun(request(t), spec(t))
			if err != nil {
				t.Fatal(err)
			}
			defer run.Dispose()
			result, err := run.Result.Wait(waitCtx(t))
			if err != nil {
				t.Fatal(err)
			}
			if result.StopReason != testCase.stopReason {
				t.Fatalf("stop = %q, want %q", result.StopReason, testCase.stopReason)
			}
			if testCase.diagnostic != "" && !strings.Contains(result.Diagnostic, testCase.diagnostic) {
				t.Fatalf("diagnostic = %q", result.Diagnostic)
			}
			if testCase.output != "" && joined(result.Output) != testCase.output {
				t.Fatalf("output = %q", joined(result.Output))
			}
		})
	}
}

// TestStartSdkRunEarlyExitFailsStartup proves a runtime that never handshakes
// rejects with fixed initialize facts.
func TestStartSdkRunEarlyExitFailsStartup(t *testing.T) {
	installFakeRuntime(t, "exit-early", "")
	_, err := subagentdshsdk.StartSdkRun(request(t), spec(t))
	if err == nil {
		t.Fatal("a runtime that never handshakes must reject")
	}
	if !strings.Contains(err.Error(), "stage: initialize") {
		t.Fatalf("error = %v", err)
	}
}

// TestStartSdkRunPreAbortedRejectsBeforeSpawn proves pre-acceptance
// cancellation costs no process.
func TestStartSdkRunPreAbortedRejectsBeforeSpawn(t *testing.T) {
	installFakeRuntime(t, "happy", "")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := subagentdshsdk.StartSdkRun(subagent.StartRequest{
		Prompt: []llm.ContentBlock{llm.TextBlock("task")},
		Signal: ctx,
	}, spec(t))
	if err == nil || !strings.Contains(err.Error(), "aborted before the SDK child started") {
		t.Fatalf("error = %v", err)
	}
}

// TestStartSdkRunCancelSettlesAborted proves cancellation settles aborted
// without waiting for the child.
func TestStartSdkRunCancelSettlesAborted(t *testing.T) {
	installFakeRuntime(t, "hold", "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	run, err := subagentdshsdk.StartSdkRun(subagent.StartRequest{
		Prompt: []llm.ContentBlock{llm.TextBlock("task")},
		Signal: ctx,
	}, spec(t))
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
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

// joined concatenates the text blocks of one output.
func joined(output []llm.ContentBlock) string {
	var builder strings.Builder
	for _, block := range output {
		if block.Type == llm.BlockText {
			builder.WriteString(block.Text)
		}
	}
	return builder.String()
}

// waitCtx is a bounded wait context.
func waitCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	return ctx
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

// TestPluginRegistersTheProvider proves the row shape, its route defaults, and
// its config rules.
func TestPluginRegistersTheProvider(t *testing.T) {
	ctx := cordis.Root()
	t.Cleanup(func() { ctx.DisposeAll() })
	mountHost(t, ctx)
	home := t.TempDir()
	fiber, err := ctx.Plugin(&subagentdshsdk.Plugin{}, map[string]any{"dshHome": home})
	if err != nil || fiber.State() != cordis.Active {
		t.Fatalf("dsh-sdk plugin: %v", err)
	}
	runtime, ok := cordis.Get(ctx, subagent.Key)
	if !ok {
		t.Fatal("subagents service is unavailable")
	}
	provider, ok := runtime.GetProvider("dsh-sdk")
	if !ok {
		t.Fatal("the default provider name must be dsh-sdk")
	}
	capabilities := provider.Capabilities()
	if !capabilities.AgentOptions || capabilities.AgentPreset || capabilities.OutputSchema || capabilities.DepthLimit {
		t.Fatalf("capabilities = %+v", capabilities)
	}
	if provider.InheritsParentContext() {
		t.Fatal("an external child never inherits parent context")
	}
	routes, ok := provider.(subagent.ProviderRouteDefaults)
	if !ok {
		t.Fatal("the SDK provider exposes route defaults")
	}
	if providerName, model, ok := routes.AgentRouteDefaults(); !ok || providerName != "deepseek-official" || model != "deepseek-v4-flash" {
		t.Fatalf("route defaults = %q, %q", providerName, model)
	}
	fiber.Dispose()
	if _, ok := runtime.GetProvider("dsh-sdk"); ok {
		t.Fatal("the provider survived its plugin fiber")
	}
	// Config rules: dshHome is required and absolute; a missing patch file is
	// rejected at load.
	if fiber, err := ctx.Plugin(&subagentdshsdk.Plugin{}, map[string]any{}); err == nil && fiber.State() == cordis.Active {
		t.Fatal("a missing dshHome must be rejected")
	}
	if fiber, err := ctx.Plugin(&subagentdshsdk.Plugin{}, map[string]any{"dshHome": "relative"}); err == nil && fiber.State() == cordis.Active {
		t.Fatal("a relative dshHome must be rejected")
	}
	missing := filepath.Join(t.TempDir(), "missing.yml")
	if fiber, err := ctx.Plugin(&subagentdshsdk.Plugin{}, map[string]any{"dshHome": home, "patches": []any{missing}}); err == nil && fiber.State() == cordis.Active {
		t.Fatal("a missing patch file must be rejected")
	}
}

// TestSdkConfigurationFailureKeepsOnlySafeFacts proves the failure type.
func TestSdkConfigurationFailureKeepsOnlySafeFacts(t *testing.T) {
	err := subagentdshsdk.SdkConfigurationFailure(errors.New("secret detail"))
	var failure *subagentdshsdk.SdkRunFailure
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
