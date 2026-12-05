// Port of DSH packages/util/plugin-detail/src/document.ts.
//
// Plugin detail document selection: the Markdown file a package's locale
// `meta.detail` names in a display language, otherwise the package's README;
// and the images beside a selected document.

package plugindetail

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"
)

var languageID = regexp.MustCompile(`^[a-z]{2,8}(?:-[a-z0-9]{1,8})*$`)

// LanguageChain is the languages a document is chosen in: the language, each
// shorter prefix, then English, as lower-case language ids, most specific
// first. It fails when language (a BCP 47 id such as `zh-CN`) is not a
// language id.
func LanguageChain(language string) ([]string, error) {
	id := strings.ToLower(language)
	if !languageID.MatchString(id) {
		return nil, fmt.Errorf("Not a language id: %s", language)
	}
	parts := strings.Split(id, "-")
	var chain []string
	seen := map[string]bool{}
	for index := range parts {
		entry := strings.Join(parts[:len(parts)-index], "-")
		if !seen[entry] {
			seen[entry] = true
			chain = append(chain, entry)
		}
	}
	if !seen["en"] {
		chain = append(chain, "en")
	}
	return chain, nil
}

var (
	urlScheme    = regexp.MustCompile(`^[A-Za-z][A-Za-z\d+.-]*:`)
	markdownName = regexp.MustCompile(`(?i)\.(?:md|markdown)$`)
)

// DetailPath validates a locale `meta.detail` value: a `/`-separated Markdown
// path relative to the package root that cannot leave it. present=false (the
// locale file omits the value) yields "", nil. label is the locale file path
// used in a failure message. Another value fails with a *DetailFailure
// `invalid`.
func DetailPath(value any, present bool, label string) (string, error) {
	if !present {
		return "", nil
	}
	invalid := func(rule string) error { return NewDetailFailure(ReasonInvalid, label+" "+rule, nil) }
	text, ok := value.(string)
	if !ok || strings.TrimSpace(text) == "" {
		return "", invalid("must be a non-empty string")
	}
	if strings.Contains(text, "\\") || urlScheme.MatchString(text) || hasDotSegment(text) {
		return "", invalid("must be a relative path inside the package")
	}
	if !markdownName.MatchString(text) {
		return "", invalid("must name a Markdown file")
	}
	return text, nil
}

func hasDotSegment(value string) bool {
	for _, segment := range strings.Split(value, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return true
		}
	}
	return false
}

var regionalLanguage = regexp.MustCompile(`^([a-z]{2,3})-([a-z]{2})$`)

// localeDetail is `meta.detail` of the first `locale/<language>.json` along
// the chain that declares one.
func localeDetail(ctx context.Context, files DetailFiles, dir string, languages []string, maxBytes int64) (string, error) {
	for _, language := range languages {
		// Locale files are named by language id: lower case, and also with an
		// upper-case two-letter region.
		names := []string{language}
		if m := regionalLanguage.FindStringSubmatch(language); m != nil {
			if upper := m[1] + "-" + strings.ToUpper(m[2]); upper != language {
				names = append(names, upper)
			}
		}
		for _, name := range names {
			file := JoinPath(dir, "locale/"+name+".json")
			bytes, ok, err := files.Read(ctx, file, maxBytes)
			if err != nil {
				return "", err
			}
			if !ok {
				continue
			}
			var parsed any
			if err := json.Unmarshal([]byte(textDecode(bytes)), &parsed); err != nil {
				return "", NewDetailFailure(ReasonInvalid, file+": "+err.Error(), err)
			}
			var detail any
			present := false
			if object, ok := parsed.(map[string]any); ok {
				if meta, ok := object["meta"].(map[string]any); ok {
					detail, present = meta["detail"]
				}
			}
			path, err := DetailPath(detail, present, file+": meta.detail")
			if err != nil {
				return "", err
			}
			if path != "" {
				return path, nil
			}
			break
		}
	}
	return "", nil
}

// textDecode is `new TextDecoder().decode(bytes)`: UTF-8 with one leading
// byte order mark removed and invalid bytes replaced by U+FFFD.
func textDecode(bytes []byte) string {
	text := strings.TrimPrefix(string(bytes), "\uFEFF")
	if utf8.ValidString(text) {
		return text
	}
	var b strings.Builder
	for len(text) > 0 {
		r, size := utf8.DecodeRuneInString(text)
		b.WriteRune(r)
		text = text[size:]
	}
	return b.String()
}

var frontMatter = regexp.MustCompile(`^---\r?\n(?s:.*?)\r?\n---[ \t]*(?:\r?\n|$)`)

// MarkdownOf decodes a Markdown document: UTF-8 without a byte order mark,
// without a leading YAML front matter block, which is file metadata rather
// than description text.
func MarkdownOf(bytes []byte) string {
	text := strings.TrimPrefix(textDecode(bytes), "\uFEFF")
	if loc := frontMatter.FindStringIndex(text); loc != nil {
		text = text[loc[1]:]
	}
	return text
}

// PackageDocument is a package's detail document.
type PackageDocument struct {
	// Origin is `locale` for the file `meta.detail` names, `readme` for the
	// package's README.
	Origin string `json:"origin"`
	// Path is the `/`-separated path of the document inside the files.
	Path string `json:"path"`
	// Markdown is the document, decoded by MarkdownOf.
	Markdown string `json:"markdown"`
}

// ReadPackageDocument reads a package's detail document: the Markdown file
// that `meta.detail` in its `locale/<language>.json` names for the first
// language of the chain (from LanguageChain) that declares one, otherwise its
// README. dir is the package directory inside files, `”` for its root;
// maxBytes bounds the locale file and the document. It returns nil when the
// package has neither, and fails with a *DetailFailure `invalid` for a
// malformed locale file or `meta.detail` or a named file that does not exist,
// and with the failures of files.
func ReadPackageDocument(ctx context.Context, files DetailFiles, dir string, languages []string, maxBytes int64) (*PackageDocument, error) {
	detail, err := localeDetail(ctx, files, dir, languages, maxBytes)
	if err != nil {
		return nil, err
	}
	if detail != "" {
		file := JoinPath(dir, detail)
		bytes, ok, err := files.Read(ctx, file, maxBytes)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, NewDetailFailure(ReasonInvalid, file+", named by meta.detail, does not exist", nil)
		}
		return &PackageDocument{Origin: "locale", Path: file, Markdown: MarkdownOf(bytes)}, nil
	}
	readme, err := files.Readme(ctx, dir, maxBytes)
	if err != nil || readme == nil {
		return nil, err
	}
	return &PackageDocument{Origin: "readme", Path: readme.Path, Markdown: MarkdownOf(readme.Bytes)}, nil
}

// imageTypes are the image file types served beside a document, by
// lower-case extension.
var imageTypes = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif",
	".webp": "image/webp", ".avif": "image/avif", ".svg": "image/svg+xml",
}

// DetailImagePath is an image destination resolved by ResolveDetailImage.
type DetailImagePath struct {
	Path      string `json:"path"`
	MediaType string `json:"mediaType"`
}

var queryOrFragment = regexp.MustCompile(`(?s)[?#].*$`)

// ResolveDetailImage (DSH detailImage) resolves an image destination a document writes. document is
// the `/`-separated path of the document inside its files; authored is the
// destination as written: relative to the document, or to the root of its
// files when it starts with `/`; a query or fragment is ignored. It returns
// nil for a malformed destination, a path that leaves the root, or a type
// other than PNG, JPEG, GIF, WebP, AVIF, and SVG.
func ResolveDetailImage(document, authored string) *DetailImagePath {
	decoded, err := DecodeURIComponent(queryOrFragment.ReplaceAllString(authored, ""))
	if err != nil {
		// A destination with a malformed percent escape names no file.
		return nil
	}
	if strings.Contains(decoded, "\\") || strings.Contains(decoded, "\x00") {
		return nil
	}
	var resolved string
	if strings.HasPrefix(decoded, "/") {
		resolved = posixNormalize(decoded[1:])
	} else {
		resolved = posixNormalize(path.Dir(document) + "/" + decoded)
	}
	if resolved == "." || strings.HasPrefix(resolved, "../") || resolved == ".." || strings.HasPrefix(resolved, "/") {
		return nil
	}
	mediaType, ok := imageTypes[strings.ToLower(posixExtname(resolved))]
	if !ok {
		return nil
	}
	return &DetailImagePath{Path: resolved, MediaType: mediaType}
}

// posixNormalize is node's path.posix.normalize: path.Clean that keeps a
// trailing slash.
func posixNormalize(value string) string {
	if value == "" {
		return "."
	}
	cleaned := path.Clean(value)
	if strings.HasSuffix(value, "/") && cleaned != "/" {
		cleaned += "/"
	}
	return cleaned
}

// posixExtname is node's path.posix.extname: a leading dot of the base name
// does not start an extension.
func posixExtname(value string) string {
	base := value[strings.LastIndex(value, "/")+1:]
	index := strings.LastIndex(base, ".")
	if index <= 0 || base == ".." {
		return ""
	}
	return base[index:]
}

// ErrURIMalformed is DecodeURIComponent's failure (JavaScript `URIError: URI
// malformed`).
var ErrURIMalformed = errors.New("URI malformed")

// DecodeURIComponent is JavaScript's decodeURIComponent: every `%XX` escape is
// decoded, and an escape that is not two hex digits or does not form UTF-8
// fails with ErrURIMalformed.
func DecodeURIComponent(value string) (string, error) {
	if !strings.Contains(value, "%") {
		return value, nil
	}
	var b strings.Builder
	for i := 0; i < len(value); {
		if value[i] != '%' {
			b.WriteByte(value[i])
			i++
			continue
		}
		first, ok := hexByte(value, i)
		if !ok {
			return "", ErrURIMalformed
		}
		i += 3
		if first < 0x80 {
			b.WriteByte(first)
			continue
		}
		var n int
		switch {
		case first&0xE0 == 0xC0:
			n = 2
		case first&0xF0 == 0xE0:
			n = 3
		case first&0xF8 == 0xF0:
			n = 4
		default:
			return "", ErrURIMalformed
		}
		sequence := []byte{first}
		for k := 1; k < n; k++ {
			if i >= len(value) || value[i] != '%' {
				return "", ErrURIMalformed
			}
			next, ok := hexByte(value, i)
			if !ok || next&0xC0 != 0x80 {
				return "", ErrURIMalformed
			}
			sequence = append(sequence, next)
			i += 3
		}
		r, size := utf8.DecodeRune(sequence)
		if r == utf8.RuneError || size != n {
			return "", ErrURIMalformed
		}
		b.Write(sequence)
	}
	return b.String(), nil
}

func hexByte(value string, at int) (byte, bool) {
	if at+2 >= len(value) {
		return 0, false
	}
	high, ok1 := unhex(value[at+1])
	low, ok2 := unhex(value[at+2])
	return high<<4 | low, ok1 && ok2
}

func unhex(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}
