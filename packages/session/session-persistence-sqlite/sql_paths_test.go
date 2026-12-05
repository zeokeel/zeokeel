// Port of DSH session-persistence-sqlite/tests/sql.spec.ts and tests/paths.spec.ts:
// the packaged SQL files are exactly the ones under resources/sql, keep DSH's
// naming and shape, and the artifact paths escape arbitrary Session ids while
// rejecting empty components.

package sessionpersistencesqlite

import (
	"io/fs"
	"os"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	jsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
)

// storedSQLFiles lists the embedded SQL files as names without the extension.
func storedSQLFiles(t *testing.T) []string {
	t.Helper()
	var out []string
	err := fs.WalkDir(sqlFS, "resources/sql", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".sql") {
			return nil
		}
		out = append(out, strings.TrimSuffix(strings.TrimPrefix(path, "resources/sql/"), ".sql"))
		return nil
	})
	must(t, err)
	return out
}

func TestSQLFilesAreTheStoredOnes(t *testing.T) {
	files := storedSQLFiles(t)
	seen := map[string]bool{}
	for _, name := range files {
		if seen[name] {
			t.Fatalf("duplicate declared file %q", name)
		}
		seen[name] = true
		text := SqlFiles{}.Text(name)
		if !strings.HasPrefix(text, "-- ") {
			t.Fatalf("%s does not start with a comment", name)
		}
		hasStatement := false
		for _, line := range strings.Split(text, "\n") {
			if line != "" && !strings.HasPrefix(strings.TrimLeft(line, " \t"), "--") {
				hasStatement = true
			}
		}
		if !hasStatement {
			t.Fatalf("%s holds no statement", name)
		}
		if !strings.HasSuffix(text, "\n") || strings.HasSuffix(text, "\n\n") {
			t.Fatalf("%s does not end with exactly one newline", name)
		}
	}
}

func TestSQLFileNamesAreKebabCaseByFolder(t *testing.T) {
	kebab := func(folder string) bool {
		parts := strings.Split(folder, "/")
		if len(parts) < 2 {
			return false
		}
		for _, segment := range parts {
			if segment == "" {
				return false
			}
			for _, r := range segment {
				if !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9') && r != '-' {
					return false
				}
			}
		}
		return true
	}
	for _, name := range storedSQLFiles(t) {
		parts := strings.SplitN(name, "/", 2)
		validFolder := parts[0] == "schema" || parts[0] == "store" || parts[0] == "derived" || parts[0] == "cold" ||
			(parts[0] == "upgrade" && strings.Contains(parts[1], "-to-"))
		if !validFolder || !kebab(name) {
			t.Fatalf("unexpected SQL file name %q", name)
		}
	}
}

func TestSQLFilesReadOnceAndNameAMissingFile(t *testing.T) {
	files := SqlFiles{}
	first := files.Text("store/session-by-id")
	if files.Text("store/session-by-id") != first {
		t.Fatal("the same file read twice differs")
	}
	if !strings.Contains(first, "FROM session_heads WHERE session_id = ?") {
		t.Fatalf("session-by-id text %q", first)
	}
	defer func() {
		recovered := recover()
		if recovered == nil {
			t.Fatal("a missing file did not panic")
		}
		message, ok := recovered.(string)
		if !ok || message != `SQL file "resources/sql/store/absent.sql" of the SQLite Session persistence package cannot be read` {
			t.Fatalf("panic %v", recovered)
		}
	}()
	_ = files.Text("store/absent")
}

func TestSessionDirEscapesIdentifiers(t *testing.T) {
	if _, err := jsonl.EncodeSegment(""); err == nil || !strings.Contains(err.Error(), "empty path segment") {
		t.Fatalf("empty segment: %v", err)
	}
	cases := map[string]string{".": "~002E", "..": "~002E~002E", "a/~": "a~002F~007E"}
	for raw, want := range cases {
		if got, err := jsonl.EncodeSegment(raw); err != nil || got != want {
			t.Fatalf("EncodeSegment(%q) = %q, %v", raw, got, err)
		}
	}
	if _, err := jsonl.ProjectKey(""); err == nil || !strings.Contains(err.Error(), "empty project path") {
		t.Fatalf("empty project: %v", err)
	}
	if got, _ := jsonl.ProjectKey("/"); got != "--root--" {
		t.Fatalf("root project key %q", got)
	}
	if got, _ := jsonl.ProjectKey("/开发/~agent"); got != "--~5F00~53D1-~007Eagent--" {
		t.Fatalf("unicode project key %q", got)
	}
	if got, _ := jsonl.ProjectKey(`C:\work\agent`); got != "--C-work-agent--" {
		t.Fatalf("windows project key %q", got)
	}
	dir, err := jsonl.SessionDir("/root", "", session.SessionID("id"))
	must(t, err)
	want := "/root/_no-cwd/id"
	if os.PathSeparator != '/' {
		want = strings.ReplaceAll(want, "/", `\`)
	}
	if dir != want {
		t.Fatalf("session dir %q, want %q", dir, want)
	}
}
