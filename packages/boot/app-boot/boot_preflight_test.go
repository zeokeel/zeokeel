// Boot-path compatibility admission: the launcher-side half of
// `prepareProfilePatches` (DSH `mountRootInclude` runs it before the root
// Include imports anything).
//
// The DSH spec observes which plugin modules were imported; this build links
// plugins at compile time, so the assertions are the admission decision as the
// Loader sees it (a denied row never activates), the mounted patch shape, and
// DSH's denial wording.

package appboot

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/third_party/include"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// admissionFixture is a temporary profile directory plus the plugin set a
// boot of it resolves.
type admissionFixture struct {
	t       *testing.T
	dir     string
	config  string
	plugins map[string]*testPlugin
}

func newAdmissionFixture(t *testing.T) *admissionFixture {
	t.Helper()
	dir := t.TempDir()
	f := &admissionFixture{t: t, dir: dir, plugins: map[string]*testPlugin{
		"allowed-plugin": {name: "allowed-plugin"},
		"denied-plugin":  {name: "denied-plugin"},
	}}
	f.config = write(t, filepath.Join(dir, "cordis.yml"), "[]\n")
	return f
}

// plugin writes one installed plugin package whose `peerDependencies` gate it.
func (f *admissionFixture) plugin(name, peer string) {
	f.t.Helper()
	manifest := map[string]any{"name": name, "version": "1.0.0", "type": "module", "exports": "./index.mjs"}
	if peer != "" {
		manifest["peerDependencies"] = map[string]any{"@deepseek-ai/dsh-test": peer}
	}
	write(f.t, filepath.Join(f.dir, "node_modules", name, "package.json"), mustJSON(f.t, manifest))
	write(f.t, filepath.Join(f.dir, "node_modules", name, "index.mjs"), "export function apply() {}\n")
}

func mustJSON(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

// boot boots the fixture with its own profile context and captures stderr,
// where composition-stage diagnostics go.
func (f *admissionFixture) boot(patches []include.PatchOptions) (*App, error, string) {
	f.t.Helper()
	context := &ProfileContext{
		Name: "admission", Dir: f.dir, PatchPath: filepath.Join(f.dir, ProfilePatchFilename),
		InstallAnchor: filepath.Join(f.dir, "package.json"), Cwd: f.dir, Home: f.dir,
	}
	var app *App
	var err error
	stderr := captureFile(f.t, func() {
		app, err = Boot("bin", f.config, BootOptions{
			Patches: patches,
			Lookup:  lookupOf(f.plugins),
			Home:    f.dir,
			Prepare: func(ctx cordis.Context) error {
				_, provideErr := ctx.Provide(ProfileContextKey, context)
				return provideErr
			},
		})
	})
	if app != nil {
		f.t.Cleanup(func() { _ = app.Dispose() })
	}
	return app, err, stderr
}

// captureFile runs fn while capturing os.Stderr.
func captureFile(t *testing.T, fn func()) string {
	t.Helper()
	original := os.Stderr
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = writer
	done := make(chan string, 1)
	go func() {
		data, _ := io.ReadAll(reader)
		done <- string(data)
	}()
	defer func() { os.Stderr = original }()
	fn()
	_ = writer.Close()
	os.Stderr = original
	text := <-done
	_ = reader.Close()
	return text
}

// entryByID finds one Loader entry by its configured id.
func entryByID(t *testing.T, app *App, id string) *loader.Entry {
	t.Helper()
	for _, entry := range app.Loader.Entries() {
		if entry.Options().ID() == id || strings.HasSuffix(entry.Options().ID(), ":"+id) {
			return entry
		}
	}
	t.Fatalf("entry %q not mounted", id)
	return nil
}

// TestBootDeniesAnIncompatibleProfileRow proves the launcher-side admission
// runs on the Boot path: the incompatible row never activates, its sibling
// does, and DSH's denial line reaches stderr.
func TestBootDeniesAnIncompatibleProfileRow(t *testing.T) {
	f := newAdmissionFixture(t)
	f.plugin("allowed-plugin", "")
	f.plugin("denied-plugin", "^9.0.0")
	patches, err := parsePatchList("bin", "inline", `
- insert:
    - id: allowed
      name: allowed-plugin
    - id: denied
      name: denied-plugin
`, "overlay")
	if err != nil {
		t.Fatal(err)
	}
	app, err, stderr := f.boot(patches)
	if err != nil {
		t.Fatal(err)
	}
	denied := entryByID(t, app, "denied")
	if !denied.Disabled() || denied.Fiber() != nil {
		t.Fatalf("denied row mounted: disabled=%v fiber=%v", denied.Disabled(), denied.Fiber())
	}
	allowed := entryByID(t, app, "allowed")
	if allowed.Fiber() == nil || allowed.Fiber().State() != cordis.Active {
		t.Fatalf("compatible sibling did not activate: %+v", allowed.Fiber())
	}
	if !strings.Contains(stderr, `bin: disabling profile plugin row "denied": Plugin denied-plugin@1.0.0 is incompatible with dsh `) ||
		!strings.Contains(stderr, "data loss") {
		t.Fatalf("stderr = %q", stderr)
	}
	// The composition is mounted as one prepared insertion patch over the
	// profile's empty root, as DSH's `prepareProfilePatches` returns it.
	config, _ := loader.AsMap(app.Include.Config())
	list, _ := loader.AsSlice(config["patches"])
	if len(list) != 1 {
		t.Fatalf("include patches = %#v", config["patches"])
	}
	patch, _ := loader.AsMap(list[0])
	if _, ok := loader.AsSlice(patch["insert"]); !ok {
		t.Fatalf("prepared patch = %#v", patch)
	}
}

// TestBootDeniesAnIncludeReachingAnIncompatiblePlugin covers the native
// Include walk at the same entry point: the Include row is denied as a whole,
// because its file is never rewritten.
func TestBootDeniesAnIncludeReachingAnIncompatiblePlugin(t *testing.T) {
	f := newAdmissionFixture(t)
	f.plugin("allowed-plugin", "")
	f.plugin("denied-plugin", "^9.0.0")
	write(t, filepath.Join(f.dir, "extra.yml"), `
- id: denied
  name: denied-plugin
`)
	patches, err := parsePatchList("bin", "inline", `
- insert:
    - id: extra
      name: cordis:include
      config:
        path: ./extra.yml
`, "overlay")
	if err != nil {
		t.Fatal(err)
	}
	app, err, stderr := f.boot(patches)
	if err != nil {
		t.Fatal(err)
	}
	extra := entryByID(t, app, "extra")
	if !extra.Disabled() {
		t.Fatal("an Include reaching an incompatible plugin was admitted")
	}
	if !strings.Contains(stderr, "reaches an incompatible plugin, and that file is never rewritten") {
		t.Fatalf("stderr = %q", stderr)
	}
}

// TestPrepareProfilePatchesComposesOnce pins the patch shape and the
// non-profile passthrough.
func TestPrepareProfilePatchesComposesOnce(t *testing.T) {
	f := newAdmissionFixture(t)
	f.plugin("allowed-plugin", "")
	bundle, err := parsePatchList("bin", "inline", `
- insert:
    - id: a
      name: allowed-plugin
`, "overlay")
	if err != nil {
		t.Fatal(err)
	}
	user, err := parsePatchList("bin", "inline", `
- id: a
  config:
    from: user
`, "overlay")
	if err != nil {
		t.Fatal(err)
	}
	profile := &ProfileContext{Name: "p", Dir: f.dir, Home: f.dir}
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Provide(ProfileContextKey, profile); err != nil {
		t.Fatal(err)
	}
	var prepared []include.PatchOptions
	stderr := captureFile(t, func() {
		var prepareErr error
		prepared, prepareErr = PrepareProfilePatches(root, []include.PatchOptions{bundle[0], user[0]}, fileURL(f.dir)+"/", "bin")
		if prepareErr != nil {
			t.Error(prepareErr)
		}
	})
	if stderr != "" {
		t.Fatalf("stderr = %q", stderr)
	}
	if len(prepared) != 1 {
		t.Fatalf("prepared = %#v", prepared)
	}
	rows, ok := loader.AsSlice(prepared[0]["insert"])
	if !ok || len(rows) != 1 {
		t.Fatalf("prepared = %#v", prepared)
	}
	row, _ := loader.AsMap(rows[0])
	config, _ := loader.AsMap(row["config"])
	if config["from"] != "user" {
		t.Fatalf("row = %#v", row)
	}

	// A context without the profile service keeps its patch layers.
	unrelated := cordis.Root()
	t.Cleanup(func() { _ = unrelated.DisposeAll() })
	same, err := PrepareProfilePatches(unrelated, []include.PatchOptions{bundle[0]}, fileURL(f.dir)+"/", "bin")
	if err != nil || len(same) != 1 || same[0]["insert"] == nil {
		t.Fatalf("non-profile passthrough = %#v %v", same, err)
	}
}

// TestPrepareProfilePatchesRequiresAResolutionBase keeps DSH's error.
func TestPrepareProfilePatchesRequiresAResolutionBase(t *testing.T) {
	f := newAdmissionFixture(t)
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Provide(ProfileContextKey, &ProfileContext{Name: "p", Dir: f.dir}); err != nil {
		t.Fatal(err)
	}
	_, err := PrepareProfilePatches(root, nil, "", "bin")
	if err == nil || err.Error() != "Profile compatibility preflight requires a resolution base" {
		t.Fatalf("err = %v", err)
	}
}
