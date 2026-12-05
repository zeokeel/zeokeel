//go:build windows

// Ports the two Windows-only suites of DSH packages/shell/tool-pwsh:
//
//   - tests/integration.spec.ts: the REAL pwsh executor under the tool, with
//     the argv/encoding/exit-code contract (the command reaches PowerShell as
//     one argv element behind the UTF-8 preamble).
//   - tests/loader.spec.ts: the row composed by name into a real service
//     stack (jobs, subprocess, shell, shell-env, working-directory, agent
//     loop) rather than a hand-wired fixture.
//
// Both need a real `pwsh` binary. They run on the Windows runner
// (.github/workflows/windows-parity.yml, where PowerShell 7 is preinstalled);
// DSH skips them the same way when pwsh is missing. ZEOKEEL_REQUIRE_PWSH=1
// turns the skip into a failure so CI can tell "environment missing" from a
// real regression.

package toolpwsh

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	jobslocal "github.com/zeokeel/zeokeel/packages/jobs/jobs-local"
	tooljobs "github.com/zeokeel/zeokeel/packages/jobs/tool-jobs"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	pwshlocal "github.com/zeokeel/zeokeel/packages/shell/pwsh-local"
	shellenv "github.com/zeokeel/zeokeel/packages/shell/shell-env"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// requirePwsh skips (or, with ZEOKEEL_REQUIRE_PWSH=1, fails) when no pwsh
// binary is installed: DSH's own integration and loader suites are
// `describe.skipIf(!hasPwsh)` for the same reason.
func requirePwsh(t *testing.T) string {
	t.Helper()
	path, err := exec.LookPath("pwsh")
	if err == nil && path != "" {
		return path
	}
	if os.Getenv("ZEOKEEL_REQUIRE_PWSH") == "1" {
		t.Fatalf("environment missing: pwsh is not on PATH, and ZEOKEEL_REQUIRE_PWSH=1 "+
			"forbids skipping (lookPath error: %v)", err)
	}
	t.Skip("environment missing: pwsh is not on PATH; skipping the real-PowerShell suites")
	return ""
}

// withRealPwsh mounts the real local PowerShell executor as `ctx.shell`.
func (e *env) withRealPwsh() *env {
	mount(e.t, e.root, &pwshlocal.Plugin{}, map[string]any{"timeoutMs": 20_000.0, "graceMs": 500})
	return e
}

// realPwshHarness is the composed stack: real services, the real executor,
// and the row.
func realPwshHarness(t *testing.T) (*env, string) {
	t.Helper()
	directory := t.TempDir()
	e := base(t).withFs(directory).withSubprocess().withRealPwsh().toolPwsh(nil)
	return e, directory
}

// TestRealPwshExecutesTheCommandThroughOneArgvElement is the integration
// contract: the command is one argv element under the UTF-8 preamble, so
// quotes, backslashes and percent signs reach PowerShell verbatim instead of
// being re-parsed by a shell.
func TestRealPwshExecutesTheCommandThroughOneArgvElement(t *testing.T) {
	requirePwsh(t)
	e, directory := realPwshHarness(t)
	agent := e.agent(directory)
	command := `Write-Output 'x"y\z %PATH% $HOME'`
	result := e.call(agent, "pwsh", map[string]any{"command": command, "description": "argv contract"})
	var value PwshForegroundValue
	if err := unmarshalResult(t, result, &value); err != nil {
		t.Fatal(err)
	}
	if value.ExitCode == nil || *value.ExitCode != 0 {
		t.Fatalf("exit = %v, stderr = %q", value.ExitCode, value.Stderr.Text)
	}
	if !strings.Contains(value.Stdout.Text, `x"y\z %PATH% $HOME`) {
		// The single-quoted literal must survive untouched (no cmd.exe, no
		// shell re-tokenization).
		t.Fatalf("stdout = %q", value.Stdout.Text)
	}
	// PowerShell 7, not Windows PowerShell: DSH's pwsh tool is a PowerShell
	// dialect contract, and `pwsh` is the only supported executable.
	version := e.call(agent, "pwsh", map[string]any{
		"command": "$PSVersionTable.PSVersion.Major", "description": "version"})
	if text(version) == "" || !strings.Contains(text(version), "7") {
		t.Fatalf("PowerShell major version = %q", text(version))
	}
}

// TestRealPwshRoundTripsUtf8OutputAndArguments covers the encoding half: the
// executor's UTF-8 preamble makes both directions byte-identical, so a
// non-ASCII argument and its echoed output survive.
func TestRealPwshRoundTripsUtf8OutputAndArguments(t *testing.T) {
	requirePwsh(t)
	e, directory := realPwshHarness(t)
	agent := e.agent(directory)
	payload := "héllo 世界 → ok"
	result := e.call(agent, "pwsh", map[string]any{
		"command":     "$s = '" + payload + "'; Write-Output $s; [Console]::Out.Flush()",
		"description": "unicode round trip",
	})
	var value PwshForegroundValue
	if err := unmarshalResult(t, result, &value); err != nil {
		t.Fatal(err)
	}
	if value.ExitCode == nil || *value.ExitCode != 0 {
		t.Fatalf("exit = %v, stderr = %q", value.ExitCode, value.Stderr.Text)
	}
	if !strings.Contains(value.Stdout.Text, payload) {
		t.Fatalf("stdout = %q, want it to carry %q", value.Stdout.Text, payload)
	}
}

// TestRealPwshReportsExitCodesAndStderr covers the exit-code half: a non-zero
// exit is data in the result text (never a tool error), stderr is kept apart,
// and the exit code reaches the canonical value.
func TestRealPwshReportsExitCodesAndStderr(t *testing.T) {
	requirePwsh(t)
	e, directory := realPwshHarness(t)
	agent := e.agent(directory)
	result := e.call(agent, "pwsh", map[string]any{
		"command":     "[Console]::Error.WriteLine('boom'); Write-Output 'before'; exit 9",
		"description": "exit code and stderr",
	})
	if result.IsError {
		t.Fatalf("a non-zero exit must not be a tool error: %s", text(result))
	}
	var value PwshForegroundValue
	if err := unmarshalResult(t, result, &value); err != nil {
		t.Fatal(err)
	}
	if value.ExitCode == nil || *value.ExitCode != 9 {
		t.Fatalf("exit = %v", value.ExitCode)
	}
	if !strings.Contains(value.Stdout.Text, "before") {
		t.Fatalf("stdout = %q", value.Stdout.Text)
	}
	if !strings.Contains(value.Stderr.Text, "boom") {
		t.Fatalf("stderr = %q", value.Stderr.Text)
	}
	if got := text(result); !strings.Contains(got, "[exit code: 9]") || !strings.Contains(got, "[stderr]") {
		t.Fatalf("result text = %q", got)
	}
}

// TestRealPwshRunsInTheSessionCwd covers the cwd resolution: the executor
// runs the command in the session directory (or the resolved `workdir`).
func TestRealPwshRunsInTheSessionCwd(t *testing.T) {
	requirePwsh(t)
	e, directory := realPwshHarness(t)
	agent := e.agent(directory)
	result := e.call(agent, "pwsh", map[string]any{
		"command": "(Get-Location).Path", "description": "cwd"})
	var value PwshForegroundValue
	if err := unmarshalResult(t, result, &value); err != nil {
		t.Fatal(err)
	}
	if value.ExitCode == nil || *value.ExitCode != 0 {
		t.Fatalf("exit = %v, stderr = %q", value.ExitCode, value.Stderr.Text)
	}
	reported := strings.TrimSpace(value.Stdout.Text)
	if !sameDirectory(t, reported, directory) {
		t.Fatalf("child cwd = %q, want %q", reported, directory)
	}
	// A relative workdir resolves against the session cwd.
	nested := filepath.Join(directory, "nested")
	if err := os.Mkdir(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	result = e.call(agent, "pwsh", map[string]any{
		"command": "Split-Path -Leaf (Get-Location).Path", "description": "workdir", "workdir": "nested"})
	if got := text(result); !strings.Contains(got, "nested") {
		t.Fatalf("workdir result = %q", got)
	}
}

// sameDirectory compares two spellings of a directory (case-insensitive,
// 8.3-safe) by identity.
func sameDirectory(t *testing.T, left, right string) bool {
	t.Helper()
	leftInfo, err := os.Stat(left)
	if err != nil {
		return false
	}
	rightInfo, err := os.Stat(right)
	if err != nil {
		return false
	}
	return os.SameFile(leftInfo, rightInfo)
}

// TestRealPwshTimeoutKillsTheCommand covers the timeout marker: a foreground
// command that outlives its `timeoutMs` is killed and the result carries the
// timeout notice with a null exit code.
func TestRealPwshTimeoutKillsTheCommand(t *testing.T) {
	requirePwsh(t)
	e, directory := realPwshHarness(t)
	agent := e.agent(directory)
	result := e.call(agent, "pwsh", map[string]any{
		"command": "Start-Sleep -Seconds 30", "description": "timeout", "timeoutMs": 1500.0})
	got := text(result)
	var value PwshForegroundValue
	if err := unmarshalResult(t, result, &value); err != nil {
		t.Fatal(err)
	}
	if !value.TimedOut || !strings.Contains(got, "[timed out after 1500ms]") {
		t.Fatalf("result = %q (timedOut=%v)", got, value.TimedOut)
	}
}

// pwshLoop is DSH's `harness()` for tool-pwsh: the same dependency set the
// production row mounts (jobs, subprocess, shell, shell-env,
// working-directory) plus the REAL pwsh executor and the agent loop.
type pwshLoop struct {
	t       *testing.T
	root    cordis.Context
	adapter *agentlooptestkit.MockAdapter
	harness *agentlooptestkit.Harness
}

func newPwshLoop(t *testing.T, adapter *agentlooptestkit.MockAdapter) *pwshLoop {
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
	mount(t, root, &jobslocal.Plugin{}, nil)
	mount(t, root, &tooljobs.Plugin{}, nil)
	mount(t, root, subprocesslocal.Plugin{}, nil)
	mount(t, root, &shellenv.Plugin{}, nil)
	mount(t, root, &pwshlocal.Plugin{}, map[string]any{"timeoutMs": 20_000.0, "graceMs": 500})
	mount(t, root, &Plugin{}, nil)
	runtime, _ := cordis.Get(root, llm.Key)
	if _, err := runtime.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	return &pwshLoop{t: t, root: root, adapter: adapter, harness: harness}
}

// followup sends one user message and waits for the agent to finish.
func (l *pwshLoop) followup(agent coreagent.Agent, text string) {
	l.t.Helper()
	if err := agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		l.t.Fatal(err)
	}
	idle, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := agent.WhenIdle(idle); err != nil {
		l.t.Fatalf("agent did not become idle: %v", err)
	}
}

// TestTheRowComposesIntoARealStackAndRunsPwsh is the loader-composition
// smoke: the row mounts by name into the real dependency set, the model's
// `pwsh` call reaches the REAL PowerShell, and the captured output is
// registered in the `jobs` runtime vocabulary.
func TestTheRowComposesIntoARealStackAndRunsPwsh(t *testing.T) {
	requirePwsh(t)
	adapter := agentlooptestkit.NewMockAdapter(
		agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("call-1", "pwsh",
			map[string]any{"command": "Write-Output 'loader-ok'", "description": "loader smoke"}, "")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("The command printed loader-ok.")),
	)
	loop := newPwshLoop(t, adapter)
	directory := t.TempDir()
	agent, err := loop.harness.Create(session.SessionID("pwsh-loader-smoke"),
		&coreagent.AgentOptions{Provider: "mock", Model: "mock"},
		&session.SessionHeaderMeta{Cwd: directory})
	if err != nil {
		t.Fatal(err)
	}
	loop.followup(agent, "run the loader smoke command")

	log := agent.Session().SnapshotEvents(0, -1)
	var call *session.SessionEvent
	var result *session.SessionEvent
	for index := range log {
		switch log[index].Type {
		case session.EventToolCall:
			call = &log[index]
		case session.EventToolResult:
			result = &log[index]
		}
	}
	if call == nil || result == nil {
		t.Fatalf("the loop produced no tool call/result: %+v", log)
	}
	decoded, err := session.DecodeData[session.ToolCallData](*call)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Name != ToolName {
		t.Fatalf("tool name = %q, want %q", decoded.Name, ToolName)
	}
	if !strings.Contains(toolResultText(t, *result), "loader-ok") {
		t.Fatalf("tool result = %q", toolResultText(t, *result))
	}
}

// toolResultText is DSH's `resultText`: the concatenated text blocks.
func toolResultText(t *testing.T, event session.SessionEvent) string {
	t.Helper()
	if event.Type != session.EventToolResult {
		return ""
	}
	data, err := session.DecodeData[session.ToolResultData](event)
	if err != nil {
		t.Fatal(err)
	}
	parts := []string{}
	for _, block := range data.Message.Content {
		if block.Type == llm.BlockText {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "")
}
