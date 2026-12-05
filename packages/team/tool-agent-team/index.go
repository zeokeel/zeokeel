// Port of DSH packages/team/tool-agent-team/src/index.ts.
//
// Task-board tools and guidance added for Agents whose subagent tree runs in
// Team mode.

package toolagentteam

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	"github.com/zeokeel/zeokeel/packages/team/agent-team"
	z "github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name (DSH `export const name`).
const Name = "tool-agent-team"

// Inject is DSH `export const inject = ['agentTeams', 'subagents', 'tools',
// 'systemPrompt', 'agents']`.
var Inject = []string{agentteam.ServiceName, subagent.ServiceName, tools.ServiceName,
	systemprompt.ServiceName, agent.ServiceName}

// Config is the (empty) Team tool plugin configuration.
type Config struct{}

// ConfigSchema is the Loader schema for the opt-in Team tool plugin.
var ConfigSchema = z.Object()

// POLICY_SECTION is the prompt section name every Team tool shares.
const POLICY_SECTION = "team:policy"

// TeamPolicy is the model-facing collaboration guidance shared by Lead and
// teammates.
const TeamPolicy = `Agent Teams is available in this session.

The Team Lead and all teammates share the same working directory and filesystem. Edits are immediately visible to every member. Split write work into disjoint scopes, record expected write scopes on shared tasks, and use task dependencies when work must be ordered. Write-scope overlap is advisory, not a lock.

Use the names returned by subagent, subagent_fork, or list_agents as owner when assigning or filtering shared tasks. The root can reassign tasks to itself or any continuable descendant; other agents claim ready tasks themselves. Shared-task workflow is list, get, claim with the current revision, perform the work, then complete. Task readiness never starts an owner. The root agent must wait for required teammates before giving the final answer.

Task changes do not end wait_agent calls, add inbox messages, or start idle agents. Use send_message when another agent needs to act on a task.`

// removedConfigKeys are the configuration keys removed when Team reused
// subagent creation and messaging.
var removedConfigKeys = []string{"interrupt", "freshProvider", "forkProvider"}

// TeamToolNames are the names of the Team tools added for Agents in Team
// mode.
var TeamToolNames = []string{"team_task_create", "team_task_list", "team_task_get", "team_task_update"}

// NamedTaskView is one task as the model sees it: the owner's Session id is
// replaced by its agent name.
type NamedTaskView struct {
	ID                 string   `json:"id"`
	Revision           int64    `json:"revision"`
	Subject            string   `json:"subject"`
	Description        string   `json:"description"`
	Status             string   `json:"status"`
	Owner              string   `json:"owner,omitempty"`
	BlockedBy          []string `json:"blockedBy"`
	WriteScopes        []string `json:"writeScopes"`
	Ready              bool     `json:"ready"`
	WriteScopeWarnings []string `json:"writeScopeWarnings"`
}

// taskViewSchema is the canonical `TeamTaskView` output schema.
var taskViewSchema = tools.ValueSchemaSpec{
	Type:                 "object",
	AdditionalProperties: tools.Closed,
	Properties: tools.ParameterSchemaSpec{
		tools.Prop("id", tools.ValueSchemaSpec{Type: "string", Required: true}),
		tools.Prop("revision", tools.ValueSchemaSpec{Type: "integer", Required: true}),
		tools.Prop("subject", tools.ValueSchemaSpec{Type: "string", Required: true}),
		tools.Prop("description", tools.ValueSchemaSpec{Type: "string", Required: true}),
		tools.Prop("status", tools.ValueSchemaSpec{Type: "string", Required: true,
			Enum: []any{"pending", "in_progress", "completed", "deleted"}}),
		tools.Prop("owner", tools.ValueSchemaSpec{Type: "string"}),
		tools.Prop("blockedBy", tools.ValueSchemaSpec{Type: "array", Required: true,
			Items: &tools.ValueSchemaSpec{Type: "string"}}),
		tools.Prop("writeScopes", tools.ValueSchemaSpec{Type: "array", Required: true,
			Items: &tools.ValueSchemaSpec{Type: "string"}}),
		tools.Prop("ready", tools.ValueSchemaSpec{Type: "boolean", Required: true}),
		tools.Prop("writeScopeWarnings", tools.ValueSchemaSpec{Type: "array", Required: true,
			Items: &tools.ValueSchemaSpec{Type: "string"}}),
	},
}

// taskListView is the `team_task_list` result value.
type taskListView struct {
	Tasks      []NamedTaskView `json:"tasks"`
	NextCursor *int64          `json:"nextCursor,omitempty"`
}

// taskListValueSchema is the canonical `team_task_list` output schema.
var taskListValueSchema = tools.ValueSchemaSpec{
	Type:                 "object",
	AdditionalProperties: tools.Closed,
	Properties: tools.ParameterSchemaSpec{
		tools.Prop("tasks", tools.ValueSchemaSpec{Type: "array", Required: true, Items: &taskViewSchema}),
		tools.Prop("nextCursor", tools.ValueSchemaSpec{Type: "integer"}),
	},
}

// jsonRender renders one canonical value as compact model-facing JSON.
func jsonRender(value any) []llm.ContentBlock {
	encoded, err := json.Marshal(value)
	if err != nil {
		return []llm.ContentBlock{llm.TextBlock("{}")}
	}
	return []llm.ContentBlock{llm.TextBlock(string(encoded))}
}

// plugin is the Team tool composition.
type plugin struct {
	ctx   cordis.Context
	team  *agentteam.TeamService
	subs  *subagent.Runtime
	tools *tools.ToolsService
	// registry holds the per-Agent tool sets.
	registry *tools.AgentToolRegistry
	// mu serializes tool-set synchronization.
	mu sync.Mutex
}

// Plugin is the Loader row `@deepseek-ai/dsh-tool-agent-team`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements DSH `export const inject`.
func (*Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate registers the Team tools and the policy prompt section.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	if raw, ok := value.(map[string]any); ok {
		for _, key := range removedConfigKeys {
			if _, present := raw[key]; present {
				return fmt.Errorf("tool-agent-team: %s is no longer supported; create teammates with a subagent tool", key)
			}
		}
	}
	var config Config
	if err := z.Decode(value, &config); err != nil {
		return err
	}
	team, ok := cordis.Get(ctx, agentteam.Key)
	if !ok || team == nil {
		return errors.New("tool-agent-team: the agentTeams service is unavailable")
	}
	subs, ok := cordis.Get(ctx, subagent.Key)
	if !ok || subs == nil {
		return errors.New("tool-agent-team: the subagents service is unavailable")
	}
	registry, ok := cordis.Get(ctx, tools.Key)
	if !ok || registry == nil {
		return errors.New("tool-agent-team: the tools service is unavailable")
	}
	prompt, ok := cordis.Get(ctx, systemprompt.Key)
	if !ok || prompt == nil {
		return errors.New("tool-agent-team: the systemPrompt service is unavailable")
	}
	agents, ok := cordis.Get(ctx, agent.Key)
	if !ok || agents == nil {
		return errors.New("tool-agent-team: the agents service is unavailable")
	}
	p := &plugin{ctx: ctx, team: team, subs: subs, tools: registry, registry: tools.NewAgentToolRegistry()}

	if _, err := agent.OnCreated(ctx, func(_ context.Context, payload agent.CreatedPayload) error {
		if payload.Agent != nil {
			p.sync(payload.Agent)
		}
		return nil
	}); err != nil {
		return err
	}
	if _, err := scope.On(ctx, subagent.EventStart, func(args []cordis.Value) cordis.EventResult {
		if len(args) == 0 {
			return cordis.Continue()
		}
		if info, ok := args[0].(subagent.RunInfo); ok {
			if child, found := agents.Get(info.ID); found && child != nil {
				p.sync(child)
			}
		}
		return cordis.Continue()
	}); err != nil {
		return err
	}
	// A root mode change reaches every descendant; a disposed root leaves its
	// children without Team mode.
	if _, err := session.OnEvent(ctx, func(_ *session.Session, event session.SessionEvent) {
		if event.Type == agentteam.EventMode {
			p.syncAll(agents)
		}
	}); err != nil {
		return err
	}
	if _, err := agent.OnDisposed(ctx, func(payload agent.DisposedPayload) error {
		if payload.Agent != nil {
			p.registry.Forget(payload.Agent)
		}
		p.syncAll(agents)
		return nil
	}); err != nil {
		return err
	}
	retirement := "The shared task board is no longer available. Its instructions no longer apply."
	if _, err := prompt.Section(ctx, systemprompt.PromptSection{
		Name:       POLICY_SECTION,
		Order:      prompt.GetSectionOrder("TEAM_POLICY"),
		Retirement: &retirement,
		TextFunc: func(assembly *systemprompt.AssembleContext) string {
			var caller agent.Agent
			if step := tools.AssemblyToolStep(assembly); step != nil {
				caller = step.Agent
			}
			if p.enabled(caller) {
				return TeamPolicy
			}
			return ""
		},
	}); err != nil {
		return err
	}
	for _, tool := range p.defineTools() {
		added, err := p.registry.Register(tool)
		if err != nil {
			return err
		}
		if _, err := ctx.Effect(func() cordis.Effect { return cordis.Effect{cordis.CleanupOf(added)} }); err != nil {
			added()
			return err
		}
	}
	// Including after registration lets a name conflict fail this plugin at
	// load.
	if _, err := registry.Include(ctx, p.registry); err != nil {
		return err
	}
	// Agents created before this plugin loaded receive no creation event.
	p.syncAll(agents)
	return nil
}

// enabled reports whether the caller's tree runs in Team mode.
func (p *plugin) enabled(caller agent.Agent) bool {
	if caller == nil {
		return false
	}
	value, err := p.team.IsEnabled(caller)
	if err != nil {
		var subagentError *subagent.SubagentError
		if errors.As(err, &subagentError) && subagentError.Code == subagent.CodeUnauthorized {
			// An independently resumed child has no active root to supply Team
			// mode.
			return false
		}
		return false
	}
	return value
}

// sync updates one Agent's visible Team tools.
func (p *plugin) sync(a agent.Agent) {
	p.mu.Lock()
	defer p.mu.Unlock()
	names := []string{}
	if p.enabled(a) {
		names = TeamToolNames
	}
	// A failure to set the tool set is a creation failure in DSH; here the set
	// is left unchanged and the Agent keeps its previous visibility.
	_ = p.registry.Set(a, names)
}

// syncAll updates every live Agent's visible Team tools.
func (p *plugin) syncAll(agents *agent.AgentRegistry) {
	for _, a := range agents.List() {
		p.sync(a)
	}
}

// callingAgent recovers the caller of a Team tool; only an Agent-less direct
// batch lacks one.
func callingAgent(a agent.Agent, toolName string) (agent.Agent, error) {
	if a == nil {
		return nil, tools.NewToolContextUnavailableError(toolName+" requires a calling Agent", nil)
	}
	return a, nil
}

// withOwnerName maps one task view onto the model-facing name.
func withOwnerName(task agentteam.TeamTaskView) NamedTaskView {
	owner := task.OwnerID
	if task.OwnerName != "" {
		owner = task.OwnerName
	}
	if task.OwnerID == "" {
		owner = ""
	}
	return NamedTaskView{
		ID: task.ID, Revision: task.Revision, Subject: task.Subject, Description: task.Description,
		Status: task.Status, Owner: owner,
		BlockedBy: append([]string{}, task.BlockedBy...), WriteScopes: append([]string{}, task.WriteScopes...),
		Ready: task.Ready, WriteScopeWarnings: append([]string{}, task.WriteScopeWarnings...),
	}
}

// createArgs is the `team_task_create` argument object.
type createArgs struct {
	Subject     string   `json:"subject"`
	Description string   `json:"description"`
	BlockedBy   []string `json:"blocked_by"`
	WriteScopes []string `json:"write_scopes"`
}

// listArgs is the `team_task_list` argument object.
type listArgs struct {
	Status  *string `json:"status"`
	Owner   *string `json:"owner"`
	Unowned *bool   `json:"unowned"`
	Ready   *bool   `json:"ready"`
	Cursor  *int64  `json:"cursor"`
	Limit   *int64  `json:"limit"`
}

// getArgs is the `team_task_get` argument object.
type getArgs struct {
	TaskID string `json:"task_id"`
}

// updateArgs is the `team_task_update` argument object.
type updateArgs struct {
	TaskID           string   `json:"task_id"`
	ExpectedRevision int64    `json:"expected_revision"`
	Action           string   `json:"action"`
	Subject          *string  `json:"subject"`
	Description      *string  `json:"description"`
	BlockedBy        []string `json:"blocked_by"`
	WriteScopes      []string `json:"write_scopes"`
	Owner            *string  `json:"owner"`
}

// defineTools builds the four Team tool definitions.
func (p *plugin) defineTools() []*tools.ToolDefinition {
	create, err := tools.DefineTool(tools.DefineToolOptions[createArgs, NamedTaskView]{
		Name:        "team_task_create",
		Description: "Create one unowned pending task on the shared Team task board.",
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("subject", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "Concise task title."}),
			tools.Prop("description", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "Complete task details and acceptance criteria."}),
			tools.Prop("blocked_by", tools.ValueSchemaSpec{Type: "array", Items: &tools.ValueSchemaSpec{Type: "string"},
				Description: "Task ids that must complete first."}),
			tools.Prop("write_scopes", tools.ValueSchemaSpec{Type: "array", Items: &tools.ValueSchemaSpec{Type: "string"},
				Description: "Advisory file or directory prefixes relative to the workspace root; no absolute paths or \"..\" segments. Omit or pass [] if no workspace files will be modified."}),
		},
		Output: tools.DefineToolOutput[createArgs, NamedTaskView]{
			Schema: taskViewSchema,
			Render: func(_ createArgs, value NamedTaskView) []llm.ContentBlock { return jsonRender(value) },
		},
		Execute: func(args createArgs, exec *tools.ToolExecution) (NamedTaskView, error) {
			caller, err := callingAgent(exec.Agent, "team_task_create")
			if err != nil {
				return NamedTaskView{}, err
			}
			request := agentteam.CreateTeamTaskRequest{Subject: args.Subject, Description: args.Description}
			if args.BlockedBy != nil {
				request.BlockedBy = brandTaskIDs(args.BlockedBy)
			}
			if args.WriteScopes != nil {
				request.WriteScopes = args.WriteScopes
			}
			task, err := p.team.CreateTask(caller, request, executionSignal(exec))
			if err != nil {
				return NamedTaskView{}, err
			}
			return withOwnerName(task), nil
		},
	})
	if err != nil {
		panic(err)
	}
	list, err := tools.DefineTool(tools.DefineToolOptions[listArgs, taskListView]{
		Name:        "team_task_list",
		Description: "List shared tasks, including readiness, owner, revision, blockers, and write-scope warnings.",
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("status", tools.ValueSchemaSpec{Type: "string", Enum: []any{"pending", "in_progress", "completed"},
				Description: "Optional exact status filter."}),
			tools.Prop("owner", tools.ValueSchemaSpec{Type: "string", Description: "Optional owner agent name filter; cannot be combined with unowned."}),
			tools.Prop("unowned", tools.ValueSchemaSpec{Type: "boolean", Description: "Filter tasks by whether they have no owner; cannot be combined with owner."}),
			tools.Prop("ready", tools.ValueSchemaSpec{Type: "boolean", Description: "Optional readiness filter."}),
			tools.Prop("cursor", tools.ValueSchemaSpec{Type: "integer", Description: "Zero-based result offset. Defaults to 0."}),
			tools.Prop("limit", tools.ValueSchemaSpec{Type: "integer", Description: "Number of rows, 1 through 100. Defaults to 50."}),
		},
		Output: tools.DefineToolOutput[listArgs, taskListView]{
			Schema: taskListValueSchema,
			Render: func(_ listArgs, value taskListView) []llm.ContentBlock { return jsonRender(value) },
		},
		// Board reads project the Team Lead journal without appending to it.
		IsConcurrencySafe: func(listArgs) bool { return true },
		Execute: func(args listArgs, exec *tools.ToolExecution) (taskListView, error) {
			cursor := int64(0)
			if args.Cursor != nil {
				cursor = *args.Cursor
			}
			limit := int64(50)
			if args.Limit != nil {
				limit = *args.Limit
			}
			if cursor < 0 || cursor > maxSafeInteger {
				return taskListView{}, tools.NewToolArgsError([]string{"cursor must be a non-negative safe integer"})
			}
			if limit < 1 || limit > 100 {
				return taskListView{}, tools.NewToolArgsError([]string{"limit must be an integer from 1 through 100"})
			}
			caller, err := callingAgent(exec.Agent, "team_task_list")
			if err != nil {
				return taskListView{}, err
			}
			if args.Owner != nil && args.Unowned != nil {
				return taskListView{}, tools.NewToolArgsError([]string{"owner and unowned filters cannot be combined"})
			}
			owner := session.SessionID("")
			if args.Owner != nil {
				owner, err = p.subs.ResolveName(caller, *args.Owner, executionSignal(exec))
				if err != nil {
					return taskListView{}, err
				}
			}
			rows, err := p.team.ListTasks(caller)
			if err != nil {
				return taskListView{}, err
			}
			filtered := []agentteam.TeamTaskView{}
			for _, task := range rows {
				if args.Status != nil && task.Status != *args.Status {
					continue
				}
				if args.Owner != nil && task.OwnerID != string(owner) {
					continue
				}
				if args.Unowned != nil && (task.OwnerID == "") != *args.Unowned {
					continue
				}
				if args.Ready != nil && task.Ready != *args.Ready {
					continue
				}
				filtered = append(filtered, task)
			}
			page := []NamedTaskView{}
			end := int(cursor) + int(limit)
			if end > len(filtered) {
				end = len(filtered)
			}
			for _, task := range filtered[int(cursor):end] {
				page = append(page, withOwnerName(task))
			}
			value := taskListView{Tasks: page}
			if int(cursor)+int(limit) < len(filtered) {
				next := cursor + limit
				value.NextCursor = &next
			}
			return value, nil
		},
	})
	if err != nil {
		panic(err)
	}
	get, err := tools.DefineTool(tools.DefineToolOptions[getArgs, NamedTaskView]{
		Name:        "team_task_get",
		Description: "Read the complete latest value of one shared task before changing or executing it.",
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("task_id", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "Shared task id."}),
		},
		Output: tools.DefineToolOutput[getArgs, NamedTaskView]{
			Schema: taskViewSchema,
			Render: func(_ getArgs, value NamedTaskView) []llm.ContentBlock { return jsonRender(value) },
		},
		// Board reads project the Team Lead journal without appending to it.
		IsConcurrencySafe: func(getArgs) bool { return true },
		Execute: func(args getArgs, exec *tools.ToolExecution) (NamedTaskView, error) {
			caller, err := callingAgent(exec.Agent, "team_task_get")
			if err != nil {
				return NamedTaskView{}, err
			}
			task, err := p.team.GetTask(caller, agentteam.NewTeamTaskID(args.TaskID))
			if err != nil {
				return NamedTaskView{}, err
			}
			return withOwnerName(task), nil
		},
	})
	if err != nil {
		panic(err)
	}
	update, err := tools.DefineTool(tools.DefineToolOptions[updateArgs, NamedTaskView]{
		Name:        "team_task_update",
		Description: "Compare-and-set a shared task action using the latest revision from team_task_get or team_task_list.",
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("task_id", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "Shared task id."}),
			tools.Prop("expected_revision", tools.ValueSchemaSpec{Type: "integer", Required: true, Description: "Current task revision used as the CAS precondition."}),
			tools.Prop("action", tools.ValueSchemaSpec{Type: "string", Required: true,
				Enum:        []any{"claim", "release", "edit", "set_dependencies", "complete", "reopen", "reassign", "delete"},
				Description: "Task transition to apply."}),
			tools.Prop("subject", tools.ValueSchemaSpec{Type: "string", Description: "Replacement title for edit."}),
			tools.Prop("description", tools.ValueSchemaSpec{Type: "string", Description: "Replacement details for edit."}),
			tools.Prop("blocked_by", tools.ValueSchemaSpec{Type: "array", Items: &tools.ValueSchemaSpec{Type: "string"},
				Description: "Complete blocker list for set_dependencies."}),
			tools.Prop("write_scopes", tools.ValueSchemaSpec{Type: "array", Items: &tools.ValueSchemaSpec{Type: "string"},
				Description: "Replacement workspace-relative write scopes for edit. Omit to keep current scopes; [] clears them."}),
			tools.Prop("owner", tools.ValueSchemaSpec{Type: "string", Description: "Agent name of the root or any continuable descendant for root-only reassign; omit to unassign."}),
		},
		Output: tools.DefineToolOutput[updateArgs, NamedTaskView]{
			Schema: taskViewSchema,
			Render: func(_ updateArgs, value NamedTaskView) []llm.ContentBlock { return jsonRender(value) },
		},
		Execute: func(args updateArgs, exec *tools.ToolExecution) (NamedTaskView, error) {
			caller, err := callingAgent(exec.Agent, "team_task_update")
			if err != nil {
				return NamedTaskView{}, err
			}
			request := agentteam.UpdateTeamTaskRequest{
				TaskID:           agentteam.NewTeamTaskID(args.TaskID),
				ExpectedRevision: args.ExpectedRevision,
				Action:           args.Action,
				Subject:          args.Subject,
				Description:      args.Description,
			}
			if args.BlockedBy != nil {
				request.BlockedBy = brandTaskIDs(args.BlockedBy)
			}
			if args.WriteScopes != nil {
				request.WriteScopes = args.WriteScopes
			}
			if args.Owner != nil {
				owner, err := p.subs.ResolveName(caller, *args.Owner, executionSignal(exec))
				if err != nil {
					return NamedTaskView{}, err
				}
				request.Owner = &owner
			}
			task, err := p.team.UpdateTask(caller, request, executionSignal(exec))
			if err != nil {
				return NamedTaskView{}, err
			}
			return withOwnerName(task), nil
		},
	})
	if err != nil {
		panic(err)
	}
	return []*tools.ToolDefinition{create, list, get, update}
}

// maxSafeInteger is JavaScript's Number.MAX_SAFE_INTEGER.
const maxSafeInteger = int64(1)<<53 - 1

// brandTaskIDs brands model-supplied task ids.
func brandTaskIDs(ids []string) []agentteam.TeamTaskID {
	branded := make([]agentteam.TeamTaskID, 0, len(ids))
	for _, id := range ids {
		branded = append(branded, agentteam.NewTeamTaskID(id))
	}
	return branded
}

// executionSignal reads one execution's cancellation context.
func executionSignal(exec *tools.ToolExecution) context.Context {
	if exec == nil || exec.Signal == nil {
		return context.Background()
	}
	return exec.Signal
}
