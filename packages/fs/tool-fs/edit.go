// Port of DSH packages/fs/tool-fs/src/edit.ts.
//
// Model-facing literal edit, unique-match by default. It obtains an optional
// guard from the single intent slot, calls EditText without a separate stat,
// then records the observed version; no policy means an unconditional
// atomic edit.

package toolfs

import (
	"strings"

	"github.com/zeokeel/zeokeel/packages/core/tools"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// EditArgs are the `edit` tool's validated arguments plus the escalation
// fields.
type EditArgs struct {
	FilePath   string `json:"file_path"`
	OldString  string `json:"old_string"`
	NewString  string `json:"new_string"`
	ReplaceAll *bool  `json:"replace_all,omitempty"`
	FsEscalationArgs
}

// EditInput is the validated `edit` input after defaulting.
type EditInput struct {
	FilePath   string
	OldString  string
	NewString  string
	ReplaceAll bool
}

// EditValue is the `edit` tool's canonical output.
type EditValue struct {
	Path   string `json:"path"`
	Before string `json:"before"`
	After  string `json:"after"`
}

type editMeta struct {
	Path  string           `json:"path"`
	Diffs []tools.FileDiff `json:"diffs"`
}

// ParseEditArgs validates a non-blank file_path, a non-empty old_string,
// and old_string != new_string; replace_all defaults to false.
func ParseEditArgs(args EditArgs) (EditInput, error) {
	if strings.TrimSpace(args.FilePath) == "" {
		return EditInput{}, tools.NewToolArgsError([]string{"file_path must be a non-empty string"})
	}
	if args.OldString == "" {
		return EditInput{}, tools.NewToolArgsError([]string{"old_string must be a non-empty string"})
	}
	if args.OldString == args.NewString {
		return EditInput{}, tools.NewToolArgsError([]string{"old_string and new_string must differ"})
	}
	return EditInput{FilePath: args.FilePath, OldString: args.OldString, NewString: args.NewString, ReplaceAll: args.ReplaceAll != nil && *args.ReplaceAll}, nil
}

// FormatEditOutput formats an edit success as the model-facing message.
func FormatEditOutput(displayPath string, replaceAll bool) string {
	if replaceAll {
		return "The file " + displayPath + " has been updated. All occurrences were successfully replaced."
	}
	return "The file " + displayPath + " has been updated successfully."
}

// applyEditTool registers the `edit` tool and its guidance.
func (p *plugin) applyEditTool(sandbox *FsSandboxController) error {
	retirement := "The edit tool is no longer available. Its guidance no longer applies."
	definition, err := tools.DefineTool(tools.DefineToolOptions[EditArgs, EditValue]{
		Name: "edit",
		Guidance: &tools.ToolGuidance{
			Order:      "TOOL_EDIT",
			Text:       "Read a file before editing it unless you just created or edited it in this session.",
			Retirement: &retirement,
		},
		Description: "Edit an existing UTF-8 text file by replacing literal text.",
		Parameters: sandbox.parameters(tools.ParameterSchemaSpec{
			tools.Prop("file_path", tools.ValueSchemaSpec{
				Type: "string", Required: true,
				Description: "Path to edit, resolved by the filesystem backend. " +
					"Provide `file_path` before `old_string` and `new_string` in the arguments.",
			}),
			tools.Prop("old_string", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "Literal text to replace."}),
			tools.Prop("new_string", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "Literal replacement text. Use an empty string to delete the match."}),
			tools.Prop("replace_all", tools.ValueSchemaSpec{Type: "boolean", Description: "Replace all matches. Defaults to false; when false, old_string must appear exactly once."}),
		}),
		Output: tools.DefineToolOutput[EditArgs, EditValue]{
			Schema: tools.ValueSchemaSpec{
				Type: "object", AdditionalProperties: tools.Bool(false),
				Properties: tools.ParameterSchemaSpec{
					tools.Prop("path", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "Canonical absolute path in the filesystem execution world."}),
					tools.Prop("before", tools.ValueSchemaSpec{Type: "string", Required: true}),
					tools.Prop("after", tools.ValueSchemaSpec{Type: "string", Required: true}),
				},
			},
			Render: func(args EditArgs, value EditValue) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(FormatEditOutput(value.Path, args.ReplaceAll != nil && *args.ReplaceAll))}
			},
			PresentationMeta: func(_ EditArgs, value EditValue) any {
				return editMeta{Path: value.Path, Diffs: plainDiffs(ComputeHunkDiffs(value.Path, value.Before, value.After))}
			},
		},
		Execute: func(args EditArgs, exec *tools.ToolExecution) (EditValue, error) {
			input, err := ParseEditArgs(args)
			if err != nil {
				return EditValue{}, err
			}
			policy, err := sandbox.ResolvePolicy("edit", args.FsEscalationArgs, exec)
			if err != nil {
				return EditValue{}, err
			}
			fs, err := p.fs()
			if err != nil {
				return EditValue{}, err
			}
			options, err := sessionResolveOptions(p.ctx, exec)
			if err != nil {
				return EditValue{}, err
			}
			target, err := fs.Resolve(exec.Signal, input.FilePath, options)
			if err != nil {
				return EditValue{}, err
			}
			outcome, err := func() (dshfs.FsEditOutcome, error) {
				intent, err := dshfs.EditIntent(exec.Signal, p.ctx, target, exec)
				if err != nil {
					return dshfs.FsEditOutcome{}, err
				}
				return fs.EditText(exec.Signal, target, dshfs.FsEditRequest{OldString: input.OldString, NewString: input.NewString, ReplaceAll: input.ReplaceAll}, intent, policy)
			}()
			if err != nil {
				return EditValue{}, RemediateFsError(sandbox.MapError(err, policy), target.DisplayPath)
			}
			path := recordMutation(p.ctx, fs, target, outcome.Version, exec)
			return EditValue{Path: path, Before: outcome.Before, After: outcome.After}, nil
		},
		PresentCall: func(args EditArgs) tools.ToolCallView {
			var oldText *string
			if args.OldString != "" {
				old := args.OldString
				oldText = &old
			}
			return tools.DiffCallView{
				Title:     "Edit " + args.FilePath,
				Diffs:     []tools.FileDiff{{Path: args.FilePath, OldText: oldText, NewText: args.NewString}},
				Locations: []tools.FileLocation{{Path: args.FilePath}},
			}
		},
		PresentResult: func(args EditArgs, result tools.ToolResult) tools.ToolResultView {
			if result.IsError {
				return nil
			}
			diffs := DiffsFromMeta(result.Meta)
			if diffs == nil {
				return nil
			}
			return tools.DiffResultView{Title: "Edit " + args.FilePath, Diffs: diffs}
		},
	})
	if err != nil {
		return err
	}
	return p.register(definition)
}
