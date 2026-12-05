//go:build windows

package dingtalk

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// TestLinkDirectoryCreatesAJunction is DSH's `symlinkSync(target, link,
// 'junction')`: the link is a directory carrying a mount point reparse point
// (which no symlink privilege is needed for), and reading through it reaches
// the target's contents.
func TestLinkDirectoryCreatesAJunction(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "guides")
	if err := os.Mkdir(target, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "SKILL.md"), []byte("skill"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "skill", "guides")
	if err := os.MkdirAll(filepath.Dir(link), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := linkDirectory(target, link); err != nil {
		t.Fatal(err)
	}
	// It is a reparse point of the junction tag, not a copy.
	attributes, err := windows.GetFileAttributes(windows.StringToUTF16Ptr(link))
	if err != nil {
		t.Fatal(err)
	}
	if attributes&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 {
		t.Fatal("link is not a reparse point")
	}
	data, err := os.ReadFile(filepath.Join(link, "SKILL.md"))
	if err != nil || string(data) != "skill" {
		t.Fatalf("%q %v", data, err)
	}
	// A second creation fails the way Node does: the link directory exists.
	err = linkDirectory(target, link)
	if err == nil {
		t.Fatal("second junction accepted")
	}
	var coded interface{ ErrorCode() string }
	if !strings.Contains(err.Error(), "symlink '"+target+"' -> '"+link+"'") {
		t.Fatalf("message %q", err.Error())
	}
	if ok := asCoded(err, &coded); !ok || coded.ErrorCode() == "" {
		t.Fatalf("no Node code: %v", err)
	}
}

// TestLinkDirectoryRefusesARelativeTarget pins libuv's rule: only fully
// qualified junction targets are supported, and Node reports the refusal as
// `EINVAL: invalid argument`.
func TestLinkDirectoryRefusesARelativeTarget(t *testing.T) {
	root := t.TempDir()
	link := filepath.Join(root, "guides")
	err := linkDirectory(filepath.Join("relative", "guides"), link)
	if err == nil || !strings.HasPrefix(err.Error(), "EINVAL: invalid argument, symlink '") {
		t.Fatalf("%v", err)
	}
	if _, statErr := os.Lstat(link); !os.IsNotExist(statErr) {
		t.Fatalf("refused junction left %v", statErr)
	}
}

// TestJunctionNames pins libuv's `fs__create_junction` naming: the substitute
// name carries the NT prefix, both names collapse separators to one `\`, and a
// trailing separator is kept.
func TestJunctionNames(t *testing.T) {
	cases := []struct {
		target     string
		substitute string
		printName  string
	}{
		{`C:\cache\dingtalk\guides`, `\??\C:\cache\dingtalk\guides`, `C:\cache\dingtalk\guides`},
		{`C:/cache//dingtalk/guides/`, `\??\C:\cache\dingtalk\guides\`, `C:\cache\dingtalk\guides\`},
		{`C:`, `\??\C:\`, `C:\`},
		{`\\?\C:\cache\guides`, `\??\C:\cache\guides`, `C:\cache\guides`},
	}
	for _, c := range cases {
		substitute, printName, ok := junctionNames(c.target)
		if !ok || substitute != c.substitute || printName != c.printName {
			t.Errorf("%q: %q %q %v", c.target, substitute, printName, ok)
		}
	}
	for _, target := range []string{`relative\guides`, `C:guides`, `cache\guides`, `\\server\share\guides`} {
		if _, _, ok := junctionNames(target); ok {
			t.Errorf("%q accepted", target)
		}
	}
}

// asCoded reports whether err exposes an ErrorCode() string.
func asCoded(err error, into *interface{ ErrorCode() string }) bool {
	coded, ok := err.(interface{ ErrorCode() string })
	if ok {
		*into = coded
	}
	return ok
}
