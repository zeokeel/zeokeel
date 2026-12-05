// Port of DSH packages/fs/tool-fs-search/src/presentation.ts.
//
// Result-time search-card presentation for `grep` and `glob`: the
// value→`presentationMeta` projection each tool declares and the defensive
// `meta`→view narrowing each tool's presentResult reads back on replay. A
// second, independent cap bounds the JSON `meta` itself (capMetaBytes).

package toolfssearch

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/zeokeel/zeokeel/packages/core/tools"
)

// RetainedPage is the retention fields a meta projection reads.
type RetainedPage[T any] struct {
	Items     []T
	Truncated bool
	Seen      int
}

// MetaLineMatch is one matched line in SearchMeta.
type MetaLineMatch struct {
	LineNumber int    `json:"lineNumber"`
	Line       string `json:"line"`
}

// MetaFileMatches is one file's grouped matches in SearchMeta.
type MetaFileMatches struct {
	Path    string          `json:"path"`
	Matches []MetaLineMatch `json:"matches"`
}

// SearchMeta is the `grep`/`glob` tools' private `tool/result` meta payload:
// Shape `matches` carries Files, Shape `paths` carries Paths.
type SearchMeta struct {
	Shape     string
	Files     []MetaFileMatches
	Paths     []string
	Truncated bool
	Total     int
}

// MarshalJSON writes DSH's per-shape key order.
func (m SearchMeta) MarshalJSON() ([]byte, error) {
	if m.Shape == "matches" {
		files := m.Files
		if files == nil {
			files = []MetaFileMatches{}
		}
		return marshalNoEscape(struct {
			Shape     string            `json:"shape"`
			Files     []MetaFileMatches `json:"files"`
			Truncated bool              `json:"truncated"`
			Total     int               `json:"total"`
		}{m.Shape, files, m.Truncated, m.Total})
	}
	paths := m.Paths
	if paths == nil {
		paths = []string{}
	}
	return marshalNoEscape(struct {
		Shape     string   `json:"shape"`
		Paths     []string `json:"paths"`
		Truncated bool     `json:"truncated"`
		Total     int      `json:"total"`
	}{m.Shape, paths, m.Truncated, m.Total})
}

func marshalNoEscape(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buffer.Bytes(), []byte("\n")), nil
}

// GroupMatchesByFile groups flat matches by file (first-seen order).
func GroupMatchesByFile(matches []GrepMatch) []MetaFileMatches {
	index := map[string]int{}
	groups := []MetaFileMatches{}
	for _, match := range matches {
		entry := MetaLineMatch{LineNumber: match.LineNumber, Line: match.Line}
		if at, ok := index[match.Path]; ok {
			groups[at].Matches = append(groups[at].Matches, entry)
			continue
		}
		index[match.Path] = len(groups)
		groups = append(groups, MetaFileMatches{Path: match.Path, Matches: []MetaLineMatch{entry}})
	}
	return groups
}

// metaBytes is the serialized UTF-8 byte size of one meta payload as
// JSON.stringify produces it (Go escapes U+2028/U+2029, JS does not).
func metaBytes(meta SearchMeta) int {
	encoded, err := meta.MarshalJSON()
	if err != nil {
		return 0
	}
	size := len(encoded)
	for i := 0; i < len(encoded); i++ {
		if encoded[i] != '\\' || i+1 >= len(encoded) {
			continue
		}
		if encoded[i+1] == 'u' && i+5 < len(encoded) && (string(encoded[i+2:i+6]) == "2028" || string(encoded[i+2:i+6]) == "2029") {
			size -= 3
		}
		i++
	}
	return size
}

func capMetaBytes(meta SearchMeta, maxMetaBytes int) SearchMeta {
	if metaBytes(meta) <= maxMetaBytes {
		return meta
	}
	if meta.Shape == "matches" {
		files := append([]MetaFileMatches{}, meta.Files...)
		for len(files) > 1 && metaBytes(SearchMeta{Shape: meta.Shape, Files: files, Truncated: true, Total: meta.Total}) > maxMetaBytes {
			files = files[:len(files)-1]
		}
		return SearchMeta{Shape: meta.Shape, Files: files, Truncated: true, Total: meta.Total}
	}
	paths := append([]string{}, meta.Paths...)
	for len(paths) > 1 && metaBytes(SearchMeta{Shape: meta.Shape, Paths: paths, Truncated: true, Total: meta.Total}) > maxMetaBytes {
		paths = paths[:len(paths)-1]
	}
	return SearchMeta{Shape: meta.Shape, Paths: paths, Truncated: true, Total: meta.Total}
}

// GrepSearchMeta projects the retained `grep` matches into SearchMeta.
func GrepSearchMeta(retained RetainedPage[GrepMatch], maxMetaBytes int) SearchMeta {
	return capMetaBytes(SearchMeta{Shape: "matches", Files: GroupMatchesByFile(retained.Items), Truncated: retained.Truncated, Total: retained.Seen}, maxMetaBytes)
}

// GlobSearchMeta projects the retained `glob` paths into SearchMeta.
// Returned paths hold no reference to the strings in retained (they are
// substrings of ripgrep's whole stdout).
func GlobSearchMeta(retained RetainedPage[string], maxMetaBytes int) SearchMeta {
	paths := make([]string, len(retained.Items))
	for index, path := range retained.Items {
		paths[index] = strings.Clone(path)
	}
	return capMetaBytes(SearchMeta{Shape: "paths", Paths: paths, Truncated: retained.Truncated, Total: retained.Seen}, maxMetaBytes)
}

// SearchViewFromMeta narrows opaque live or replayed result metadata to a
// search result view; nil for absent or malformed metadata.
func SearchViewFromMeta(meta json.RawMessage) tools.ToolResultView {
	if len(meta) == 0 {
		return nil
	}
	var record map[string]json.RawMessage
	if err := json.Unmarshal(meta, &record); err != nil || record == nil {
		return nil
	}
	var truncated bool
	var total float64
	if json.Unmarshal(record["truncated"], &truncated) != nil || json.Unmarshal(record["total"], &total) != nil ||
		!isKind(record["truncated"], 't', 'f') || !isKind(record["total"], '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9') {
		return nil
	}
	var shape string
	if json.Unmarshal(record["shape"], &shape) != nil || !isKind(record["shape"], '"') {
		return nil
	}
	switch shape {
	case "matches":
		var raw []json.RawMessage
		if !isKind(record["files"], '[') || json.Unmarshal(record["files"], &raw) != nil {
			return nil
		}
		files := make([]tools.SearchFileMatches, 0, len(raw))
		for _, item := range raw {
			file, ok := searchFileMatches(item)
			if !ok {
				return nil
			}
			files = append(files, file)
		}
		return tools.SearchMatchesResultView{Files: files, Truncated: truncated, Total: int(total)}
	case "paths":
		var raw []json.RawMessage
		if !isKind(record["paths"], '[') || json.Unmarshal(record["paths"], &raw) != nil {
			return nil
		}
		paths := make([]string, 0, len(raw))
		for _, item := range raw {
			var path string
			if !isKind(item, '"') || json.Unmarshal(item, &path) != nil {
				return nil
			}
			paths = append(paths, path)
		}
		return tools.SearchPathsResultView{Paths: paths, Truncated: truncated, Total: int(total)}
	}
	return nil
}

// isKind reports whether raw JSON starts with one of the given bytes (its
// JSON type), so a numeric-looking string never narrows as a number.
func isKind(raw json.RawMessage, first ...byte) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return false
	}
	return bytes.IndexByte(first, trimmed[0]) >= 0
}

func searchFileMatches(raw json.RawMessage) (tools.SearchFileMatches, bool) {
	var record map[string]json.RawMessage
	if !isKind(raw, '{') || json.Unmarshal(raw, &record) != nil {
		return tools.SearchFileMatches{}, false
	}
	var path string
	if !isKind(record["path"], '"') || json.Unmarshal(record["path"], &path) != nil {
		return tools.SearchFileMatches{}, false
	}
	var items []json.RawMessage
	if !isKind(record["matches"], '[') || json.Unmarshal(record["matches"], &items) != nil {
		return tools.SearchFileMatches{}, false
	}
	matches := make([]tools.SearchLineMatch, 0, len(items))
	for _, item := range items {
		var line map[string]json.RawMessage
		if !isKind(item, '{') || json.Unmarshal(item, &line) != nil {
			return tools.SearchFileMatches{}, false
		}
		var number float64
		var text string
		if !isKind(line["lineNumber"], '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9') || json.Unmarshal(line["lineNumber"], &number) != nil ||
			!isKind(line["line"], '"') || json.Unmarshal(line["line"], &text) != nil {
			return tools.SearchFileMatches{}, false
		}
		matches = append(matches, tools.SearchLineMatch{LineNumber: int(number), Line: text})
	}
	return tools.SearchFileMatches{Path: path, Matches: matches}, true
}
