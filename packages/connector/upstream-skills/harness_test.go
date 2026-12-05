// Port of DSH packages/connector/upstream-skills/tests/harness.ts: crafted
// commit archives, a pinned set over them, and a local archive host.

package upstreamskills

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type archiveEntry struct {
	path     string
	typeflag byte
	content  string
	linkpath string
}

const root = "skills-repo-0123456789abcdef0123456789abcdef01234567"

var selection = UpstreamSkillSelection{
	Repository: "vendor/skills-repo",
	Commit:     "0123456789abcdef0123456789abcdef01234567",
	Directory:  "skills",
	Exclude:    []string{"skills/alpha/scripts/init.py"},
	License:    "LICENSE",
}

var kept = map[string]string{
	"LICENSE":                      "MIT License\n",
	"skills/alpha/SKILL.md":        "# Alpha\n\nSee references/a.md.\n",
	"skills/alpha/references/a.md": "多字节内容\n",
	"skills/beta/SKILL.md":         "# Beta\n",
}

func tarball(t *testing.T, entries []archiveEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for _, e := range entries {
		flag := e.typeflag
		if flag == 0 {
			flag = tar.TypeReg
		}
		h := &tar.Header{Name: e.path, Typeflag: flag, Mode: 0o644, ModTime: time.Unix(0, 0), Linkname: e.linkpath, Format: tar.FormatUSTAR}
		if flag == tar.TypeReg {
			h.Size = int64(len(e.content))
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Size > 0 {
			if _, err := tw.Write([]byte(e.content)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	_ = zw.Close()
	return buf.Bytes()
}

func sortedPaths(files map[string]string) []string {
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	return paths
}

func repository(t *testing.T, files map[string]string) []byte {
	entries := []archiveEntry{
		{path: root + "/", typeflag: tar.TypeDir},
		{path: root + "/README.md", content: "upstream readme\n"},
		{path: root + "/bin/", typeflag: tar.TypeDir},
		{path: root + "/bin/cli", typeflag: tar.TypeSymlink, linkpath: "../dist/cli"},
		{path: root + "/skills/", typeflag: tar.TypeDir},
		{path: root + "/skills/alpha/scripts/init.py", content: "print(\"init\")\n"},
	}
	for _, p := range sortedPaths(files) {
		entries = append(entries, archiveEntry{path: root + "/" + p, content: files[p]})
	}
	return tarball(t, entries)
}

func pin(files map[string]string) UpstreamSkillSet {
	hash := sha256.New()
	var total int64
	for _, p := range sortedPaths(files) {
		data := []byte(files[p])
		total += int64(len(data))
		hash.Write([]byte(p + "\x00" + strconv.Itoa(len(data)) + "\x00"))
		hash.Write(data)
	}
	return UpstreamSkillSet{UpstreamSkillSelection: selection, Bytes: total, Sha256: hex.EncodeToString(hash.Sum(nil))}
}

// archiveHost is a local archive host whose routes a test replaces; unknown
// paths answer 404.
type archiveHost struct {
	*httptest.Server
	mu       sync.Mutex
	routes   map[string]http.HandlerFunc
	requests []string
}

func startHost(t *testing.T) *archiveHost {
	h := &archiveHost{routes: map[string]http.HandlerFunc{}}
	h.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		h.requests = append(h.requests, r.URL.Path)
		route := h.routes[r.URL.Path]
		h.mu.Unlock()
		if route == nil {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		route(w, r)
	}))
	t.Cleanup(h.Close)
	// Requests to the HTTPS test prefix go to this host.
	hook := func(ctx context.Context, url string) (*http.Response, error) {
		return get(ctx, strings.Replace(url, base, h.URL, 1))
	}
	fetchHook.Store(&hook)
	t.Cleanup(func() { fetchHook.Store(nil) })
	return h
}

func (h *archiveHost) route(path string, handler http.HandlerFunc) {
	h.mu.Lock()
	h.routes[path] = handler
	h.mu.Unlock()
}

func serve(body []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "application/x-gzip")
		_, _ = w.Write(body)
	}
}

func archivePath(set UpstreamSkillSelection, prefix string) string {
	return prefix + "/" + set.Repository + "/tar.gz/" + set.Commit
}
