// Ports of DSH packages/boot/hmr/tests/coordination.spec.ts,
// tests/error.spec.ts, tests/profile.spec.ts and tests/watch-config.spec.ts
// (the cases that do not depend on file watching or module replacement).

package hmr

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/packages/boot/cmdline"
	"github.com/zeokeel/zeokeel/third_party/loader"
	"github.com/zeokeel/zeokeel/third_party/timer"
)

// quietPlugin is an empty `cordis:` builtin the fixture mounts.
type quietPlugin struct{ name string }

func (p *quietPlugin) Name() string                                { return p.name }
func (p *quietPlugin) Activate(cordis.Context, cordis.Value) error { return nil }

var quiet = map[string]any{"root": []any{}, "ignored": []any{}, "debounce": 0}

func base(t *testing.T) (cordis.Context, string) {
	t.Helper()
	dir := t.TempDir()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Provide(loader.ServiceKey, loader.New(root, loader.Options{BaseDir: dir})); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Plugin(timer.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	return root, dir
}

func mount(t *testing.T, root cordis.Context) (*cordis.Fiber, *Hmr, error) {
	t.Helper()
	fiber, err := root.Plugin(&Plugin{}, quiet)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		return fiber, nil, err
	}
	h, _ := root.Get(Key)
	return fiber, h, nil
}

func TestSerializesMutationsRejectsNestingAndKeepsTheQueueUsableAfterFailure(t *testing.T) {
	root, _ := base(t)
	_, h, err := mount(t, root)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	order := []string{}
	started, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- h.RunExclusive(func() error {
			close(started)
			<-release
			mu.Lock()
			order = append(order, "first")
			mu.Unlock()
			return errors.New("partial package failure")
		})
	}()
	<-started
	second := make(chan error, 1)
	go func() {
		second <- h.RunExclusive(func() error {
			mu.Lock()
			order = append(order, "second")
			mu.Unlock()
			return h.RunExclusive(func() error { return nil })
		})
	}()
	close(release)
	if err := <-done; err == nil || err.Error() != "partial package failure" {
		t.Fatal(err)
	}
	if err := <-second; !errors.Is(err, ErrNested) || !strings.Contains(err.Error(), "cannot be nested") {
		t.Fatal(err)
	}
	if strings.Join(order, ",") != "first,second" {
		t.Fatal(order)
	}
	value, err := RunExclusiveValue(h, func() (int, error) { return 7, nil })
	if err != nil || value != 7 {
		t.Fatal(value, err)
	}
}

func TestCanDisposeHmrFromItsOwnTransactionWithoutWaitingOnItself(t *testing.T) {
	root, _ := base(t)
	fiber, h, err := mount(t, root)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.RunExclusive(func() error { return fiber.Dispose() }); err != nil {
		t.Fatal(err)
	}
	if err := h.RunExclusive(func() error { return nil }); err == nil || !strings.Contains(err.Error(), "disposed") {
		t.Fatal(err)
	}
}

func TestCollapsesFilesystemAliasesBeforeRegisteringAnExactWatch(t *testing.T) {
	root, dir := base(t)
	_, h, err := mount(t, root)
	if err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(dir, "real")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(dir, "alias")
	if err := os.Symlink(real, alias); err != nil {
		t.Skip(err)
	}
	dispose, err := h.WatchConfig(filepath.Join(real, "missing", "cordis.yml"), func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.WatchConfig(filepath.Join(alias, "missing", "cordis.yml"), func() error { return nil }); err == nil || !strings.Contains(err.Error(), "config path already registered") {
		t.Fatal(err)
	}
	if err := dispose(); err != nil {
		t.Fatal(err)
	}
	if _, err := h.WatchConfig(filepath.Join(alias, "missing", "cordis.yml"), func() error { return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestRejectsAProfileLauncherThatOmitsApplicationReadiness(t *testing.T) {
	root, dir := base(t)
	if _, err := root.Provide(appboot.ProfileContextKey, &appboot.ProfileContext{}); err != nil {
		t.Fatal(err)
	}
	_ = dir
	if _, _, err := mount(t, root); !errors.Is(err, ErrNoReadiness) && (err == nil || !strings.Contains(err.Error(), "Profile HMR requires application readiness")) {
		t.Fatal(err)
	}
}

type ready struct{ listeners []func() }

func (r *ready) OnReady(listener func()) func() {
	r.listeners = append(r.listeners, listener)
	return func() {}
}

func TestReconcileProfileGuards(t *testing.T) {
	root, _ := base(t)
	_, h, err := mount(t, root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.ReconcileProfile(nil); !errors.Is(err, ErrNotExclusive) {
		t.Fatal(err)
	}
	if err := h.RunExclusive(func() error {
		_, err := h.ReconcileProfile(nil)
		if !errors.Is(err, ErrNoProfile) {
			t.Error(err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	profiled, _ := base(t)
	if _, err := profiled.Provide(appboot.ProfileContextKey, &appboot.ProfileContext{}); err != nil {
		t.Fatal(err)
	}
	signal := &ready{}
	if _, err := profiled.Provide(cmdline.AppReadyKey, cmdline.AppReady(signal)); err != nil {
		t.Fatal(err)
	}
	_, h, err = mount(t, profiled)
	if err != nil {
		t.Fatal(err)
	}
	if len(signal.listeners) != 1 {
		t.Fatal("readiness not observed")
	}
	h.Recompose = func(cordis.Context, []string) (ProfileReconciliation, error) {
		return ProfileReconciliation{RestartReason: ""}, nil
	}
	result, err := RunExclusiveValue(h, func() (ProfileReconciliation, error) { return h.ReconcileProfile([]string{"a"}) })
	if err != nil || result.Warnings == nil || result.Pending == nil {
		t.Fatal(result, err)
	}
}

// writeProfileBundle writes one profile bundle package: a manifest declaring
// its patch file, and the rows that patch inserts (the shape plugin-manager's
// fixture uses).
func writeProfileBundle(t *testing.T, dir, name string, rows []map[string]any) {
	t.Helper()
	root := filepath.Join(dir, "node_modules", name)
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest, err := json.Marshal(map[string]any{
		"name": name, "version": "1.0.0",
		"dsh": map[string]any{"bundle": map[string]any{"patch": "./cordis.patch.yml"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "package.json"), manifest, 0o644); err != nil {
		t.Fatal(err)
	}
	insert := make([]any, len(rows))
	for index, row := range rows {
		insert[index] = row
	}
	patch, err := json.Marshal([]any{map[string]any{"insert": insert}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "cordis.patch.yml"), patch, 0o644); err != nil {
		t.Fatal(err)
	}
}

// profileRow returns the running Loader entry with the given id.
func profileRow(l *loader.Loader, id string) *loader.Entry {
	for _, entry := range l.Entries() {
		if entry.ID() == id {
			return entry
		}
	}
	return nil
}

func activeRow(t *testing.T, l *loader.Loader, id string) {
	t.Helper()
	entry := profileRow(l, id)
	if entry == nil || entry.Disabled() {
		t.Fatalf("row %s is not mounted: %+v", id, entry)
	}
	if fiber := entry.Fiber(); fiber == nil || fiber.State() != cordis.Active {
		t.Fatalf("row %s has no active fiber", id)
	}
}

// Go-only: DSH's profile case needs a module cache and a watcher; here a real
// profile directory, a real rewrite of its patch file and an explicit
// reconciliation are enough — the default Recomposer (app-boot's
// `recomposeProfile` without a runtime resolution) stops the row the saved
// patch disables and starts it again once the patch stops disabling it, in the
// same process. This is the hook plugin-manager's live enablement uses.
func TestRecomposesTheRunningProfileFromItsPatchFile(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "profile")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest, err := json.Marshal(map[string]any{
		"name":         "profile",
		"dsh":          map[string]any{"profile": map[string]any{"bundles": []any{"core"}}},
		"dependencies": map[string]any{"core": "1.0.0"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "package.json"), manifest, 0o644); err != nil {
		t.Fatal(err)
	}
	writeProfileBundle(t, dir, "core", []map[string]any{{"id": "managed", "name": "cordis:probe"}})
	patchPath := filepath.Join(dir, appboot.ProfilePatchFilename)
	writePatch := func(text string) {
		t.Helper()
		if err := os.WriteFile(patchPath, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writePatch("[]\n")
	if err := os.WriteFile(filepath.Join(dir, "cordis.yml"), []byte("[]\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	profile := &appboot.ProfileContext{
		Name: "test", Dir: dir, PatchPath: patchPath, InstallAnchor: filepath.Join(home, "package.json"),
		Cwd: home, Home: home, StartedBundles: []string{"core"}, OverlayPaths: []string{},
		Options: appboot.ProfileOptions{Bundles: fstest.MapFS{}},
	}
	if _, err := root.Provide(appboot.ProfileContextKey, profile); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Provide(cmdline.AppReadyKey, cmdline.AppReady(&ready{})); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Plugin(timer.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	probes := 0
	l, _, err := loader.Start(root, loader.Options{
		BaseDir: home,
		Builtins: map[string]registry.Factory{
			"probe": func() cordis.Plugin { probes++; return &quietPlugin{name: "probe"} },
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	patches, err := appboot.ReadProfilePatches(BinName, profile, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := appboot.MountRootInclude(l, filepath.Join(dir, "cordis.yml"), patches); err != nil {
		t.Fatal(err)
	}
	root.WhenIdle()
	_, h, err := mount(t, root)
	if err != nil {
		t.Fatal(err)
	}
	// The plugin installs DSH's recomposition itself (DSH's `reconcileProfile`
	// calls app-boot's `recomposeProfile` directly), so a live host always has it.
	if h.Recompose == nil {
		t.Fatal("the plugin did not install the default recomposer")
	}
	activeRow(t, l, "include:managed")
	if probes != 1 {
		t.Fatalf("probe activations: %d", probes)
	}

	// The saved patch disables the row; a caller's reconciliation stops it.
	writePatch("- id: managed\n  disabled: true\n")
	reconciled, err := RunExclusiveValue(h, func() (ProfileReconciliation, error) { return h.ReconcileProfile(nil) })
	if err != nil {
		t.Fatal(err)
	}
	if reconciled.RestartReason != "" || len(reconciled.Pending) != 0 || len(reconciled.Warnings) != 0 {
		t.Fatalf("reconciliation: %+v", reconciled)
	}
	if entry := profileRow(l, "include:managed"); entry == nil || !entry.Disabled() {
		t.Fatalf("row after disable: %+v", entry)
	}
	if entry := profileRow(l, "include:managed"); entry.Fiber() != nil && entry.Fiber().State() == cordis.Active {
		t.Fatal("the disabled row still runs")
	}

	// Re-enabling mounts it again, still without a restart.
	writePatch("[]\n")
	reconciled, err = RunExclusiveValue(h, func() (ProfileReconciliation, error) { return h.ReconcileProfile(nil) })
	if err != nil {
		t.Fatal(err)
	}
	if reconciled.RestartReason != "" || len(reconciled.Pending) != 0 || len(reconciled.Warnings) != 0 {
		t.Fatalf("reconciliation: %+v", reconciled)
	}
	activeRow(t, l, "include:managed")
	if probes != 2 {
		t.Fatalf("probe activations: %d", probes)
	}
}

func TestHandleErrorForwardsUnrecognizedFailures(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	for _, value := range []any{nil, "failure", map[string]any{}, map[string]any{"errors": nil}, map[string]any{"errors": []any{nil}},
		map[string]any{"errors": []any{7.0}}, map[string]any{"errors": []any{map[string]any{}}}, map[string]any{"errors": []any{map[string]any{"text": 7.0}}}} {
		root.LoggerService().ClearBuffer()
		HandleError(root, value)
		if records := root.LoggerService().Records(); len(records) != 1 {
			t.Fatalf("%v: %+v", value, records)
		}
	}
}

func TestHandleErrorFormatsCompilerSourceLocations(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "broken.ts")
	if err := os.WriteFile(file, []byte("const broken = ;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	HandleError(root, map[string]any{"errors": []any{
		map[string]any{"text": "unexpected token", "location": map[string]any{"file": file, "line": 1.0, "column": 15.0}},
		map[string]any{"text": "gone", "location": map[string]any{"file": filepath.Join(dir, "missing.ts"), "line": 1.0, "column": 1.0}},
	}})
	records := root.LoggerService().Records()
	if len(records) != 2 || !strings.HasPrefix(records[0].Message, "File: "+file+":1:15\n> 1 | const broken = ;") ||
		!strings.Contains(records[1].Message, "no such file") {
		t.Fatalf("%+v", records)
	}
}
