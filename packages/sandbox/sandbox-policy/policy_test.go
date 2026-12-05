// Port of DSH packages/sandbox/sandbox-policy/tests/policy.spec.ts and
// tests/workspace-root.spec.ts (admission.spec.ts needs the unported agent
// loop; see PARITY.md).

package sandboxpolicy

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
)

func mount(t *testing.T, root cordis.Context, plugin cordis.Plugin, config cordis.Value) (*cordis.Fiber, error) {
	t.Helper()
	fiber, err := root.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	return fiber, err
}

func must(t *testing.T, root cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := mount(t, root, plugin, config)
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	return fiber
}

func newRoot(t *testing.T) cordis.Context {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	must(t, root, sessionprojection.Plugin{}, nil)
	return root
}

func mounted(t *testing.T, config map[string]any) (cordis.Context, *SandboxPolicyService) {
	t.Helper()
	if config == nil {
		config = map[string]any{}
	}
	root := newRoot(t)
	must(t, root, &Plugin{}, config)
	service, _ := cordis.Get(root, Key)
	return root, service
}

func promptMounted(t *testing.T, config map[string]any) (cordis.Context, *SandboxPolicyService) {
	t.Helper()
	if config == nil {
		config = map[string]any{}
	}
	root := newRoot(t)
	must(t, root, &systemprompt.Plugin{}, nil)
	must(t, root, &Plugin{}, config)
	service, _ := cordis.Get(root, Key)
	return root, service
}

func newSession(t *testing.T, id, cwd string) *session.Session {
	t.Helper()
	header := &session.SessionHeader{Version: session.SessionFormatVersion, ID: session.SessionID(id), Cwd: cwd}
	s, err := session.NewSession(session.SessionID(id), nil, header, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func resolve(t *testing.T, service *SandboxPolicyService, request SandboxPolicyRequest) sandbox.SandboxExecutionPolicy {
	t.Helper()
	policy, err := service.Resolve(request)
	if err != nil {
		t.Fatal(err)
	}
	return policy
}

func equal(t *testing.T, got sandbox.SandboxExecutionPolicy, want sandbox.SandboxExecutionPolicy) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

func setMode(t *testing.T, s *session.Session, mode sandbox.SandboxMode) {
	t.Helper()
	if err := SetSandboxMode(s, mode); err != nil {
		t.Fatal(err)
	}
}

func assemble(t *testing.T, root cordis.Context, s *session.Session) *systemprompt.PromptAssembly {
	t.Helper()
	prompt, _ := cordis.Get(root, systemprompt.Key)
	actx := &systemprompt.AssembleContext{}
	if s != nil {
		actx.Extra = map[string]any{coreagent.ExtraAgent: agenttest.WithSession(root, s)}
	}
	assembly, err := prompt.Assemble(context.Background(), actx)
	if err != nil {
		t.Fatal(err)
	}
	return assembly
}

func policyContext(t *testing.T, root cordis.Context, s *session.Session) (string, bool) {
	t.Helper()
	for _, entry := range assemble(t, root, s).Contexts {
		if entry.Name == ContextName {
			return entry.Text, true
		}
	}
	return "", false
}

func TestDefaultsToReadOnlyUnderProcessCwd(t *testing.T) {
	_, service := mounted(t, nil)
	cwd, _ := os.Getwd()
	if service.DefaultMode != sandbox.ModeReadOnly || service.WorkspaceRoot != cwd {
		t.Fatal(service.DefaultMode, service.WorkspaceRoot)
	}
}

func TestPreservesExecutionWorldRootSpelling(t *testing.T) {
	_, service := mounted(t, map[string]any{"mode": "workspace-write", "workspaceRoot": "/ws/../ws/./sub"})
	if service.DefaultMode != sandbox.ModeWorkspaceWrite || service.WorkspaceRoot != "/ws/../ws/./sub" {
		t.Fatal(service.WorkspaceRoot)
	}
}

func TestRejectsInvalidDeploymentRoot(t *testing.T) {
	for _, workspaceRoot := range []string{"relative/workspace", "/invalid\x00root"} {
		root := newRoot(t)
		_, err := mount(t, root, &Plugin{}, map[string]any{"workspaceRoot": workspaceRoot})
		if err == nil || !strings.Contains(err.Error(), "sandbox-policy: workspace root must be an absolute execution-world path") {
			t.Fatal(err)
		}
		if _, ok := cordis.Get(root, Key); ok {
			t.Fatal("service provided")
		}
	}
}

func TestRejectsSessionCwdWithNul(t *testing.T) {
	cwd := "/invalid\x00session"
	_, service := mounted(t, map[string]any{"mode": "workspace-write", "workspaceRoot": "/ws"})
	_, err := service.Resolve(SandboxPolicyRequest{Session: newSession(t, "sess-invalid-cwd", cwd)})
	var invalid *sandbox.SandboxInvalidRootError
	if !errors.As(err, &invalid) || invalid.ErrorCode() != "SANDBOX_INVALID_ROOT" ||
		err.Error() != "Invalid sandbox workspace root "+stringify(cwd)+": the Session working directory must be an absolute execution-world path without NUL bytes" {
		t.Fatalf("%#v", err)
	}
}

func TestResolvesDeploymentPolicyForAgentlessCall(t *testing.T) {
	_, service := mounted(t, map[string]any{"mode": "workspace-write", "workspaceRoot": "/fallback"})
	equal(t, resolve(t, service, SandboxPolicyRequest{}), sandbox.SandboxExecutionPolicy{Mode: "workspace-write", WorkspaceRoot: "/fallback"})
}

func TestCarriesDetachedCopyOfConfiguredRoots(t *testing.T) {
	configured := []any{"/projects/shared/.git", "/projects/shared/../shared/worktrees"}
	_, service := mounted(t, map[string]any{"mode": "workspace-write", "workspaceRoot": "/fallback", "additionalWritableRoots": configured})
	configured[0] = "/late/mutation"
	policy := resolve(t, service, SandboxPolicyRequest{})
	want := []string{"/projects/shared/.git", "/projects/shared/../shared/worktrees"}
	if !reflect.DeepEqual(policy.AdditionalWritableRoots, want) {
		t.Fatal(policy.AdditionalWritableRoots)
	}
	// Detached: mutating a resolved copy does not reach the service.
	policy.AdditionalWritableRoots[0] = "/mutated"
	if !reflect.DeepEqual(service.AdditionalWritableRoots, want) {
		t.Fatal(service.AdditionalWritableRoots)
	}
}

func TestRejectsRelativeAdditionalRoot(t *testing.T) {
	root := newRoot(t)
	_, err := mount(t, root, &Plugin{}, map[string]any{"additionalWritableRoots": []any{"relative/extra"}})
	if err == nil || !strings.Contains(err.Error(), "sandbox-policy: writable directories must be absolute execution-world paths without NUL bytes") {
		t.Fatal(err)
	}
	if _, ok := cordis.Get(root, Key); ok {
		t.Fatal("service provided")
	}
}

func TestResolvesEachSessionModeAndCwdTogether(t *testing.T) {
	_, service := mounted(t, map[string]any{"mode": "workspace-write", "workspaceRoot": "/fallback"})
	first := newSession(t, "sess-first", "/projects/first")
	second := newSession(t, "sess-second", "/projects/second")
	setMode(t, second, sandbox.ModeReadOnly)
	equal(t, resolve(t, service, SandboxPolicyRequest{Session: first}), sandbox.SandboxExecutionPolicy{Mode: "workspace-write", WorkspaceRoot: "/projects/first", SessionID: "sess-first"})
	equal(t, resolve(t, service, SandboxPolicyRequest{Session: second}), sandbox.SandboxExecutionPolicy{Mode: "read-only", WorkspaceRoot: "/projects/second", SessionID: "sess-second"})
	if _, ok := service.OverrideOf(first); ok {
		t.Fatal("first has an override")
	}
	if mode, ok := service.OverrideOf(second); !ok || mode != sandbox.ModeReadOnly {
		t.Fatal(mode)
	}
	equal(t, resolve(t, service, SandboxPolicyRequest{}), sandbox.SandboxExecutionPolicy{Mode: "workspace-write", WorkspaceRoot: "/fallback"})
}

func TestPreservesSymlinkSensitiveSessionCwd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks")
	}
	dir := t.TempDir()
	lexical := filepath.Join(dir, "lexical")
	child := filepath.Join(dir, "physical", "child")
	_ = os.MkdirAll(lexical, 0o755)
	_ = os.MkdirAll(child, 0o755)
	link := filepath.Join(lexical, "link")
	if err := os.Symlink(child, link); err != nil {
		t.Fatal(err)
	}
	cwd := link + string(filepath.Separator) + ".."
	_, service := mounted(t, map[string]any{"mode": "workspace-write", "workspaceRoot": "/fallback"})
	equal(t, resolve(t, service, SandboxPolicyRequest{Session: newSession(t, "sess-symlink-parent", cwd)}),
		sandbox.SandboxExecutionPolicy{Mode: "workspace-write", WorkspaceRoot: cwd, SessionID: "sess-symlink-parent"})
}

func TestApprovedModeOutranksSessionMode(t *testing.T) {
	_, service := mounted(t, map[string]any{"workspaceRoot": "/fallback"})
	active := newSession(t, "sess-approved", "/projects/approved")
	setMode(t, active, sandbox.ModeReadOnly)
	equal(t, resolve(t, service, SandboxPolicyRequest{Session: active, Mode: sandbox.ModeDangerFullAccess}),
		sandbox.SandboxExecutionPolicy{Mode: "danger-full-access", WorkspaceRoot: "/projects/approved", SessionID: "sess-approved"})
}

func TestUsesConfiguredRootWithoutSessionCwd(t *testing.T) {
	_, service := mounted(t, map[string]any{"workspaceRoot": "/fallback"})
	if got := resolve(t, service, SandboxPolicyRequest{Session: newSession(t, "sess-no-cwd", "")}).WorkspaceRoot; got != "/fallback" {
		t.Fatal(got)
	}
}

func TestRejectsModeOutsideVocabulary(t *testing.T) {
	root := newRoot(t)
	if _, err := mount(t, root, &Plugin{}, map[string]any{"mode": "yolo"}); err == nil {
		t.Fatal("accepted")
	}
}

func TestDisposesServiceAndContextContribution(t *testing.T) {
	root := newRoot(t)
	must(t, root, &systemprompt.Plugin{}, nil)
	fiber := must(t, root, &Plugin{}, map[string]any{})
	if text, _ := policyContext(t, root, newSession(t, "sess-hmr", "")); !strings.Contains(text, "read-only") {
		t.Fatal(text)
	}
	fiber.Dispose()
	if _, ok := cordis.Get(root, Key); ok {
		t.Fatal("service retained")
	}
	if _, ok := policyContext(t, root, nil); ok {
		t.Fatal("context retained")
	}
}

// --- session writable-root registrations ---

func register(t *testing.T, service *SandboxPolicyService, owner cordis.Context, s *session.Session, directory string) *cordis.Disposer {
	t.Helper()
	disposer, err := service.RegisterWritableRoot(owner, s, directory)
	if err != nil {
		t.Fatal(err)
	}
	return disposer
}

func roots(t *testing.T, service *SandboxPolicyService, s *session.Session) []string {
	t.Helper()
	return resolve(t, service, SandboxPolicyRequest{Session: s}).AdditionalWritableRoots
}

func TestRegistrationsIsolateSessionsAndDetach(t *testing.T) {
	root, service := mounted(t, map[string]any{"mode": "workspace-write", "additionalWritableRoots": []any{"/shared"}})
	first := newSession(t, "first", "/workspace")
	second := newSession(t, "second", "/workspace")
	before := resolve(t, service, SandboxPolicyRequest{Session: first})
	remove := register(t, service, root, first, "/memory")
	granted := resolve(t, service, SandboxPolicyRequest{Session: first})
	if !reflect.DeepEqual(granted.AdditionalWritableRoots, []string{"/shared", "/memory"}) ||
		!reflect.DeepEqual(before.AdditionalWritableRoots, []string{"/shared"}) ||
		!reflect.DeepEqual(roots(t, service, second), []string{"/shared"}) ||
		!reflect.DeepEqual(resolve(t, service, SandboxPolicyRequest{}).AdditionalWritableRoots, []string{"/shared"}) {
		t.Fatal(granted, before)
	}
	resumed, err := session.NewSession(first.ID(), first.Events(), func() *session.SessionHeader { h := first.Header(); return &h }(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(roots(t, service, resumed), []string{"/shared"}) {
		t.Fatal("resumed Session inherited a runtime grant")
	}
	remove.Dispose()
	if !reflect.DeepEqual(roots(t, service, first), []string{"/shared"}) || !reflect.DeepEqual(granted.AdditionalWritableRoots, []string{"/shared", "/memory"}) {
		t.Fatal("dispose")
	}
}

type grantPlugin struct {
	service *SandboxPolicyService
	session *session.Session
}

func (*grantPlugin) Name() string     { return "grants" }
func (*grantPlugin) Inject() []string { return []string{ServiceName} }
func (p *grantPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	for _, directory := range []string{"/memory", "/plugin-only", "/shared"} {
		if _, err := p.service.RegisterWritableRoot(ctx, p.session, directory); err != nil {
			return err
		}
	}
	return nil
}

func TestDuplicateGrantsAreIndependentlyOwned(t *testing.T) {
	root, service := mounted(t, map[string]any{"mode": "workspace-write", "additionalWritableRoots": []any{"/shared"}})
	active := newSession(t, "duplicates", "")
	fiber := must(t, root, &grantPlugin{service: service, session: active}, nil)
	remove := register(t, service, root, active, "/memory")
	if got := roots(t, service, active); !reflect.DeepEqual(got, []string{"/shared", "/memory", "/plugin-only"}) {
		t.Fatal(got)
	}
	fiber.Dispose()
	if got := roots(t, service, active); !reflect.DeepEqual(got, []string{"/shared", "/memory"}) {
		t.Fatal(got)
	}
	remove.Dispose()
	replacement := register(t, service, root, active, "/replacement")
	remove.Dispose()
	if got := roots(t, service, active); !reflect.DeepEqual(got, []string{"/shared", "/replacement"}) {
		t.Fatal(got)
	}
	replacement.Dispose()
	if got := roots(t, service, active); !reflect.DeepEqual(got, []string{"/shared"}) {
		t.Fatal(got)
	}
}

func TestRejectsInvalidRegistration(t *testing.T) {
	for _, directory := range []string{"relative/memory", "/memory\x00invalid"} {
		root, service := mounted(t, nil)
		active := newSession(t, "invalid", "")
		if _, err := service.RegisterWritableRoot(root, active, directory); err == nil || !strings.Contains(err.Error(), "absolute execution-world paths") {
			t.Fatal(err)
		}
		if roots(t, service, active) != nil {
			t.Fatal("grant installed")
		}
	}
}

func TestRegistrationsUpdateRequestContextOnly(t *testing.T) {
	root, service := mounted(t, map[string]any{"mode": "workspace-write"})
	must(t, root, &systemprompt.Plugin{}, nil)
	active := newSession(t, "context", "/workspace")
	before := assemble(t, root, active)
	remove := register(t, service, root, active, "/memory")
	after := assemble(t, root, active)
	beforePrompt, _ := systemprompt.RenderPrompt(before)
	afterPrompt, _ := systemprompt.RenderPrompt(after)
	snapshot, _ := systemprompt.RenderContextSnapshot(after)
	if beforePrompt != afterPrompt || !strings.Contains(snapshot, `Additional writable directories: ["/memory"]`) {
		t.Fatal(snapshot)
	}
	setMode(t, active, sandbox.ModeReadOnly)
	if resolve(t, service, SandboxPolicyRequest{Session: active}).Mode != sandbox.ModeReadOnly {
		t.Fatal("mode")
	}
	if text, _ := policyContext(t, root, active); strings.Contains(text, "/memory") {
		t.Fatal(text)
	}
	setMode(t, active, sandbox.ModeWorkspaceWrite)
	remove.Dispose()
	if roots(t, service, active) != nil {
		t.Fatal("grant retained")
	}
	if text, _ := policyContext(t, root, active); strings.Contains(text, "/memory") {
		t.Fatal(text)
	}
}

// --- sandbox:policy request context ---

const readOnlyText = "Current DSH file policy: read-only. Any available operation enforced by the DSH file sandbox cannot modify files in the standing mode. Do not refuse a required modification from this policy alone: try an available tool normally and follow any denial and escalation guidance it returns."
const dangerText = "Current DSH file policy: danger-full-access. The DSH file sandbox does not restrict file modifications by available operations."

func writeText(root string) string {
	return "Current DSH file policy: workspace-write. Any available operation enforced by the DSH file sandbox may modify files under the session workspace: " + stringify(root) + ". Some platform temporary areas may also be writable."
}

func TestRendersExactPolicyPerMode(t *testing.T) {
	workspaceRoot := "/projects/../projects/current"
	for mode, want := range map[string]string{"read-only": readOnlyText, "workspace-write": writeText(workspaceRoot), "danger-full-access": dangerText} {
		root, _ := promptMounted(t, map[string]any{"mode": mode, "workspaceRoot": "/fallback"})
		if text, _ := policyContext(t, root, newSession(t, "sess-"+mode, workspaceRoot)); text != want {
			t.Fatalf("%s: %s", mode, text)
		}
	}
}

func TestRendersExtraWritableDirectories(t *testing.T) {
	root, _ := promptMounted(t, map[string]any{"mode": "workspace-write", "workspaceRoot": "/fallback", "additionalWritableRoots": []any{"/projects/shared/.git", "/projects/shared/worktrees"}})
	want := `Current DSH file policy: workspace-write. Any available operation enforced by the DSH file sandbox may modify files under the session workspace: "/projects/current". Additional writable directories: ["/projects/shared/.git","/projects/shared/worktrees"]. On Windows, these additional grants apply to file tools only, not sandboxed processes. Some platform temporary areas may also be writable.`
	if text, _ := policyContext(t, root, newSession(t, "sess-extra", "/projects/current")); text != want {
		t.Fatal(text)
	}
}

func TestReadOnlyDoesNotAdvertiseExtraDirectories(t *testing.T) {
	root, _ := promptMounted(t, map[string]any{"mode": "read-only", "workspaceRoot": "/fallback", "additionalWritableRoots": []any{"/projects/shared/.git"}})
	if text, _ := policyContext(t, root, newSession(t, "sess-readonly-extra", "/projects/current")); text != readOnlyText {
		t.Fatal(text)
	}
}

func TestPromptByteStableAcrossTMPDIR(t *testing.T) {
	root, _ := promptMounted(t, map[string]any{"mode": "workspace-write"})
	active := newSession(t, "sess-tmpdir-stability", "/projects/current")
	t.Setenv("TMPDIR", "/tmp/first-host-temp")
	first := assemble(t, root, active)
	t.Setenv("TMPDIR", "/tmp/second-host-temp")
	second := assemble(t, root, active)
	p1, _ := systemprompt.RenderPrompt(first)
	p2, _ := systemprompt.RenderPrompt(second)
	c1, _ := systemprompt.RenderContextSnapshot(first)
	c2, _ := systemprompt.RenderContextSnapshot(second)
	if p1 != p2 || c1 != c2 || strings.Contains(c1, "host-temp") {
		t.Fatal(c1, c2)
	}
}

func TestReflectsLatestDurableSwitch(t *testing.T) {
	root, _ := promptMounted(t, nil)
	active := newSession(t, "sess-switch", "/projects/current")
	first, _ := policyContext(t, root, active)
	if again, _ := policyContext(t, root, active); again != first {
		t.Fatal("unstable")
	}
	setMode(t, active, sandbox.ModeDangerFullAccess)
	if text, _ := policyContext(t, root, active); text != dangerText {
		t.Fatal(text)
	}
	setMode(t, active, sandbox.ModeWorkspaceWrite)
	if text, _ := policyContext(t, root, active); text != writeText("/projects/current") {
		t.Fatal(text)
	}
}

func TestReconstructsResumedPolicyFromLog(t *testing.T) {
	active := newSession(t, "sess-resume", "/projects/current")
	setMode(t, active, sandbox.ModeWorkspaceWrite)
	header := active.Header()
	resumed, err := session.NewSession(active.ID(), active.Events(), &header, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	root, _ := promptMounted(t, map[string]any{"mode": "read-only"})
	if text, _ := policyContext(t, root, resumed); !strings.Contains(text, "workspace-write") {
		t.Fatal(text)
	}
	if text, ok := policyContext(t, root, nil); !ok || text != "" {
		t.Fatal(text, ok)
	}
}

// --- the sandbox/mode session kit ---

func TestSandboxModesListsEveryMode(t *testing.T) {
	if !reflect.DeepEqual(SANDBOX_MODES, []string{"read-only", "workspace-write", "danger-full-access"}) {
		t.Fatal(SANDBOX_MODES)
	}
}

func TestProjectionFoldsToLastSwitch(t *testing.T) {
	root, _ := mounted(t, nil)
	registry, _ := cordis.Get(root, sessionprojection.Key)
	s := newSession(t, "sess-fold", "")
	value := func() string {
		checkpoint, err := registry.Checkpoint(s)
		if err != nil {
			t.Fatal(err)
		}
		encoded, _ := json.Marshal(checkpoint[ProjectionKey].Val)
		return string(encoded)
	}
	if got := value(); got != "null" {
		t.Fatal(got)
	}
	setMode(t, s, sandbox.ModeWorkspaceWrite)
	setMode(t, s, sandbox.ModeReadOnly)
	if got := value(); got != `"read-only"` {
		t.Fatal(got)
	}
}

func TestSetSandboxModeAppendsOneEvent(t *testing.T) {
	s := newSession(t, "sess-write", "")
	setMode(t, s, sandbox.ModeDangerFullAccess)
	var found []string
	for _, event := range s.Events() {
		if event.Type == EventMode {
			data, _ := session.DecodeData[map[string]any](event)
			encoded, _ := json.Marshal(data)
			found = append(found, string(encoded))
		}
	}
	if !reflect.DeepEqual(found, []string{`{"mode":"danger-full-access"}`}) {
		t.Fatal(found)
	}
}

// --- workspace-root.spec.ts ---

func git(t *testing.T, cwd string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "core.hooksPath=/dev/null"}, args...)...)
	cmd.Dir = cwd
	var env []string
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "GIT_DIR=") && !strings.HasPrefix(entry, "GIT_WORK_TREE=") {
			env = append(env, entry)
		}
	}
	cmd.Env = append(env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_AUTHOR_NAME=Policy fixture", "GIT_AUTHOR_EMAIL=policy@example.invalid",
		"GIT_COMMITTER_NAME=Policy fixture", "GIT_COMMITTER_EMAIL=policy@example.invalid")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

func scratch(t *testing.T) (string, string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(base, "repo")
	_ = os.Mkdir(repo, 0o755)
	git(t, repo, "init", "-q", "-b", "main")
	git(t, repo, "config", "commit.gpgSign", "false")
	if err := os.WriteFile(filepath.Join(repo, "tracked.txt"), []byte("initial\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "add", "tracked.txt")
	git(t, repo, "commit", "-q", "-m", "initial")
	return base, repo
}

type withDirectory struct {
	root        cordis.Context
	sessions    *session.SessionStore
	directories *workingdirectory.WorkingDirectoryService
	policy      *SandboxPolicyService
}

func mountedWithDirectory(t *testing.T, base, defaultDirectory string) *withDirectory {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	must(t, root, session.Plugin{}, nil)
	must(t, root, sessionprojection.Plugin{}, nil)
	must(t, root, &systemprompt.Plugin{}, nil)
	must(t, root, fslocal.Plugin{}, map[string]any{"cwd": base})
	config := map[string]any{}
	if defaultDirectory != "" {
		config["defaultDirectory"] = defaultDirectory
	}
	must(t, root, &workingdirectory.Plugin{}, config)
	must(t, root, &Plugin{}, map[string]any{"mode": "workspace-write", "workspaceRoot": base})
	h := &withDirectory{root: root}
	h.sessions, _ = cordis.Get(root, session.Key)
	h.directories, _ = cordis.Get(root, workingdirectory.Key)
	h.policy, _ = cordis.Get(root, Key)
	return h
}

func TestWorkspaceRootFollowsSessionIntoWorktreeAndBack(t *testing.T) {
	base, repo := scratch(t)
	h := mountedWithDirectory(t, base, "")
	worktree := filepath.Join(repo, ".agents", "worktrees", "topic")
	_ = os.MkdirAll(filepath.Join(repo, ".agents", "worktrees"), 0o755)
	git(t, repo, "worktree", "add", "-q", "-b", "topic", worktree)
	s, err := h.sessions.Create(h.root, "boundary", &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{Cwd: repo}})
	if err != nil {
		t.Fatal(err)
	}
	agent := agenttest.WithSession(h.root, s)
	if got := resolve(t, h.policy, SandboxPolicyRequest{Session: s}).WorkspaceRoot; got != repo {
		t.Fatal(got)
	}
	if _, err := s.Append(workingdirectory.EventChange, workingdirectory.WorkspaceRootChangeData{Cwd: filepath.Join(repo, ".agents")}, nil); err != nil {
		t.Fatal(err)
	}
	if h.directories.Get(s) != repo || resolve(t, h.policy, SandboxPolicyRequest{Session: s}).WorkspaceRoot != repo {
		t.Fatal("stored change moved the boundary")
	}
	if _, err := h.directories.Set(nil, agent, worktree); err != nil {
		t.Fatal(err)
	}
	equal(t, resolve(t, h.policy, SandboxPolicyRequest{Session: s}), sandbox.SandboxExecutionPolicy{Mode: "workspace-write", WorkspaceRoot: worktree, SessionID: "boundary"})
	revoke := register(t, h.policy, h.root, s, filepath.Join(repo, ".git"))
	equal(t, resolve(t, h.policy, SandboxPolicyRequest{Session: s}), sandbox.SandboxExecutionPolicy{Mode: "workspace-write", WorkspaceRoot: worktree, AdditionalWritableRoots: []string{filepath.Join(repo, ".git")}, SessionID: "boundary"})
	revoke.Dispose()
	if _, err := h.directories.Set(nil, agent, repo); err != nil {
		t.Fatal(err)
	}
	equal(t, resolve(t, h.policy, SandboxPolicyRequest{Session: s}), sandbox.SandboxExecutionPolicy{Mode: "workspace-write", WorkspaceRoot: repo, SessionID: "boundary"})
}

func TestSessionWithoutDirectoryBoundedByDirectoryDefault(t *testing.T) {
	base, repo := scratch(t)
	h := mountedWithDirectory(t, base, repo)
	s, err := h.sessions.Create(h.root, "no-directory", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := resolve(t, h.policy, SandboxPolicyRequest{Session: s}).WorkspaceRoot; got != repo {
		t.Fatal(got)
	}
	if got := resolve(t, h.policy, SandboxPolicyRequest{}).WorkspaceRoot; got != base {
		t.Fatal(got)
	}
}
