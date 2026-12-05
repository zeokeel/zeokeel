// Port of DSH packages/boot/plugin-market/tests/detail-remote.spec.ts.

package pluginmarket

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
)

const detailCommit = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

// publicSite answers fixed bodies by URL, 404 for any other URL, and a
// public smart HTTP endpoint for every repository (DSH spies
// `RepositoryCache.prototype.isPublic` to resolve true; no test runs Git
// against a network host).
type publicSite struct {
	mu     sync.Mutex
	bodies map[string]any
	answer route
	urls   []string
}

func (s *publicSite) RoundTrip(request *http.Request) (*http.Response, error) {
	url := request.URL.String()
	s.mu.Lock()
	s.urls = append(s.urls, url)
	answer, bodies := s.answer, s.bodies
	s.mu.Unlock()
	if answer != nil {
		return answer(request)
	}
	if strings.HasSuffix(url, "/info/refs?service=git-upload-pack") {
		return respond(200, "")(request)
	}
	switch body := bodies[url].(type) {
	case nil:
		return respond(404, "missing")(request)
	case error:
		return nil, body
	case string:
		return ok(body)(request)
	default:
		return jsonRoute(body)(request)
	}
}

func (s *publicSite) set(bodies map[string]any, answer route) {
	s.mu.Lock()
	s.bodies, s.answer = bodies, answer
	s.mu.Unlock()
}

func (s *publicSite) requested() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.urls...)
}

func gitSource(url, path string) map[string]any {
	source := map[string]any{"type": "git", "url": url, "commit": detailCommit}
	if path != "" {
		source["path"] = path
	}
	return source
}

var anyEngine = map[string]any{"engines": map[string]any{"dsh": "*"}}

func detailRelease(version string, source map[string]any) map[string]any {
	return release(version, map[string]any{"source": source, "engines": anyEngine["engines"]})
}

var detailIndex = map[string]any{"format": 1, "title": "Market", "plugins": []any{
	map[string]any{"name": "from-git", "repository": map[string]any{"url": "https://github.com/o/mono", "directory": "other"},
		"versions": []any{detailRelease("1.0.0", gitSource("https://github.com/o/r", "pkg"))}},
	map[string]any{"name": "from-git-root", "repository": map[string]any{"url": "https://example.com/only"},
		"versions": []any{detailRelease("1.0.0", gitSource("https://github.com/o/root", ""))}},
	map[string]any{"name": "from-git-self", "repository": map[string]any{"url": "https://github.com/o/self", "directory": "pkg"},
		"versions": []any{detailRelease("1.0.0", gitSource("https://github.com/o/self", "pkg"))}},
	map[string]any{"name": "bare", "versions": []any{detailRelease("1.0.0", map[string]any{"type": "npm"})}},
	map[string]any{"name": "from-npm", "repository": map[string]any{"url": "https://github.com/o/npm"}, "versions": []any{
		detailRelease("2.0.0", map[string]any{"type": "npm"}),
		detailRelease("1.0.0", map[string]any{"type": "npm", "registry": "https://npm.corp.example/"}),
		detailRelease("0.9.0", map[string]any{"type": "npm", "registry": "https://registry.npmmirror.com/"}),
	}},
}}

func detailMount(t *testing.T, site *publicSite, profile bool, conn *fakeConnection, setup func(*PluginMarket)) *marketHarness {
	t.Helper()
	home := t.TempDir()
	options := mountOptions{transport: site, connection: conn, setup: setup}
	config := map[string]any{}
	if profile {
		options.profile = &appboot.ProfileContext{
			Name: "test", StartedBundles: []string{}, Dir: filepath.Join(home, "profile"), PatchPath: filepath.Join(home, "profile", "cordis.patch.yml"),
			InstallAnchor: filepath.Join(home, "package.json"), Cwd: home, Home: home, OverlayPaths: []string{},
		}
	} else {
		config["detailCacheDir"] = filepath.Join(home, "cache")
	}
	return mountMarket(t, config, options)
}

func readDetail(h *marketHarness, name, version, language string, options *ReadEntryDetailOptions) (PluginDetail, error) {
	return h.market.ReadEntryDetail(urlA, name, version, language, options)
}

func TestRequiresACloneCacheDirectoryOutsideAProfile(t *testing.T) {
	_, err := tryMountMarket(t, map[string]any{"indexes": []any{}, "detailCacheDir": nil}, mountOptions{noManagerMethods: true})
	if err == nil || !strings.Contains(err.Error(), "detailCacheDir must be an absolute path") {
		t.Fatalf("mount = %v", err)
	}
}

func TestReadsMarketEntriesFromTheirVersionSourceAndTheEntryRepository(t *testing.T) {
	site := &publicSite{bodies: map[string]any{
		urlA: detailIndex,
		"https://raw.githubusercontent.com/o/r/" + detailCommit + "/pkg/README.md": "# Git",
		"https://raw.githubusercontent.com/o/root/" + detailCommit + "/README.md":  "# Root",
		"https://cdn.jsdelivr.net/npm/from-npm@2.0.0/README.md":                    "# Npm",
		"https://raw.githubusercontent.com/o/npm/HEAD/README.md":                   "# Npm repository",
	}}
	h := detailMount(t, site, true, nil, nil)
	expect := func(name, version, want string) {
		t.Helper()
		detail, err := readDetail(h, name, version, "en", nil)
		if err != nil {
			t.Fatalf("%s@%s: %v", name, version, err)
		}
		matchJSON(t, detail, want)
	}
	expect("from-git", "1.0.0", `{"origin":"readme","markdown":"# Git"}`)
	expect("from-git-root", "1.0.0", `{"origin":"readme","markdown":"# Root"}`)
	detail, err := readDetail(h, "bare", "1.0.0", "en", nil)
	equalJSON(t, detail, `{"status":"none"}`)
	if err != nil {
		t.Fatal(err)
	}
	// The entry's repository is the source directory just read, so its
	// default branch is not read again.
	detail, err = readDetail(h, "from-git-self", "1.0.0", "en", nil)
	if err != nil {
		t.Fatal(err)
	}
	equalJSON(t, detail, `{"status":"none"}`)
	for _, url := range site.requested() {
		if strings.Contains(url, "/o/self/HEAD/") {
			t.Fatalf("read %s", url)
		}
	}
	expect("from-npm", "2.0.0", `{"origin":"readme","markdown":"# Npm"}`)
	// A private registry's package files are not on the public CDNs; only the
	// entry's repository is read.
	expect("from-npm", "1.0.0", `{"origin":"repository","markdown":"# Npm repository"}`)
	expect("from-npm", "0.9.0", `{"origin":"repository"}`)
	_, err = readDetail(h, "from-npm", "3.0.0", "en", nil)
	matchJSON(t, remoteOf(t, err), `{"code":"plugin-market/unknown-plugin","details":{"name":"from-npm","version":"3.0.0"}}`)
	_, err = readDetail(h, "absent", "1.0.0", "en", nil)
	matchJSON(t, remoteOf(t, err), `{"code":"plugin-market/unknown-plugin"}`)
	_, err = readDetail(h, "absent", "1.0.0", "!", nil)
	matchJSON(t, remoteOf(t, err), `{"code":"plugin-market/invalid-query"}`)

	mirror := &publicSite{bodies: map[string]any{urlA: detailIndex, "https://registry.npmmirror.com/from-npm/2.0.0/files/README.md": "# Mirror"}}
	mirrored := detailMount(t, mirror, false, nil, nil)
	detail, err = readDetail(mirrored, "from-npm", "2.0.0", "en", &ReadEntryDetailOptions{NpmFileSources: []string{"npmmirror"}})
	if err != nil {
		t.Fatal(err)
	}
	matchJSON(t, detail, `{"markdown":"# Mirror"}`)
}

// failingDetails fails the next read or image with err, then delegates.
type failingDetails struct {
	detailReads
	mu  sync.Mutex
	err error
}

func (f *failingDetails) next() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	err := f.err
	f.err = nil
	return err
}

func (f *failingDetails) Read(location DetailLocation, languages []string, refresh bool) (PluginDetail, error) {
	if err := f.next(); err != nil {
		return PluginDetail{}, err
	}
	return f.detailReads.Read(location, languages, refresh)
}

func (f *failingDetails) Image(id, authored string) (*DetailImage, error) {
	if err := f.next(); err != nil {
		return nil, err
	}
	return f.detailReads.Image(id, authored)
}

func TestReportsUnreadableSourcesAsDetailUnavailableAndKeepsOtherFailures(t *testing.T) {
	site := &publicSite{bodies: map[string]any{urlA: detailIndex, "https://cdn.jsdelivr.net/npm/from-npm@2.0.0/locale/en.json": errOffline}}
	var details *failingDetails
	h := detailMount(t, site, false, nil, func(m *PluginMarket) {
		details = &failingDetails{detailReads: m.details}
		m.details = details
	})
	if _, err := h.market.Search(urlA, MarketQuery{Sort: MarketSort{Kind: SortIndex}, Limit: 1}); err != nil {
		t.Fatal(err)
	}
	site.set(nil, fail(errOffline))
	_, err := readDetail(h, "from-npm", "2.0.0", "en", nil)
	matchJSON(t, remoteOf(t, err), `{"code":"plugin-market/detail-unavailable","details":{"reason":"network"}}`)
	details.mu.Lock()
	details.err = errors.New("bug")
	details.mu.Unlock()
	if _, err := readDetail(h, "from-npm", "2.0.0", "en", nil); err == nil || err.Error() != "bug" {
		t.Fatalf("err = %v", err)
	}
}

func TestServesImagesBesideAReadDocumentAndMapsFailuresToStatuses(t *testing.T) {
	site := &publicSite{bodies: map[string]any{
		urlA: detailIndex,
		"https://raw.githubusercontent.com/o/r/" + detailCommit + "/pkg/README.md": "# Git ![a](a.png)",
		"https://raw.githubusercontent.com/o/r/" + detailCommit + "/pkg/a.png":     "png",
	}}
	conn := &fakeConnection{}
	var details *failingDetails
	h := detailMount(t, site, false, conn, func(m *PluginMarket) {
		details = &failingDetails{detailReads: m.details}
		m.details = details
	})
	detail, err := readDetail(h, "from-git", "1.0.0", "en", nil)
	if err != nil || detail.Status != "found" {
		t.Fatalf("detail = %+v, %v", detail, err)
	}
	route := conn.route(DetailFilePath)
	if route == nil {
		t.Fatal("no detail-file route")
	}
	get := func(query string) (int, http.Header, string, error) {
		t.Helper()
		response, err := route(httptest.NewRequest(http.MethodGet, "http://dsh.local"+DetailFilePath+query, nil))
		if err != nil {
			return 0, nil, "", err
		}
		body, _ := io.ReadAll(response.Body)
		return response.Status, response.Header, string(body), nil
	}
	status, header, body, err := get("?document=" + detail.Document + "&path=a.png")
	if err != nil || status != 200 || header.Get("Content-Type") != "image/png" || header.Get("X-Content-Type-Options") != "nosniff" || body != "png" {
		t.Fatalf("a.png = %d %v %q %v", status, header, body, err)
	}
	for query, want := range map[string]int{
		"?document=" + detail.Document:                       400,
		"?document=" + detail.Document + "&path=missing.png": 404,
	} {
		if status, _, _, err := get(query); err != nil || status != want {
			t.Fatalf("%s = %d, %v; want %d", query, status, err, want)
		}
	}
	site.set(nil, func(*http.Request) (*http.Response, error) {
		response, _ := ok(strings.Repeat("x", 10))(nil)
		response.Header.Set("Content-Length", strconv.Itoa(6*1024*1024))
		return response, nil
	})
	if status, _, _, _ := get("?document=" + detail.Document + "&path=large.png"); status != 413 {
		t.Fatalf("large.png = %d", status)
	}
	site.set(nil, fail(errOffline))
	if status, _, _, _ := get("?document=" + detail.Document + "&path=b.png"); status != 502 {
		t.Fatalf("b.png = %d", status)
	}
	details.mu.Lock()
	details.err = errors.New("bug")
	details.mu.Unlock()
	if _, _, _, err := get("?document=" + detail.Document + "&path=c.png"); err == nil || err.Error() != "bug" {
		t.Fatalf("c.png = %v", err)
	}
}
