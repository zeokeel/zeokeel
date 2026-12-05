// Port of DSH packages/deliverables/workspace-changes/tests/plugin.spec.ts:
// the plugin records each top-level turn's file changes from real git
// snapshots and whole-file captures, and serves their comparisons.

package workspacechanges

import (
	"context"
	"errors"
	"io"
	"os"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
)

// hookedRuntime is the local runtime with replaceable resolution and spawn
// (DSH `vi.spyOn(ctx.subprocess, ...)`).
type hookedRuntime struct {
	subprocess.Runtime
	mu      sync.Mutex
	resolve func(name string) (string, error)
	spawn   func(spec subprocess.SpawnSpec) (subprocess.Handle, bool, error)
	spawned [][]string
}

func (h *hookedRuntime) ResolveExecutable(ctx context.Context, command string, env map[string]string) (string, error) {
	h.mu.Lock()
	resolve := h.resolve
	h.mu.Unlock()
	if resolve != nil {
		return resolve(command)
	}
	return h.Runtime.ResolveExecutable(ctx, command, env)
}

func (h *hookedRuntime) Spawn(spec subprocess.SpawnSpec) (subprocess.Handle, error) {
	h.mu.Lock()
	h.spawned = append(h.spawned, spec.Argv)
	spawn := h.spawn
	h.mu.Unlock()
	if spawn != nil {
		if handle, handled, err := spawn(spec); handled {
			return handle, err
		}
	}
	return h.Runtime.Spawn(spec)
}

type runtimePlugin struct{ runtime *hookedRuntime }

func (runtimePlugin) Name() string { return "hooked-subprocess" }
func (p runtimePlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	local := subprocesslocal.NewLocalSubprocessRuntime(ctx)
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() { _ = local.DisposeManagedProcesses() })}
	}); err != nil {
		return err
	}
	p.runtime.Runtime = local
	_, err := ctx.Provide(subprocess.Key, subprocess.Runtime(p.runtime))
	return err
}

type booted struct {
	fixture
	runtime *hookedRuntime
}

func boot(t *testing.T, config map[string]any, prepare func(*hookedRuntime)) *booted {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mountT(t, root, session.Plugin{}, nil)
	runtime := &hookedRuntime{}
	if prepare != nil {
		prepare(runtime)
	}
	mountT(t, root, runtimePlugin{runtime}, nil)
	mountT(t, root, fslocal.Plugin{}, nil)
	if config == nil {
		config = map[string]any{}
	}
	fiber := mountT(t, root, &Plugin{}, config)
	sessions, _ := cordis.Get(root, session.Key)
	fs, _ := cordis.Get(root, dshfs.Key)
	svc, _ := cordis.Get(root, Key)
	return &booted{fixture: fixture{root: root, fiber: fiber, sessions: sessions, fs: fs, svc: svc}, runtime: runtime}
}

// logs returns this plugin's messages at one level that start with prefix.
func (b *booted) logs(level cordis.LogLevel, contains string) []string {
	var out []string
	for _, record := range b.root.Logger().Service().Records() {
		if record.Level == level && strings.Contains(record.Message, contains) {
			out = append(out, record.Message)
		}
	}
	return out
}

func looseObjects(t *testing.T, cwd string) int {
	t.Helper()
	count, _ := strconv.Atoi(strings.Fields(git(t, cwd, "count-objects"))[0])
	return count
}

func repositoryFixture(t *testing.T) string {
	t.Helper()
	requireGit(t)
	cwd := realpathT(t, scratchDir(t, "dsh-workspace-changes-repo-"))
	git(t, cwd, "init", "-q", "-b", "main")
	writeFile(t, join(cwd, "a.txt"), "l1\nl2\nl3\n")
	writeFile(t, join(cwd, "b.txt"), "x\n")
	writeFile(t, join(cwd, "same.txt"), "same\n")
	writeFile(t, join(cwd, ".gitignore"), ".env*\n")
	git(t, cwd, "add", "-A")
	git(t, cwd, "commit", "-q", "-m", "init")
	return cwd
}

func announcedSeq(t *testing.T, s *session.Session) session.SessionSeq {
	t.Helper()
	var seq session.SessionSeq = -1
	for _, event := range s.Events() {
		if event.Type == EventWorkspaceChanges {
			seq = event.Seq
		}
	}
	if seq < 0 {
		t.Fatal("no workspace/changes announcement")
	}
	return seq
}

func files(summary *WorkspaceChangesSummary) []string {
	out := []string{}
	for _, file := range summary.Files {
		out = append(out, file.Display)
	}
	return out
}

func expectEqual(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("\n got %#v\nwant %#v", got, want)
	}
}

var hexTree = regexp.MustCompile(`^[0-9a-f]+$`)

func TestRecordsTheTurnsOwnChangesAndExcludesPriorWork(t *testing.T) {
	cwd := repositoryFixture(t)
	writeFile(t, join(cwd, "b.txt"), "x user\n")
	writeFile(t, join(cwd, "u.txt"), "user untracked\n")
	b := boot(t, nil, nil)
	repositoryObjects := looseObjects(t, cwd)
	s := b.create(t, "repo", &session.SessionHeaderMeta{Cwd: cwd})
	startTurn(t, s, 1)
	b.settle(t, s)
	b.mutate(t, s, 1, "edit", nil, "a.txt", func() { writeFile(t, join(cwd, "a.txt"), "l1\nl2 model\nl3\nl4\n") }, false)
	if err := os.MkdirAll(join(cwd, "sub", "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, join(cwd, "sub", "dir", "c.txt"), "c\n")
	writeFile(t, join(cwd, "new.txt"), "n1\nn2\n")
	writeFile(t, join(cwd, "bin.dat"), "\x00\x01\x02\xff")
	toolCall(t, s, 1, "bash", map[string]any{"command": "printf > files"}, false)
	// An ignored file is captured before its first edit and read again at turn end; repeated edits count once.
	b.mutate(t, s, 1, "write", nil, ".env", func() { writeFile(t, join(cwd, ".env"), "A=1\n") }, false)
	b.mutate(t, s, 1, "edit", nil, ".env", func() { writeFile(t, join(cwd, ".env"), "A=1\nB=2\n") }, false)
	b.mutate(t, s, 1, "write", nil, join(tmpdir(), "scratch.txt"), nil, false)
	b.mutate(t, s, 1, "write", nil, "failed.txt", nil, true)
	// A created ignored file that is gone again by turn end is not a change.
	b.mutate(t, s, 1, "str_replace_editor", nil, ".env.gone", nil, false)
	b.mutate(t, s, 1, "edit", nil, "same.txt", nil, false)
	toolCall(t, s, 2, "write", map[string]any{"file_path": "other-turn"}, false)
	endTurn(t, s, 1, "")
	b.settle(t, s)

	var events []session.SessionEvent
	for _, event := range s.Events() {
		if event.Type == EventWorkspaceChanges {
			events = append(events, event)
		}
	}
	if len(events) != 1 {
		t.Fatalf("%d announcements", len(events))
	}
	if data, _ := session.DecodeData[WorkspaceChangesEventData](events[0]); data.Turn != 1 {
		t.Fatal(data)
	}
	recorded := b.changes(s)
	if len(recorded) != 1 {
		t.Fatalf("%d summaries", len(recorded))
	}
	summary := recorded[0]
	if summary.Turn != 1 || summary.Cwd != cwd || summary.Total != 5 || summary.Added != 7 || summary.Deleted != 1 {
		t.Fatalf("%+v", summary)
	}
	if summary.Snapshot == nil || !treeID.MatchString(summary.Snapshot.Before) || !treeID.MatchString(summary.Snapshot.After) {
		t.Fatalf("%+v", summary.Snapshot)
	}
	expectEqual(t, summary.Files, []WorkspaceChangedFile{
		{Path: ".env", Display: ".env", Added: 2},
		{Path: "a.txt", Display: "a.txt", Added: 2, Deleted: 1},
		{Path: "bin.dat", Display: "bin.dat", Binary: true},
		{Path: "new.txt", Display: "new.txt", Added: 2},
		{Path: "sub/dir/c.txt", Display: "sub/dir/c.txt", Added: 1},
	})
	status := strings.Split(strings.TrimRight(git(t, cwd, "status", "--porcelain"), "\n"), "\n")
	expectEqual(t, sorted(status), []string{" M a.txt", " M b.txt", "?? bin.dat", "?? new.txt", "?? sub/", "?? u.txt"})
	// Snapshot objects live in the recorder's temporary directory; the repository's own store is untouched.
	if got := looseObjects(t, cwd); got != repositoryObjects {
		t.Fatalf("loose objects %d != %d", got, repositoryObjects)
	}
	seq := events[0].Seq
	if b.svc.Summary(s.ID(), seq) != summary || b.svc.Summary(s.ID(), seq+1) != nil || b.svc.Summary("elsewhere", seq) != nil {
		t.Fatal("summary lookup")
	}
	b.root.Emit(session.EventSessionDisposed, s)
	if b.svc.Summary(s.ID(), seq) != nil {
		t.Fatal("summary after session disposal")
	}
}

func sorted(values []string) []string {
	out := append([]string{}, values...)
	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

func TestServesEachListedFilesComparison(t *testing.T) {
	cwd := repositoryFixture(t)
	writeFile(t, join(cwd, "long.txt"), strings.Repeat("0123456789", 10)+"\n")
	git(t, cwd, "add", "-A")
	git(t, cwd, "commit", "-q", "-m", "long")
	b := boot(t, map[string]any{"maxFileBytes": 64}, nil)
	s := b.create(t, "compare", &session.SessionHeaderMeta{Cwd: cwd})
	startTurn(t, s, 1)
	b.settle(t, s)
	writeFile(t, join(cwd, "a.txt"), "l1\nl2 model\nl3\n")
	writeFile(t, join(cwd, "new.txt"), "n1\n")
	if err := os.Remove(join(cwd, "b.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(join(cwd, "same.txt"), join(cwd, "moved.txt")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, join(cwd, "long.txt"), strings.Repeat("0123456789", 10)+"\nmore\n")
	writeFile(t, join(cwd, "bin.dat"), "\x00\x01\x02\xff")
	toolCall(t, s, 1, "bash", map[string]any{"command": "x"}, false)
	b.mutate(t, s, 1, "write", nil, ".env", func() { writeFile(t, join(cwd, ".env"), "A=1\nB=2\n") }, false)
	endTurn(t, s, 1, "")
	b.settle(t, s)
	seq := announcedSeq(t, s)
	recorded := b.changes(s)[0]
	expectEqual(t, files(recorded), []string{".env", "a.txt", "b.txt", "bin.dat", "long.txt", "moved.txt", "new.txt"})
	diff := func(index int) *WorkspaceFileDiff {
		t.Helper()
		result, err := b.svc.Diff(bg, s.ID(), seq, index)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	expectEqual(t, diff(0), &WorkspaceFileDiff{Kind: DiffText, Path: ".env", Display: ".env", After: true,
		Hunks: []WorkspaceDiffHunk{{OldStart: 1, OldLines: 0, NewStart: 1, NewLines: 2, Lines: []string{"+A=1", "+B=2"}}}})
	expectEqual(t, diff(1), &WorkspaceFileDiff{Kind: DiffText, Path: "a.txt", Display: "a.txt", Before: true, After: true,
		Hunks: []WorkspaceDiffHunk{{OldStart: 1, OldLines: 3, NewStart: 1, NewLines: 3, Lines: []string{" l1", "-l2", "+l2 model", " l3"}}}})
	if d := diff(2); d.Kind != DiffText || d.Path != "b.txt" || !d.Before || d.After || !reflect.DeepEqual(d.Hunks[0].Lines, []string{"-x"}) {
		t.Fatalf("%+v", d)
	}
	expectEqual(t, diff(3), &WorkspaceFileDiff{Kind: DiffBinary, Path: "bin.dat", Display: "bin.dat"})
	// A snapshot blob beyond the byte cap keeps its git counts but serves no lines.
	if file := recorded.Files[4]; file.Path != "long.txt" || file.Added != 1 || file.Deleted != 0 {
		t.Fatalf("%+v", file)
	}
	expectEqual(t, diff(4), &WorkspaceFileDiff{Kind: DiffOversized, Path: "long.txt", Display: "long.txt"})
	// A rename compares the old path's turn-start content with the new path's turn-end content.
	expectEqual(t, diff(5), &WorkspaceFileDiff{Kind: DiffText, Path: "moved.txt", Display: "moved.txt", Before: true, After: true, Hunks: []WorkspaceDiffHunk{}})
	if d := diff(6); d.Kind != DiffText || d.Path != "new.txt" || d.Before || !d.After || !reflect.DeepEqual(d.Hunks[0].Lines, []string{"+n1"}) {
		t.Fatalf("%+v", d)
	}
	if diff(7) != nil {
		t.Fatal("index 7")
	}
	if d, _ := b.svc.Diff(bg, s.ID(), seq+1, 0); d != nil {
		t.Fatal("seq+1")
	}
	if d, _ := b.svc.Diff(bg, "elsewhere", seq, 0); d != nil {
		t.Fatal("elsewhere")
	}
	// A caller's abort fails the read while the Session lives; disposal under a running read answers nil.
	aborted, abort := context.WithCancel(bg)
	abort()
	if _, err := b.svc.Diff(aborted, s.ID(), seq, 0); err == nil {
		t.Fatal("aborted capture read succeeded")
	}
	if _, err := b.svc.Diff(aborted, s.ID(), seq, 1); err == nil || !strings.Contains(err.Error(), "aborted") {
		t.Fatal(err)
	}
	type outcome struct {
		diff *WorkspaceFileDiff
		err  error
	}
	pending := make(chan outcome, 1)
	go func() {
		d, err := b.svc.Diff(bg, s.ID(), seq, 1)
		pending <- outcome{d, err}
	}()
	b.root.Emit(session.EventSessionDisposed, s)
	if got := <-pending; got.err != nil || got.diff != nil {
		t.Fatalf("%+v", got)
	}
	if diff(0) != nil {
		t.Fatal("diff after disposal")
	}
}

func TestRecordsNothingForAWorkingDirectoryThatNoLongerExists(t *testing.T) {
	cwd := join(scratchDir(t, "dsh-workspace-changes-gone-"), "gone")
	b := boot(t, nil, nil)
	s := b.create(t, "gone", &session.SessionHeaderMeta{Cwd: cwd})
	startTurn(t, s, 1)
	b.settle(t, s)
	b.mutate(t, s, 1, "write", nil, "w.txt", nil, false)
	endTurn(t, s, 1, "")
	b.settle(t, s)
	if got := b.changes(s); len(got) != 0 {
		t.Fatal(got)
	}
	if got := b.logs(cordis.LogWarn, "workspace-changes:"); len(got) != 1 {
		t.Fatal(got)
	}
}

func TestPlacesFilesAboveTheWorkingDirectoryAndOutsideTheRepository(t *testing.T) {
	root := repositoryFixture(t)
	cwd := join(root, "pkg")
	if err := os.Mkdir(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory")
	}
	outside, err := os.MkdirTemp(home, ".dsh-workspace-changes-test-")
	if err != nil {
		t.Skip("home directory not writable")
	}
	t.Cleanup(func() { _ = os.RemoveAll(outside) })
	b := boot(t, nil, nil)
	s := b.create(t, "nested", &session.SessionHeaderMeta{Cwd: cwd})
	startTurn(t, s, 1)
	b.settle(t, s)
	writeFile(t, join(root, "a.txt"), "changed\n")
	writeFile(t, join(cwd, "inner.txt"), "inner\n")
	b.mutate(t, s, 1, "str_replace_editor", nil, join(outside, "note.txt"), func() { writeFile(t, join(outside, "note.txt"), "one\ntwo\nthree\n") }, false)
	endTurn(t, s, 1, "blocked")
	b.settle(t, s)
	recorded := b.changes(s)[0]
	expectEqual(t, recorded.Files, []WorkspaceChangedFile{
		{Path: join(realpathT(t, root), "a.txt"), Display: "../a.txt", Added: 1, Deleted: 3},
		{Path: "inner.txt", Display: "inner.txt", Added: 1},
		{Path: join(realpathT(t, outside), "note.txt"), Display: "~/" + outside[len(home)+1:] + "/note.txt", Added: 3},
	})
	d, err := b.svc.Diff(bg, s.ID(), announcedSeq(t, s), 2)
	if err != nil || d.Kind != DiffText || d.Before || !d.After || !reflect.DeepEqual(d.Hunks[0].Lines, []string{"+one", "+two", "+three"}) {
		t.Fatalf("%+v %v", d, err)
	}
}

func (b *booted) stopping(t *testing.T, s *session.Session, turn int) {
	t.Helper()
	payload := coreagent.TurnStoppingPayload{Agent: execFor(s).Agent, Turn: turn}
	if _, failed := b.root.SerialAsyncContext(bg, coreagent.EventTurnStopping, payload); failed {
		t.Fatal("turn-stopping failed")
	}
}

func TestRecordsInsideTheTurnWhenTheAgentStops(t *testing.T) {
	cwd := repositoryFixture(t)
	b := boot(t, nil, nil)
	s := b.create(t, "stopping", &session.SessionHeaderMeta{Cwd: cwd})
	startTurn(t, s, 1)
	b.stopping(t, s, 1)
	if got := b.changes(s); len(got) != 0 {
		t.Fatal(got)
	}
	writeFile(t, join(cwd, "one.txt"), "1\n")
	toolCall(t, s, 1, "bash", map[string]any{"command": "x"}, false)
	b.stopping(t, s, 7)
	b.stopping(t, s, 1)
	inTurn := announcedSeq(t, s)
	if summary := b.svc.Summary(s.ID(), inTurn); summary == nil || summary.Turn != 1 || summary.Total != 1 {
		t.Fatalf("%+v", summary)
	}
	endTurn(t, s, 1, "")
	b.settle(t, s)
	if got := b.changes(s); len(got) != 1 {
		t.Fatal(len(got))
	}
	for _, event := range s.Events() {
		if event.Type == "turn/end" && event.Seq <= inTurn {
			t.Fatal("turn/end before the in-turn record")
		}
	}

	startTurn(t, s, 2)
	b.settle(t, s)
	writeFile(t, join(cwd, "two.txt"), "2\n")
	toolCall(t, s, 2, "bash", map[string]any{"command": "x"}, false)
	b.stopping(t, s, 2)
	if err := os.Remove(join(cwd, "two.txt")); err != nil {
		t.Fatal(err)
	}
	toolCall(t, s, 2, "bash", map[string]any{"command": "steered"}, false)
	endTurn(t, s, 2, "")
	b.settle(t, s)
	var second [][]string
	for _, summary := range b.changes(s) {
		if summary.Turn == 2 {
			var paths []string
			for _, file := range summary.Files {
				paths = append(paths, file.Path)
			}
			second = append(second, paths)
			if len(paths) == 0 && summary.Total != 0 {
				t.Fatal(summary.Total)
			}
		}
	}
	expectEqual(t, second, [][]string{{"two.txt"}, nil})

	startTurn(t, s, 3)
	b.settle(t, s)
	toolCall(t, s, 3, "read", map[string]any{"file_path": "a.txt"}, false)
	endTurn(t, s, 3, "")
	b.settle(t, s)
	for _, summary := range b.changes(s) {
		if summary.Turn == 3 {
			t.Fatal("turn 3 recorded")
		}
	}
}

func TestKeepsAnInterruptedTurnsRecord(t *testing.T) {
	cwd := repositoryFixture(t)
	b := boot(t, nil, nil)
	s := b.create(t, "interleaved", &session.SessionHeaderMeta{Cwd: cwd})
	startTurn(t, s, 1)
	b.settle(t, s)
	writeFile(t, join(cwd, "one.txt"), "1\n")
	toolCall(t, s, 1, "bash", map[string]any{"command": "x"}, false)
	endTurn(t, s, 1, "blocked")
	startTurn(t, s, 2)
	b.settle(t, s)
	writeFile(t, join(cwd, "two.txt"), "2\n")
	toolCall(t, s, 2, "bash", map[string]any{"command": "x"}, false)
	endTurn(t, s, 2, "")
	b.settle(t, s)
	var got []string
	for _, summary := range b.changes(s) {
		got = append(got, strconv.Itoa(summary.Turn)+":"+strings.Join(files(summary), ","))
	}
	expectEqual(t, got, []string{"1:one.txt", "2:two.txt"})
}

func TestCapsTheFileListWhileReportingTheCompleteCount(t *testing.T) {
	cwd := repositoryFixture(t)
	b := boot(t, map[string]any{"maxFiles": 2}, nil)
	s := b.create(t, "capped", &session.SessionHeaderMeta{Cwd: cwd})
	startTurn(t, s, 1)
	b.settle(t, s)
	for _, name := range []string{"c.txt", "d.txt", "e.txt"} {
		writeFile(t, join(cwd, name), name+"\n")
	}
	toolCall(t, s, 1, "bash", map[string]any{"command": "x"}, false)
	b.mutate(t, s, 1, "edit", nil, "a.txt", nil, false)
	endTurn(t, s, 1, "")
	b.settle(t, s)
	recorded := b.changes(s)[0]
	if recorded.Total != 3 {
		t.Fatal(recorded.Total)
	}
	expectEqual(t, files(recorded), []string{"c.txt", "d.txt"})
	if d, _ := b.svc.Diff(bg, s.ID(), announcedSeq(t, s), 2); d != nil {
		t.Fatal(d)
	}
}

func TestWarnsAndSkipsTheTurnWhenItsGitWorkFails(t *testing.T) {
	cwd := repositoryFixture(t)
	b := boot(t, nil, func(r *hookedRuntime) {
		r.resolve = func(string) (string, error) { return join(cwd, "missing-git"), nil }
	})
	s := b.create(t, "warn", &session.SessionHeaderMeta{Cwd: cwd})
	startTurn(t, s, 1)
	b.settle(t, s)
	writeFile(t, join(cwd, "x.txt"), "x\n")
	toolCall(t, s, 1, "bash", map[string]any{"command": "x"}, false)
	// A repository whose snapshot failed is not summarized from captures as if it had no repository.
	b.mutate(t, s, 1, "write", nil, "y.txt", func() { writeFile(t, join(cwd, "y.txt"), "y\n") }, false)
	endTurn(t, s, 1, "")
	b.settle(t, s)
	if got := b.changes(s); len(got) != 0 {
		t.Fatal(got)
	}
	own := b.logs(cordis.LogWarn, "workspace-changes:")
	if len(own) != 1 || !strings.Contains(own[0], "missing-git") {
		t.Fatal(own)
	}
}

func TestLeavesNestedRepositoriesOut(t *testing.T) {
	cwd := repositoryFixture(t)
	sub := join(cwd, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, sub, "init", "-q", "-b", "main")
	writeFile(t, join(sub, "inner.txt"), "inner\n")
	git(t, sub, "add", "-A")
	git(t, sub, "commit", "-q", "-m", "inner")
	git(t, cwd, "add", "sub")
	git(t, cwd, "commit", "-q", "-m", "gitlink")
	b := boot(t, nil, nil)
	s := b.create(t, "gitlink", &session.SessionHeaderMeta{Cwd: cwd})
	startTurn(t, s, 1)
	b.settle(t, s)
	b.mutate(t, s, 1, "edit", nil, "sub/inner.txt", func() { writeFile(t, join(sub, "inner.txt"), "inner\nedited\n") }, false)
	b.mutate(t, s, 1, "write", nil, "top.txt", func() { writeFile(t, join(cwd, "top.txt"), "top\n") }, false)
	b.mutate(t, s, 1, "write", nil, "same.txt", func() { writeFile(t, join(cwd, "same.txt"), "same\n") }, false)
	endTurn(t, s, 1, "")
	b.settle(t, s)
	var got [][]string
	for _, summary := range b.changes(s) {
		got = append(got, files(summary))
	}
	expectEqual(t, got, [][]string{{"top.txt"}})
}

func TestRejectsNonPositiveBoundsAtLoad(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mountT(t, root, session.Plugin{}, nil)
	mountT(t, root, subprocesslocal.Plugin{}, nil)
	mountT(t, root, fslocal.Plugin{}, nil)
	for config, message := range map[string]string{"maxFiles": "positive integer maxFiles", "diffTimeoutMs": "positive integer diffTimeoutMs"} {
		value := 0.0
		if config == "diffTimeoutMs" {
			value = 1.5
		}
		fiber, err := root.Plugin(&Plugin{}, map[string]any{config: value})
		if err == nil && fiber.State() != cordis.Active {
			err = fiber.Error()
		}
		if err == nil || !strings.Contains(err.Error(), message) {
			t.Fatalf("%s: %v", config, err)
		}
	}
}

func TestSummarizesFileToolEditsOutsideAnyRepository(t *testing.T) {
	cwd := realpathT(t, scratchDir(t, "dsh-workspace-changes-plain-"))
	writeFile(t, join(cwd, "existing.txt"), "before\n")
	writeFile(t, join(cwd, "shell.txt"), "shell\n")
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory")
	}
	outside, err := os.MkdirTemp(home, ".dsh-workspace-changes-plain-")
	if err != nil {
		t.Skip("home directory not writable")
	}
	t.Cleanup(func() { _ = os.RemoveAll(outside) })
	b := boot(t, nil, nil)
	s := b.create(t, "plain", &session.SessionHeaderMeta{Cwd: cwd})
	startTurn(t, s, 1)
	b.settle(t, s)
	b.mutate(t, s, 1, "write", nil, "existing.txt", func() { writeFile(t, join(cwd, "existing.txt"), "after\nmore\n") }, false)
	b.mutate(t, s, 1, "edit", nil, "existing.txt", func() { writeFile(t, join(cwd, "existing.txt"), "after\nmore\nagain\n") }, false)
	// Shell edits and scratch files under a temporary root stay out; a file elsewhere outside the workspace counts.
	writeFile(t, join(cwd, "shell.txt"), "shell\nedited\n")
	toolCall(t, s, 1, "bash", map[string]any{"command": "x"}, false)
	b.mutate(t, s, 1, "write", nil, join(tmpdir(), "scratch.txt"), nil, false)
	b.mutate(t, s, 1, "str_replace_editor", nil, join(outside, "note.txt"), func() { writeFile(t, join(outside, "note.txt"), "one\ntwo\n") }, false)
	// A file the shell edits after a file tool touched it is compared by its final content.
	b.mutate(t, s, 1, "write", nil, "mixed.txt", func() { writeFile(t, join(cwd, "mixed.txt"), "tool\n") }, false)
	writeFile(t, join(cwd, "mixed.txt"), "tool\nshell\n")
	toolCall(t, s, 1, "bash", map[string]any{"command": "x"}, false)
	endTurn(t, s, 1, "")
	b.settle(t, s)
	expectEqual(t, b.changes(s), []*WorkspaceChangesSummary{{
		Turn: 1, Cwd: cwd, Total: 3, Added: 7, Deleted: 1,
		Files: []WorkspaceChangedFile{
			{Path: "existing.txt", Display: "existing.txt", Added: 3, Deleted: 1},
			{Path: "mixed.txt", Display: "mixed.txt", Added: 2},
			{Path: join(realpathT(t, outside), "note.txt"), Display: "~/" + outside[len(home)+1:] + "/note.txt", Added: 2},
		},
	}})
	d, err := b.svc.Diff(bg, s.ID(), announcedSeq(t, s), 0)
	if err != nil {
		t.Fatal(err)
	}
	expectEqual(t, d, &WorkspaceFileDiff{Kind: DiffText, Path: "existing.txt", Display: "existing.txt", Before: true, After: true,
		Hunks: []WorkspaceDiffHunk{{OldStart: 1, OldLines: 1, NewStart: 1, NewLines: 3, Lines: []string{"-before", "+after", "+more", "+again"}}}})
	if got := b.logs(cordis.LogWarn, "workspace-changes:"); len(got) != 0 {
		t.Fatal(got)
	}
	if _, err := os.Stat(join(cwd, ".git")); err == nil {
		t.Fatal(".git created")
	}
}

func TestListsOversizedAndBinaryCapturedFilesWithoutCounts(t *testing.T) {
	cwd := realpathT(t, scratchDir(t, "dsh-workspace-changes-bounds-"))
	// The recorder places its temporary directory under the platform temp root; point that root at a scratch directory.
	tempRoot := scratchDir(t, "dsh-workspace-changes-temp-")
	t.Setenv("TMPDIR", tempRoot)
	t.Setenv("TMP", tempRoot)
	t.Setenv("TEMP", tempRoot)
	writeFile(t, join(cwd, "grows.txt"), "small\n")
	writeFile(t, join(cwd, "huge.txt"), strings.Repeat("a", 20))
	writeFile(t, join(cwd, "mixed.dat"), "A\x00B")
	if err := os.Mkdir(join(cwd, "already-dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	b := boot(t, map[string]any{"maxFileBytes": 16}, nil)
	s := b.create(t, "bounds", &session.SessionHeaderMeta{Cwd: cwd})
	startTurn(t, s, 1)
	b.settle(t, s)
	b.mutate(t, s, 1, "write", nil, "grows.txt", func() { writeFile(t, join(cwd, "grows.txt"), strings.Repeat("x", 17)) }, false)
	// Both sides beyond the cap are never known to match, so the file is listed rather than dropped.
	b.mutate(t, s, 1, "write", nil, "huge.txt", func() { writeFile(t, join(cwd, "huge.txt"), strings.Repeat("b", 20)) }, false)
	// An oversized side outranks a binary one in the card and the tab alike.
	b.mutate(t, s, 1, "write", nil, "mixed.dat", func() { writeFile(t, join(cwd, "mixed.dat"), strings.Repeat("x", 17)) }, false)
	b.mutate(t, s, 1, "write", nil, "shrinks.txt", func() { writeFile(t, join(cwd, "shrinks.txt"), "x") }, false)
	b.mutate(t, s, 1, "write", nil, "bin.dat", func() { writeFile(t, join(cwd, "bin.dat"), "A\x00B") }, false)
	// A directory at the path, before or after the call, is neither absent nor a file, so the path is not tracked.
	b.mutate(t, s, 1, "write", nil, "dir", func() {
		if err := os.Mkdir(join(cwd, "dir"), 0o755); err != nil {
			t.Fatal(err)
		}
	}, false)
	b.mutate(t, s, 1, "write", nil, "already-dir", nil, false)
	endTurn(t, s, 1, "")
	b.settle(t, s)
	recorded := b.changes(s)[0]
	expectEqual(t, recorded.Files, []WorkspaceChangedFile{
		{Path: "bin.dat", Display: "bin.dat", Binary: true},
		{Path: "grows.txt", Display: "grows.txt", Oversized: true},
		{Path: "huge.txt", Display: "huge.txt", Oversized: true},
		{Path: "mixed.dat", Display: "mixed.dat", Oversized: true},
		{Path: "shrinks.txt", Display: "shrinks.txt", Added: 1},
	})
	seq := announcedSeq(t, s)
	d, _ := b.svc.Diff(bg, s.ID(), seq, 0)
	expectEqual(t, d, &WorkspaceFileDiff{Kind: DiffBinary, Path: "bin.dat", Display: "bin.dat"})
	for _, index := range []int{1, 2, 3} {
		if d, _ := b.svc.Diff(bg, s.ID(), seq, index); d.Kind != DiffOversized || d.Path != recorded.Files[index].Path {
			t.Fatalf("%d: %+v", index, d)
		}
	}
	if d, _ := b.svc.Diff(bg, s.ID(), seq, 4); d.Kind != DiffText || d.Before || !d.After || !reflect.DeepEqual(d.Hunks[0].Lines, []string{"+x"}) {
		t.Fatalf("%+v", d)
	}
	// Every copy lives under the Session's temporary directory and goes with it.
	dirs := recorderDirs(t, tempRoot)
	if len(dirs) != 1 {
		t.Fatal(dirs)
	}
	if entries, _ := os.ReadDir(join(tempRoot, dirs[0], "captures")); len(entries) == 0 {
		t.Fatal("no captures")
	}
	b.root.Emit(session.EventSessionDisposed, s)
	deadline := time.Now().Add(5 * time.Second)
	for len(recorderDirs(t, tempRoot)) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("temporary directory not removed")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestDropsADisposedSessionsRecorderAndStartsAfresh(t *testing.T) {
	cwd := repositoryFixture(t)
	b := boot(t, nil, nil)
	s := b.create(t, "disposed", &session.SessionHeaderMeta{Cwd: cwd})
	startTurn(t, s, 1)
	b.settle(t, s)
	b.root.Emit(session.EventSessionDisposed, s)
	writeFile(t, join(cwd, "one.txt"), "1\n")
	toolCall(t, s, 1, "bash", map[string]any{"command": "x"}, false)
	endTurn(t, s, 1, "")
	b.settle(t, s)
	if got := b.changes(s); len(got) != 0 {
		t.Fatal(got)
	}
	startTurn(t, s, 2)
	b.settle(t, s)
	writeFile(t, join(cwd, "two.txt"), "2\n")
	toolCall(t, s, 2, "bash", map[string]any{"command": "x"}, false)
	endTurn(t, s, 2, "")
	b.settle(t, s)
	var got [][]string
	for _, summary := range b.changes(s) {
		got = append(got, files(summary))
	}
	expectEqual(t, got, [][]string{{"two.txt"}})

	startTurn(t, s, 3)
	b.settle(t, s)
	if err := b.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	writeFile(t, join(cwd, "three.txt"), "3\n")
	toolCall(t, s, 3, "bash", map[string]any{"command": "x"}, false)
	endTurn(t, s, 3, "")
	b.settle(t, s)
	for _, event := range s.Events() {
		if event.Type == EventWorkspaceChanges {
			if data, _ := session.DecodeData[WorkspaceChangesEventData](event); data.Turn == 3 {
				t.Fatal("turn 3 recorded after plugin disposal")
			}
		}
	}
}

func TestIgnoresSubagentSessionsAndSessionsWithoutADirectory(t *testing.T) {
	cwd := repositoryFixture(t)
	b := boot(t, nil, nil)
	depth := 1
	for _, s := range []*session.Session{
		b.create(t, "child", &session.SessionHeaderMeta{Cwd: cwd, DelegationDepth: &depth}),
		b.create(t, "origin", &session.SessionHeaderMeta{Cwd: cwd, Origin: session.OriginSubagent}),
		b.create(t, "nowhere", nil),
	} {
		startTurn(t, s, 1)
		b.settle(t, s)
		b.mutate(t, s, 1, "write", nil, join(cwd, "w.txt"), func() { writeFile(t, join(cwd, "w.txt"), "w\n") }, false)
		endTurn(t, s, 1, "")
		b.settle(t, s)
		if got := b.changes(s); len(got) != 0 {
			t.Fatal(got)
		}
		if err := os.Remove(join(cwd, "w.txt")); err != nil {
			t.Fatal(err)
		}
	}
	b.root.WaterfallAsync(bg, "tools/pre-execute", []cordis.Value{nil}, func(context.Context, []cordis.Value) cordis.Value { return nil })
}

func TestSummarizesFileToolEditsOnlyWithoutGit(t *testing.T) {
	cwd := repositoryFixture(t)
	b := boot(t, nil, func(r *hookedRuntime) {
		r.resolve = func(string) (string, error) { return "", errors.New("git: not found") }
	})
	s := b.create(t, "nogit", &session.SessionHeaderMeta{Cwd: cwd})
	for _, turn := range []int{1, 2} {
		startTurn(t, s, turn)
		b.settle(t, s)
		writeFile(t, join(cwd, strconv.Itoa(turn)+".txt"), "x\n")
		toolCall(t, s, turn, "bash", map[string]any{"command": "x"}, false)
		if turn == 2 {
			b.mutate(t, s, turn, "write", nil, "w.txt", func() { writeFile(t, join(cwd, "w.txt"), "w\n") }, false)
		}
		endTurn(t, s, turn, "")
		b.settle(t, s)
	}
	expectEqual(t, b.changes(s), []*WorkspaceChangesSummary{{Turn: 2, Cwd: cwd, Total: 1, Added: 1, Files: []WorkspaceChangedFile{{Path: "w.txt", Display: "w.txt", Added: 1}}}})
	d, err := b.svc.Diff(bg, s.ID(), announcedSeq(t, s), 0)
	if err != nil || d.Kind != DiffText || d.Before || !d.After || !reflect.DeepEqual(d.Hunks[0].Lines, []string{"+w"}) {
		t.Fatalf("%+v %v", d, err)
	}
	info := b.logs(cordis.LogInfo, "workspace-changes:")
	if len(info) != 1 || !strings.Contains(info[0], "git is unavailable") {
		t.Fatal(info)
	}
}

// fakeHandle is a probe handle whose outcome the test decides.
type fakeHandle struct {
	outcome subprocess.Outcome
	err     error
	settled chan struct{}
}

func (h *fakeHandle) Stdin() io.WriteCloser                     { return nil }
func (h *fakeHandle) Stdout() io.ReadCloser                     { return nil }
func (h *fakeHandle) Stderr() io.ReadCloser                     { return nil }
func (h *fakeHandle) Control() io.ReadWriteCloser               { return nil }
func (h *fakeHandle) Collected() subprocess.CollectedOutputs    { return subprocess.CollectedOutputs{} }
func (h *fakeHandle) Done() (subprocess.Outcome, error)         { return h.outcome, h.err }
func (h *fakeHandle) Settled() <-chan struct{}                  { return h.settled }
func (h *fakeHandle) Terminate()                                {}
func (h *fakeHandle) WaitForExit(context.Context) (bool, error) { return true, nil }

func TestTreatsTheMacOSDeveloperToolsStubAsAbsent(t *testing.T) {
	previous := platform
	platform = "darwin"
	t.Cleanup(func() { platform = previous })
	code := func(value int) *int { return &value }
	for _, probe := range []struct {
		outcome    subprocess.Outcome
		err        error
		available  bool
		executable string
	}{
		{err: errors.New("spawn failed")},
		{outcome: subprocess.Outcome{ExitCode: code(1)}},
		{outcome: subprocess.Outcome{ExitCode: code(0)}, available: true},
		{outcome: subprocess.Outcome{ExitCode: code(1)}, available: true, executable: "/opt/homebrew/bin/git"},
	} {
		cwd := scratchDir(t, "dsh-workspace-changes-stub-")
		executable := probe.executable
		if executable == "" {
			executable = "/usr/bin/git"
		}
		b := boot(t, nil, func(r *hookedRuntime) {
			r.resolve = func(string) (string, error) { return executable, nil }
			r.spawn = func(spec subprocess.SpawnSpec) (subprocess.Handle, bool, error) {
				if spec.Argv[0] == "/usr/bin/xcode-select" {
					settled := make(chan struct{})
					close(settled)
					return &fakeHandle{outcome: probe.outcome, err: probe.err, settled: settled}, true, nil
				}
				// The resolved path is fictional here; fail any other spawn.
				return nil, true, errors.New("spawn " + spec.Argv[0] + " ENOENT")
			}
		})
		s := b.create(t, "stub", &session.SessionHeaderMeta{Cwd: cwd})
		startTurn(t, s, 1)
		b.settle(t, s)
		probed := false
		b.runtime.mu.Lock()
		for _, argv := range b.runtime.spawned {
			if argv[0] == "/usr/bin/xcode-select" {
				probed = true
			}
		}
		b.runtime.mu.Unlock()
		if probed != (probe.executable == "") {
			t.Fatalf("%+v: probed %v", probe, probed)
		}
		info := b.logs(cordis.LogInfo, "git is unavailable")
		if (len(info) == 0) != probe.available {
			t.Fatalf("%+v: info %v", probe, info)
		}
		if err := b.root.DisposeAll(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDelegatesFilesystemIntentsWithoutARecordedToolActor(t *testing.T) {
	b := boot(t, nil, nil)
	target, err := b.fs.Resolve(bg, "witness.txt", dshfs.ResolveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dshfs.WriteIntent(bg, b.root, target, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := dshfs.EditIntent(bg, b.root, target, map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if _, err := dshfs.OnWriteIntent(b.root, func(context.Context, dshfs.FsTarget, any, func() (*dshfs.FsWriteIntent, error)) (*dshfs.FsWriteIntent, error) {
		return nil, errors.New("policy denied")
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := dshfs.WriteIntent(bg, b.root, target, nil); err == nil || err.Error() != "policy denied" {
		t.Fatal(err)
	}
}
