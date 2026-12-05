// Port of DSH packages/spill/spill-local/tests/spill-local.spec.ts and
// tests/loader-composition.spec.ts.

package spilllocal

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/third_party/include"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

const dayMs = 24 * 60 * 60 * 1000

func writeAged(t *testing.T, path, content string, ageDays float64) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	when := time.Now().Add(-time.Duration(ageDays * dayMs * float64(time.Millisecond)))
	if err := os.Chtimes(path, when, when); err != nil {
		t.Fatal(err)
	}
}

func request() SaveTextSpill {
	return SaveTextSpill{
		Owner:         SpillOwner{SessionID: "sess-1"},
		Source:        SpillSource{Kind: "tool", ToolName: "web_fetch", CallID: "call-1", Label: "result"},
		SuggestedName: "web_fetch.txt",
		Content:       "the full body",
	}
}

func exists(path string) bool { _, err := os.Lstat(path); return err == nil }

func TestEncodeSegment(t *testing.T) {
	cases := map[string]string{
		"web_fetch.txt-AZ09": "web_fetch.txt-AZ09",
		"../etc/passwd":      "..~002Fetc~002Fpasswd",
		"a~b":                "a~007Eb",
		"a\\b":               "a~005Cb",
		".":                  "~002E",
		"..":                 "~002E~002E",
		"":                   "~",
		"😀":                  "~D83D~DE00",
	}
	for in, want := range cases {
		if got := EncodeSegment(in); got != want {
			t.Errorf("EncodeSegment(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSessionDir(t *testing.T) {
	a, b := SessionDir("/r", "s1"), SessionDir("/r", "s1")
	if a != b || filepath.Dir(a) != "/r" || !sessionDirRE.MatchString(filepath.Base(a)) {
		t.Fatalf("session dir %q", a)
	}
	if SessionDir("/r", "s2") == a {
		t.Fatal("distinct sessions collide")
	}
}

func TestSaveTextFile(t *testing.T) {
	root := t.TempDir()
	saved, err := SaveTextFile(SaveTextOptions{Root: root, SessionID: "s", SuggestedName: "../x/y", Content: "héllo"})
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(saved.Path) != SessionDir(root, "s") || saved.Bytes != len("héllo") {
		t.Fatalf("saved %+v", saved)
	}
	if !strings.HasSuffix(saved.Path, "-..~002Fx~002Fy") {
		t.Fatalf("name not sanitized: %s", saved.Path)
	}
	if runtime.GOOS != "windows" {
		dirInfo, _ := os.Stat(filepath.Dir(saved.Path))
		fileInfo, _ := os.Stat(saved.Path)
		if dirInfo.Mode().Perm() != 0o700 || fileInfo.Mode().Perm() != 0o600 {
			t.Fatalf("modes %v %v", dirInfo.Mode(), fileInfo.Mode())
		}
	}
	again, _ := SaveTextFile(SaveTextOptions{Root: root, SessionID: "s", SuggestedName: "../x/y", Content: ""})
	if again.Path == saved.Path {
		t.Fatal("two saves share a path")
	}
}

func TestPrivateRoot(t *testing.T) {
	a, err := PrivateRoot()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := PrivateRoot()
	if a != b || !filepath.IsAbs(a) || filepath.Dir(a) != filepath.Clean(os.TempDir()) || !defaultRootRE.MatchString(filepath.Base(a)) {
		t.Fatalf("private root %q", a)
	}
}

func mount(t *testing.T, plugin *Plugin, config map[string]any) (cordis.Context, *cordis.Fiber, error) {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	fiber, err := ctx.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	return ctx, fiber, err
}

func TestServiceSavesUnderConfiguredRoot(t *testing.T) {
	root := t.TempDir()
	ctx, _, err := mount(t, &Plugin{}, map[string]any{"root": root, "cleanupPeriodDays": 0})
	if err != nil {
		t.Fatal(err)
	}
	store, _ := ctx.Get(Key)
	ref, err := store.SaveText(context.Background(), request())
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(string(ref.Locator)) != SessionDir(root, "sess-1") || ref.Bytes != 13 ||
		ref.RetrievalHint != "Use read with offset/limit, or grep this path to search within it." {
		t.Fatalf("ref %+v", ref)
	}
	data, _ := os.ReadFile(string(ref.Locator))
	if string(data) != "the full body" {
		t.Fatal(string(data))
	}
}

func TestServiceRootResolution(t *testing.T) {
	ctx, _, err := mount(t, &Plugin{}, map[string]any{"root": ".", "cleanupPeriodDays": 0})
	if err != nil {
		t.Fatal(err)
	}
	store, _ := ctx.Get(Key)
	if !filepath.IsAbs(store.(*LocalSpillStore).Root) {
		t.Fatal("relative root not resolved")
	}
	ctx2, _, err := mount(t, &Plugin{}, map[string]any{"cleanupPeriodDays": 0})
	if err != nil {
		t.Fatal(err)
	}
	store2, _ := ctx2.Get(Key)
	private, _ := PrivateRoot()
	if store2.(*LocalSpillStore).Root != private {
		t.Fatal("default root is not the private root")
	}
}

func TestServiceRejectsUnwritableRoot(t *testing.T) {
	root := t.TempDir()
	saved, _ := SaveTextFile(SaveTextOptions{Root: root, SessionID: "s", SuggestedName: "f", Content: "x"})
	ctx, _, err := mount(t, &Plugin{}, map[string]any{"root": saved.Path, "cleanupPeriodDays": 0})
	if err != nil {
		t.Fatal(err)
	}
	store, _ := ctx.Get(Key)
	if _, err := store.SaveText(context.Background(), request()); err == nil {
		t.Fatal("expected a storage failure")
	}
}

func TestServiceRejectsBadCleanupPeriod(t *testing.T) {
	for _, days := range []float64{-1, 1.5} {
		if _, _, err := mount(t, &Plugin{}, map[string]any{"root": t.TempDir(), "cleanupPeriodDays": days}); err == nil {
			t.Fatalf("cleanupPeriodDays %v accepted", days)
		}
	}
}

func TestServiceDefaultsAndDiscoveryBase(t *testing.T) {
	var store *LocalSpillStore
	empty := t.TempDir()
	_, fiber, err := mount(t, &Plugin{Prepare: func(s *LocalSpillStore) { store = s; s.DefaultRootsBase = empty }}, map[string]any{"root": t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	_ = fiber.Dispose()
	if store.Config.CleanupPeriodDays != 30 {
		t.Fatalf("default %v", store.Config.CleanupPeriodDays)
	}
}

func TestServiceRoutesSweepFailureToLogger(t *testing.T) {
	file := filepath.Join(t.TempDir(), "not-a-dir")
	_ = os.WriteFile(file, []byte("x"), 0o600)
	ctx, fiber, err := mount(t, &Plugin{Prepare: func(s *LocalSpillStore) {
		s.GatherRoots = func(WarnFn) []SweepRoot { return []SweepRoot{{Path: s.Root}} }
	}}, map[string]any{"root": file, "cleanupPeriodDays": 30})
	if err != nil {
		t.Fatal(err)
	}
	_ = fiber.Dispose()
	found := false
	for _, record := range ctx.Logger().Service().Records() {
		if record.Level == cordis.LogWarn && strings.Contains(record.Message, "skipped unsafe root") {
			found = true
		}
	}
	if !found {
		t.Fatal("no warning logged")
	}
}

// runSweep sweeps exactly roots through the fiber-owned startup sweep.
func runSweep(t *testing.T, active string, roots []SweepRoot, days float64) {
	t.Helper()
	_, fiber, err := mount(t, &Plugin{Prepare: func(s *LocalSpillStore) {
		s.GatherRoots = func(WarnFn) []SweepRoot { return roots }
	}}, map[string]any{"root": active, "cleanupPeriodDays": days})
	if err != nil {
		t.Fatal(err)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
}

func TestSweepExpiresOldFiles(t *testing.T) {
	root := t.TempDir()
	dir := SessionDir(root, "sess-1")
	_ = os.MkdirAll(dir, 0o700)
	writeAged(t, filepath.Join(dir, "old"), "o", 31)
	writeAged(t, filepath.Join(dir, "fresh"), "f", 1)
	runSweep(t, root, []SweepRoot{{Path: root}}, 30)
	if exists(filepath.Join(dir, "old")) || !exists(filepath.Join(dir, "fresh")) {
		t.Fatal("wrong files swept")
	}
}

func TestSweepDisabled(t *testing.T) {
	root := t.TempDir()
	dir := SessionDir(root, "sess-1")
	_ = os.MkdirAll(dir, 0o700)
	writeAged(t, filepath.Join(dir, "old"), "o", 3650)
	runSweep(t, root, []SweepRoot{{Path: root}}, 0)
	if !exists(filepath.Join(dir, "old")) {
		t.Fatal("disabled sweep deleted a file")
	}
}

func TestSweepBoundaryKeepsFile(t *testing.T) {
	root := t.TempDir()
	dir := SessionDir(root, "s")
	_ = os.MkdirAll(dir, 0o700)
	path := filepath.Join(dir, "edge")
	_ = os.WriteFile(path, nil, 0o600)
	now := time.Now()
	_ = os.Chtimes(path, now, now)
	SweepSpillRoots(SweepOptions{Roots: []SweepRoot{{Path: root}}, CutoffMs: now.UnixMilli(), Warn: func(string) {}})
	if !exists(path) {
		t.Fatal("boundary file deleted")
	}
}

func TestSweepPrunesEmptySessionDirsAndSkipsOthers(t *testing.T) {
	root := t.TempDir()
	dir := SessionDir(root, "sess-1")
	_ = os.MkdirAll(dir, 0o700)
	writeAged(t, filepath.Join(dir, "old"), "o", 31)
	other := SessionDir(root, "sess-2")
	_ = os.MkdirAll(other, 0o700)
	target := filepath.Join(t.TempDir(), "target")
	writeAged(t, target, "t", 31)
	_ = os.Symlink(target, filepath.Join(other, "link"))
	lookalike := filepath.Join(root, "session-backup")
	_ = os.MkdirAll(lookalike, 0o700)
	writeAged(t, filepath.Join(lookalike, "old"), "o", 31)
	foreign := t.TempDir()
	writeAged(t, filepath.Join(foreign, "old"), "o", 31)
	linked := filepath.Join(root, "session-0123456789ab")
	_ = os.Symlink(foreign, linked)
	runSweep(t, root, []SweepRoot{{Path: root}}, 30)
	if exists(dir) {
		t.Fatal("empty session dir not pruned")
	}
	if !exists(filepath.Join(other, "link")) || !exists(target) {
		t.Fatal("symlink inside a session dir was touched")
	}
	if !exists(filepath.Join(lookalike, "old")) || !exists(filepath.Join(foreign, "old")) {
		t.Fatal("lookalike or symlinked session dir swept")
	}
	if !exists(root) {
		t.Fatal("active root pruned")
	}
}

func TestSweepSkipsGroupWritableSessionDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes")
	}
	root := t.TempDir()
	dir := SessionDir(root, "s")
	_ = os.MkdirAll(dir, 0o700)
	_ = os.Chmod(dir, 0o770)
	writeAged(t, filepath.Join(dir, "old"), "o", 31)
	var warnings []string
	SweepSpillRoots(SweepOptions{Roots: []SweepRoot{{Path: root}}, CutoffMs: time.Now().UnixMilli() - 30*dayMs, Warn: func(m string) { warnings = append(warnings, m) }})
	if !exists(filepath.Join(dir, "old")) || len(warnings) != 1 || !strings.Contains(warnings[0], "skipped unsafe session directory") {
		t.Fatalf("warnings %v", warnings)
	}
}

func TestSweepPrunesDiscoveredRootOnly(t *testing.T) {
	base := t.TempDir()
	discovered := filepath.Join(base, DefaultRootPrefix+"abc123")
	_ = os.MkdirAll(SessionDir(discovered, "s"), 0o700)
	writeAged(t, filepath.Join(SessionDir(discovered, "s"), "old"), "o", 31)
	kept := filepath.Join(base, DefaultRootPrefix+"def456")
	_ = os.MkdirAll(SessionDir(kept, "s"), 0o700)
	writeAged(t, filepath.Join(SessionDir(kept, "s"), "fresh"), "f", 1)
	active := filepath.Join(base, "active")
	_ = os.MkdirAll(active, 0o700)
	roots := GatherSweepRoots(active, func(m string) { t.Error(m) }, base)
	if len(roots) != 3 {
		t.Fatalf("roots %+v", roots)
	}
	SweepSpillRoots(SweepOptions{Roots: roots, CutoffMs: time.Now().UnixMilli() - 30*dayMs, Warn: func(m string) { t.Error(m) }})
	if exists(discovered) || !exists(kept) || !exists(active) {
		t.Fatal("prune policy violated")
	}
}

func TestGatherDedupsActiveAliases(t *testing.T) {
	base := t.TempDir()
	discovered := filepath.Join(base, DefaultRootPrefix+"abc123")
	_ = os.MkdirAll(discovered, 0o700)
	alias := filepath.Join(t.TempDir(), "alias")
	_ = os.Symlink(discovered, alias)
	roots := GatherSweepRoots(alias, func(m string) { t.Error(m) }, base)
	if len(roots) != 1 || roots[0].PruneWhenEmpty {
		t.Fatalf("roots %+v", roots)
	}
	if got := GatherSweepRoots(filepath.Join(base, "missing"), func(string) {}, t.TempDir()); len(got) != 0 {
		t.Fatalf("missing active root listed: %+v", got)
	}
	// Repeated roots: non-prunable wins.
	SweepSpillRoots(SweepOptions{Roots: []SweepRoot{{Path: discovered, PruneWhenEmpty: true}, {Path: discovered}}, CutoffMs: 0, Warn: func(string) {}})
	if !exists(discovered) {
		t.Fatal("non-prunable alias pruned")
	}
}

func TestSweepAwaitedOnDisposal(t *testing.T) {
	release := make(chan struct{})
	var mu sync.Mutex
	finished := false
	_, fiber, err := mount(t, &Plugin{Prepare: func(s *LocalSpillStore) {
		s.GatherRoots = func(WarnFn) []SweepRoot {
			<-release
			mu.Lock()
			finished = true
			mu.Unlock()
			return nil
		}
	}}, map[string]any{"root": t.TempDir(), "cleanupPeriodDays": 30})
	if err != nil {
		t.Fatal(err)
	}
	if fiber.State() != cordis.Active {
		t.Fatal("activation waited for the sweep")
	}
	go func() { time.Sleep(20 * time.Millisecond); close(release) }()
	_ = fiber.Dispose()
	mu.Lock()
	defer mu.Unlock()
	if !finished {
		t.Fatal("disposal returned before the sweep settled")
	}
}

func TestSweepContainsWarnPanicAndMissingRoot(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	_ = os.WriteFile(file, nil, 0o600)
	SweepSpillRoots(SweepOptions{Roots: []SweepRoot{{Path: file}}, Warn: func(string) { panic("sink") }})
	var warnings []string
	SweepSpillRoots(SweepOptions{Roots: []SweepRoot{{Path: filepath.Join(t.TempDir(), "none")}}, Warn: func(m string) { warnings = append(warnings, m) }})
	if len(warnings) != 0 {
		t.Fatal(warnings)
	}
}

func TestDiscoverDefaultRoots(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, DefaultRootPrefix+"abc123")
	_ = os.Mkdir(real, 0o700)
	_ = os.Mkdir(filepath.Join(base, DefaultRootPrefix+"test-1"), 0o700)
	_ = os.WriteFile(filepath.Join(base, DefaultRootPrefix+"fil123"), nil, 0o600)
	_ = os.Symlink(real, filepath.Join(base, DefaultRootPrefix+"lnk123"))
	got := DiscoverDefaultRoots(func(string) {}, base)
	canonical, _ := filepath.EvalSymlinks(real)
	if len(got) != 1 || got[0] != canonical {
		t.Fatalf("discovered %v", got)
	}
	var warnings []string
	if got := DiscoverDefaultRoots(func(m string) { warnings = append(warnings, m) }, filepath.Join(base, "missing")); len(got) != 0 || len(warnings) != 1 {
		t.Fatalf("%v %v", got, warnings)
	}
}

// TestLoaderComposition is loader-composition.spec.ts: a cordis.yml row
// configures cleanupPeriodDays and the sweep prunes only expired contents.
func TestLoaderComposition(t *testing.T) {
	root := t.TempDir()
	dir := SessionDir(root, "s")
	_ = os.MkdirAll(dir, 0o700)
	writeAged(t, filepath.Join(dir, "old"), "o", 8)
	writeAged(t, filepath.Join(dir, "fresh"), "f", 1)
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	l, _, err := loader.Start(ctx, loader.Options{
		Lookup: func(name string) (registry.Factory, bool) {
			if name == PackageName {
				return func() cordis.Plugin {
					return &Plugin{Prepare: func(s *LocalSpillStore) { s.DefaultRootsBase = t.TempDir() }}
				}, true
			}
			return nil, false
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	entries, err := include.ParsePatchList("cordis.yml", "- id: spill-local\n  name: '"+PackageName+"'\n  config:\n    root: "+root+"\n    cleanupPeriodDays: 7\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Mount([]loader.EntryOptions{loader.EntryOptions(entries[0])}); err != nil {
		t.Fatal(err)
	}
	entry, _ := l.Store("spill-local")
	if entry == nil || !entry.Active() {
		t.Fatal("row not active")
	}
	_ = l.Remove("spill-local")
	if exists(filepath.Join(dir, "old")) || !exists(filepath.Join(dir, "fresh")) {
		t.Fatal("composition sweep wrong")
	}
}
