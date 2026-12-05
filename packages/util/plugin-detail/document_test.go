// Port of DSH packages/util/plugin-detail/tests/document.spec.ts.

package plugindetail

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// memoryFiles is in-memory files.
type memoryFiles struct {
	contents map[string]string
	reads    []string
}

func memory(contents map[string]string) *memoryFiles { return &memoryFiles{contents: contents} }

func (m *memoryFiles) Key() string { return "memory" }

func (m *memoryFiles) Read(_ context.Context, path string, maxBytes int64) ([]byte, bool, error) {
	m.reads = append(m.reads, path)
	value, ok := m.contents[path]
	if !ok {
		return nil, false, nil
	}
	if int64(len(value)) > maxBytes {
		return nil, false, NewDetailFailure(ReasonTooLarge, path, nil)
	}
	return []byte(value), true, nil
}

func (m *memoryFiles) Readme(ctx context.Context, dir string, maxBytes int64) (*FoundFile, error) {
	prefix := ""
	if dir != "" {
		prefix = dir + "/"
	}
	var names []string
	for path := range m.contents {
		if strings.HasPrefix(path, prefix) {
			names = append(names, path[len(prefix):])
		}
	}
	name := ReadmeName(names)
	if name == "" {
		return nil, nil
	}
	bytes, _, err := m.Read(ctx, prefix+name, maxBytes)
	return &FoundFile{Path: prefix + name, Bytes: bytes}, err
}

func expectFailure(t *testing.T, err error, reason DetailFailureReason, message string) {
	t.Helper()
	failure, ok := AsDetailFailure(err)
	if !ok || failure.Reason != reason || !strings.Contains(err.Error(), message) {
		t.Fatalf("error = %v, want %s containing %q", err, reason, message)
	}
}

func mustChain(t *testing.T, language string) []string {
	t.Helper()
	chain, err := LanguageChain(language)
	if err != nil {
		t.Fatal(err)
	}
	return chain
}

func TestDerivesLanguageChains(t *testing.T) {
	for language, want := range map[string][]string{
		"zh-Hans-CN": {"zh-hans-cn", "zh-hans", "zh", "en"},
		"en-US":      {"en-us", "en"},
		"en":         {"en"},
	} {
		if got := mustChain(t, language); !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %v", language, got)
		}
	}
	if _, err := LanguageChain("../x"); err == nil || !strings.Contains(err.Error(), "Not a language id") {
		t.Fatalf("err = %v", err)
	}
}

func TestDecodesMarkdownWithoutBOMOrFrontMatter(t *testing.T) {
	cases := map[string]string{
		"\xef\xbb\xbf---\ntitle: x\n---\n# A\n\n---\nkept: rule\n---\n": "# A\n\n---\nkept: rule\n---\n",
		"---\r\nk: v\r\n---": "",
		"# B":                "# B",
	}
	for in, want := range cases {
		if got := MarkdownOf([]byte(in)); got != want {
			t.Errorf("MarkdownOf(%q) = %q", in, got)
		}
	}
}

func TestReadsLocaleDocumentFirstFallingBackThroughLanguages(t *testing.T) {
	ctx := context.Background()
	files := memory(map[string]string{
		"locale/zh.json":    `{"meta":{"title":"无详情"}}`,
		"locale/en.json":    `{"meta":{"detail":"guide/DETAIL.md"}}`,
		"locale/zh-CN.json": `{"meta":{"detail":"guide/详情.md"}}`,
		"guide/DETAIL.md":   "# Detail",
		"guide/详情.md":       "# 详情",
		"README.md":         "# Readme",
	})
	doc, err := ReadPackageDocument(ctx, files, "", []string{"zh", "en"}, 100)
	if err != nil || !reflect.DeepEqual(doc, &PackageDocument{Origin: "locale", Path: "guide/DETAIL.md", Markdown: "# Detail"}) {
		t.Fatalf("doc = %#v %v", doc, err)
	}
	doc, err = ReadPackageDocument(ctx, files, "", mustChain(t, "zh-CN"), 100)
	if err != nil || doc.Origin != "locale" || doc.Markdown != "# 详情" {
		t.Fatalf("doc = %#v %v", doc, err)
	}
	if !slices.Contains(files.reads, "locale/zh-cn.json") {
		t.Fatal("lower-case locale not read")
	}
	if _, err := ReadPackageDocument(ctx, files, "", mustChain(t, "zh-Hant"), 100); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(files.reads, "locale/zh-HANT.json") {
		t.Fatal("script subtag upper-cased")
	}
	missing := memory(map[string]string{"locale/en.json": `{"meta":{"detail":"GONE.md"}}`})
	_, err = ReadPackageDocument(ctx, missing, "", []string{"en"}, 100)
	expectFailure(t, err, ReasonInvalid, "GONE.md")
}

func TestReportsMalformedLocaleFilesAndInvalidDetailPaths(t *testing.T) {
	read := func(contents map[string]string) (*PackageDocument, error) {
		return ReadPackageDocument(context.Background(), memory(contents), "pkg", []string{"en"}, 100)
	}
	_, err := read(map[string]string{"pkg/locale/en.json": "{"})
	expectFailure(t, err, ReasonInvalid, "pkg/locale/en.json")
	invalid := []struct {
		detail  any
		message string
	}{
		{"/README.md", "must be a relative path inside the package"}, {"../x.md", "must be a relative path inside the package"},
		{"guide/./x.md", "must be a relative path inside the package"}, {"guide//x.md", "must be a relative path inside the package"},
		{"guide\\x.md", "must be a relative path inside the package"}, {"https://example.com/x.md", "must be a relative path inside the package"},
		{"README.txt", "must name a Markdown file"}, {" ", "must be a non-empty string"}, {7, "must be a non-empty string"},
	}
	for _, c := range invalid {
		raw, _ := json.Marshal(map[string]any{"meta": map[string]any{"detail": c.detail}})
		_, err := read(map[string]string{"pkg/locale/en.json": string(raw)})
		expectFailure(t, err, ReasonInvalid, "meta.detail "+c.message)
	}
	doc, err := read(map[string]string{"pkg/locale/en.json": "null", "pkg/README": "plain"})
	if err != nil || !reflect.DeepEqual(doc, &PackageDocument{Origin: "readme", Path: "pkg/README", Markdown: "plain"}) {
		t.Fatalf("doc = %#v %v", doc, err)
	}
	if doc, err := read(map[string]string{"pkg/locale/en.json": `{"meta":"x"}`}); doc != nil || err != nil {
		t.Fatalf("doc = %#v %v", doc, err)
	}
	doc, err = read(map[string]string{"pkg/locale/en.json": `{"meta":{"detail":"D.markdown"}}`, "pkg/D.markdown": "# D"})
	if err != nil || doc.Origin != "locale" || doc.Markdown != "# D" {
		t.Fatalf("doc = %#v %v", doc, err)
	}
}

func TestResolvesImageDestinationsBesideDocument(t *testing.T) {
	cases := []struct {
		document, authored string
		want               *DetailImagePath
	}{
		{"guide/DETAIL.md", "img/a.png?raw=1#x", &DetailImagePath{"guide/img/a.png", "image/png"}},
		{"guide/DETAIL.md", "/logo.SVG", &DetailImagePath{"logo.SVG", "image/svg+xml"}},
		{"guide/DETAIL.md", "./a%20b.webp", &DetailImagePath{"guide/a b.webp", "image/webp"}},
		{"README.md", "b.jpeg", &DetailImagePath{"b.jpeg", "image/jpeg"}},
		{"README.md", ".png", nil},
	}
	for _, destination := range []string{"../../etc/passwd.png", "..", "/", "notes.txt", "img\\a.png", "%E0%A4%A.png", "a\x00.png"} {
		cases = append(cases, struct {
			document, authored string
			want               *DetailImagePath
		}{"guide/DETAIL.md", destination, nil})
	}
	for _, c := range cases {
		if got := ResolveDetailImage(c.document, c.authored); !reflect.DeepEqual(got, c.want) {
			t.Errorf("ResolveDetailImage(%q, %q) = %#v", c.document, c.authored, got)
		}
	}
}

func TestDecodeURIComponent(t *testing.T) {
	if got, err := DecodeURIComponent("%E4%BD%A0%2F%41"); err != nil || got != "你/A" {
		t.Fatalf("got %q %v", got, err)
	}
	for _, bad := range []string{"%", "%4", "%zz", "%C0%80", "%E4%BD", "%ED%A0%80", "%80"} {
		if _, err := DecodeURIComponent(bad); !errors.Is(err, ErrURIMalformed) {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestDetailImageResponse(t *testing.T) {
	image := DetailImageResponse(&DetailImage{Bytes: []byte("x"), MediaType: "image/png"}, "", "max-age=60")
	if image.Status != 200 || image.Header.Get("Content-Type") != "image/png" || image.Header.Get("Cache-Control") != "max-age=60" {
		t.Fatalf("image = %#v", image)
	}
	missing := DetailImageResponse(nil, "", "max-age=60")
	if missing.Status != 404 || string(missing.Body) != "not found" || missing.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("missing = %#v", missing)
	}
	failed := DetailImageResponse(nil, ReasonGitUnavailable, "x")
	if failed.Status != 503 || string(failed.Body) != "git-unavailable" || failed.Header.Get("Content-Type") != "text/plain; charset=utf-8" ||
		failed.Header.Get("X-Content-Type-Options") != "nosniff" || failed.Header.Get("Content-Security-Policy") != "sandbox; default-src 'none'; style-src 'unsafe-inline'" {
		t.Fatalf("failed = %#v", failed)
	}
}
