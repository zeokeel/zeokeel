// Port of DSH packages/interaction/tool-ask-user/src/index.ts.
//
// Model-facing Consumer of the `ctx.userQuestions` capability seam. The tool
// pauses until a UI provider returns a human answer, then feeds that answer
// back into the agent loop as an ordinary tool result.

package toolaskuser

import (
	"bytes"
	"encoding/json"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/tools"
	userquestions "github.com/zeokeel/zeokeel/packages/interaction/user-questions"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	z "github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the DSH plugin `name` export.
const Name = "tool-ask-user"

// ToolName is the registered tool name.
const ToolName = "ask_user_question"

// Modes of the Cordis row.
const (
	ModeLegacy = "legacy"
	ModeTimed  = "timed"
)

// Config selects the tool schema and its default foreground wait.
type Config struct {
	// Mode is the tool definition selected by this Cordis row ("legacy" |
	// "timed"; "" = legacy).
	Mode string `json:"mode"`
	// Timeout is the foreground wait in seconds before automatic
	// continuation (-1 = indefinite; nil = 120).
	Timeout *float64 `json:"timeout"`
}

// ConfigSchema is the DSH `Config` schema.
var ConfigSchema = z.Object(
	z.Field("mode", z.Union("legacy", "timed").Default("legacy")),
	z.Field("timeout", z.Union(-1, z.Number().Step(1).Min(1).Max(2_147_483)).Default(120)),
)

var description = "Ask the user a concise question when you need confirmation, a choice, or missing information before proceeding. " +
	SkippedAnswerGuidance

// --- shared tool shapes ---

type toolOption struct {
	Label       string  `json:"label"`
	Description *string `json:"description,omitempty"`
}

type toolQuestion struct {
	ID          string        `json:"id"`
	Question    string        `json:"question"`
	Header      *string       `json:"header,omitempty"`
	Options     *[]toolOption `json:"options,omitempty"`
	MultiSelect *bool         `json:"multi_select,omitempty"`
}

type answerItem struct {
	ID       string   `json:"id"`
	Selected []string `json:"selected"`
	Custom   *string  `json:"custom,omitempty"`
}

type answerResult struct {
	Answers []answerItem `json:"answers"`
}

// questionsSpec is the shared `questions` parameter.
func questionsSpec(text string) tools.ValueSchemaSpec {
	return tools.ValueSchemaSpec{
		Type:        "array",
		Required:    true,
		Description: text,
		Items: &tools.ValueSchemaSpec{
			Type:                 "object",
			AdditionalProperties: tools.Bool(true),
			Properties: tools.ParameterSchemaSpec{
				tools.Prop("id", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "Stable id for this question; echoed in the answer."}),
				tools.Prop("question", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "The specific question to ask the user."}),
				tools.Prop("header", tools.ValueSchemaSpec{Type: "string", Description: `Optional short heading for the question, such as "Confirm" or "Choose Mode".`}),
				tools.Prop("options", tools.ValueSchemaSpec{
					Type:        "array",
					Description: `Optional choices to show the user. If you recommend one, put it first and append "(Recommended)" to that label.`,
					Items: &tools.ValueSchemaSpec{
						Type:                 "object",
						AdditionalProperties: tools.Bool(true),
						Properties: tools.ParameterSchemaSpec{
							tools.Prop("label", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "Short user-facing option label."}),
							tools.Prop("description", tools.ValueSchemaSpec{Type: "string", Description: "One sentence explaining the tradeoff or impact."}),
						},
					},
				}),
				tools.Prop("multi_select", tools.ValueSchemaSpec{Type: "boolean", Description: "Whether the user may select more than one option. Defaults to false."}),
			},
		},
	}
}

// questionRequest translates the model schema into the service request.
func questionRequest(questions []toolQuestion, exec *tools.ToolExecution) userquestions.AskUserQuestionRequest {
	items := make([]userquestions.AskUserQuestionItem, 0, len(questions))
	for _, question := range questions {
		item := userquestions.AskUserQuestionItem{ID: question.ID, Question: question.Question, Header: question.Header, MultiSelect: question.MultiSelect}
		if question.Options != nil {
			item.Options = make([]userquestions.AskUserQuestionOption, 0, len(*question.Options))
			for _, option := range *question.Options {
				item.Options = append(item.Options, userquestions.AskUserQuestionOption{Label: option.Label, Description: option.Description})
			}
		}
		items = append(items, item)
	}
	return userquestions.AskUserQuestionRequest{Questions: items, Agent: exec.Agent, Signal: exec.Signal}
}

// toAnswerResult copies service-owned answer arrays into the model-facing result.
func toAnswerResult(answer userquestions.AskUserQuestionAnswer) answerResult {
	out := answerResult{Answers: make([]answerItem, 0, len(answer.Answers))}
	for _, item := range answer.Answers {
		out.Answers = append(out.Answers, answerItem{ID: item.ID, Selected: append([]string{}, item.Selected...), Custom: item.Custom})
	}
	return out
}

// stringify is JavaScript JSON.stringify for these plain values (no HTML
// escaping).
func stringify(value any) string {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value)
	text := strings.TrimSuffix(buffer.String(), "\n")
	return strings.NewReplacer(` `, " ", ` `, " ").Replace(text)
}

func textResult(value any) []llm.ContentBlock {
	return []llm.ContentBlock{llm.TextBlock(stringify(value))}
}

type legacyArgs struct {
	Questions []toolQuestion `json:"questions"`
}

// legacyTool is the blocking legacy `ask_user_question` definition.
func legacyTool(service *userquestions.UserQuestionService) (*tools.ToolDefinition, error) {
	return tools.DefineTool(tools.DefineToolOptions[legacyArgs, answerResult]{
		Name:        ToolName,
		Description: description,
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("questions", questionsSpec("Questions to ask the user before continuing.")),
		},
		Output: tools.DefineToolOutput[legacyArgs, answerResult]{
			Schema: tools.ValueSchemaSpec{
				Type:                 "object",
				AdditionalProperties: tools.Bool(false),
				Properties: tools.ParameterSchemaSpec{
					tools.Prop("answers", tools.ValueSchemaSpec{
						Type:     "array",
						Required: true,
						Items: &tools.ValueSchemaSpec{
							Type:                 "object",
							AdditionalProperties: tools.Bool(false),
							Properties: tools.ParameterSchemaSpec{
								tools.Prop("id", tools.ValueSchemaSpec{Type: "string", Required: true}),
								tools.Prop("selected", tools.ValueSchemaSpec{Type: "array", Required: true, Items: &tools.ValueSchemaSpec{Type: "string"}}),
								tools.Prop("custom", tools.ValueSchemaSpec{Type: "string"}),
							},
						},
					}),
				},
			},
			Render: func(_ legacyArgs, value answerResult) []llm.ContentBlock { return textResult(value) },
		},
		Execute: func(args legacyArgs, exec *tools.ToolExecution) (answerResult, error) {
			result, err := service.Ask(questionRequest(args.Questions, exec))
			if err != nil {
				return answerResult{}, err
			}
			return toAnswerResult(result), nil
		},
	})
}

// Plugin is the `@deepseek-ai/dsh-tool-ask-user` Loader row.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject is DSH `inject = ['tools', 'userQuestions']`.
func (*Plugin) Inject() []string {
	return []string{tools.ServiceName, userquestions.ServiceName}
}

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin (DSH `apply`).
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := z.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	return Apply(ctx, config)
}

// Apply registers the tool selected by config (DSH `apply`).
func Apply(ctx cordis.Context, config Config) error {
	registry, _ := cordis.Get(ctx, tools.Key)
	service, _ := cordis.Get(ctx, userquestions.Key)
	var definition *tools.ToolDefinition
	var err error
	if config.Mode == ModeTimed {
		timeout := 120.0
		if config.Timeout != nil {
			timeout = *config.Timeout
		}
		definition, err = timedTool(service, timeout)
	} else {
		definition, err = legacyTool(service)
	}
	if err != nil {
		return err
	}
	_, err = registry.Register(ctx, definition)
	return err
}
