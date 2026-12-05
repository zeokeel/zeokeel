// Regression: a bundle the installation ships is addressed by an `embedded:`
// marker, never by a directory on the machine.

package appboot

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestPluginPackagesReadsAShippedBundleThroughTheEmbeddedTree covers the shape
// the Windows desktop build reported: the profile's bundle layer (and the
// installation anchor) spell the bundle as `embedded:dist/bundles/<name>`, so a
// package lookup handed that marker must read the embedded copy instead of
// opening `embedded:dist/bundles` as a path — which fails with EINVAL on
// Windows and "cannot find the path" elsewhere.
func TestPluginPackagesReadsAShippedBundleThroughTheEmbeddedTree(t *testing.T) {
	const name = "@deepseek-ai/dsh-acp-app"
	profileDir := t.TempDir()
	packages := NewPluginPackages(profileDir, ProfileOptions{})
	packages.UseResolution(&RuntimeResolution{
		ProfileDir: profileDir,
		Entries:    []RuntimeResolutionEntry{{Name: name, PackageDir: "embedded:dist/bundles/" + name}},
	})
	pkg, ok := packages.PackageOf(name, fileURL(profileDir)+"/")
	if !ok || pkg == nil {
		t.Fatalf("package = %v %v", pkg, ok)
	}
	if pkg.Name != name || pkg.Version == "" {
		t.Fatalf("identity = %q %q", pkg.Name, pkg.Version)
	}
	if pkg.ManifestPath != "embedded:dist/bundles/"+name+"/package.json" {
		t.Fatalf("manifest path = %q", pkg.ManifestPath)
	}
	// The package's own files still read, through the embedded tree.
	if data, err := pkg.readFile("package.json"); err != nil || len(data) == 0 {
		t.Fatalf("readFile = %d bytes, %v", len(data), err)
	}
	if entries, err := pkg.readDir("."); err != nil || len(entries) == 0 {
		t.Fatalf("readDir = %d entries, %v", len(entries), err)
	}
	// Metadata reads icons and locale through the same accessors.
	if meta := packages.MetaOf(name, fileURL(profileDir)+"/"); meta == nil || meta.Error != "" {
		t.Fatalf("meta = %+v", meta)
	}
}

// TestEmbeddedTreePathRejectsTraversal pins the marker parser: only this
// build's two embedded trees, and only inside them.
func TestEmbeddedTreePathRejectsTraversal(t *testing.T) {
	cases := map[string]string{
		"embedded:dist/bundles/@x/y":      "dist/bundles\x00@x/y",
		"embedded:dist/packages/plain":    "dist/packages\x00plain",
		"embedded:dist/bundles":           "",
		"embedded:dist/bundles/":          "",
		"embedded:dist/bundles/../escape": "",
		"embedded:dist/bundles/a/../../x": "",
		"embedded:dist/other/pkg":         "",
		"embedded:":                       "",
		"/home/someone/node_modules/pkg":  "",
	}
	for dir, want := range cases {
		tree, name, ok := embeddedTreePath(dir)
		got := ""
		if ok {
			got = tree + "\x00" + name
		}
		if got != want {
			t.Fatalf("%q = %q %v, want %q", dir, tree, ok, want)
		}
	}
}

// TestPluginPackagesJoinsAShippedBundleTheWayWindowsSpellsIt is the second
// half of the same platform fact: a Windows build hands the root back through
// `filepath.Join`, so the marker carries backslashes
// (`embedded:dist\\bundles\\<name>`). The parser accepts both separators, so
// the same lookup succeeds whichever platform spelled the root.
func TestPluginPackagesJoinsAShippedBundleTheWayWindowsSpellsIt(t *testing.T) {
	const name = "@deepseek-ai/dsh-acp-app"
	root := filepath.Join("embedded:dist/bundles", name)
	profileDir := t.TempDir()
	packages := NewPluginPackages(profileDir, ProfileOptions{})
	packages.UseResolution(&RuntimeResolution{
		ProfileDir: profileDir,
		Entries:    []RuntimeResolutionEntry{{Name: name, PackageDir: root}},
	})
	pkg, ok := packages.PackageOf(name, fileURL(profileDir)+"/")
	if !ok || pkg == nil || pkg.Name != name || pkg.Version == "" {
		t.Fatalf("package = %+v %v", pkg, ok)
	}
}

// TestEveryPathLookupRefusesAMarker pins the single predicate every path-based
// lookup asks before touching the filesystem: a location this build
// materializes is never handed to os.Stat/os.ReadFile, whichever spelling
// Windows produced.
func TestEveryPathLookupRefusesAMarker(t *testing.T) {
	for _, marker := range []string{
		"embedded:dist/bundles/@deepseek-ai/dsh-web-app",
		"embedded:dist\\bundles\\@deepseek-ai\\dsh-web-app",
		"embedded:dist/packages/plain",
		"embedded:", // a marker this build no longer reads: still no directory
	} {
		if !namesNoDirectory(marker) {
			t.Fatalf("%q is not recognised as a marker", marker)
		}
	}
	for _, real := range []string{"/home/u/.zeokeel/profiles/web/node_modules/x", "C:\\Users\\u\\x", ""} {
		if namesNoDirectory(real) {
			t.Fatalf("%q was taken for a marker", real)
		}
	}
	// The preflight's upward walk and the `#alias` import both stop at a marker
	// instead of opening it.
	if _, found, err := nearestManifest("embedded:dist/bundles/@x/y"); found || err != nil {
		t.Fatalf("nearestManifest = %v %v", found, err)
	}
}

// TestPackageInStillOpensRealDirectories guards the fallback: a marker this
// build never writes keeps the old path behaviour instead of silently
// resolving to nothing.
func TestPackageInStillOpensRealDirectories(t *testing.T) {
	f := newMetaFixture(t)
	packages := NewPluginPackages("", ProfileOptions{})
	pkg := packages.packageIn(f.dir, "localized")
	if pkg == nil || pkg.Name != "localized" || !strings.HasSuffix(pkg.ManifestPath, "package.json") {
		t.Fatalf("package = %+v", pkg)
	}
	if pkg, ok := packages.PackageOf("localized", ""); ok {
		t.Fatalf("a package outside every lookup root resolved: %+v", pkg)
	}
}
