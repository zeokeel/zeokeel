// Port of DSH packages/experimental/terminal-panel/tests/backend.spec.ts.
//
// Opening sidebar terminals for the registry: policy, launch request,
// startup readiness and cleanup.

package terminalpanel

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	cordis "github.com/zeokeel/zeokeel-kernel"

	terminalcontroller "github.com/zeokeel/zeokeel/packages/api/terminal-controller"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	"github.com/zeokeel/zeokeel/packages/terminal/terminal"
)

func backendConfig(t *testing.T) Config {
	t.Helper()
	config, err := ResolveConfig(map[string]any{"startupSilenceMs": 300, "startupTimeoutMs": 5000, "probeIntervalMs": 1000, "preferredShells": []any{"zsh"}})
	if err != nil {
		t.Fatal(err)
	}
	return config
}

var workspacePolicy = sandbox.SandboxExecutionPolicy{Mode: "workspace-write", WorkspaceRoot: "/workspace"}

type openCall struct {
	agent   coreagent.Agent
	request terminalcontroller.AgentTerminalRequest
	signal  context.Context
}

type fakeServices struct {
	mu       sync.Mutex
	terminal *fakeTerminal
	opens    []openCall
	policies []*session.Session
	policy   sandbox.SandboxExecutionPolicy
}

func (s *fakeServices) services() PanelBackendServices {
	return PanelBackendServices{
		Open: func(agent coreagent.Agent, request terminalcontroller.AgentTerminalRequest, signal context.Context) (PanelTerminal, error) {
			s.mu.Lock()
			s.opens = append(s.opens, openCall{agent, request, signal})
			s.mu.Unlock()
			return s.terminal, nil
		},
		Policy: func(sess *session.Session) (sandbox.SandboxExecutionPolicy, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.policies = append(s.policies, sess)
			return s.policy, nil
		},
	}
}

func newBackend(t *testing.T) (*fakeTerminal, *fakeServices, *PanelTerminalBackend) {
	f := newFakeTerminal()
	services := &fakeServices{terminal: f, policy: workspacePolicy}
	return f, services, NewPanelTerminalBackend(services.services(), backendConfig(t))
}

type spawnOutcome struct {
	session terminal.TerminalBackendSession
	err     error
}

func spawnAsync(backend *PanelTerminalBackend, spec terminal.TerminalBackendSpawnSpec) <-chan spawnOutcome {
	out := make(chan spawnOutcome, 1)
	go func() {
		session, err := backend.Spawn(spec)
		out <- spawnOutcome{session, err}
	}()
	return out
}

func strp(v string) *string { return &v }

func TestSpawnOpensTheTerminalUnderTheSessionPolicyAndReturnsItAtThePrompt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, services, panel := newBackend(t)
		owner := agentFor(cordis.Root(), "session", false)
		spawning := spawnAsync(panel, terminal.TerminalBackendSpawnSpec{
			TerminalSpawnRequest: terminal.TerminalSpawnRequest{Type: "shell", Name: strp("dev server"), Cwd: strp("/workspace/app")}, SessionID: "pty-1", Owner: owner,
		})
		advance(50)
		f.output("%")
		advance(300)
		outcome := <-spawning
		if outcome.err != nil {
			t.Fatal(outcome.err)
		}
		if panel.Type() != "shell" {
			t.Fatal(panel.Type())
		}
		if len(services.policies) == 0 || services.policies[0] != owner.Session() {
			t.Fatal("policy was not resolved for the owner Session")
		}
		want := terminalcontroller.AgentTerminalRequest{Title: "dev server", Cwd: "/workspace/app", Cols: 160, Rows: 40, Policy: workspacePolicy,
			PreferredShells: []string{"zsh"}, Env: map[string]string{"PAGER": "cat", "GIT_PAGER": "cat"}}
		if len(services.opens) != 1 || services.opens[0].agent != owner || !reflect.DeepEqual(services.opens[0].request, want) || services.opens[0].signal == nil {
			t.Fatalf("%+v", services.opens)
		}
		if outcome.session.Motd() != "$%" || *outcome.session.Pid() != shellPid {
			t.Fatal(outcome.session.Motd(), *outcome.session.Pid())
		}
	})
}

func TestSpawnChecksEachSendAgainstThePolicyTheSessionResolvesAtThatMoment(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, services, panel := newBackend(t)
		owner := agentFor(cordis.Root(), "session", false)
		spawning := spawnAsync(panel, terminal.TerminalBackendSpawnSpec{TerminalSpawnRequest: terminal.TerminalSpawnRequest{Type: "shell"}, SessionID: "pty-1", Owner: owner})
		advance(300)
		outcome := <-spawning
		if outcome.err != nil {
			t.Fatal(outcome.err)
		}
		services.mu.Lock()
		services.policy = sandbox.SandboxExecutionPolicy{Mode: "read-only", WorkspaceRoot: "/workspace"}
		services.mu.Unlock()
		if _, err := outcome.session.StartSend(terminal.TerminalSendRequest{Text: "ls", Submit: true}); err == nil || err.Error() != POLICY_CHANGED {
			t.Fatal(err)
		}
		if last := services.policies[len(services.policies)-1]; last != owner.Session() {
			t.Fatal("policy was not resolved for the owner Session")
		}
		if got := f.snapshot().writes; len(got) != 0 {
			t.Fatalf("writes = %q", got)
		}
	})
}

func TestSpawnTitlesAnUnnamedTerminalWithItsRegistryIDAndLeavesTheDirectoryToTheController(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, services, panel := newBackend(t)
		spawning := spawnAsync(panel, terminal.TerminalBackendSpawnSpec{TerminalSpawnRequest: terminal.TerminalSpawnRequest{Type: "shell"}, SessionID: "pty-2", Owner: agentFor(cordis.Root(), "session", false)})
		advance(0)
		f.output("$ ")
		advance(300)
		if outcome := <-spawning; outcome.err != nil {
			t.Fatal(outcome.err)
		}
		if request := services.opens[0].request; request.Cwd != "" || request.Title != "pty-2" {
			t.Fatalf("%+v", request)
		}
	})
}

func TestSpawnRefusesSubagentsBeforeOpeningAnything(t *testing.T) {
	_, services, panel := newBackend(t)
	_, err := panel.Spawn(terminal.TerminalBackendSpawnSpec{TerminalSpawnRequest: terminal.TerminalSpawnRequest{Type: "shell"}, SessionID: "pty-1", Owner: agentFor(cordis.Root(), "child", true)})
	if err == nil || err.Error() != SUBAGENT_REFUSAL {
		t.Fatal(err)
	}
	if len(services.opens) != 0 {
		t.Fatal("opened a terminal")
	}
}

func TestSpawnClosesTheTerminalWhenStartupFailsAndReportsAFailedCleanupWithTheCause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		failed, _, failedBackend := newBackend(t)
		failed.set(func(f *fakeTerminal) { f.screen = []string{""} })
		spawning := spawnAsync(failedBackend, terminal.TerminalBackendSpawnSpec{TerminalSpawnRequest: terminal.TerminalSpawnRequest{Type: "shell"}, SessionID: "pty-1", Owner: agentFor(cordis.Root(), "session", false)})
		advance(5000)
		if outcome := <-spawning; outcome.err == nil || !strings.Contains(outcome.err.Error(), "did not reach its prompt within 5000 ms") {
			t.Fatal(outcome.err)
		}
		if got := failed.snapshot().closes; got != 1 {
			t.Fatalf("closes = %d", got)
		}

		stuck, _, stuckBackend := newBackend(t)
		cleanupFailure := errors.New("cleanup failed")
		stuck.set(func(f *fakeTerminal) { f.closeErrs = append(f.closeErrs, cleanupFailure) })
		signal, abort := context.WithCancelCause(context.Background())
		cancelled := spawnAsync(stuckBackend, terminal.TerminalBackendSpawnSpec{TerminalSpawnRequest: terminal.TerminalSpawnRequest{Type: "shell"}, SessionID: "pty-1",
			Owner: agentFor(cordis.Root(), "session", false), Signal: signal})
		advance(0)
		reason := errors.New("tool call cancelled")
		abort(reason)
		outcome := <-cancelled
		var cleanup *terminal.TerminalBackendCleanupError
		if !errors.As(outcome.err, &cleanup) || cleanup.SpawnError != reason || cleanup.CleanupError != cleanupFailure {
			t.Fatal(outcome.err)
		}
	})
}

func TestSpawnLeavesATerminalThePersonTookOverDuringStartupOpen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, _, panel := newBackend(t)
		f.set(func(f *fakeTerminal) { f.closeErrs = append(f.closeErrs, takenOverRefusal()) })
		spawning := spawnAsync(panel, terminal.TerminalBackendSpawnSpec{TerminalSpawnRequest: terminal.TerminalSpawnRequest{Type: "shell"}, SessionID: "pty-1", Owner: agentFor(cordis.Root(), "session", false)})
		advance(0)
		f.update(func(info *terminalcontroller.WebTerminalInfo) { info.State = "exited"; info.ExitCode = intp(1) })
		if outcome := <-spawning; outcome.err == nil || !strings.Contains(outcome.err.Error(), "exited during startup") {
			t.Fatal(outcome.err)
		}
		if got := f.snapshot().closes; got != 1 {
			t.Fatalf("closes = %d", got)
		}
	})
}

func TestSpawnRejectsAnAlreadyCancelledRequest(t *testing.T) {
	_, services, panel := newBackend(t)
	signal, abort := context.WithCancelCause(context.Background())
	abort(errors.New("gone"))
	_, err := panel.Spawn(terminal.TerminalBackendSpawnSpec{TerminalSpawnRequest: terminal.TerminalSpawnRequest{Type: "shell"}, SessionID: "pty-1",
		Owner: agentFor(cordis.Root(), "session", false), Signal: signal})
	if err == nil || err.Error() != "gone" {
		t.Fatal(err)
	}
	if len(services.opens) != 0 {
		t.Fatal("opened a terminal")
	}
}

// startup

var startupOptions = StartupOptions{StartupSilenceMs: 300, StartupTimeoutMs: 10_000, ProbeIntervalMs: 1000, MaxReadBytes: 1000}

type startupOutcome struct {
	motd string
	err  error
}

func startupAsync(f *fakeTerminal) <-chan startupOutcome {
	out := make(chan startupOutcome, 1)
	go func() {
		motd, err := Startup(f, startupOptions, context.Background())
		out <- startupOutcome{motd, err}
	}()
	return out
}

func pending(t *testing.T, out <-chan startupOutcome) {
	t.Helper()
	synctest.Wait()
	select {
	case outcome := <-out:
		t.Fatalf("settled early: %+v", outcome)
	default:
	}
}

func TestStartupKeepsWaitingWhileAStartupFileRunsAQuietProgram(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeTerminal()
		f.set(func(f *fakeTerminal) { f.foreground = fg(400, false) })
		ready := startupAsync(f)
		f.output("loading nvm")
		advance(1500)
		pending(t, ready)
		if got := f.snapshot().inspects; got != 2 {
			t.Fatalf("inspects = %d", got)
		}
		f.set(func(f *fakeTerminal) {
			f.inspectOnce = append(f.inspectOnce, func() (*subprocess.TerminalForeground, error) {
				f.output("", "$")
				return fg(shellPid, false), nil
			})
		})
		advance(800)
		pending(t, ready)
		f.set(func(f *fakeTerminal) { f.foreground = fg(500, true) })
		advance(1000)
		if outcome := <-ready; outcome.err != nil || outcome.motd != "$loading nvm\n$" {
			t.Fatalf("%+v", outcome)
		}
	})
}

func TestStartupCountsAPromptPrintedBeforeStartupBeganAsOutput(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeTerminal()
		ready := startupAsync(f)
		advance(300)
		if outcome := <-ready; outcome.err != nil || outcome.motd != "$" {
			t.Fatalf("%+v", outcome)
		}
		if got := f.snapshot().inspects; got != 1 {
			t.Fatalf("inspects = %d", got)
		}
	})
}

func TestStartupWaitsForOutputOnAnEmptyScreenEvenWhenAttachmentStateAdvancesTheRevision(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeTerminal()
		f.set(func(f *fakeTerminal) { f.screen = []string{""} })
		f.update(func(info *terminalcontroller.WebTerminalInfo) { info.Cols = 120 })
		ready := startupAsync(f)
		advance(2000)
		pending(t, ready)
		if got := f.snapshot().inspects; got != 0 {
			t.Fatalf("inspects = %d", got)
		}
		f.output("$")
		advance(300)
		if outcome := <-ready; outcome.err != nil || outcome.motd != "$" {
			t.Fatalf("%+v", outcome)
		}
	})
}

func TestStartupAcceptsSilenceAloneWhenTheForegroundCannotBeObserved(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeTerminal()
		f.set(func(f *fakeTerminal) { f.foreground = nil })
		ready := startupAsync(f)
		f.output(" ready")
		advance(300)
		if outcome := <-ready; outcome.err != nil || outcome.motd != "$ ready" {
			t.Fatalf("%+v", outcome)
		}
	})
}
