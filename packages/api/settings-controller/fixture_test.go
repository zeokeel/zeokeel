// A real profile, patch file, Loader, ConfigEditor and Settings rows for this
// package's tests.
//
// DSH's settings-controller spec runs against
// `../../../settings/settings/tests/configuration-fixture.ts`; Go tests cannot
// import another package's `_test` files, so the fixture is rebuilt here with
// the same rows and the same boot order (see
// packages/settings/settings/configuration_fixture_test.go).

package settingscontroller

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/fstest"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	configeditor "github.com/zeokeel/zeokeel/packages/boot/config-editor"
	"github.com/zeokeel/zeokeel/packages/settings/settings"
	"github.com/zeokeel/zeokeel/third_party/loader"
	z "github.com/zeokeel/zeokeel/third_party/schemastery"
)

// defaultProbeSchema is the DSH fixture's probe schema: an ordinary required
// field, a volatile bounded number, a secret string, and a secret inside a
// list.
func defaultProbeSchema() *z.Schema {
	return z.Object(
		z.Field("ordinary", z.String().Required()),
		z.Field("count", z.Number().Min(1).Default(2.0).Volatile()),
		z.Field("token", z.String().Role("secret").Volatile()),
		z.Field("list", z.Array(z.Object(z.Field("name", z.String().Required()), z.Field("token", z.String().Role("secret")))).Volatile()),
	)
}

type probePlugin struct {
	schema *z.Schema
	starts *sync.Map
}

func (*probePlugin) Name() string                        { return "probe" }
func (p *probePlugin) ConfigSchema() cordis.ConfigSchema { return p.schema }
func (p *probePlugin) Activate(_ cordis.Context, value cordis.Value) error {
	config, _ := settings.PlainConfig(value).(map[string]any)
	if p.starts != nil {
		p.starts.Store(config["ordinary"], true)
	}
	return nil
}

type fixture struct {
	t       *testing.T
	home    string
	profile *appboot.ProfileContext
	root    cordis.Context
	forms   *settings.SettingsForms
	editor  *configeditor.ConfigEditor
	starts  sync.Map
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// newFixture boots a two-row profile: `first` carries an ordinary value and a
// secret, `second` only an ordinary value.
func newFixture(t *testing.T) *fixture {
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
		map[string]any{"id": "settings", "name": "cordis:settings"},
		map[string]any{"id": "first", "name": "cordis:probe", "config": map[string]any{"ordinary": "fixed", "token": "private"}},
		map[string]any{"id": "second", "name": "cordis:probe", "config": map[string]any{"ordinary": "second"}},
	}}})
	must(t, os.WriteFile(filepath.Join(bundle, appboot.ProfilePatchFilename), rows, 0o644))
	must(t, os.WriteFile(filepath.Join(dir, "cordis.yml"), []byte("[]\n"), 0o644))
	profile := &appboot.ProfileContext{
		Name: "test", StartedBundles: []string{"test-bundle"}, Dir: dir, PatchPath: filepath.Join(dir, appboot.ProfilePatchFilename),
		InstallAnchor: filepath.Join(home, "package.json"), Cwd: home, Home: home, OverlayPaths: []string{},
		Options: appboot.ProfileOptions{Bundles: fstest.MapFS{}},
	}
	must(t, os.WriteFile(profile.PatchPath, []byte(appboot.ProfilePatchTemplate), 0o644))
	f := &fixture{t: t, home: home, profile: profile}
	f.start()
	return f
}

// start boots the profile on a fresh kernel root.
func (f *fixture) start() {
	t := f.t
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Provide(appboot.ProfileContextKey, f.profile); err != nil {
		t.Fatal(err)
	}
	l, _, err := loader.Start(root, loader.Options{
		BaseDir: f.home,
		Builtins: map[string]registry.Factory{
			"editor":   func() cordis.Plugin { return &configeditor.Plugin{} },
			"settings": func() cordis.Plugin { return &settings.Plugin{} },
			"probe":    func() cordis.Plugin { return &probePlugin{schema: defaultProbeSchema(), starts: &f.starts} },
		},
	})
	must(t, err)
	patches, err := appboot.ReadProfilePatches("test", f.profile, nil)
	must(t, err)
	if _, err := appboot.MountRootInclude(l, filepath.Join(f.profile.Dir, "cordis.yml"), patches); err != nil {
		t.Logf("mount: %v", err)
	}
	root.WhenIdle()
	f.root = root
	f.forms, _ = root.Get(settings.Key)
	f.editor, _ = root.Get(configeditor.Key)
	if f.forms == nil || f.editor == nil {
		t.Fatal("settings or config editor not mounted")
	}
}

// describe reads every namespace, redacted.
func (f *fixture) describe() []settings.SettingsDescriptor {
	f.t.Helper()
	rows, err := f.forms.Describe(settings.SettingsDescribeOptions{RedactSecrets: true})
	must(f.t, err)
	return rows
}

// row returns one described namespace.
func (f *fixture) row(ns string) *settings.SettingsDescriptor {
	f.t.Helper()
	for _, row := range f.describe() {
		if row.NS == ns {
			return &row
		}
	}
	return nil
}
