// Port of DSH packages/deliverables/workspace-changes/tests/git.spec.ts: git
// command bounds, snapshot recovery, and diff failure reporting.

package workspacechanges

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
)

var treeID = regexp.MustCompile(`^[0-9a-f]{40,64}$`)

func mountT(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := ctx.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatalf("mount %s: %v", plugin.Name(), err)
	}
	return fiber
}

type runnerHost struct {
	root     cordis.Context
	runtime  subprocess.Runtime
	sessions *session.SessionStore
}

func newRunnerHost(t *testing.T) *runnerHost {
	t.Helper()
	requireGit(t)
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mountT(t, root, session.Plugin{}, nil)
	mountT(t, root, subprocesslocal.Plugin{}, nil)
	runtime, _ := cordis.Get(root, subprocess.Key)
	sessions, _ := cordis.Get(root, session.Key)
	return &runnerHost{root: root, runtime: runtime, sessions: sessions}
}

func (h *runnerHost) runner(t *testing.T, limits GitLimits, executable string) *GitRunner {
	t.Helper()
	if limits.TimeoutMs == 0 {
		limits = GitLimits{TimeoutMs: 30_000, OutputMaxBytes: 1024 * 1024}
	}
	if executable == "" {
		executable = "git"
	}
	resolved, err := h.runtime.ResolveExecutable(context.Background(), executable, nil)
	if err != nil {
		resolved = executable
	}
	return NewGitRunner(h.runtime, resolved, limits)
}

func objectsIn(root string) func() (string, error) {
	return func() (string, error) { return filepath.Join(root, "objects"), nil }
}

var bg = context.Background()

func TestGitRunnerIgnoresAmbientIndexedConfiguration(t *testing.T) {
	h := newRunnerHost(t)
	cwd := scratchDir(t, "dsh-git-env-")
	git(t, cwd, "init", "-q", "-b", "main")
	command := h.runner(t, GitLimits{}, "")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.bare")
	t.Setenv("GIT_CONFIG_VALUE_0", "true")
	result, err := command.Run([]string{"rev-parse", "--is-bare-repository"}, GitRunOptions{Cwd: cwd, Signal: bg})
	if err != nil || !result.exited(0) {
		t.Fatalf("%v %+v", err, result)
	}
	if strings.TrimSpace(result.Stdout) != "false" {
		t.Fatal(result.Stdout)
	}
}

func TestGitRunnerReportsTimeoutsAndAborts(t *testing.T) {
	h := newRunnerHost(t)
	cwd := scratchDir(t, "dsh-git-runner-")
	slow := h.runner(t, GitLimits{TimeoutMs: 1, OutputMaxBytes: 1024}, "")
	if _, err := slow.Run([]string{"--version"}, GitRunOptions{Cwd: cwd, Signal: bg}); err == nil || !strings.Contains(err.Error(), "timed out after 1ms") {
		t.Fatal(err)
	}
	quick := h.runner(t, GitLimits{}, "")
	aborted, abort := context.WithCancel(bg)
	time.AfterFunc(0, abort)
	time.Sleep(time.Millisecond)
	if _, err := quick.Run([]string{"--version"}, GitRunOptions{Cwd: cwd, Signal: aborted}); err == nil || err.Error() != "git --version was aborted" {
		t.Fatal(err)
	}
	result, err := quick.Run([]string{"--version"}, GitRunOptions{Cwd: cwd, Signal: bg})
	if err != nil || !result.exited(0) || !strings.Contains(result.Stdout, "git version") {
		t.Fatalf("%v %+v", err, result)
	}
}

func TestSnapshotsARepositoryWithUnmergedEntries(t *testing.T) {
	h := newRunnerHost(t)
	cwd := scratchDir(t, "dsh-git-conflict-")
	git(t, cwd, "init", "-q", "-b", "main")
	writeFile(t, join(cwd, "f.txt"), "base\n")
	git(t, cwd, "add", "-A")
	git(t, cwd, "commit", "-q", "-m", "base")
	git(t, cwd, "checkout", "-q", "-b", "side")
	writeFile(t, join(cwd, "f.txt"), "side\n")
	git(t, cwd, "commit", "-q", "-am", "side")
	git(t, cwd, "checkout", "-q", "main")
	writeFile(t, join(cwd, "f.txt"), "main\n")
	git(t, cwd, "commit", "-q", "-am", "main")
	if _, err := gitErr(cwd, "merge", "side"); err == nil {
		t.Fatal("merge succeeded")
	}
	if !strings.Contains(git(t, cwd, "status", "--porcelain"), "UU f.txt") {
		t.Fatal("no conflict")
	}
	runner := h.runner(t, GitLimits{}, "")
	workspace, err := LocateGitWorkspace(runner, cwd, objectsIn(scratchDir(t, "dsh-git-store-")), bg)
	if err != nil || workspace == nil || workspace.Root != realpathT(t, cwd) {
		t.Fatalf("%v %+v", err, workspace)
	}
	tree, err := SnapshotTree(runner, workspace, bg)
	if err != nil || !treeID.MatchString(tree) {
		t.Fatalf("%v %q", err, tree)
	}
	if !strings.Contains(git(t, cwd, "status", "--porcelain"), "UU f.txt") {
		t.Fatal("index touched")
	}
}

func TestFailsLoudlyWhenTheRepositoryCannotBeWrittenOrDiffed(t *testing.T) {
	h := newRunnerHost(t)
	cwd := scratchDir(t, "dsh-git-broken-")
	runner := h.runner(t, GitLimits{}, "")
	store := objectsIn(scratchDir(t, "dsh-git-store-"))
	if workspace, err := LocateGitWorkspace(runner, cwd, store, bg); err != nil || workspace != nil {
		t.Fatalf("%v %+v", err, workspace)
	}
	broken := &GitWorkspace{Root: cwd, GitDir: join(cwd, "missing"), Scratch: cwd, Env: map[string]string{}, Excludes: []string{}}
	if _, err := SnapshotTree(runner, broken, bg); err == nil || !strings.Contains(err.Error(), "git add in") {
		t.Fatal(err)
	}
	if _, err := IgnoredPaths(runner, broken, []string{"x"}, bg); err == nil || !strings.Contains(err.Error(), "git check-ignore failed") {
		t.Fatal(err)
	}
	if ignored, err := IgnoredPaths(runner, broken, nil, bg); err != nil || len(ignored) != 0 {
		t.Fatal(ignored, err)
	}
	git(t, cwd, "init", "-q")
	workspace, err := LocateGitWorkspace(runner, cwd, store, bg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DiffTrees(runner, workspace, strings.Repeat("a", 40), strings.Repeat("b", 40), bg); err == nil || !strings.Contains(err.Error(), "git diff-tree failed") {
		t.Fatal(err)
	}
	var lines []string
	for i := range 50 {
		lines = append(lines, "line "+itoa(i))
	}
	writeFile(t, join(cwd, "many.txt"), strings.Join(lines, "\n"))
	before, err := SnapshotTree(runner, workspace, bg)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, join(cwd, "many.txt"), "gone")
	for i := range 20 {
		writeFile(t, join(cwd, "file-"+itoa(i)+".txt"), "x\n")
	}
	after, err := SnapshotTree(runner, workspace, bg)
	if err != nil {
		t.Fatal(err)
	}
	tiny := h.runner(t, GitLimits{TimeoutMs: 30_000, OutputMaxBytes: 16}, "")
	if _, err := DiffTrees(tiny, workspace, before, after, bg); err == nil || !strings.Contains(err.Error(), "exceeded") {
		t.Fatal(err)
	}
	if entries, err := DiffTrees(runner, workspace, before, after, bg); err != nil || len(entries) != 21 {
		t.Fatal(len(entries), err)
	}
}

func TestSnapshotsPastAnUnreadableFile(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("permissions cannot be revoked here (Windows or root)")
	}
	h := newRunnerHost(t)
	cwd := scratchDir(t, "dsh-git-unreadable-")
	git(t, cwd, "init", "-q", "-b", "main")
	writeFile(t, join(cwd, "ok.txt"), "ok\n")
	writeFile(t, join(cwd, "locked.txt"), "locked\n")
	if err := os.Chmod(join(cwd, "locked.txt"), 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(join(cwd, "locked.txt"), 0o644) })
	runner := h.runner(t, GitLimits{}, "")
	workspace, err := LocateGitWorkspace(runner, cwd, objectsIn(scratchDir(t, "dsh-git-store-")), bg)
	if err != nil {
		t.Fatal(err)
	}
	if tree, err := SnapshotTree(runner, workspace, bg); err != nil || !treeID.MatchString(tree) {
		t.Fatal(tree, err)
	}
}

func TestRefusesAnIndexThatCannotBeCopied(t *testing.T) {
	h := newRunnerHost(t)
	cwd := scratchDir(t, "dsh-git-bad-index-")
	git(t, cwd, "init", "-q", "-b", "main")
	if err := os.Mkdir(join(cwd, ".git", "index"), 0o755); err != nil {
		t.Fatal(err)
	}
	runner := h.runner(t, GitLimits{}, "")
	workspace, err := LocateGitWorkspace(runner, cwd, objectsIn(scratchDir(t, "dsh-git-store-")), bg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SnapshotTree(runner, workspace, bg); err == nil {
		t.Fatal("snapshot from a directory index succeeded")
	}
}

func TestReportsARepositoryGitCannotRead(t *testing.T) {
	h := newRunnerHost(t)
	cwd := scratchDir(t, "dsh-git-unsupported-")
	git(t, cwd, "init", "-q")
	config := join(cwd, ".git", "config")
	original, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, config, regexp.MustCompile(`repositoryformatversion = \d+`).ReplaceAllString(string(original), "repositoryformatversion = 99"))
	runner := h.runner(t, GitLimits{}, "")
	store := objectsIn(scratchDir(t, "dsh-git-store-"))
	if _, err := LocateGitWorkspace(runner, cwd, store, bg); err == nil || !strings.Contains(err.Error(), "git rev-parse failed") {
		t.Fatal(err)
	}
	writeFile(t, config, string(original))
	blocked := join(cwd, "store-file")
	writeFile(t, blocked, "not a directory")
	if _, err := LocateGitWorkspace(runner, cwd, objectsIn(blocked), bg); err == nil {
		t.Fatal("object store under a file succeeded")
	}
}

func TestTreeBlobAndBlobText(t *testing.T) {
	h := newRunnerHost(t)
	cwd := scratchDir(t, "dsh-git-blob-")
	git(t, cwd, "init", "-q", "-b", "main")
	if err := os.Mkdir(join(cwd, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, join(cwd, "dir", "inner.txt"), "inner\n")
	writeFile(t, join(cwd, "a[1].txt"), "bracket\n")
	writeFile(t, join(cwd, "a1.txt"), "plain\n")
	runner := h.runner(t, GitLimits{}, "")
	workspace, err := LocateGitWorkspace(runner, cwd, objectsIn(scratchDir(t, "dsh-git-store-")), bg)
	if err != nil || workspace == nil {
		t.Fatal(err)
	}
	tree, err := SnapshotTree(runner, workspace, bg)
	if err != nil {
		t.Fatal(err)
	}
	bracket, err := TreeBlobAt(runner, workspace, tree, "a[1].txt", bg)
	if err != nil || bracket == nil || *bracket != (TreeBlob{OID: strings.TrimSpace(git(t, cwd, "hash-object", "a[1].txt")), Size: 8}) {
		t.Fatal(bracket, err)
	}
	if text, err := BlobText(runner, workspace, bracket.OID, 64, bg); err != nil || text != "bracket\n" {
		t.Fatal(text, err)
	}
	for _, path := range []string{"dir", "missing.txt"} {
		if blob, err := TreeBlobAt(runner, workspace, tree, path, bg); err != nil || blob != nil {
			t.Fatal(path, blob, err)
		}
	}
	if blob, err := TreeBlobAt(runner, workspace, tree, "dir/inner.txt", bg); err != nil || blob == nil || blob.Size != 6 {
		t.Fatal(blob, err)
	}
}

type warnings struct {
	mu   sync.Mutex
	list []string
}

func (w *warnings) warn(message string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.list = append(w.list, message)
}

func (w *warnings) all() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string{}, w.list...)
}

func TestTurnRecorderStaysSilentWhenDisposedAndWarnsOtherwise(t *testing.T) {
	h := newRunnerHost(t)
	cwd := scratchDir(t, "dsh-recorder-")
	runner := h.runner(t, GitLimits{}, "")
	s, err := h.sessions.Create(h.root, "recorder", &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{Cwd: cwd}})
	if err != nil {
		t.Fatal(err)
	}
	seen := &warnings{}
	gate := make(chan *GitRunner, 1)
	tempRoot := scratchDir(t, "dsh-git-store-")
	env := RecorderEnvironment{
		Git: func() *GitRunner { r := <-gate; gate <- r; return r }, TempRoot: tempRoot,
		MaxFiles: 10, MaxFileBytes: 1024, DiffTimeoutMs: 100, Warn: seen.warn,
	}
	disposed := NewTurnRecorder(s, cwd, env)
	disposed.Start(1)
	time.Sleep(5 * time.Millisecond)
	done := make(chan struct{})
	go func() { disposed.Dispose(); close(done) }()
	gate <- runner
	<-done
	disposed.Start(2)
	<-disposed.Settled()
	if got := seen.all(); len(got) != 0 {
		t.Fatal(got)
	}
	if disposed.Summary(1) != nil {
		t.Fatal("summary after dispose")
	}

	missing := h.runner(t, GitLimits{}, "/nonexistent/git-binary")
	failingEnv := env
	failingEnv.Git = func() *GitRunner { return missing }
	failing := NewTurnRecorder(s, cwd, failingEnv)
	failing.Start(1)
	<-failing.Settled()
	got := seen.all()
	if len(got) != 1 || !strings.Contains(got[0], "workspace-changes:") {
		t.Fatal(got)
	}
	failing.Dispose()
}

func recorderDirs(t *testing.T, root string) []string {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "dsh-workspace-changes-") {
			out = append(out, entry.Name())
		}
	}
	return out
}

func TestTurnRecorderRemovesItsSnapshotObjectsOnDisposal(t *testing.T) {
	h := newRunnerHost(t)
	tempRoot := scratchDir(t, "dsh-git-store-")
	runner := h.runner(t, GitLimits{}, "")
	env := RecorderEnvironment{
		Git: func() *GitRunner { return runner }, TempRoot: tempRoot, MaxFiles: 10, MaxFileBytes: 1024, DiffTimeoutMs: 100,
		Warn: func(message string) { t.Error(message) },
	}
	plainSession, _ := h.sessions.Create(h.root, "plain", &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{Cwd: tempRoot}})
	plain := NewTurnRecorder(plainSession, tempRoot, env)
	plain.Start(1)
	<-plain.Settled()
	plain.Dispose()
	cwd := scratchDir(t, "dsh-recorder-repo-")
	git(t, cwd, "init", "-q", "-b", "main")
	repoSession, _ := h.sessions.Create(h.root, "repo", &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{Cwd: cwd}})
	repo := NewTurnRecorder(repoSession, cwd, env)
	repo.Start(1)
	<-repo.Settled()
	if dirs := recorderDirs(t, tempRoot); len(dirs) != 1 {
		t.Fatal(dirs)
	}
	repo.Dispose()
	if entries, _ := os.ReadDir(tempRoot); len(entries) != 0 {
		t.Fatal(entries)
	}
}

func TestTurnRecorderKeepsItsDirectoryOutOfSnapshotsInsideTheWorkTree(t *testing.T) {
	h := newRunnerHost(t)
	cwd := scratchDir(t, "dsh-recorder-tmp-in-tree-")
	git(t, cwd, "init", "-q", "-b", "main")
	writeFile(t, join(cwd, "tracked.txt"), "one\n")
	git(t, cwd, "add", "-A")
	git(t, cwd, "commit", "-q", "-m", "init")
	tempRoot := join(cwd, "tmp")
	if err := os.Mkdir(tempRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	runner := h.runner(t, GitLimits{}, "")
	s, _ := h.sessions.Create(h.root, "tmp-in-tree", &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{Cwd: cwd}})
	recorder := NewTurnRecorder(s, cwd, RecorderEnvironment{
		Git: func() *GitRunner { return runner }, TempRoot: tempRoot, MaxFiles: 10, MaxFileBytes: 1024, DiffTimeoutMs: 100,
		Warn: func(message string) { t.Error(message) },
	})
	defer recorder.Dispose()
	startTurn(t, s, 1)
	recorder.Start(1)
	<-recorder.Settled()
	writeFile(t, join(cwd, "tracked.txt"), "one\ntwo\n")
	event := toolCall(t, s, 1, "bash", map[string]any{"command": "x"}, false)
	recorder.Observe(1, event.Seq)
	if err := recorder.Stopping(bg, 1); err != nil {
		t.Fatal(err)
	}
	var announced *session.SessionEvent
	for _, e := range s.Events() {
		if e.Type == EventWorkspaceChanges {
			announced = &e
		}
	}
	if announced == nil {
		t.Fatal("no announcement")
	}
	summary := recorder.Summary(announced.Seq)
	if summary == nil || len(summary.Files) != 1 || summary.Files[0].Display != "tracked.txt" {
		t.Fatalf("%+v", summary)
	}
}
