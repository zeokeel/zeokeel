// Port of DSH packages/api/session-controller/tests/media-references.host.spec.ts.
//
// The authenticated `/api/file` display route over the real Connection fetch
// registry and the real local filesystem: byte caps, MIME types, the version
// redirect, HEAD without content I/O, and the provider failure mapping.

package sessioncontroller

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/client/file-upload"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	agentdefaultmodel "github.com/zeokeel/zeokeel/packages/core/agent-default-model"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/fs/fs"
	fspatch "github.com/zeokeel/zeokeel/packages/fs/fs-patch"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// pngBytes is the spec's stand-in image payload.
var pngBytes = []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 1, 2, 3, 4}

// mediaLimits is the spec's default byte cap (20 MiB).
var mediaLimits = attachment.ImageAttachmentLimits{
	MaxImageBytes:        20 * 1024 * 1024,
	MaxImagesPerMessage:  10,
	MaxMessageImageBytes: 40 * 1024 * 1024,
	MaxImagePixels:       4096 * 4096,
	MaxImageDimension:    4096,
	MediaTypes:           []attachment.ImageMediaType{"image/png"},
}

// mediaRoute is one composed route under test.
type mediaRoute struct {
	host   *testHost
	conn   *connection.HostConnectionService
	shared connection.ConnectionFetchHandler
	root   string
}

// mountMedia composes the fixture and resolves the shared Fetch handler.
func mountMedia(t *testing.T, maxBytes int) *mediaRoute {
	t.Helper()
	limits := mediaLimits
	if maxBytes > 0 {
		limits.MaxImageBytes = maxBytes
	}
	h := newTestHostWithLimits(t, Options{ListWorkSliceMs: DefaultListWorkSliceMs}, defaultSelection, limits)
	conn, ok := cordis.Get(h.root, connection.Key)
	if !ok || conn == nil {
		t.Fatal("connection service is not mounted")
	}
	return &mediaRoute{
		host: h, conn: conn, shared: conn.CreateSharedFetchHandler(connection.APIPath), root: t.TempDir(),
	}
}

// fileURL is DSH's `url(path)`.
func fileURL(path string) string {
	return "http://127.0.0.1/api/file?path=" + url.QueryEscape(path)
}

// raw calls the handler without following the version redirect.
func (r *mediaRoute) raw(t *testing.T, method, target string) *connection.Response {
	t.Helper()
	request, err := http.NewRequest(method, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := r.shared.Fetch(request, r.conn.BrowserPeer())
	if err != nil {
		t.Fatalf("fetch %s: %v", target, err)
	}
	return response
}

// call requests a path and follows its version redirect, as an image element
// does.
func (r *mediaRoute) call(t *testing.T, method, path string) *connection.Response {
	t.Helper()
	first := r.raw(t, method, fileURL(path))
	location := first.Header.Get("Location")
	if location == "" {
		return first
	}
	next, err := url.Parse(location)
	if err != nil {
		t.Fatal(err)
	}
	base, _ := url.Parse(fileURL(path))
	return r.raw(t, method, base.ResolveReference(next).String())
}

// callWithHeader follows the version redirect while carrying one request
// header, as a media element's range request would.
func (r *mediaRoute) callWithHeader(t *testing.T, path, name, value string) *connection.Response {
	t.Helper()
	send := func(target string) *connection.Response {
		request, err := http.NewRequest(http.MethodGet, target, nil)
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set(name, value)
		response, err := r.shared.Fetch(request, r.conn.BrowserPeer())
		if err != nil {
			t.Fatalf("fetch %s: %v", target, err)
		}
		return response
	}
	first := send(fileURL(path))
	location := first.Header.Get("Location")
	if location == "" {
		return first
	}
	next, err := url.Parse(location)
	if err != nil {
		t.Fatal(err)
	}
	base, _ := url.Parse(fileURL(path))
	return send(base.ResolveReference(next).String())
}

// body reads a response body.
func bodyOf(t *testing.T, response *connection.Response) string {
	t.Helper()
	if response.Body == nil {
		return ""
	}
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// writeFile writes one file under the route's root.
func (r *mediaRoute) writeFile(t *testing.T, name string, content []byte) string {
	t.Helper()
	path := filepath.Join(r.root, name)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestMediaReferencesServesTheInclusiveImageCap(t *testing.T) {
	route := mountMedia(t, len(pngBytes))
	path := route.writeFile(t, "bounded.png", pngBytes)
	if got := bodyOf(t, route.call(t, http.MethodGet, path)); got != string(pngBytes) {
		t.Fatalf("body = %q", got)
	}
	if err := os.WriteFile(path, append(append([]byte{}, pngBytes...), 1), 0o600); err != nil {
		t.Fatal(err)
	}
	if status := route.call(t, http.MethodGet, path).Status; status != http.StatusRequestEntityTooLarge {
		t.Fatalf("GET status = %d, want 413", status)
	}
	head := route.call(t, http.MethodHead, path)
	if head.Status != http.StatusRequestEntityTooLarge || head.Body != nil {
		t.Fatalf("HEAD status = %d body = %v", head.Status, head.Body)
	}
}

func TestMediaReferencesServesExtensionsWithTheirMediaType(t *testing.T) {
	route := mountMedia(t, 0)
	cases := map[string]string{
		"png": "image/png", "svg": "image/svg+xml", "mp4": "video/mp4", "mp3": "audio/mpeg",
		"txt": "text/plain", "html": "text/html", "bin": "application/octet-stream", "": "application/octet-stream",
	}
	for extension, want := range cases {
		name := "file"
		if extension != "" {
			name += "." + extension
		}
		path := route.writeFile(t, name, pngBytes)
		response := route.call(t, http.MethodGet, path)
		if response.Status != http.StatusOK {
			t.Fatalf("%s status = %d", name, response.Status)
		}
		if got := response.Header.Get("Content-Type"); got != want {
			t.Fatalf("%s content-type = %q, want %q", name, got, want)
		}
		if got := response.Header.Get("Content-Length"); got != "12" {
			t.Fatalf("%s content-length = %q", name, got)
		}
		if got := response.Header.Get("Cache-Control"); got != "private, max-age=31536000, immutable" {
			t.Fatalf("%s cache-control = %q", name, got)
		}
		if got := response.Header.Get("X-Content-Type-Options"); got != "nosniff" {
			t.Fatalf("%s nosniff = %q", name, got)
		}
		if got := response.Header.Get("Content-Security-Policy"); got != "sandbox; default-src 'none'" {
			t.Fatalf("%s csp = %q", name, got)
		}
		if got := bodyOf(t, response); got != string(pngBytes) {
			t.Fatalf("%s body = %q", name, got)
		}
	}
}

func TestMediaReferencesAppliesTheByteCapToEveryMediaKind(t *testing.T) {
	route := mountMedia(t, len(pngBytes))
	for _, extension := range []string{"mp4", "mp3", "bin"} {
		path := route.writeFile(t, "file."+extension, pngBytes)
		if got := bodyOf(t, route.call(t, http.MethodGet, path)); got != string(pngBytes) {
			t.Fatalf("%s body = %q", extension, got)
		}
		if err := os.WriteFile(path, append(append([]byte{}, pngBytes...), 1), 0o600); err != nil {
			t.Fatal(err)
		}
		if status := route.call(t, http.MethodGet, path).Status; status != http.StatusRequestEntityTooLarge {
			t.Fatalf("%s GET status = %d", extension, status)
		}
		if status := route.call(t, http.MethodHead, path).Status; status != http.StatusRequestEntityTooLarge {
			t.Fatalf("%s HEAD status = %d", extension, status)
		}
	}
}

func TestMediaReferencesRedirectsUncachedToTheCurrentVersion(t *testing.T) {
	route := mountMedia(t, 0)
	path := route.writeFile(t, "chart.png", pngBytes)
	first := route.raw(t, http.MethodGet, fileURL(path)+"&load=7")
	if first.Status != http.StatusFound {
		t.Fatalf("status = %d, want 302", first.Status)
	}
	if got := first.Header.Get("Cache-Control"); got != "private, no-store" {
		t.Fatalf("cache-control = %q", got)
	}
	if first.Body != nil {
		t.Fatal("a redirect must have no body")
	}
	location, err := url.Parse(first.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	base, _ := url.Parse(fileURL(path))
	resolved := base.ResolveReference(location)
	if resolved.Path != connection.APIPath+"/file" || resolved.Query().Get("path") != path || resolved.Query().Get("v") == "" {
		t.Fatalf("location = %s", resolved.String())
	}
	versioned := route.raw(t, http.MethodGet, resolved.String())
	if versioned.Status != http.StatusOK || bodyOf(t, versioned) != string(pngBytes) {
		t.Fatalf("versioned status = %d", versioned.Status)
	}
	if err := os.WriteFile(path, append(append([]byte{}, pngBytes...), 9), 0o600); err != nil {
		t.Fatal(err)
	}
	stale := route.raw(t, http.MethodGet, resolved.String())
	if stale.Status != http.StatusFound {
		t.Fatalf("stale status = %d, want 302", stale.Status)
	}
	next, _ := url.Parse(stale.Header.Get("Location"))
	nextURL := base.ResolveReference(next)
	if nextURL.Query().Get("v") == resolved.Query().Get("v") {
		t.Fatal("the version must change with the content")
	}
	updated := route.raw(t, http.MethodGet, nextURL.String())
	if got := bodyOf(t, updated); !strings.HasSuffix(got, "\x09") {
		t.Fatalf("updated body = %q", got)
	}
}

func TestMediaReferencesIgnoresRangeHeaders(t *testing.T) {
	route := mountMedia(t, 0)
	path := route.writeFile(t, "clip.mp4", pngBytes)
	for _, header := range []string{"bytes=0-3", "bytes=-4", "bytes=999-", "bytes=abc", "items=0-0", "bytes=0-1,3-4"} {
		response := route.callWithHeader(t, path, "Range", header)
		if response.Status != http.StatusOK || response.Header.Get("Accept-Ranges") != "" || response.Header.Get("Content-Range") != "" {
			t.Fatalf("%q status = %d headers = %v", header, response.Status, response.Header)
		}
		if got := bodyOf(t, response); got != string(pngBytes) {
			t.Fatalf("%q body = %q", header, got)
		}
	}
}

func TestMediaReferencesAnswersHeadWithoutReadingAndReportsFailures(t *testing.T) {
	route := mountMedia(t, 0)
	path := route.writeFile(t, "image.png", pngBytes)
	head := route.call(t, http.MethodHead, path)
	if head.Status != http.StatusOK || head.Header.Get("Content-Length") != "12" || head.Body != nil {
		t.Fatalf("HEAD status = %d length = %q body = %v",
			head.Status, head.Header.Get("Content-Length"), head.Body)
	}
	if status := route.call(t, http.MethodHead, filepath.Join(route.root, "missing")).Status; status != http.StatusNotFound {
		t.Fatalf("missing status = %d, want 404", status)
	}
	if status := route.call(t, http.MethodHead, route.root).Status; status != http.StatusForbidden {
		t.Fatalf("directory status = %d, want 403", status)
	}
}

func TestMediaReferencesRejectsMalformedPaths(t *testing.T) {
	route := mountMedia(t, 0)
	if status := route.raw(t, http.MethodGet, "http://127.0.0.1/api/file").Status; status != http.StatusBadRequest {
		t.Fatalf("missing path status = %d", status)
	}
	for _, path := range []string{"", "relative.png", "/a\x00b.png"} {
		if status := route.call(t, http.MethodGet, path).Status; status != http.StatusBadRequest {
			t.Fatalf("%q status = %d, want 400", path, status)
		}
	}
	head := route.call(t, http.MethodHead, "")
	if head.Status != http.StatusBadRequest || head.Body != nil {
		t.Fatalf("HEAD status = %d body = %v", head.Status, head.Body)
	}
	if status := route.call(t, http.MethodGet, filepath.Join(route.root, "missing.png")).Status; status != http.StatusNotFound {
		t.Fatalf("missing status = %d, want 404", status)
	}
	directory := filepath.Join(route.root, "frames.png")
	if err := os.Mkdir(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	if status := route.call(t, http.MethodGet, directory).Status; status != http.StatusForbidden {
		t.Fatalf("directory status = %d, want 403", status)
	}
}

func TestMediaReferencesReadsFilesOutsideTheDefaultCwd(t *testing.T) {
	route := mountMedia(t, 0)
	outside := t.TempDir()
	path := filepath.Join(outside, "image.png")
	if err := os.WriteFile(path, pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := bodyOf(t, route.call(t, http.MethodGet, path)); got != string(pngBytes) {
		t.Fatalf("body = %q", got)
	}
	link := filepath.Join(route.root, "linked.png")
	if err := os.Symlink(path, link); err != nil {
		t.Skipf("symlinks are unavailable on this host: %v", err)
	}
	if got := bodyOf(t, route.call(t, http.MethodGet, link)); got != string(pngBytes) {
		t.Fatalf("linked body = %q", got)
	}
}

func TestMediaReferencesServesAnEmptyFile(t *testing.T) {
	route := mountMedia(t, 0)
	path := route.writeFile(t, "empty.png", nil)
	response := route.call(t, http.MethodGet, path)
	if response.Header.Get("Content-Length") != "0" || bodyOf(t, response) != "" {
		t.Fatalf("length = %q", response.Header.Get("Content-Length"))
	}
}

// opaqueFileSystem is the spec's scripted `ctx.fs`: it resolves one opaque
// remote target and serves a scripted byte read.
type opaqueFileSystem struct {
	fs.BaseFileSystem

	target   fs.FsTarget
	info     *fs.FsInfo
	read     func() ([]byte, error)
	resolved []fs.FsTarget
	readMax  []int64
}

func (f *opaqueFileSystem) Resolve(_ context.Context, _ string, _ fs.ResolveOptions) (fs.FsTarget, error) {
	f.resolved = append(f.resolved, f.target)
	return f.target, nil
}

func (f *opaqueFileSystem) ProcessPath(target fs.FsTarget) string { return target.DisplayPath }

func (f *opaqueFileSystem) FileURL(fs.FsTarget) string { return "file://opaque" }

func (f *opaqueFileSystem) Contains(fs.FsTarget, fs.FsTarget) bool { return true }

func (f *opaqueFileSystem) Stat(context.Context, fs.FsTarget) (*fs.FsInfo, error) { return f.info, nil }

func (f *opaqueFileSystem) Lstat(context.Context, string, fs.ResolveOptions) (*fs.FsPathInfo, error) {
	return nil, nil
}

func (f *opaqueFileSystem) ReadText(context.Context, fs.FsTarget) (string, error) { return "", nil }

func (f *opaqueFileSystem) StreamText(context.Context, fs.FsTarget) (fs.TextStream, error) {
	return nil, nil
}

func (f *opaqueFileSystem) ReadByteRange(context.Context, fs.FsTarget, fs.ByteRange) ([]byte, error) {
	return nil, nil
}

func (f *opaqueFileSystem) ListDir(context.Context, fs.FsTarget) ([]fs.FsDirEntry, error) {
	return nil, nil
}

func (f *opaqueFileSystem) WriteText(context.Context, fs.FsTarget, string, *fs.FsWriteIntent, *sandbox.SandboxExecutionPolicy) (fs.FsWriteOutcome, error) {
	return fs.FsWriteOutcome{}, nil
}

func (f *opaqueFileSystem) EditText(context.Context, fs.FsTarget, fs.FsEditRequest, *fs.FsVersion, *sandbox.SandboxExecutionPolicy) (fs.FsEditOutcome, error) {
	return fs.FsEditOutcome{}, nil
}

func (f *opaqueFileSystem) PatchText(context.Context, fs.FsTarget, []fspatch.PatchHunk, *fs.FsVersion, *sandbox.SandboxExecutionPolicy) (fs.FsEditOutcome, error) {
	return fs.FsEditOutcome{}, nil
}

func (f *opaqueFileSystem) DeleteFile(context.Context, fs.FsTarget, *fs.FsVersion, *sandbox.SandboxExecutionPolicy) (fs.FsDeleteOutcome, error) {
	return fs.FsDeleteOutcome{}, nil
}

func (f *opaqueFileSystem) MoveFile(context.Context, fs.FsTarget, fs.FsTarget, fs.MoveOptions, *sandbox.SandboxExecutionPolicy) (fs.FsMoveOutcome, error) {
	return fs.FsMoveOutcome{}, nil
}

func (f *opaqueFileSystem) ReadBytes(_ context.Context, _ fs.FsTarget, maxBytes int64) ([]byte, error) {
	f.readMax = append(f.readMax, maxBytes)
	return f.read()
}

// mountOpaqueMedia composes the fixture over a scripted filesystem provider.
func mountOpaqueMedia(t *testing.T, provider fs.FileSystem) *mediaRoute {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mount(t, root, session.Plugin{}, nil)
	mount(t, root, sp.Plugin{}, nil)
	mount(t, root, &agent.Plugin{}, nil)
	mount(t, root, llm.Plugin{}, nil)
	mount(t, root, &commands.Plugin{}, nil)
	mount(t, root, connection.Plugin{}, nil)
	mount(t, root, &agentdefaultmodel.Plugin{}, map[string]any{
		"provider": defaultSelection.Provider, "model": defaultSelection.Model,
	})
	if _, err := root.Provide(attachment.Key, attachment.AttachmentStore(&testAttachmentStore{limits: mediaLimits})); err != nil {
		t.Fatal(err)
	}
	mount(t, root, fileupload.Plugin{}, nil)
	if _, err := root.Provide(sessionpersistence.Key, sessionpersistence.SessionPersistence(newSpecPersistence())); err != nil {
		t.Fatal(err)
	}
	engine, err := sessionquery.NewSessionQueryEngine(root, sessionquery.Config{}, stubSearchBackend{})
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.Provide(); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Provide(fs.Key, provider); err != nil {
		t.Fatal(err)
	}
	if _, err := NewSessionController(root, Options{ListWorkSliceMs: DefaultListWorkSliceMs}); err != nil {
		t.Fatal(err)
	}
	conn, ok := cordis.Get(root, connection.Key)
	if !ok || conn == nil {
		t.Fatal("connection service is not mounted")
	}
	return &mediaRoute{conn: conn, shared: conn.CreateSharedFetchHandler(connection.APIPath)}
}

// TestMediaReferencesReadsOpaqueTargetsAndPreservesProviderFailures ports "reads
// opaque remote targets through ctx.fs and preserves provider failures": the
// route serves the provider's bytes, maps each typed filesystem failure to its
// status, and lets an unexpected provider error propagate.
func TestMediaReferencesReadsOpaqueTargetsAndPreservesProviderFailures(t *testing.T) {
	target := fs.FsTarget{TargetKey: "opaque-remote-id", DisplayPath: "/remote/photo.png"}
	provider := &opaqueFileSystem{
		target: target,
		info:   &fs.FsInfo{Type: "file", Version: "r1", Size: int64Ptr(int64(len(pngBytes)))},
		read:   func() ([]byte, error) { return pngBytes, nil },
	}
	route := mountOpaqueMedia(t, provider)
	versioned := func() string {
		return fileURL("/remote/photo.png") + "&v=r1"
	}
	response := route.raw(t, http.MethodGet, versioned())
	if got := bodyOf(t, response); got != string(pngBytes) {
		t.Fatalf("body = %q, want the provider's bytes", got)
	}
	if len(provider.readMax) != 1 || provider.readMax[0] != int64(mediaLimits.MaxImageBytes) {
		t.Fatalf("readBytes limits = %v, want the deployment's image cap", provider.readMax)
	}

	cases := []struct {
		code   string
		status int
	}{
		{"FS_PERMISSION_DENIED", http.StatusForbidden},
		{"FS_SANDBOX_DENIED", http.StatusForbidden},
		{"FS_NOT_FOUND", http.StatusNotFound},
		{"FS_NOT_REGULAR_FILE", http.StatusForbidden},
		{"FS_TOO_LARGE", http.StatusRequestEntityTooLarge},
		{"FS_IO_ERROR", http.StatusInternalServerError},
	}
	for _, testCase := range cases {
		provider.read = func() ([]byte, error) {
			return nil, fs.NewFsError("provider rejected read", testCase.code, nil)
		}
		if got := route.raw(t, http.MethodGet, versioned()).Status; got != testCase.status {
			t.Fatalf("%s status = %d, want %d", testCase.code, got, testCase.status)
		}
	}

	provider.read = func() ([]byte, error) { return nil, errString("provider bug") }
	request, err := http.NewRequest(http.MethodGet, versioned(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := route.shared.Fetch(request, route.conn.BrowserPeer()); err == nil ||
		!strings.Contains(err.Error(), "provider bug") {
		t.Fatalf("unexpected provider failure = %v", err)
	}
}
