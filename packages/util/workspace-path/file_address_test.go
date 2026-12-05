// Port of DSH packages/util/workspace-path/tests/file-address.spec.ts.

package workspacepath

import "testing"

func expectParsed(t *testing.T, address string, want FileAddress) {
	t.Helper()
	got, ok := ParseFileAddress(address)
	if !ok || got != want {
		t.Fatalf("ParseFileAddress(%q) = %+v %v, want %+v", address, got, ok, want)
	}
}

func expectString(t *testing.T, got, want string) {
	t.Helper()
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestRoundTripsASessionRelativePathWithEncodedSegments(t *testing.T) {
	address := SessionFileAddress("s 1", "w/a b#c?.txt")
	expectString(t, address, "dsh-resource://file/session/s%201/w/a%20b%23c%3F.txt")
	expectParsed(t, address, FileAddress{Scope: ScopeSession, SessionID: "s 1", Path: "w/a b#c?.txt"})
}

func TestDropsALeadingDotSlashAndNamesTheRootWithAnEmptyPath(t *testing.T) {
	expectString(t, SessionFileAddress("s", "./src/a.ts"), "dsh-resource://file/session/s/src/a.ts")
	expectString(t, SessionFileAddress("s", "././../outside/a.txt"), "dsh-resource://file/session/s/../outside/a.txt")
	expectString(t, SessionFileAddress("s", `src\a.ts`), "dsh-resource://file/session/s/src/a.ts")
	expectString(t, SessionFileAddress("s", ""), "dsh-resource://file/session/s/")
	expectParsed(t, "dsh-resource://file/session/s/", FileAddress{Scope: ScopeSession, SessionID: "s", Path: ""})
}

func TestRoundTripsAbsolutePathsInASessionAddress(t *testing.T) {
	for _, c := range [][3]string{
		{"/etc/hosts", "/etc/hosts", "dsh-resource://file/session/s//etc/hosts"},
		{"/", "/", "dsh-resource://file/session/s//"},
		{`C:\w\x.ts`, "C:/w/x.ts", "dsh-resource://file/session/s/C:/w/x.ts"},
		{`\\server\share\x.ts`, "//server/share/x.ts", "dsh-resource://file/session/s///server/share/x.ts"},
		{"/a b#c?%.txt", "/a b#c?%.txt", "dsh-resource://file/session/s//a%20b%23c%3F%25.txt"},
	} {
		address := SessionFileAddress("s", c[0])
		expectString(t, address, c[2])
		expectParsed(t, address, FileAddress{Scope: ScopeSession, SessionID: "s", Path: c[1]})
	}
}

func TestGivesTheSameAbsolutePathDifferentAddressesInDifferentSessions(t *testing.T) {
	expectString(t, SessionFileAddress("s1", "/etc/hosts"), "dsh-resource://file/session/s1//etc/hosts")
	expectString(t, SessionFileAddress("s2", "/etc/hosts"), "dsh-resource://file/session/s2//etc/hosts")
}

func TestKeepsTheSessionIDAndTheUnresolvedPath(t *testing.T) {
	for _, path := range []string{"../outside/a.txt", "dir/../outside/a.txt", "dir/./a.txt", "/workspace/../outside/a.txt",
		"C:/workspace/../outside/a.txt", "//server/share/workspace/../outside/a.txt"} {
		expectParsed(t, SessionFileAddress("s 1", path), FileAddress{Scope: ScopeSession, SessionID: "s 1", Path: path})
	}
}

func TestKeepsTheUnresolvedAbsolutePathWithoutASession(t *testing.T) {
	for _, path := range []string{"/workspace/../outside/a.txt", "C:/workspace/../outside/a.txt", "//server/share/workspace/../outside/a.txt"} {
		expectParsed(t, AbsoluteFileAddress(path), FileAddress{Scope: ScopeAbsolute, Path: path})
	}
}

func TestDecodesOnceWithoutResolvingDotSegments(t *testing.T) {
	for _, c := range [][2]string{
		{"./a.txt", "./a.txt"},
		{"%2e%2E/outside/a.txt", "../outside/a.txt"},
		{"dir/%2E/a.txt", "dir/./a.txt"},
		{"%252e%252e/a.txt", "%2e%2e/a.txt"},
		{"a%2Fb%5Cc.txt", `a/b\c.txt`},
	} {
		expectParsed(t, "dsh-resource://file/session/s%2F1/"+c[0], FileAddress{Scope: ScopeSession, SessionID: "s/1", Path: c[1]})
	}
}

func TestIgnoresTheLiteralSuffix(t *testing.T) {
	for _, suffix := range []string{"?download=1#section", "#section?download=1", "?ignored=%E0%A4%A", "#ignored=%ZZ"} {
		expectParsed(t, "dsh-resource://file/session/s/dir/../a%3Fb%23c%25.txt"+suffix,
			FileAddress{Scope: ScopeSession, SessionID: "s", Path: "dir/../a?b#c%.txt"})
		expectParsed(t, "dsh-resource://file/absolute/workspace/../a%3Fb%23c%25.txt"+suffix,
			FileAddress{Scope: ScopeAbsolute, Path: "/workspace/../a?b#c%.txt"})
	}
}

func TestRoundTripsAnAbsolutePOSIXPath(t *testing.T) {
	address := AbsoluteFileAddress("/home/me/notes.md")
	expectString(t, address, "dsh-resource://file/absolute/home/me/notes.md")
	expectParsed(t, address, FileAddress{Scope: ScopeAbsolute, Path: "/home/me/notes.md"})
}

func TestRoundTripsAnAbsoluteWindowsDrivePath(t *testing.T) {
	address := AbsoluteFileAddress(`C:\w\x.ts`)
	expectString(t, address, "dsh-resource://file/absolute/C:/w/x.ts")
	expectParsed(t, address, FileAddress{Scope: ScopeAbsolute, Path: "C:/w/x.ts"})
}

func TestKeepsAUNCPathsIdentityInAnAbsoluteAddress(t *testing.T) {
	address := AbsoluteFileAddress(`\\server\share\x.ts`)
	expectString(t, address, "dsh-resource://file/absolute//server/share/x.ts")
	expectParsed(t, address, FileAddress{Scope: ScopeAbsolute, Path: "//server/share/x.ts"})
}

func TestDecodesEitherSpellingOfAPathSegment(t *testing.T) {
	for _, c := range [][2]string{
		{"dsh-resource://file/session/s/w/a+b.txt", "w/a+b.txt"},
		{"dsh-resource://file/session/s/w/a%2Bb.txt", "w/a+b.txt"},
		{"dsh-resource://file/absolute/w/a%2Bb.txt", "/w/a+b.txt"},
	} {
		got, ok := ParseFileAddress(c[0])
		if !ok || got.Path != c[1] {
			t.Fatalf("%s: %+v", c[0], got)
		}
	}
}

func TestRejectsInvalidAddresses(t *testing.T) {
	for _, address := range []string{
		"dsh-resource://terminal/session/s/1",
		"dsh-resource://File/session/s/w/x.ts",
		"DSH-RESOURCE://file/session/s/w/x.ts",
		"dsh-resource://file/shared/s/w/x",
		"file://sessions/s/w/x.ts",
		"file:///w/x.ts",
		"dsh-resource://file/session/s",
		"dsh-resource://file/session",
		"dsh-resource://file/session//a.txt",
		"dsh-resource://file/absolute",
		"dsh-resource://file/absolute/",
		"dsh-resource://file/absolute//",
		"dsh-resource://file",
		"sidebar://files",
		"notes.txt",
		"dsh-resource://file/session/s/%E0%A4%A",
		"dsh-resource://file/session/%/a.txt",
		"dsh-resource://file/absolute/a%ZZ.txt",
	} {
		if got, ok := ParseFileAddress(address); ok {
			t.Errorf("accepted %q as %+v", address, got)
		}
	}
}
