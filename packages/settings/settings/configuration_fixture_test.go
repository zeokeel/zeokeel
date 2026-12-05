// Port of DSH packages/settings/settings/tests/configuration-fixture.ts: a
// real profile, patch file, Loader, ConfigEditor and Settings rows.

package settings

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	configeditor "github.com/zeokeel/zeokeel/packages/boot/config-editor"
	"github.com/zeokeel/zeokeel/third_party/loader"
	z "github.com/zeokeel/zeokeel/third_party/schemastery"
)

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
	apply  func(ctx cordis.Context, config map[string]any) error
	starts *sync.Map
}

func (*probePlugin) Name() string                        { return "probe" }
func (p *probePlugin) ConfigSchema() cordis.ConfigSchema { return p.schema }
func (p *probePlugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, _ := PlainConfig(value).(map[string]any)
	if p.starts != nil {
		p.starts.Store(config["ordinary"], true)
	}
	if p.apply != nil {
		return p.apply(ctx, config)
	}
	return nil
}

type fixtureOptions struct {
	schema *z.Schema
	apply  func(ctx cordis.Context, config map[string]any) error
}

type fixture struct {
	t       *testing.T
	home    string
	profile *appboot.ProfileContext
	options fixtureOptions
	root    cordis.Context
	forms   *SettingsForms
	editor  *configeditor.ConfigEditor
	starts  sync.Map
}

// started reports whether a probe activated with that `ordinary` value.
func (f *fixture) started(ordinary string) bool {
	_, ok := f.starts.Load(ordinary)
	return ok
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func newFixture(t *testing.T, options fixtureOptions) *fixture {
	t.Helper()
	if options.schema == nil {
		options.schema = defaultProbeSchema()
	}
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
	f := &fixture{t: t, home: home, profile: profile, options: options}
	f.start()
	return f
}

// start boots (or reboots) the profile.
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
			"settings": func() cordis.Plugin { return &Plugin{} },
			"probe": func() cordis.Plugin {
				return &probePlugin{schema: f.options.schema, apply: f.options.apply, starts: &f.starts}
			},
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
	f.forms, _ = root.Get(Key)
	f.editor, _ = root.Get(configeditor.Key)
	if f.forms == nil || f.editor == nil {
		t.Fatal("settings or config editor not mounted")
	}
}

func (f *fixture) stop() {
	must(f.t, f.root.DisposeAll())
}

func (f *fixture) describe(redact bool) []SettingsDescriptor {
	f.t.Helper()
	rows, err := f.forms.Describe(SettingsDescribeOptions{RedactSecrets: redact})
	must(f.t, err)
	return rows
}

func (f *fixture) row(ns string, redact bool) *SettingsDescriptor {
	f.t.Helper()
	for _, row := range f.describe(redact) {
		if row.NS == ns {
			return &row
		}
	}
	return nil
}

func (f *fixture) entry(id string) *loader.Entry {
	for _, entry := range f.editor.Entries() {
		if entry.LocalID() == id {
			return entry
		}
	}
	f.t.Fatalf("no entry %q", id)
	return nil
}

func (f *fixture) read() string {
	data, err := os.ReadFile(f.profile.PatchPath)
	must(f.t, err)
	return string(data)
}

func waitFor(t *testing.T, check func() error) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		err := check()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

var errPending = errors.New("pending")
