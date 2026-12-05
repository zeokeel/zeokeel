// Port of DSH packages/fs/tool-fs/tests/integration.spec.ts: end-to-end tool
// execution against the REAL local backend. The guarded deployment verifies
// observed-state and guarded mutation through dsh-fs-observation-policy; the
// bare deployment proves unconditional tools have no policy dependency.
// Assertions read files back byte for byte rather than trusting tool messages.

package toolfs

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// statCountingFs counts Stat calls on the real provider (DSH `vi.spyOn(ctx.fs, 'stat')`).
type statCountingFs struct {
	dshfs.FileSystem
	directory string
	mu        sync.Mutex
	stats     int
}

func (f *statCountingFs) Stat(c context.Context, target dshfs.FsTarget) (*dshfs.FsInfo, error) {
	// DSH's integration fixture provides the working directory without any
	// filesystem I/O (`provideWorkingDirectoryFixture`); this port uses the real
	// service, whose per-call directory validation stats the Session directory.
	// Only the tool's own file stats are counted, which is what the spec asserts.
	if target.DisplayPath != f.directory {
		f.mu.Lock()
		f.stats++
		f.mu.Unlock()
	}
	return f.FileSystem.Stat(c, target)
}

func (f *statCountingFs) reset() { f.mu.Lock(); f.stats = 0; f.mu.Unlock() }

func (f *statCountingFs) count() int { f.mu.Lock(); defer f.mu.Unlock(); return f.stats }

type countingProvider struct {
	fs  *statCountingFs
	cwd string
}

func (countingProvider) Name() string { return "test-counting-fs" }

func (p countingProvider) Activate(ctx cordis.Context, _ cordis.Value) error {
	config, err := schemastery.Parse[fslocal.Config](fslocal.ConfigSchema, map[string]any{"cwd": p.cwd})
	if err != nil {
		return err
	}
	inner, err := fslocal.NewLocalFileSystem(ctx, config)
	if err != nil {
		return err
	}
	p.fs.FileSystem = inner
	_, err = ctx.Provide(dshfs.Key, dshfs.FileSystem(p.fs))
	return err
}

// diskEnv is one real-backend composition.
type diskEnv struct {
	*env
	t            *testing.T
	configRoot   string
	sessionRoot  string
	fs           *statCountingFs
	gate         bool
	lastCallIcon struct{}
}

// setupDisk builds the real local filesystem over configRoot while the Session
// workspace is sessionRoot (DSH: `LocalFileSystem { cwd: dir }` plus the
// working-directory fixture). gate mounts dsh-fs-observation-policy.
func setupDisk(t *testing.T, gate bool) *diskEnv {
	t.Helper()
	configRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sessionRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	fs := &statCountingFs{directory: sessionRoot}
	e := base(t, nil)
	mount(t, e.root, countingProvider{fs: fs, cwd: configRoot}, nil)
	mount(t, e.root, &workingdirectory.Plugin{}, map[string]any{"defaultDirectory": sessionRoot})
	if gate {
		e.policy()
	}
	e.toolfs(map[string]any{})
	return &diskEnv{env: e, t: t, configRoot: configRoot, sessionRoot: sessionRoot, fs: fs, gate: gate}
}

func (d *diskEnv) write(name, content string) string {
	d.t.Helper()
	path := filepath.Join(d.sessionRoot, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		d.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		d.t.Fatal(err)
	}
	return path
}

func (d *diskEnv) read(name string) string {
	d.t.Helper()
	data, err := os.ReadFile(filepath.Join(d.sessionRoot, name))
	if err != nil {
		d.t.Fatal(err)
	}
	return string(data)
}

func (d *diskEnv) path(name string) string { return filepath.Join(d.sessionRoot, name) }

func (d *diskEnv) owner() *agenttest.Stub { return d.agent(d.sessionRoot) }

func notObservedDiagnostic(path string) string {
	return `Error: cannot modify "` + path + `": file has not been read — read the file, then retry`
}

func TestIntegrationWriteGuardsOnDisk(t *testing.T) {
	d := setupDisk(t, true)
	agent := d.owner()
	// A create writes exactly the requested bytes.
	if result := d.call(agent, "write", map[string]any{"file_path": "new.txt", "content": "line one\nline two\n"}); result.IsError {
		t.Fatal(text(result))
	}
	if got := d.read("new.txt"); got != "line one\nline two\n" {
		t.Fatalf("%q", got)
	}
	// An unread existing file cannot be overwritten.
	d.write("a.txt", "original")
	result := d.call(agent, "write", map[string]any{"file_path": "a.txt", "content": "clobber"})
	if code(result) != "FS_NOT_OBSERVED" || text(result) != notObservedDiagnostic(d.path("a.txt")) {
		t.Fatalf("%s %q", code(result), text(result))
	}
	if got := d.read("a.txt"); got != "original" {
		t.Fatalf("%q", got)
	}
	// Reading it authorizes the overwrite.
	if result := d.call(agent, "read", map[string]any{"file_path": "a.txt"}); result.IsError {
		t.Fatal(text(result))
	}
	if result := d.call(agent, "write", map[string]any{"file_path": "a.txt", "content": "replaced"}); result.IsError {
		t.Fatal(text(result))
	}
	if got := d.read("a.txt"); got != "replaced" {
		t.Fatalf("%q", got)
	}
	// An out-of-band change makes the next overwrite stale, and the text names the remedy.
	if err := os.WriteFile(d.path("a.txt"), []byte("changed-externally"), 0o644); err != nil {
		t.Fatal(err)
	}
	stale := d.call(agent, "write", map[string]any{"file_path": "a.txt", "content": "replaced"})
	if code(stale) != "FS_STALE_VERSION" || !strings.Contains(text(stale), "file changed since it was read") || !strings.Contains(text(stale), "re-read the file, then retry") {
		t.Fatalf("%s %q", code(stale), text(stale))
	}
	// Following the remedy unblocks the retry.
	if result := d.call(agent, "read", map[string]any{"file_path": "a.txt"}); result.IsError {
		t.Fatal(text(result))
	}
	if retried := d.call(agent, "write", map[string]any{"file_path": "a.txt", "content": "replaced"}); retried.IsError {
		t.Fatal(text(retried))
	}
	if got := d.read("a.txt"); got != "replaced" {
		t.Fatalf("%q", got)
	}
}

func TestIntegrationReadOnDisk(t *testing.T) {
	d := setupDisk(t, true)
	agent := d.owner()
	d.write("a.txt", "alpha\nbeta")
	result := d.call(agent, "read", map[string]any{"file_path": "a.txt"})
	for _, want := range []string{"1: alpha", "2: beta", "(End of file - total 2 lines)"} {
		if !strings.Contains(text(result), want) {
			t.Fatalf("%q missing %q", text(result), want)
		}
	}
	// Binary content is a typed refusal, not a lossy decode.
	d.write("bin", "\x00\x01\x02")
	if got := code(d.call(agent, "read", map[string]any{"file_path": "bin"})); got != "FS_NOT_TEXT" {
		t.Fatalf("%q", got)
	}
	// offset/limit paginate with a continuation footer.
	d.write("lines.txt", "one\ntwo\nthree\nfour")
	paged := d.call(agent, "read", map[string]any{"file_path": "lines.txt", "offset": 2, "limit": 2})
	for _, want := range []string{"2: two", "3: three", "(Showing lines 2-3 of 4. Use offset=4 to continue.)"} {
		if !strings.Contains(text(paged), want) {
			t.Fatalf("%q missing %q", text(paged), want)
		}
	}
}

func TestIntegrationEditGuardsOnDisk(t *testing.T) {
	d := setupDisk(t, true)
	agent := d.owner()
	d.write("a.txt", "hello world")
	if result := d.call(agent, "edit", map[string]any{"file_path": "a.txt", "old_string": "world", "new_string": "there"}); code(result) != "FS_NOT_OBSERVED" {
		t.Fatalf("%s %q", code(result), text(result))
	}
	if got := d.read("a.txt"); got != "hello world" {
		t.Fatalf("%q", got)
	}
	if result := d.call(agent, "read", map[string]any{"file_path": "a.txt"}); result.IsError {
		t.Fatal(text(result))
	}
	if result := d.call(agent, "edit", map[string]any{"file_path": "a.txt", "old_string": "world", "new_string": "there"}); result.IsError {
		t.Fatal(text(result))
	}
	if got := d.read("a.txt"); got != "hello there" {
		t.Fatalf("%q", got)
	}

	// A WINDOWED read authorizes an edit outside the window (freshness, not full view).
	var lines []string
	for i := 1; i <= 20; i++ {
		lines = append(lines, "line "+strconv.Itoa(i))
	}
	d.write("window.txt", strings.Join(lines, "\n"))
	windowed := d.call(agent, "read", map[string]any{"file_path": "window.txt", "offset": 1, "limit": 1})
	if windowed.IsError || !strings.Contains(text(windowed), "(Showing lines 1-1 of 20") {
		t.Fatalf("%q", text(windowed))
	}
	if result := d.call(agent, "edit", map[string]any{"file_path": "window.txt", "old_string": "line 12", "new_string": "LINE 12"}); result.IsError {
		t.Fatal(text(result))
	}
	if got := d.read("window.txt"); !strings.Contains(got, "LINE 12") {
		t.Fatalf("%q", got)
	}

	// A stale windowed read fails before matching, and re-reading unblocks it.
	d.write("stale.txt", "hello world")
	d.call(agent, "read", map[string]any{"file_path": "stale.txt", "offset": 1, "limit": 1})
	if err := os.WriteFile(d.path("stale.txt"), []byte("goodbye"), 0o644); err != nil {
		t.Fatal(err)
	}
	stale := d.call(agent, "edit", map[string]any{"file_path": "stale.txt", "old_string": "world", "new_string": "there"})
	if code(stale) != "FS_STALE_VERSION" || !strings.Contains(text(stale), "re-read the file, then retry") {
		t.Fatalf("%s %q", code(stale), text(stale))
	}
	d.call(agent, "read", map[string]any{"file_path": "stale.txt"})
	if result := d.call(agent, "edit", map[string]any{"file_path": "stale.txt", "old_string": "goodbye", "new_string": "there"}); result.IsError {
		t.Fatal(text(result))
	}

	// Ambiguity is refused without replace_all, and allowed with it.
	d.write("multi.txt", "a a a")
	d.call(agent, "read", map[string]any{"file_path": "multi.txt"})
	if got := code(d.call(agent, "edit", map[string]any{"file_path": "multi.txt", "old_string": "a", "new_string": "b"})); got != "FS_AMBIGUOUS_EDIT" {
		t.Fatalf("%q", got)
	}
	if got := d.read("multi.txt"); got != "a a a" {
		t.Fatalf("%q", got)
	}
	if result := d.call(agent, "edit", map[string]any{"file_path": "multi.txt", "old_string": "a", "new_string": "b", "replace_all": true}); result.IsError {
		t.Fatal(text(result))
	}
	if got := d.read("multi.txt"); got != "b b b" {
		t.Fatalf("%q", got)
	}

	// A write→edit cycle needs no intervening read.
	if result := d.call(agent, "write", map[string]any{"file_path": "cycle.txt", "content": "one two"}); result.IsError {
		t.Fatal(text(result))
	}
	if result := d.call(agent, "edit", map[string]any{"file_path": "cycle.txt", "old_string": "two", "new_string": "three"}); result.IsError {
		t.Fatal(text(result))
	}
	if got := d.read("cycle.txt"); got != "one three" {
		t.Fatalf("%q", got)
	}
}

func TestIntegrationGateRecordsOnlyThroughEvents(t *testing.T) {
	d := setupDisk(t, true)
	agent := d.owner()
	d.write("a.txt", "hello world")
	// Reach around the tool: a direct provider read records no observation.
	fs, ok := cordis.Get(d.root, dshfs.Key)
	if !ok || fs == nil {
		t.Fatal("fs missing")
	}
	target, err := fs.Resolve(context.Background(), "a.txt", dshfs.ResolveOptions{Cwd: d.sessionRoot})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fs.ReadText(context.Background(), target); err != nil {
		t.Fatal(err)
	}
	if got := code(d.call(agent, "edit", map[string]any{"file_path": "a.txt", "old_string": "world", "new_string": "there"})); got != "FS_NOT_OBSERVED" {
		t.Fatalf("%q", got)
	}
}

func TestIntegrationDeletedObservedTarget(t *testing.T) {
	d := setupDisk(t, true)
	agent := d.owner()
	d.write("a.txt", "original")
	d.call(agent, "read", map[string]any{"file_path": "a.txt"})
	if err := os.Remove(d.path("a.txt")); err != nil {
		t.Fatal(err)
	}
	// The old positive observation still protects the first mutation.
	if got := code(d.call(agent, "edit", map[string]any{"file_path": "a.txt", "old_string": "original", "new_string": "x"})); got != "FS_STALE_VERSION" {
		t.Fatalf("edit %q", got)
	}
	if got := code(d.call(agent, "write", map[string]any{"file_path": "a.txt", "content": "premature"})); got != "FS_STALE_VERSION" {
		t.Fatalf("write %q", got)
	}
	// A read-not-found is an authoritative negative observation.
	if got := code(d.call(agent, "read", map[string]any{"file_path": "a.txt"})); got != "FS_NOT_FOUND" {
		t.Fatalf("reread %q", got)
	}
	// Absence never authorizes edit (nothing to edit).
	if got := code(d.call(agent, "edit", map[string]any{"file_path": "a.txt", "old_string": "original", "new_string": "x"})); got != "FS_NOT_FOUND" {
		t.Fatalf("retried edit %q", got)
	}
	// The retried write creates the file.
	if result := d.call(agent, "write", map[string]any{"file_path": "a.txt", "content": "fresh"}); result.IsError {
		t.Fatal(text(result))
	}
	if got := d.read("a.txt"); got != "fresh" {
		t.Fatalf("%q", got)
	}
}

func TestIntegrationStatBudget(t *testing.T) {
	d := setupDisk(t, true)
	agent := d.owner()
	d.write("a.txt", "hello world")
	d.fs.reset()
	if result := d.call(agent, "read", map[string]any{"file_path": "a.txt"}); result.IsError {
		t.Fatal(text(result))
	}
	if got := d.fs.count(); got != 1 {
		t.Fatalf("read stats %d times, want 1", got)
	}
	d.fs.reset()
	if result := d.call(agent, "edit", map[string]any{"file_path": "a.txt", "old_string": "world", "new_string": "there"}); result.IsError {
		t.Fatal(text(result))
	}
	if got := d.fs.count(); got != 0 {
		t.Fatalf("guarded edit stats %d times, want 0", got)
	}
	d.fs.reset()
	if result := d.call(agent, "write", map[string]any{"file_path": "a.txt", "content": "fresh"}); result.IsError {
		t.Fatal(text(result))
	}
	if got := d.fs.count(); got != 0 {
		t.Fatalf("guarded write stats %d times, want 0", got)
	}
	// A missing read still stats once; the recovery create stats zero.
	d.fs.reset()
	if got := code(d.call(agent, "read", map[string]any{"file_path": "missing.txt"})); got != "FS_NOT_FOUND" {
		t.Fatalf("%q", got)
	}
	if got := d.fs.count(); got != 1 {
		t.Fatalf("missing read stats %d times, want 1", got)
	}
	d.fs.reset()
	if result := d.call(agent, "write", map[string]any{"file_path": "missing.txt", "content": "fresh"}); result.IsError {
		t.Fatal(text(result))
	}
	if got := d.fs.count(); got != 0 {
		t.Fatalf("recovery write stats %d times, want 0", got)
	}
}

func TestIntegrationBareProvider(t *testing.T) {
	d := setupDisk(t, false)
	agent := d.owner()
	d.write("a.txt", "alpha\nbeta")
	if result := d.call(agent, "read", map[string]any{"file_path": "a.txt"}); result.IsError || !strings.Contains(text(result), "1: alpha") {
		t.Fatalf("%q", text(result))
	}
	// Write creates and overwrites unconditionally.
	if result := d.call(agent, "write", map[string]any{"file_path": "new.txt", "content": "fresh"}); result.IsError {
		t.Fatal(text(result))
	}
	if result := d.call(agent, "write", map[string]any{"file_path": "a.txt", "content": "clobbered"}); result.IsError {
		t.Fatal(text(result))
	}
	if got := d.read("a.txt"); got != "clobbered" {
		t.Fatalf("%q", got)
	}
	// Edit works on an unread file, but a missing target is still stale.
	d.write("b.txt", "hello world")
	if result := d.call(agent, "edit", map[string]any{"file_path": "b.txt", "old_string": "world", "new_string": "there"}); result.IsError {
		t.Fatal(text(result))
	}
	missing := d.call(agent, "edit", map[string]any{"file_path": "missing.txt", "old_string": "a", "new_string": "b"})
	if code(missing) != "FS_STALE_VERSION" || !strings.Contains(text(missing), "re-read the file, then retry") {
		t.Fatalf("%s %q", code(missing), text(missing))
	}
	// Literal-match codes are unrelated to freshness.
	if got := code(d.call(agent, "edit", map[string]any{"file_path": "b.txt", "old_string": "absent", "new_string": "x"})); got != "FS_EDIT_NOT_FOUND" {
		t.Fatalf("%q", got)
	}
	// Neither mutation stats in the tool on the bare path.
	d.fs.reset()
	if result := d.call(agent, "write", map[string]any{"file_path": "b.txt", "content": "x y"}); result.IsError {
		t.Fatal(text(result))
	}
	if result := d.call(agent, "edit", map[string]any{"file_path": "b.txt", "old_string": "y", "new_string": "z"}); result.IsError {
		t.Fatal(text(result))
	}
	if got := d.fs.count(); got != 0 {
		t.Fatalf("bare mutations stat %d times, want 0", got)
	}
}

func TestIntegrationPerSessionCwd(t *testing.T) {
	d := setupDisk(t, true)
	agent := d.owner()
	// The write lands in the SESSION workspace, not the backend's config.cwd.
	if result := d.call(agent, "write", map[string]any{"file_path": "where.txt", "content": "here"}); result.IsError {
		t.Fatal(text(result))
	}
	if got := d.read("where.txt"); got != "here" {
		t.Fatalf("%q", got)
	}
	if _, err := os.Stat(filepath.Join(d.configRoot, "where.txt")); !os.IsNotExist(err) {
		t.Fatalf("config root must stay untouched: %v", err)
	}
	// Read and edit resolve against the session cwd too.
	if result := d.call(agent, "edit", map[string]any{"file_path": "where.txt", "old_string": "here", "new_string": "there"}); result.IsError {
		t.Fatal(text(result))
	}
	if got := d.read("where.txt"); got != "there" {
		t.Fatalf("%q", got)
	}
}

func TestIntegrationConcurrentEdits(t *testing.T) {
	d := setupDisk(t, true)
	agent := d.owner()
	d.write("a.txt", "base value here")
	if result := d.call(agent, "read", map[string]any{"file_path": "a.txt"}); result.IsError {
		t.Fatal(text(result))
	}
	// Both guards are captured before a successful edit refreshes the observed version.
	var mu sync.Mutex
	captured := 0
	release := make(chan struct{})
	if _, err := d.root.OnWaterfallAsyncWithOptions(dshfs.EventEditIntent, cordis.EventOptions{Prepend: true}, func(_ context.Context, args []cordis.Value, next *cordis.AsyncWaterfallNext) cordis.Value {
		intent := next.Next()
		mu.Lock()
		captured++
		if captured == 2 {
			close(release)
		}
		mu.Unlock()
		<-release
		return intent
	}); err != nil {
		t.Fatal(err)
	}
	results := make([]int, 2)
	var wg sync.WaitGroup
	for index, edit := range []map[string]any{
		{"file_path": "a.txt", "old_string": "base", "new_string": "ONE"},
		{"file_path": "a.txt", "old_string": "value", "new_string": "TWO"},
	} {
		wg.Add(1)
		go func(index int, args map[string]any) {
			defer wg.Done()
			result := d.call(agent, "edit", args)
			if result.IsError {
				results[index] = 1
			}
		}(index, edit)
	}
	wg.Wait()
	if results[0]+results[1] != 1 {
		t.Fatalf("results %v, want exactly one failure", results)
	}
	// The world is consistent: exactly one edit landed.
	if got := d.read("a.txt"); got != "ONE value here" && got != "base TWO here" {
		t.Fatalf("%q", got)
	}
}

func TestIntegrationPreAbortedCallSkipsDispatch(t *testing.T) {
	d := setupDisk(t, true)
	agent := d.owner()
	d.write("a.txt", "hello")
	aborted, cancel := context.WithCancel(context.Background())
	cancel()
	for _, call := range []struct {
		name string
		args map[string]any
	}{
		{"read", map[string]any{"file_path": "a.txt"}},
		{"write", map[string]any{"file_path": "new.txt", "content": "x"}},
	} {
		result := d.callSignal(aborted, agent, call.name, call.args)
		if info(result).Code != "ABORTED_BEFORE_DISPATCH" {
			t.Fatalf("%s: %+v %q", call.name, info(result), text(result))
		}
	}
	if _, err := os.Stat(d.path("new.txt")); !os.IsNotExist(err) {
		t.Fatalf("aborted write must not create the file: %v", err)
	}
	// Read first so the edit clears the gate, then the registry skips the aborted edit.
	if result := d.call(agent, "read", map[string]any{"file_path": "a.txt"}); result.IsError {
		t.Fatal(text(result))
	}
	edit := d.callSignal(aborted, agent, "edit", map[string]any{"file_path": "a.txt", "old_string": "hello", "new_string": "bye"})
	if info(edit).Code != "ABORTED_BEFORE_DISPATCH" {
		t.Fatalf("%+v %q", info(edit), text(edit))
	}
	if got := d.read("a.txt"); got != "hello" {
		t.Fatalf("%q", got)
	}
}

func TestIntegrationStaleObservedVersionFailsClosed(t *testing.T) {
	d := setupDisk(t, true)
	agent := d.owner()
	d.write("a.txt", "older content\n")
	fs, ok := cordis.Get(d.root, dshfs.Key)
	if !ok || fs == nil {
		t.Fatal("fs missing")
	}
	target, err := fs.Resolve(context.Background(), "a.txt", dshfs.ResolveOptions{Cwd: d.sessionRoot})
	if err != nil {
		t.Fatal(err)
	}
	first, err := fs.Stat(context.Background(), target)
	if err != nil || first == nil {
		t.Fatal(err)
	}
	if result := d.call(agent, "read", map[string]any{"file_path": "a.txt"}); result.IsError {
		t.Fatal(text(result))
	}
	if err := os.WriteFile(d.path("a.txt"), []byte("newer current content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if result := d.call(agent, "read", map[string]any{"file_path": "a.txt"}); result.IsError {
		t.Fatal(text(result))
	}
	// Reproduce an older concurrent read winning the observation race.
	dshfs.EmitObserved(d.root, target, dshfs.FsObservation{Kind: "present", Version: first.Version},
		&tools.ToolExecution{Name: "read", Agent: agent, Signal: context.Background()})
	edit := d.call(agent, "edit", map[string]any{"file_path": "a.txt", "old_string": "newer", "new_string": "edited"})
	if code(edit) != "FS_STALE_VERSION" {
		t.Fatalf("%s %q", code(edit), text(edit))
	}
	if got := d.read("a.txt"); got != "newer current content\n" {
		t.Fatalf("%q", got)
	}
}

func TestIntegrationObservedListenerPanicIsIsolated(t *testing.T) {
	// DSH: a throwing fs/observed listener surfaces as isError after the write
	// already hit disk. The Go kernel isolates listener panics instead
	// (callSyncListener recovers), so the mutation stands and the result is a
	// success — the documented deviation in PARITY.md.
	d := setupDisk(t, true)
	agent := d.owner()
	if _, err := dshfs.OnObserved(d.root, func(dshfs.FsTarget, dshfs.FsObservation, any) {
		panic("recording bug")
	}); err != nil {
		t.Fatal(err)
	}
	result := d.call(agent, "write", map[string]any{"file_path": "w.txt", "content": "durable"})
	if result.IsError {
		t.Fatalf("Go isolates the listener panic: %q", text(result))
	}
	if got := d.read("w.txt"); got != "durable" {
		t.Fatalf("%q", got)
	}
}

// Guard the JSON shape the integration assertions rely on.
var _ = json.RawMessage(nil)
