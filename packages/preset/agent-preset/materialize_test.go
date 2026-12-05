// Go-only: the materialized package directory. The embedded files must land
// under a per-user, content-addressed directory that no other local user can
// write to, verify byte for byte against the published npm package, and be
// resolvable by the `!!js` expression the shipped presets use (HANDOFF §2
// B-1, §7 D3; audit #14).

package agentpreset

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/third_party/loader"
)

// withCacheRoot points the per-user cache directory at a temporary directory
// for one test and restores the process-wide materialization cache.
func withCacheRoot(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", dir)
	t.Setenv("HOME", dir)
	packageState.mu.Lock()
	previous := packageState.root
	packageState.root = ""
	packageState.mu.Unlock()
	t.Cleanup(func() {
		packageState.mu.Lock()
		packageState.root = previous
		packageState.mu.Unlock()
	})
}

func publishedPackage(t *testing.T) string {
	t.Helper()
	dir := filepath.Join("..", "..", "..", "frontend", "node_modules", "@deepseek-ai", "dsh-agent-preset")
	if _, err := os.Stat(filepath.Join(dir, "package.json")); err != nil {
		t.Skipf("frontend/node_modules not installed: %v", err)
	}
	return dir
}

// treeHashes maps every regular file below dir to its SHA-256.
func treeHashes(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		out[filepath.ToSlash(rel)] = hex.EncodeToString(sum[:])
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestMaterializesThePublishedPackageUnderAPrivateCacheDirectory(t *testing.T) {
	cache := t.TempDir()
	withCacheRoot(t, cache)
	root, err := PackageRoot()
	if err != nil {
		t.Fatal(err)
	}
	base, err := userCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(base, "zeokeel", "agent-preset", PackageVersion+"-")
	if !strings.HasPrefix(root, want) || !regexp.MustCompile(`^[0-9a-f]{12}$`).MatchString(strings.TrimPrefix(root, want)) {
		t.Fatalf("materialized %s, want %s<sha12>", root, want)
	}
	info, err := os.Lstat(root)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if info.Mode().Perm() != 0o700 {
			t.Fatalf("directory mode %o, want 700", info.Mode().Perm())
		}
		if !privateToUser(info) {
			t.Fatal("materialized directory is not private to this user")
		}
	}
	// The chain from the cache root down to the version directory is ours.
	for dir := filepath.Dir(root); dir != cache && dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		info, err := os.Lstat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if !privateToUser(info) {
			t.Fatalf("%s is not private to this user", dir)
		}
	}

	// Every file matches the published package, and nothing else is there.
	published := publishedPackage(t)
	wantFiles := map[string]string{}
	for name, hash := range treeHashes(t, filepath.Join(published, "skills")) {
		wantFiles["skills/"+name] = hash
	}
	wantFiles["package.json"] = treeHashes(t, published)["package.json"]
	wantFiles["LICENSE"] = treeHashes(t, published)["LICENSE"]
	gotFiles := treeHashes(t, root)
	if len(gotFiles) != len(wantFiles) {
		t.Fatalf("%d materialized files, want %d", len(gotFiles), len(wantFiles))
	}
	for name, hash := range wantFiles {
		if gotFiles[name] != hash {
			t.Errorf("%s does not match the published package", name)
		}
	}
	var names []string
	for name := range gotFiles {
		names = append(names, name)
	}
	sort.Strings(names)
	if names[0] != "LICENSE" || names[1] != "package.json" || len(names) != 46 {
		t.Fatalf("materialized files %v", names)
	}
}

func TestMaterializedPackageResolvesThroughCreateRequire(t *testing.T) {
	withCacheRoot(t, t.TempDir())
	root, err := PackageRoot()
	if err != nil {
		t.Fatal(err)
	}
	env := loader.DefaultEnv()
	env.BaseURL = "file:///app/profile/"
	value, err := loader.Evaluate(&env, "process.getBuiltinModule('node:path').join(process.getBuiltinModule('node:path').dirname(process.getBuiltinModule('node:module').createRequire(baseUrl).resolve('@deepseek-ai/dsh-agent-preset/package.json')), 'skills')")
	if err != nil {
		t.Fatal(err)
	}
	if value != filepath.Join(root, "skills") {
		t.Fatalf("resolved %v, want %s", value, filepath.Join(root, "skills"))
	}
	// `..` and absolute subpaths stay refused: the materialized package is the
	// only thing the loader may resolve to.
	for _, specifier := range []string{
		PackageName + "/../package.json",
		PackageName + "/skills/../../package.json",
		PackageName + "/" + filepath.Join(filepath.Dir(root), "package.json"),
		PackageName + "/" + root,
		PackageName,
	} {
		if _, err := loader.ResolveRegisteredPackage(specifier, ""); err == nil {
			t.Fatalf("%q resolved", specifier)
		}
	}
}

func TestReusesAVerifiedMaterializationAndRepairsATamperedOne(t *testing.T) {
	withCacheRoot(t, t.TempDir())
	root, err := PackageRoot()
	if err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(root, "package.json")
	before, err := os.Stat(manifest)
	if err != nil {
		t.Fatal(err)
	}
	// A second materialization verifies the directory and reuses it untouched.
	packageState.mu.Lock()
	packageState.root = ""
	packageState.mu.Unlock()
	again, err := PackageRoot()
	if err != nil {
		t.Fatal(err)
	}
	if again != root {
		t.Fatalf("rematerialized %s, want %s", again, root)
	}
	after, err := os.Stat(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("a verified materialization was rewritten")
	}
	// Files that do not match the embedded bytes are replaced, never reused.
	if err := os.WriteFile(manifest, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	packageState.mu.Lock()
	packageState.root = ""
	packageState.mu.Unlock()
	if _, err := PackageRoot(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	embedded, err := packageFiles.ReadFile("package.json")
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != string(embedded) {
		t.Fatal("a tampered file was reused")
	}
}

func TestRefusesToMaterializeWithoutAPerUserCacheDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("os.UserCacheDir() always answers on Windows")
	}
	withCacheRoot(t, "")
	t.Setenv("XDG_CACHE_HOME", "")
	t.Setenv("HOME", "")
	packageState.mu.Lock()
	packageState.root = ""
	packageState.mu.Unlock()
	_, err := PackageRoot()
	if err == nil || !strings.Contains(err.Error(), "agent-preset package files could not be installed") {
		t.Fatalf("%v", err)
	}
	if strings.Contains(err.Error(), os.TempDir()) {
		t.Fatalf("fell back to a shared temporary directory: %v", err)
	}
}
