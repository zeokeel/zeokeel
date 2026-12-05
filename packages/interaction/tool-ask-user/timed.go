// Port of DSH packages/interaction/tool-ask-user/src/timed.ts.
//
// Opt-in timed `ask_user_question` tool definition.

package toolaskuser

import (
	"fmt"
	"math"
	"strconv"

	"github.com/zeokeel/zeokeel/packages/core/tools"
	userquestions "github.com/zeokeel/zeokeel/packages/interaction/user-questions"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

func validateTimeout(timeout float64) (float64, error) {
	if timeout != -1 && (timeout != math.Trunc(timeout) || math.IsInf(timeout, 0) || timeout < 1 || timeout > 2_147_483) {
		return 0, tools.NewToolArgsError([]string{"timeout must be -1 or a positive integer up to 2147483 seconds"})
	}
	return timeout, nil
}

func validateQuestionIDs(questions []toolQuestion) error {
	ids := map[string]bool{}
	for _, question := range questions {
		if ids[question.ID] {
			return tools.NewToolArgsError([]string{fmt.Sprintf("question id %s must be unique within this call", stringify(question.ID))})
		}
		ids[question.ID] = true
	}
	return nil
}

// SkippedAnswerGuidance is the model-facing meaning of a skipped answer item,
// shared by the blocking and timed descriptions.
const SkippedAnswerGuidance = "An answer item with empty selected and no custom means the user skipped that question: " +
	"continue without it, do not ask it again, and do not treat the skip as permission."

const timedDescription = "Ask brief, direct, self-contained questions about missing information, preferences, or decisions. " +
	"Use user-facing terms; assume no knowledge of background work or internal names. " +
	"Use distinct stable question IDs. " + SkippedAnswerGuidance + " " +
	"A pending result instead means no answer batch arrived before the timeout and the user can still answer."

// pendingNotice is the instruction the pending result carries in its
// `message` field: the recorded result text is read back as one JSON object.
const pendingNotice = "No answer batch arrived before the timeout. This is pending, not a skipped answer. " +
	"Continue useful independent work. The user can still answer; their reply will be a user message " +
	"identified as answer_to_pending_question with this callId and the original questions. " +
	"Do not treat this as permission."

type timedArgs struct {
	Questions []toolQuestion `json:"questions"`
	Timeout   *float64       `json:"timeout,omitempty"`
}

// timedValue is the pending result or the answer batch (DSH oneOf).
type timedValue struct {
	Pending bool           `json:"pending,omitempty"`
	CallID  llm.ToolCallID `json:"callId,omitempty"`
	Message string         `json:"message,omitempty"`
	Answers *[]answerItem  `json:"answers,omitempty"`
}

// timedTool is the opt-in timed tool definition (DSH registerTimedAskUser).
func timedTool(service *userquestions.UserQuestionService, timeout float64) (*tools.ToolDefinition, error) {
	defaultTimeout, err := validateTimeout(timeout)
	if err != nil {
		return nil, err
	}
	return tools.DefineTool(tools.DefineToolOptions[timedArgs, timedValue]{
		Name:        ToolName,
		Description: timedDescription,
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("questions", questionsSpec("Questions to ask the user.")),
			// The `userQuestions` projection reads this parameter's presence out of
			// the logged request header to tell a timed call from a legacy one.
			tools.Prop(userquestions.TIMED_WAIT_PARAMETER, tools.ValueSchemaSpec{
				Type: "integer",
				Description: "Wait seconds for the entire batch (default " + strconv.FormatFloat(defaultTimeout, 'f', -1, 64) +
					"); omit unless the user specifies a duration. Use -1 only when an answer is required before proceeding.",
			}),
		},
		Output: tools.DefineToolOutput[timedArgs, timedValue]{
			Schema: tools.ValueSchemaSpec{OneOf: []tools.ValueSchemaSpec{
				{
					Type: "object", AdditionalProperties: tools.Bool(false),
					Properties: tools.ParameterSchemaSpec{
						tools.Prop("pending", tools.ValueSchemaSpec{
							Type: "boolean", Enum: []any{true}, Required: true,
							Description: "True when the foreground wait expired before the user submitted an answer batch. The questions remain answerable; this is not a skipped answer.",
						}),
						tools.Prop("callId", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "Tool call whose unanswered questions remain pending."}),
						tools.Prop("message", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "How to continue while the questions stay answerable."}),
					},
				},
				{
					Type: "object", AdditionalProperties: tools.Bool(false),
					Properties: tools.ParameterSchemaSpec{
						tools.Prop("answers", tools.ValueSchemaSpec{
							Type: "array", Required: true,
							Description: "Submitted answer batch with one item per question. A skipped question has empty selected and no custom; unlike pending, the user has completed the batch.",
							Items: &tools.ValueSchemaSpec{
								Type: "object", AdditionalProperties: tools.Bool(false),
								Properties: tools.ParameterSchemaSpec{
									tools.Prop("id", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "Stable question id echoed from the request."}),
									tools.Prop("selected", tools.ValueSchemaSpec{
										Type: "array", Required: true, Items: &tools.ValueSchemaSpec{Type: "string"},
										Description: "Selected option labels. Empty with no custom means the user explicitly skipped this question.",
									}),
									tools.Prop("custom", tools.ValueSchemaSpec{Type: "string", Description: "Optional free-form answer; omitted for a skipped question."}),
								},
							},
						}),
					},
				},
			}},
			Render: func(_ timedArgs, value timedValue) []llm.ContentBlock { return textResult(value) },
		},
		Execute: func(args timedArgs, exec *tools.ToolExecution) (timedValue, error) {
			requested := defaultTimeout
			if args.Timeout != nil {
				requested = *args.Timeout
			}
			timeout, err := validateTimeout(requested)
			if err != nil {
				return timedValue{}, err
			}
			if err := validateQuestionIDs(args.Questions); err != nil {
				return timedValue{}, err
			}
			request := questionRequest(args.Questions, exec)
			if timeout != -1 {
				if exec.Agent == nil {
					return timedValue{}, tools.NewToolContextUnavailableError("timed questions require a live agent", nil)
				}
				result, err := service.AskTimed(request, exec.CallID, int64(timeout)*1000)
				if err != nil {
					return timedValue{}, err
				}
				if result.Pending {
					return timedValue{Pending: true, CallID: result.CallID, Message: pendingNotice}, nil
				}
				return answersValue(*result.Answer), nil
			}
			// `wait` without `timed`: this tool's indefinite form still keys the
			// Client card by call id, so the UI can reopen a closed panel from the
			// tool call. The legacy tool keeps its unkeyed request.
			request.Wait = &userquestions.RequestWait{CallID: exec.CallID}
			result, err := service.Ask(request)
			if err != nil {
				return timedValue{}, err
			}
			return answersValue(result), nil
		},
	})
}

func answersValue(answer userquestions.AskUserQuestionAnswer) timedValue {
	answers := toAnswerResult(answer).Answers
	return timedValue{Answers: &answers}
}
