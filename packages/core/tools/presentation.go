// Port of DSH packages/core/tools/src/presentation.ts.
//
// Tool render-intent vocabulary: the provider-neutral types a tool declares
// via ToolDefinition.PresentCall/PresentResult to say how one of its calls
// renders in a UI. DSH's `card`-tagged unions become interfaces implemented
// by one struct per card; each struct marshals with its `card` tag first.

package tools

import (
	"encoding/json"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// ToolCallKind is the category of a tool call, used by a UI to pick an icon
// or treatment; `other` is the default.
type ToolCallKind string

// The call kinds.
const (
	KindRead    ToolCallKind = "read"
	KindEdit    ToolCallKind = "edit"
	KindDelete  ToolCallKind = "delete"
	KindMove    ToolCallKind = "move"
	KindSearch  ToolCallKind = "search"
	KindExecute ToolCallKind = "execute"
	KindFetch   ToolCallKind = "fetch"
	KindOther   ToolCallKind = "other"
)

// FileLocation is a file location a tool reads or modifies (line 1-based;
// 0 = absent).
type FileLocation struct {
	Path string `json:"path"`
	Line int    `json:"line,omitempty"`
}

// FileDiff is a single-file change; OldText nil is a new file or an
// overwrite (no prior content at call time).
type FileDiff struct {
	Path    string  `json:"path"`
	OldText *string `json:"oldText"`
	NewText string  `json:"newText"`
}

// ToolCallView is the provider-neutral pending-call presentation
// (GenericCallView, TerminalCallView, or DiffCallView). nil is DSH
// `undefined`: the generic fallback.
type ToolCallView interface {
	// CallCard is the view's `card` tag.
	CallCard() string
}

// GenericCallView is the default titled tool-call card.
type GenericCallView struct {
	Title string       `json:"title"`
	Kind  ToolCallKind `json:"kind,omitempty"`
	// RawInput is the salient input to show (nil = none).
	RawInput  any                `json:"rawInput,omitempty"`
	Content   []llm.ContentBlock `json:"content,omitempty"`
	Locations []FileLocation     `json:"locations,omitempty"`
}

// CallCard implements ToolCallView.
func (GenericCallView) CallCard() string { return "generic" }

// MarshalJSON writes `card` first.
func (v GenericCallView) MarshalJSON() ([]byte, error) {
	type plain GenericCallView
	return withCard("generic", plain(v))
}

// TerminalCallView is a call that is a shell command running in a working
// directory.
type TerminalCallView struct {
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Cwd         string `json:"cwd,omitempty"`
}

// CallCard implements ToolCallView.
func (TerminalCallView) CallCard() string { return "terminal" }

// MarshalJSON writes `card` first.
func (v TerminalCallView) MarshalJSON() ([]byte, error) {
	type plain TerminalCallView
	return withCard("terminal", plain(v))
}

// DiffCallView is a call that creates or modifies files.
type DiffCallView struct {
	Title     string         `json:"title"`
	Diffs     []FileDiff     `json:"diffs"`
	Locations []FileLocation `json:"locations,omitempty"`
}

// CallCard implements ToolCallView.
func (DiffCallView) CallCard() string { return "diff" }

// MarshalJSON writes `card` first.
func (v DiffCallView) MarshalJSON() ([]byte, error) {
	type plain DiffCallView
	return withCard("diff", plain(v))
}

// ReadFileLine is one numbered line of a file.
type ReadFileLine struct {
	Number int    `json:"number"`
	Text   string `json:"text"`
}

// ToolResultView is how a tool wants the completed call shown
// (GenericResultView, TerminalResultView, DiffResultView, a search view,
// ReadResultView, or a web view). nil keeps the pending title and renders
// the raw result content.
type ToolResultView interface {
	// ResultCard is the view's `card` tag.
	ResultCard() string
}

// GenericResultView is the default completed card.
type GenericResultView struct {
	Title   string             `json:"title,omitempty"`
	Content []llm.ContentBlock `json:"content,omitempty"`
}

// ResultCard implements ToolResultView.
func (GenericResultView) ResultCard() string { return "generic" }

// MarshalJSON writes `card` first.
func (v GenericResultView) MarshalJSON() ([]byte, error) {
	type plain GenericResultView
	return withCard("generic", plain(v))
}

// TerminalResultView is the completed state of a TerminalCallView. ExitCode
// and Signal are mutually exclusive (nil/"" = absent).
type TerminalResultView struct {
	Title    string `json:"title,omitempty"`
	Output   string `json:"output,omitempty"`
	ExitCode *int   `json:"exitCode,omitempty"`
	Signal   string `json:"signal,omitempty"`
}

// ResultCard implements ToolResultView.
func (TerminalResultView) ResultCard() string { return "terminal" }

// MarshalJSON writes `card` first.
func (v TerminalResultView) MarshalJSON() ([]byte, error) {
	type plain TerminalResultView
	return withCard("terminal", plain(v))
}

// DiffResultView is a completed file mutation rendered as an inline diff.
type DiffResultView struct {
	Title string     `json:"title,omitempty"`
	Diffs []FileDiff `json:"diffs"`
}

// ResultCard implements ToolResultView.
func (DiffResultView) ResultCard() string { return "diff" }

// MarshalJSON writes `card` first.
func (v DiffResultView) MarshalJSON() ([]byte, error) {
	type plain DiffResultView
	return withCard("diff", plain(v))
}

// SearchLineMatch is one matched line inside a SearchFileMatches group.
type SearchLineMatch struct {
	LineNumber int    `json:"lineNumber"`
	Line       string `json:"line"`
}

// SearchFileMatches is one file's grouped content matches.
type SearchFileMatches struct {
	Path    string            `json:"path"`
	Matches []SearchLineMatch `json:"matches"`
}

// SearchMatchesResultView is a completed content search grouped by file
// (`card: 'search', shape: 'matches'`).
type SearchMatchesResultView struct {
	Title     string              `json:"title,omitempty"`
	Files     []SearchFileMatches `json:"files"`
	Truncated bool                `json:"truncated"`
	Total     int                 `json:"total"`
}

// ResultCard implements ToolResultView.
func (SearchMatchesResultView) ResultCard() string { return "search" }

// MarshalJSON writes `card` and `shape` first.
func (v SearchMatchesResultView) MarshalJSON() ([]byte, error) {
	type plain SearchMatchesResultView
	return withTags([][2]string{{"card", "search"}, {"shape", "matches"}}, plain(v))
}

// SearchPathsResultView is a completed path search (`shape: 'paths'`).
type SearchPathsResultView struct {
	Title     string   `json:"title,omitempty"`
	Paths     []string `json:"paths"`
	Truncated bool     `json:"truncated"`
	Total     int      `json:"total"`
}

// ResultCard implements ToolResultView.
func (SearchPathsResultView) ResultCard() string { return "search" }

// MarshalJSON writes `card` and `shape` first.
func (v SearchPathsResultView) MarshalJSON() ([]byte, error) {
	type plain SearchPathsResultView
	return withTags([][2]string{{"card", "search"}, {"shape", "paths"}}, plain(v))
}

// ReadResultView is a completed file read rendered as a line-numbered view.
type ReadResultView struct {
	Title      string             `json:"title,omitempty"`
	Path       string             `json:"path"`
	Offset     int                `json:"offset"`
	Lines      []ReadFileLine     `json:"lines"`
	TotalLines int                `json:"totalLines"`
	Lang       string             `json:"lang,omitempty"`
	Content    []llm.ContentBlock `json:"content,omitempty"`
}

// ResultCard implements ToolResultView.
func (ReadResultView) ResultCard() string { return "read" }

// MarshalJSON writes `card` first.
func (v ReadResultView) MarshalJSON() ([]byte, error) {
	type plain ReadResultView
	return withCard("read", plain(v))
}

// WebSource is one citeable source in a WebSearchResultView.
type WebSource struct {
	URL         string `json:"url"`
	Title       string `json:"title,omitempty"`
	Snippet     string `json:"snippet,omitempty"`
	PublishedAt string `json:"publishedAt,omitempty"`
}

// WebSearchResultView is the completed state of a `web_search` call
// (`card: 'web', kind: 'search'`).
type WebSearchResultView struct {
	Title     string      `json:"title,omitempty"`
	Sources   []WebSource `json:"sources"`
	Answer    string      `json:"answer,omitempty"`
	Truncated bool        `json:"truncated"`
}

// ResultCard implements ToolResultView.
func (WebSearchResultView) ResultCard() string { return "web" }

// MarshalJSON writes `card` and `kind` first.
func (v WebSearchResultView) MarshalJSON() ([]byte, error) {
	type plain WebSearchResultView
	return withTags([][2]string{{"card", "web"}, {"kind", "search"}}, plain(v))
}

// WebFetchResultView is the completed state of a `web_fetch` call
// (`card: 'web', kind: 'fetch'`).
type WebFetchResultView struct {
	Title      string `json:"title,omitempty"`
	URL        string `json:"url"`
	StatusCode int    `json:"statusCode"`
	Truncated  bool   `json:"truncated"`
}

// ResultCard implements ToolResultView.
func (WebFetchResultView) ResultCard() string { return "web" }

// MarshalJSON writes `card` and `kind` first.
func (v WebFetchResultView) MarshalJSON() ([]byte, error) {
	type plain WebFetchResultView
	return withTags([][2]string{{"card", "web"}, {"kind", "fetch"}}, plain(v))
}

func withCard(card string, body any) ([]byte, error) {
	return withTags([][2]string{{"card", card}}, body)
}

// withTags prepends string tag fields to an encoded object.
func withTags(tags [][2]string, body any) ([]byte, error) {
	encoded, err := marshalJSON(body)
	if err != nil {
		return nil, err
	}
	var prefix []byte
	prefix = append(prefix, '{')
	for index, tag := range tags {
		if index > 0 {
			prefix = append(prefix, ',')
		}
		key, _ := json.Marshal(tag[0])
		value, _ := json.Marshal(tag[1])
		prefix = append(prefix, key...)
		prefix = append(prefix, ':')
		prefix = append(prefix, value...)
	}
	rest := encoded[1:]
	if len(rest) > 1 {
		prefix = append(prefix, ',')
	}
	return append(prefix, rest...), nil
}
