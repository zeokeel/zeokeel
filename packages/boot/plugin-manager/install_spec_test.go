// Port of DSH packages/boot/plugin-manager/tests/install-spec.spec.ts
// (parseInstallSpec and pinnedGitOrigin cases; classifyInstallFailure is the
// pnpm log classifier of the operations layer, which this build does not
// port — see PARITY).

package pluginmanager

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

// must returns the value or fails.
func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

// eq compares two values deeply.
func eq(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v\nwant %#v", got, want)
	}
}

// asInvalid is errors.As for the invalid-spec error.
func asInvalid(err error, target **InvalidInstallSpecError) bool {
	return errors.As(err, target)
}

func TestReadsRegistryNamesWithAnOptionalRange(t *testing.T) {
	parsed := must(ParseInstallSpec(" dsh-better-sidebar "))
	eq(t, []any{parsed.Kind, parsed.Spec, parsed.Name, parsed.Range}, []any{SpecKindRegistry, "dsh-better-sidebar", "dsh-better-sidebar", (*string)(nil)})
	parsed = must(ParseInstallSpec("@acme/dsh-tool@^1.2"))
	eq(t, []any{parsed.Kind, parsed.Spec, parsed.Name, *parsed.Range}, []any{SpecKindRegistry, "@acme/dsh-tool@^1.2", "@acme/dsh-tool", "^1.2"})
	parsed = must(ParseInstallSpec("pkg@latest"))
	eq(t, []any{parsed.Kind, parsed.Name, *parsed.Range}, []any{SpecKindRegistry, "pkg", "latest"})
}

func TestReadsAbsolutePathsAndTarballsOnDisk(t *testing.T) {
	eq(t, must(ParseInstallSpec("/plugins/dsh-x")), ParsedInstallSpec{Kind: SpecKindPath, Spec: "/plugins/dsh-x", Path: "/plugins/dsh-x"})
	eq(t, must(ParseInstallSpec("file:/plugins/dsh-x")), ParsedInstallSpec{Kind: SpecKindPath, Spec: "file:/plugins/dsh-x", Path: "/plugins/dsh-x"})
	eq(t, must(ParseInstallSpec("link:/plugins/dsh-x")), ParsedInstallSpec{Kind: SpecKindPath, Spec: "link:/plugins/dsh-x", Path: "/plugins/dsh-x"})
	eq(t, must(ParseInstallSpec("/packs/dsh-x-1.0.0.tgz")), ParsedInstallSpec{Kind: SpecKindTarball, Spec: "/packs/dsh-x-1.0.0.tgz", Path: "/packs/dsh-x-1.0.0.tgz"})
}

func TestReadsGitHostsAndTarballURLsNamingTheHost(t *testing.T) {
	hosts := map[string]string{
		"github:someone/dsh-plugin": "github.com", "gitlab:a/b#main": "gitlab.com",
		"bitbucket:a/b": "bitbucket.org", "gist:0123abcd": "gist.github.com",
		"git+ssh://git@github.com/a/b.git": "github.com", "git://host/a/b": "host",
		"git@github.com:a/b.git": "github.com",
		"https://github.com/a/b": "github.com", "https://github.com/a/b.git#v1": "github.com",
		"git+https://Git.Example.com:8443/a/b.git": "git.example.com:8443",
	}
	for spec, host := range hosts {
		parsed := must(ParseInstallSpec(spec))
		eq(t, []any{parsed.Kind, parsed.Spec, parsed.Host}, []any{SpecKindGit, spec, host})
	}
	parsed := must(ParseInstallSpec("https://cdn.example.com/x/y/z/dsh-x-1.0.0.tgz"))
	eq(t, []any{parsed.Kind, parsed.Spec, parsed.Host},
		[]any{SpecKindTarball, "https://cdn.example.com/x/y/z/dsh-x-1.0.0.tgz", "cdn.example.com"})
}

func TestRefusesWhatNeitherTheRegistryNorThePackageManagerWouldTake(t *testing.T) {
	refusal := func(spec string) string {
		t.Helper()
		_, err := ParseInstallSpec(spec)
		var invalid *InvalidInstallSpecError
		if err == nil || !asInvalid(err, &invalid) {
			t.Fatalf("%q was accepted", spec)
		}
		eq(t, invalid.Spec, strings.TrimSpace(spec))
		eq(t, invalid.Error(), "plugin-manager: "+invalid.Reason+": "+strings.TrimSpace(spec))
		return invalid.Reason
	}
	eq(t, refusal("   "), "the package spec must not be empty")
	eq(t, refusal("./dsh-x"), "a local path must be absolute")
	eq(t, refusal("../dsh-x"), "a local path must be absolute")
	eq(t, refusal("file:./dsh-x"), "a local path must be absolute")
	eq(t, refusal("https://example.com/not-a-package"), "a URL must point at a git repository or a tarball")
	eq(t, refusal("Dsh-Upper"), "not a package name the registry accepts")
	eq(t, refusal(".hidden"), "not a package name the registry accepts")
	eq(t, refusal("has space"), "not a package name the registry accepts")
	eq(t, refusal(strings.Repeat("a", 215)), "not a package name the registry accepts")
	eq(t, refusal("pkg@"), "a version after @ must not be empty")
}

func TestReadsTheRepositoryDirectoryOfAPinnedGitSpec(t *testing.T) {
	commit := "0123456789abcdef0123456789abcdef01234567"
	for _, spec := range []string{
		"git+https://GitLab.Example.com/g/plugins.git#" + commit + "&path:/packages/a",
		"git+ssh://git@gitlab.example.com/g/plugins.git#path:/packages/a/&" + strings.ToUpper(commit),
		"git@gitlab.example.com:g/plugins.git/#" + commit + "&path:packages/a",
	} {
		eq(t, PinnedGitOrigin(spec), "gitlab.example.com/g/plugins#packages/a")
	}
	eq(t, PinnedGitOrigin("github:o/r#"+commit+"&path:/p"),
		PinnedGitOrigin("git+https://github.com/o/r.git#"+commit+"&path:/p"))
	eq(t, PinnedGitOrigin("https://github.com/a/b#"+commit), "github.com/a/b#")
	eq(t, PinnedGitOrigin("git+ssh://git@host:2222/a/b.git#"+commit), "host:2222/a/b#")
}

func TestReadsNothingFromASpecThatNamesNoSingleCommit(t *testing.T) {
	commit := "0123456789abcdef0123456789abcdef01234567"
	for _, spec := range []string{
		"", "dsh-x@1.0.0", "/plugins/dsh-x", "git+https://host/a/b.git", "git+https://host/a/b.git#main&path:/a",
		"git+https://host/a/b.git#" + commit[1:],
		"git+https://host/a/b.git#" + commit + "&path:/a&path:/b",
		"git+https://host/a/b.git#" + commit + "&" + commit,
	} {
		eq(t, PinnedGitOrigin(spec), "")
	}
}
