// Port of DSH packages/experimental/speech-to-text/tests/configuration.spec.ts:
// speech preferences persisted through the profile's Loader and Settings
// services (the fixture bundle is tests/fixtures/selection.patch.yml).

package speechtotext

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	configeditor "github.com/zeokeel/zeokeel/packages/boot/config-editor"
	dshsettings "github.com/zeokeel/zeokeel/packages/settings/settings"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

const selectionPatch = `- insert:
    - id: config-editor
      name: cordis:editor
    - id: settings
      name: cordis:settings
    - id: speech-to-text
      name: cordis:speech
      config:
        defaultProvider: sensevoice-local
`

func bootSelectionProfile(t *testing.T, profile *appboot.ProfileContext) cordis.Context {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	_, err := root.Provide(appboot.ProfileContextKey, profile)
	must(t, err)
	l, _, err := loader.Start(root, loader.Options{
		BaseDir: profile.Home,
		Builtins: map[string]registry.Factory{
			"editor":   func() cordis.Plugin { return &configeditor.Plugin{} },
			"settings": func() cordis.Plugin { return &dshsettings.Plugin{} },
			"speech":   func() cordis.Plugin { return &Plugin{} },
		},
	})
	must(t, err)
	patches, err := appboot.ReadProfilePatches("test", profile, nil)
	must(t, err)
	_, err = appboot.MountRootInclude(l, filepath.Join(profile.Dir, "cordis.yml"), patches)
	must(t, err)
	root.WhenIdle()
	return root
}

func refusingProvider(id string, languages []string) *SpeechProvider {
	return &SpeechProvider{Info: SpeechProviderInfo{ID: id, Name: id, Location: LocationHostLocal, Languages: languages},
		Transcribe: func(SpeechInput, context.Context) (Transcript, error) {
			return Transcript{}, errors.New("Changing preferences must not transcribe audio")
		}}
}

// "saves language and provider preferences without remounting and restores them at restart"
func TestSavesPreferencesWithoutRemountingAndRestoresThemAtRestart(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	dir := filepath.Join(home, "profiles", "test")
	must(t, appboot.InitProfile(dir, []string{"test-bundle"}))
	bundle := filepath.Join(dir, "node_modules", "test-bundle")
	must(t, os.MkdirAll(bundle, 0o755))
	must(t, os.WriteFile(filepath.Join(home, "package.json"), []byte(`{"name":"test-installation"}`+"\n"), 0o644))
	must(t, os.WriteFile(filepath.Join(bundle, "package.json"), []byte(`{"name":"test-bundle","version":"1.0.0","dsh":{"bundle":{"patch":"cordis.patch.yml"}}}`), 0o644))
	must(t, os.WriteFile(filepath.Join(bundle, appboot.ProfilePatchFilename), []byte(selectionPatch), 0o644))
	must(t, os.WriteFile(filepath.Join(dir, "cordis.yml"), []byte("[]\n"), 0o644))
	profile := &appboot.ProfileContext{
		Name: "test", StartedBundles: []string{"test-bundle"}, Dir: dir, PatchPath: filepath.Join(dir, appboot.ProfilePatchFilename),
		InstallAnchor: filepath.Join(home, "package.json"), Cwd: home, Home: home, OverlayPaths: []string{},
		Options: appboot.ProfileOptions{Bundles: fstest.MapFS{}},
	}
	must(t, os.WriteFile(profile.PatchPath, []byte(appboot.ProfilePatchTemplate), 0o644))

	root := bootSelectionProfile(t, profile)
	speech, _ := cordis.Get(root, Key)
	if speech == nil {
		t.Fatal("speechToText not mounted")
	}
	languages := []string{"auto", "zh", "en", "yue", "ja", "ko"}
	for _, id := range []string{"sensevoice-local", "another-provider"} {
		register(t, speech, refusingProvider(id, languages))
	}
	editor, _ := cordis.Get(root, configeditor.Key)
	var entry *loader.Entry
	for _, row := range editor.Entries() {
		if row.LocalID() == "speech-to-text" {
			entry = row
		}
	}
	if entry == nil || entry.ID() != "include:speech-to-text" {
		t.Fatalf("entry %v", entry)
	}
	fiber := entry.Fiber()
	for _, language := range append(append([]string{}, languages...), "zh") {
		must(t, speech.Configure(SpeechSelectionPatch{Language: str(language)}))
		root.WhenIdle()
		if got := speech.Snapshot().Selection; got != (SpeechSelection{Mode: "explicit", ProviderID: "sensevoice-local", Language: language}) {
			t.Fatal(got)
		}
	}
	must(t, speech.Configure(SpeechSelectionPatch{ProviderID: str("another-provider")}))
	root.WhenIdle()
	if got := speech.Snapshot().Selection; got != (SpeechSelection{Mode: "explicit", ProviderID: "another-provider", Language: "zh"}) {
		t.Fatal(got)
	}
	if entry.Fiber() != fiber {
		t.Fatal("the service was remounted")
	}
	saved, err := os.ReadFile(profile.PatchPath)
	must(t, err)
	for _, want := range []string{"id: speech-to-text", "defaultProvider: another-provider", "language: zh"} {
		if !strings.Contains(string(saved), want) {
			t.Fatalf("saved patch lacks %q:\n%s", want, saved)
		}
	}
	must(t, root.DisposeAll())

	restartedRoot := bootSelectionProfile(t, profile)
	restarted, _ := cordis.Get(restartedRoot, Key)
	if restarted == nil {
		t.Fatal("speechToText not remounted")
	}
	// Until a provider that lists the saved hint registers again, the hint is
	// reported as automatic detection.
	if got := restarted.Snapshot().Selection; got != (SpeechSelection{Mode: "explicit", ProviderID: "another-provider", Language: "auto"}) {
		t.Fatal(got)
	}
	register(t, restarted, refusingProvider("another-provider", languages))
	if got := restarted.Snapshot().Selection; got != (SpeechSelection{Mode: "explicit", ProviderID: "another-provider", Language: "zh"}) {
		t.Fatal(got)
	}
}
