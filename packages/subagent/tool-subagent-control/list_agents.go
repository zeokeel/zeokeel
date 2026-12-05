// Port of DSH packages/subagent/tool-subagent-control/src/list-agents.ts.
//
// Discover the caller's entire subagent tree; the control plugin owns
// registration.

package toolsubagentcontrol

import (
	"fmt"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
)

// ListAgentsEntry is one model-facing tree member; unreadable branches report
// their failure as status.
type ListAgentsEntry struct {
	Name        string `json:"name"`
	Status      string `json:"status"`
	Description string `json:"description,omitempty"`
}

// ListAgentsValue is the `list_agents` output.
type ListAgentsValue struct {
	Running int               `json:"running"`
	Limit   int               `json:"limit"`
	Agents  []ListAgentsEntry `json:"agents"`
}

// statusOf reports turn activity without exposing whether the child is loaded.
func statusOf(agents *agent.AgentRegistry, id session.SessionID) string {
	if agents == nil {
		return "inactive"
	}
	if live, ok := agents.Get(id); ok && live != nil && live.Status() == agent.StatusRunning {
		return "running"
	}
	return "inactive"
}

// project projects one service row into the model-facing entry, or nil for a
// one-shot or external child.
func project(agents *agent.AgentRegistry, entry subagent.ListEntry) *ListAgentsEntry {
	name := string(entry.ID)
	if entry.Path != nil {
		name = *entry.Path
	}
	if entry.Kind == subagent.ListKindDiagnostic {
		return &ListAgentsEntry{Name: name, Status: entry.Reason}
	}
	// One-shot children cannot be continued by send_message, so the model never
	// selects them; discovery still traversed them for descendants.
	if entry.Mode != subagent.CatalogContinuable {
		return nil
	}
	return &ListAgentsEntry{Name: name, Status: statusOf(agents, entry.ID), Description: entry.Label}
}

// describeListAgents renders the model-facing text of one listing.
func describeListAgents(value ListAgentsValue) string {
	text := fmt.Sprintf("Subagent capacity: running=%d, limit=%d", value.Running, value.Limit)
	for _, entry := range value.Agents {
		text += "\n" + entry.Name + " [" + entry.Status + "]"
		if entry.Description != "" {
			text += " — " + entry.Description
		}
	}
	return text
}

// registerListAgents registers the `list_agents` tool.
func registerListAgents(ctx cordis.Context, runtime *subagent.Runtime) (*tools.ToolDefinition, error) {
	definition, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, ListAgentsValue]{
		Name: "list_agents",
		Description: "List your entire subagent tree: the root agent and all reachable continuable descendants, including yourself. " +
			"Shared capacity reports running/limit; do not spawn more agents when capacity is limited. " +
			"Rows carry names, descriptions, and status. A descendant's name is its path from the root, such as reviewer/checker. " +
			"You can message any other agent in the subagent tree. " +
			"running means it is working; inactive means no turn is executing; it does not indicate task completion, success, or failure. " +
			"corrupt, unsupported, or unavailable means this row's own descendants could not be read; the row itself is " +
			"still a member you can message. " +
			"While you remain active, you will be notified when a direct child finishes; there is no need to keep checking its status. " +
			"Use send_message to continue the conversation.",
		Parameters: tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[map[string]any, ListAgentsValue]{
			Schema: tools.ValueSchemaSpec{
				Type:                 tools.SchemaObject,
				AdditionalProperties: tools.Bool(false),
				Properties: tools.ParameterSchemaSpec{
					tools.Prop("running", tools.ValueSchemaSpec{Type: tools.SchemaInteger, Required: true}),
					tools.Prop("limit", tools.ValueSchemaSpec{Type: tools.SchemaInteger, Required: true}),
					tools.Prop("agents", tools.ValueSchemaSpec{
						Type: tools.SchemaArray, Required: true,
						Items: &tools.ValueSchemaSpec{
							Type:                 tools.SchemaObject,
							AdditionalProperties: tools.Bool(false),
							Properties: tools.ParameterSchemaSpec{
								tools.Prop("name", tools.ValueSchemaSpec{Type: tools.SchemaString, Required: true}),
								tools.Prop("status", tools.ValueSchemaSpec{
									Type: tools.SchemaString, Required: true,
									Enum: []any{"running", "inactive", "corrupt", "unsupported", "unavailable"},
								}),
								tools.Prop("description", tools.ValueSchemaSpec{Type: tools.SchemaString}),
							},
						},
					}),
				},
			},
			Render: func(_ map[string]any, value ListAgentsValue) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(describeListAgents(value))}
			},
		},
		// Catalog observations are read-only and release their Session handles.
		IsConcurrencySafe: func(map[string]any) bool { return true },
		Execute: func(_ map[string]any, exec *tools.ToolExecution) (ListAgentsValue, error) {
			parent := exec.Agent
			if parent == nil {
				// Non-agent callers have no session whose children could be
				// listed.
				return ListAgentsValue{}, tools.NewToolContextUnavailableError(
					"list_agents requires a calling agent (exec.agent was undefined)", nil)
			}
			root, err := runtime.RootOf(parent)
			if err != nil {
				return ListAgentsValue{}, err
			}
			entries, err := runtime.ListDescendants(root.ID(), exec.Signal)
			if err != nil {
				return ListAgentsValue{}, err
			}
			capacity, err := runtime.CapacityOf(parent)
			if err != nil {
				return ListAgentsValue{}, err
			}
			agents, _ := cordis.Get(ctx, agent.Key)
			value := ListAgentsValue{
				Running: capacity.Running, Limit: capacity.Limit,
				Agents: []ListAgentsEntry{{Name: subagent.ROOT_AGENT_NAME, Status: statusOf(agents, root.ID()), Description: "root agent"}},
			}
			for _, entry := range entries {
				if projected := project(agents, entry); projected != nil {
					value.Agents = append(value.Agents, *projected)
				}
			}
			return value, nil
		},
	})
	if err != nil {
		return nil, err
	}
	service, ok := cordis.Get(ctx, tools.Key)
	if !ok || service == nil {
		return nil, fmt.Errorf("tool-subagent-control: the tools service is unavailable")
	}
	if _, err := service.Register(ctx, definition); err != nil {
		return nil, err
	}
	return definition, nil
}
