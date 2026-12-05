// Port of DSH packages/boot/app-boot/tests/bundle-plugins.spec.ts,
// profile-resolution.spec.ts (the resolution-table cases) and
// profile-resolution-service.spec.ts (the lookup half): real temporary
// installation, profile and node_modules layouts on disk.
//
// Deviation: DSH asserts through Node's ESM/CJS interception
// (`registration.packageDir(name, url)` and `loader.resolveSync`). This build
// has no module loader to intercept, so the assertions are the table and the
// routing decision `PluginPackages.packageOf` consumes.

package appboot

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/third_party/include"
)

// resolutionWorld is one Harness home with an installation tree and a profile.
type resolutionWorld struct {
	t             *testing.T
	root          string
	installDir    string
	installAnchor string
	baseDir       string
	installedStor string
	profileDir    string
}

// newResolutionWorld writes an installation whose `@deepseek-ai/dsh-base`
// bundle depends on `storage`, and an empty profile named `web`.
func newResolutionWorld(t *testing.T) *resolutionWorld {
	t.Helper()
	// Resolution reports realpaths (DSH realpath): anchor the world on the
	// resolved temp root so a symlinked temp dir (macOS /var) compares equal.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &resolutionWorld{t: t, root: root, installDir: filepath.Join(root, "install")}
	w.installAnchor = w.pkg(w.installDir, "@deepseek-ai/dsh", "0.0.0", map[string]any{
		"dependencies": map[string]any{"@deepseek-ai/dsh-base": "*"},
	})
	w.baseDir = filepath.Join(w.installDir, "node_modules", "@deepseek-ai", "dsh-base")
	w.pkg(w.baseDir, "@deepseek-ai/dsh-base", "1.0.0", map[string]any{
		"dependencies": map[string]any{"storage": "*"},
	})
	w.installedStor = filepath.Join(w.installDir, "node_modules", "storage")
	w.pkg(w.installedStor, "storage", "1.0.0", nil)
	w.profileDir = filepath.Join(root, ProfilesDir, "web")
	write(t, filepath.Join(w.profileDir, "package.json"), `{"name":"dsh-profile-web","private":true}`+"\n")
	return w
}

// pkg writes one package and returns its manifest path.
func (w *resolutionWorld) pkg(dir, name, version string, extra map[string]any) string {
	w.t.Helper()
	manifest := map[string]any{"name": name, "version": version, "type": "module"}
	for key, value := range extra {
		manifest[key] = value
	}
	encoded, err := json.Marshal(manifest)
	if err != nil {
		w.t.Fatal(err)
	}
	write(w.t, filepath.Join(dir, "package.json"), string(encoded))
	write(w.t, filepath.Join(dir, "index.js"), "export const marker = 1\n")
	return filepath.Join(dir, "package.json")
}

// layer builds a profile layer inserting one row per name.
func (w *resolutionWorld) layer(packageName, packageDir string, names ...string) ProfileLayer {
	rows := make([]any, len(names))
	for index, name := range names {
		rows[index] = map[string]any{"id": packageName + ":" + string(rune('0'+index)), "name": name}
	}
	return ProfileLayer{PackageName: packageName, PackageDir: packageDir,
		Patches: []include.PatchOptions{{"insert": rows}}}
}

// compute resolves the world with the given layers.
func (w *resolutionWorld) compute(layers []ProfileLayer) *RuntimeResolution {
	w.t.Helper()
	profile := &Profile{
		Name: "web", Dir: w.profileDir, Layers: layers,
		PatchPath: filepath.Join(w.profileDir, ProfilePatchFilename),
	}
	resolution, err := CreateRuntimeResolution(RuntimeResolutionOptions{
		InstallAnchor: w.installAnchor, Profile: profile, Home: w.root,
	})
	if err != nil {
		w.t.Fatal(err)
	}
	return resolution
}

// base is the installation's own bundle layer.
func (w *resolutionWorld) base() ProfileLayer {
	return w.layer("@deepseek-ai/dsh-base", w.baseDir, "storage")
}

// names lists a resolution's entry names in order.
func entryNames(entries []RuntimeResolutionEntry) []string {
	out := make([]string, len(entries))
	for index, entry := range entries {
		out[index] = entry.Name + "@" + entry.Scope
	}
	return out
}

func TestRuntimeResolutionInstallationClosure(t *testing.T) {
	w := newResolutionWorld(t)
	// A peer dependency participates: service definitions are peers of their
	// implementations, never plain dependencies.
	w.pkg(filepath.Join(w.installDir, "node_modules", "definitions"), "definitions", "1.0.0", nil)
	w.pkg(w.baseDir, "@deepseek-ai/dsh-base", "1.0.0", map[string]any{
		"dependencies":         map[string]any{"storage": "*"},
		"peerDependencies":     map[string]any{"definitions": "*"},
		"optionalDependencies": map[string]any{"absent": "*"},
	})
	resolution := w.compute([]ProfileLayer{w.base()})
	got := strings.Join(entryNames(resolution.Entries), ",")
	want := "@deepseek-ai/dsh@installation,@deepseek-ai/dsh-base@installation,storage@installation,definitions@installation"
	if got != want {
		t.Fatalf("entries = %s\nwant %s", got, want)
	}
	// The declarer is the manifest whose dependency edge selected the package.
	for _, entry := range resolution.Entries {
		switch entry.Name {
		case "storage", "definitions":
			if filepath.Base(entry.Declarer) != "package.json" ||
				!strings.Contains(entry.Declarer, "dsh-base") {
				t.Fatalf("%s declarer = %s", entry.Name, entry.Declarer)
			}
		}
	}
	if resolution.ProfileDir != w.profileDir || resolution.ProfilesDir != filepath.Join(w.root, ProfilesDir) {
		t.Fatalf("scope = %q %q", resolution.ProfileDir, resolution.ProfilesDir)
	}
}

func TestRuntimeResolutionProfileScopeAndLocalNames(t *testing.T) {
	w := newResolutionWorld(t)
	// A profile bundle carries its own copy of a package the installation does
	// not supply.
	bundleDir := filepath.Join(w.profileDir, "node_modules", "third-bundle")
	w.pkg(bundleDir, "third-bundle", "5.0.0", map[string]any{
		"dependencies": map[string]any{"private-lib": "*"},
		"dsh":          map[string]any{"bundle": map[string]any{"patch": "./cordis.patch.yml"}},
	})
	w.pkg(filepath.Join(w.profileDir, "node_modules", "private-lib"), "private-lib", "7.0.0", nil)
	// The profile manifest lists installed direct dependencies.
	write(t, filepath.Join(w.profileDir, "package.json"), `{"name":"dsh-profile-web","private":true,`+
		`"dependencies":{"third-bundle":"*"}}`+"\n")
	resolution := w.compute([]ProfileLayer{w.base(), w.layer("third-bundle", bundleDir, "private-lib")})
	if got := strings.Join(entryNames(resolution.Entries), ","); got !=
		"@deepseek-ai/dsh@installation,@deepseek-ai/dsh-base@installation,storage@installation,private-lib@profile" {
		t.Fatalf("entries = %s", got)
	}
	if strings.Join(resolution.LocalPackageNames, ",") != "third-bundle" {
		t.Fatalf("local names = %v", resolution.LocalPackageNames)
	}
	// A layer's own package name is not a package its layer carries.
	for _, entry := range resolution.Entries {
		if entry.Name == "third-bundle" {
			t.Fatalf("bundle listed as a package: %+v", entry)
		}
	}
}

func TestBundlePluginBindingsAndConflictWarnings(t *testing.T) {
	w := newResolutionWorld(t)
	own := filepath.Join(w.profileDir, "node_modules", "own-bundle")
	w.pkg(own, "own-bundle", "5.0.0", map[string]any{"dependencies": map[string]any{"storage": "2.0.0"}})
	ownStorage := filepath.Join(own, "node_modules", "storage")
	w.pkg(ownStorage, "storage", "2.0.0", nil)
	shared := filepath.Join(w.profileDir, "node_modules", "shared-bundle")
	w.pkg(shared, "shared-bundle", "5.0.0", map[string]any{"dependencies": map[string]any{"storage": "^1.0.0"}})
	if err := os.MkdirAll(filepath.Join(shared, "node_modules"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(w.installedStor, filepath.Join(shared, "node_modules", "storage")); err != nil {
		t.Fatal(err)
	}

	t.Run("first layer binds and a later other-range layer warns", func(t *testing.T) {
		resolution := w.compute([]ProfileLayer{w.base(), w.layer("own-bundle", own, "storage")})
		if len(resolution.BundlePlugins) != 1 || resolution.BundlePlugins[0].Name != "storage" ||
			resolution.BundlePlugins[0].BundleDir != w.baseDir {
			t.Fatalf("bindings = %+v", resolution.BundlePlugins)
		}
		want := `bundle "own-bundle" resolves plugin "storage" to ` + ownStorage +
			` (version 2.0.0), but bundle "@deepseek-ai/dsh-base" already resolved it to ` +
			w.installedStor + ` (version 1.0.0); every "storage" row loads ` + w.installedStor
		if len(resolution.BundlePluginWarnings) != 1 || resolution.BundlePluginWarnings[0] != want {
			t.Fatalf("warnings = %#v", resolution.BundlePluginWarnings)
		}
		if got := ReportBundlePluginWarnings("dsh", resolution); got != "dsh: warning: "+want+"\n" {
			t.Fatalf("report = %q", got)
		}
	})

	t.Run("a same-range layer reaching the same real directory does not warn", func(t *testing.T) {
		resolution := w.compute([]ProfileLayer{w.base(), w.layer("shared-bundle", shared, "storage")})
		if len(resolution.BundlePluginWarnings) != 0 {
			t.Fatalf("warnings = %#v", resolution.BundlePluginWarnings)
		}
	})

	t.Run("layer order decides, whichever bundle the installation supplies", func(t *testing.T) {
		resolution := w.compute([]ProfileLayer{w.layer("own-bundle", own, "storage"), w.base()})
		if len(resolution.BundlePlugins) != 1 || resolution.BundlePlugins[0].BundleDir != own {
			t.Fatalf("bindings = %+v", resolution.BundlePlugins)
		}
		if len(resolution.BundlePluginWarnings) != 1 ||
			!strings.Contains(resolution.BundlePluginWarnings[0], `bundle "@deepseek-ai/dsh-base" resolves plugin "storage"`) {
			t.Fatalf("warnings = %#v", resolution.BundlePluginWarnings)
		}
	})
}

func TestInsertedPackageNames(t *testing.T) {
	insert := func(rows ...any) []include.PatchOptions {
		return []include.PatchOptions{{"insert": rows}}
	}
	for _, c := range []struct {
		title   string
		patches []include.PatchOptions
		want    []string
	}{
		{"a row named by a bare package", insert(map[string]any{"id": "a", "name": "plain"}), []string{"plain"}},
		{"a row named by a scoped package", insert(map[string]any{"id": "a", "name": "@scope/pkg"}), []string{"@scope/pkg"}},
		{"a row named by a package subpath", insert(map[string]any{"id": "a", "name": "@scope/pkg/feature"}), []string{"@scope/pkg"}},
		{"a Loader builtin", insert(map[string]any{"id": "a", "name": "cordis:group"}), nil},
		{"a Node builtin", insert(map[string]any{"id": "a", "name": "fs"}), nil},
		{"a relative path", insert(map[string]any{"id": "a", "name": "./plain"}), nil},
		{"a package import specifier", insert(map[string]any{"id": "a", "name": "#plain"}), nil},
		{"an absolute path", insert(map[string]any{"id": "a", "name": "/tmp/local.mjs"}), nil},
		{"rows whose name is missing or not a string", insert(
			map[string]any{"id": "a"}, map[string]any{"id": "b", "name": 123},
			map[string]any{"id": "c", "name": true}, map[string]any{"id": "d", "name": []any{"plain"}},
		), nil},
		{"the rows of an inserted group", insert(map[string]any{
			"id": "g", "name": "cordis:group", "group": true,
			"config": []any{
				map[string]any{"id": "a", "name": "plain"},
				map[string]any{"id": "h", "name": "cordis:group", "group": true, "config": []any{
					map[string]any{"id": "b", "name": "inner"},
				}},
			},
		}), []string{"plain", "inner"}},
		{"rows inserted into an existing group", []include.PatchOptions{{"id": "existing", "insert": []any{
			map[string]any{"id": "a", "name": "plain"},
		}}}, []string{"plain"}},
		{"a patch that targets a row by id and states its name", []include.PatchOptions{{"id": "a", "name": "plain"}}, nil},
		{"the rows an inserted row lists under config.plugins", insert(map[string]any{
			"id": "preset", "name": "absent", "config": map[string]any{"id": "standard", "plugins": []any{
				map[string]any{"id": "a", "name": "plain"},
				map[string]any{"id": "g", "name": "cordis:group", "group": true, "config": []any{
					map[string]any{"id": "b", "name": "inner"},
				}},
				map[string]any{"id": "nested", "name": "absent", "config": map[string]any{"plugins": []any{
					map[string]any{"id": "c", "name": "@scope/pkg/feature"},
				}}},
			}},
		}), []string{"absent", "plain", "inner", "@scope/pkg"}},
		{"a plugins list whose members are not rows", insert(map[string]any{
			"id": "preset", "name": "absent", "config": map[string]any{"plugins": []any{
				nil, "plain", 7.0, []any{"plain"}, map[string]any{"id": "a"},
				map[string]any{"id": "b", "name": 123}, map[string]any{"id": "c", "name": "inner"},
			}},
		}), []string{"absent", "inner"}},
		{"configurations that hold no plugins list", insert(
			map[string]any{"id": "a", "name": "absent", "config": map[string]any{"plugins": map[string]any{"id": "b", "name": "plain"}}},
			map[string]any{"id": "c", "name": "absent", "config": map[string]any{"plugins": "plain"}},
			map[string]any{"id": "d", "name": "absent", "config": "plain"},
			map[string]any{"id": "e", "name": "absent", "config": nil},
			map[string]any{"id": "f", "name": "absent", "config": map[string]any{"rows": []any{map[string]any{"id": "g", "name": "plain"}}}},
		), []string{"absent"}},
		// DSH collects the group carrier's own package name too; the bundle
		// binding then drops it because no bundle declares it.
		{"the rows of a group named without the group marker", insert(
			map[string]any{"id": "g", "name": "cordis:group", "config": []any{map[string]any{"id": "a", "name": "plain"}}},
			map[string]any{"id": "h", "name": "@deepseek-ai/cordis-plugin-group", "config": []any{map[string]any{"id": "b", "name": "inner"}}},
		), []string{"plain", "@deepseek-ai/cordis-plugin-group", "inner"}},
		{"a disabled row", insert(map[string]any{"id": "a", "name": "plain", "disabled": true}), []string{"plain"}},
		{"the same name in several rows and patches", []include.PatchOptions{
			{"insert": []any{map[string]any{"id": "a", "name": "plain"}, map[string]any{"id": "b", "name": "plain"}}},
			{"insert": []any{map[string]any{"id": "c", "name": "plain/feature"}}},
		}, []string{"plain"}},
		{"a patch with no insert list", []include.PatchOptions{{"id": "a", "disabled": true}}, nil},
	} {
		got := strings.Join(insertedPackageNames(c.patches), ",")
		if got != strings.Join(c.want, ",") {
			t.Errorf("%s: %q, want %q", c.title, got, strings.Join(c.want, ","))
		}
	}
}

func TestPackageDirForRoutesRowsToTheirBundle(t *testing.T) {
	w := newResolutionWorld(t)
	// The base bundle declares a dependency the installation does not hold; the
	// profile holds a copy.
	w.pkg(w.baseDir, "@deepseek-ai/dsh-base", "1.0.0", map[string]any{
		"dependencies": map[string]any{"storage": "*", "extra-plugin": "*"},
	})
	found := filepath.Join(w.profileDir, "node_modules", "extra-plugin")
	w.pkg(found, "extra-plugin", "7.0.0", nil)
	pkg := func(name string, resolution *RuntimeResolution) (string, bool) {
		return resolution.PackageDirFor(name, w.profileDir)
	}
	resolution := w.compute([]ProfileLayer{w.base()})
	if resolution.BundlePlugins[0].Name != "storage" || resolution.BundlePlugins[0].BundleDir != w.baseDir {
		t.Fatalf("bindings = %+v", resolution.BundlePlugins)
	}
	// A bound row resolves from its bundle's own directory.
	if dir, ok := pkg("storage", resolution); !ok || dir != w.installedStor {
		t.Fatalf("storage = %q %v", dir, ok)
	}
	// The rows of a bundle that does not declare the package are not bound:
	// the profile's own node_modules answers.
	layerFree := resolution.withoutBindings()
	if dir, ok := pkg("extra-plugin", layerFree); !ok || dir != found {
		t.Fatalf("unbound extra-plugin = %q %v", dir, ok)
	}
}

// withoutBindings is the same table without its bundle plugins: it routes
// every request as a resolution without bindings does.
func (r *RuntimeResolution) withoutBindings() *RuntimeResolution {
	copied := *r
	copied.BundlePlugins = nil
	copied.BundlePluginWarnings = nil
	return &copied
}

func TestPackageDirForProfileLocalAndFallback(t *testing.T) {
	w := newResolutionWorld(t)
	// A profile-local package is installed in the profile's own node_modules.
	localCopy := filepath.Join(w.profileDir, "node_modules", "local-lib")
	w.pkg(localCopy, "local-lib", "3.0.0", nil)
	write(t, filepath.Join(w.profileDir, "package.json"),
		`{"name":"dsh-profile-web","private":true,"dependencies":{"local-lib":"*"}}`+"\n")
	resolution := w.compute([]ProfileLayer{w.base()})
	if dir, ok := resolution.PackageDirFor("local-lib", w.profileDir); !ok || dir != localCopy {
		t.Fatalf("local = %q %v", dir, ok)
	}
	// A name bound to a bundle resolves from that bundle even when a
	// profile-local copy exists for it.
	w.pkg(filepath.Join(w.profileDir, "node_modules", "storage"), "storage", "3.0.0", nil)
	if dir, ok := resolution.PackageDirFor("storage", w.profileDir); !ok || dir != w.installedStor {
		t.Fatalf("bound = %q %v", dir, ok)
	}
	// A name the table does not carry resolves through Node's lookup above the
	// profile's parent, not from the installation.
	outside := filepath.Join(w.root, "node_modules", "other-plugin")
	w.pkg(outside, "other-plugin", "1.0.0", nil)
	if dir, ok := resolution.PackageDirFor("other-plugin", w.profileDir); !ok || dir != outside {
		t.Fatalf("fallback = %q %v", dir, ok)
	}
	// A missing package is absent rather than invented.
	if dir, ok := resolution.PackageDirFor("nothing-here", w.profileDir); ok {
		t.Fatalf("missing = %q", dir)
	}
}

func TestLinkedProfileRoots(t *testing.T) {
	w := newResolutionWorld(t)
	target := filepath.Join(w.root, "work", "linked")
	w.pkg(target, "linked", "4.0.0", nil)
	if err := os.MkdirAll(filepath.Join(w.profileDir, "node_modules"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(w.profileDir, "node_modules", "linked")); err != nil {
		t.Fatal(err)
	}
	resolution := w.compute([]ProfileLayer{w.base()})
	if len(resolution.LinkedRoots) != 1 || resolution.LinkedRoots[0].Name != "linked" ||
		resolution.LinkedRoots[0].RealPath != target {
		t.Fatalf("linked roots = %+v", resolution.LinkedRoots)
	}
	// An importer below the link is a linked-layer importer, and the request a
	// row of the config tree makes for the link's name answers the link.
	if _, kind, _ := resolution.layerFor(target); kind != layerLinked {
		t.Fatalf("layer kind = %v", kind)
	}
	if dir, ok := resolution.PackageDirFor("linked", w.profileDir); !ok ||
		dir != filepath.Join(w.profileDir, "node_modules", "linked") {
		t.Fatalf("linked = %q %v", dir, ok)
	}
}

func TestResolveBundleDirAndFailureWording(t *testing.T) {
	w := newResolutionWorld(t)
	dir, err := ResolveBundleDir("dsh", "@deepseek-ai/dsh-base", w.installAnchor, w.profileDir)
	if err != nil || dir != w.baseDir {
		t.Fatalf("%q %v", dir, err)
	}
	// The profile directory is the second anchor.
	profileBundle := filepath.Join(w.profileDir, "node_modules", "extra")
	w.pkg(profileBundle, "extra", "1.0.0", nil)
	if dir, err := ResolveBundleDir("dsh", "extra", w.installAnchor, w.profileDir); err != nil || dir != profileBundle {
		t.Fatalf("profile anchor: %q %v", dir, err)
	}
	_, err = ResolveBundleDir("dsh", "absent", w.installAnchor, w.profileDir)
	want := `dsh: cannot resolve profile bundle "absent" from the dsh installation or ` + w.profileDir +
		`; run 'dsh plugin --profile web install' if its dependency is not installed`
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v", err)
	}
}

func TestPluginPackagesConsultsTheResolution(t *testing.T) {
	w := newResolutionWorld(t)
	resolution := w.compute([]ProfileLayer{w.base()})
	// A profile-local copy would answer the legacy chain; the resolution
	// answers with the bundle the row is bound to.
	packages := NewPluginPackages(w.profileDir, ProfileOptions{})
	packages.UseResolution(resolution)
	pkg, ok := packages.PackageOf("storage", fileURL(w.profileDir)+"/")
	if !ok || pkg.Dir != w.installedStor || pkg.Version != "1.0.0" {
		t.Fatalf("package = %+v %v", pkg, ok)
	}
	if _, ok := packages.PackageOf("./relative.mjs", fileURL(w.profileDir)+"/"); ok {
		t.Fatal("a relative specifier selected a package")
	}
}

// TestCreateRuntimeResolutionWithoutAnInstallationTree covers this build's own
// launch: the installation anchor is the embedded bundle tree, so no on-disk
// installation packages exist and profile-scope packages still resolve.
func TestCreateRuntimeResolutionWithoutAnInstallationTree(t *testing.T) {
	w := newResolutionWorld(t)
	bundleDir := filepath.Join(w.profileDir, "node_modules", "third-bundle")
	w.pkg(bundleDir, "third-bundle", "5.0.0", map[string]any{
		"dependencies": map[string]any{"private-lib": "*"},
	})
	w.pkg(filepath.Join(w.profileDir, "node_modules", "private-lib"), "private-lib", "7.0.0", nil)
	resolution, err := CreateRuntimeResolution(RuntimeResolutionOptions{
		InstallAnchor: "embedded:dist/bundles", Home: w.root,
		Profile: &Profile{Name: "web", Dir: w.profileDir,
			Layers: []ProfileLayer{w.layer("third-bundle", bundleDir, "private-lib")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(entryNames(resolution.Entries), ","); got != "private-lib@profile" {
		t.Fatalf("entries = %s", got)
	}
}

// TestReadProfilePluginsInventoryPort reads a real profile's dependency
// inventory: installed versions, bundle declarations, and the active bundle
// list, all without evaluating plugin code (DSH `readProfilePlugins`).
func TestReadProfilePluginsInventory(t *testing.T) {
	w := newResolutionWorld(t)
	write(t, filepath.Join(w.profileDir, "package.json"), `{"name":"dsh-profile-web","private":true,`+
		`"dependencies":{"third-bundle":"*","plain-lib":"^2.0.0","absent-lib":"^3.0.0"},`+
		`"dsh":{"profile":{"bundles":["third-bundle","absent-bundle"]}}}`+"\n")
	bundleDir := filepath.Join(w.profileDir, "node_modules", "third-bundle")
	w.pkg(bundleDir, "third-bundle", "5.0.0", map[string]any{
		"dsh": map[string]any{"bundle": map[string]any{"patch": "./cordis.patch.yml"}},
	})
	w.pkg(filepath.Join(w.profileDir, "node_modules", "plain-lib"), "plain-lib", "2.1.0", nil)
	inventory, err := ReadProfilePlugins(ProfilePluginLocation{
		BinName: "dsh", ProfileDir: w.profileDir, InstallAnchor: w.installAnchor,
	})
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, dependency := range inventory.Dependencies {
		got = append(got, fmt.Sprintf("%s@%s bundle=%v enabled=%v",
			dependency.Name, dependency.Version, dependency.Bundle, dependency.Enabled))
	}
	want := "third-bundle@5.0.0 bundle=true enabled=true,plain-lib@2.1.0 bundle=false enabled=false,absent-lib@^3.0.0 bundle=false enabled=false"
	if strings.Join(got, ",") != want {
		t.Fatalf("dependencies = %s\nwant %s", strings.Join(got, ","), want)
	}
	// An unreadable installed manifest leaves the dependency listed at its spec.
	write(t, filepath.Join(w.profileDir, "node_modules", "plain-lib", "package.json"), "{ not json")
	inventory, err = ReadProfilePlugins(ProfilePluginLocation{
		BinName: "dsh", ProfileDir: w.profileDir, InstallAnchor: w.installAnchor,
	})
	if err != nil {
		t.Fatal(err)
	}
	if inventory.Dependencies[1].Version != "^2.0.0" {
		t.Fatalf("unreadable install = %+v", inventory.Dependencies[1])
	}
}

// TestWriteProfileBundlesKeepsOtherMetadata pins the manifest write shape.
func TestWriteProfileBundlesKeepsOtherMetadata(t *testing.T) {
	w := newResolutionWorld(t)
	write(t, filepath.Join(w.profileDir, "package.json"),
		`{"name":"dsh-profile-web","private":true,"dependencies":{"a":"*"},"dsh":{"profile":{"bundles":[]}}}`+"\n")
	manifest, err := ReadProfileManifest("dsh", w.profileDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := WriteProfileBundles(w.profileDir, manifest, []string{"a"}); err != nil {
		t.Fatal(err)
	}
	reread, err := ReadProfileManifest("dsh", w.profileDir)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(reread.Bundles(), ","); got != "a" {
		t.Fatalf("bundles = %q", got)
	}
	if dependencies, _ := reread["dependencies"].(map[string]any); dependencies["a"] != "*" {
		t.Fatalf("manifest = %#v", reread)
	}
	if reread["private"] != true {
		t.Fatalf("manifest = %#v", reread)
	}
}
