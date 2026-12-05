// Port of DSH packages/util/plugin-detail/tests/files.spec.ts.

package plugindetail

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func writeFile(t *testing.T, root, path, contents string) {
	t.Helper()
	full := filepath.Join(root, path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readText(t *testing.T, files DetailFiles, path string, max int64) (string, bool) {
	t.Helper()
	b, ok, err := files.Read(context.Background(), path, max)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b), ok
}

func readmePath(t *testing.T, files DetailFiles, dir string) string {
	t.Helper()
	found, err := files.Readme(context.Background(), dir, 100)
	if err != nil {
		t.Fatal(err)
	}
	if found == nil {
		return ""
	}
	return found.Path
}

func TestReadsPackageFilesAndRefusesEscapingRealPaths(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "pkg/README.md", "# Pkg")
	writeFile(t, root, "pkg/docs/readme", "docs")
	writeFile(t, root, "pkg/big.md", strings.Repeat("x", 20))
	writeFile(t, root, "outside.md", "secret")
	if err := os.Symlink(filepath.Join(root, "outside.md"), filepath.Join(root, "pkg", "link.md")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, "escaping/x", "")
	if err := os.Symlink(filepath.Join(root, "outside.md"), filepath.Join(root, "escaping", "README.md")); err != nil {
		t.Fatal(err)
	}
	files := LocalFiles(filepath.Join(root, "pkg"), "1.0.0")
	if files.Key() != "local:"+filepath.Join(root, "pkg")+"@1.0.0" {
		t.Fatalf("key = %s", files.Key())
	}
	if text, ok := readText(t, files, "README.md", 100); !ok || text != "# Pkg" {
		t.Fatal("README.md")
	}
	for _, absent := range []string{"missing.md", "docs", "link.md"} {
		if _, ok := readText(t, files, absent, 100); ok {
			t.Errorf("%s read", absent)
		}
	}
	_, _, err := files.Read(context.Background(), "big.md", 10)
	expectFailure(t, err, ReasonTooLarge, "big.md")
	if got := readmePath(t, files, ""); got != "README.md" {
		t.Errorf("root readme = %q", got)
	}
	if got := readmePath(t, files, "docs"); got != "docs/readme" {
		t.Errorf("docs readme = %q", got)
	}
	if got := readmePath(t, files, "missing"); got != "" {
		t.Errorf("missing readme = %q", got)
	}
	if got := readmePath(t, LocalFiles(filepath.Join(root, "pkg", "docs"), "1.0.0"), ""); got != "readme" {
		t.Errorf("docs root readme = %q", got)
	}
	if got := readmePath(t, LocalFiles(filepath.Join(root, "empty"), "1.0.0"), ""); got != "" {
		t.Errorf("empty readme = %q", got)
	}
	writeFile(t, root, "noreadme/index.js", "")
	if got := readmePath(t, LocalFiles(filepath.Join(root, "noreadme"), "1.0.0"), ""); got != "" {
		t.Errorf("noreadme = %q", got)
	}
	if got := readmePath(t, LocalFiles(filepath.Join(root, "escaping"), "1.0.0"), ""); got != "" {
		t.Errorf("escaping readme = %q", got)
	}
}

func TestOrdersReadmeNames(t *testing.T) {
	cases := []struct {
		names []string
		want  string
	}{
		{[]string{"readme.markdown", "README", "Readme.md", "readme.txt"}, "Readme.md"},
		{[]string{"readme.MD", "README.markdown"}, "README.markdown"},
		{[]string{"readme.MD", "Readme.MD"}, "Readme.MD"},
		{[]string{"Readme.MD", "readme.MD"}, "Readme.MD"},
		{[]string{"index.md"}, ""},
	}
	for _, c := range cases {
		if got := ReadmeName(c.names); got != c.want {
			t.Errorf("ReadmeName(%v) = %q", c.names, got)
		}
	}
}

// route answers one URL: an error, or a fresh response.
type route struct {
	err      error
	status   int
	header   map[string]string
	body     string
	bodyErr  error
	location string
}

// fakeTransport answers requests by URL; any other URL fails the test.
type fakeTransport struct {
	t      *testing.T
	mu     sync.Mutex
	routes map[string]route
	calls  int
}

type failingBody struct{ err error }

func (b failingBody) Read([]byte) (int, error) { return 0, b.err }
func (failingBody) Close() error               { return nil }

func (f *fakeTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	r, ok := f.routes[request.URL.String()]
	if !ok {
		f.t.Errorf("unexpected fetch %s", request.URL)
		return nil, fmt.Errorf("unexpected fetch %s", request.URL)
	}
	if r.err != nil {
		return nil, r.err
	}
	status := r.status
	if status == 0 {
		status = 200
	}
	header := http.Header{}
	for k, v := range r.header {
		header.Set(k, v)
	}
	if r.location != "" {
		header.Set("Location", r.location)
	}
	var body io.ReadCloser = io.NopCloser(bytes.NewBufferString(r.body))
	if r.bodyErr != nil {
		body = failingBody{r.bodyErr}
	}
	return &http.Response{StatusCode: status, Header: header, Body: body, ContentLength: -1, Request: request}, nil
}

func serve(t *testing.T, routes map[string]route) (*fakeTransport, RemoteFileOptions) {
	transport := &fakeTransport{t: t, routes: routes}
	return transport, RemoteFileOptions{Timeout: 5 * time.Second, Lifetime: context.Background(), Transport: transport}
}

func TestReadsBodiesUnderALimitAndReportsFailures(t *testing.T) {
	ctx := context.Background()
	_, options := serve(t, map[string]route{
		"https://a.example/ok":       {body: "ok"},
		"https://a.example/empty":    {},
		"https://a.example/missing":  {status: 404, body: "no"},
		"https://a.example/declared": {body: "x", header: map[string]string{"content-length": "99"}},
		"https://a.example/long":     {body: strings.Repeat("x", 20)},
		"https://a.example/down":     {err: errors.New("refused")},
		"https://a.example/broken":   {bodyErr: errors.New("reset")},
	})
	got, err := FetchBody(ctx, "https://a.example/ok", 10, options)
	if err != nil || !got.OK || string(got.Bytes) != "ok" {
		t.Fatalf("ok = %#v %v", got, err)
	}
	got, err = FetchBody(ctx, "https://a.example/empty", 10, options)
	if err != nil || !got.OK || len(got.Bytes) != 0 {
		t.Fatalf("empty = %#v %v", got, err)
	}
	got, err = FetchBody(ctx, "https://a.example/missing", 10, options)
	if err != nil || got.OK || got.Status != 404 {
		t.Fatalf("missing = %#v %v", got, err)
	}
	_, err = FetchBody(ctx, "https://a.example/declared", 10, options)
	expectFailure(t, err, ReasonTooLarge, "a.example/declared")
	_, err = FetchBody(ctx, "https://a.example/long", 10, options)
	expectFailure(t, err, ReasonTooLarge, "a.example/long")
	_, err = FetchBody(ctx, "https://a.example/down", 10, options)
	expectFailure(t, err, ReasonNetwork, "refused")
	_, err = FetchBody(ctx, "https://a.example/broken", 10, options)
	expectFailure(t, err, ReasonNetwork, "reset")
}

func TestRejectsACancelledReadWithTheCancellationReason(t *testing.T) {
	_, options := serve(t, map[string]route{"https://a.example/x": {err: errors.New("aborted")}})
	cancelled, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("closed by caller"))
	if _, err := FetchBody(cancelled, "https://a.example/x", 10, options); err == nil || err.Error() != "closed by caller" {
		t.Fatalf("err = %v", err)
	}
	disposed, dispose := context.WithCancelCause(context.Background())
	dispose(errors.New("service disposed"))
	options.Lifetime = disposed
	if _, err := FetchBody(context.Background(), "https://a.example/x", 10, options); err == nil || err.Error() != "service disposed" {
		t.Fatalf("err = %v", err)
	}
}

func TestFollowsRedirectsWithinTheOriginOnly(t *testing.T) {
	ctx := context.Background()
	_, options := serve(t, map[string]route{
		"https://a.example/old":  {status: 301, location: "/new"},
		"https://a.example/new":  {body: "moved"},
		"https://a.example/away": {status: 302, location: "https://b.example/x"},
		"https://a.example/loop": {status: 302, location: "/loop"},
		"https://a.example/bare": {status: 302},
	})
	got, err := FetchBody(ctx, "https://a.example/old", 10, options)
	if err != nil || !got.OK || string(got.Bytes) != "moved" {
		t.Fatalf("old = %#v %v", got, err)
	}
	for _, target := range []string{"https://a.example/away", "https://a.example/loop", "https://a.example/bare"} {
		got, err := FetchBody(ctx, target, 10, options)
		if err != nil || got.OK || got.Status != 302 {
			t.Errorf("%s = %#v %v", target, got, err)
		}
	}
}

func TestReadsNpmFilesFromCDNsInOrder(t *testing.T) {
	ctx := context.Background()
	transport, options := serve(t, map[string]route{
		"https://cdn.jsdelivr.net/npm/@a/b@1.0.0/docs/A%20B.md":         {err: errors.New("offline")},
		"https://unpkg.com/@a/b@1.0.0/docs/A%20B.md":                    {status: 502, body: "fail"},
		"https://registry.npmmirror.com/@a/b/1.0.0/files/docs/A%20B.md": {body: "# AB"},
		"https://registry.npmmirror.com/@a/b/1.0.0/files/README.md":     {status: 404, body: "no"},
		"https://registry.npmmirror.com/@a/b/1.0.0/files/readme.md":     {body: "# readme"},
		"https://registry.npmmirror.com/@a/b/1.0.0/files/big.md":        {body: strings.Repeat("x", 20)},
		"https://cdn.jsdelivr.net/npm/@a/b@1.0.0/down.md":               {err: errors.New("offline")},
	})
	files := NpmFiles("@a/b", "1.0.0", []NpmFileSource{SourceJsdelivr, SourceUnpkg, SourceNpmmirror}, options)
	if files.Key() != "npm:@a/b@1.0.0" {
		t.Fatalf("key = %s", files.Key())
	}
	if text, ok := readText(t, files, "docs/A B.md", 100); !ok || text != "# AB" {
		t.Fatalf("A B = %q", text)
	}
	mirror := NpmFiles("@a/b", "1.0.0", []NpmFileSource{SourceNpmmirror}, options)
	if got := readmePath(t, mirror, ""); got != "readme.md" {
		t.Fatalf("readme = %q", got)
	}
	_, _, err := mirror.Read(ctx, "big.md", 10)
	expectFailure(t, err, ReasonTooLarge, "big.md")
	_, _, err = NpmFiles("@a/b", "1.0.0", []NpmFileSource{SourceJsdelivr}, options).Read(ctx, "down.md", 10)
	expectFailure(t, err, ReasonNetwork, "offline")
	if transport.calls != 7 {
		t.Fatalf("calls = %d", transport.calls)
	}
}

func TestReadsTheFirstReadmeNameThatExists(t *testing.T) {
	read := func(_ context.Context, path string, _ int64) ([]byte, bool, error) {
		if path == "d/readme.md" {
			return []byte("r"), true, nil
		}
		return nil, false, nil
	}
	found, err := ReadmeByName(context.Background(), read, "d", 10, nil)
	if err != nil || found == nil || found.Path != "d/readme.md" {
		t.Fatalf("found = %#v %v", found, err)
	}
	found, err = ReadmeByName(context.Background(), read, "d", 10, []string{"README.md"})
	if err != nil || found != nil {
		t.Fatalf("found = %#v %v", found, err)
	}
}

func TestOrdersConfiguredNpmCDNsByPreference(t *testing.T) {
	all := []NpmFileSource{SourceJsdelivr, SourceUnpkg, SourceNpmmirror}
	cases := []struct {
		configured []NpmFileSource
		preferred  []string
		want       []NpmFileSource
	}{
		{all, []string{"npmmirror"}, []NpmFileSource{SourceNpmmirror, SourceJsdelivr, SourceUnpkg}},
		{all, []string{"unpkg", "npmmirror"}, []NpmFileSource{SourceUnpkg, SourceNpmmirror, SourceJsdelivr}},
		{all, nil, all},
		{[]NpmFileSource{SourceUnpkg}, []string{"npmmirror", "other"}, []NpmFileSource{SourceUnpkg}},
	}
	for _, c := range cases {
		if got := NpmFileSourceOrder(c.configured, c.preferred); !reflect.DeepEqual(got, c.want) {
			t.Errorf("order(%v, %v) = %v", c.configured, c.preferred, got)
		}
	}
	if !reflect.DeepEqual(NpmFileSources, all) {
		t.Fatal("NpmFileSources")
	}
}
