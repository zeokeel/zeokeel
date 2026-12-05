// Port of DSH packages/util/workspace-path/tests/index.spec.ts and
// tests/file-media-url.spec.ts.

package workspacepath

import (
	"net/url"
	"strings"
	"testing"
)

func TestAddressesAFileByItsAbsolutePathWhenKnown(t *testing.T) {
	for _, c := range [][4]string{
		{"s", "/w", "src/a.ts", "dsh-resource://file/session/s//w/src/a.ts"},
		{"s", "/w/", "./src/a.ts", "dsh-resource://file/session/s//w/src/a.ts"},
		{"s", "/w/", "/w/src/a.ts", "dsh-resource://file/session/s//w/src/a.ts"},
		{"s", "/w", "/w", "dsh-resource://file/session/s//w"},
		{"s", "/w", "/work/a.ts", "dsh-resource://file/session/s//work/a.ts"},
		{"s", "", "/etc/hosts", "dsh-resource://file/session/s//etc/hosts"},
		{"s", `C:\w`, "x.ts", "dsh-resource://file/session/s/C:/w/x.ts"},
		{"s", `C:\w`, `C:\w\x.ts`, "dsh-resource://file/session/s/C:/w/x.ts"},
		{"s", `C:\w`, `D:\x.ts`, "dsh-resource://file/session/s/D:/x.ts"},
		{"s", `\\server\share`, "x.ts", "dsh-resource://file/session/s///server/share/x.ts"},
		{"s", `\\server\share`, `\\server\share\x.ts`, "dsh-resource://file/session/s///server/share/x.ts"},
		{"s", "", `\\server\share\x.ts`, "dsh-resource://file/session/s///server/share/x.ts"},
		{"s", "", "src/a.ts", "dsh-resource://file/session/s/src/a.ts"},
		{"s", "", "./src/a.ts", "dsh-resource://file/session/s/src/a.ts"},
	} {
		expectString(t, FileAddressFor(c[0], c[1], c[2]), c[3])
	}
}

func TestKeepsParentSegmentsInTheAddressForTheHostToResolve(t *testing.T) {
	joined := FileAddressFor("s", "/workspace", "../outside/a.txt")
	expectString(t, joined, "dsh-resource://file/session/s//workspace/../outside/a.txt")
	expectParsed(t, joined, FileAddress{Scope: ScopeSession, SessionID: "s", Path: "/workspace/../outside/a.txt"})
	relative := FileAddressFor("s", "", "../outside/a.txt")
	expectString(t, relative, "dsh-resource://file/session/s/../outside/a.txt")
	expectParsed(t, relative, FileAddress{Scope: ScopeSession, SessionID: "s", Path: "../outside/a.txt"})
}

func TestClassifiesAbsolutePaths(t *testing.T) {
	for path, want := range map[string]bool{"/a/b": true, `C:\x\a.ts`: true, "C:/x/a.ts": true, `\\server\share`: true, "src/a.ts": false, "": false} {
		if IsAbsoluteWorkspacePath(path) != want {
			t.Errorf("%q", path)
		}
	}
}

func TestResolvesRelativePathsWithoutChangingAbsolutePaths(t *testing.T) {
	for _, c := range [][3]string{
		{"/w", "src/a.ts", "/w/src/a.ts"},
		{"/w", "././src/a.ts", "/w/src/a.ts"},
		{`C:\w`, `.\src\a.ts`, `C:\w\src\a.ts`},
		{"/w", "../a.ts", "/w/../a.ts"},
		{"/w/", "/abs/a.ts", "/abs/a.ts"},
		{"", "src/a.ts", "src/a.ts"},
		{"/w", `C:\x\a.ts`, `C:\x\a.ts`},
		{"/w", `\\server\share`, `\\server\share`},
		{`C:\`, `src\a.ts`, `C:\src\a.ts`},
		{`C:\work\`, `src\a.ts`, `C:\work\src\a.ts`},
		{"C:/work/", "src/a.ts", "C:/work/src/a.ts"},
	} {
		expectString(t, ResolveWorkspacePath(c[0], c[1]), c[2])
	}
}

func TestAbbreviatesOnlyDescendantsOfAPOSIXHome(t *testing.T) {
	for _, c := range [][3]string{
		{"/Users/u", "/Users/u", "~"},
		{"/Users/u/", "/Users/u", "~"},
		{"/Users/u/Documents/project", "/Users/u", "~/Documents/project"},
		{"/Users/u2/a.ts", "/Users/u", "/Users/u2/a.ts"},
		{"/Users/u/a.ts", "", "/Users/u/a.ts"},
		{"/etc/hosts", "/", "/etc/hosts"},
		{`C:\Users\u\project`, `C:\Users\u`, `C:\Users\u\project`},
		{`\\server\share\u`, `\\server\share\u`, `\\server\share\u`},
	} {
		expectString(t, AbbreviateHomePath(c[0], c[1]), c[2])
	}
}

func TestReadsTheFinalPathSegmentOnBothPathStyles(t *testing.T) {
	expectString(t, WorkspaceTitleOf("/work/project/"), "project")
	expectString(t, WorkspaceTitleOf(`C:\work\project\`), "project")
	expectString(t, WorkspaceTitleOf("/"), "")
}

func TestSplitsAPathForDisplay(t *testing.T) {
	for _, c := range [][3]string{
		{"/work/project/notes.md", "/work/project/", "notes.md"},
		{`C:\work\project\notes.md`, `C:\work\project\`, "notes.md"},
		{`\\host\share/notes.md`, `\\host\share/`, "notes.md"},
		{"/work/project/", "/work/", "project"},
		{"notes.md", "", "notes.md"},
		{"/", "", "/"},
	} {
		if got := PathPartsOf(c[0]); got != (PathParts{Directory: c[1], Name: c[2]}) {
			t.Errorf("%q: %+v", c[0], got)
		}
	}
}

func TestDisplaysRelativeToTheWorkspaceOnlyWithinIt(t *testing.T) {
	for _, c := range [][3]string{
		{"/work/report.txt", "/work", "report.txt"},
		{"/work/reports/result.pdf", "/work/", "reports/result.pdf"},
		{"/work-other/report.txt", "/work", "/work-other/report.txt"},
		{"/other/report.txt", "/work", "/other/report.txt"},
		{"report.txt", "/work", "report.txt"},
		{"/work/report.txt", "", "/work/report.txt"},
		{"/report.txt", "/", "report.txt"},
		{`C:\work\reports\result.pdf`, `C:\work`, `reports\result.pdf`},
		{`\\server\share\report.txt`, `\\server\share`, "report.txt"},
	} {
		expectString(t, RelativizeToCwd(c[0], c[1]), c[2])
	}
}

func TestFileMediaURLPreservesTheDecodedNativePathUnderAMountedApplication(t *testing.T) {
	for _, path := range []string{"/work/测试 文件#100%.png", `C:\work\测试 文件.png`} {
		raw, ok := FileMediaURL("https://host/tools/dsh/", path)
		u, err := url.Parse(raw)
		if !ok || err != nil || u.Path != "/tools/dsh/api/file" || u.Query().Get("path") != path {
			t.Errorf("%q → %q", path, raw)
		}
	}
}

func TestFileMediaURLRejectsANonLocalOrInvalidPath(t *testing.T) {
	for _, path := range []string{"image.png", "//host/image.png", `\\host\image.png`, "/work/\u0000.png", "/work/\n.png"} {
		if raw, ok := FileMediaURL("https://host/", path); ok {
			t.Errorf("%q → %q", path, raw)
		}
	}
}

func TestFileMediaURLServesThroughTheDesktopApplication(t *testing.T) {
	for _, base := range []string{"dsh-app://app/", "dsh-app://app/index.html"} {
		for _, path := range []string{"/work/测试 文件#100%.png", `C:\work\测试 文件.png`} {
			raw, ok := FileMediaURL(base, path)
			u, err := url.Parse(raw)
			if !ok || err != nil || strings.Split(raw, "?")[0] != "dsh-app://app/api/file" || u.Query().Get("path") != path {
				t.Errorf("%q %q → %q", base, path, raw)
			}
		}
	}
}

func TestFileMediaURLRejectsAnUnsupportedApplicationBase(t *testing.T) {
	for _, base := range []string{"file:///app/", "dsh-app://shell/", "dsh-app://app.example/", "dsh-app://app:80/",
		"dsh-app://user@app/", "dsh-app://app@other/", "about:blank"} {
		if raw, ok := FileMediaURL(base, "/work/image.png"); ok {
			t.Errorf("%q → %q", base, raw)
		}
	}
}

func TestEncodeURIComponentMatchesJavaScript(t *testing.T) {
	expectString(t, EncodeURIComponent("a b#c?%:/!~*'()-_.测"), "a%20b%23c%3F%25%3A%2F!~*'()-_.%E6%B5%8B")
	if _, err := DecodeURIComponent("%E0%A4%A"); err == nil {
		t.Fatal("accepted malformed escape")
	}
	if _, err := DecodeURIComponent("%E9a"); err == nil {
		t.Fatal("accepted a partial UTF-8 sequence")
	}
	if got, err := DecodeURIComponent("%E6%B5%8B%2B+"); err != nil || got != "测++" {
		t.Fatalf("got %q %v", got, err)
	}
}
