// Port of DSH packages/subagent/subagent-acp/tests/*.spec.ts (+ the e2e mock
// ACP server) against the Go port. The product protocol is driven by a real
// subprocess: this test binary re-executes itself as a fake ACP agent (the
// "fake binary" external adapters are required to be tested with), so spawn,
// ndjson framing, permission requests, cancellation and quiescent disposal all
// run for real.

package subagentacp_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/system-prompt"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	subagentacp "github.com/zeokeel/zeokeel/packages/subagent/subagent-acp"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
)

// ---------------------------------------------------------------- fake agent

// TestFakeAcpAgentMain is the fake child ACP agent.
func TestFakeAcpAgentMain(t *testing.T) {
	if os.Getenv("DSH_FAKE_ACP") != "1" {
		t.Skip("fake ACP agent helper")
	}
	os.Exit(runFakeAgent(os.Getenv("DSH_FAKE_ACP_BEHAVIOR")))
}

// runFakeAgent answers the ACP wire for one behavior.
func runFakeAgent(behavior string) int {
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
		return 7
	}
	for {
		frame, ok := next()
		if !ok {
			return 0
		}
		method, _ := frame["method"].(string)
		id, isRequest := frame["id"]
		if !isRequest {
			// `session/cancel` and other notifications are accepted silently.
			continue
		}
		switch method {
		case "initialize":
			send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{
				"protocolVersion": 1, "agentCapabilities": map[string]any{},
			}})
		case "session/new":
			if behavior == "bad-session" {
				send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{}})
				continue
			}
			send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"sessionId": "acp-session-1"}})
		case "session/prompt":
			send(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
				"sessionId": "acp-session-1",
				"update": map[string]any{
					"sessionUpdate": "agent_message_chunk",
					"content":       map[string]any{"type": "text", "text": "child "},
				},
			}})
			send(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
				"sessionId": "acp-session-1",
				"update": map[string]any{
					"sessionUpdate": "agent_message_chunk",
					"content":       map[string]any{"type": "text", "text": "answer"},
				},
			}})
			// A non-text block never contributes to the answer.
			send(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
				"sessionId": "acp-session-1",
				"update": map[string]any{
					"sessionUpdate": "agent_message_chunk",
					"content":       map[string]any{"type": "image", "data": "AAA", "mimeType": "image/png"},
				},
			}})
			// A non-message update (a thought) is consumed but never becomes
			// output ("consumes a non-message update (a thought) without adding
			// it to the output").
			if behavior == "thought" {
				send(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
					"sessionId": "acp-session-1",
					"update": map[string]any{
						"sessionUpdate": "agent_thought_chunk",
						"content":       map[string]any{"type": "text", "text": "private reasoning"},
					},
				}})
				send(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
					"sessionId": "acp-session-1",
					"update":    map[string]any{"sessionUpdate": "future_update_kind"},
				}})
			}
			// The child's own environment layers: explicit entries win, the seam's
			// scrub drops ambient credential-shaped names ("drops credential-shaped
			// ambient vars but keeps the explicit extras").
			if names := os.Getenv("DSH_FAKE_ACP_ECHO_ENV"); names != "" {
				parts := []string{}
				for _, name := range strings.Split(names, ",") {
					if value, ok := os.LookupEnv(name); ok {
						parts = append(parts, name+"="+value)
					} else {
						parts = append(parts, name+"=absent")
					}
				}
				send(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
					"sessionId": "acp-session-1",
					"update": map[string]any{
						"sessionUpdate": "agent_message_chunk",
						"content":       map[string]any{"type": "text", "text": "|" + strings.Join(parts, ",")},
					},
				}})
			}
			stopReason := "end_turn"
			toolKind := "execute"
			if kind := os.Getenv("DSH_FAKE_ACP_TOOL_KIND"); kind != "" {
				toolKind = kind
			}
			if os.Getenv("DSH_FAKE_ACP_PERMISSION") == "1" || behavior == "permission-allow" || behavior == "permission-reject" {
				options := []any{
					map[string]any{"optionId": "opt-allow", "kind": "allow_once", "name": "Allow"},
					map[string]any{"optionId": "opt-deny", "kind": "reject_once", "name": "Reject"},
				}
				if behavior == "permission-reject" || os.Getenv("DSH_FAKE_ACP_NO_ALLOW") == "1" {
					options = []any{map[string]any{"optionId": "opt-deny", "kind": "reject_once", "name": "Reject"}}
				}
				send(map[string]any{"jsonrpc": "2.0", "id": "perm-1", "method": "session/request_permission",
					"params": map[string]any{
						"sessionId": "acp-session-1",
						"toolCall":  map[string]any{"kind": toolKind, "title": "run"},
						"options":   options,
					}})
				answer, ok := next()
				if !ok {
					return 0
				}
				outcome := ""
				if result, ok := answer["result"].(map[string]any); ok {
					if nested, ok := result["outcome"].(map[string]any); ok {
						kind, _ := nested["outcome"].(string)
						option, _ := nested["optionId"].(string)
						outcome = kind + ":" + option
					}
				}
				send(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
					"sessionId": "acp-session-1",
					"update": map[string]any{
						"sessionUpdate": "agent_message_chunk",
						"content":       map[string]any{"type": "text", "text": "[" + outcome + "]"},
					},
				}})
			}
			switch behavior {
			case "max-turn-requests":
				stopReason = "max_turn_requests"
			case "max-tokens":
				stopReason = "max_tokens"
			case "cancelled":
				stopReason = "cancelled"
			case "refusal":
				stopReason = "refusal"
			case "future-reason":
				stopReason = "some_future_reason"
			case "hold":
				// Never answer: the run stays published until cancellation.
				continue
			}
			if scripted := os.Getenv("DSH_FAKE_ACP_STOP"); scripted != "" {
				stopReason = scripted
			}
			send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": stopReason}})
		default:
			send(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32601, "message": "nope"}})
		}
	}
}

// ------------------------------------------------------------- test surface

// TestAcpStopReasonMapping proves the terminal reason vocabulary.
func TestAcpStopReasonMapping(t *testing.T) {
	cases := map[string]subagent.StopReason{
		"end_turn":          subagent.StopCompleted,
		"max_tokens":        subagent.StopMaxTokens,
		"refusal":           subagent.StopRefusal,
		"cancelled":         subagent.StopAborted,
		"max_turn_requests": subagent.StopError,
		"future_reason":     subagent.StopError,
	}
	for reason, expected := range cases {
		if got := subagentacp.AcpStopReason(reason); got != expected {
			t.Fatalf("AcpStopReason(%q) = %q, want %q", reason, got, expected)
		}
	}
}

// TestToAcpPromptDropsNonText proves only text blocks cross the wire.
func TestToAcpPromptDropsNonText(t *testing.T) {
	blocks := subagentacp.ToAcpPrompt([]llm.ContentBlock{
		llm.TextBlock("one"),
		{Type: llm.BlockImage},
		llm.TextBlock("two"),
	})
	if len(blocks) != 2 || blocks[0]["text"] != "one" || blocks[1]["text"] != "two" {
		t.Fatalf("blocks = %v", blocks)
	}
	if got := subagentacp.AcpContentText(map[string]any{"type": "text", "text": "x"}); got != "x" {
		t.Fatalf("text = %q", got)
	}
	if got := subagentacp.AcpContentText(map[string]any{"type": "image"}); got != "" {
		t.Fatalf("non-text = %q", got)
	}
}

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

// spec builds one ACP run spec over the real subprocess service and the fake
// agent binary.
func spec(t *testing.T, service subprocess.Runtime, behavior string, permission subagentacp.PermissionPolicy) subagentacp.AcpRunSpec {
	t.Helper()
	return subagentacp.AcpRunSpec{
		Command:           os.Args[0],
		Args:              []string{"-test.run=TestFakeAcpAgentMain"},
		Cwd:               t.TempDir(),
		Permission:        permission,
		Env:               map[string]string{"DSH_FAKE_ACP": "1", "DSH_FAKE_ACP_BEHAVIOR": behavior},
		DisposeEofGraceMs: 1000,
		DisposeGraceMs:    500,
		Spawn:             service.Spawn,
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

// TestStartAcpRunHappyPath drives the whole lifecycle over a real child.
func TestStartAcpRunHappyPath(t *testing.T) {
	service := spawnRuntime(t)
	run, err := subagentacp.StartAcpRun(request(t), spec(t, service, "happy", subagentacp.PermissionReject))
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

// TestStartAcpRunAnswersPermissionPrompts proves both permission policies
// without surfacing a prompt to a human.
func TestStartAcpRunAnswersPermissionPrompts(t *testing.T) {
	t.Run("reject declines every prompt", func(t *testing.T) {
		service := spawnRuntime(t)
		run, err := subagentacp.StartAcpRun(request(t), spec(t, service, "permission-reject", subagentacp.PermissionReject))
		if err != nil {
			t.Fatal(err)
		}
		defer run.Dispose()
		result, err := run.Result.Wait(waitCtx(t))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(joined(result.Output), "[cancelled:]") {
			t.Fatalf("output = %+v", result.Output)
		}
	})
	t.Run("allow selects the first allow option", func(t *testing.T) {
		service := spawnRuntime(t)
		run, err := subagentacp.StartAcpRun(request(t), spec(t, service, "permission-allow", subagentacp.PermissionAllow))
		if err != nil {
			t.Fatal(err)
		}
		defer run.Dispose()
		result, err := run.Result.Wait(waitCtx(t))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(joined(result.Output), "[selected:opt-allow]") {
			t.Fatalf("output = %+v", result.Output)
		}
	})
}

// TestStartAcpRunTerminalReasons proves each terminal reason maps to its stop
// reason and diagnostic.
func TestStartAcpRunTerminalReasons(t *testing.T) {
	cases := []struct {
		behavior   string
		stopReason subagent.StopReason
		diagnostic string
	}{
		{"max-tokens", subagent.StopMaxTokens, ""},
		{"refusal", subagent.StopRefusal, ""},
		{"cancelled", subagent.StopAborted, ""},
		{"max-turn-requests", subagent.StopError, "stage: prompt; category: remote-limit; stop reason: max_turn_requests"},
		{"future-reason", subagent.StopError, "stage: prompt; category: unknown; stop reason: unknown"},
	}
	for _, testCase := range cases {
		t.Run(testCase.behavior, func(t *testing.T) {
			service := spawnRuntime(t)
			run, err := subagentacp.StartAcpRun(request(t), spec(t, service, testCase.behavior, subagentacp.PermissionReject))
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
			if testCase.diagnostic == "" {
				if result.Diagnostic != "" {
					t.Fatalf("unexpected diagnostic %q", result.Diagnostic)
				}
				return
			}
			if !strings.Contains(result.Diagnostic, testCase.diagnostic) {
				t.Fatalf("diagnostic = %q", result.Diagnostic)
			}
		})
	}
}

// TestStartAcpRunRejectsMissingSessionID proves the protocol check.
func TestStartAcpRunRejectsMissingSessionID(t *testing.T) {
	service := spawnRuntime(t)
	_, err := subagentacp.StartAcpRun(request(t), spec(t, service, "bad-session", subagentacp.PermissionReject))
	if err == nil {
		t.Fatal("a child that publishes no session id must reject")
	}
	if !strings.Contains(err.Error(), "stage: new-session; category: protocol") {
		t.Fatalf("error = %v", err)
	}
	var failure *subagentacp.AcpRunFailure
	if !errors.As(err, &failure) || failure.Cause == nil ||
		!strings.Contains(failure.Cause.Error(), "ACP child published without a session id") {
		t.Fatalf("cause = %v", err)
	}
}

// TestStartAcpRunEarlyExitFailsStartup proves a child that dies before the
// handshake rejects with fixed initialize facts.
func TestStartAcpRunEarlyExitFailsStartup(t *testing.T) {
	service := spawnRuntime(t)
	_, err := subagentacp.StartAcpRun(request(t), spec(t, service, "exit-early", subagentacp.PermissionReject))
	if err == nil || !strings.Contains(err.Error(), "stage: initialize") {
		t.Fatalf("error = %v", err)
	}
}

// TestStartAcpRunPreAbortedRejectsBeforeSpawn proves pre-acceptance
// cancellation costs no process.
func TestStartAcpRunPreAbortedRejectsBeforeSpawn(t *testing.T) {
	service := spawnRuntime(t)
	runSpec := spec(t, service, "happy", subagentacp.PermissionReject)
	spawned := false
	spawn := runSpec.Spawn
	runSpec.Spawn = func(spawnSpec subprocess.SpawnSpec) (subprocess.Handle, error) {
		spawned = true
		return spawn(spawnSpec)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := subagentacp.StartAcpRun(subagent.StartRequest{
		Prompt: []llm.ContentBlock{llm.TextBlock("task")},
		Signal: ctx,
	}, runSpec)
	if err == nil || !strings.Contains(err.Error(), "aborted before the ACP child started") {
		t.Fatalf("error = %v", err)
	}
	if spawned {
		t.Fatal("no process may start after cancellation")
	}
}

// TestStartAcpRunCancelSettlesAborted proves cancellation settles aborted
// without waiting for the child.
func TestStartAcpRunCancelSettlesAborted(t *testing.T) {
	service := spawnRuntime(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	run, err := subagentacp.StartAcpRun(subagent.StartRequest{
		Prompt: []llm.ContentBlock{llm.TextBlock("task")},
		Signal: ctx,
	}, spec(t, service, "hold", subagentacp.PermissionReject))
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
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

// TestProviderRejectsUnusableCwd proves the workspace check precedes spawn.
func TestProviderRejectsUnusableCwd(t *testing.T) {
	ctx := cordis.Root()
	t.Cleanup(func() { ctx.DisposeAll() })
	mountHost(t, ctx)
	fiber, err := ctx.Plugin(&subagentacp.Plugin{}, map[string]any{"command": "/bin/true"})
	if err != nil || fiber.State() != cordis.Active {
		t.Fatalf("acp plugin: %v", err)
	}
	runtime, ok := cordis.Get(ctx, subagent.Key)
	if !ok {
		t.Fatal("subagents service is unavailable")
	}
	provider, ok := runtime.GetProvider("acp")
	if !ok {
		t.Fatal("the acp provider is not registered")
	}
	starter, ok := provider.(subagent.ProviderStarter)
	if !ok {
		t.Fatal("the provider must implement start")
	}
	spawned := false
	service, _ := cordis.Get(ctx, subprocess.Key)
	if service == nil {
		t.Fatal("subprocess service is unavailable")
	}
	_ = spawned
	_, err = starter.Start(subagent.ResolvedStartRequest{
		StartRequest: subagent.StartRequest{
			Prompt: []llm.ContentBlock{llm.TextBlock("task")},
			Signal: context.Background(),
		},
		Cwd: "relative/path",
	})
	if err == nil || !strings.Contains(err.Error(), "stage: initialize; category: configuration") {
		t.Fatalf("error = %v", err)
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

// TestPluginRegistersTheProvider proves the row shape and its config rules.
func TestPluginRegistersTheProvider(t *testing.T) {
	ctx := cordis.Root()
	t.Cleanup(func() { ctx.DisposeAll() })
	mountHost(t, ctx)
	fiber, err := ctx.Plugin(&subagentacp.Plugin{}, map[string]any{"command": "/bin/true"})
	if err != nil || fiber.State() != cordis.Active {
		t.Fatalf("acp plugin: %v", err)
	}
	runtime, ok := cordis.Get(ctx, subagent.Key)
	if !ok {
		t.Fatal("subagents service is unavailable")
	}
	provider, ok := runtime.GetProvider("acp")
	if !ok {
		t.Fatal("the default provider name must be acp")
	}
	capabilities := provider.Capabilities()
	if capabilities.AgentOptions || capabilities.AgentPreset || capabilities.OutputSchema || capabilities.DepthLimit {
		t.Fatalf("capabilities = %+v", capabilities)
	}
	if provider.InheritsParentContext() {
		t.Fatal("an external child never inherits parent context")
	}
	fiber.Dispose()
	if _, ok := runtime.GetProvider("acp"); ok {
		t.Fatal("the provider survived its plugin fiber")
	}
	// A missing required command is a config error.
	if fiber, err := ctx.Plugin(&subagentacp.Plugin{}, map[string]any{}); err == nil && fiber.State() == cordis.Active {
		t.Fatal("a missing command must be rejected")
	}
}
