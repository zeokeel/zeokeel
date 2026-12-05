//go:build !windows

// Port of DSH packages/terminal/terminal-bash/tests/local.spec.ts (bash
// cases) plus the terminals-service end-to-end path, over the real
// subprocess-local PTY, a real /bin/bash, and (Linux) the real sandbox-local
// provider.

package terminalbash

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxlocal "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-local"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
	"github.com/zeokeel/zeokeel/packages/terminal/terminal"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

type confineCall struct {
	argv   []string
	policy sandbox.SandboxPolicy
}

// passthroughSandbox is DSH PassthroughSandbox.
type passthroughSandbox struct {
	mu    sync.Mutex
	calls []confineCall
}

func (p *passthroughSandbox) Confine(_ context.Context, argv []string, policy sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
	p.mu.Lock()
	p.calls = append(p.calls, confineCall{append([]string{}, argv...), policy})
	p.mu.Unlock()
	return sandbox.ConfinedArgv{Argv: append([]string{}, argv...), Enforcement: "full"}, nil
}

type providePlugin[T any] struct {
	key   cordis.ServiceKey[T]
	value T
}

func (p providePlugin[T]) Name() string { return "provide-" + p.key.Name() }
func (p providePlugin[T]) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(p.key, p.value)
	return err
}

type scopePlugin struct{}

func (scopePlugin) Name() string                                { return "agent-scope" }
func (scopePlugin) Activate(cordis.Context, cordis.Value) error { return nil }

func mountPlugin(t *testing.T, root cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := root.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatalf("mount %s: %v", plugin.Name(), err)
	}
	return fiber
}

type world struct {
	root      cordis.Context
	dir       string
	agent     coreagent.Agent
	terminals *terminal.TerminalSessionService
	fiber     *cordis.Fiber
	// scope is the agent-scoped fiber backing agent.Ctx(); disposing it stands
	// in for the Agent's lifetime ending.
	scope *cordis.Fiber
}

type sandboxChoice int

const (
	noSandbox sandboxChoice = iota
	passthrough
	realSandbox
	realLandlock
)

func harness(t *testing.T, mode string, dir string, choice sandboxChoice, timing map[string]any) (*world, *passthroughSandbox) {
	t.Helper()
	if dir == "" {
		var err error
		if dir, err = filepath.EvalSymlinks(t.TempDir()); err != nil {
			t.Fatal(err)
		}
	}
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mountPlugin(t, root, session.Plugin{}, nil)
	mountPlugin(t, root, sessionprojection.Plugin{}, nil)
	mountPlugin(t, root, &systemprompt.Plugin{}, nil)
	mountPlugin(t, root, fslocal.Plugin{}, map[string]any{"cwd": dir})
	mountPlugin(t, root, &workingdirectory.Plugin{}, map[string]any{"defaultDirectory": dir})
	mountPlugin(t, root, &coreagent.Plugin{}, nil)
	mountPlugin(t, root, &terminal.Plugin{}, nil)
	var fake *passthroughSandbox
	switch choice {
	case passthrough:
		fake = &passthroughSandbox{}
		mountPlugin(t, root, providePlugin[sandbox.SandboxProvider]{sandbox.Key, fake}, nil)
	case realSandbox:
		mountPlugin(t, root, &sandboxlocal.Plugin{}, map[string]any{})
	case realLandlock:
		mountPlugin(t, root, &sandboxlocal.Plugin{Prepare: func(p *sandboxlocal.LocalSandboxProvider) {
			p.Internals = sandboxlocal.SandboxInternals{ProbeBwrap: func() bool { return false }}
		}}, map[string]any{})
	}
	mountPlugin(t, root, &sandboxpolicy.Plugin{}, map[string]any{"mode": mode, "workspaceRoot": dir})
	mountPlugin(t, root, subprocesslocal.Plugin{}, nil)
	config := map[string]any{
		"pollIntervalMs": 10, "exactProbeAfterMs": 20, "idleSilenceMs": 250, "handoffGraceMs": 250,
		"timeoutMs": 4000, "disposeGraceMs": 500, "scrollbackLines": 100, "scrollbackMaxBytes": 32768, "maxReadBytes": 16384,
	}
	for key, value := range timing {
		config[key] = value
	}
	fiber := mountPlugin(t, root, &Plugin{}, config)

	sessions, _ := cordis.Get(root, session.Key)
	s, err := sessions.Create(root, session.SessionID("agent-"+mode), &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{Cwd: dir}})
	if err != nil {
		t.Fatal(err)
	}
	scope := mountPlugin(t, root, scopePlugin{}, nil)
	scopeCtx, _ := scope.Context()
	agent := agenttest.WithSession(scopeCtx, s)
	agents, _ := cordis.Get(root, coreagent.Key)
	if _, err := agents.Register(root, agent); err != nil {
		t.Fatal(err)
	}
	terminals, _ := cordis.Get(root, terminal.Key)
	return &world{root: root, dir: dir, agent: agent, terminals: terminals, fiber: fiber, scope: scope}, fake
}

func (w *world) spawn(t *testing.T, cwd *string) terminal.TerminalSpawnResult {
	t.Helper()
	created, err := w.terminals.Spawn(w.agent, terminal.TerminalSpawnRequest{Type: "shell", Cwd: cwd}, context.Background())
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	return created
}

func (w *world) send(t *testing.T, id, text string) terminal.TerminalSendResult {
	t.Helper()
	operation, err := w.terminals.StartSend(w.agent, id, terminal.TerminalSendRequest{Text: text, Submit: true})
	if err != nil {
		t.Fatalf("send %q: %v", text, err)
	}
	result, err := operation.Done()
	if err != nil {
		t.Fatalf("send %q: %v", text, err)
	}
	return result
}

func (w *world) read(t *testing.T, id string) string {
	t.Helper()
	offset, count := 0, 100
	result, err := w.terminals.Read(w.agent, id, terminal.TerminalReadRequest{Offset: &offset, Count: &count})
	if err != nil {
		t.Fatal(err)
	}
	return result.Text
}

func (w *world) kill(t *testing.T, id string) {
	t.Helper()
	if killed, err := w.terminals.Kill(w.agent, id, "test"); err != nil || !killed {
		t.Fatalf("kill: %v %v", killed, err)
	}
}

func requireBash(t *testing.T) {
	t.Helper()
	if _, err := os.Stat(DEFAULT_BASH_SHELL); err != nil {
		t.Skip("/bin/bash is not available")
	}
}

// TestE2ECreateWriteEchoHiAndReadBack is the terminal-controller create path
// in miniature: the terminals service spawns through this backend (cwd from
// the working-directory service), a send writes `echo hi`, and both the
// settled viewport and the scrollback read return the output.
func TestE2ECreateWriteEchoHiAndReadBack(t *testing.T) {
	requireBash(t)
	w, _ := harness(t, "danger-full-access", "", noSandbox, nil)
	created := w.spawn(t, nil)
	if !strings.Contains(created.Motd, "dsh> ") || created.Type != "shell" || created.Pid == nil || created.Status.Kind != "running" {
		t.Fatalf("created %+v", created)
	}
	result := w.send(t, created.SessionID, "echo hi")
	if result.WaitReason != terminal.WaitStdinRead || !regexp.MustCompile(`(?m)^hi$`).MatchString(result.Viewport) {
		t.Fatalf("result %+v", result)
	}
	if text := w.read(t, created.SessionID); !regexp.MustCompile(`(?m)^hi$`).MatchString(text) {
		t.Fatalf("read %q", text)
	}
	pwd := w.send(t, created.SessionID, "pwd")
	if !strings.Contains(pwd.Viewport, w.dir) {
		t.Fatalf("pwd %q, want working directory %q", pwd.Viewport, w.dir)
	}
	w.kill(t, created.SessionID)
	if list := w.terminals.List(w.agent); len(list) != 0 {
		t.Fatalf("list %+v", list)
	}
}

func TestPersistsCwdAndEnvironmentScrubsSecretsAndCloses(t *testing.T) {
	requireBash(t)
	t.Setenv("DSH_TEST_SECRET", "must-not-leak")
	w, _ := harness(t, "danger-full-access", "", noSandbox, nil)
	created := w.spawn(t, &w.dir)
	if first := w.send(t, created.SessionID, "export KEEP=ok; cd /"); first.WaitReason != terminal.WaitStdinRead {
		t.Fatalf("first %+v", first)
	}
	second := w.send(t, created.SessionID, `printf "cwd=%s keep=%s secret=%s\n" "$PWD" "$KEEP" "${DSH_TEST_SECRET-unset}"`)
	if !strings.Contains(second.Viewport, "cwd=/ keep=ok secret=unset") {
		t.Fatalf("second %q", second.Viewport)
	}
	if text := w.read(t, created.SessionID); !strings.Contains(text, "cwd=/ keep=ok secret=unset") {
		t.Fatalf("read %q", text)
	}
	w.kill(t, created.SessionID)
}

func TestRestoresControlledPromptAfterPS1Override(t *testing.T) {
	requireBash(t)
	w, _ := harness(t, "danger-full-access", "", noSandbox, map[string]any{"idleSilenceMs": 5000, "timeoutMs": 8000})
	created := w.spawn(t, nil)
	if override := w.send(t, created.SessionID, "PS1=broken-prompt"); override.WaitReason != terminal.WaitStdinRead {
		t.Fatalf("override %+v", override)
	}
	after := w.send(t, created.SessionID, `printf "healed=[%s]\n" "$PS1"`)
	if after.WaitReason != terminal.WaitStdinRead || !strings.Contains(after.Viewport, "healed=[dsh> ]") {
		t.Fatalf("after %+v", after)
	}
	w.kill(t, created.SessionID)
}

func TestWrapsExactShellArgvUnderConfinedPolicyAndUnregistersOnReload(t *testing.T) {
	requireBash(t)
	w, fake := harness(t, "workspace-write", "", passthrough, nil)
	created := w.spawn(t, nil)
	if len(fake.calls) != 1 {
		t.Fatalf("calls %+v", fake.calls)
	}
	call := fake.calls[0]
	if !reflect.DeepEqual(call.argv, []string{"/bin/bash", "--noprofile", "--norc", "-i"}) ||
		call.policy.Mode != "workspace-write" || call.policy.WorkspaceRoot != w.dir || call.policy.SessionID != "agent-workspace-write" {
		t.Fatalf("call %+v", call)
	}
	if err := w.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if backends := w.terminals.ListBackends(); len(backends) != 0 {
		t.Fatalf("backends %v", backends)
	}
	if list := w.terminals.List(w.agent); len(list) != 1 {
		t.Fatalf("list %+v", list)
	}
	w.kill(t, created.SessionID)
}

func TestRejectsConfinedSpawnWithoutSandboxProvider(t *testing.T) {
	w, _ := harness(t, "workspace-write", "", noSandbox, nil)
	_, err := w.terminals.Spawn(w.agent, terminal.TerminalSpawnRequest{Type: "shell"}, context.Background())
	code, _ := dsherror.CodeOf(err)
	if code != string(terminal.NO_SANDBOX) || !strings.Contains(err.Error(), `sandbox mode "workspace-write" requires a ctx.sandbox provider`) {
		t.Fatalf("err %v (code %q)", err, code)
	}
}

func processIsRunning(pid int) bool {
	if syscall.Kill(pid, 0) != nil {
		return false
	}
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return true
	}
	text := string(stat)
	state := strings.Fields(text[strings.LastIndex(text, ")")+2:])[0]
	return !regexp.MustCompile(`^[ZXx]$`).MatchString(state)
}

func TestSignalsForegroundCommandAndKillsTERMIgnoringDescendant(t *testing.T) {
	requireBash(t)
	w, _ := harness(t, "danger-full-access", "", noSandbox, nil)
	created := w.spawn(t, nil)
	foreground, err := w.terminals.StartSend(w.agent, created.SessionID, terminal.TerminalSendRequest{Text: "sleep 60", Submit: true})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if signalled, err := w.terminals.Signal(w.agent, created.SessionID, "SIGINT"); err != nil || !signalled.Delivered {
		t.Fatalf("signal %+v %v", signalled, err)
	}
	if result, err := foreground.Done(); err != nil || (result.WaitReason != terminal.WaitStdinRead && result.WaitReason != terminal.WaitInferredIdle) {
		t.Fatalf("foreground %+v %v", result, err)
	}
	background := w.send(t, created.SessionID, `sh -c 'trap "" TERM; sleep 60' & echo CHILD=$!`)
	match := regexp.MustCompile(`CHILD=(\d+)`).FindStringSubmatch(background.Viewport)
	if match == nil {
		t.Fatalf("viewport %q", background.Viewport)
	}
	pid, _ := strconv.Atoi(match[1])
	if !processIsRunning(pid) {
		t.Fatal("background child not running")
	}
	w.kill(t, created.SessionID)
	if processIsRunning(pid) {
		t.Fatal("TERM-ignoring descendant survived kill")
	}
}

func TestCancelsSlowForegroundCommandWithRealSIGINT(t *testing.T) {
	requireBash(t)
	w, _ := harness(t, "danger-full-access", "", noSandbox, map[string]any{"idleSilenceMs": 5000, "timeoutMs": 8000})
	created := w.spawn(t, nil)
	operation, err := w.terminals.StartSend(w.agent, created.SessionID, terminal.TerminalSendRequest{Text: `bash -c 'trap "echo SIGINT_SEEN; exit 0" INT; echo READY; sleep 30 & wait'`, Submit: true})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	output := ""
	for !strings.Contains(output, "READY") && time.Now().Before(deadline) {
		output += operation.ReadOutput().Delta
		time.Sleep(10 * time.Millisecond)
	}
	if !operation.Cancel() {
		t.Fatal("cancel returned false")
	}
	result, err := operation.Done()
	if err != nil || result.WaitReason == terminal.WaitTimeout {
		t.Fatalf("result %+v %v", result, err)
	}
	if text := w.read(t, created.SessionID); !strings.Contains(text, "SIGINT_SEEN") {
		t.Fatalf("read %q", text)
	}
	w.kill(t, created.SessionID)
}

// The real-confinement cases are not in DSH's spec set: they run the
// persistent shell under the real sandbox-local provider in workspace-write
// and assert the DSH-observable effect — writes inside the session workspace
// land, writes beside it fail and leave no file.
func TestRealBwrapConfinesThePersistentShell(t *testing.T) {
	requireBash(t)
	if _, err := exec.LookPath("bwrap"); err != nil {
		t.Skip("bwrap is not installed")
	}
	profile, _ := sandboxlocal.BwrapProfileArgs(sandbox.SandboxPolicy{Mode: "read-only", WorkspaceRoot: "/"})
	if err := exec.Command("bwrap", append(profile, "--", "true")...).Run(); err != nil {
		t.Skipf("bwrap cannot create the read-only profile here: %v", err)
	}
	// bwrap replaces /tmp, so the workspace lives under HOME.
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory")
	}
	confinedShellSuite(t, home, realSandbox, "Read-only file system")
}

func TestRealLandlockConfinesThePersistentShell(t *testing.T) {
	requireBash(t)
	if verdict := sandboxlocal.Probe(sandboxlocal.LauncherPath(), 5_000); verdict == "unusable" {
		t.Skip("the running kernel does not enforce Landlock")
	}
	// workspace-write keeps /tmp writable (DSH profile), so the workspace
	// and its sibling live under HOME here too.
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory")
	}
	confinedShellSuite(t, home, realLandlock, "Permission denied")
}

func confinedShellSuite(t *testing.T, base string, choice sandboxChoice, denial string) {
	t.Helper()
	parent, err := os.MkdirTemp(base, "dsh-terminal-confined-")
	if err != nil {
		t.Skipf("cannot create a workspace under %s: %v", base, err)
	}
	t.Cleanup(func() { os.RemoveAll(parent) })
	parent, _ = filepath.EvalSymlinks(parent)
	workspace := filepath.Join(parent, "ws")
	if err := os.Mkdir(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	w, _ := harness(t, "workspace-write", workspace, choice, map[string]any{"idleSilenceMs": 2000, "timeoutMs": 8000})
	created := w.spawn(t, nil)
	w.send(t, created.SessionID, "export LC_ALL=C")
	inside := w.send(t, created.SessionID, "echo in > inside.txt && echo WROTE_INSIDE")
	if !strings.Contains(inside.Viewport, "WROTE_INSIDE") || !fileExists(filepath.Join(workspace, "inside.txt")) {
		t.Fatalf("inside %+v", inside)
	}
	beside := w.send(t, created.SessionID, "echo out > ../beside.txt || echo DENIED_BESIDE")
	if !strings.Contains(beside.Viewport, denial) || !strings.Contains(beside.Viewport, "DENIED_BESIDE") || fileExists(filepath.Join(parent, "beside.txt")) {
		t.Fatalf("beside %+v; scrollback %q; file %v", beside, w.read(t, created.SessionID), fileExists(filepath.Join(parent, "beside.txt")))
	}
	w.kill(t, created.SessionID)
}

func fileExists(path string) bool { _, err := os.Lstat(path); return err == nil }

// TestSandboxModeFenceRefusesChangeWhileTerminalOpen is DSH's "fences
// sandbox-mode changes while the owner has a live terminal" case over the real
// terminals service: with a shell open, tightening the mode is refused with
// DSH's message and nothing reaches the log; after the shell is killed the same
// change commits.
func TestSandboxModeFenceRefusesChangeWhileTerminalOpen(t *testing.T) {
	requireBash(t)
	w, _ := harness(t, "danger-full-access", "", noSandbox, nil)
	created := w.spawn(t, nil)
	defer dropSandboxModeFence(w.agent)
	policy, ok := cordis.Get(w.root, sandboxpolicy.Key)
	if !ok {
		t.Fatal("sandboxPolicy service missing")
	}
	session := w.agent.Session()
	err := sandboxpolicy.SetSandboxMode(session, sandbox.ModeReadOnly)
	want := `cannot change sandbox mode from "danger-full-access" to "read-only" while persistent terminal sessions are open or being created; wait for creation to settle and close them first`
	if err == nil || err.Error() != want {
		t.Fatalf("mode change with an open terminal: %v", err)
	}
	modeEvents := 0
	for _, event := range session.SnapshotEvents(0, session.Seq()) {
		if event.Type == sandboxpolicy.EventMode {
			modeEvents++
		}
	}
	if modeEvents != 0 {
		t.Fatalf("refused mode change entered the log (%d events)", modeEvents)
	}
	if mode, ok := policy.OverrideOf(session); ok {
		t.Fatalf("override committed: %v", mode)
	}
	// The live shell still works, so the refusal did not disturb it.
	if result := w.send(t, created.SessionID, "echo still-alive"); !strings.Contains(result.Viewport, "still-alive") {
		t.Fatalf("shell unusable after refusal: %+v", result)
	}
	w.kill(t, created.SessionID)
	if err := sandboxpolicy.SetSandboxMode(session, sandbox.ModeReadOnly); err != nil {
		t.Fatalf("mode change after the terminal closed: %v", err)
	}
	if mode, ok := policy.OverrideOf(session); !ok || mode != sandbox.ModeReadOnly {
		t.Fatalf("override %v %v", mode, ok)
	}
}

// TestSandboxModeFenceIgnoresUnrelatedSessionsAndIdleOwners is DSH's
// "ignores unrelated session events and mode changes without a live owner".
func TestSandboxModeFenceIgnoresUnrelatedSessionsAndIdleOwners(t *testing.T) {
	requireBash(t)
	w, _ := harness(t, "danger-full-access", "", noSandbox, nil)
	created := w.spawn(t, nil)
	defer dropSandboxModeFence(w.agent)
	sessions, _ := cordis.Get(w.root, session.Key)
	other, err := sessions.Create(w.root, "unrelated-mode", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := sandboxpolicy.SetSandboxMode(other, sandbox.ModeReadOnly); err != nil {
		t.Fatalf("unrelated session mode change: %v", err)
	}
	if _, err := w.agent.Session().Append(session.EventTurnStart, session.TurnStartData{Turn: 1}, nil); err != nil {
		t.Fatalf("unrelated event: %v", err)
	}
	// The owner's own override still passes while no terminal is open for it.
	w.kill(t, created.SessionID)
	if err := sandboxpolicy.SetSandboxMode(w.agent.Session(), sandbox.ModeReadOnly); err != nil {
		t.Fatalf("idle owner mode change: %v", err)
	}
}

// TestSandboxModeFenceSurvivesBackendDisposal is DSH's "keeps the
// owner-lifetime sandbox fence after the local provider unloads": the fence is
// module state, not backend state, so a shell opened before the provider
// unloaded still fences the mode change.
func TestSandboxModeFenceSurvivesBackendDisposal(t *testing.T) {
	requireBash(t)
	w, _ := harness(t, "danger-full-access", "", noSandbox, nil)
	created := w.spawn(t, nil)
	defer dropSandboxModeFence(w.agent)
	if err := w.fiber.Dispose(); err != nil {
		t.Fatalf("dispose backend: %v", err)
	}
	if backends := w.terminals.ListBackends(); len(backends) != 0 {
		t.Fatalf("backends after dispose: %v", backends)
	}
	session := w.agent.Session()
	if err := sandboxpolicy.SetSandboxMode(session, sandbox.ModeReadOnly); err == nil || !strings.Contains(err.Error(), "open or being created") {
		t.Fatalf("mode change after backend disposal: %v", err)
	}
	// The terminals service still owns the session, so killing it lifts the fence.
	w.kill(t, created.SessionID)
	if err := sandboxpolicy.SetSandboxMode(session, sandbox.ModeReadOnly); err != nil {
		t.Fatalf("mode change after kill: %v", err)
	}
}

// stubBackendSession is the minimal live session a stub backend publishes; the
// fence test only needs the spawn window, never a send.
type stubBackendSession struct{}

func (stubBackendSession) Motd() string { return "" }
func (stubBackendSession) Pid() *int    { return nil }
func (stubBackendSession) Read(terminal.TerminalReadRequest) terminal.TerminalReadResult {
	return terminal.TerminalReadResult{}
}
func (stubBackendSession) StartSend(terminal.TerminalSendRequest) (terminal.TerminalSendOperation, error) {
	return nil, terminal.NewTerminalError("stub session has no send", terminal.CLEANUP_FAILED, nil)
}
func (stubBackendSession) Signal(terminal.TerminalSignal) (terminal.TerminalSignalResult, error) {
	return terminal.TerminalSignalResult{}, nil
}
func (stubBackendSession) Status() terminal.TerminalSessionStatus {
	return terminal.TerminalSessionStatus{Kind: "running"}
}
func (stubBackendSession) Close(string) error { return nil }

// blockingBackend holds Spawn until released, standing in for DSH's
// StubSubprocessRuntime gate so the fence can be observed across an
// unpublished (pending) PTY creation. Like DSH's registerStubLocalBackend it
// is the real backend with a gated spawn, so the fence is installed first.
type blockingBackend struct {
	backend *BashTerminalBackend
	gate    chan struct{}
	once    sync.Once
}

func (b *blockingBackend) Type() string { return "stub-fence" }

func (b *blockingBackend) release() { b.once.Do(func() { close(b.gate) }) }

func (b *blockingBackend) Spawn(spec terminal.TerminalBackendSpawnSpec) (terminal.TerminalBackendSession, error) {
	if err := b.backend.ensureSandboxModeFence(spec.Owner); err != nil {
		return nil, err
	}
	<-b.gate
	return stubBackendSession{}, nil
}

// TestSandboxModeFenceCoversUnpublishedSpawn is DSH's "also fences
// sandbox-mode changes across unpublished PTY creation": the fence consults
// owner activity, which includes a spawn that has not published yet.
func TestSandboxModeFenceCoversUnpublishedSpawn(t *testing.T) {
	requireBash(t)
	w, _ := harness(t, "danger-full-access", "", noSandbox, nil)
	backend := &blockingBackend{backend: &BashTerminalBackend{ctx: w.root}, gate: make(chan struct{})}
	t.Cleanup(backend.release)
	unregister, err := w.terminals.RegisterBackend(w.root, backend)
	if err != nil {
		t.Fatal(err)
	}
	defer unregister()
	spawned := make(chan terminal.TerminalSpawnResult, 1)
	failed := make(chan error, 1)
	go func() {
		result, err := w.terminals.Spawn(w.agent, terminal.TerminalSpawnRequest{Type: "stub-fence"}, context.Background())
		if err != nil {
			failed <- err
			return
		}
		spawned <- result
	}()
	// Wait for the pending spawn to register as owner activity.
	deadline := time.Now().Add(5 * time.Second)
	for !w.terminals.HasOwnerActivity(w.agent) {
		if time.Now().After(deadline) {
			t.Fatal("pending spawn never registered owner activity")
		}
		time.Sleep(time.Millisecond)
	}
	session := w.agent.Session()
	if err := sandboxpolicy.SetSandboxMode(session, sandbox.ModeReadOnly); err == nil || !strings.Contains(err.Error(), "open or being created") {
		t.Fatalf("mode change during a pending spawn: %v", err)
	}
	backend.release()
	select {
	case err := <-failed:
		t.Fatalf("spawn: %v", err)
	case result := <-spawned:
		if killed, err := w.terminals.Kill(w.agent, result.SessionID, "test"); err != nil || !killed {
			t.Fatalf("kill: %v %v", killed, err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("spawn did not complete")
	}
	if w.terminals.HasOwnerActivity(w.agent) {
		t.Fatal("owner still active after kill")
	}
	if err := sandboxpolicy.SetSandboxMode(session, sandbox.ModeReadOnly); err != nil {
		t.Fatalf("mode change after the pending spawn settled: %v", err)
	}
}

// hasFence reports whether the module fence table still holds this owner.
func hasFence(owner coreagent.Agent) bool {
	sandboxModeFences.Lock()
	defer sandboxModeFences.Unlock()
	_, ok := sandboxModeFences.owners[owner]
	return ok
}

// TestSandboxModeFenceReleasesWithTheOwner covers the Go-only lifetime rule:
// DSH's WeakMap stops tracking an Agent once it is collected; the Go table is
// a plain map, so the fence must be released when the Agent's own context
// unwinds or the owner (and its Session) would be retained for the process
// lifetime.
func TestSandboxModeFenceReleasesWithTheOwner(t *testing.T) {
	requireBash(t)
	w, _ := harness(t, "danger-full-access", "", noSandbox, nil)
	created := w.spawn(t, nil)
	if !hasFence(w.agent) {
		t.Fatal("spawn did not install the fence")
	}
	w.kill(t, created.SessionID)
	if err := w.scope.Dispose(); err != nil {
		t.Fatalf("dispose owner scope: %v", err)
	}
	if hasFence(w.agent) {
		t.Fatal("the fence outlived its owner")
	}
}
