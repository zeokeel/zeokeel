// Port of DSH packages/boot/plugin-market/tests/detail-reader.spec.ts.

package pluginmarket

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	plugindetail "github.com/zeokeel/zeokeel/packages/util/plugin-detail"
)

// memoryFiles are in-memory files under one key, recording reads.
type memoryFiles struct {
	key      string
	contents map[string]string
	mu       sync.Mutex
	reads    []string
}

func memory(key string, contents map[string]string) *memoryFiles {
	return &memoryFiles{key: key, contents: contents}
}

func (m *memoryFiles) Key() string { return m.key }

func (m *memoryFiles) Read(_ context.Context, path string, maxBytes int64) ([]byte, bool, error) {
	m.mu.Lock()
	m.reads = append(m.reads, path)
	m.mu.Unlock()
	value, found := m.contents[path]
	if !found {
		return nil, false, nil
	}
	if int64(len(value)) > maxBytes {
		return nil, false, plugindetail.NewDetailFailure(plugindetail.ReasonTooLarge, path, nil)
	}
	return []byte(value), true, nil
}

func (m *memoryFiles) Readme(ctx context.Context, dir string, maxBytes int64) (*plugindetail.FoundFile, error) {
	prefix := ""
	if dir != "" {
		prefix = dir + "/"
	}
	var names []string
	for path := range m.contents {
		if strings.HasPrefix(path, prefix) {
			names = append(names, path[len(prefix):])
		}
	}
	slices.Sort(names)
	name := plugindetail.ReadmeName(names)
	if name == "" {
		return nil, nil
	}
	bytes, _, err := m.Read(ctx, prefix+name, maxBytes)
	if err != nil {
		return nil, err
	}
	return &plugindetail.FoundFile{Path: prefix + name, Bytes: bytes}, nil
}

func (m *memoryFiles) count(path string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, read := range m.reads {
		if read == path {
			n++
		}
	}
	return n
}

// funcFiles are files whose reads a test supplies.
type funcFiles struct {
	key    string
	read   func() ([]byte, bool, error)
	readme func() (*plugindetail.FoundFile, error)
}

func (f *funcFiles) Key() string { return f.key }
func (f *funcFiles) Read(context.Context, string, int64) ([]byte, bool, error) {
	return f.read()
}
func (f *funcFiles) Readme(context.Context, string, int64) (*plugindetail.FoundFile, error) {
	return f.readme()
}

// rawRepository answers raw file URLs from contents, and 404 for others.
type rawRepository map[string]string

func (r rawRepository) RoundTrip(request *http.Request) (*http.Response, error) {
	body, found := r[request.URL.String()]
	status := 200
	if !found {
		body, status = "missing", 404
	}
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: request}, nil
}

// publicClones is a clone cache double for public repositories.
type publicClones struct{}

func (publicClones) IsPublic(string) (bool, error) { return true, nil }
func (publicClones) Read(context.Context, string, string, string, int64) ([]byte, bool, error) {
	return nil, false, nil
}
func (publicClones) Readme(context.Context, string, string, string, int64) (*plugindetail.FoundFile, error) {
	return nil, nil
}

// fakeClock is a settable clock (DSH fake timers).
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock { return &fakeClock{now: time.UnixMilli(1_700_000_000_000)} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func newTestReader(contents map[string]string, ttl time.Duration, transport http.RoundTripper) *DetailReader {
	if transport == nil {
		transport = rawRepository(contents)
	}
	if ttl == 0 {
		ttl = time.Minute
	}
	return NewDetailReader(DetailLimits{MaxDocumentBytes: 100, MaxImageBytes: 10, TTL: ttl}, RepositoryFileOptions{
		RemoteFileOptions: plugindetail.RemoteFileOptions{Timeout: time.Second, Lifetime: context.Background(), Transport: transport},
		Cache:             publicClones{},
	})
}

func mustJSON(value any) string {
	bytes, _ := json.Marshal(value)
	return string(bytes)
}

func expectDetail(t *testing.T, detail PluginDetail, err error, origin PluginDetailOrigin, markdown string) {
	t.Helper()
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if detail.Status != "found" || detail.Origin != origin || detail.Markdown == nil || *detail.Markdown != markdown {
		t.Fatalf("detail = %+v", detail)
	}
}

func expectNone(t *testing.T, detail PluginDetail, err error) {
	t.Helper()
	if err != nil || !reflect.DeepEqual(detail, noDetail) {
		t.Fatalf("detail = %+v, %v; want none", detail, err)
	}
}

func TestParsesRepositoriesFromManifestsShorthandsAndWebPages(t *testing.T) {
	location := func(host, project, url, directory string) *RepositoryLocation {
		return &RepositoryLocation{RepositoryRef: RepositoryRef{Host: host, Project: project, URL: url}, Directory: directory}
	}
	cases := []struct {
		value any
		want  *RepositoryLocation
	}{
		{"github:o/r", location("github.com", "o/r", "https://github.com/o/r.git", "")},
		{map[string]any{"type": "git", "url": "git+https://gitlab.com/g/s/p.git#main", "directory": "./packages/a/"},
			location("gitlab.com", "g/s/p", "https://gitlab.com/g/s/p.git", "packages/a")},
		{map[string]any{"url": "git+https://git.example:8443/team/repo.git", "directory": "../x"},
			location("git.example", "team/repo", "https://git.example:8443/team/repo.git", "")},
	}
	for _, c := range cases {
		if got := ManifestRepository(c.value); !reflect.DeepEqual(got, c.want) {
			t.Errorf("ManifestRepository(%v) = %+v, want %+v", c.value, got, c.want)
		}
	}
	for _, value := range []any{
		map[string]any{"url": "github:o/r", "directory": "/abs"},
		map[string]any{"url": "https://git.example/team/repo", "directory": "."},
		map[string]any{"url": "https://git.example/team/repo", "directory": float64(7)},
	} {
		if got := ManifestRepository(value); got == nil || got.Directory != "" {
			t.Errorf("ManifestRepository(%v) = %+v", value, got)
		}
	}
	for _, value := range []any{nil, float64(7), map[string]any{"url": float64(7)}, "not a repository", "ftp://git.example/a/b", "https://git.example/one", "gist:abc"} {
		if got := ManifestRepository(value); got != nil {
			t.Errorf("ManifestRepository(%v) = %+v, want nil", value, got)
		}
	}
	refs := []struct {
		url  string
		want RepositoryRef
	}{
		{"https://github.com/o/r/tree/main/pkg", RepositoryRef{Host: "github.com", Project: "o/r", URL: "https://github.com/o/r.git"}},
		{"https://git.corp.example/g/p/-/tree/main", RepositoryRef{Host: "git.corp.example", Project: "g/p", URL: "https://git.corp.example/g/p.git"}},
		{"http://intranet/a/b/", RepositoryRef{Host: "intranet", Project: "a/b", URL: "http://intranet/a/b.git"}},
	}
	for _, c := range refs {
		if got, found := RepositoryOf(c.url); !found || got != c.want {
			t.Errorf("RepositoryOf(%s) = %+v, %v", c.url, got, found)
		}
	}
	if got, found := RepositoryOf("https://user:pw@git.example/a/b"); found {
		t.Errorf("RepositoryOf(credentials) = %+v", got)
	}
}

func TestReadsThePackageDocumentFirstAndReportsAnInvalidOne(t *testing.T) {
	files := memory("npm:a@1", map[string]string{
		"locale/en.json":  mustJSON(map[string]any{"meta": map[string]any{"detail": "guide/DETAIL.md"}}),
		"guide/DETAIL.md": "# Detail",
		"README.md":       "# Readme",
	})
	details := newTestReader(nil, 0, nil)
	detail, err := details.Read(DetailLocation{Files: files, FromManifest: true}, []string{"zh", "en"}, false)
	expectDetail(t, detail, err, "locale", "# Detail")
	detail, err = details.Read(DetailLocation{Files: memory("npm:r@1", map[string]string{"README.md": "# Readme"})}, []string{"en"}, false)
	expectDetail(t, detail, err, "readme", "# Readme")
	missing := memory("npm:b@1", map[string]string{"locale/en.json": mustJSON(map[string]any{"meta": map[string]any{"detail": "GONE.md"}})})
	_, err = details.Read(DetailLocation{Files: missing}, []string{"en"}, false)
	failure := expectDetailFailure(t, err, plugindetail.ReasonInvalid)
	if !strings.Contains(failure.Error(), "GONE.md") {
		t.Fatalf("message = %s", failure.Error())
	}
}

func TestReadsTheRepositoryReadmeLastAtTheDefaultBranch(t *testing.T) {
	details := newTestReader(map[string]string{
		"https://raw.githubusercontent.com/o/r/HEAD/packages/a/README.md": "# Repo A",
		"https://raw.githubusercontent.com/o/r/HEAD/README.md":            "# Repo",
	}, 0, nil)
	files := memory("npm:a@1", map[string]string{"package.json": mustJSON(map[string]any{"repository": map[string]any{"url": "github:o/r", "directory": "packages/a"}})})
	detail, err := details.Read(DetailLocation{Files: files, FromManifest: true}, []string{"en"}, false)
	expectDetail(t, detail, err, "repository", "# Repo A")
	detail, err = details.Read(DetailLocation{Files: memory("npm:b@1", map[string]string{}), FromManifest: true}, []string{"en"}, false)
	expectNone(t, detail, err)
	detail, err = details.Read(DetailLocation{Files: memory("npm:c@1", map[string]string{"package.json": "{"}), FromManifest: true}, []string{"en"}, false)
	expectNone(t, detail, err)
	repository := RepositoryLocation{RepositoryRef: repoGithub}
	detail, err = details.Read(DetailLocation{Repository: &repository}, []string{"en"}, false)
	expectDetail(t, detail, err, "repository", "# Repo")
	elsewhere := repository
	elsewhere.Directory = "missing"
	detail, err = details.Read(DetailLocation{Repository: &elsewhere}, []string{"en"}, false)
	expectNone(t, detail, err)
	detail, err = details.Read(DetailLocation{}, []string{"en"}, false)
	expectNone(t, detail, err)
}

func TestReportsAFailureOfTheDeclaredRepository(t *testing.T) {
	transport := roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, errOffline })
	details := newTestReader(nil, 0, transport)
	_, err := details.Read(DetailLocation{Repository: &RepositoryLocation{RepositoryRef: repoGithub}}, []string{"en"}, false)
	failure := expectDetailFailure(t, err, plugindetail.ReasonNetwork)
	if !strings.Contains(failure.Error(), "offline") {
		t.Fatalf("message = %s", failure.Error())
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) { return f(request) }

func TestSharesReadsAndReusesResultsAndLastingFailuresUntilTheyExpire(t *testing.T) {
	clock := newFakeClock()
	files := memory("npm:a@1", map[string]string{"README.md": "# A"})
	details := newTestReader(nil, time.Second, nil)
	details.now = clock.Now
	location := DetailLocation{Files: files}
	var wait sync.WaitGroup
	results := make([]PluginDetail, 2)
	for i := range results {
		wait.Go(func() {
			detail, err := details.Read(location, []string{"en"}, false)
			if err != nil {
				t.Error(err)
			}
			results[i] = detail
		})
	}
	wait.Wait()
	if !reflect.DeepEqual(results[0], results[1]) {
		t.Fatalf("results = %+v", results)
	}
	if again, _ := details.Read(location, []string{"en"}, false); !reflect.DeepEqual(again, results[0]) {
		t.Fatalf("again = %+v", again)
	}
	if n := files.count("README.md"); n != 1 {
		t.Fatalf("README.md reads = %d", n)
	}
	clock.Advance(1001 * time.Millisecond)
	if _, err := details.Read(location, []string{"en"}, false); err != nil {
		t.Fatal(err)
	}
	if n := files.count("README.md"); n != 2 {
		t.Fatalf("README.md reads after expiry = %d", n)
	}

	big := memory("npm:big@1", map[string]string{"README.md": strings.Repeat("x", 200)})
	for range 2 {
		_, err := details.Read(DetailLocation{Files: big}, []string{"en"}, false)
		expectDetailFailure(t, err, plugindetail.ReasonTooLarge)
	}
	if n := big.count("README.md"); n != 1 {
		t.Fatalf("big README.md reads = %d", n)
	}

	calls := 0
	flaky := &funcFiles{key: "flaky", read: func() ([]byte, bool, error) { return nil, false, nil }, readme: func() (*plugindetail.FoundFile, error) {
		calls++
		if calls == 1 {
			return nil, plugindetail.NewDetailFailure(plugindetail.ReasonNetwork, "offline", nil)
		}
		return nil, nil
	}}
	_, err := details.Read(DetailLocation{Files: flaky}, []string{"en"}, false)
	expectDetailFailure(t, err, plugindetail.ReasonNetwork)
	detail, err := details.Read(DetailLocation{Files: flaky}, []string{"en"}, false)
	expectNone(t, detail, err)
	broken := &funcFiles{key: "broken", read: func() ([]byte, bool, error) { return nil, false, errors.New("bug") },
		readme: func() (*plugindetail.FoundFile, error) { return nil, nil }}
	if _, err := details.Read(DetailLocation{Files: broken}, []string{"en"}, false); err == nil || err.Error() != "bug" {
		t.Fatalf("broken = %v", err)
	}
}

func TestForgetsDocumentIdsUnusedForTheResultLifetime(t *testing.T) {
	clock := newFakeClock()
	details := newTestReader(nil, time.Second, nil)
	details.now = clock.Now
	read := func(key string) PluginDetail {
		t.Helper()
		detail, err := details.Read(DetailLocation{Files: memory(key, map[string]string{"README.md": "# A", "a.png": "png"})}, []string{"en"}, false)
		if err != nil || detail.Status != "found" {
			t.Fatalf("read %s = %+v, %v", key, detail, err)
		}
		return detail
	}
	image := func(id string) *DetailImage {
		t.Helper()
		found, err := details.Image(id, "a.png")
		if err != nil {
			t.Fatal(err)
		}
		return found
	}
	kept := read("npm:kept@1")
	idle := read("npm:idle@1")
	clock.Advance(600 * time.Millisecond)
	if found := image(kept.Document); found == nil || found.MediaType != "image/png" {
		t.Fatalf("kept image = %+v", found)
	}
	clock.Advance(600 * time.Millisecond)
	// The cached read of `kept` expired, but its image request keeps the id;
	// `idle` went unused for longer than the lifetime.
	if image(kept.Document) == nil {
		t.Fatal("kept image forgotten")
	}
	if image(idle.Document) != nil {
		t.Fatal("idle image kept")
	}
	if again := read("npm:idle@1"); !reflect.DeepEqual(again, idle) {
		t.Fatalf("idle again = %+v", again)
	}
	if image(idle.Document) == nil {
		t.Fatal("idle image after a read")
	}
	clock.Advance(500 * time.Millisecond)
	// A cached read marks its document used.
	if again := read("npm:idle@1"); !reflect.DeepEqual(again, idle) {
		t.Fatalf("idle cached = %+v", again)
	}
	clock.Advance(700 * time.Millisecond)
	if image(idle.Document) == nil {
		t.Fatal("idle image after a cached read")
	}
	// A cached read without a document marks nothing.
	empty := DetailLocation{Files: memory("npm:empty@1", map[string]string{})}
	for range 2 {
		detail, err := details.Read(empty, []string{"en"}, false)
		expectNone(t, detail, err)
	}
}

func TestReadsImagesBesideADocumentAndRefusesOtherPaths(t *testing.T) {
	files := memory("npm:a@1", map[string]string{
		"locale/en.json":  mustJSON(map[string]any{"meta": map[string]any{"detail": "guide/DETAIL.md"}}),
		"guide/DETAIL.md": "# Detail", "guide/img/a.png": "png", "logo.SVG": "<svg/>", "guide/notes.txt": "text",
		"guide/big.gif": strings.Repeat("x", 20), "guide/a b.webp": "webp",
	})
	details := newTestReader(nil, 0, nil)
	detail, err := details.Read(DetailLocation{Files: files}, []string{"en"}, false)
	if err != nil || detail.Status != "found" {
		t.Fatalf("detail = %+v, %v", detail, err)
	}
	image, err := details.Image(detail.Document, "img/a.png?raw=1#x")
	if err != nil || !reflect.DeepEqual(image, &DetailImage{Bytes: []byte("png"), MediaType: "image/png"}) {
		t.Fatalf("a.png = %+v, %v", image, err)
	}
	for authored, mediaType := range map[string]string{"/logo.SVG": "image/svg+xml", "./a%20b.webp": "image/webp"} {
		if image, err := details.Image(detail.Document, authored); err != nil || image == nil || image.MediaType != mediaType {
			t.Fatalf("%s = %+v, %v", authored, image, err)
		}
	}
	for _, path := range []string{"../../etc/passwd.png", "notes.txt", "img/missing.png"} {
		if image, err := details.Image(detail.Document, path); err != nil || image != nil {
			t.Fatalf("%s = %+v, %v", path, image, err)
		}
	}
	_, err = details.Image(detail.Document, "big.gif")
	expectDetailFailure(t, err, plugindetail.ReasonTooLarge)
	if image, err := details.Image("unknown", "img/a.png"); err != nil || image != nil {
		t.Fatalf("unknown = %+v, %v", image, err)
	}
	root, err := details.Read(DetailLocation{Files: memory("npm:b@1", map[string]string{"README.md": "# B", "b.png": "b"})}, []string{"en"}, false)
	if err != nil || root.Status != "found" {
		t.Fatalf("root = %+v, %v", root, err)
	}
	if image, err := details.Image(root.Document, "b.png"); err != nil || image == nil || image.MediaType != "image/png" {
		t.Fatalf("b.png = %+v, %v", image, err)
	}
}
