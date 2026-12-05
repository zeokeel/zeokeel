// Port of DSH packages/api/workspace-files/tests/list.spec.ts and descent.spec.ts.

package workspacefiles

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func listingJSON(t *testing.T, service *WorkspaceFiles, scope *WorkspaceFileScope, path string) string {
	t.Helper()
	listing, err := service.List(bg(), scope, path)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(listing)
	return string(data)
}

func TestListHappyPath(t *testing.T) {
	h := openWorkspace(t)
	service := h.endpoint(defaultConfig())
	if got := listingJSON(t, service, h.scope, h.workspace); got != `{"path":"","entries":[],"truncated":false}` {
		t.Fatal(got)
	}
	_ = os.Mkdir(filepath.Join(h.workspace, "src"), 0o755)
	h.write("notes.txt", "hello")
	h.write(".hidden", "")
	if got := listingJSON(t, service, h.scope, "."); got != `{"path":"","entries":[{"name":".hidden","type":"file","size":0},{"name":"notes.txt","type":"file","size":5},{"name":"src","type":"directory"}],"truncated":false}` {
		t.Fatal(got)
	}
	h.write("src/my dir/子目录/a.ts", "")
	if got := listingJSON(t, service, h.scope, "src/my dir/子目录"); got != `{"path":"src/my dir/子目录","entries":[{"name":"a.ts","type":"file","size":0}],"truncated":false}` {
		t.Fatal(got)
	}
}

func TestListLinks(t *testing.T) {
	h := openWorkspace(t)
	service := h.endpoint(defaultConfig())
	h.write("real.txt", "x")
	_ = os.Mkdir(filepath.Join(h.workspace, "dir"), 0o755)
	h.symlink(filepath.Join(h.workspace, "real.txt"), filepath.Join(h.workspace, "to-file"))
	h.symlink(filepath.Join(h.workspace, "dir"), filepath.Join(h.workspace, "to-dir"))
	h.symlink(filepath.Join(h.workspace, "missing"), filepath.Join(h.workspace, "dangling"))
	if got := listingJSON(t, service, h.scope, "."); got != `{"path":"","entries":[{"name":"dangling","type":"other"},{"name":"dir","type":"directory"},{"name":"real.txt","type":"file","size":1},{"name":"to-dir","type":"directory"},{"name":"to-file","type":"file","size":1}],"truncated":false}` {
		t.Fatal(got)
	}
	h.write("real-dir/child.txt", "x")
	h.symlink(filepath.Join(h.workspace, "real-dir"), filepath.Join(h.workspace, "dir-link"))
	if got := listingJSON(t, service, h.scope, "dir-link"); got != `{"path":"real-dir","entries":[{"name":"child.txt","type":"file","size":1}],"truncated":false}` {
		t.Fatal(got)
	}
	h.write(filepath.Join(h.outside, "nested", "child.txt"), "x")
	h.symlink(h.outside, filepath.Join(h.workspace, "escape"))
	if got := listingJSON(t, service, h.scope, "escape"); got != `{"path":"escape","entries":[{"name":"nested","type":"directory"}],"truncated":false}` {
		t.Fatal(got)
	}
	if got := listingJSON(t, service, h.scope, filepath.Join(h.workspace, "escape", "nested")); got != `{"path":"escape/nested","entries":[{"name":"child.txt","type":"file","size":1}],"truncated":false}` {
		t.Fatal(got)
	}
	h.symlink(filepath.Join(h.workspace, "dir"), filepath.Join(h.outside, "back"))
	if got := listingJSON(t, service, h.scope, "escape/back"); got != `{"path":"dir","entries":[],"truncated":false}` {
		t.Fatal(got)
	}
	for _, path := range []string{"escape/..", h.workspace + "/escape/.."} {
		_, err := service.List(bg(), h.scope, path)
		if code, details := failureOf(t, err); code != CodeOutsideWorkspace || details["path"] != path {
			t.Fatal(path, code, details)
		}
	}
}

func TestListEntryCap(t *testing.T) {
	h := openWorkspace(t)
	config := defaultConfig()
	config.MaxEntries = 2
	service := h.endpoint(config)
	for _, name := range []string{"a", "b"} {
		h.write(name, "")
	}
	if listing, _ := service.List(bg(), h.scope, "."); len(listing.Entries) != 2 || listing.Truncated {
		t.Fatal(listing)
	}
	for _, name := range []string{"c", "d", "e"} {
		h.write(name, "")
	}
	if listing, _ := service.List(bg(), h.scope, "."); len(listing.Entries) != 2 || listing.Entries[1].Name != "b" || !listing.Truncated {
		t.Fatal(listing)
	}
}

func TestListGates(t *testing.T) {
	h := openWorkspace(t)
	service := h.endpoint(defaultConfig())
	_ = os.Mkdir(filepath.Join(h.workspace, "vanishing"), 0o755)
	h.symlink(filepath.Join(h.workspace, "vanishing"), filepath.Join(h.workspace, "dangling"))
	_ = os.Remove(filepath.Join(h.workspace, "vanishing"))
	h.write("notes.txt", "hello")
	for _, c := range []struct{ path, code, kind string }{
		{h.outside, CodeOutsideWorkspace, ""},
		{"..", CodeOutsideWorkspace, ""},
		{"~", CodeOutsideWorkspace, ""},
		{"~/", CodeOutsideWorkspace, ""},
		{"dangling", CodeNotDirectory, "symlink"},
		{"notes.txt", CodeNotDirectory, "file"},
		{"nope", CodeNotFound, ""},
		{"", "gateway/bad-request", ""},
	} {
		_, err := service.List(bg(), h.scope, c.path)
		code, details := failureOf(t, err)
		if code != c.code || (c.kind != "" && details["kind"] != c.kind) {
			t.Fatalf("%s: %s %v", c.path, code, details)
		}
	}
}

func TestWorkspaceDescent(t *testing.T) {
	const none = "\x00undefined"
	for _, c := range [][3]string{
		{"/work/app", "/work/app", ""},
		{"/work/app/", "/work/app/src", "src"},
		{"/work/app", "/work/app/src/lib", "src/lib"},
		{"/", "/etc", "etc"},
		{"/work/app", "/work/app//src/./lib", "src/lib"},
		{"/work/app", "/work/app/link/..", none},
		{"/work/app", "/work/app/link/../src", none},
		{"/work/app", "/work/app/src/..hidden", "src/..hidden"},
		{"/ws/../ws/./sub", "/ws/../ws/./sub/link/nested", "link/nested"},
		{"/ws/../ws/./sub", "/ws/sub/link", none},
		{"/work/app", "/work", none},
		{"/work/app", "/work/other", none},
		{"/work/app", "/work/app-two", none},
		{"/work/app", "/home/user", none},
		{`C:\Work\App`, `C:\Work\App`, ""},
		{`C:\Work\App`, `C:\Work\App\src\lib`, "src/lib"},
		{`C:\`, `C:\Users`, "Users"},
		{`\\server\share\app`, `\\server\share\app\src`, "src"},
		{`C:\Work\App`, `C:\Work\App\link\..\src`, none},
		{`C:\Work\App`, `c:\work\app\src`, none},
		{`C:\Work\App`, `C:\Work`, none},
		{`C:\Work\App`, `D:\Work\App\src`, none},
		{`\\server\share\workspace`, `C:\outside`, none},
		{"//server/share/workspace", `C:\outside`, none},
		{"//tmp/x", "/etc", none},
		{"work/app", "work/app/src", none},
		{"ssh://host/work/app", "ssh://host/work/app/src", none},
		{"/work/app", `/work/app/src\..\lib`, `src\..\lib`},
	} {
		got, ok := WorkspaceDescent(c[0], c[1])
		if !ok {
			got = none
		}
		if got != c[2] {
			t.Errorf("WorkspaceDescent(%q, %q) = %q, want %q", c[0], c[1], got, c[2])
		}
	}
}

func TestWin32PathHelpers(t *testing.T) {
	if got := win32Resolve(win32Dirname(`C:\w\docs\a.html`), "img/b.png"); got != `C:\w\docs\img\b.png` {
		t.Fatal(got)
	}
	if got := win32Resolve(win32Dirname(`C:\w\a.html`), "../x.png"); got != `C:\x.png` {
		t.Fatal(got)
	}
	if got := win32Resolve(win32Dirname(`\\srv\share\a.html`), "b.png"); got != `\\srv\share\b.png` {
		t.Fatal(got)
	}
}
