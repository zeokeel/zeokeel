// Go tests modeled on DSH tests/controller.spec.ts Agent-terminal cases
// (openForAgent, readScreen, takeover, limits, confinement and history),
// against a real PTY from subprocess-local.

package terminalcontroller

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
)

// passthroughSandbox records confinement and returns argv unchanged.
type passthroughSandbox struct{ calls *[]sandbox.SandboxPolicy }

func (p passthroughSandbox) Confine(_ context.Context, argv []string, policy sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
	*p.calls = append(*p.calls, policy)
	return sandbox.ConfinedArgv{Argv: argv}, nil
}

type sandboxPlugin struct{ provider sandbox.SandboxProvider }

func (sandboxPlugin) Name() string { return "fake-sandbox" }
func (p sandboxPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(sandbox.Key, p.provider)
	return err
}

func agentHarness(t *testing.T, steps ...gatewaytest.Step) (*TerminalController, coreagent.Agent, string) {
	t.Helper()
	dir := t.TempDir()
	all := append([]gatewaytest.Step{
		{Plugin: subprocesslocal.Plugin{}},
		{Plugin: sessionprojection.Plugin{}},
		{Plugin: &coreagent.Plugin{}},
		{Plugin: agentsPlugin{dir}},
	}, steps...)
	all = append(all, gatewaytest.Step{Plugin: &Plugin{}, Config: map[string]any{"shell": map[string]any{"path": "sh", "name": "sh"}, "shellCandidates": []any{"sh"}, "maxAgentTerminals": 1}})
	h := gatewaytest.Compose(t, all...)
	controller, _ := cordis.Get(h.Root, Key)
	agents, _ := cordis.Get(h.Root, coreagent.Key)
	agent, _ := agents.Get("session-1")
	return controller, agent, dir
}

// shellPrompt is the fixture shell's prompt (the trailing space is trimmed by
// screen rendering). The shell writes it only after the previous command's
// output, so counting it is the readiness signal the tests synchronize on: a
// shell that is still writing a line echoes typed input in the middle of it
// (DSH's controlled PS1 in terminal-bash serves the same purpose).
const shellPrompt = "__zk>$"

// waitPrompt waits until the shell has printed at least count prompts, that is
// until it is ready for the next command.
func waitPrompt(t *testing.T, terminal AgentTerminal, count int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	revision := int64(-1)
	for {
		terminal.Drain()
		page, err := terminal.Read(TerminalScreenRequest{Offset: 0, Count: 200, MaxBytes: 1 << 16})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(page.Text, shellPrompt) >= count {
			return
		}
		if revision, err = terminal.Changed(ctx, revision); err != nil {
			t.Fatalf("%d prompts not on screen: %q", count, page.Text)
		}
	}
}

func waitScreen(t *testing.T, terminal AgentTerminal, want string) TerminalScreenPage {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	revision := int64(-1)
	for {
		terminal.Drain()
		page, err := terminal.Read(TerminalScreenRequest{Offset: 0, Count: 100, MaxBytes: 1 << 16})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(page.Text, want) {
			return page
		}
		if revision, err = terminal.Changed(ctx, revision); err != nil {
			t.Fatalf("%q not on screen: %q", want, page.Text)
		}
	}
}

func TestAgentTerminal(t *testing.T) {
	controller, agent, dir := agentHarness(t)
	request := AgentTerminalRequest{Title: "  build  ", Cols: 80, Rows: 24, Policy: sandbox.SandboxExecutionPolicy{Mode: sandbox.ModeDangerFullAccess},
		Env: map[string]string{"GREETING": "hello", "DSH_SESSION_ID": "spoof", "PS1": shellPrompt + " "}}
	terminal, err := controller.OpenForAgent(context.Background(), agent, request)
	if err != nil {
		t.Fatal(err)
	}
	info := terminal.Info()
	if info.Title != "build" || info.Origin != "agent" || info.Control != "agent" || info.SandboxMode != "danger-full-access" || info.Cwd != dir || terminal.Pid() <= 0 {
		t.Fatalf("%+v", info)
	}
	if _, err := controller.OpenForAgent(context.Background(), agent, request); err == nil || !strings.Contains(err.Error(), "Session Agent terminal limit reached") {
		t.Fatal(err)
	}
	// Input waits for the shell's first prompt: a starting shell echoes typed
	// input into whatever it is still writing.
	waitPrompt(t, terminal, 1)
	if err := terminal.Write("echo \"$GREETING-$DSH_SESSION_ID-$((40+2))\"\n"); err != nil {
		t.Fatal(err)
	}
	waitPrompt(t, terminal, 2)
	waitScreen(t, terminal, "hello-session-1-42")
	page, err := controller.ReadScreen(agent, terminal.ID(), TerminalScreenRequest{Offset: 0, Count: 100, MaxBytes: 1 << 16})
	if err != nil || !strings.Contains(page.Text, "hello-session-1-42") {
		t.Fatal(page, err)
	}
	mark, err := terminal.Mark()
	if err != nil {
		t.Fatal(err)
	}
	if err := terminal.Write("echo marked-$((1+1))\n"); err != nil {
		t.Fatal(err)
	}
	// The prompt after the command proves its whole line is applied, so the
	// mark covers the command's own output only.
	waitPrompt(t, terminal, 3)
	waitScreen(t, terminal, "marked-2")
	lines, err := mark.Lines()
	if err != nil || lines.Truncated || strings.Contains(strings.Join(lines.Lines, "\n"), "hello-session-1-42") || !strings.Contains(strings.Join(lines.Lines, "\n"), "marked-2") {
		t.Fatalf("%q %v", lines.Lines, err)
	}
	mark.Dispose()
	if state, err := controller.InspectActivity(agent, terminal.ID()); err != nil || (state != "idle" && state != "busy" && state != "unknown") {
		t.Fatal(state, err)
	}
	// The person's first typed input takes control; the Agent is refused.
	controller.mu.Lock()
	browser := controller.owners["session-1"].terminals[terminal.ID()]
	controller.mu.Unlock()
	browser.mu.Lock()
	browser.info.Control = "user"
	browser.mu.Unlock()
	var refused *AgentTerminalError
	if err := terminal.Write("x"); !errors.As(err, &refused) || refused.Code != AgentTerminalUserControl {
		t.Fatal(err)
	}
	if err := terminal.Close(); !errors.As(err, &refused) || refused.Code != AgentTerminalUserControl {
		t.Fatal(err)
	}
	// A user-controlled terminal no longer counts toward the Agent limit.
	second, err := controller.OpenForAgent(context.Background(), agent, request)
	if err != nil {
		t.Fatal(err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := second.Read(TerminalScreenRequest{Count: 1, MaxBytes: 10}); !errors.As(err, &refused) || refused.Code != AgentTerminalUnavailable {
		t.Fatal(err)
	}
	if _, err := controller.ReadScreen(agent, second.ID(), TerminalScreenRequest{Count: 1, MaxBytes: 10}); err == nil || !strings.Contains(err.Error(), "Terminal no longer exists") {
		t.Fatal(err)
	}
	if _, err := controller.OpenForAgent(context.Background(), agent, AgentTerminalRequest{Title: " ", Cols: 80, Rows: 24}); err == nil || !strings.Contains(err.Error(), "1–120") {
		t.Fatal(err)
	}
}

func TestAgentTerminalConfinement(t *testing.T) {
	// Without a sandbox provider a confined mode fails closed.
	controller, agent, _ := agentHarness(t)
	if _, err := controller.OpenForAgent(context.Background(), agent, AgentTerminalRequest{Title: "t", Cols: 80, Rows: 24, Policy: sandbox.SandboxExecutionPolicy{Mode: sandbox.ModeReadOnly}}); err == nil || err.Error() != `Agent terminals in sandbox mode "read-only" require a sandbox provider in the execution environment` {
		t.Fatal(err)
	}

	var calls []sandbox.SandboxPolicy
	controller, agent, dir := agentHarness(t, gatewaytest.Step{Plugin: sandboxPlugin{passthroughSandbox{&calls}}})
	terminal, err := controller.OpenForAgent(context.Background(), agent, AgentTerminalRequest{Title: "t", Cols: 80, Rows: 24,
		Policy: sandbox.SandboxExecutionPolicy{Mode: sandbox.ModeWorkspaceWrite, WorkspaceRoot: dir}})
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || calls[0].Mode != sandbox.ModeWorkspaceWrite {
		t.Fatal(calls)
	}
	history := "/tmp/dsh-agent-history-" + terminal.ID()
	if err := terminal.Write("echo \"H=$HISTFILE\"; echo kept > \"$HISTFILE\"\n"); err != nil {
		t.Fatal(err)
	}
	waitScreen(t, terminal, "H="+history)
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(history); err == nil || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := terminal.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(history); !os.IsNotExist(err) {
		t.Fatal("history file survived close", err)
	}
}
