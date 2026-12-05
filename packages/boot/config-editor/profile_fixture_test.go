// Port of DSH packages/boot/config-editor/tests/profile-fixture.ts: a real
// profile directory, root Include, Loader, and ConfigEditor, with probe
// plugins for rows.

package configeditor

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
	"github.com/zeokeel/zeokeel/third_party/loader"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// probe is the module name of the probe row plugin: its schema rejects a
// config that sets `invalid`, and its start fails with a config's `fail` text.
const probe = "cordis:probe"

// waiting is the module name of a row plugin that waits for a service no
// plugin provides.
const waiting = "cordis:waiting"

// template is the profile patch of a new profile.
const template = appboot.ProfilePatchTemplate

// header is the header comment of template.
var header = strings.TrimSuffix(template, "[]\n")

type probeSchema struct{}

func (probeSchema) Validate(value cordis.Value) (cordis.Value, error) {
	if m, ok := value.(map[string]any); ok {
		if _, bad := m["invalid"]; bad {
			return nil, errors.New("invalid is not a probe field")
		}
	}
	if value == nil {
		return map[string]any{}, nil
	}
	return value, nil
}

func (probeSchema) Merge(base cordis.Value, _ []cordis.Value) cordis.Value { return base }

// plainConfig renders a row config for a comparison: a YAML row's config is an
// ordered session-format object (D12), the same members either way.
func plainConfig(value any) any {
	switch typed := value.(type) {
	case *sf.Object:
		if typed == nil {
			return nil
		}
		out := make(map[string]any, typed.Len())
		typed.Range(func(key string, item sf.Value) bool {
			out[key] = plainConfig(item)
			return true
		})
		return out
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = plainConfig(item)
		}
		return out
	}
	return value
}

type probePlugin struct{ starts *startLog }

func (*probePlugin) Name() string                      { return "probe" }
func (*probePlugin) ConfigSchema() cordis.ConfigSchema { return probeSchema{} }
func (p *probePlugin) Activate(_ cordis.Context, value cordis.Value) error {
	// The row config arrives as an ordered session-format object when the patch
	// file is YAML (D12); read the same members either way.
	config, _ := sf.Members(value)
	if fail, ok := config["fail"].(string); ok {
		return errors.New(fail)
	}
	p.starts.add(config)
	return nil
}

type waitingPlugin struct{}

func (waitingPlugin) Name() string                                { return "waiting" }
func (waitingPlugin) Inject() []string                            { return []string{"absentService"} }
func (waitingPlugin) Activate(cordis.Context, cordis.Value) error { return nil }

type startLog struct {
	mu   sync.Mutex
	list []map[string]any
}

func (s *startLog) add(config map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.list = append(s.list, config)
}

func (s *startLog) json() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, _ := json.Marshal(s.list)
	if s.list == nil {
		return "[]"
	}
	return string(data)
}

type fixture struct {
	t       *testing.T
	root    cordis.Context
	profile *appboot.ProfileContext
	editor  *ConfigEditor
	starts  *startLog
}

type fixtureOptions struct {
	bundle []map[string]any
	patch  *string
	home   *string
}

func ptr(s string) *string { return &s }

func editorProfile(t *testing.T, options fixtureOptions) *fixture {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, "profile")
	if err := appboot.InitProfile(dir, []string{"test-bundle"}); err != nil {
		t.Fatal(err)
	}
	bundle := filepath.Join(dir, "node_modules", "test-bundle")
	must(t, os.MkdirAll(bundle, 0o755))
	must(t, os.WriteFile(filepath.Join(home, "package.json"), []byte(`{"name":"test-installation"}`+"\n"), 0o644))
	must(t, os.WriteFile(filepath.Join(bundle, "package.json"), []byte(`{"name":"test-bundle","version":"1.0.0","dsh":{"bundle":{"patch":"cordis.patch.yml"}}}`), 0o644))
	rows := options.bundle
	if rows == nil {
		rows = []map[string]any{}
	}
	bundlePatch, _ := json.Marshal([]any{map[string]any{"insert": rows}})
	must(t, os.WriteFile(filepath.Join(bundle, appboot.ProfilePatchFilename), bundlePatch, 0o644))
	must(t, os.WriteFile(filepath.Join(dir, "cordis.yml"), []byte("[]\n"), 0o644))
	profile := &appboot.ProfileContext{
		Name: "test", StartedBundles: []string{"test-bundle"}, Dir: dir, PatchPath: filepath.Join(dir, appboot.ProfilePatchFilename),
		InstallAnchor: filepath.Join(home, "package.json"), Cwd: home, Home: home, OverlayPaths: []string{},
		Options: appboot.ProfileOptions{Bundles: fstest.MapFS{}},
	}
	patch := template
	if options.patch != nil {
		patch = *options.patch
	}
	must(t, os.WriteFile(profile.PatchPath, []byte(patch), 0o644))
	if options.home != nil {
		must(t, os.WriteFile(filepath.Join(home, appboot.ProfilePatchFilename), []byte(*options.home), 0o644))
	}
	starts := &startLog{}
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Provide(appboot.ProfileContextKey, profile); err != nil {
		t.Fatal(err)
	}
	l, _, err := loader.Start(root, loader.Options{
		BaseDir: home,
		Builtins: map[string]registry.Factory{
			"probe":   func() cordis.Plugin { return &probePlugin{starts: starts} },
			"waiting": func() cordis.Plugin { return waitingPlugin{} },
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	fiber, err := root.Plugin(&Plugin{}, nil)
	if err != nil || fiber.State() != cordis.Active {
		t.Fatalf("config editor: %v", err)
	}
	patches, err := appboot.ReadProfilePatches("test", profile, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := appboot.MountRootInclude(l, filepath.Join(dir, "cordis.yml"), patches); err != nil {
		t.Logf("mount: %v", err)
	}
	root.WhenIdle()
	editor, _ := root.Get(Key)
	return &fixture{t: t, root: root, profile: profile, editor: editor, starts: starts}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) row(id string) *loader.Entry {
	for _, entry := range f.editor.Entries() {
		if entry.LocalID() == id {
			return entry
		}
	}
	f.t.Fatalf("no row %q", id)
	return nil
}

func (f *fixture) ids() []string {
	out := []string{}
	for _, entry := range f.editor.Entries() {
		out = append(out, entry.LocalID())
	}
	return out
}

func (f *fixture) read() string {
	data, err := os.ReadFile(f.profile.PatchPath)
	if err != nil {
		f.t.Fatal(err)
	}
	return string(data)
}

func (f *fixture) warnings() []string {
	var out []string
	for _, record := range f.root.Logger().Service().Records() {
		if record.Level == cordis.LogWarn {
			data, _ := json.Marshal(record.Fields)
			out = append(out, record.Message+" "+string(data))
		}
	}
	return out
}
