// Port of DSH tests/diff.spec.ts.

package forgegitlab

import (
	"context"
	"encoding/json"
	"testing"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

var diffContext = context.Background()

// diffVersionOf is the fixture diff version with overrides.
func diffVersionOf(overrides ...map[string]any) DiffVersion {
	version := map[string]any{"id": 41, "head_commit_sha": repeated("a"), "base_commit_sha": repeated("b"),
		"start_commit_sha": repeated("c"), "real_size": "3"}
	for _, override := range overrides {
		for key, value := range override {
			version[key] = value
		}
	}
	parsed, ok := parseDiffVersion(jsonValueFor(version))
	if !ok {
		panic("the fixture version does not parse")
	}
	return parsed
}

// diffFileOf is one changed file as GitLab lists it, modified in place by
// default.
func diffFileOf(overrides ...map[string]any) map[string]any {
	file := map[string]any{
		"old_path": "src/a.ts", "new_path": "src/a.ts", "a_mode": "100644", "b_mode": "100644", "new_file": false,
		"renamed_file": false, "deleted_file": false, "diff": "--- a/src/a.ts\n+++ b/src/a.ts\n@@ -1 +1 @@\n-old\n+new\n",
	}
	for _, override := range overrides {
		for key, value := range override {
			file[key] = value
		}
	}
	return file
}

// jsonValueFor normalizes a fixture to JSON decoding's shapes.
func jsonValueFor(value any) any {
	encoded, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	decoded, isJSON := jsParseJSON(string(encoded))
	if !isJSON {
		panic("fixture is not JSON")
	}
	return decoded
}

// noText reads no file.
func noText(t *testing.T) ReadText {
	return func(commit, path string) (string, *forge.ForgeFailure, error) {
		t.Errorf("readText(%q, %q) was called", commit, path)
		return "", nil, nil
	}
}

func TestFindsTheNewestVersionAtTheExpectedHead(t *testing.T) {
	glab := staticGlab(jsonOutput([]any{jsonValueFor(map[string]any{"id": 41, "head_commit_sha": repeated("a"),
		"base_commit_sha": repeated("b"), "start_commit_sha": repeated("c"), "real_size": "3"})}))
	version, failure, err := NewestVersion(diffContext, NewGitLabApi(glab.run), merge(6), repeated("A"))
	if err != nil || failure != nil {
		t.Fatalf("NewestVersion = %v, %v", failure, err)
	}
	if version.ID != 41 || version.HeadCommitSha != repeated("a") {
		t.Errorf("version = %+v", version)
	}
	if lastArg(glab.recorded()[0]) != mrPath(6)+"/versions?per_page=1" {
		t.Errorf("path = %q", lastArg(glab.recorded()[0]))
	}
}

func TestReportsAVersionListingThatDoesNotNameTheHead(t *testing.T) {
	cases := []struct {
		answer GlabOutput
		want   forge.ForgeFailure
	}{
		{jsonOutput([]any{map[string]any{"id": 41, "head_commit_sha": repeated("d"), "base_commit_sha": repeated("b"),
			"start_commit_sha": repeated("c"), "real_size": "3"}}),
			forge.ForgeFailure{Code: forge.FailureStale,
				Message: "the merge request head moved from " + repeated("a") + " to " + repeated("d")}},
		{jsonOutput([]any{}), forge.ForgeFailure{Code: forge.FailureStale, Message: "merge request 6 has no diff version yet"}},
		{jsonOutput(map[string]any{"message": "nope"}),
			forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "unexpected GitLab response to the diff version listing"}},
		{failed("", 1, "glab: (HTTP 404)"), forge.ForgeFailure{Code: forge.FailureNotFound, Message: "(HTTP 404)"}},
	}
	for _, entry := range cases {
		_, failure, err := NewestVersion(diffContext, NewGitLabApi(staticGlab(entry.answer).run), merge(6), repeated("a"))
		if err != nil || failure == nil || *failure != entry.want {
			t.Errorf("failure = %v, %v; want %+v", failure, err, entry.want)
		}
	}
}

func TestJoinsFilesOrderedByPathWithGitHeaders(t *testing.T) {
	diffs := []any{
		diffFileOf(map[string]any{"old_path": "z.sh", "new_path": "z.sh", "a_mode": "100644", "b_mode": "100755", "diff": ""}),
		diffFileOf(map[string]any{"old_path": "b/new.ts", "new_path": "b/new.ts", "new_file": true, "a_mode": "0", "b_mode": "100644",
			"diff": "--- /dev/null\n+++ b/b/new.ts\n@@ -0,0 +1 @@\n+x"}),
		diffFileOf(map[string]any{"old_path": "b/gone.ts", "new_path": "b/gone.ts", "deleted_file": true, "a_mode": "100644", "b_mode": "0",
			"diff": "--- a/b/gone.ts\n+++ /dev/null\n@@ -1 +0,0 @@\n-x\n"}),
		diffFileOf(map[string]any{"old_path": "old.md", "new_path": "new.md", "renamed_file": true, "diff": ""}),
		diffFileOf(map[string]any{"a_mode": nil, "b_mode": nil}),
		diffFileOf(map[string]any{"old_path": "n.ts", "new_path": "n.ts", "new_file": true, "b_mode": nil, "diff": ""}),
		diffFileOf(map[string]any{"old_path": "d.ts", "new_path": "d.ts", "deleted_file": true, "a_mode": nil, "diff": ""}),
	}
	glab := staticGlab(jsonOutput(map[string]any{"diffs": diffs}))
	patch, failure, err := VersionPatch(diffContext, NewGitLabApi(glab.run), merge(6), diffVersionOf(), noText(t))
	if err != nil || failure != nil {
		t.Fatalf("VersionPatch = %v, %v", failure, err)
	}
	want := joinLines([]string{
		"diff --git a/b/gone.ts b/b/gone.ts", "deleted file mode 100644", "--- a/b/gone.ts", "+++ /dev/null", "@@ -1 +0,0 @@", "-x",
		"diff --git a/b/new.ts b/b/new.ts", "new file mode 100644", "--- /dev/null", "+++ b/b/new.ts", "@@ -0,0 +1 @@", "+x",
		"diff --git a/d.ts b/d.ts", "deleted file mode 100644", "",
		"diff --git a/n.ts b/n.ts", "new file mode 100644", "",
		"diff --git a/old.md b/new.md", "rename from old.md", "rename to new.md", "",
		"diff --git a/src/a.ts b/src/a.ts", "--- a/src/a.ts", "+++ b/src/a.ts", "@@ -1 +1 @@", "-old", "+new",
		"diff --git a/z.sh b/z.sh", "old mode 100644", "new mode 100755", "",
	})
	want = replaceAll(want, "\n\n", "\n")
	if patch != want {
		t.Errorf("patch = %q\nwant %q", patch, want)
	}
	if lastArg(glab.recorded()[0]) != mrPath(6)+"/versions/41?unidiff=true" {
		t.Errorf("path = %q", lastArg(glab.recorded()[0]))
	}
}

func TestKeepsGitLabsOrderForEntriesThatNameTheSamePaths(t *testing.T) {
	glab := staticGlab(jsonOutput(map[string]any{"diffs": []any{
		diffFileOf(map[string]any{"diff": "+first\n"}), diffFileOf(map[string]any{"diff": "+second\n"}),
	}}))
	patch, failure, err := VersionPatch(diffContext, NewGitLabApi(glab.run), merge(6), diffVersionOf(), noText(t))
	if err != nil || failure != nil {
		t.Fatalf("VersionPatch = %v, %v", failure, err)
	}
	if patch != "diff --git a/src/a.ts b/src/a.ts\n+first\ndiff --git a/src/a.ts b/src/a.ts\n+second\n" {
		t.Errorf("patch = %q", patch)
	}
}

func TestComparesACollapsedFileFromItsTexts(t *testing.T) {
	texts := map[string]string{
		repeated("b") + ":src/a.ts": "a\nb\nc\n",
		repeated("a") + ":src/a.ts": "a\nB\nc\n",
		repeated("a") + ":img.png":  "P\x00NG",
		repeated("a") + ":added.ts": "x\n",
	}
	read := func(commit, path string) (string, *forge.ForgeFailure, error) {
		if text, present := texts[commit+":"+path]; present {
			return text, nil, nil
		}
		return "", notFound(path), nil
	}
	glab := staticGlab(jsonOutput(map[string]any{"diffs": []any{
		diffFileOf(map[string]any{"diff": "", "collapsed": true}),
		diffFileOf(map[string]any{"old_path": "img.png", "new_path": "img.png", "new_file": true, "diff": "", "too_large": true}),
		diffFileOf(map[string]any{"old_path": "added.ts", "new_path": "added.ts", "new_file": true, "diff": "", "collapsed": true}),
	}}))
	patch, failure, err := VersionPatch(diffContext, NewGitLabApi(glab.run), merge(6), diffVersionOf(), read)
	if err != nil || failure != nil {
		t.Fatalf("VersionPatch = %v, %v", failure, err)
	}
	want := "diff --git a/added.ts b/added.ts\nnew file mode 100644\n--- /dev/null\n+++ b/added.ts\n@@ -0,0 +1,1 @@\n+x\n" +
		"diff --git a/img.png b/img.png\nnew file mode 100644\nBinary files /dev/null and b/img.png differ\n" +
		"diff --git a/src/a.ts b/src/a.ts\n--- a/src/a.ts\n+++ b/src/a.ts\n@@ -1,3 +1,3 @@\n a\n-b\n+B\n c\n"
	if patch != want {
		t.Errorf("patch = %q\nwant %q", patch, want)
	}
}

func TestPassesOnAFileReadThatFailsOnEitherSide(t *testing.T) {
	failing := func(side string) ReadText {
		return func(commit, path string) (string, *forge.ForgeFailure, error) {
			if commit == side {
				return "", unavailable(side), nil
			}
			return "x", nil, nil
		}
	}
	glab := staticGlab(jsonOutput(map[string]any{"diffs": []any{diffFileOf(map[string]any{"diff": "", "collapsed": true})}}))
	_, failure, err := VersionPatch(diffContext, NewGitLabApi(glab.run), merge(6), diffVersionOf(), failing(repeated("b")))
	if err != nil || failure == nil || failure.Message != repeated("b") {
		t.Errorf("failure = %v, %v", failure, err)
	}
	_, failure, err = VersionPatch(diffContext, NewGitLabApi(glab.run), merge(6), diffVersionOf(), failing(repeated("a")))
	if err != nil || failure == nil || failure.Message != repeated("a") {
		t.Errorf("failure = %v, %v", failure, err)
	}
	deleted := staticGlab(jsonOutput(map[string]any{"diffs": []any{
		diffFileOf(map[string]any{"deleted_file": true, "diff": "", "collapsed": true}),
	}}))
	patch, failure, err := VersionPatch(diffContext, NewGitLabApi(deleted.run), merge(6), diffVersionOf(),
		func(string, string) (string, *forge.ForgeFailure, error) { return "x\n", nil, nil })
	if err != nil || failure != nil {
		t.Fatalf("VersionPatch = %v, %v", failure, err)
	}
	if patch != "diff --git a/src/a.ts b/src/a.ts\ndeleted file mode 100644\n--- a/src/a.ts\n+++ /dev/null\n@@ -1,1 +0,0 @@\n-x\n" {
		t.Errorf("patch = %q", patch)
	}
}

func TestRefusesAVersionOverGitLabsFileLimit(t *testing.T) {
	_, failure, err := VersionPatch(diffContext, NewGitLabApi(staticGlab(jsonOutput(map[string]any{})).run), merge(6),
		diffVersionOf(map[string]any{"real_size": "1000+"}), noText(t))
	if err != nil || failure == nil || *failure != (forge.ForgeFailure{Code: forge.FailureTooLarge,
		Message: "merge request 6 changes more files than GitLab lists"}) {
		t.Errorf("failure = %v, %v", failure, err)
	}
	_, failure, err = VersionPatch(diffContext, NewGitLabApi(staticGlab(jsonOutput(map[string]any{})).run), merge(6),
		diffVersionOf(map[string]any{"real_size": nil}), noText(t))
	if err != nil || failure == nil || *failure != (forge.ForgeFailure{Code: forge.FailureUnavailable,
		Message: "unexpected GitLab response to the diff version"}) {
		t.Errorf("failure = %v, %v", failure, err)
	}
	_, failure, err = VersionPatch(diffContext, NewGitLabApi(staticGlab(failed("", 1, "glab: (HTTP 500)")).run), merge(6),
		diffVersionOf(), noText(t))
	if err != nil || failure == nil || *failure != (forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "(HTTP 500)"}) {
		t.Errorf("failure = %v, %v", failure, err)
	}
}

func TestComparesTwoCommitsOfTheProject(t *testing.T) {
	glab := staticGlab(jsonOutput(map[string]any{"diffs": []any{diffFileOf()}, "compare_timeout": false}))
	patch, failure, err := ComparePatch(diffContext, NewGitLabApi(glab.run), merge(6), repeated("b"), repeated("a"), noText(t))
	if err != nil || failure != nil {
		t.Fatalf("ComparePatch = %v, %v", failure, err)
	}
	if patch != "diff --git a/src/a.ts b/src/a.ts\n--- a/src/a.ts\n+++ b/src/a.ts\n@@ -1 +1 @@\n-old\n+new\n" {
		t.Errorf("patch = %q", patch)
	}
	want := "projects/group%2Fsub%2Fapp/repository/compare?from=" + repeated("b") + "&to=" + repeated("a") + "&unidiff=true"
	if lastArg(glab.recorded()[0]) != want {
		t.Errorf("path = %q; want %q", lastArg(glab.recorded()[0]), want)
	}
}

func TestReportsAComparisonGitLabDidNotComplete(t *testing.T) {
	cases := []struct {
		answer GlabOutput
		want   forge.ForgeFailure
	}{
		{jsonOutput(map[string]any{"diffs": []any{}, "compare_timeout": true}),
			forge.ForgeFailure{Code: forge.FailureTooLarge, Message: "GitLab stopped comparing " + repeated("b") + " with " + repeated("a")}},
		{jsonOutput(map[string]any{"commits": []any{}}),
			forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "unexpected GitLab response to the comparison"}},
		{failed("", 1, "glab: (HTTP 404)"), forge.ForgeFailure{Code: forge.FailureNotFound, Message: "(HTTP 404)"}},
	}
	for _, entry := range cases {
		_, failure, err := ComparePatch(diffContext, NewGitLabApi(staticGlab(entry.answer).run), merge(6), repeated("b"), repeated("a"), noText(t))
		if err != nil || failure == nil || *failure != entry.want {
			t.Errorf("failure = %v, %v; want %+v", failure, err, entry.want)
		}
	}
}

func TestReadsMergeBasesAndFileTexts(t *testing.T) {
	glab := newFakeGlab(func(path string, _ glabCall) (GlabOutput, error) {
		if contains(path, "merge_base") {
			return jsonOutput(map[string]any{"id": repeated("c")}), nil
		}
		return output("text"), nil
	})
	api := NewGitLabApi(glab.run)
	base, failure, err := MergeBaseOf(diffContext, api, merge(6), repeated("b"), repeated("a"))
	if err != nil || failure != nil || base != repeated("c") {
		t.Fatalf("MergeBaseOf = %q, %v, %v", base, failure, err)
	}
	if lastArg(glab.recorded()[0]) != "projects/group%2Fsub%2Fapp/repository/merge_base?refs[]="+repeated("b")+"&refs[]="+repeated("a") {
		t.Errorf("path = %q", lastArg(glab.recorded()[0]))
	}
	text, failure, err := FileTextOf(diffContext, api, merge(6), repeated("a"), "docs/a b.md")
	if err != nil || failure != nil || text != "text" {
		t.Fatalf("FileTextOf = %q, %v, %v", text, failure, err)
	}
	if lastArg(glab.recorded()[1]) != "projects/group%2Fsub%2Fapp/repository/files/docs%2Fa%20b.md/raw?ref="+repeated("a") {
		t.Errorf("path = %q", lastArg(glab.recorded()[1]))
	}
}

func TestReportsAMergeBaseGitLabDidNotName(t *testing.T) {
	cases := []struct {
		answer GlabOutput
		want   forge.ForgeFailure
	}{
		{jsonOutput(map[string]any{"id": "abc"}), forge.ForgeFailure{Code: forge.FailureUnavailable,
			Message: "GitLab named no full merge base commit"}},
		{jsonOutput(map[string]any{}), forge.ForgeFailure{Code: forge.FailureUnavailable,
			Message: "GitLab named no full merge base commit"}},
		{failed("", 1, "glab: (HTTP 400)"), forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "(HTTP 400)"}},
	}
	for _, entry := range cases {
		_, failure, err := MergeBaseOf(diffContext, NewGitLabApi(staticGlab(entry.answer).run), merge(6), repeated("b"), repeated("a"))
		if err != nil || failure == nil || *failure != entry.want {
			t.Errorf("failure = %v, %v; want %+v", failure, err, entry.want)
		}
	}
}

func TestChecksFullCommitNamesAndComparesTexts(t *testing.T) {
	if !IsCommit(repeated("a")) || !IsCommit(joinRepeat("f", 64)) || IsCommit("abc") {
		t.Error("IsCommit disagrees with full object names")
	}
	if got := TextPatch("a/x", "b/x", "same\n", "same\n"); got != "--- a/x\n+++ b/x\n" {
		t.Errorf("TextPatch = %q", got)
	}
}

// joinRepeat is value repeated count times.
func joinRepeat(value string, count int) string {
	result := ""
	for index := 0; index < count; index++ {
		result += value
	}
	return result
}

// replaceAll replaces every occurrence of old in text with replacement.
func replaceAll(text, old, replacement string) string {
	result := ""
	for {
		index := indexOf(text, old)
		if index < 0 {
			return result + text
		}
		result += text[:index] + replacement
		text = text[index+len(old):]
	}
}
