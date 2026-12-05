// Go-only tests for `createRequire(...).resolve` over registered package
// roots (packages.go): the specifiers DSH's shipped bundles use resolve, and
// every way of stepping outside a package root is refused.

package loader

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// registeredRoot registers a package root for the duration of one test.
func registeredRoot(t *testing.T, root string) string {
	t.Helper()
	name := "@zeokeel-test/dsh-fixture"
	RegisterPackageRoot(name, func() (string, error) { return root, nil })
	return name
}

func writeFixture(t *testing.T, root, rel, content string) string {
	t.Helper()
	target := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return target
}

func TestResolveRegisteredPackageResolvesFilesInsideTheRoot(t *testing.T) {
	root := t.TempDir()
	name := registeredRoot(t, root)
	writeFixture(t, root, "package.json", "{}")
	nested := writeFixture(t, root, "skills/dsh-doc/SKILL.md", "# skill\n")
	for specifier, want := range map[string]string{
		name + "/package.json":              filepath.Join(root, "package.json"),
		name + "/skills/dsh-doc/SKILL.md":   nested,
		name + "/skills/./dsh-doc/SKILL.md": nested,
	} {
		got, err := ResolveRegisteredPackage(specifier, "")
		if err != nil {
			t.Fatalf("%s: %v", specifier, err)
		}
		if got != want {
			t.Fatalf("%s = %s, want %s", specifier, got, want)
		}
	}
}

func TestResolveRegisteredPackageRefusesEscapes(t *testing.T) {
	root := t.TempDir()
	name := registeredRoot(t, root)
	writeFixture(t, root, "package.json", "{}")
	outside := writeFixture(t, t.TempDir(), "secret.txt", "secret")
	for _, specifier := range []string{
		name + "/../" + filepath.Base(filepath.Dir(outside)) + "/secret.txt",
		name + "/skills/../../" + filepath.Base(filepath.Dir(outside)) + "/secret.txt",
		name + "/" + outside,
		name + "/%2e%2e/secret.txt",
		name + "/./../secret.txt",
		name,
		name + "/",
		name + "//package.json",
		"@zeokeel-test",
		"/etc/passwd",
		"../package.json",
		"./package.json",
		"file:///etc/passwd",
	} {
		if _, err := ResolveRegisteredPackage(specifier, ""); err == nil {
			t.Fatalf("%q resolved", specifier)
		} else if !strings.HasPrefix(err.Error(), "Cannot find module '") {
			t.Fatalf("%q: %v", specifier, err)
		}
	}
}

func TestResolveRegisteredPackageRefusesSymlinksAndNonFiles(t *testing.T) {
	root := t.TempDir()
	name := registeredRoot(t, root)
	writeFixture(t, root, "package.json", "{}")
	if err := os.Mkdir(filepath.Join(root, "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	target := writeFixture(t, t.TempDir(), "secret.txt", "secret")
	if err := os.Symlink(target, filepath.Join(root, "link.json")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink(filepath.Dir(target), filepath.Join(root, "linkdir")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	for _, specifier := range []string{
		name + "/link.json",
		name + "/linkdir/secret.txt",
		name + "/skills",
		name + "/missing.json",
	} {
		if _, err := ResolveRegisteredPackage(specifier, ""); err == nil {
			t.Fatalf("%q resolved", specifier)
		}
	}
}

func TestResolveRegisteredPackageReportsTheRootFailure(t *testing.T) {
	name := "@zeokeel-test/dsh-failing"
	RegisterPackageRoot(name, func() (string, error) { return "", os.ErrNotExist })
	_, err := ResolveRegisteredPackage(name+"/package.json", "")
	if err == nil || !strings.Contains(err.Error(), "Cannot find module '"+name+"/package.json'") || !strings.Contains(err.Error(), "file does not exist") {
		t.Fatalf("%v", err)
	}
}
