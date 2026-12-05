// Port of DSH packages/experimental/sandbox-policy-git/tests/harness.ts:
// shared fixtures — a committed repository, a composition with the policy and
// directory services, and announced Agents.

package sandboxpolicygit

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/internal/testenv"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
)

// gitEnv is the environment of fixture Git: no host configuration, a fixed identity.
func gitEnv() []string {
	var env []string
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		switch key {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_CONFIG_NOSYSTEM", "GIT_CONFIG_GLOBAL":
			continue
		}
		env = append(env, entry)
	}
	// English diagnostics: the denial assertions read stderr.
	return append(env, "LC_ALL=C", "LANGUAGE=", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_AUTHOR_NAME=Grant fixture", "GIT_AUTHOR_EMAIL=grant@example.invalid",
		"GIT_COMMITTER_NAME=Grant fixture", "GIT_COMMITTER_EMAIL=grant@example.invalid")
}

// runGit runs Git without host configuration or hooks.
func runGit(t *testing.T, cwd string, args ...string) string {
	t.Helper()
	command := exec.Command("git", append([]string{"-c", "core.hooksPath=/dev/null"}, args...)...)
	command.Dir = cwd
	command.Env = gitEnv()
	out, err := command.Output()
	if err != nil {
		stderr := ""
		if exit, ok := err.(*exec.ExitError); ok {
			stderr = string(exit.Stderr)
		}
		t.Fatalf("git %v: %v: %s", args, err, stderr)
	}
	return strings.TrimSpace(string(out))
}

func requireGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		testenv.SkipDependency(t, "git", err)
	}
}

// scratch is a private directory holding a repository with one commit and
// room for checkouts beside it; parent "" is the temporary directory.
func scratch(t *testing.T, parent string) (base, repo string) {
	t.Helper()
	requireGit(t)
	if parent == "" {
		parent = os.TempDir()
	}
	dir, err := os.MkdirTemp(parent, "dsh-sandbox-policy-git-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	base, err = filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return base, repository(t, base, "repo")
}

// repository creates a repository with one commit at `<base>/<name>`.
func repository(t *testing.T, base, name string) string {
	t.Helper()
	repo := filepath.Join(base, name)
	mustDo(t, os.Mkdir(repo, 0o755))
	runGit(t, repo, "init", "-q", "-b", "main")
	runGit(t, repo, "config", "commit.gpgSign", "false")
	mustDo(t, os.WriteFile(filepath.Join(repo, "tracked.txt"), []byte("initial\n"), 0o644))
	runGit(t, repo, "add", "tracked.txt")
	runGit(t, repo, "commit", "-q", "-m", "initial")
	return repo
}

// worktree adds a linked worktree of repo on a new branch named after its directory.
func worktree(t *testing.T, repo, base, name string) string {
	t.Helper()
	path := filepath.Join(base, name)
	runGit(t, repo, "worktree", "add", "-q", "-b", name, path)
	return path
}

func mustDo(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// hookedFS is the local filesystem with replaceable `lstat` and `readBytes`
// (DSH's `vi.spyOn(ctx.fs, …)`).
type hookedFS struct {
	dshfs.FileSystem
	mu        sync.Mutex
	lstat     []func(c context.Context, path string, opts dshfs.ResolveOptions) (*dshfs.FsPathInfo, error)
	readBytes func(c context.Context, target dshfs.FsTarget, maxBytes int64) ([]byte, error)
}

func (h *hookedFS) Lstat(c context.Context, path string, opts dshfs.ResolveOptions) (*dshfs.FsPathInfo, error) {
	h.mu.Lock()
	var hook func(context.Context, string, dshfs.ResolveOptions) (*dshfs.FsPathInfo, error)
	if len(h.lstat) > 0 {
		hook, h.lstat = h.lstat[0], h.lstat[1:]
	}
	h.mu.Unlock()
	if hook != nil {
		return hook(c, path, opts)
	}
	return h.FileSystem.Lstat(c, path, opts)
}

func (h *hookedFS) ReadBytes(c context.Context, target dshfs.FsTarget, maxBytes int64) ([]byte, error) {
	h.mu.Lock()
	hook := h.readBytes
	h.mu.Unlock()
	if hook != nil {
		return hook(c, target, maxBytes)
	}
	return h.FileSystem.ReadBytes(c, target, maxBytes)
}

// hookedPlugin provides `ctx.fs` as a hookedFS over the local filesystem.
type hookedPlugin struct {
	cwd string
	fs  **hookedFS
}

func (hookedPlugin) Name() string { return "LocalFileSystem" }

func (p hookedPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	local, err := fslocal.NewLocalFileSystem(ctx, fslocal.Config{Cwd: p.cwd, DiffBasisMaxBytes: fslocal.DefaultDiffBasisMaxBytes})
	if err != nil {
		return err
	}
	*p.fs = &hookedFS{FileSystem: local}
	_, err = ctx.Provide(dshfs.Key, dshfs.FileSystem(*p.fs))
	return err
}

// filesystem is a local filesystem provider for paths below base.
func filesystem(t *testing.T, base string) dshfs.FileSystem {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mount(t, root, fslocal.Plugin{}, map[string]any{"cwd": base})
	fs, _ := cordis.Get(root, dshfs.Key)
	return fs
}

func mount(t *testing.T, root cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := root.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatal(err)
	}
	return fiber
}

// logSink records warning and debug log messages.
type logSink struct {
	mu    sync.Mutex
	warn  []string
	debug []string
}

func (s *logSink) Export(record cordis.LogRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch record.Level {
	case cordis.LogWarn:
		s.warn = append(s.warn, record.Message)
	case cordis.LogDebug:
		s.debug = append(s.debug, record.Message)
	}
}

func (s *logSink) warnings() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.warn...)
}

func (s *logSink) debugs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.debug...)
}

// world is one composition of the services the plugin injects.
type world struct {
	t           *testing.T
	root        cordis.Context
	fs          *hookedFS
	sessions    *session.SessionStore
	agents      *coreagent.AgentRegistry
	policy      *sandboxpolicy.SandboxPolicyService
	directories *workingdirectory.WorkingDirectoryService
	prompt      *systemprompt.SystemPrompt
	logs        *logSink
}

// compose mounts the services the plugin injects, under a `workspace-write`
// default, without the plugin.
func compose(t *testing.T, base string, additionalWritableRoots ...string) *world {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	w := &world{t: t, root: root, logs: &logSink{}}
	if _, err := root.LogExporter(w.logs); err != nil {
		t.Fatal(err)
	}
	root.Logger().Service().SetLevel(cordis.LogDebug)
	mount(t, root, session.Plugin{}, nil)
	mount(t, root, sessionprojection.Plugin{}, nil)
	agents, err := agenttest.Mount(root)
	mustDo(t, err)
	mount(t, root, &systemprompt.Plugin{}, nil)
	mount(t, root, hookedPlugin{cwd: base, fs: &w.fs}, nil)
	roots := []any{}
	for _, directory := range additionalWritableRoots {
		roots = append(roots, directory)
	}
	mount(t, root, &sandboxpolicy.Plugin{}, map[string]any{"mode": "workspace-write", "workspaceRoot": base, "additionalWritableRoots": roots})
	mount(t, root, &workingdirectory.Plugin{}, nil)
	w.agents = agents
	w.sessions, _ = cordis.Get(root, session.Key)
	w.policy, _ = cordis.Get(root, sandboxpolicy.Key)
	w.directories, _ = cordis.Get(root, workingdirectory.Key)
	w.prompt, _ = cordis.Get(root, systemprompt.Key)
	return w
}

// plugin mounts the plugin under test.
func (w *world) plugin() *cordis.Fiber {
	w.t.Helper()
	return mount(w.t, w.root, &Plugin{}, nil)
}

// agentIn is an Agent whose Session was opened in cwd. The Session lives in
// the Session store, as every product Session does, unless detached asks
// for one that publishes no `session/event`.
func (w *world) agentIn(cwd, name string, detached bool) *agenttest.Stub {
	w.t.Helper()
	fiber := mount(w.t, w.root, &scopePlugin{}, nil)
	scope, _ := fiber.Context()
	if detached {
		s, err := session.NewSession(session.SessionID(name), nil, &session.SessionHeader{
			Version: session.SessionFormatVersion, ID: session.SessionID(name), Cwd: cwd,
		}, nil, nil)
		mustDo(w.t, err)
		return agenttest.WithSession(scope, s)
	}
	s, err := w.sessions.Create(w.root, session.SessionID(name), &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{Cwd: cwd}})
	mustDo(w.t, err)
	return agenttest.WithSession(scope, s)
}

// scopePlugin is DSH's `ctx.plugin(() => {})`: an empty fiber whose context an Agent owns.
type scopePlugin struct{}

func (*scopePlugin) Name() string { return "agent-scope" }

func (*scopePlugin) Activate(cordis.Context, cordis.Value) error { return nil }

// announced announces an Agent in cwd and waits for its creation listeners;
// dispose unregisters it.
func (w *world) announced(cwd, name string, detached bool) (*agenttest.Stub, func()) {
	w.t.Helper()
	agent := w.agentIn(cwd, name, detached)
	dispose, err := w.agents.Register(w.root, agent)
	mustDo(w.t, err)
	return agent, dispose
}

// extraRoots are the directories a Session's policy grants beyond its workspace root.
func (w *world) extraRoots(agent coreagent.Agent) []string {
	w.t.Helper()
	policy, err := w.policy.Resolve(sandboxpolicy.SandboxPolicyRequest{Session: agent.Session()})
	mustDo(w.t, err)
	return policy.AdditionalWritableRoots
}

func (w *world) ensure(c context.Context, agent coreagent.Agent) (string, error) {
	if c == nil {
		c = context.Background()
	}
	return w.directories.Ensure(c, agent)
}

func (w *world) set(agent coreagent.Agent, path string) (string, error) {
	return w.directories.Set(context.Background(), agent, path)
}

// gate is a promise with its resolver, for holding one filesystem read open.
type gate struct {
	once sync.Once
	ch   chan struct{}
}

func newGate() *gate { return &gate{ch: make(chan struct{})} }

func (g *gate) open() { g.once.Do(func() { close(g.ch) }) }

// held is one held `lstat`.
type held struct {
	entered *gate
	release *gate
	mu      sync.Mutex
	seen    context.Context
}

func (h *held) signal() context.Context {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.seen
}

// holdNextLstat holds the next `lstat` of the filesystem until released,
// then lets it read or fail.
func (w *world) holdNextLstat(settle string) *held {
	h := &held{entered: newGate(), release: newGate()}
	// A failed case must not leave the read, and so the unload, waiting.
	w.t.Cleanup(h.release.open)
	w.fs.mu.Lock()
	w.fs.lstat = append(w.fs.lstat, func(c context.Context, path string, opts dshfs.ResolveOptions) (*dshfs.FsPathInfo, error) {
		h.mu.Lock()
		h.seen = c
		h.mu.Unlock()
		h.entered.open()
		<-h.release.ch
		if settle == "fail" {
			return nil, errReadInterrupted
		}
		return w.fs.FileSystem.Lstat(c, path, opts)
	})
	w.fs.mu.Unlock()
	return h
}

type stringError string

func (e stringError) Error() string { return string(e) }

const errReadInterrupted = stringError("read interrupted")

// runtimeGOOS restores `platform` after a case pretends to be another host.
var runtimeGOOS = runtime.GOOS
