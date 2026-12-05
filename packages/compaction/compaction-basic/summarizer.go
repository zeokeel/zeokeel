// Port of DSH packages/compaction/compaction-basic/src/summarizer.ts.
//
// Default one-shot summarization and durable checkpoint framing.

package compactionbasic

import (
	"context"
	"errors"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// Summary tags wrapping the structured summary inside the checkpoint node.
const (
	summaryOpenTag  = "<compacted-summary>"
	summaryCloseTag = "</compacted-summary>"
)

// CompactionInstruction is the summarization directive, delivered as the FINAL
// user message after the replayed conversation rather than as a distinct
// summarizer system prompt.
var CompactionInstruction = strings.Join([]string{
	"You are now acting as a compaction engine for this AI coding assistant. Condense the conversation ABOVE into a structured checkpoint that lets another model resume the work with no loss of essential context.",
	"",
	"Output EXACTLY the Markdown structure below: keep every section, in order. Use terse bullets, not prose paragraphs. Write \"(none)\" for an empty section — never drop a section.",
	"",
	"## Primary Request and Intent",
	"- [the user's original and evolving goals; quote verbatim where the exact wording matters]",
	"",
	"## Key Technical Concepts",
	"- [technologies, frameworks, patterns, and conventions in play]",
	"",
	"## Files and Code",
	"- [exact path: why it matters, key changes or snippets]",
	"",
	"## Errors and Fixes",
	"- [error: how it was resolved, plus any related user feedback]",
	"",
	"## Pending Jobs",
	"- [explicitly requested work not yet completed]",
	"",
	"## Current Work",
	"- [precisely what was in progress at this checkpoint]",
	"",
	"## Next Step",
	"- [the single next action, directly in line with the most recent request, or \"(none)\"]",
	"",
	"## Critical Context",
	"- [decisions and their rationale, constraints, user preferences, open questions, data needed to continue]",
	"",
	"Rules:",
	"- Write concise English engineering prose. Preserve exact file paths, commands, error strings, identifiers, numeric values, function signatures, and syntax fragments.",
	"- Capture user feedback and explicit instructions faithfully, especially corrections.",
	"- Do NOT mention this summarization request or that the context was compacted.",
	"- Output only the checkpoint text: do not call any tool or take any other action.",
	"- If the conversation already contains a " + summaryOpenTag + " block, it is a PRIOR checkpoint. Do not copy it forward verbatim: preserve still-true facts, drop stale ones, and merge newer information into a single consolidated summary under the same structure.",
}, "\n")

// CheckpointPreamble is the framing that makes the replacement user message
// established context.
const CheckpointPreamble = "This is an automatically generated checkpoint condensing an earlier span of the conversation to free up context. Treat the captured context as established background and build on it without restating it. Continue the task directly from the messages that follow, without acknowledging this checkpoint."

// SummarizationInput is the replayed conversation surface the summarizer
// condenses.
type SummarizationInput struct {
	// Tools are the conversation's tool schemas (nil = the request carried none).
	Tools []llm.ToolSchema
	// Messages are the derived system head, when present, followed by the
	// shadowed region in surface order.
	Messages []llm.Message
}

// SummaryResult is the safe summary content plus the exact auxiliary call
// envelope recorded with it.
type SummaryResult struct {
	Summary   []llm.ContentBlock
	Provider  string
	Model     string
	MaxTokens *int
	Usage     *llm.TokenUsage
	// RawOutput is the complete provider output before the text-only summary
	// projection.
	RawOutput []llm.ContentBlock
	// LlmStreamCall identifies exactly one call through this context's LLM
	// stream seam.
	LlmStreamCall bool
}

// SummaryConfig is the summarized route and cap.
type SummaryConfig struct {
	SummarizationProvider string
	SummarizationModel    string
	MaxTokens             int
}

// SummarizeWithLlm runs the default cache-reusing summarization call: replay
// the conversation prefix, then append the compaction instruction as the final
// user message.
func SummarizeWithLlm(
	ctx cordis.Context,
	config SummaryConfig,
	input SummarizationInput,
	agentSession *session.Session,
	agentOptions *LlmCallTarget,
	conversation *SummaryRoute,
	signal context.Context,
) (SummaryResult, error) {
	var target *SummaryRoute
	if len(config.SummarizationProvider) > 0 {
		target = &SummaryRoute{Provider: config.SummarizationProvider, Model: config.SummarizationModel}
	} else if conversation != nil {
		target = conversation
	} else if agentOptions != nil && agentOptions.Provider != "" && agentOptions.Model != "" {
		target = agentOptions
	}
	if target == nil {
		return SummaryResult{}, errors.New(
			"no provider/model available for summarization: set both BasicCompactionConfig summarization fields, route one request, or set both AgentOptions fields")
	}
	runtime, ok := ctx.Get(llm.Key)
	if !ok || runtime == nil {
		return SummaryResult{}, errors.New("compaction-basic: the llm service is not available")
	}
	assembler := llm.NewBlockAssembler()
	messages := append([]llm.Message{}, input.Messages...)
	messages = append(messages, llm.Message{Role: llm.RoleUser, Content: []llm.ContentBlock{llm.TextBlock(CompactionInstruction)}})
	maxTokens := config.MaxTokens
	options := &llm.GenerateOptions{
		Provider:  target.Provider,
		Model:     target.Model,
		Messages:  messages,
		MaxTokens: &maxTokens,
		SessionID: string(agentSession.ID()),
		Purpose:   LlmRequestPurposeCompaction,
		Signal:    signal,
	}
	if input.Tools != nil {
		options.Tools = append([]llm.ToolSchema{}, input.Tools...)
	}
	history, err := agentSession.ToolHistory()
	if err != nil {
		return SummaryResult{}, err
	}
	options.ToolHistory = &history
	for chunk, streamErr := range runtime.Stream(options) {
		if streamErr != nil {
			return SummaryResult{}, streamErr
		}
		if err := assembler.Push(chunk); err != nil {
			return SummaryResult{}, err
		}
	}
	if finishErr := finishError(assembler.Finish()); finishErr != nil {
		return SummaryResult{}, finishErr
	}
	rawOutput, err := assembler.Blocks()
	if err != nil {
		return SummaryResult{}, err
	}
	summary, err := summaryText(rawOutput)
	if err != nil {
		return SummaryResult{}, err
	}
	empty := true
	for _, block := range summary {
		if len(trimJSWhitespace(block.Text)) > 0 {
			empty = false
			break
		}
	}
	if empty {
		return SummaryResult{}, errors.New("summarization produced no text summary content")
	}
	result := SummaryResult{
		Summary:       summary,
		RawOutput:     rawOutput,
		LlmStreamCall: true,
		Provider:      options.Provider,
		Model:         options.Model,
		MaxTokens:     &maxTokens,
		Usage:         assembler.Usage(),
	}
	return result, nil
}

// FrameSummary wraps raw summary blocks in the durable checkpoint framing.
func FrameSummary(summary []llm.ContentBlock) []llm.ContentBlock {
	out := make([]llm.ContentBlock, 0, len(summary)+2)
	out = append(out, llm.TextBlock(CheckpointPreamble+"\n\n"+summaryOpenTag))
	out = append(out, summary...)
	out = append(out, llm.TextBlock(summaryCloseTag))
	return out
}

// MaxTokensError is the fail-closed `MAX_TOKENS` truncation failure.
type MaxTokensError struct{}

func (*MaxTokensError) Error() string {
	return "summarization truncated at the token cap (incomplete checkpoint)"
}

// Code is DSH `error.code`.
func (*MaxTokensError) Code() string { return "MAX_TOKENS" }

// finishError maps a terminal summarization finish to its fail-closed error.
func finishError(finish llm.FinishReason) error {
	switch finish.Kind {
	case llm.FinishError, llm.FinishAborted:
		if finish.Failure != nil {
			return llm.LlmErrorFromFailure(*finish.Failure, nil)
		}
		return errors.New("summarization failed")
	case llm.FinishMaxTokens:
		return &MaxTokensError{}
	default:
		return nil
	}
}

// summaryText rejects visual output and keeps only text.
func summaryText(blocks []llm.ContentBlock) ([]llm.ContentBlock, error) {
	if llm.ContentHasImage(blocks) {
		return nil, llm.NewLlmError("compaction summary cannot contain image output", "UNSUPPORTED_CONTENT", nil)
	}
	out := []llm.ContentBlock{}
	for _, block := range blocks {
		if block.Type == llm.BlockText {
			out = append(out, block)
		}
	}
	return out, nil
}

// trimJSWhitespace is `String.prototype.trim` for the ECMAScript whitespace set.
func trimJSWhitespace(text string) string {
	return strings.TrimFunc(text, func(r rune) bool {
		switch r {
		case '\t', '\n', '\v', '\f', '\r', ' ', 0x00A0, 0x1680, 0x2028, 0x2029, 0x202F, 0x205F, 0x3000, 0xFEFF:
			return true
		}
		return r >= 0x2000 && r <= 0x200A
	})
}
