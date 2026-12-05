// Port of DSH packages/util/plugin-market-index/tests/source.spec.ts.

package pluginmarketindex

import (
	"strings"
	"testing"
)

func TestIdentifiesGitRepositoryAddresses(t *testing.T) {
	cases := []struct {
		address string
		git     bool
	}{
		{"https://raw.githubusercontent.com/team/plugins/main/index.json", false},
		{"https://cdn.example/plugins.json", false},
		{"https://github.com/team/plugins.json", true},
		{"https://git.example/team/plugins.git", true},
		{"ssh://git@git.example:2222/team/plugins.git", true},
		{"git@github.com:team/plugins.git", true},
		{"git+https://git.example/team/plugins", true},
		{"https://git.example/team/plugins", false},
		{"https://github.com/team/plugins/blob/main/index.json", false},
		{"file:///tmp/index.json", false},
		{"not an address", false},
	}
	for _, c := range cases {
		if got := IsGitMarketIndexSourceAddress(c.address); got != c.git {
			t.Errorf("%s = %v", c.address, got)
		}
	}
}

func mustSource(t *testing.T, input, path, ref string) string {
	t.Helper()
	source, err := GitMarketIndexSourceOf(input, path, ref)
	if err != nil {
		t.Fatalf("%s: %v", input, err)
	}
	return source
}

func TestCanonicalizesGitSourceOptions(t *testing.T) {
	source := mustSource(t, "git@github.com:team/plugins", "market/index.json", "release/stable")
	parsed, err := ParseGitMarketIndexSource(source)
	if err != nil {
		t.Fatal(err)
	}
	want := GitMarketIndexSource{
		URL:        "git+ssh://git@github.com/team/plugins.git?path=market%2Findex.json&ref=release%2Fstable",
		Repository: "ssh://git@github.com/team/plugins.git", Path: "market/index.json", Ref: "release/stable",
	}
	if parsed != want {
		t.Fatalf("parsed = %#v", parsed)
	}
	expectEqual(t, mustSource(t, "https://github.com/team/plugins/", "index.json", ""), "git+https://github.com/team/plugins.git")
	parsed, err = ParseGitMarketIndexSource(mustSource(t, "https://github.com/team/plugins", "", "发布@staging"))
	if err != nil || parsed.Ref != "发布@staging" {
		t.Fatalf("ref = %q %v", parsed.Ref, err)
	}
	parsed, err = ParseGitMarketIndexSource(mustSource(t, "https://github.com/team/plugins", "", strings.Repeat("A", 40)))
	if err != nil || parsed.Ref != strings.Repeat("a", 40) {
		t.Fatalf("ref = %q %v", parsed.Ref, err)
	}
}

func TestRejectsUnsupportedGitIndexAddresses(t *testing.T) {
	for _, address := range []string{
		"git+http://git.example/team/plugins",
		"git+https://user:token@git.example/team/plugins",
		"git+ssh://git:token@git.example/team/plugins",
		"git+https://github.com/team/plugins/blob/main/index.json",
		"git+https://git.example/team/plugins?token=secret",
		"git+https://git.example/team/plugins?path=..%2Findex.json",
		"git+https://git.example/team/plugins?ref=main%3Arefs%2Fheads%2Fother",
		"git+https://git.example/team/plugins?ref=main&ref=other",
		"git+https://git.example/team/plugins?ref=-main",
		"git+https://git.example/",
	} {
		if _, err := ParseGitMarketIndexSource(address); err == nil {
			t.Errorf("%s accepted", address)
		}
	}
}

func TestGitIndexIconsMustBeAbsoluteHTTPSOrInline(t *testing.T) {
	url := mustSource(t, "https://github.com/team/plugins", "", "")
	index := func(icon string) obj {
		return obj{"format": 1, "title": "Catalog", "plugins": []any{obj{
			"name": "plugin", "icon": icon,
			"versions": []any{obj{"version": "1.0.0", "publishTimestamp": 1, "source": obj{"type": "npm"}}},
		}}}
	}
	parsed := mustParse(t, index("https://cdn.example/icon.svg"), url)
	expectEqual(t, parsed.Plugins[0].Icon, "https://cdn.example/icon.svg")
	if _, err := parse(t, index("icon.svg"), url); err == nil || !strings.Contains(err.Error(), "Git indexes require an absolute HTTPS or inline icon URL") {
		t.Fatalf("err = %v", err)
	}
}
