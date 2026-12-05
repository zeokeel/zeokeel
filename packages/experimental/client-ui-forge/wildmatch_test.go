// Port of DSH packages/experimental/client-ui-forge/tests/wildmatch.host.spec.ts.

package clientuiforge

import "testing"

func TestWildmatchKeepsStarWithinOneSegment(t *testing.T) {
	match, ok := Wildmatch("*.go")
	if !ok {
		t.Fatal("pattern did not compile")
	}
	if !match("main.go") || match("src/main.go") {
		t.Fatal("a single star must not cross a slash")
	}
	if !match(".hidden.go") {
		t.Fatal("a star matches a leading dot")
	}
}

func TestWildmatchCrossesSegmentsWithDoubleStar(t *testing.T) {
	match, ok := Wildmatch("**/*.spec.*")
	if !ok {
		t.Fatal("pattern did not compile")
	}
	if !match("a.spec.ts") || !match("src/deep/a.spec.ts") {
		t.Fatal("**/ also matches no directory at all")
	}
	if match("src/a.spec") {
		t.Fatal("the trailing star must match something")
	}
	crossing, ok := Wildmatch("a/**")
	if !ok {
		t.Fatal("pattern did not compile")
	}
	if !crossing("a/b/c") {
		t.Fatal("a trailing ** crosses segments")
	}
}

func TestWildmatchBracketSets(t *testing.T) {
	match, ok := Wildmatch("file[0-9]?.txt")
	if !ok {
		t.Fatal("pattern did not compile")
	}
	if !match("file1a.txt") || match("filex.txt") || match("file1/.txt") {
		t.Fatal("the set and ? must work without crossing a slash")
	}
	negated, ok := Wildmatch("[!a]bc")
	if !ok {
		t.Fatal("pattern did not compile")
	}
	if !negated("xbc") || negated("abc") {
		t.Fatal("! negates the set")
	}
	classes, ok := Wildmatch("[[:digit:]]*")
	if !ok {
		t.Fatal("pattern did not compile")
	}
	if !classes("9lives") || classes("nine") {
		t.Fatal("a POSIX class matches its members")
	}
}

func TestWildmatchEscapesAndLiterals(t *testing.T) {
	match, ok := Wildmatch(`a\*b`)
	if !ok {
		t.Fatal("pattern did not compile")
	}
	if !match("a*b") || match("axb") {
		t.Fatal(`\ makes the next character literal`)
	}
	literal, ok := Wildmatch("a+b(c)")
	if !ok {
		t.Fatal("pattern did not compile")
	}
	if !literal("a+b(c)") {
		t.Fatal("other characters are literal")
	}
	if _, ok := Wildmatch("a[b"); ok {
		t.Fatal("an unterminated set matches nothing")
	}
}
