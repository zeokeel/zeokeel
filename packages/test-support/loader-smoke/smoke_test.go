// Port of DSH packages/test-support/loader-smoke/tests/{loader-smoke,agent-turn}.spec.ts.
//
// The subprocess cases drive the Go test binary itself as a stand-in for a
// real app bin (DSH drives `tsx`/`node <bin>`); the agent-turn case drives a
// real agent loop through agent-loop-testkit.

package loadersmoke_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
	loadersmoke "github.com/zeokeel/zeokeel/packages/test-support/loader-smoke"
)

// TestHelperProcess is the fixture bin: it reports its cwd, homes, stdin and
// exit code, and can be told to hang or fail.
func TestHelperProcess(t *testing.T) {
	mode := os.Getenv("SMOKE_HELPER_MODE")
	if mode == "" {
		t.Skip("not a smoke helper invocation")
	}
	switch mode {
	case "hang":
		time.Sleep(10 * time.Second)
		return
	case "fail":
		os.Exit(3)
	}
	cwd, _ := os.Getwd()
	stdin, _ := os.ReadFile("/dev/null")
	_ = stdin
	os.Stdout.WriteString("cwd=" + cwd + "\n")
	os.Stdout.WriteString("home=" + os.Getenv("ZEOKEEL_HOME") + "\n")
	os.Stdout.WriteString("agents=" + os.Getenv("ZEOKEEL_AGENTS_HOME") + "\n")
	os.Stdout.WriteString("dsh_home=" + os.Getenv("DSH_HOME") + "\n")
	os.Stdout.WriteString("smoke_env=" + os.Getenv("SMOKE_EXTRA") + "\n")
	os.Stdout.WriteString("proxy=" + os.Getenv("HTTPS_PROXY") + "|" + os.Getenv("http_proxy") + "|" + os.Getenv("NO_PROXY") + "\n")
}

// helperCommand returns the test binary and its helper flag.
func helperCommand(t *testing.T) []string {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return []string{executable, "-test.run=TestHelperProcess"}
}

func TestBootsAFixtureInAnIsolatedCwdAndCleansItUp(t *testing.T) {
	command := helperCommand(t)
	prepared, inspected := "", ""
	createdCwd := ""
	result, err := loadersmoke.RunLoaderSmoke(loadersmoke.LoaderSmokeOptions{
		Label:         "fixture",
		Command:       command[0],
		Args:          command[1:],
		TempDirPrefix: "smoke-",
		Env:           map[string]string{"SMOKE_HELPER_MODE": "report", "SMOKE_EXTRA": "value"},
		Prepare: func(cwd string) error {
			prepared = cwd
			createdCwd = cwd
			return os.WriteFile(filepath.Join(cwd, "prepared.txt"), []byte("x"), 0o644)
		},
		Inspect: func(cwd string) error {
			inspected = cwd
			if _, err := os.Stat(filepath.Join(cwd, "prepared.txt")); err != nil {
				t.Errorf("prepare artifact missing: %v", err)
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if prepared != inspected || prepared == "" {
		t.Fatalf("prepared = %q inspected = %q", prepared, inspected)
	}
	// The child reports its physical cwd (getcwd), as Node's process.cwd()
	// does; the generated dir is not realpath'd (DSH mkdtemp), so compare the
	// resolved form when the temp root is a symlink (macOS /var).
	// (The generated dir is already removed; resolve its parent.)
	parent, err := filepath.EvalSymlinks(filepath.Dir(prepared))
	if err != nil {
		t.Fatal(err)
	}
	physical := filepath.Join(parent, filepath.Base(prepared))
	for _, marker := range []string{
		"cwd=" + physical,
		"home=" + filepath.Join(prepared, ".zeokeel"),
		"agents=" + filepath.Join(prepared, ".agents"),
		"dsh_home=\n",
		"smoke_env=value",
	} {
		if !strings.Contains(result.Stdout, marker) {
			t.Fatalf("stdout misses %q:\n%s", marker, result.Stdout)
		}
	}
	if _, err := os.Stat(createdCwd); !os.IsNotExist(err) {
		t.Fatalf("harness-owned cwd still exists: %v", err)
	}
}

// TestClearsInheritedProxyNames covers DSH's `clearedProxyEnv()` overlay: a
// replayed session must reach the fixture server, not a developer's proxy.
func TestClearsInheritedProxyNames(t *testing.T) {
	command := helperCommand(t)
	t.Setenv("HTTPS_PROXY", "http://parent-proxy.example:3128")
	t.Setenv("http_proxy", "http://parent-proxy.example:3128")
	t.Setenv("NO_PROXY", "localhost")
	result, err := loadersmoke.RunLoaderSmoke(loadersmoke.LoaderSmokeOptions{
		Label:         "proxy-cleared",
		Command:       command[0],
		Args:          command[1:],
		TempDirPrefix: "smoke-proxy-",
		Env:           map[string]string{"SMOKE_HELPER_MODE": "report"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Stdout, "proxy=||\n") {
		t.Fatalf("inherited proxies survived: %s", result.Stdout)
	}
	// An explicit override still wins, so a smoke that needs a proxy can name one.
	result, err = loadersmoke.RunLoaderSmoke(loadersmoke.LoaderSmokeOptions{
		Label:         "proxy-override",
		Command:       command[0],
		Args:          command[1:],
		TempDirPrefix: "smoke-proxy-",
		Env: map[string]string{
			"SMOKE_HELPER_MODE": "report",
			"HTTPS_PROXY":       "http://fixture.example:8080",
			"NO_PROXY":          "fixture.example",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Stdout, "proxy=http://fixture.example:8080||fixture.example\n") {
		t.Fatalf("override lost: %s", result.Stdout)
	}
}

func TestKeepsACallerProvidedCwdAndReportsDesignedFailures(t *testing.T) {
	command := helperCommand(t)
	cwd := t.TempDir()
	expected := 3
	if _, err := loadersmoke.RunLoaderSmoke(loadersmoke.LoaderSmokeOptions{
		Label:            "designed-failure",
		Command:          command[0],
		Args:             command[1:],
		Cwd:              cwd,
		Env:              map[string]string{"SMOKE_HELPER_MODE": "fail"},
		ExpectedExitCode: &expected,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cwd); err != nil {
		t.Fatalf("caller-provided cwd removed: %v", err)
	}
	// An unexpected success still fails the smoke.
	_, err := loadersmoke.RunLoaderSmoke(loadersmoke.LoaderSmokeOptions{
		Label:            "unexpected-success",
		Command:          command[0],
		Args:             command[1:],
		Cwd:              cwd,
		Env:              map[string]string{"SMOKE_HELPER_MODE": "report"},
		ExpectedExitCode: &expected,
	})
	if err == nil || !strings.Contains(err.Error(), "exited 0 (expected 3)") {
		t.Fatalf("err = %v", err)
	}
	_, err = loadersmoke.RunLoaderSmoke(loadersmoke.LoaderSmokeOptions{
		Label:   "plain-failure",
		Command: command[0],
		Args:    command[1:],
		Cwd:     cwd,
		Env:     map[string]string{"SMOKE_HELPER_MODE": "fail"},
	})
	if err == nil || !strings.Contains(err.Error(), "exited 3 (expected 0)") {
		t.Fatalf("err = %v", err)
	}
}

func TestEnforcesTheProcessDeadline(t *testing.T) {
	command := helperCommand(t)
	_, err := loadersmoke.RunLoaderSmoke(loadersmoke.LoaderSmokeOptions{
		Label:            "hang",
		Command:          command[0],
		Args:             command[1:],
		TempDirPrefix:    "smoke-hang-",
		Env:              map[string]string{"SMOKE_HELPER_MODE": "hang"},
		ProcessTimeoutMs: 150,
	})
	if err == nil || !strings.Contains(err.Error(), "did not exit within 0s") {
		t.Fatalf("err = %v", err)
	}
}

func TestAddsUsageAcrossSteps(t *testing.T) {
	cacheRead, cacheWrite := 4, 6
	total := loadersmoke.AddUsage(nil, llm.TokenUsage{InputTokens: 1, OutputTokens: 2, CacheReadTokens: &cacheRead})
	if total.InputTokens != 1 || total.OutputTokens != 2 || total.CacheReadTokens == nil || *total.CacheReadTokens != 4 {
		t.Fatalf("total = %+v", total)
	}
	if total.CacheWriteTokens != nil || total.ReasoningTokens != nil {
		t.Fatalf("absent counters materialized: %+v", total)
	}
	next := loadersmoke.AddUsage(total, llm.TokenUsage{InputTokens: 3, OutputTokens: 4, CacheWriteTokens: &cacheWrite})
	if next.InputTokens != 4 || next.OutputTokens != 6 {
		t.Fatalf("summed = %+v", next)
	}
	if next.CacheReadTokens == nil || *next.CacheReadTokens != 4 {
		t.Fatalf("cacheRead = %+v", next.CacheReadTokens)
	}
	if next.CacheWriteTokens == nil || *next.CacheWriteTokens != 6 {
		t.Fatalf("cacheWrite = %+v", next.CacheWriteTokens)
	}
}

func TestDrivesOneFixtureTurnThroughTheRealAgentLoop(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(root, nil); err != nil {
		t.Fatal(err)
	}
	runtime, ok := cordis.Get(root, llm.Key)
	if !ok || runtime == nil {
		t.Fatal("llm service missing")
	}
	if _, err := runtime.RegisterAdapter(root, []string{"fixture"}, fixtureAdapter{}); err != nil {
		t.Fatal(err)
	}
	harness, err := agentlooptestkit.MountHarness(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := harness.Create(session.SessionID("fixture-turn"), &coreagent.AgentOptions{Provider: "fixture", Model: "fixture"}, nil); err != nil {
		t.Fatal(err)
	}
	var observed []string
	result, err := loadersmoke.RunFixtureTurn(root, loadersmoke.FixtureTurnOptions{
		Task: "say hello",
		OnEvent: func(_ session.SessionID, event session.SessionEvent) {
			observed = append(observed, event.Type)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Output != "hello from the fixture" {
		t.Fatalf("output = %q", result.Output)
	}
	if result.SessionID != session.SessionID("fixture-turn") {
		t.Fatalf("sessionId = %q", result.SessionID)
	}
	if result.Usage == nil || result.Usage.InputTokens != 7 || result.Usage.OutputTokens != 3 {
		t.Fatalf("usage = %+v", result.Usage)
	}
	seenAssistant := false
	for _, eventType := range observed {
		if eventType == session.EventAssistantMessage {
			seenAssistant = true
		}
	}
	if !seenAssistant {
		t.Fatalf("observer missed the assistant message: %v", observed)
	}
}

// fixtureAdapter answers every request with one text block.
type fixtureAdapter struct{}

// Stream implements llm.LlmAdapter.
func (fixtureAdapter) Stream(*llm.GenerateOptions) llm.ChunkStream {
	text := "hello from the fixture"
	return func(yield func(llm.StreamChunk, error) bool) {
		chunks := []llm.StreamChunk{
			llm.BlockStartChunk(0, llm.BlockText),
			llm.TextDeltaChunk(0, text),
			llm.BlockEndChunk(0, llm.TextBlock(text)),
			llm.UsageChunk(llm.TokenUsage{InputTokens: 7, OutputTokens: 3}),
			llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil),
		}
		for _, chunk := range chunks {
			if !yield(chunk, nil) {
				return
			}
		}
	}
}

// TestContextImport keeps context referenced for the observer signature.
var _ = context.Background
