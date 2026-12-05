// Port of DSH packages/core/agent-default-model/tests/agent-default-model.spec.ts.

package agentdefaultmodel

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	configeditor "github.com/zeokeel/zeokeel/packages/boot/config-editor"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func service(t *testing.T, ctx cordis.Context) *AgentDefaultModelConfig {
	t.Helper()
	value, ok := ctx.Get(Key)
	if !ok || value == nil {
		t.Fatal("agentDefaultModel not provided")
	}
	return value
}

func volatile(t *testing.T, value any) *cosmokit.Volatile {
	t.Helper()
	v, err := cosmokit.CreateVolatile(value)
	must(t, err)
	return v
}

func TestReadsVolatileSelectionsAndClearsOmittedReasoningEffort(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	_, err := root.Plugin(&Plugin{}, map[string]any{"provider": "p", "model": "m"})
	must(t, err)
	consumer := service(t, root)
	if got := consumer.CurrentSelection(); !reflect.DeepEqual(got, agent.ModelSelection{Provider: "p", Model: "m"}) {
		t.Fatal(got)
	}
	cosmokit.UpdateVolatile(consumer.config.Provider, volatile(t, "q"))
	cosmokit.UpdateVolatile(consumer.config.Model, volatile(t, "n"))
	cosmokit.UpdateVolatile(consumer.config.ReasoningEffort, volatile(t, "high"))
	if got := consumer.CurrentSelection(); !reflect.DeepEqual(got, agent.ModelSelection{Provider: "q", Model: "n", ReasoningEffort: "high"}) {
		t.Fatal(got)
	}
	cosmokit.UpdateVolatile(consumer.config.Provider, volatile(t, "p"))
	cosmokit.UpdateVolatile(consumer.config.Model, volatile(t, "m"))
	cosmokit.UpdateVolatile(consumer.config.ReasoningEffort, volatile(t, nil))
	if got := consumer.CurrentSelection(); !reflect.DeepEqual(got, agent.ModelSelection{Provider: "p", Model: "m"}) {
		t.Fatal(got)
	}
	// No Loader entry and no configuration editor: the save is a no-op.
	must(t, consumer.SaveSelection(agent.ModelSelection{Provider: "unsaved", Model: "unsaved"}))
	if got := consumer.CurrentSelection(); !reflect.DeepEqual(got, agent.ModelSelection{Provider: "p", Model: "m"}) {
		t.Fatal(got)
	}
}

// configurationFixture boots a real profile with the config editor and one
// agent-default-model row (DSH tests/configuration-fixture.ts).
func configurationFixture(t *testing.T) cordis.Context {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	dir := filepath.Join(home, "profiles", "test")
	must(t, appboot.InitProfile(dir, []string{"test-bundle"}))
	bundle := filepath.Join(dir, "node_modules", "test-bundle")
	must(t, os.MkdirAll(bundle, 0o755))
	must(t, os.WriteFile(filepath.Join(home, "package.json"), []byte(`{"name":"test-installation"}`+"\n"), 0o644))
	must(t, os.WriteFile(filepath.Join(bundle, "package.json"), []byte(`{"name":"test-bundle","version":"1.0.0","dsh":{"bundle":{"patch":"cordis.patch.yml"}}}`), 0o644))
	rows, _ := json.Marshal([]any{map[string]any{"insert": []any{
		map[string]any{"id": "config-editor", "name": "cordis:editor"},
		map[string]any{"id": "agent-default-model", "name": "cordis:default-model", "config": map[string]any{"provider": "test", "model": "original"}},
	}}})
	must(t, os.WriteFile(filepath.Join(bundle, appboot.ProfilePatchFilename), rows, 0o644))
	must(t, os.WriteFile(filepath.Join(dir, "cordis.yml"), []byte("[]\n"), 0o644))
	profile := &appboot.ProfileContext{
		Name: "test", StartedBundles: []string{"test-bundle"}, Dir: dir, PatchPath: filepath.Join(dir, appboot.ProfilePatchFilename),
		InstallAnchor: filepath.Join(home, "package.json"), Cwd: home, Home: home, OverlayPaths: []string{},
		Options: appboot.ProfileOptions{Bundles: fstest.MapFS{}},
	}
	must(t, os.WriteFile(profile.PatchPath, []byte(appboot.ProfilePatchTemplate), 0o644))
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	_, err = root.Provide(appboot.ProfileContextKey, profile)
	must(t, err)
	l, _, err := loader.Start(root, loader.Options{
		BaseDir: home,
		Builtins: map[string]registry.Factory{
			"editor":        func() cordis.Plugin { return &configeditor.Plugin{} },
			"default-model": func() cordis.Plugin { return &Plugin{} },
		},
	})
	must(t, err)
	patches, err := appboot.ReadProfilePatches("test", profile, nil)
	must(t, err)
	_, err = appboot.MountRootInclude(l, filepath.Join(dir, "cordis.yml"), patches)
	must(t, err)
	root.WhenIdle()
	return root
}

func TestPersistsSelectionsThroughOwningProfileEntry(t *testing.T) {
	ctx := configurationFixture(t)
	must(t, service(t, ctx).SaveSelection(agent.ModelSelection{Provider: "test", Model: "next", ReasoningEffort: "high"}))
	ctx.WhenIdle()
	if got := service(t, ctx).CurrentSelection(); !reflect.DeepEqual(got, agent.ModelSelection{Provider: "test", Model: "next", ReasoningEffort: "high"}) {
		t.Fatal(got)
	}
	must(t, service(t, ctx).SaveSelection(agent.ModelSelection{Provider: "test", Model: "final"}))
	ctx.WhenIdle()
	if got := service(t, ctx).CurrentSelection(); !reflect.DeepEqual(got, agent.ModelSelection{Provider: "test", Model: "final"}) {
		t.Fatal(got)
	}

	standalone := cordis.Root()
	t.Cleanup(func() { _ = standalone.DisposeAll() })
	_, err := standalone.Plugin(&Plugin{}, map[string]any{"provider": "test", "model": "original"})
	must(t, err)
	must(t, service(t, standalone).SaveSelection(agent.ModelSelection{Provider: "test", Model: "ignored"}))
	if got := service(t, standalone).CurrentSelection().Model; got != "original" {
		t.Fatal(got)
	}
}

func TestSerializesOverlappingSavesAndContinuesAfterRejectedWrite(t *testing.T) {
	ctx := configurationFixture(t)
	entered, release := make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	calls := []string{}
	record := func(call string) {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, call)
	}
	snapshot := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string{}, calls...)
	}
	original := editConfig
	t.Cleanup(func() { editConfig = original })
	first := true
	editConfig = func(editor *configeditor.ConfigEditor, entry *loader.Entry, change configeditor.Change) error {
		mu.Lock()
		rejected := first
		first = false
		mu.Unlock()
		if rejected {
			record("rejected")
			close(entered)
			<-release
			return errors.New("read-only document")
		}
		record("saved")
		return original(editor, entry, change)
	}
	consumer := service(t, ctx)
	firstDone := make(chan error, 1)
	go func() { firstDone <- consumer.SaveSelection(agent.ModelSelection{Provider: "test", Model: "rejected"}) }()
	<-entered
	lastSelection := agent.ModelSelection{Provider: "test", Model: "final"}
	lastDone := make(chan error, 1)
	go func(selection agent.ModelSelection) { lastDone <- consumer.SaveSelection(selection) }(lastSelection)
	lastSelection.Model = "mutated"
	time.Sleep(20 * time.Millisecond)
	if got := snapshot(); !reflect.DeepEqual(got, []string{"rejected"}) {
		t.Fatal(got)
	}
	close(release)
	if err := <-firstDone; err == nil || err.Error() != "read-only document" {
		t.Fatal(err)
	}
	must(t, <-lastDone)
	ctx.WhenIdle()
	if got := snapshot(); !reflect.DeepEqual(got, []string{"rejected", "saved"}) {
		t.Fatal(got)
	}
	if got := service(t, ctx).CurrentSelection(); !reflect.DeepEqual(got, agent.ModelSelection{Provider: "test", Model: "final"}) {
		t.Fatal(got)
	}
}
