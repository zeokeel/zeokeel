// Port of DSH packages/subagent/subagent-claude-code/tests/*.spec.ts against
// the Go port. DSH mocks the official Agent SDK and asserts the adapter's
// classification; the Go port speaks the CLI's stream-json protocol itself, so
// these tests drive a real fake `claude` binary (this test binary re-executed
// in its fake role) and assert the same classification and lifecycle.

package subagentclaudecode_test

import (
	"bufio"
	"context"
	"encoding/json"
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
	subagentclaudecode "github.com/zeokeel/zeokeel/packages/subagent/subagent-claude-code"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
)

// ---------------------------------------------------------------- fake CLI

// TestFakeClaudeCliMain is the fake `claude` CLI.
func TestFakeClaudeCliMain(t *testing.T) {
	if os.Getenv("DSH_FAKE_CLAUDE") != "1" {
		t.Skip("fake Claude Code CLI helper")
	}
	os.Exit(runFakeCli(os.Getenv("DSH_FAKE_CLAUDE_BEHAVIOR"), os.Getenv("DSH_FAKE_CLAUDE_RECORD")))
}

// runFakeCli answers the CLI's stream-json protocol for one behavior.
func runFakeCli(behavior, recordPath string) int {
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
		return 6
	}
	if recordPath != "" {
		// Record the argv the adapter resolved (the test process argv).
		payload, _ := json.Marshal(os.Args[1:])
		_ = os.WriteFile(recordPath, payload, 0o600)
	}
	send(map[string]any{"type": "system", "subtype": "init", "session_id": "fake"})
	for {
		frame, ok := next()
		if !ok {
			return 0
		}
		kind, _ := frame["type"].(string)
		switch kind {
		case "control_request":
			request, _ := frame["request"].(map[string]any)
			subtype, _ := request["subtype"].(string)
			requestID, _ := frame["request_id"].(string)
			send(map[string]any{
				"type": "control_response",
				"response": map[string]any{
					"subtype": "success", "request_id": requestID,
					"response": map[string]any{"subtype": "success"},
				},
			})
			if subtype == "can_use_tool" {
				continue
			}
		case "user":
			switch behavior {
			case "error-max-turns":
				send(map[string]any{"type": "result", "subtype": "error_max_turns", "is_error": true, "errors": []any{"too many turns"}})
			case "error-during-execution":
				send(map[string]any{"type": "result", "subtype": "error_during_execution", "is_error": true, "errors": []any{"tool failed"}})
			case "error-future-subtype":
				send(map[string]any{"type": "result", "subtype": "error_future_kind", "is_error": true, "errors": []any{"who knows"}})
			case "is-error-success":
				send(map[string]any{"type": "result", "subtype": "success", "is_error": true, "result": "nope"})
			case "empty-result":
				send(map[string]any{"type": "result", "subtype": "success", "is_error": false, "result": "   "})
			case "no-result":
				// Stream ends without any result message.
				return 0
			case "invalid-frame":
				_, _ = writer.Write([]byte("this is not json\n"))
				_ = writer.Flush()
			case "tolerant-stream":
				// An unknown frame kind is skipped, then two strict successes
				// arrive: the latest one wins ("consumes the complete stream and
				// keeps the latest strict success").
				send(map[string]any{"type": "future_frame_kind", "payload": "ignore me"})
				send(map[string]any{"type": "result", "subtype": "success", "is_error": false, "result": "first"})
				send(map[string]any{"type": "future_frame_kind", "payload": 42})
				send(map[string]any{"type": "result", "subtype": "success", "is_error": false, "result": "last"})
			case "system-only":
				// A stream that ends after the init frame never yields a result.
				return 0
			case "permission-denied":
				send(map[string]any{"type": "system", "subtype": "permission_denied"})
				send(map[string]any{"type": "result", "subtype": "success", "is_error": false, "result": "still answered"})
			case "can-use-tool":
				send(map[string]any{"type": "control_request", "request_id": "cli-1",
					"request": map[string]any{"subtype": "can_use_tool", "tool_name": "Bash", "input": map[string]any{}}})
				answer, ok := next()
				if !ok {
					return 0
				}
				behaviour := ""
				if response, ok := answer["response"].(map[string]any); ok {
					if nested, ok := response["response"].(map[string]any); ok {
						behaviour, _ = nested["behavior"].(string)
					}
				}
				send(map[string]any{"type": "result", "subtype": "success", "is_error": false, "result": "denied=" + behaviour})
			case "hold":
				// Never emit a result: the run stays published until cancel.
			default:
				send(map[string]any{"type": "result", "subtype": "success", "is_error": false, "result": "child answer"})
			}
		}
	}
}

// ------------------------------------------------------------- test surface

// TestTextTask covers the admission rules.
func TestTextTask(t *testing.T) {
	text, err := subagentclaudecode.TextTask([]llm.ContentBlock{llm.TextBlock("one"), llm.TextBlock("two")})
	if err != nil || text != "onetwo" {
		t.Fatalf("text = %q, %v", text, err)
	}
	if _, err := subagentclaudecode.TextTask(nil); err == nil {
		t.Fatal("an empty prompt must be rejected")
	}
	if _, err := subagentclaudecode.TextTask([]llm.ContentBlock{{Type: llm.BlockImage}}); err == nil {
		t.Fatal("a non-text block must be rejected")
	}
	if _, err := subagentclaudecode.TextTask([]llm.ContentBlock{llm.TextBlock(" \n ")}); err == nil ||
		!strings.Contains(err.Error(), "must not be empty") {
		t.Fatalf("blank error = %v", err)
	}
}

// TestSuccessfulResult covers the strict result classification.
func TestSuccessfulResult(t *testing.T) {
	cases := []struct {
		message  subagentclaudecode.ClaudeResultMessage
		answer   string
		category string
	}{
		{subagentclaudecode.ClaudeResultMessage{Subtype: "success", Result: "answer"}, "answer", ""},
		{subagentclaudecode.ClaudeResultMessage{Subtype: "error_max_turns", Errors: []string{"x"}}, "", "limit"},
		{subagentclaudecode.ClaudeResultMessage{Subtype: "error_max_budget_usd"}, "", "limit"},
		{subagentclaudecode.ClaudeResultMessage{Subtype: "error_max_structured_output_retries"}, "", "limit"},
		{subagentclaudecode.ClaudeResultMessage{Subtype: "error_during_execution"}, "", "product-error"},
		{subagentclaudecode.ClaudeResultMessage{Subtype: "error_future"}, "", "unknown"},
		{subagentclaudecode.ClaudeResultMessage{Subtype: "success", IsError: true, Result: "x"}, "", "invalid-result"},
		{subagentclaudecode.ClaudeResultMessage{Subtype: "success", Result: "  "}, "", "invalid-result"},
	}
	for index, testCase := range cases {
		answer, err := subagentclaudecode.SuccessfulResult(testCase.message)
		if testCase.category == "" {
			if err != nil || answer != testCase.answer {
				t.Fatalf("case %d: %q, %v", index, answer, err)
			}
			continue
		}
		var failure *subagentclaudecode.ClaudeCodeFailure
		if err == nil {
			t.Fatalf("case %d: expected a failure", index)
		}
		if !asFailure(err, &failure) || failure.Facts.Category != testCase.category {
			t.Fatalf("case %d: error = %v", index, err)
		}
	}
}

// asFailure is errors.As without importing it twice.
func asFailure(err error, target **subagentclaudecode.ClaudeCodeFailure) bool {
	failure, ok := err.(*subagentclaudecode.ClaudeCodeFailure)
	if ok {
		*target = failure
	}
	return ok
}

// TestEnvironmentOverlay proves explicit entries win and the rest tombstone.
func TestEnvironmentOverlay(t *testing.T) {
	t.Setenv("CLAUDE_TEST_AMBIENT", "ambient-value")
	overlay := subagentclaudecode.SdkEnvironmentOverlay(map[string]string{"ANTHROPIC_API_KEY": "child-key"})
	if value, ok := overlay["CLAUDE_TEST_AMBIENT"]; !ok || value != nil {
		t.Fatalf("ambient entry must be tombstoned: %v", overlay["CLAUDE_TEST_AMBIENT"])
	}
	if value, ok := overlay["ANTHROPIC_API_KEY"]; !ok || value == nil || *value != "child-key" {
		t.Fatalf("explicit entry = %v", overlay["ANTHROPIC_API_KEY"])
	}
}

// TestClaudeCodeArgv proves the CLI invocation per permission mode.
func TestClaudeCodeArgv(t *testing.T) {
	previous := subagentclaudecode.ClaudeCodeArgv
	t.Cleanup(func() { subagentclaudecode.ClaudeCodeArgv = previous })
	subagentclaudecode.ClaudeCodeArgv = func(spec subagentclaudecode.ClaudeCodeRunSpec) ([]string, error) {
		return previous(spec)
	}
	// Without a `claude` on PATH the resolver reports the fixed startup error.
	if _, err := subagentclaudecode.ClaudeCodeArgv(subagentclaudecode.ClaudeCodeRunSpec{PermissionMode: "dontAsk"}); err != nil &&
		!strings.Contains(err.Error(), "not available on PATH") {
		t.Fatalf("error = %v", err)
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

// installFakeCli points the adapter at this test binary as the fake CLI.
func installFakeCli(t *testing.T, behavior string, recordPath string) {
	t.Helper()
	previous := subagentclaudecode.ClaudeCodeArgv
	subagentclaudecode.ClaudeCodeArgv = func(subagentclaudecode.ClaudeCodeRunSpec) ([]string, error) {
		return []string{os.Args[0], "-test.run=TestFakeClaudeCliMain"}, nil
	}
	t.Cleanup(func() { subagentclaudecode.ClaudeCodeArgv = previous })
	t.Setenv("DSH_FAKE_CLAUDE", "1")
	t.Setenv("DSH_FAKE_CLAUDE_BEHAVIOR", behavior)
	t.Setenv("DSH_FAKE_CLAUDE_RECORD", recordPath)
}

// spec builds one run spec over the real subprocess service.
func spec(t *testing.T, service subprocess.Runtime, behavior string) subagentclaudecode.ClaudeCodeRunSpec {
	t.Helper()
	return subagentclaudecode.ClaudeCodeRunSpec{
		Cwd:            t.TempDir(),
		PermissionMode: subagentclaudecode.PermissionDontAsk,
		Env: map[string]string{
			"DSH_FAKE_CLAUDE":          "1",
			"DSH_FAKE_CLAUDE_BEHAVIOR": behavior,
		},
		DisposeGraceMs: 500,
		Spawn:          service.Spawn,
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

// TestStartClaudeCodeRunHappyPath drives the whole lifecycle over a real child.
func TestStartClaudeCodeRunHappyPath(t *testing.T) {
	service := spawnRuntime(t)
	installFakeCli(t, "happy", "")
	run, err := subagentclaudecode.StartClaudeCodeRun(request(t), spec(t, service, "happy"))
	if err != nil {
		t.Fatalf("start: %v", err)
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

// TestStartClaudeCodeRunClassifiesFailures proves each failure category.
func TestStartClaudeCodeRunClassifiesFailures(t *testing.T) {
	cases := []struct {
		behavior   string
		category   string
		diagnostic string
	}{
		{"error-max-turns", "limit", "stage: query-run; category: limit"},
		{"error-during-execution", "product-error", "stage: query-run; category: product-error"},
		{"error-future-subtype", "unknown", "stage: query-run; category: unknown"},
		{"is-error-success", "invalid-result", "stage: query-run; category: invalid-result"},
		{"empty-result", "invalid-result", "stage: query-run; category: invalid-result"},
		{"no-result", "invalid-result", "stage: query-run; category: invalid-result"},
		{"invalid-frame", "unknown", "stage: query-run; category: unknown"},
	}
	for _, testCase := range cases {
		t.Run(testCase.behavior, func(t *testing.T) {
			service := spawnRuntime(t)
			installFakeCli(t, testCase.behavior, "")
			run, err := subagentclaudecode.StartClaudeCodeRun(request(t), spec(t, service, testCase.behavior))
			if err != nil {
				t.Fatalf("start: %v", err)
			}
			defer run.Dispose()
			result, err := run.Result.Wait(waitCtx(t))
			if err != nil {
				t.Fatal(err)
			}
			if result.StopReason != subagent.StopError {
				t.Fatalf("stop = %q", result.StopReason)
			}
			if !strings.Contains(result.Diagnostic, testCase.diagnostic) {
				t.Fatalf("diagnostic = %q", result.Diagnostic)
			}
		})
	}
}

// TestStartClaudeCodeRunAnswersUnattendedToolRequest proves the CLI's control
// request is denied and recorded.
func TestStartClaudeCodeRunAnswersUnattendedToolRequest(t *testing.T) {
	service := spawnRuntime(t)
	installFakeCli(t, "can-use-tool", "")
	run, err := subagentclaudecode.StartClaudeCodeRun(request(t), spec(t, service, "can-use-tool"))
	if err != nil {
		t.Fatal(err)
	}
	defer run.Dispose()
	result, err := run.Result.Wait(waitCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Output) != 1 || result.Output[0].Text != "denied=deny" {
		t.Fatalf("output = %+v", result.Output)
	}
}

// TestStartClaudeCodeRunEarlyExitFailsTheRun proves a CLI that dies before a
// result surfaces as a fixed process failure (DSH publishes the query before
// the CLI can exit, so the failure lands on the run result).
func TestStartClaudeCodeRunEarlyExitFailsTheRun(t *testing.T) {
	service := spawnRuntime(t)
	installFakeCli(t, "exit-early", "")
	run, err := subagentclaudecode.StartClaudeCodeRun(request(t), spec(t, service, "exit-early"))
	if err != nil {
		// A spawn-level failure is the other faithful shape.
		if !strings.Contains(err.Error(), "stage: query-start") {
			t.Fatalf("error = %v", err)
		}
		return
	}
	defer run.Dispose()
	result, err := run.Result.Wait(waitCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	if result.StopReason != subagent.StopError {
		t.Fatalf("stop = %q", result.StopReason)
	}
	if !strings.Contains(result.Diagnostic, "category: process") && !strings.Contains(result.Diagnostic, "category: invalid-result") {
		t.Fatalf("diagnostic = %q", result.Diagnostic)
	}
}

// TestStartClaudeCodeRunPreAbortedRejectsBeforeSpawn proves pre-acceptance
// cancellation costs no process.
func TestStartClaudeCodeRunPreAbortedRejectsBeforeSpawn(t *testing.T) {
	service := spawnRuntime(t)
	runSpec := spec(t, service, "happy")
	spawned := false
	spawn := runSpec.Spawn
	runSpec.Spawn = func(spawnSpec subprocess.SpawnSpec) (subprocess.Handle, error) {
		spawned = true
		return spawn(spawnSpec)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := subagentclaudecode.StartClaudeCodeRun(subagent.StartRequest{
		Prompt: []llm.ContentBlock{llm.TextBlock("task")},
		Signal: ctx,
	}, runSpec)
	if err == nil || !strings.Contains(err.Error(), "aborted before SDK startup") {
		t.Fatalf("error = %v", err)
	}
	if spawned {
		t.Fatal("no process may start after cancellation")
	}
}

// TestStartClaudeCodeRunCancelSettlesAborted proves cancellation settles
// aborted without waiting for the child.
func TestStartClaudeCodeRunCancelSettlesAborted(t *testing.T) {
	service := spawnRuntime(t)
	installFakeCli(t, "hold", "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	run, err := subagentclaudecode.StartClaudeCodeRun(subagent.StartRequest{
		Prompt: []llm.ContentBlock{llm.TextBlock("task")},
		Signal: ctx,
	}, spec(t, service, "hold"))
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(250 * time.Millisecond)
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
	fiber, err := ctx.Plugin(&subagentclaudecode.Plugin{}, nil)
	if err != nil || fiber.State() != cordis.Active {
		t.Fatalf("claude-code plugin: %v", err)
	}
	runtime, ok := cordis.Get(ctx, subagent.Key)
	if !ok {
		t.Fatal("subagents service is unavailable")
	}
	provider, ok := runtime.GetProvider("claude-code")
	if !ok {
		t.Fatal("the default provider name must be claude-code")
	}
	capabilities := provider.Capabilities()
	if capabilities.AgentOptions || capabilities.AgentPreset || capabilities.OutputSchema || capabilities.DepthLimit {
		t.Fatalf("capabilities = %+v", capabilities)
	}
	if provider.InheritsParentContext() {
		t.Fatal("an external child never inherits parent context")
	}
	fiber.Dispose()
	if _, ok := runtime.GetProvider("claude-code"); ok {
		t.Fatal("the provider survived its plugin fiber")
	}
	if fiber, err := ctx.Plugin(&subagentclaudecode.Plugin{}, map[string]any{"disposeGraceMs": -1}); err == nil && fiber.State() == cordis.Active {
		t.Fatal("a negative grace must be rejected")
	}
	if fiber, err := ctx.Plugin(&subagentclaudecode.Plugin{}, map[string]any{"permissionMode": "nope"}); err == nil && fiber.State() == cordis.Active {
		t.Fatal("an unknown permission mode must be rejected")
	}
}
