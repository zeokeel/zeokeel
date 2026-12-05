// Port of DSH packages/fs/tool-fs/src/read.ts.
//
// Model-facing UTF-8 read. It performs one provider stat for type, routing,
// and observed version, streams large or size-unknown files, renders a
// bounded window, then emits the observation.

package toolfs

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/zeokeel/zeokeel/packages/core/tools"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// READ_LIMIT is the default and maximum number of lines returned by one
// `read` call (the `readLimit` config).
const READ_LIMIT = 2000

// STREAM_MIN_SIZE is the default streaming threshold (the
// `readStreamMinSize` config): files at or above this size stream.
const STREAM_MIN_SIZE = 10 * 1024 * 1024

// ReadToolCaps are the resolved read-tool caps.
type ReadToolCaps struct {
	Limit         int
	MaxLineLength int
	MaxBytes      int
	StreamMinSize int
}

// ReadArgs are the `read` tool's arguments.
type ReadArgs struct {
	FilePath string   `json:"file_path"`
	Offset   *float64 `json:"offset,omitempty"`
	Limit    *float64 `json:"limit,omitempty"`
}

// ReadInput is the validated `read` input after defaulting.
type ReadInput struct {
	FilePath string
	Offset   int
	Limit    int
}

// ReadValue is the `read` tool's canonical output.
type ReadValue struct {
	Path       string         `json:"path"`
	Offset     int            `json:"offset"`
	Lines      []FileTextLine `json:"lines"`
	TotalLines int            `json:"totalLines"`
}

func parsePositiveInteger(value float64, name string) (int, error) {
	if math.IsNaN(value) || math.IsInf(value, 0) || value != math.Trunc(value) || value < 1 {
		return 0, tools.NewToolArgsError([]string{name + " must be a positive integer"})
	}
	return int(value), nil
}

// ParseReadArgs validates value constraints the schema DSL can't express;
// maxLimit is both the default `limit` and the largest one accepted.
func ParseReadArgs(args ReadArgs, maxLimit int) (ReadInput, error) {
	if strings.TrimSpace(args.FilePath) == "" {
		return ReadInput{}, tools.NewToolArgsError([]string{"file_path must be a non-empty string"})
	}
	input := ReadInput{FilePath: args.FilePath, Offset: 1, Limit: maxLimit}
	if args.Offset != nil {
		offset, err := parsePositiveInteger(*args.Offset, "offset")
		if err != nil {
			return ReadInput{}, err
		}
		input.Offset = offset
	}
	if args.Limit != nil {
		limit, err := parsePositiveInteger(*args.Limit, "limit")
		if err != nil {
			return ReadInput{}, err
		}
		input.Limit = limit
	}
	if input.Limit > maxLimit {
		return ReadInput{}, tools.NewToolArgsError([]string{fmt.Sprintf("limit must be less than or equal to %d", maxLimit)})
	}
	return input, nil
}

// jsNumber renders a JS number the way template literals do (finite range).
func jsNumber(value float64) string {
	return strconv.FormatFloat(value, 'f', -1, 64)
}

var readEnvelope = regexp.MustCompile(`^<path>[^\n]*</path>\n<type>file</type>\n<content>\n((?s:.*))\n</content>$`)

func readFileLines(lines []FileTextLine) []tools.ReadFileLine {
	out := make([]tools.ReadFileLine, len(lines))
	for i, line := range lines {
		out[i] = tools.ReadFileLine{Number: line.Number, Text: line.Text}
	}
	return out
}

// presentReadResult is the `read` result presenter.
func presentReadResult(result tools.ToolResult) tools.ToolResultView {
	if result.IsError {
		return nil
	}
	meta, ok := ReadMetaFromMeta(result.Meta)
	if !ok {
		return nil
	}
	if len(result.Content) != 1 || result.Content[0].Type != llm.BlockText {
		return nil
	}
	match := readEnvelope.FindStringSubmatch(result.Content[0].Text)
	if match == nil {
		return nil
	}
	return tools.ReadResultView{
		Path: meta.Path, Offset: meta.Offset, Lines: readFileLines(meta.Lines), TotalLines: meta.TotalLines,
		Lang: meta.Lang, Content: []llm.ContentBlock{llm.TextBlock(match[1])},
	}
}

// presentReadCall is the `read` call presenter.
func presentReadCall(args ReadArgs) tools.ToolCallView {
	offset := 1.0
	if args.Offset != nil {
		offset = *args.Offset
	}
	window := ""
	switch {
	case args.Limit != nil && *args.Limit > 0:
		window = fmt.Sprintf(" (%s - %s)", jsNumber(offset), jsNumber(offset+*args.Limit-1))
	case args.Offset != nil:
		window = fmt.Sprintf(" (from line %s)", jsNumber(*args.Offset))
	}
	return tools.GenericCallView{
		Title:     "Read " + args.FilePath + window,
		Kind:      tools.KindRead,
		Locations: []tools.FileLocation{{Path: args.FilePath, Line: int(offset)}},
	}
}

// applyReadTool registers the `read` tool and its system-prompt guidance.
func (p *plugin) applyReadTool(caps ReadToolCaps) error {
	retirement := "The read tool is no longer available. Its guidance no longer applies."
	definition, err := tools.DefineTool(tools.DefineToolOptions[ReadArgs, ReadValue]{
		Name: "read",
		Guidance: &tools.ToolGuidance{
			Order:      "TOOL_READ",
			Text:       "Use the read tool — not shell commands like cat, sed, head, or tail — to inspect text files. Use offset and limit to read a line range or continue a large file.",
			Retirement: &retirement,
		},
		Description: "Read a UTF-8 text file and return line-numbered content.",
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("file_path", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "Path to read, resolved by the filesystem backend."}),
			tools.Prop("offset", tools.ValueSchemaSpec{Type: "number", Description: "1-based first line to return. Defaults to 1."}),
			tools.Prop("limit", tools.ValueSchemaSpec{Type: "number", Description: fmt.Sprintf("Maximum number of lines to return. Defaults to %d.", caps.Limit)}),
		},
		Output: tools.DefineToolOutput[ReadArgs, ReadValue]{
			Schema: tools.ValueSchemaSpec{
				Type: "object", AdditionalProperties: tools.Bool(false),
				Properties: tools.ParameterSchemaSpec{
					tools.Prop("path", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "Canonical absolute path in the filesystem execution world."}),
					tools.Prop("offset", tools.ValueSchemaSpec{Type: "integer", Required: true}),
					tools.Prop("lines", tools.ValueSchemaSpec{
						Type: "array", Required: true,
						Items: &tools.ValueSchemaSpec{
							Type: "object", AdditionalProperties: tools.Bool(false),
							Properties: tools.ParameterSchemaSpec{
								tools.Prop("number", tools.ValueSchemaSpec{Type: "integer", Required: true}),
								tools.Prop("text", tools.ValueSchemaSpec{Type: "string", Required: true}),
							},
						},
					}),
					tools.Prop("totalLines", tools.ValueSchemaSpec{Type: "integer", Required: true}),
				},
			},
			Render: func(args ReadArgs, value ReadValue) []llm.ContentBlock {
				limit := caps.Limit
				if input, err := ParseReadArgs(args, caps.Limit); err == nil {
					limit = input.Limit
				}
				endLine := max(0, value.Offset-1)
				if n := len(value.Lines); n > 0 {
					endLine = value.Lines[n-1].Number
				}
				truncatedByBytes := len(value.Lines) < limit && endLine < value.TotalLines
				return []llm.ContentBlock{llm.TextBlock(FormatReadOutput(value.Path, FileReadOutcome{
					Offset: value.Offset, Lines: value.Lines, TotalLines: value.TotalLines, TruncatedByBytes: truncatedByBytes,
				}))}
			},
			PresentationMeta: func(_ ReadArgs, value ReadValue) any {
				lines := value.Lines
				if lines == nil {
					lines = []FileTextLine{}
				}
				return FsReadMeta{Path: value.Path, Offset: value.Offset, Lines: lines, TotalLines: value.TotalLines, Lang: LangFromPath(value.Path)}
			},
		},
		IsConcurrencySafe: func(ReadArgs) bool { return true },
		Execute: func(args ReadArgs, exec *tools.ToolExecution) (ReadValue, error) {
			input, err := ParseReadArgs(args, caps.Limit)
			if err != nil {
				return ReadValue{}, err
			}
			fs, err := p.fs()
			if err != nil {
				return ReadValue{}, err
			}
			target, info, err := resolveRegularReadTarget(p.ctx, fs, exec, input.FilePath)
			if err != nil {
				return ReadValue{}, err
			}
			var chunks dshfs.TextStream
			if info.Size == nil || *info.Size >= int64(caps.StreamMinSize) {
				chunks, err = fs.StreamText(exec.Signal, target)
			} else {
				var text string
				text, err = fs.ReadText(exec.Signal, target)
				chunks = wholeText(text)
			}
			if err != nil {
				return ReadValue{}, err
			}
			window, err := BuildWindow(chunks, ReadWindow{Offset: input.Offset, Limit: input.Limit, MaxLineLength: caps.MaxLineLength, MaxBytes: caps.MaxBytes}, target.DisplayPath)
			if err != nil {
				return ReadValue{}, err
			}
			outcome := ReadValue{Path: fs.ProcessPath(target), Offset: input.Offset, Lines: window.Lines, TotalLines: window.TotalLines}
			dshfs.EmitObserved(p.ctx, target, dshfs.FsObservation{Kind: "present", Version: info.Version}, exec)
			return outcome, nil
		},
		PresentResult: func(_ ReadArgs, result tools.ToolResult) tools.ToolResultView { return presentReadResult(result) },
		PresentCall:   presentReadCall,
	})
	if err != nil {
		return err
	}
	return p.register(definition)
}
