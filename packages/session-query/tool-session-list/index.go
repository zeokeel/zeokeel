// Port of DSH packages/session-query/tool-session-list/src/index.ts.
//
// Opt-in read-only Workspace and Session metadata tools for the mounted runtime.

package toolsessionlist

import (
	"fmt"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/workspace/workspace"
)

// Name is the Cordis plugin identity.
const Name = "tool-session-list"

// Inject is the services needed for header-only listing and live metadata.
var Inject = []string{tools.ServiceName, session.ServiceName, sessionquery.ServiceName, workspace.ServiceName, sessionprojection.ServiceName}

func pagination() tools.ParameterSchemaSpec {
	return tools.ParameterSchemaSpec{
		tools.Prop("limit", tools.ValueSchemaSpec{Type: "integer", Description: fmt.Sprintf("Maximum entries to return, from 1 to %d. Defaults to %d.", MAX_PAGE_LIMIT, DEFAULT_PAGE_LIMIT)}),
		tools.Prop("offset", tools.ValueSchemaSpec{Type: "integer", Description: "Number of matching entries to skip. Defaults to 0."}),
	}
}

func isoProp(name, description string) tools.ParameterProperty {
	return tools.Prop(name, tools.ValueSchemaSpec{Type: "string", Required: true, Description: description})
}

func renderJSON[A, V any](_ A, value V) []llm.ContentBlock {
	return []llm.ContentBlock{llm.TextBlock(stringify(value))}
}

// ListWorkspaceTool defines `list_workspace` over ctx.
func ListWorkspaceTool(ctx cordis.Context) (*tools.ToolDefinition, error) {
	return tools.DefineTool(tools.DefineToolOptions[PageInput, []WorkspaceListItem]{
		Name:        "list_workspace",
		Description: "List workspaces in registry order, including empty workspaces. Returns IDs, titles, paths, and creation and update times.",
		Parameters:  pagination(),
		Output: tools.DefineToolOutput[PageInput, []WorkspaceListItem]{
			Schema: tools.ValueSchemaSpec{
				Type: "array",
				Items: &tools.ValueSchemaSpec{
					Type:                 "object",
					AdditionalProperties: tools.Bool(false),
					Properties: tools.ParameterSchemaSpec{
						tools.Prop("workspace_id", tools.ValueSchemaSpec{Type: "string", Required: true}),
						tools.Prop("title", tools.ValueSchemaSpec{Type: "string", Required: true}),
						tools.Prop("path", tools.ValueSchemaSpec{Type: "string", Required: true}),
						isoProp("created_at", "ISO 8601 creation time."),
						isoProp("updated_at", "ISO 8601 update time."),
					},
				},
			},
			Render: renderJSON[PageInput, []WorkspaceListItem],
		},
		IsConcurrencySafe: func(PageInput) bool { return true },
		Execute: func(args PageInput, exec *tools.ToolExecution) ([]WorkspaceListItem, error) {
			return ListWorkspaces(ctx, args, exec.Signal)
		},
		PresentCall: func(args PageInput) tools.ToolCallView {
			return tools.GenericCallView{Title: "List workspaces", Kind: tools.KindRead, RawInput: args}
		},
	})
}

// ListSessionTool defines `list_session` over ctx.
func ListSessionTool(ctx cordis.Context) (*tools.ToolDefinition, error) {
	parameters := append(tools.ParameterSchemaSpec{
		tools.Prop("workspace_id", tools.ValueSchemaSpec{Type: "string", Description: "Workspace ID from list_workspace. Lists only its member sessions. Omit to list sessions in every workspace and outside all workspaces."}),
		tools.Prop("archived", tools.ValueSchemaSpec{Type: "boolean", Description: "Return only archived sessions when true, otherwise only unarchived sessions. Defaults to false."}),
	}, pagination()...)
	return tools.DefineTool(tools.DefineToolOptions[SessionListInput, []SessionListItem]{
		Name:        "list_session",
		Description: "List non-subagent sessions by latest human prompt time, newest first, then by ID. Returns IDs, available titles, and ISO creation and update times. Missing activity metadata uses creation time; unavailable titles are null.",
		Parameters:  parameters,
		Output: tools.DefineToolOutput[SessionListInput, []SessionListItem]{
			Schema: tools.ValueSchemaSpec{
				Type: "array",
				Items: &tools.ValueSchemaSpec{
					Type:                 "object",
					AdditionalProperties: tools.Bool(false),
					Properties: tools.ParameterSchemaSpec{
						tools.Prop("session_id", tools.ValueSchemaSpec{Type: "string", Required: true}),
						tools.Prop("title", tools.ValueSchemaSpec{OneOf: []tools.ValueSchemaSpec{{Type: "string"}, {Type: "null"}}, Required: true}),
						isoProp("created_at", "ISO 8601 creation time."),
						isoProp("updated_at", "ISO 8601 latest human prompt time, or creation time when unavailable."),
					},
				},
			},
			Render: renderJSON[SessionListInput, []SessionListItem],
		},
		IsConcurrencySafe: func(SessionListInput) bool { return true },
		Execute: func(args SessionListInput, exec *tools.ToolExecution) ([]SessionListItem, error) {
			return ListSessions(ctx, args, exec.Signal)
		},
		PresentCall: func(args SessionListInput) tools.ToolCallView {
			return tools.GenericCallView{Title: "List sessions", Kind: tools.KindRead, RawInput: args}
		},
	})
}

// Apply grants tools access to all Workspace and Session metadata in this
// runtime; ctx is the scoped context granting these tools to its callers.
func Apply(ctx cordis.Context) error {
	service, ok := cordis.Get(ctx, tools.Key)
	if !ok {
		return fmt.Errorf("tool-session-list: tools service is unavailable")
	}
	for _, define := range []func(cordis.Context) (*tools.ToolDefinition, error){ListWorkspaceTool, ListSessionTool} {
		definition, err := define(ctx)
		if err != nil {
			return err
		}
		if _, err := service.Register(ctx, definition); err != nil {
			return err
		}
	}
	return nil
}

// Plugin is the Loader row `@deepseek-ai/dsh-tool-session-list`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements cordis.PluginInjector.
func (*Plugin) Inject() []string { return Inject }

// Activate implements cordis.Plugin.
func (*Plugin) Activate(ctx cordis.Context, _ cordis.Value) error { return Apply(ctx) }
