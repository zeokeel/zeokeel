// Port of DSH packages/experimental/client-ui-forge/tests/diff.host.spec.ts.

package clientuiforge

import (
	"encoding/json"
	"strings"
	"testing"
)

const samplePatch = `diff --git a/src/main.go b/src/main.go
index 1111111..2222222 100644
--- a/src/main.go
+++ b/src/main.go
@@ -1,3 +1,4 @@
 package main
+// changed
 func main() {
-	old()
+	new()
diff --git a/added.txt b/added.txt
new file mode 100644
index 0000000..3333333
--- /dev/null
+++ b/added.txt
@@ -0,0 +1,2 @@
+one
+two
diff --git a/gone.txt b/gone.txt
deleted file mode 100644
index 4444444..0000000
--- a/gone.txt
+++ /dev/null
@@ -1,1 +0,0 @@
-bye
diff --git a/old/name.go b/new/name.go
similarity index 100%
rename from old/name.go
rename to new/name.go
diff --git a/logo.png b/logo.png
index 5555555..6666666 100644
Binary files a/logo.png and b/logo.png differ
diff --git a/script.sh b/script.sh
old mode 100644
new mode 100755
`

func TestParseDiffSections(t *testing.T) {
	files, err := ParseDiff(samplePatch)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 6 {
		t.Fatalf("got %d files, want 6", len(files))
	}
	main := files[0]
	if main.Path != "src/main.go" || main.Status != DiffModified || main.Additions != 2 || main.Deletions != 1 {
		t.Fatalf("modified file = %+v", main)
	}
	if len(main.Hunks) != 1 || main.Hunks[0].OldStart != 1 || main.Hunks[0].NewLines != 4 ||
		main.Hunks[0].Lines[1] != "+// changed" {
		t.Fatalf("hunk = %+v", main.Hunks[0])
	}
	added := files[1]
	if added.Path != "added.txt" || added.Status != DiffAdded || added.Additions != 2 || added.Deletions != 0 {
		t.Fatalf("added file = %+v", added)
	}
	deleted := files[2]
	if deleted.Path != "gone.txt" || deleted.Status != DiffDeleted || deleted.Additions != 0 || deleted.Deletions != 1 {
		t.Fatalf("deleted file = %+v", deleted)
	}
	renamed := files[3]
	if renamed.Status != DiffRenamed || renamed.Path != "new/name.go" || renamed.PreviousPath == nil || *renamed.PreviousPath != "old/name.go" {
		t.Fatalf("renamed file = %+v", renamed)
	}
	binary := files[4]
	if !binary.Binary || binary.Status != DiffModified {
		t.Fatalf("binary file = %+v", binary)
	}
	mode := files[5]
	if mode.Path != "script.sh" || len(mode.Hunks) != 0 {
		t.Fatalf("mode-only file = %+v", mode)
	}
}

func TestParseDiffDigestCoversContentIdentity(t *testing.T) {
	filesA, err := ParseDiff(samplePatch)
	if err != nil {
		t.Fatal(err)
	}
	filesB, err := ParseDiff(samplePatch)
	if err != nil {
		t.Fatal(err)
	}
	if filesA[0].Digest != filesB[0].Digest || filesA[4].Digest != filesB[4].Digest {
		t.Fatal("equal diffs must digest equally")
	}
	changed := strings.Replace(samplePatch, "+// changed", "+// changed twice", 1)
	filesC, err := ParseDiff(changed)
	if err != nil {
		t.Fatal(err)
	}
	if filesA[0].Digest == filesC[0].Digest {
		t.Fatal("a changed hunk must change the digest")
	}
	if len(filesA[0].Digest) != 32 {
		t.Fatalf("digest = %q", filesA[0].Digest)
	}
}

func TestParseDiffHunkLineCountsAreChecked(t *testing.T) {
	_, err := ParseDiff("diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1,2 +1,2 @@\n one\n")
	if err == nil {
		t.Fatal("a hunk whose counts do not match must fail as jsdiff does")
	}
}

func TestUntrackedFileAndOversized(t *testing.T) {
	file := UntrackedFile("notes.txt", []byte("a\nb\n"))
	if file.Status != DiffAdded || !file.Untracked || file.Additions != 2 || len(file.Hunks) != 1 {
		t.Fatalf("untracked file = %+v", file)
	}
	if got := file.Hunks[0].Lines; len(got) != 2 || got[0] != "+a" || got[1] != "+b" {
		t.Fatalf("hunk lines = %v", got)
	}
	unterminated := UntrackedFile("notes.txt", []byte("a\nb"))
	if len(unterminated.Hunks[0].Lines) != 3 || unterminated.Hunks[0].Lines[2] != `\ No newline at end of file` {
		t.Fatalf("unterminated lines = %v", unterminated.Hunks[0].Lines)
	}
	empty := UntrackedFile("empty.txt", nil)
	if len(empty.Hunks) != 0 || empty.Additions != 0 {
		t.Fatalf("empty file = %+v", empty)
	}
	binary := UntrackedFile("blob.bin", []byte{1, 0, 2})
	if !binary.Binary || len(binary.Hunks) != 0 {
		t.Fatalf("binary file = %+v", binary)
	}
	oversized := OversizedUntrackedFile("big.txt")
	if !oversized.Oversized || !oversized.Untracked || oversized.Additions != 0 {
		t.Fatalf("oversized file = %+v", oversized)
	}
}

func TestParseNumstat(t *testing.T) {
	files := ParseNumstat("3\t1\tsrc/a.go\x00-\t-\tlogo.png\x001\t2\t\x00old.txt\x00new.txt\x00")
	if len(files) != 3 {
		t.Fatalf("got %+v", files)
	}
	if files[0].Path != "src/a.go" || files[0].Additions != 3 || files[0].Deletions != 1 || files[0].Binary {
		t.Fatalf("counted record = %+v", files[0])
	}
	if files[1].Path != "logo.png" || !files[1].Binary || files[1].Additions != 0 {
		t.Fatalf("binary record = %+v", files[1])
	}
	if files[2].Path != "new.txt" || files[2].Additions != 1 {
		t.Fatalf("rename record = %+v", files[2])
	}
}

func TestRestorable(t *testing.T) {
	if !Restorable(ForgeDiffFile{Status: DiffModified}) || !Restorable(ForgeDiffFile{Status: DiffDeleted}) ||
		!Restorable(ForgeDiffFile{Untracked: true, Status: DiffAdded}) {
		t.Fatal("modified, deleted, and untracked files are restorable")
	}
	if Restorable(ForgeDiffFile{Status: DiffAdded}) || Restorable(ForgeDiffFile{Status: DiffModified, Submodule: true}) {
		t.Fatal("an intent-to-add file and a submodule are not restorable")
	}
}

func TestDiffJSONShape(t *testing.T) {
	file := UntrackedFile("a.txt", []byte("x\n"))
	encoded, err := json.Marshal(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"path":"a.txt"`, `"previousPath":null`, `"status":"added"`, `"untracked":true`,
		`"oversized":false`, `"submodule":false`, `"layer":""`, `"digest":"`} {
		if !strings.Contains(string(encoded), key) {
			t.Fatalf("wire shape lacks %s: %s", key, encoded)
		}
	}
}
