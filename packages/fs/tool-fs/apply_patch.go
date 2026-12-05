// Port of DSH packages/fs/tool-fs/src/apply-patch.ts.
//
// Multi-file patch tool over the guarded patch executor.

package toolfs

import (
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// ApplyPatchArgs are the model arguments after tool-schema validation.
type ApplyPatchArgs struct {
	Input string `json:"input"`
	FsEscalationArgs
}

// applyApplyPatchTool registers the patch tool and its guidance.
func (p *plugin) applyApplyPatchTool(sandbox *FsSandboxController) error {
	definition, err := tools.DefineTool(tools.DefineToolOptions[ApplyPatchArgs, PatchToolValue]{
		Name: "apply_patch",
		Guidance: &tools.ToolGuidance{
			Order: "TOOL_APPLY_PATCH",
			Text: "Prefer apply_patch over separate edit calls for changes across files or separated regions. " +
				"Give every hunk enough surrounding context lines to match one place in the current file. " +
				"The whole patch is checked first (syntax, hunk matching, missing files) and a rejected patch changes nothing; " +
				"once applying starts, operations run in order, stop at the first failure, and are not rolled back, so re-read affected files before retrying when needed.",
		},
		Description: "Create, update, delete, or move UTF-8 text files with one patch; " +
			"prefer it over multiple edit calls when a change spans several files or separated regions.",
		Parameters: sandbox.parameters(tools.ParameterSchemaSpec{
			tools.Prop("input", tools.ValueSchemaSpec{
				Type: "string", Required: true,
				Description: "Patch text: start with *** Begin Patch and end with *** End Patch. " +
					"Use *** Add File: path with + lines; *** Update File: path, optionally followed by *** Move to: path, " +
					"with @@ or @@ context and space-prefixed context, + added, or - removed lines; " +
					"*** End of File anchors the last hunk to the file end. Use *** Delete File: path to delete. " +
					"Paths are relative to the Session working directory.",
			}),
		}),
		Output: tools.DefineToolOutput[ApplyPatchArgs, PatchToolValue]{
			Schema: patchOutputSchema,
			Render: func(_ ApplyPatchArgs, value PatchToolValue) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(RenderPatch(value))}
			},
			PresentationMeta: func(_ ApplyPatchArgs, value PatchToolValue) any { return PatchPresentationMetaOf(value) },
		},
		Execute: func(args ApplyPatchArgs, exec *tools.ToolExecution) (PatchToolValue, error) {
			policy, err := sandbox.ResolvePolicy("apply_patch", args.FsEscalationArgs, exec)
			if err != nil {
				return PatchToolValue{}, err
			}
			fs, err := p.fs()
			if err != nil {
				return PatchToolValue{}, err
			}
			report, err := sandbox.executePatch(patchEnv{ctx: p.ctx, fs: fs, sandbox: sandbox, exec: exec}, PatchExecutionRequest{Patch: args.Input, SandboxPolicy: policy})
			if err != nil {
				return PatchToolValue{}, err
			}
			return patchToolValue(report)
		},
		PresentCall: func(args ApplyPatchArgs) tools.ToolCallView { return PresentPatchCall(args.Input) },
		PresentResult: func(_ ApplyPatchArgs, result tools.ToolResult) tools.ToolResultView {
			return PresentPatchResult(result)
		},
	})
	if err != nil {
		return err
	}
	return p.register(definition)
}
