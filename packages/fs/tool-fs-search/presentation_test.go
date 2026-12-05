// Port of DSH packages/fs/tool-fs-search/tests/presentation.spec.ts and
// tests/presentation-retention.spec.ts.

package toolfssearch

import (
	"encoding/json"
	"runtime"
	"strings"
	"testing"
)

const wide = 1_000_000

func retainedPage[T any](items []T, truncated bool, seen int) RetainedPage[T] {
	return RetainedPage[T]{Items: items, Truncated: truncated, Seen: seen}
}

func grepPage(matches []GrepMatch, maxMatches, maxLineBytes int) RetainedPage[GrepMatch] {
	retained := RetainGrepMatches(matches, maxMatches, maxLineBytes)
	return retainedPage(retained.Items, retained.Truncated, retained.Seen)
}

func globPage(paths []string, maxResults int) RetainedPage[string] {
	retained := RetainGlobPaths(paths, maxResults)
	return retainedPage(retained.Items, retained.Truncated, retained.Seen)
}

func TestGroupMatchesByFile(t *testing.T) {
	if got := jsonOf(t, GroupMatchesByFile([]GrepMatch{{"b.ts", 2, "x"}, {"a.ts", 1, "y"}, {"b.ts", 5, "z"}})); got != `[{"path":"b.ts","matches":[{"lineNumber":2,"line":"x"},{"lineNumber":5,"line":"z"}]},{"path":"a.ts","matches":[{"lineNumber":1,"line":"y"}]}]` {
		t.Fatal(got)
	}
	if got := jsonOf(t, GroupMatchesByFile(nil)); got != `[]` {
		t.Fatal(got)
	}
}

func TestGrepSearchMeta(t *testing.T) {
	if got := jsonOf(t, GrepSearchMeta(grepPage([]GrepMatch{{"a.ts", 1, "one"}, {"a.ts", 2, "two"}}, 10, 2000), wide)); got != `{"shape":"matches","files":[{"path":"a.ts","matches":[{"lineNumber":1,"line":"one"},{"lineNumber":2,"line":"two"}]}],"truncated":false,"total":2}` {
		t.Fatal(got)
	}
	if got := jsonOf(t, GrepSearchMeta(grepPage([]GrepMatch{{"a.ts", 1, "one"}, {"a.ts", 2, "two"}, {"b.ts", 3, "three"}}, 2, 2000), wide)); got != `{"shape":"matches","files":[{"path":"a.ts","matches":[{"lineNumber":1,"line":"one"},{"lineNumber":2,"line":"two"}]}],"truncated":true,"total":3}` {
		t.Fatal(got)
	}
	if meta := GrepSearchMeta(grepPage([]GrepMatch{{"a.txt", 1, "aéaéaéaé"}}, 10, 7), wide); meta.Files[0].Matches[0].Line != "aéaéa (line truncated)" {
		t.Fatal(meta)
	}
	meta := GrepSearchMeta(grepPage([]GrepMatch{{"a.ts", 1, strings.Repeat("x", 60)}, {"b.ts", 2, strings.Repeat("y", 60)}, {"c.ts", 3, strings.Repeat("z", 60)}}, 10, 2000), 260)
	if meta.Shape != "matches" || !meta.Truncated || meta.Total != 3 || len(meta.Files) >= 3 || len(jsonOf(t, meta)) > 260 {
		t.Fatal(jsonOf(t, meta))
	}
	meta = GrepSearchMeta(grepPage([]GrepMatch{{"a.ts", 1, strings.Repeat("x", 500)}}, 10, 2000), 50)
	if len(meta.Files) != 1 || !meta.Truncated {
		t.Fatal(jsonOf(t, meta))
	}
}

func TestGlobSearchMeta(t *testing.T) {
	if got := jsonOf(t, GlobSearchMeta(globPage([]string{"a.ts", "b.ts"}, 10), wide)); got != `{"shape":"paths","paths":["a.ts","b.ts"],"truncated":false,"total":2}` {
		t.Fatal(got)
	}
	if got := jsonOf(t, GlobSearchMeta(globPage([]string{"a.ts", "b.ts", "c.ts"}, 2), wide)); got != `{"shape":"paths","paths":["a.ts","b.ts"],"truncated":true,"total":3}` {
		t.Fatal(got)
	}
	meta := GlobSearchMeta(globPage([]string{strings.Repeat("a", 100) + ".ts", strings.Repeat("b", 100) + ".ts", strings.Repeat("c", 100) + ".ts"}, 10), 180)
	if meta.Shape != "paths" || !meta.Truncated || meta.Total != 3 || len(meta.Paths) >= 3 || len(jsonOf(t, meta)) > 180 {
		t.Fatal(jsonOf(t, meta))
	}
}

func TestMetaBytesCountsLikeJSONStringify(t *testing.T) {
	// JSON.stringify leaves `<`, `>`, `&`, U+2028 and U+2029 unescaped.
	meta := SearchMeta{Shape: "paths", Paths: []string{"<&>  "}}
	if got, want := metaBytes(meta), len(`{"shape":"paths","paths":["<&>`)+6+len(`"],"truncated":false,"total":0}`); got != want {
		t.Fatal(got, want)
	}
}

func TestSearchViewFromMeta(t *testing.T) {
	view := func(meta string) string {
		got := SearchViewFromMeta(json.RawMessage(meta))
		if got == nil {
			return "undefined"
		}
		return jsonOf(t, got)
	}
	for meta, want := range map[string]string{
		`{"shape":"matches","files":[{"path":"a.ts","matches":[{"lineNumber":1,"line":"x"}]}],"truncated":true,"total":5}`: `{"card":"search","shape":"matches","files":[{"path":"a.ts","matches":[{"lineNumber":1,"line":"x"}]}],"truncated":true,"total":5}`,
		`{"shape":"paths","paths":["a.ts","b.ts"],"truncated":false,"total":2}`:                                            `{"card":"search","shape":"paths","paths":["a.ts","b.ts"],"truncated":false,"total":2}`,
		`{"shape":"matches","files":[],"truncated":false,"total":0}`:                                                       `{"card":"search","shape":"matches","files":[],"truncated":false,"total":0}`,
		`{"shape":"paths","paths":[],"truncated":false,"total":0}`:                                                         `{"card":"search","shape":"paths","paths":[],"truncated":false,"total":0}`,
	} {
		if got := view(meta); got != want {
			t.Fatalf("%s\n got %s", meta, got)
		}
	}
	if SearchViewFromMeta(nil) != nil {
		t.Fatal("undefined meta")
	}
	for _, meta := range []string{
		`null`, `"nope"`, `[]`,
		`{"shape":"paths","paths":[],"total":0}`,
		`{"shape":"paths","paths":[],"truncated":"no","total":0}`,
		`{"shape":"paths","paths":[],"truncated":false}`,
		`{"shape":"paths","paths":[],"truncated":false,"total":"0"}`,
		`{"shape":"other","truncated":false,"total":0}`,
		`{"truncated":false,"total":0}`,
		`{"shape":"matches","truncated":false,"total":1,"files":"x"}`,
		`{"shape":"matches","truncated":false,"total":1,"files":[null]}`,
		`{"shape":"matches","truncated":false,"total":1,"files":["x"]}`,
		`{"shape":"matches","truncated":false,"total":1,"files":[[]]}`,
		`{"shape":"matches","truncated":false,"total":1,"files":[{"path":1,"matches":[]}]}`,
		`{"shape":"matches","truncated":false,"total":1,"files":[{"path":"a","matches":"x"}]}`,
		`{"shape":"matches","truncated":false,"total":1,"files":[{"path":"a","matches":[null]}]}`,
		`{"shape":"matches","truncated":false,"total":1,"files":[{"path":"a","matches":[{"lineNumber":"1","line":"x"}]}]}`,
		`{"shape":"matches","truncated":false,"total":1,"files":[{"path":"a","matches":[{"lineNumber":1,"line":2}]}]}`,
		`{"shape":"paths","truncated":false,"total":1,"paths":"x"}`,
		`{"shape":"paths","truncated":false,"total":1,"paths":[1]}`,
	} {
		if got := view(meta); got != "undefined" {
			t.Fatalf("%s narrowed to %s", meta, got)
		}
	}
}

// GlobSearchMeta drops the stdout string behind its paths: paths split from
// a large ripgrep stdout must not keep that string alive once only the
// metadata is held.
func TestGlobSearchMetaDropsTheStdoutStringBehindItsPaths(t *testing.T) {
	const stdoutBytes = 32 * 1024 * 1024
	line := "src/" + strings.Repeat("nested/", 20) + "file.ts"
	var before, after runtime.MemStats
	runtime.GC()
	runtime.GC()
	runtime.ReadMemStats(&before)
	meta := func() SearchMeta {
		stdout := strings.Repeat(line+"\n", stdoutBytes/(len(line)+1)+1)
		paths := strings.SplitN(stdout, "\n", 4)[:3]
		return GlobSearchMeta(retainedPage(paths, true, len(paths)), 1_000_000)
	}()
	runtime.GC()
	runtime.GC()
	runtime.ReadMemStats(&after)
	if grown := int64(after.HeapAlloc) - int64(before.HeapAlloc); grown >= stdoutBytes/4 {
		t.Fatal(grown)
	}
	if len(meta.Paths) != 3 || meta.Paths[0] != line || meta.Shape != "paths" {
		t.Fatal(meta)
	}
	runtime.KeepAlive(meta)
}
