// Port of DSH packages/util/plugin-market-index/tests/plugin-market-index.spec.ts.

package pluginmarketindex

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"strings"
	"testing"
)

const indexURL = "https://market.example/dsh/index.json"
const commit = "3f9c2e1d8a4b6c0e7f1a2b3c4d5e6f708192a3b4"

type obj = map[string]any

func with(base obj, overrides obj) obj {
	out := maps.Clone(base)
	maps.Copy(out, overrides)
	return out
}

func npmVersion(overrides obj) obj {
	return with(obj{"version": "1.2.3", "publishTimestamp": 1790476800, "source": obj{"type": "npm"}}, overrides)
}

func entry(overrides obj) obj {
	return with(obj{"name": "@scope/dsh-foo", "versions": []any{npmVersion(nil)}}, overrides)
}

func document(overrides obj) obj {
	return with(obj{
		"format": 1,
		"title":  obj{"en": "Example Market", "zh": "示例市场"},
		"metadata": obj{
			"categories": obj{"productivity": obj{"title": "Productivity"}},
			"labels":     obj{"official": obj{"title": obj{"en": "Official", "zh": "官方"}}, "ui": obj{"title": "UI"}},
			"sortKeys":   obj{"downloads": obj{"title": "Downloads", "order": "desc"}},
		},
		"plugins": []any{entry(nil)},
	}, overrides)
}

// parse round-trips value through JSON, as an index read from disk is.
func parse(t *testing.T, value any, url string) (*MarketIndex, error) {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return ParseMarketIndexJSON(raw, url)
}

func mustParse(t *testing.T, value any, url string) *MarketIndex {
	t.Helper()
	index, err := parse(t, value, url)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return index
}

func rejection(t *testing.T, value any) *MarketIndexError {
	t.Helper()
	_, err := parse(t, value, indexURL)
	var failure *MarketIndexError
	if !errors.As(err, &failure) {
		t.Fatalf("index was accepted or failed otherwise: %v", err)
	}
	return failure
}

func entryRejection(t *testing.T, overrides obj) string {
	t.Helper()
	return rejection(t, document(obj{"plugins": []any{entry(overrides)}})).Error()
}

func versionRejection(t *testing.T, overrides obj) string {
	t.Helper()
	return entryRejection(t, obj{"versions": []any{npmVersion(overrides)}})
}

func toJSON(t *testing.T, value any) string {
	t.Helper()
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(buf.String())
}

func compactJSON(t *testing.T, s string) string {
	t.Helper()
	var buf bytes.Buffer
	if err := json.Compact(&buf, []byte(s)); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func expectEqual(t *testing.T, got, want string) {
	t.Helper()
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestAcceptsACompleteIndex(t *testing.T) {
	raw := `{"format":1,"title":{"en":"Example Market","zh":"示例市场"},"description":"Community bundles","extra":true,
	"metadata":{"categories":{"productivity":{"title":"Productivity"}},"labels":{"official":{"title":{"en":"Official","zh":"官方"}},"ui":{"title":"UI"}},
	"sortKeys":{"downloads":{"title":"Downloads","order":"desc"}}},
	"plugins":[
	{"name":"@scope/dsh-foo","title":{"en":"Foo","zh-cn":"甲"},"description":"Does foo","icon":"icons/foo.svg","author":"Jane Doe",
	 "homepage":"https://github.com/jane/dsh-foo#readme","repository":{"url":"https://github.com/jane/dsh-plugins","directory":"packages/foo","type":"git"},
	 "metadata":{"category":"productivity","keywords":["review"],"labels":["official","ui"],"sortKeys":{"downloads":12},"extra":1},"unknown":"ignored",
	 "versions":[
	  {"version":"1.2.3-rc.1","publishTimestamp":1,"source":{"type":"npm"}},
	  {"version":"1.2.3","publishTimestamp":1790476800,"source":{"type":"npm","registry":"https://registry.example/","note":"x"},"engines":{"dsh":">=0.2.0","node":">=22"}},
	  {"version":"1.10.0","publishTimestamp":2,"source":{"type":"npm"},"engines":{}}]},
	{"name":"dsh-bar","icon":"data:image/png;base64,iVBORw==","versions":[{"version":"1.0.0-rc.1+build.5","publishTimestamp":0,
	 "source":{"type":"git","url":"https://gitlab.example/group/sub/repo","commit":"` + commit + `","path":"packages/bar"}}]}]}`
	index, err := ParseMarketIndexJSON([]byte(raw), indexURL)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"format":1,"title":{"en":"Example Market","zh":"示例市场"},"description":"Community bundles",
	"metadata":{"categories":{"productivity":{"title":"Productivity"}},"labels":{"official":{"title":{"en":"Official","zh":"官方"}},"ui":{"title":"UI"}},
	"sortKeys":{"downloads":{"title":"Downloads","order":"desc"}}},
	"plugins":[
	{"name":"@scope/dsh-foo","title":{"en":"Foo","zh-cn":"甲"},"description":"Does foo","icon":"https://market.example/dsh/icons/foo.svg","author":"Jane Doe",
	 "homepage":"https://github.com/jane/dsh-foo#readme","repository":{"url":"https://github.com/jane/dsh-plugins","directory":"packages/foo"},
	 "metadata":{"category":"productivity","keywords":["review"],"labels":["official","ui"],"sortKeys":{"downloads":12}},
	 "versions":[
	  {"version":"1.10.0","publishTimestamp":2,"source":{"type":"npm"},"engines":{}},
	  {"version":"1.2.3","publishTimestamp":1790476800,"source":{"type":"npm","registry":"https://registry.example/"},"engines":{"dsh":">=0.2.0"}},
	  {"version":"1.2.3-rc.1","publishTimestamp":1,"source":{"type":"npm"},"engines":{}}]},
	{"name":"dsh-bar","icon":"data:image/png;base64,iVBORw==","metadata":{"keywords":[],"labels":[],"sortKeys":{}},
	 "versions":[{"version":"1.0.0-rc.1+build.5","publishTimestamp":0,
	 "source":{"type":"git","url":"https://gitlab.example/group/sub/repo","commit":"` + commit + `","path":"packages/bar"},"engines":{}}]}]}`
	expectEqual(t, toJSON(t, index), compactJSON(t, want))
}

func TestIgnoresExtraObjectFields(t *testing.T) {
	original := mustParse(t, document(nil), indexURL)
	extended := mustParse(t, document(obj{
		"future": obj{"nested": true},
		"metadata": obj{
			"future":     []any{},
			"categories": obj{"productivity": obj{"title": "Productivity", "future": nil}},
			"labels":     obj{"official": obj{"title": obj{"en": "Official", "zh": "官方"}, "future": false}, "ui": obj{"title": "UI"}},
			"sortKeys":   obj{"downloads": obj{"title": "Downloads", "order": "desc", "future": obj{}}},
		},
		"plugins": []any{entry(obj{"versions": []any{npmVersion(obj{"future": []any{}, "source": obj{"type": "npm", "future": false}})}})},
	}), indexURL)
	expectEqual(t, toJSON(t, extended), toJSON(t, original))
	if path := rejection(t, document(obj{"format": 2, "future": true})).Path; path != "$.format" {
		t.Fatalf("path = %s", path)
	}
	if got := versionRejection(t, obj{"source": obj{"type": "future", "extra": true}}); !strings.Contains(got, ".source.type") {
		t.Fatal(got)
	}
	if got := entryRejection(t, obj{"metadata": obj{"sortKeys": obj{"future": nil}}}); !strings.Contains(got, "references undeclared id") {
		t.Fatal(got)
	}
}

func TestNormalizesAbsentAndNullPluginMetadata(t *testing.T) {
	cases := []any{"absent", nil, obj{}, obj{"category": nil, "keywords": nil, "labels": nil, "sortKeys": nil}, obj{"sortKeys": obj{"downloads": nil}}}
	for _, metadata := range cases {
		plugin := entry(nil)
		if metadata != "absent" {
			plugin = entry(obj{"metadata": metadata})
		}
		index := mustParse(t, document(obj{"plugins": []any{plugin}}), indexURL)
		expectEqual(t, toJSON(t, index.Plugins[0].Metadata), `{"keywords":[],"labels":[],"sortKeys":{}}`)
	}
	index := mustParse(t, document(obj{"plugins": []any{entry(obj{"metadata": obj{"sortKeys": obj{"downloads": 0}}})}}), indexURL)
	expectEqual(t, toJSON(t, index.Plugins[0].Metadata.SortKeys), `{"downloads":0}`)
	if got := entryRejection(t, obj{"metadata": obj{"sortKeys": obj{"downloads": "n/a"}}}); !strings.Contains(got, "must be a finite number") {
		t.Fatal(got)
	}
}

func TestPreservesFreeFormKeywords(t *testing.T) {
	for _, keywords := range [][]any{{}, {"market-specific", " npm ", "中文", "", "market-specific"}} {
		index := mustParse(t, obj{"format": 1, "title": "Keywords", "plugins": []any{entry(obj{"metadata": obj{"keywords": keywords}})}}, indexURL)
		expectEqual(t, toJSON(t, index.Plugins[0].Metadata.Keywords), toJSON(t, keywords))
	}
}

func TestRejectsKeywordsThatAreNotAStringArray(t *testing.T) {
	for _, keywords := range []any{"review", obj{}} {
		expectEqual(t, entryRejection(t, obj{"metadata": obj{"keywords": keywords}}), "$.plugins[0].metadata.keywords must be an array")
	}
	expectEqual(t, entryRejection(t, obj{"metadata": obj{"keywords": []any{"review", 1}}}), "$.plugins[0].metadata.keywords[1] must be a string")
}

func TestAcceptsAGitSourceAtTheRepositoryRoot(t *testing.T) {
	index := mustParse(t, document(obj{
		"plugins": []any{entry(obj{"versions": []any{npmVersion(obj{"source": obj{"type": "git", "url": "https://github.com/o/r.git", "commit": commit}})}})},
	}), indexURL)
	expectEqual(t, toJSON(t, index.Plugins[0].Versions[0].Source), `{"type":"git","url":"https://github.com/o/r.git","commit":"`+commit+`"}`)
}

func TestAcceptsAnIndexWithoutMetadataOrPlugins(t *testing.T) {
	index := mustParse(t, obj{"format": 1, "title": "Empty", "plugins": []any{}}, indexURL)
	expectEqual(t, toJSON(t, index), `{"format":1,"title":"Empty","metadata":{"categories":{},"labels":{},"sortKeys":{}},"plugins":[]}`)
}

func TestAcceptsHTTPSOriginRelativeAndDataIcons(t *testing.T) {
	local := "http://127.0.0.1:8080/index.json"
	index := mustParse(t, document(obj{"plugins": []any{
		entry(obj{"name": "a", "icon": "https://cdn.example/a.png"}),
		entry(obj{"name": "b", "icon": "/b.png"}),
		entry(obj{"name": "c", "icon": "data:image/svg+xml;base64,PHN2Zz4="}),
	}}), local)
	var icons []string
	for _, plugin := range index.Plugins {
		icons = append(icons, plugin.Icon)
	}
	expectEqual(t, strings.Join(icons, " "), "https://cdn.example/a.png http://127.0.0.1:8080/b.png data:image/svg+xml;base64,PHN2Zz4=")
}

func TestRejectsRootViolations(t *testing.T) {
	expectEqual(t, rejection(t, []any{}).Error(), "$ must be an object")
	expectEqual(t, rejection(t, document(obj{"format": 2})).Path, "$.format")
	expectEqual(t, rejection(t, document(obj{"title": "  "})).Error(), "$.title must be a string with a non-whitespace character")
	expectEqual(t, rejection(t, document(obj{"title": obj{"zh": "市场"}})).Error(), "$.title must contain en")
	expectEqual(t, rejection(t, document(obj{"title": obj{"EN": "Market"}})).Error(), "$.title.EN must be keyed by a lowercase language id")
	expectEqual(t, rejection(t, document(obj{"plugins": obj{}})).Error(), "$.plugins must be an array")
	expectEqual(t, rejection(t, document(obj{"metadata": []any{}})).Error(), "$.metadata must be an object")
	expectEqual(t, rejection(t, document(obj{"metadata": obj{"labels": obj{"": obj{"title": "x"}}}})).Error(), "$.metadata.labels must not declare an empty id")
	expectEqual(t, rejection(t, document(obj{"metadata": obj{"categories": obj{"a": "x"}}})).Error(), "$.metadata.categories.a must be an object")
	expectEqual(t, rejection(t, document(obj{"metadata": obj{"sortKeys": obj{"a": obj{"title": "A", "order": "up"}}}})).Error(),
		`$.metadata.sortKeys.a.order must be "asc" or "desc"`)
}

func TestRejectsPluginIdentityAuthorAndVersionListViolations(t *testing.T) {
	expectEqual(t, entryRejection(t, obj{"name": "Bad Name"}), "$.plugins[0].name must be a valid npm package name")
	expectEqual(t, entryRejection(t, obj{"name": "a" + strings.Repeat("b", 214)}), "$.plugins[0].name must be a valid npm package name")
	expectEqual(t, entryRejection(t, obj{"author": " "}), "$.plugins[0].author must be a string with a non-whitespace character")
	expectEqual(t, entryRejection(t, obj{"author": obj{"name": "Jane"}}), "$.plugins[0].author must be a string with a non-whitespace character")
	expectEqual(t, entryRejection(t, obj{"homepage": "javascript:alert(1)"}), "$.plugins[0].homepage must use https: or http:")
	expectEqual(t, entryRejection(t, obj{"homepage": "docs/foo"}), "$.plugins[0].homepage must be an absolute URL")
	expectEqual(t, entryRejection(t, obj{"homepage": 3}), "$.plugins[0].homepage must be a string with a non-whitespace character")
	index := mustParse(t, document(obj{"plugins": []any{entry(obj{"homepage": "http://intranet.example/foo"})}}), indexURL)
	expectEqual(t, index.Plugins[0].Homepage, "http://intranet.example/foo")
	index = mustParse(t, document(obj{"plugins": []any{entry(obj{"repository": obj{"url": "http://git.intranet/o/r"}})}}), indexURL)
	expectEqual(t, toJSON(t, index.Plugins[0].Repository), `{"url":"http://git.intranet/o/r"}`)
	expectEqual(t, entryRejection(t, obj{"repository": "https://github.com/o/r"}), "$.plugins[0].repository must be an object")
	expectEqual(t, entryRejection(t, obj{"repository": obj{"url": "git+ssh://git@github.com/o/r.git"}}), "$.plugins[0].repository.url must use https: or http:")
	expectEqual(t, entryRejection(t, obj{"repository": obj{"url": "https://github.com/o/r#main"}}), "$.plugins[0].repository.url must not contain a query or fragment")
	expectEqual(t, entryRejection(t, obj{"repository": obj{"url": "https://github.com/o/r", "directory": "../x"}}),
		"$.plugins[0].repository.directory must be a relative directory of letters, digits, and ._@+- segments without . or ..")
	expectEqual(t, entryRejection(t, obj{"versions": []any{}}), "$.plugins[0].versions must be a non-empty array")
	expectEqual(t, entryRejection(t, obj{"versions": npmVersion(nil)}), "$.plugins[0].versions must be a non-empty array")
	expectEqual(t, entryRejection(t, obj{"versions": []any{npmVersion(nil), npmVersion(obj{"publishTimestamp": 5})}}), "$.plugins[0].versions[1].version duplicates 1.2.3")
	expectEqual(t, rejection(t, document(obj{"plugins": []any{entry(nil), entry(nil)}})).Error(), "$.plugins[1].name duplicates @scope/dsh-foo")
}

func TestRejectsVersionIdentityTimeAndEngineViolations(t *testing.T) {
	expectEqual(t, entryRejection(t, obj{"versions": []any{"1.2.3"}}), "$.plugins[0].versions[0] must be an object")
	expectEqual(t, versionRejection(t, obj{"version": "v1.2.3"}), "$.plugins[0].versions[0].version must be an exact SemVer version")
	expectEqual(t, versionRejection(t, obj{"version": "^1.2.3"}), "$.plugins[0].versions[0].version must be an exact SemVer version")
	for _, timestamp := range []any{"1", 1.5, -1, 1e11} {
		expectEqual(t, versionRejection(t, obj{"publishTimestamp": timestamp}), "$.plugins[0].versions[0].publishTimestamp must be an integer number of Unix seconds in [0, 10^11)")
	}
	expectEqual(t, versionRejection(t, obj{"engines": ">=1"}), "$.plugins[0].versions[0].engines must be an object")
	expectEqual(t, versionRejection(t, obj{"engines": obj{"dsh": ""}}), "$.plugins[0].versions[0].engines.dsh must be a string with a non-whitespace character")
	expectEqual(t, versionRejection(t, obj{"engines": obj{"dsh": 1}}), "$.plugins[0].versions[0].engines.dsh must be a string with a non-whitespace character")
	expectEqual(t, versionRejection(t, obj{"engines": obj{"dsh": "workspace:*"}}), "$.plugins[0].versions[0].engines.dsh must not be a workspace: range")
	expectEqual(t, versionRejection(t, obj{"engines": obj{"dsh": "broken"}}), "$.plugins[0].versions[0].engines.dsh must be a SemVer range")
}

func TestRejectsMalformedSources(t *testing.T) {
	at := "$.plugins[0].versions[0].source"
	npm := func(fields obj) string { return versionRejection(t, obj{"source": with(obj{"type": "npm"}, fields)}) }
	expectEqual(t, versionRejection(t, obj{"source": obj{"type": "tarball"}}), at+`.type must be "npm" or "git"`)
	expectEqual(t, npm(obj{"registry": "not a url"}), at+".registry must be an absolute URL")
	expectEqual(t, npm(obj{"registry": "ftp://registry.example/"}), at+".registry must use https: or http:")
	expectEqual(t, npm(obj{"registry": "https://user:pw@registry.example/"}), at+".registry must not contain credentials")
	expectEqual(t, npm(obj{"registry": "https://registry.example/?a=1"}), at+".registry must not contain a query or fragment")
	expectEqual(t, npm(obj{"registry": "https://registry.example/?"}), at+".registry must not contain a query or fragment")
	git := func(fields obj) string {
		return versionRejection(t, obj{"source": with(obj{"type": "git", "url": "https://github.com/o/r", "commit": commit}, fields)})
	}
	expectEqual(t, git(obj{"commit": strings.ToUpper(commit)}), at+".commit must be a lowercase 40-hex-digit commit SHA")
	expectEqual(t, git(obj{"commit": commit[:7]}), at+".commit must be a lowercase 40-hex-digit commit SHA")
	expectEqual(t, git(obj{"url": "http://github.com/o/r"}), at+".url must use https:")
	expectEqual(t, git(obj{"url": "https://GitHub.com/o/r"}), at+".url must be a canonical URL")
	expectEqual(t, git(obj{"url": "https://github.com/o/r#main"}), at+".url must not contain a query or fragment")
	expectEqual(t, git(obj{"url": "https://github.com/o/r#"}), at+".url must not contain a query or fragment")
	expectEqual(t, git(obj{"url": "https://github.com/o/r?"}), at+".url must not contain a query or fragment")
	expectEqual(t, git(obj{"url": "https://github.com/o"}), at+".url must name a repository with at least two path segments")
	expectEqual(t, git(obj{"url": "https://github.com/o/r/"}), at+".url must name a repository with at least two path segments")
	expectEqual(t, git(obj{"url": "https://example.com/o/r.tgz"}), at+".url must name a repository, not a tarball")
	for _, path := range []string{"../x", "a/./b", "a//b", "a&b", "a b"} {
		expectEqual(t, git(obj{"path": path}), at+".path must be a relative directory of letters, digits, and ._@+- segments without . or ..")
	}
}

func TestRejectsMalformedIconsAndMarketValues(t *testing.T) {
	dataRule := "$.plugins[0].icon must be a base64 SVG, PNG, JPEG, or WebP data URL"
	expectEqual(t, entryRejection(t, obj{"icon": "data:image/gif;base64,R0lG"}), dataRule)
	expectEqual(t, entryRejection(t, obj{"icon": "data:image/png;base64,abc"}), dataRule)
	expectEqual(t, entryRejection(t, obj{"icon": "data:image/png;base64,"}), dataRule)
	largest := "data:image/png;base64," + strings.Repeat("A", 43691) + "="
	index := mustParse(t, document(obj{"plugins": []any{entry(obj{"icon": largest})}}), indexURL)
	expectEqual(t, index.Plugins[0].Icon, largest)
	expectEqual(t, entryRejection(t, obj{"icon": "data:image/png;base64," + strings.Repeat("A", 43692)}), "$.plugins[0].icon must not exceed 32 KiB of decoded bytes")
	expectEqual(t, entryRejection(t, obj{"icon": "http://cdn.example/a.png"}), "$.plugins[0].icon must resolve to https or the index origin")
	expectEqual(t, entryRejection(t, obj{"icon": "javascript:alert(1)"}), "$.plugins[0].icon must resolve to https or the index origin")
	expectEqual(t, entryRejection(t, obj{"icon": "https://["}), "$.plugins[0].icon must be a URL reference")
	expectEqual(t, entryRejection(t, obj{"metadata": obj{"category": "missing"}}), `$.plugins[0].metadata.category references undeclared id "missing"`)
	expectEqual(t, entryRejection(t, obj{"metadata": obj{"labels": "official"}}), "$.plugins[0].metadata.labels must be an array")
	expectEqual(t, entryRejection(t, obj{"metadata": obj{"labels": []any{"official", "official"}}}), "$.plugins[0].metadata.labels must not repeat a label")
	expectEqual(t, entryRejection(t, obj{"metadata": obj{"labels": []any{"constructor"}}}), `$.plugins[0].metadata.labels[0] references undeclared id "constructor"`)
	expectEqual(t, entryRejection(t, obj{"metadata": obj{"sortKeys": obj{"rating": 1}}}), `$.plugins[0].metadata.sortKeys.rating references undeclared id "rating"`)
	// NaN cannot travel through JSON: validate the Go value directly.
	nan := document(obj{"plugins": []any{entry(obj{"metadata": obj{"sortKeys": obj{"downloads": math.NaN()}}, "publishTimestamp": nil})}})
	nan["plugins"] = []any{with(entry(obj{"metadata": obj{"sortKeys": obj{"downloads": math.NaN()}}}), obj{"versions": []any{
		obj{"version": "1.2.3", "publishTimestamp": float64(1790476800), "source": obj{"type": "npm"}},
	}})}
	nan["format"] = float64(1)
	_, err := ParseMarketIndex(nan, indexURL)
	if err == nil || err.Error() != "$.plugins[0].metadata.sortKeys.downloads must be a finite number" {
		t.Fatalf("err = %v", err)
	}
}

func TestRefusesARelativeIndexURL(t *testing.T) {
	_, err := ParseMarketIndex(obj{}, "index.json")
	var failure *MarketIndexError
	if !errors.As(err, &failure) || err.Error() != `$ index URL "index.json" must be an absolute URL` {
		t.Fatalf("err = %v", err)
	}
}

func TestKeepsProtoIDsAsOrdinaryOwnKeys(t *testing.T) {
	raw := `{"format":1,"title":"T","metadata":{"labels":{"__proto__":{"title":"Proto"}},"sortKeys":{"__proto__":{"title":"P","order":"asc"}}},` +
		`"plugins":[{"name":"a","versions":[{"version":"1.0.0","publishTimestamp":0,"source":{"type":"npm"}}],` +
		`"metadata":{"labels":["__proto__"],"sortKeys":{"__proto__":3}}}]}`
	index, err := ParseMarketIndexJSON([]byte(raw), indexURL)
	if err != nil {
		t.Fatal(err)
	}
	expectEqual(t, toJSON(t, index.Plugins[0].Metadata.Labels), `["__proto__"]`)
	expectEqual(t, toJSON(t, index.Plugins[0].Metadata.SortKeys), `{"__proto__":3}`)
}

func TestRejectsAFileOriginIconResolvedAgainstAFileIndex(t *testing.T) {
	_, err := parse(t, document(obj{"plugins": []any{entry(obj{"icon": "a.png"})}}), "file:///srv/index.json")
	if err == nil || err.Error() != "$.plugins[0].icon must resolve to https or the index origin" {
		t.Fatalf("err = %v", err)
	}
}

func TestKeepsJavaScriptKeyOrder(t *testing.T) {
	index, err := ParseMarketIndexJSON([]byte(`{"format":1,"title":"T","metadata":{"categories":{"b":{"title":"B"},"10":{"title":"Ten"},"a":{"title":"A"},"2":{"title":"Two"}}},"plugins":[]}`), indexURL)
	if err != nil {
		t.Fatal(err)
	}
	expectEqual(t, strings.Join(index.Metadata.Categories.Keys(), ","), "2,10,b,a")
}

func TestPinsNpmVersionsToTheirExactVersionAndRegistry(t *testing.T) {
	expectEqual(t, toJSON(t, MarketInstallTargetOf("dsh-foo", MarketVersion{Version: "1.2.3", Source: MarketSource{Type: "npm"}})), `{"spec":"dsh-foo@1.2.3"}`)
	expectEqual(t, toJSON(t, MarketInstallTargetOf("@s/dsh-foo", MarketVersion{Version: "1.2.3", Source: MarketSource{Type: "npm", Registry: "https://r.example/"}})),
		`{"spec":"@s/dsh-foo@1.2.3","registry":"https://r.example/"}`)
}

func TestPinsGitVersionsToTheirCommitAndPackageDirectory(t *testing.T) {
	expectEqual(t, MarketInstallTargetOf("a", MarketVersion{Version: "1.0.0", Source: MarketSource{Type: "git", URL: "https://github.com/o/r", Commit: commit}}).Spec,
		"git+https://github.com/o/r.git#"+commit)
	expectEqual(t, MarketInstallTargetOf("a", MarketVersion{Version: "1.0.0", Source: MarketSource{Type: "git", URL: "https://gitlab.example/g/s/r.git", Commit: commit, Path: "packages/a"}}).Spec,
		"git+https://gitlab.example/g/s/r.git#"+commit+"&path:/packages/a")
}
