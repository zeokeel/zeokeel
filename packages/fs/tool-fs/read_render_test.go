// Port of DSH packages/fs/tool-fs/tests/read-render.spec.ts.
// (read-render-retention.spec.ts measures V8 GC retention and is not ported.)

package toolfs

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	codelanguage "github.com/zeokeel/zeokeel/packages/util/code-language"
)

var readAll = ReadWindow{Offset: 1, Limit: 2000, MaxLineLength: READ_MAX_LINE_LENGTH, MaxBytes: READ_MAX_BYTES}

func whole(text string) dshfs.TextStream {
	return func(yield func(string, error) bool) { yield(text, nil) }
}

func chunked(text string, size int) dshfs.TextStream {
	return func(yield func(string, error) bool) {
		runes := []rune(text)
		for i := 0; i < len(runes); i += size {
			if !yield(string(runes[i:min(i+size, len(runes))]), nil) {
				return
			}
		}
	}
}

func window(t *testing.T, chunks dshfs.TextStream, request ReadWindow) WindowResult {
	t.Helper()
	result, err := BuildWindow(chunks, request, "f")
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func lineTexts(result WindowResult) []string {
	out := []string{}
	for _, line := range result.Lines {
		out = append(out, line.Text)
	}
	return out
}

func caps(offset, limit, maxLineLength, maxBytes int) ReadWindow {
	return ReadWindow{Offset: offset, Limit: limit, MaxLineLength: maxLineLength, MaxBytes: maxBytes}
}

func TestBuildWindow(t *testing.T) {
	result := window(t, whole("one\ntwo\nthree"), readAll)
	if !reflect.DeepEqual(result.Lines, []FileTextLine{{1, "one"}, {2, "two"}, {3, "three"}}) || result.TotalLines != 3 || result.TruncatedByBytes {
		t.Fatalf("%+v", result)
	}
	result = window(t, whole("one\ntwo\nthree\nfour"), caps(2, 2, READ_MAX_LINE_LENGTH, READ_MAX_BYTES))
	if len(result.Lines) != 2 || result.Lines[0].Number != 2 || result.Lines[1].Number != 3 || result.TotalLines != 4 {
		t.Fatalf("%+v", result)
	}
	if got := lineTexts(window(t, whole("one\r\ntwo\r\n"), readAll)); !reflect.DeepEqual(got, []string{"one", "two"}) {
		t.Fatal(got)
	}
	if got := window(t, whole(strings.Repeat("x", 3000)), readAll).Lines[0].Text; !strings.Contains(got, "... (line truncated to 2000 chars)") {
		t.Fatal(got)
	}
	big := strings.TrimSuffix(strings.Repeat(strings.Repeat("y", 100)+"\n", 2000), "\n")
	if !window(t, whole(big), readAll).TruncatedByBytes {
		t.Fatal("byte cap")
	}
	if empty := window(t, whole(""), readAll); len(empty.Lines) != 0 || empty.TotalLines != 0 {
		t.Fatalf("%+v", empty)
	}
	_, err := BuildWindow(whole("one\ntwo"), caps(9, 1, READ_MAX_LINE_LENGTH, READ_MAX_BYTES), "f")
	if fsErr, ok := asFsError(err); !ok || fsErr.Code != "FS_NOT_FOUND" {
		t.Fatal(err)
	}
	if got := lineTexts(window(t, whole("one\ntwo"), readAll)); !reflect.DeepEqual(got, []string{"one", "two"}) {
		t.Fatal(got)
	}
	if result := window(t, whole("one\ntwo\n"), readAll); result.TotalLines != 2 || !reflect.DeepEqual(lineTexts(result), []string{"one", "two"}) {
		t.Fatalf("%+v", result)
	}
}

func TestBuildWindowPerRequestCaps(t *testing.T) {
	if got := window(t, whole("abcdefghij"), caps(1, 10, 5, READ_MAX_BYTES)).Lines[0].Text; got != "abcde... (line truncated to 5 chars)" {
		t.Fatal(got)
	}
	if got := window(t, whole("abcde\rXYZ\nnext"), caps(1, 10, 5, READ_MAX_BYTES)).Lines[0].Text; got != "abcde... (line truncated to 5 chars)" {
		t.Fatal(got)
	}
	if got := window(t, chunked("abcde\r\nnext", 3), caps(1, 10, 5, READ_MAX_BYTES)).Lines; !reflect.DeepEqual(got, []FileTextLine{{1, "abcde"}, {2, "next"}}) {
		t.Fatal(got)
	}
	// Deviation: a lone high surrogate cannot live in a Go string; it
	// becomes U+FFFD (JSON output of DSH replaces it the same way).
	if got := window(t, whole("abcd😀z"), caps(1, 10, 5, READ_MAX_BYTES)).Lines[0].Text; got != "abcd\uFFFD... (line truncated to 5 chars)" {
		t.Fatalf("%q", got)
	}
	result := window(t, whole("aaaa\nbbbb\ncccc"), caps(1, 10, 2000, 9))
	if !reflect.DeepEqual(lineTexts(result), []string{"aaaa", "bbbb"}) || result.TotalLines != 3 || !result.TruncatedByBytes {
		t.Fatalf("%+v", result)
	}
}

func TestBuildWindowChunked(t *testing.T) {
	if result := window(t, chunked("one\ntwo\nthree", 2), caps(2, 1, READ_MAX_LINE_LENGTH, READ_MAX_BYTES)); !reflect.DeepEqual(result.Lines, []FileTextLine{{2, "two"}}) || result.TotalLines != 3 {
		t.Fatalf("%+v", result)
	}
	if got := window(t, chunked(strings.Repeat("z", 5000), 256), readAll).Lines[0].Text; !strings.Contains(got, "... (line truncated to 2000 chars)") {
		t.Fatal(got)
	}
	big := strings.TrimSuffix(strings.Repeat(strings.Repeat("y", 100)+"\n", 2000), "\n")
	if result := window(t, chunked(big, 512), readAll); result.TotalLines != 2000 || !result.TruncatedByBytes {
		t.Fatalf("%d %v", result.TotalLines, result.TruncatedByBytes)
	}
	if got := lineTexts(window(t, chunked("one\ntwo\n", 3), readAll)); !reflect.DeepEqual(got, []string{"one", "two"}) {
		t.Fatal(got)
	}
}

var persistedReadLangByExtension = map[string]string{
	"ts": "ts", "tsx": "tsx", "mts": "ts", "cts": "ts",
	"js": "js", "jsx": "jsx", "mjs": "js", "cjs": "js",
	"json": "json", "jsonc": "json",
	"py": "py", "rb": "rb", "go": "go", "rs": "rs", "java": "java",
	"c": "c", "h": "c", "cc": "cpp", "cpp": "cpp", "hpp": "cpp", "cxx": "cpp",
	"cs": "cs", "kt": "kotlin", "swift": "swift", "php": "php",
	"sh": "sh", "bash": "sh", "zsh": "sh",
	"yaml": "yaml", "yml": "yaml", "toml": "toml", "ini": "ini",
	"md": "md", "markdown": "md", "mdx": "mdx",
	"html": "html", "htm": "html", "css": "css", "scss": "scss", "less": "less",
	"sql": "sql", "xml": "xml", "lua": "lua",
}

func TestLangFromPath(t *testing.T) {
	if len(persistedReadLangByExtension) != 43 {
		t.Fatal(len(persistedReadLangByExtension))
	}
	for extension, hint := range persistedReadLangByExtension {
		if got := LangFromPath("file." + extension); got != hint {
			t.Fatalf("%s: %q", extension, got)
		}
	}
	for path, want := range map[string]string{
		"build.ps1": "ps1", "table.csv": "csv", "deploy.bat": "bat", ".env": "env", "server.log": "log",
		"message.proto": "proto", "infra.tf": "tf", "paper.tex": "tex", "model.jl": "jl", "top.v": "v",
		"build.gradle": "gradle", "app.conf": "ini", "task.rake": "rb", "events.jsonl": "json",
		"page.xhtml": "html", "logo.svg": "xml", "notebook.ipynb": "json",
		"src/a.ts": "ts", "src/a.TSX": "tsx", "/abs/module.mjs": "js", "conf.yml": "yaml", "README.md": "md",
		"C:\\src\\main.rs": "rs",
		"a.py.bak":         "", "archive.tar.gz": "", "/dir.py/plain": "",
		".gitignore": "", "/etc/hosts": "", "data.unknownext": "", "trailingdot.": "",
		"foo.constructor": "", "foo.__proto__": "", "foo.toString": "", "foo.hasOwnProperty": "",
	} {
		if got := LangFromPath(path); got != want {
			t.Fatalf("%s: %q want %q", path, got, want)
		}
	}
	if ts, _ := codelanguage.LanguageForPath("src/a.ts"); ts != "typescript" || LangFromPath("src/a.ts") == ts {
		t.Fatal("canonical ids")
	}
	if md, _ := codelanguage.LanguageForPath("README.md"); md != "markdown" {
		t.Fatal("canonical ids")
	}
}

func TestReadMetaFromMeta(t *testing.T) {
	good := `{"path":"/abs/a.ts","offset":1,"lines":[{"number":1,"text":"x"}],"totalLines":1,"lang":"ts"}`
	for _, valid := range []string{good, `{"path":"/abs/a","offset":1,"lines":[],"totalLines":0}`, `{"path":"/abs/a","offset":5,"lines":[],"totalLines":9}`} {
		meta, ok := ReadMetaFromMeta(json.RawMessage(valid))
		if !ok {
			t.Fatal(valid)
		}
		if got := toJSON(t, meta); compactJSON(t, json.RawMessage(got)) != compactJSON(t, json.RawMessage(valid)) {
			t.Fatalf("%s != %s", got, valid)
		}
	}
	with := func(field, value string) string {
		var m map[string]json.RawMessage
		_ = json.Unmarshal([]byte(good), &m)
		m[field] = json.RawMessage(value)
		data, _ := json.Marshal(m)
		return string(data)
	}
	for _, invalid := range []string{
		"", "null", `"nope"`, "[" + good + "]",
		with("path", "5"), with("offset", `"1"`), with("totalLines", `"1"`), with("lines", `"nope"`),
		with("lines", `[{"number":"1","text":"x"}]`), with("lines", `[{"number":1}]`), with("lines", `[null]`), with("lang", "5"),
		with("offset", "0"), with("offset", "1.5"),
		`{"path":"/abs/a.ts","offset":2,"lines":[{"number":1,"text":"x"}],"totalLines":2,"lang":"ts"}`,
		with("lines", `[{"number":0,"text":"x"}]`), with("lines", `[{"number":1.5,"text":"x"}]`),
		with("totalLines", "-1"), with("totalLines", "1.5"),
		`{"path":"/abs/a","offset":1,"lang":"ts","lines":[{"number":1,"text":"a"},{"number":1,"text":"b"}],"totalLines":2}`,
		`{"path":"/abs/a","offset":1,"lang":"ts","lines":[{"number":2,"text":"b"},{"number":1,"text":"a"}],"totalLines":2}`,
		`{"path":"/abs/a","offset":1,"lang":"ts","lines":[{"number":3,"text":"c"}],"totalLines":2}`,
	} {
		var raw json.RawMessage
		if invalid != "" {
			raw = json.RawMessage(invalid)
		}
		if _, ok := ReadMetaFromMeta(raw); ok {
			t.Fatalf("accepted %s", invalid)
		}
	}
}
