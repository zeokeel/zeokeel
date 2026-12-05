// Remaining DSH packages/subagent/subagent-dsh-sdk/tests/
// subagent-dsh-sdk.spec.ts cases that PARITY.md listed as not yet translated:
// concurrent children with complete per-run route overrides, ambient-credential
// scrubbing versus explicit config env, and cross-run diagnostic isolation. Each
// case runs a real fake SDK runtime subprocess (the package's fixture), and the
// per-run record file proves which handshake each child received.

package subagentdshsdk_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	agent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	subagentdshsdk "github.com/zeokeel/zeokeel/packages/subagent/subagent-dsh-sdk"
)

// startSdkRun starts one run over the fake runtime.
func startSdkRun(t *testing.T, runSpec subagentdshsdk.SdkRunSpec, options *agent.AgentOptions) *subagent.Run {
	t.Helper()
	cwd := runSpec.Cwd
	if _, err := os.Stat(cwd); err != nil {
		t.Fatalf("cwd: %v", err)
	}
	run, err := subagentdshsdk.StartSdkRun(subagent.StartRequest{
		Prompt:       []llm.ContentBlock{llm.TextBlock("do the task")},
		Signal:       context.Background(),
		AgentOptions: options,
	}, runSpec)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	return run
}

// TestSdkIsolatesCompletePerRunRouteOverridesOnConcurrentChildren ports
// "isolates complete per-run route overrides on concurrent children": two
// overlapping children each receive their own provider/model/effort/maxTokens,
// and neither inherits the other's request override.
func TestSdkIsolatesCompletePerRunRouteOverridesOnConcurrentChildren(t *testing.T) {
	dir := t.TempDir()
	record := filepath.Join(dir, "initialize.jsonl")
	installFakeRuntime(t, "happy", record)
	ctx := cordis.Root()
	t.Cleanup(func() { ctx.DisposeAll() })
	mountHost(t, ctx)
	if fiber, err := ctx.Plugin(&subagentdshsdk.Plugin{}, map[string]any{
		"dshHome":   t.TempDir(),
		"provider":  "deepseek-official",
		"model":     "deepseek-v4-flash",
		"maxTokens": 4096,
		"env":       map[string]any{"DSH_FAKE_SDK_RECORD": record},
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
	firstCap := 111
	secondCap := 222
	startRun := func(providerName, model, effort string, maxTokens int) *subagent.Run {
		t.Helper()
		run, err := starter.Start(subagent.ResolvedStartRequest{
			StartRequest: subagent.StartRequest{
				Prompt: []llm.ContentBlock{llm.TextBlock("task")},
				Signal: context.Background(),
				AgentOptions: &agent.AgentOptions{
					Provider: providerName, Model: model,
					ReasoningEffort: llm.ReasoningEffortID(effort), MaxTokens: &maxTokens,
				},
			},
			Cwd: t.TempDir(),
		})
		if err != nil {
			t.Fatalf("start %s: %v", providerName, err)
		}
		return run
	}
	first := startRun("provider-a", "model-a", "high", firstCap)
	second := startRun("provider-b", "model-b", "max", secondCap)
	if _, err := first.Result.Wait(waitCtx(t)); err != nil {
		t.Fatalf("first result: %v", err)
	}
	if _, err := second.Result.Wait(waitCtx(t)); err != nil {
		t.Fatalf("second result: %v", err)
	}
	records := readInitializeAll(t, record)
	if len(records) != 2 {
		t.Fatalf("initialize count = %d (%v)", len(records), records)
	}
	byProvider := map[string]map[string]any{}
	for _, params := range records {
		name, _ := params["provider"].(string)
		byProvider[name] = params
	}
	assertRoute := func(name, model, effort string, maxTokens float64) {
		t.Helper()
		params, ok := byProvider[name]
		if !ok {
			t.Fatalf("no initialize for %s in %v", name, records)
		}
		if params["model"] != model {
			t.Fatalf("%s model = %v", name, params["model"])
		}
		if params["reasoningEffort"] != effort {
			t.Fatalf("%s reasoningEffort = %v", name, params["reasoningEffort"])
		}
		if got, _ := params["maxTokens"].(float64); got != maxTokens {
			t.Fatalf("%s maxTokens = %v, want %v", name, params["maxTokens"], maxTokens)
		}
	}
	assertRoute("provider-a", "model-a", "high", 111)
	assertRoute("provider-b", "model-b", "max", 222)
	if err := first.Dispose(); err != nil {
		t.Fatalf("first dispose: %v", err)
	}
	if err := second.Dispose(); err != nil {
		t.Fatalf("second dispose: %v", err)
	}
}

// readInitializeAll decodes every recorded initialize params object.
func readInitializeAll(t *testing.T, path string) []map[string]any {
	t.Helper()
	payload, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	records := []map[string]any{}
	for _, line := range strings.Split(string(payload), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var params map[string]any
		if err := json.Unmarshal([]byte(line), &params); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		records = append(records, params)
	}
	return records
}

// TestSdkScrubsAmbientCredentialsButForwardsExplicitConfigEnv ports "scrubs
// ambient credentials but forwards explicit config env": the child starts from
// the scrubbed parent environment plus the explicit entries only.
func TestSdkScrubsAmbientCredentialsButForwardsExplicitConfigEnv(t *testing.T) {
	installFakeRuntime(t, "happy", "")
	t.Setenv("DSH_TEST_AMBIENT_SECRET_KEY", "leak-me-not")
	t.Setenv("DEEPSEEK_API_KEY", "ambient-key")
	runSpec := spec(t)
	runSpec.Env["DSH_FAKE_SDK_ECHO_ENV"] = "DSH_TEST_AMBIENT_SECRET_KEY,DEEPSEEK_API_KEY"
	runSpec.Env["DEEPSEEK_API_KEY"] = "explicit-child-key"
	run := startSdkRun(t, runSpec, nil)
	result, err := run.Result.Wait(waitCtx(t))
	if err != nil {
		t.Fatalf("result: %v", err)
	}
	if err := run.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	text := joinedText(result.Output)
	if !strings.Contains(text, "DSH_TEST_AMBIENT_SECRET_KEY=absent") {
		t.Fatalf("ambient credentials must be scrubbed: %q", text)
	}
	if !strings.Contains(text, "DEEPSEEK_API_KEY=explicit-child-key") {
		t.Fatalf("explicit config env must be forwarded: %q", text)
	}
}

// TestSdkKeepsChildDiagnosticsIsolatedAcrossConcurrentRuns ports "keeps child
// diagnostics isolated across concurrent runs": each child's terminal reason
// produces its own fixed diagnostic.
func TestSdkKeepsChildDiagnosticsIsolatedAcrossConcurrentRuns(t *testing.T) {
	installFakeRuntime(t, "happy", "")
	errorSpec := spec(t)
	errorSpec.Env["DSH_FAKE_SDK_BEHAVIOR"] = "error-turn"
	unknownSpec := spec(t)
	unknownSpec.Env["DSH_FAKE_SDK_BEHAVIOR"] = "unknown-reason"
	errored := startSdkRun(t, errorSpec, nil)
	unknown := startSdkRun(t, unknownSpec, nil)
	errorResult, err := errored.Result.Wait(waitCtx(t))
	if err != nil {
		t.Fatalf("errored result: %v", err)
	}
	unknownResult, err := unknown.Result.Wait(waitCtx(t))
	if err != nil {
		t.Fatalf("unknown result: %v", err)
	}
	if !strings.Contains(errorResult.Diagnostic, "category: child-error") {
		t.Fatalf("errored diagnostic = %q", errorResult.Diagnostic)
	}
	if strings.Contains(errorResult.Diagnostic, "child-unknown") {
		t.Fatalf("errored diagnostic leaked the other child: %q", errorResult.Diagnostic)
	}
	if !strings.Contains(unknownResult.Diagnostic, "category: child-unknown") {
		t.Fatalf("unknown diagnostic = %q", unknownResult.Diagnostic)
	}
	if strings.Contains(unknownResult.Diagnostic, "category: child-error") {
		t.Fatalf("unknown diagnostic leaked the other child: %q", unknownResult.Diagnostic)
	}
	if err := errored.Dispose(); err != nil {
		t.Fatalf("errored dispose: %v", err)
	}
	if err := unknown.Dispose(); err != nil {
		t.Fatalf("unknown dispose: %v", err)
	}
}

// joinedText joins the text blocks of one result.
func joinedText(output []llm.ContentBlock) string {
	var builder strings.Builder
	for _, block := range output {
		if block.Type == llm.BlockText {
			builder.WriteString(block.Text)
		}
	}
	return builder.String()
}
