// Port of DSH packages/experimental/session-title-all-prompts-llm/src/index.ts.

package sessiontitleallpromptsllm

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessiontitle "github.com/zeokeel/zeokeel/packages/session/session-title"
	stl "github.com/zeokeel/zeokeel/packages/session/session-title-llm"
	z "github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the plugin name and the registered title-provider id.
const Name = "session-title-all-prompts-llm"

// ConfigSchema is the DSH `Config`: required execution controls plus this
// provider's title-length targets; no defaults.
var ConfigSchema = z.Object(append([]z.Prop{
	z.Field("targetWords", z.Number().Step(1).Min(1).Required()),
	z.Field("targetCjkCharacters", z.Number().Step(1).Min(1).Required()),
}, stl.SessionTitleLlmConfigFields()...)...)

// ResolvedConfig is the validated immutable provider policy.
type ResolvedConfig struct {
	stl.ResolvedSessionTitleLlmConfig
	TargetWords         int
	TargetCjkCharacters int
}

func assertTarget(name string, value any) (int, error) {
	number, ok := value.(float64)
	if integer, isInt := value.(int); isInt {
		number, ok = float64(integer), true
	}
	if !ok || number != math.Trunc(number) || number <= 0 || number > float64(math.MaxInt) {
		return 0, fmt.Errorf("session-title-all-prompts-llm: %s must be a positive integer", name)
	}
	return int(number), nil
}

// ResolveConfig validates the shared execution controls and this provider's
// title-length targets.
func ResolveConfig(config map[string]any) (ResolvedConfig, error) {
	execution := map[string]any{}
	for key, value := range config {
		if key != "targetWords" && key != "targetCjkCharacters" {
			execution[key] = value
		}
	}
	shared, err := stl.ResolveSessionTitleLlmConfig(execution)
	if err != nil {
		return ResolvedConfig{}, err
	}
	words, err := assertTarget("targetWords", config["targetWords"])
	if err != nil {
		return ResolvedConfig{}, err
	}
	cjk, err := assertTarget("targetCjkCharacters", config["targetCjkCharacters"])
	if err != nil {
		return ResolvedConfig{}, err
	}
	return ResolvedConfig{ResolvedSessionTitleLlmConfig: shared, TargetWords: words, TargetCjkCharacters: cjk}, nil
}

// selectReasoningEffort selects the route's least supported reasoning
// effort for a title call.
func selectReasoningEffort(model llm.LlmResolvedModelInfo) llm.ReasoningEffortID {
	if model.Reasoning == nil || len(model.Reasoning.Efforts) == 0 {
		return ""
	}
	return model.Reasoning.Efforts[0].ID
}

// SystemPrompt is the language-aware system instruction, with stability
// rules when a provider title is anchored.
func SystemPrompt(config ResolvedConfig, hasCurrentTitle bool) string {
	lines := []string{
		"Create a concise title for an AI coding-assistant session from the supplied human messages.",
		"Return only the title on one line, **in plain text of natural language**, with no quotes, prefix, explanation, Markdown, XML, or terminal control codes. No code is allowed.",
		"Use the language of the messages.",
		fmt.Sprintf("Aim for about %d words in non-CJK languages or %d CJK characters.", config.TargetWords, config.TargetCjkCharacters),
		"If the messages give little to name, still return a short best-effort title, such as Greeting, instead of explaining.",
	}
	if hasCurrentTitle {
		lines = append(lines,
			"An existing title is supplied as currentTitle. If it still accurately describes the main topic or task, return it exactly unchanged.",
			"Follow-up questions, additional details within the same topic, acknowledgements such as \"thanks\", and requests to continue do not by themselves justify a title change.",
			"Do not reword, polish, shorten, or replace synonyms in an adequate title. Keeping its exact wording takes priority over the target length.",
			"Change the title only when the messages materially change or expand the main topic or task so that the existing title is no longer accurate.",
		)
	}
	return strings.Join(lines, "\n")
}

// jsJSON is JSON.stringify (no HTML escaping).
func jsJSON(value any) string {
	var out strings.Builder
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value)
	return strings.ReplaceAll(strings.ReplaceAll(strings.TrimSuffix(out.String(), "\n"), ` `, " "), ` `, " ")
}

// revisionInput is `{currentTitle, messages}` in DSH member order.
type revisionInput struct {
	CurrentTitle string                                 `json:"currentTitle"`
	Messages     []sessiontitle.SessionTitleUserMessage `json:"messages"`
}

// FrameMessages frames messages as JSON so user text cannot break structural
// delimiters; currentTitle (nil = absent) switches to the update framing.
func FrameMessages(messages []sessiontitle.SessionTitleUserMessage, currentTitle *string) string {
	if currentTitle != nil {
		return "Update the session title from this JSON object:\n" + jsJSON(revisionInput{CurrentTitle: *currentTitle, Messages: messages})
	}
	return "Generate the session title from this JSON array of human messages:\n" + jsJSON(messages)
}

func isJSWhitespace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xA0, 0x1680, 0x2028, 0x2029, 0x202F, 0x205F, 0x3000, 0xFEFF:
		return true
	}
	return r >= 0x2000 && r <= 0x200A
}

func isLineTerminator(r rune) bool { return r == '\n' || r == '\r' || r == 0x2028 || r == 0x2029 }

// emphasisInner is DSH's EMPHASIS_WRAPPER
// (/^(?<marker>\*{1,3})(?<inner>\S(?:.*\S)?)\k<marker>$/u), matched with the
// same greedy-then-backtrack order RE2 cannot express.
func emphasisInner(line string) (marker, inner string, ok bool) {
	for size := 3; size >= 1; size-- {
		m := strings.Repeat("*", size)
		if len(line) < 2*size+1 || !strings.HasPrefix(line, m) || !strings.HasSuffix(line, m) {
			continue
		}
		candidate := []rune(line[size : len(line)-size])
		if len(candidate) == 0 || isJSWhitespace(candidate[0]) || isJSWhitespace(candidate[len(candidate)-1]) {
			continue
		}
		valid := true
		for _, r := range candidate[1:max(1, len(candidate)-1)] {
			if isLineTerminator(r) {
				valid = false
				break
			}
		}
		if valid {
			return m, string(candidate), true
		}
	}
	return "", "", false
}

// TitleFromOutput takes the title from model output: the first non-empty
// line, without asterisk emphasis that wraps that whole line.
func TitleFromOutput(text string) string {
	line := ""
	for _, item := range strings.Split(text, "\n") {
		item = strings.TrimSuffix(item, "\r")
		if trimmed := strings.TrimFunc(item, isJSWhitespace); trimmed != "" {
			line = trimmed
			break
		}
	}
	marker, inner, ok := emphasisInner(line)
	if !ok || strings.Contains(inner, marker) {
		return line
	}
	return inner
}

// titleFromResponse rejects terminal tool-call or max-token outcomes and
// derives one non-empty title from the text blocks.
func titleFromResponse(response *stl.SessionTitleLlmResponse) (string, error) {
	switch response.Finish.Kind {
	case llm.FinishStop:
	case llm.FinishToolCalls:
		return "", errors.New("session-title-llm: title output must contain text only")
	case llm.FinishMaxTokens:
		return "", errors.New("session-title-llm: title output reached maxOutputTokens")
	default:
		return "", fmt.Errorf("unexpected SessionTitleLlmFinish: %s", response.Finish.Kind)
	}
	for _, block := range response.Blocks {
		if block.Type == llm.BlockToolCall {
			return "", errors.New("session-title-llm: title output must contain text only")
		}
	}
	text := llm.ExtractTextContent(response.Blocks, llm.ExtractTextOptions{Separator: " "})
	title, err := sessiontitle.NormalizeSessionTitle(TitleFromOutput(text), session.MaxSafeInteger)
	if err != nil {
		return "", err
	}
	if title == "" {
		return "", errors.New("session-title-llm: title model produced no text")
	}
	return title, nil
}

// NewProvider builds the all-prompts provider bound to ctx's `llm` service.
func NewProvider(ctx cordis.Context, resolved ResolvedConfig) sessiontitle.SessionTitleProvider {
	titleProvider := sessiontitle.SessionTitleProviderId(Name)
	return sessiontitle.SessionTitleProvider{
		ID:        titleProvider,
		Automatic: sessiontitle.AutomaticAllPrompts,
		Generate: func(request sessiontitle.SessionTitleProviderRequest) (*sessiontitle.SessionTitleProviderResult, error) {
			messageSeqs := []session.SessionSeq{}
			for _, message := range request.Messages {
				messageSeqs = append(messageSeqs, message.Seq)
			}
			var anchor *string
			if current := request.CurrentTitle; current != nil && current.Source.Kind == sessiontitle.SourceProvider {
				title := current.Title
				anchor = &title
			}
			response, err := stl.ExecuteSessionTitleLlm(ctx, resolved.ResolvedSessionTitleLlmConfig, request, titleProvider, stl.SessionTitleLlmPreparedRequest{
				System:                SystemPrompt(resolved, anchor != nil),
				Input:                 FrameMessages(request.Messages, anchor),
				MessageSeqs:           messageSeqs,
				SelectReasoningEffort: selectReasoningEffort,
			})
			if err != nil {
				return nil, err
			}
			title, err := titleFromResponse(response)
			if err != nil {
				return nil, err
			}
			model := response.Model
			return &sessiontitle.SessionTitleProviderResult{Title: title, MessageSeqs: messageSeqs, Model: &model}, nil
		},
	}
}

// Plugin is the Loader row `@deepseek-ai/dsh-session-title-all-prompts-llm`
// (inject sessionTitle, llm, sessions).
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return Name }

// Inject implements the DSH `inject`.
func (Plugin) Inject() []string {
	return []string{sessiontitle.ServiceName, llm.ServiceName, session.ServiceName}
}

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate registers the all-prompts model provider (DSH apply).
func (Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config map[string]any
	if err := z.Decode(value, &config); err != nil {
		return err
	}
	resolved, err := ResolveConfig(config)
	if err != nil {
		return err
	}
	titles, ok := cordis.Get(ctx, sessiontitle.Key)
	if !ok || titles == nil {
		return errors.New("session-title-all-prompts-llm: sessionTitle service is unavailable")
	}
	_, err = titles.Register(ctx, NewProvider(ctx, resolved))
	return err
}
