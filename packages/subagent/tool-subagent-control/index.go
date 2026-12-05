// Port of DSH packages/subagent/tool-subagent-control/src/index.ts.
//
// Shared messaging, inbox waiting, interruption, and child discovery tools.
// They perform no lifecycle routing of their own — residency, cold resume, and
// interrupt authorization belong to the subagent service — and they live apart
// from the provider-bound `@deepseek-ai/dsh-tool-subagent` instances so
// multiple delegation tools share one control API.

package toolsubagentcontrol

import (
	"encoding/json"
	"fmt"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-tool-subagent-control"

// Name is the plugin name (DSH `export const name`).
const Name = "tool-subagent-control"

// Inject is DSH `export const inject = ['tools', 'subagents', 'agents',
// 'systemPrompt']`.
var Inject = []string{tools.ServiceName, subagent.ServiceName, agent.ServiceName, systemprompt.ServiceName}

// Config are the optional subagent control tools.
type Config struct {
	// Interrupt registers `interrupt_agent` (default true; false leaves the
	// service API available).
	Interrupt bool `json:"interrupt"`
}

// ConfigSchema is the loader schema for optional subagent control tools.
var ConfigSchema = schemastery.Object(
	schemastery.Field("interrupt", schemastery.Boolean().Default(true)),
)

// SendMessageValue is the `send_message` output.
type SendMessageValue struct {
	MessageID string `json:"messageId"`
}

// InterruptValue is the `interrupt_agent` output.
type InterruptValue struct {
	Accepted bool `json:"accepted"`
}

// Plugin is the Loader row `@deepseek-ai/dsh-tool-subagent-control`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements the DSH `static inject`.
func (*Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate registers the shared subagent control and discovery tools.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	// DSH `config.interrupt !== false`: the schema default (true) applies when
	// the field is omitted, so parse through the schema rather than decoding the
	// raw value.
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	runtime, ok := cordis.Get(ctx, subagent.Key)
	if !ok || runtime == nil {
		return fmt.Errorf("tool-subagent-control: the subagents service is unavailable")
	}
	service, ok := cordis.Get(ctx, tools.Key)
	if !ok || service == nil {
		return fmt.Errorf("tool-subagent-control: the tools service is unavailable")
	}
	if _, err := registerListAgents(ctx, runtime); err != nil {
		return err
	}
	if err := registerWaitAgent(ctx); err != nil {
		return err
	}
	if err := registerSendMessage(ctx, runtime, service); err != nil {
		return err
	}
	if err := registerIdentityContext(ctx, runtime); err != nil {
		return err
	}
	if !config.Interrupt {
		return nil
	}
	return registerInterruptAgent(ctx, runtime, service)
}

// registerSendMessage registers the `send_message` tool.
func registerSendMessage(ctx cordis.Context, runtime *subagent.Runtime, service *tools.ToolsService) error {
	definition, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, SendMessageValue]{
		Name: "send_message",
		Description: "Send a message to an agent. A working agent receives it at its next step; an idle agent starts a new turn with it. " +
			"Returns delivery confirmation.",
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("agent", tools.ValueSchemaSpec{
				Type: tools.SchemaString, Required: true,
				Description: "The name of another agent in your subagent tree, as shown by list_agents.",
			}),
			tools.Prop("message", tools.ValueSchemaSpec{
				Type: tools.SchemaString, Required: true,
				Description: "The message to deliver to the agent.",
			}),
		},
		Output: tools.DefineToolOutput[map[string]any, SendMessageValue]{
			Schema: tools.ValueSchemaSpec{
				Type:                 tools.SchemaObject,
				AdditionalProperties: tools.Bool(false),
				Properties: tools.ParameterSchemaSpec{
					tools.Prop("messageId", tools.ValueSchemaSpec{Type: tools.SchemaString, Required: true}),
				},
			},
			Render: func(args map[string]any, _ SendMessageValue) []llm.ContentBlock {
				name, _ := args["agent"].(string)
				return []llm.ContentBlock{llm.TextBlock("message delivered to agent " + name)}
			},
		},
		Execute: func(args map[string]any, exec *tools.ToolExecution) (SendMessageValue, error) {
			sender := exec.Agent
			if sender == nil {
				return SendMessageValue{}, tools.NewToolContextUnavailableError(
					"send_message requires a calling agent (exec.agent was undefined)", nil)
			}
			name, _ := args["agent"].(string)
			text, _ := args["message"].(string)
			targetID, err := runtime.ResolveName(sender, name, exec.Signal)
			if err != nil {
				return SendMessageValue{}, err
			}
			messageID, err := runtime.SendMessage(sender, targetID, []llm.ContentBlock{llm.TextBlock(text)},
				subagent.SendMessageOptions{Signal: exec.Signal})
			if err != nil {
				return SendMessageValue{}, err
			}
			return SendMessageValue{MessageID: string(messageID)}, nil
		},
	})
	if err != nil {
		return err
	}
	_, err = service.Register(ctx, definition)
	return err
}

// agentTeamsService is the optional team service this plugin consults: team
// mode coordinates results through shared tasks, so only plain delegation asks
// for a report.
type agentTeamsService interface {
	IsEnabled(agent.Agent) bool
}

// registerIdentityContext contributes the agent-identity prompt context.
func registerIdentityContext(ctx cordis.Context, runtime *subagent.Runtime) error {
	prompt, ok := cordis.Get(ctx, systemprompt.Key)
	if !ok || prompt == nil {
		return fmt.Errorf("tool-subagent-control: the system-prompt service is unavailable")
	}
	interpolate := false
	_, err := prompt.Context(ctx, systemprompt.PromptContext{
		Name:        "subagent:identity",
		Order:       prompt.GetContextOrder("SUBAGENT_DELEGATION"),
		Required:    true,
		Interpolate: &interpolate,
		TextFunc: func(actx *systemprompt.AssembleContext) string {
			a, ok := agent.AssemblyAgent(actx)
			if !ok {
				return ""
			}
			names, err := runtime.NamesOf(a)
			if err != nil {
				if subagentErr, isSubagent := subagent.SubagentErrorOf(err); isSubagent && subagentErr.Code == subagent.CodeUnauthorized {
					return "Your agent id is " + quote(string(a.ID())) + ". Your subagent tree root is unavailable. " +
						"Continue independent work; subagent discovery and messaging require an active root."
				}
				return ""
			}
			identity := ""
			if names.Parent == "" {
				identity = "You are the root agent. Your name is " + quote(names.Self) + "."
			} else {
				identity = "You are a subagent delegated by agent " + quote(names.Parent) + ".\n" +
					"Your name is " + quote(names.Self) + ".\n" +
					"The root agent of your collaboration tree is " + quote(subagent.ROOT_AGENT_NAME) + "."
			}
			guidance := []string{"To message other agents, use send_message({ agent: \"<agent-name>\", message: \"...\" })."}
			// Team mode coordinates results through shared tasks, so only plain
			// delegation asks for a report.
			if names.Parent != "" && !agentTeamsEnabled(ctx, a) {
				guidance = append(guidance, "When you finish, use send_message to send a self-contained result to the agent that delegated you. "+
					"Message any agent as soon as a finding changes what it should do next; sending a message does not end your turn.")
			}
			guidance = append(guidance, "Use list_agents({}) to find your collaborator agents and their names.")
			return identity + "\n\n" + joinGuidance(guidance)
		},
	})
	return err
}

// agentTeamsEnabled reads the optional `agentTeams` service.
func agentTeamsEnabled(ctx cordis.Context, a agent.Agent) bool {
	value, ok := ctx.GetNamed("agentTeams")
	if !ok || value == nil {
		return false
	}
	teams, ok := value.(agentTeamsService)
	if !ok {
		return false
	}
	return teams.IsEnabled(a)
}

// registerInterruptAgent registers the `interrupt_agent` tool.
func registerInterruptAgent(ctx cordis.Context, runtime *subagent.Runtime, service *tools.ToolsService) error {
	definition, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, InterruptValue]{
		Name: "interrupt_agent",
		Description: "Ask a subagent to stop its current work. This call returns without waiting for it to stop. " +
			"You can continue a local subagent's conversation later with send_message. " +
			"External executions stop permanently and cannot receive follow-ups. Subagents it started will keep running.",
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("agent", tools.ValueSchemaSpec{
				Type: tools.SchemaString, Required: true,
				Description: "The name of an agent created under you: your direct child or a deeper descendant.",
			}),
		},
		Output: tools.DefineToolOutput[map[string]any, InterruptValue]{
			Schema: tools.ValueSchemaSpec{
				Type:                 tools.SchemaObject,
				AdditionalProperties: tools.Bool(false),
				Properties: tools.ParameterSchemaSpec{
					tools.Prop("accepted", tools.ValueSchemaSpec{Type: tools.SchemaBoolean, Required: true}),
				},
			},
			Render: func(args map[string]any, _ InterruptValue) []llm.ContentBlock {
				name, _ := args["agent"].(string)
				return []llm.ContentBlock{llm.TextBlock("interrupt requested for agent " + name)}
			},
		},
		Execute: func(args map[string]any, exec *tools.ToolExecution) (InterruptValue, error) {
			caller := exec.Agent
			if caller == nil {
				// Ancestor authority requires an exact live calling agent.
				return InterruptValue{}, tools.NewToolContextUnavailableError(
					"interrupt_agent requires a calling agent (exec.agent was undefined)", nil)
			}
			name, _ := args["agent"].(string)
			targetID, err := runtime.ResolveName(caller, name, exec.Signal)
			if err != nil {
				return InterruptValue{}, err
			}
			// The service authorizes the exact live caller against the target's
			// recorded lineage; the tool adds no authority of its own.
			if err := runtime.Interrupt(targetID, subagent.AncestorInterruptAuthority(caller)); err != nil {
				return InterruptValue{}, err
			}
			return InterruptValue{Accepted: true}, nil
		},
	})
	if err != nil {
		return err
	}
	_, err = service.Register(ctx, definition)
	return err
}

// quote renders one string the way DSH's JSON.stringify does.
func quote(value string) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		return `"` + value + `"`
	}
	return string(encoded)
}

// joinGuidance joins guidance lines with a newline.
func joinGuidance(lines []string) string {
	out := ""
	for i, line := range lines {
		if i > 0 {
			out += "\n"
		}
		out += line
	}
	return out
}

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
