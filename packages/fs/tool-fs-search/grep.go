// Port of DSH packages/fs/tool-fs-search/src/grep.ts.
//
// The model-facing `grep` tool: search file contents with a ripgrep regular
// expression through a fixed line-oriented `rg --json` command.

package toolfssearch

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/spill/spill"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	outputretention "github.com/zeokeel/zeokeel/packages/util/output-retention"
)

// GREP_MAX_MATCHES is the default cap on flat matches retained inline.
const GREP_MAX_MATCHES = 250

// GREP_MAX_LINE_BYTES is the default cap in bytes on one matched-line preview.
const GREP_MAX_LINE_BYTES = 2000

// GrepToolCaps are the resolved grep-tool caps.
type GrepToolCaps struct {
	MaxMatches        int
	MaxLineBytes      int
	MaxMetaBytes      int
	RawOutputMaxBytes int
	GraceMs           int
	StderrMaxBytes    int
	TimeoutMs         int
}

// GrepArgs are the schema-validated `grep` arguments.
type GrepArgs struct {
	Pattern string  `json:"pattern"`
	Path    *string `json:"path,omitempty"`
	Include *string `json:"include,omitempty"`
}

// GrepInput is the validated `grep` input (nil = omitted).
type GrepInput struct {
	Pattern string
	Path    *string
	Include *string
}

func validateInclude(include string) error {
	if strings.TrimSpace(include) == "" {
		return tools.NewToolArgsError([]string{"include must be a non-empty glob when given"})
	}
	if strings.HasPrefix(include, "!") {
		return tools.NewToolArgsError([]string{`include must be a positive glob filter; negated patterns ("!…") are not supported`})
	}
	braceDepth := 0
	for _, char := range include {
		switch char {
		case '{':
			braceDepth++
		case '}':
			braceDepth = max(0, braceDepth-1)
		case ',':
			if braceDepth == 0 {
				return tools.NewToolArgsError([]string{"include must be one glob, not a comma-separated list (use {a,b} alternation instead)"})
			}
		}
	}
	return nil
}

// ParseGrepArgs validates value constraints the schema cannot express. An
// exact empty include is treated as omitted.
func ParseGrepArgs(args GrepArgs) (GrepInput, error) {
	if args.Pattern == "" {
		return GrepInput{}, tools.NewToolArgsError([]string{"pattern must be a non-empty string"})
	}
	if args.Path != nil && strings.TrimSpace(*args.Path) == "" {
		return GrepInput{}, tools.NewToolArgsError([]string{"path must be a non-empty string when given"})
	}
	include := args.Include
	if include != nil && *include == "" {
		include = nil
	}
	if include != nil {
		if err := validateInclude(*include); err != nil {
			return GrepInput{}, err
		}
	}
	return GrepInput{Pattern: args.Pattern, Path: args.Path, Include: include}, nil
}

// BuildGrepCommand builds the fixed line-oriented `rg --json` argv for one
// `grep` call; every model value is a plain argv element.
func BuildGrepCommand(input GrepInput) []string {
	parts := []string{"--json", "--regexp=" + input.Pattern}
	if input.Include != nil {
		parts = append(parts, "--glob="+*input.Include)
	}
	if input.Path != nil {
		parts = append(parts, "--", *input.Path)
	}
	return parts
}

func malformedRecord(detail string, cause error) *SearchError {
	return NewSearchError(fmt.Sprintf("grep received malformed ripgrep --json output (%s)", detail), SEARCH_FAILED, cause)
}

func parseRecord(line string) (*GrepMatch, error) {
	var parsed any
	if err := json.Unmarshal([]byte(line), &parsed); err != nil {
		return nil, malformedRecord("a line is not JSON", err)
	}
	var record map[string]any
	switch typed := parsed.(type) {
	case map[string]any:
		record = typed
	case []any:
		// A JS array is an object with no `type`: framing, not a match.
		return nil, nil
	default:
		return nil, malformedRecord("a record is not an object", nil)
	}
	if kind, _ := record["type"].(string); kind != "match" {
		return nil, nil
	}
	data, ok := record["data"].(map[string]any)
	if !ok {
		if _, isArray := record["data"].([]any); !isArray {
			return nil, malformedRecord("a match record has no data", nil)
		}
		data = map[string]any{}
	}
	var pathText string
	pathOK := false
	if path, isObject := data["path"].(map[string]any); isObject {
		pathText, pathOK = path["text"].(string)
	}
	if !pathOK {
		return nil, malformedRecord("a match record has no path text", nil)
	}
	lineNumber, ok := data["line_number"].(float64)
	if !ok {
		return nil, malformedRecord("a match record has no line number", nil)
	}
	lines, isObject := data["lines"].(map[string]any)
	if !isObject {
		if _, isArray := data["lines"].([]any); !isArray {
			return nil, malformedRecord("a match record has no line content", nil)
		}
		lines = map[string]any{}
	}
	if text, ok := lines["text"].(string); ok {
		if strings.HasSuffix(text, "\r\n") {
			text = text[:len(text)-2]
		} else {
			text = strings.TrimSuffix(text, "\n")
		}
		return &GrepMatch{Path: pathText, LineNumber: int(lineNumber), Line: text}, nil
	}
	if _, ok := lines["bytes"].(string); ok {
		return &GrepMatch{Path: pathText, LineNumber: int(lineNumber), Line: "(line is not valid UTF-8)"}, nil
	}
	return nil, malformedRecord("a match record has neither line text nor bytes", nil)
}

// ParseGrepMatches parses complete `rg --json` stdout into flat matches, in
// output order. Only `match` records are consumed.
func ParseGrepMatches(stdout string) ([]GrepMatch, error) {
	matches := []GrepMatch{}
	for _, line := range strings.Split(stdout, "\n") {
		if line == "" {
			continue
		}
		match, err := parseRecord(line)
		if err != nil {
			return nil, err
		}
		if match != nil {
			matches = append(matches, *match)
		}
	}
	return matches, nil
}

func matchNoun(count int) string {
	if count == 1 {
		return "match"
	}
	return "matches"
}

// FormatGrepMatches groups flat matches by file (first-seen order) into the
// model-facing body.
func FormatGrepMatches(matches []GrepMatch) string {
	groups := GroupMatchesByFile(matches)
	sections := make([]string, len(groups))
	for index, group := range groups {
		rows := make([]string, len(group.Matches))
		for at, match := range group.Matches {
			rows[at] = fmt.Sprintf("Line %d: %s", match.LineNumber, match.Line)
		}
		sections[index] = group.Path + "\n" + strings.Join(rows, "\n")
	}
	return strings.Join(sections, "\n\n")
}

// FormatGrepOutput formats the model-facing `grep` result: a found-count
// header, the retained matches grouped by file, then — when capped — a
// recovery footer.
func FormatGrepOutput(retained outputretention.RetainedItems[GrepMatch], spillRef *spill.SpillRef) string {
	header := fmt.Sprintf("Found %d %s", retained.Seen, matchNoun(retained.Seen))
	if retained.Truncated {
		header = fmt.Sprintf("Found %d of %d matches", retained.Kept, retained.Seen)
	}
	body := FormatGrepMatches(retained.Items)
	if !retained.Truncated {
		return header + "\n\n" + body
	}
	recovery := "The complete result could not be saved; narrow pattern, path, or include to see more."
	if spillRef != nil {
		recovery = fmt.Sprintf("Full grep result stored at: %s. %s", spillRef.Locator, spillRef.RetrievalHint)
	}
	return header + "\n\n" + body + "\n\n(" + recovery + ")"
}

func formatRetainedGrep(retained outputretention.RetainedItems[GrepMatch], spillRef *spill.SpillRef) string {
	if retained.Seen == 0 {
		return "No matches found"
	}
	return FormatGrepOutput(retained, spillRef)
}

// PresentGrepCall is the pending-call presentation: a search card titled by
// the pattern (and target / include filter).
func PresentGrepCall(args GrepArgs) tools.ToolCallView {
	where := ""
	if args.Path != nil {
		where = " in " + *args.Path
	}
	filter := ""
	if args.Include != nil && *args.Include != "" {
		filter = " (" + *args.Include + ")"
	}
	return tools.GenericCallView{Title: "Grep " + args.Pattern + where + filter, Kind: tools.KindSearch, RawInput: args.Pattern}
}

// PresentGrepResult is the completed-call presentation projected from the
// result's presentationMeta; nil for the generic fallback.
func PresentGrepResult(_ GrepArgs, result tools.ToolResult) tools.ToolResultView {
	if result.IsError {
		return nil
	}
	view, ok := SearchViewFromMeta(result.Meta).(tools.SearchMatchesResultView)
	if !ok {
		return nil
	}
	return view
}

// GrepValue is the canonical `grep` value.
type GrepValue struct {
	Matches []GrepMatch `json:"matches"`
}

func applyGrepTool(ctx cordis.Context, service *tools.ToolsService, runtime subprocess.Runtime, workingDirectory WorkingDirectory, caps GrepToolCaps) error {
	retirement := "The grep tool is no longer available. Its guidance no longer applies."
	matchItem := tools.ValueSchemaSpec{
		Type:                 "object",
		AdditionalProperties: tools.Bool(false),
		Properties: tools.ParameterSchemaSpec{
			tools.Prop("path", tools.ValueSchemaSpec{Type: "string", Required: true}),
			tools.Prop("lineNumber", tools.ValueSchemaSpec{Type: "integer", Required: true}),
			tools.Prop("line", tools.ValueSchemaSpec{Type: "string", Required: true}),
		},
	}
	tool, err := tools.DefineTool(tools.DefineToolOptions[GrepArgs, GrepValue]{
		Name: "grep",
		Guidance: &tools.ToolGuidance{
			Order:      "TOOL_GREP",
			Text:       "Use the grep tool — not shell grep or rg — to search file contents. Use read on a matched file when you need surrounding context.",
			Retirement: &retirement,
		},
		Description: "Search file contents with a ripgrep regular expression. Returns matching lines with line numbers, grouped by file. " +
			fmt.Sprintf("Returns up to %d matches; a larger result reports where the complete match list was saved.", caps.MaxMatches),
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("pattern", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "Regular expression to search for (ripgrep syntax)."}),
			tools.Prop("path", tools.ValueSchemaSpec{Type: "string", Description: "File or directory to search. Defaults to the session workspace; a relative path resolves against it."}),
			tools.Prop("include", tools.ValueSchemaSpec{Type: "string", Description: `One glob filter for which files to search (e.g. "*.ts", "*.{js,jsx}"). Not a list; negation is not supported.`}),
		},
		TimeoutMs: float64(caps.TimeoutMs),
		// Matches record no file observation; over-cap spilling runs in model-ordered post-execute.
		IsConcurrencySafe: func(GrepArgs) bool { return true },
		Output: tools.DefineToolOutput[GrepArgs, GrepValue]{
			Schema: tools.ValueSchemaSpec{
				Type:                 "object",
				AdditionalProperties: tools.Bool(false),
				Properties: tools.ParameterSchemaSpec{
					tools.Prop("matches", tools.ValueSchemaSpec{Type: "array", Required: true, Items: &matchItem}),
				},
			},
			Render: func(_ GrepArgs, value GrepValue) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(formatRetainedGrep(RetainGrepMatches(value.Matches, caps.MaxMatches, caps.MaxLineBytes), nil))}
			},
			PresentationMeta: func(_ GrepArgs, value GrepValue) any {
				retained := RetainGrepMatches(value.Matches, caps.MaxMatches, caps.MaxLineBytes)
				return GrepSearchMeta(RetainedPage[GrepMatch]{Items: retained.Items, Truncated: retained.Truncated, Seen: retained.Seen}, caps.MaxMetaBytes)
			},
		},
		Execute: func(args GrepArgs, exec *tools.ToolExecution) (GrepValue, error) {
			input, err := ParseGrepArgs(args)
			if err != nil {
				return GrepValue{}, err
			}
			run, err := RunRipgrep(runtime, workingDirectory, exec, "grep", BuildGrepCommand(input), caps.RawOutputMaxBytes, caps.GraceMs, caps.StderrMaxBytes)
			if err != nil {
				return GrepValue{}, err
			}
			if run.NoMatches {
				return GrepValue{Matches: []GrepMatch{}}, nil
			}
			parsed, err := ParseGrepMatches(run.Stdout)
			if err != nil {
				return GrepValue{}, err
			}
			all := make([]GrepMatch, 0, len(parsed))
			for _, raw := range parsed {
				all = append(all, GrepMatch{Path: ToWorkdirRelative(raw.Path, run.Workdir), LineNumber: raw.LineNumber, Line: raw.Line})
			}
			return GrepValue{Matches: all}, nil
		},
		PresentCall:   PresentGrepCall,
		PresentResult: PresentGrepResult,
	})
	if err != nil {
		return err
	}
	if _, err := service.Register(ctx, tool); err != nil {
		return err
	}
	_, err = tools.OnPostExecute(ctx, func(_ context.Context, exec *tools.ToolExecution, result tools.ToolExecutionResult, next func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
		decision, err := next()
		if err != nil {
			return decision, err
		}
		raw := acceptedDirectCallValue(tool, exec, result, decision)
		if raw == nil {
			return decision, nil
		}
		var value GrepValue
		if err := json.Unmarshal(raw, &value); err != nil {
			return decision, nil
		}
		matches := value.Matches
		if len(matches) <= caps.MaxMatches {
			return decision, nil
		}
		// The spill artifact holds the COMPLETE result: preview each line,
		// but keep every match (no inline cap).
		previewedAll := make([]GrepMatch, len(matches))
		for index, match := range matches {
			match.Line = PreviewLine(match.Line, caps.MaxLineBytes)
			previewedAll[index] = match
		}
		spillRef := TrySaveFormattedResult(ctx, exec, "grep-results.txt",
			fmt.Sprintf("Found %d %s\n\n%s", len(matches), matchNoun(len(matches)), FormatGrepMatches(previewedAll)))
		return tools.PostToolDecision{
			Kind:               tools.DecisionAccept,
			Content:            []llm.ContentBlock{llm.TextBlock(formatRetainedGrep(RetainGrepMatches(matches, caps.MaxMatches, caps.MaxLineBytes), spillRef))},
			AdditionalContexts: decision.AdditionalContexts,
		}, nil
	})
	return err
}
