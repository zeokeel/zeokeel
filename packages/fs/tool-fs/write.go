// Port of DSH packages/fs/tool-fs/src/write.ts.
//
// Model-facing full-file write. It obtains an optional intent from the
// single policy slot, calls WriteText without a stat, then records the
// resulting version; no policy means an unconditional atomic
// create-or-overwrite.

package toolfs

import (
	"strings"

	"github.com/zeokeel/zeokeel/packages/core/tools"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// WriteArgs are the `write` tool's validated arguments: the base parameters
// plus the escalation fields, advertised only under a confining ctx.fs.
type WriteArgs struct {
	FilePath string `json:"file_path"`
	Content  string `json:"content"`
	FsEscalationArgs
}

// WriteValue is the `write` tool's canonical output.
type WriteValue struct {
	Path      string  `json:"path"`
	Operation string  `json:"operation"`
	Before    *string `json:"before"`
	After     string  `json:"after"`
}

type writeMeta struct {
	Operation string           `json:"operation"`
	Path      string           `json:"path"`
	Diffs     []tools.FileDiff `json:"diffs"`
}

// ParseWriteArgs validates a non-blank file_path; an empty content is
// legitimate.
func ParseWriteArgs(args WriteArgs) (filePath, content string, err error) {
	if strings.TrimSpace(args.FilePath) == "" {
		return "", "", tools.NewToolArgsError([]string{"file_path must be a non-empty string"})
	}
	return args.FilePath, args.Content, nil
}

// FormatWriteOutput formats a write outcome as one model-facing text block
// body; operation selects the Created/Updated wording.
func FormatWriteOutput(displayPath, operation string) string {
	verb := "Updated"
	if operation == "create" {
		verb = "Created"
	}
	return "<path>" + displayPath + "</path>\n<type>file</type>\n<content>\n" + verb + " file\n</content>"
}

func plainDiffs(diffs []tools.FileDiff) []tools.FileDiff {
	if diffs == nil {
		return []tools.FileDiff{}
	}
	return diffs
}

// applyWriteTool registers the `write` tool and its guidance; withEdit adds
// the edit recommendation to the guidance.
func (p *plugin) applyWriteTool(sandbox *FsSandboxController, withEdit bool) error {
	guidance := "Read an existing file before overwriting it with write"
	if withEdit {
		guidance += " and prefer edit for targeted changes"
	}
	retirement := "The write tool is no longer available. Its guidance no longer applies."
	definition, err := tools.DefineTool(tools.DefineToolOptions[WriteArgs, WriteValue]{
		Name:        "write",
		Guidance:    &tools.ToolGuidance{Order: "TOOL_WRITE", Text: guidance + ".", Retirement: &retirement},
		Description: "Create or fully replace a UTF-8 text file.",
		Parameters: sandbox.parameters(tools.ParameterSchemaSpec{
			tools.Prop("file_path", tools.ValueSchemaSpec{
				Type: "string", Required: true,
				Description: "Path to write, resolved by the filesystem backend. " +
					"Provide `file_path` before `content` in the arguments.",
			}),
			tools.Prop("content", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "Full UTF-8 text content to write."}),
		}),
		Output: tools.DefineToolOutput[WriteArgs, WriteValue]{
			Schema: tools.ValueSchemaSpec{
				Type: "object", AdditionalProperties: tools.Bool(false),
				Properties: tools.ParameterSchemaSpec{
					tools.Prop("path", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "Canonical absolute path in the filesystem execution world."}),
					tools.Prop("operation", tools.ValueSchemaSpec{Type: "string", Required: true, Enum: []any{"create", "update"}}),
					tools.Prop("before", tools.ValueSchemaSpec{Required: true, OneOf: []tools.ValueSchemaSpec{{Type: "string"}, {Type: "null"}}}),
					tools.Prop("after", tools.ValueSchemaSpec{Type: "string", Required: true}),
				},
			},
			Render: func(_ WriteArgs, value WriteValue) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(FormatWriteOutput(value.Path, value.Operation))}
			},
			PresentationMeta: func(_ WriteArgs, value WriteValue) any {
				diffs := []tools.FileDiff{}
				if value.Before != nil {
					diffs = ComputeHunkDiffs(value.Path, *value.Before, value.After)
				}
				return writeMeta{Operation: value.Operation, Path: value.Path, Diffs: diffs}
			},
		},
		Execute: func(args WriteArgs, exec *tools.ToolExecution) (WriteValue, error) {
			filePath, content, err := ParseWriteArgs(args)
			if err != nil {
				return WriteValue{}, err
			}
			policy, err := sandbox.ResolvePolicy("write", args.FsEscalationArgs, exec)
			if err != nil {
				return WriteValue{}, err
			}
			fs, err := p.fs()
			if err != nil {
				return WriteValue{}, err
			}
			options, err := sessionResolveOptions(p.ctx, exec)
			if err != nil {
				return WriteValue{}, err
			}
			target, err := fs.Resolve(exec.Signal, filePath, options)
			if err != nil {
				return WriteValue{}, err
			}
			intent, err := dshfs.WriteIntent(exec.Signal, p.ctx, target, exec)
			if err != nil {
				return WriteValue{}, err
			}
			outcome, err := fs.WriteText(exec.Signal, target, content, intent, policy)
			if err != nil {
				return WriteValue{}, RemediateFsError(sandbox.MapError(err, policy), target.DisplayPath)
			}
			path := recordMutation(p.ctx, fs, target, outcome.Version, exec)
			return WriteValue{Path: path, Operation: outcome.Operation, Before: outcome.Before, After: outcome.After}, nil
		},
		PresentCall: func(args WriteArgs) tools.ToolCallView {
			return tools.DiffCallView{
				Title:     "Write " + args.FilePath,
				Diffs:     []tools.FileDiff{{Path: args.FilePath, OldText: nil, NewText: args.Content}},
				Locations: []tools.FileLocation{{Path: args.FilePath}},
			}
		},
		PresentResult: func(args WriteArgs, result tools.ToolResult) tools.ToolResultView {
			if result.IsError {
				return nil
			}
			diffs := DiffsFromMeta(result.Meta)
			if diffs == nil {
				path := PathFromMeta(result.Meta)
				if path == "" {
					path = args.FilePath
				}
				diffs = []tools.FileDiff{{Path: path, OldText: nil, NewText: args.Content}}
			}
			return tools.DiffResultView{Title: "Write " + args.FilePath, Diffs: diffs}
		},
	})
	if err != nil {
		return err
	}
	return p.register(definition)
}
