//go:build !windows

// Port of DSH packages/experimental/terminal-panel/tests/integration.spec.ts.
//
// A real shell in a sidebar terminal, driven through the terminal registry
// with the shipped readiness rules.

package terminalpanel

import (
	"context"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	terminalcontroller "github.com/zeokeel/zeokeel/packages/api/terminal-controller"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
	"github.com/zeokeel/zeokeel/packages/terminal/terminal"
	typertregistry "github.com/zeokeel/zeokeel/packages/typert/registry"
)

func TestSidebarTerminalsInARealShellKeepStateReportIdleAndClose(t *testing.T) {
	root := t.TempDir()
	ctx := registries(t)
	mount(t, ctx, fslocal.Plugin{}, map[string]any{"cwd": root})
	mount(t, ctx, &workingdirectory.Plugin{}, map[string]any{"defaultDirectory": root})
	mount(t, ctx, &terminal.Plugin{}, nil)
	mount(t, ctx, typertregistry.Plugin{}, nil)
	mount(t, ctx, subprocesslocal.Plugin{}, nil)
	mount(t, ctx, &sandboxpolicy.Plugin{}, map[string]any{"mode": "danger-full-access", "workspaceRoot": root})
	mount(t, ctx, &terminalcontroller.Plugin{}, map[string]any{
		"shell": map[string]any{"path": "/bin/sh", "name": "sh", "args": []any{"-i"}}, "shellCandidates": []any{}, "maxTerminals": 8, "maxAgentTerminals": 4,
		"maxCols": 500, "maxRows": 200, "scrollback": 1000, "maxBufferedBytes": 2_097_152, "maxInputBytes": 65_536, "disposeGraceMs": 1000,
		"unattendedTimeoutMs": 0, "activityPollIntervalMs": 30_000, "cleanupRetryMs": 60_000,
	})
	config, err := ResolveConfig(map[string]any{"startupSilenceMs": 200, "promptSilenceMs": 150, "probeIntervalMs": 150, "idleSilenceMs": 800, "timeoutMs": 8000})
	if err != nil {
		t.Fatal(err)
	}
	controller, _ := cordis.Get(ctx, terminalcontroller.Key)
	terminals, _ := cordis.Get(ctx, terminal.Key)
	policies, _ := cordis.Get(ctx, sandboxpolicy.Key)
	if _, err := terminals.RegisterBackend(ctx, NewPanelTerminalBackend(PanelBackendServices{
		Open: func(agent coreagent.Agent, request terminalcontroller.AgentTerminalRequest, signal context.Context) (PanelTerminal, error) {
			return controller.OpenForAgent(signal, agent, request)
		},
		Policy: func(s *session.Session) (sandbox.SandboxExecutionPolicy, error) {
			return policies.Resolve(sandboxpolicy.SandboxPolicyRequest{Session: s})
		},
	}, config)); err != nil {
		t.Fatal(err)
	}
	owner := agentFor(ctx, "panel-session", false)
	agents, _ := cordis.Get(ctx, coreagent.Key)
	if _, err := agents.Register(ctx, owner); err != nil {
		t.Fatal(err)
	}

	opened, err := terminals.Spawn(owner, terminal.TerminalSpawnRequest{Type: "shell", Name: strp("dev server"), Cwd: &root}, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	listed := controller.List(string(owner.ID()))
	if len(listed) != 1 || listed[0].Title != "dev server" || listed[0].Cwd != root || listed[0].Origin != "agent" || listed[0].Control != "agent" ||
		listed[0].SandboxMode != "danger-full-access" || listed[0].State != "running" {
		t.Fatalf("%+v", listed)
	}
	send := func(text string) terminal.TerminalSendResult {
		t.Helper()
		operation, err := terminals.StartSend(owner, opened.SessionID, terminal.TerminalSendRequest{Text: text, Submit: true})
		if err != nil {
			t.Fatal(err)
		}
		result, err := operation.Done()
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	if result := send("export KEEP=panel"); result.WaitReason != "stdin_read" || result.SessionStatus.Kind != "running" {
		t.Fatalf("%+v", result)
	}
	printed := send(`printf "keep=%s\n" "$KEEP"`)
	if printed.WaitReason != "stdin_read" || !strings.Contains(printed.Viewport, "\nkeep=panel\n") {
		t.Fatalf("%+v", printed)
	}
	if result := send("sleep 5"); result.WaitReason != "inferred_idle" {
		t.Fatalf("%+v", result)
	}
	read, err := terminals.Read(owner, opened.SessionID, terminal.TerminalReadRequest{})
	if err != nil || !strings.Contains(read.Text, "keep=panel") {
		t.Fatal(read, err)
	}

	if killed, err := terminals.Kill(owner, opened.SessionID, ""); err != nil || !killed {
		t.Fatal(killed, err)
	}
	if listed := controller.List(string(owner.ID())); len(listed) != 0 {
		t.Fatalf("%+v", listed)
	}
}
