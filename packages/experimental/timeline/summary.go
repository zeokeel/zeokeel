// Port of DSH packages/experimental/timeline/src/summary.ts (auxiliary-call
// mechanism adapted from kermanx/dsh-progress-check, MIT).

package timeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// ReportPurpose is the LLM request purpose of independent report queries.
const ReportPurpose = "timeline-report"

// StoredRequest is a captured model request without its live cancellation
// signal, in the member order DSH records it.
type StoredRequest struct {
	Provider        string        `json:"provider"`
	Model           string        `json:"model"`
	Purpose         string        `json:"purpose,omitempty"`
	SessionID       string        `json:"sessionId,omitempty"`
	System          *string       `json:"system,omitempty"`
	Messages        []llm.Message `json:"messages"`
	ReasoningEffort string        `json:"reasoningEffort,omitempty"`
	Temperature     *float64      `json:"temperature,omitempty"`
	MaxTokens       *int          `json:"maxTokens,omitempty"`
	Stop            []string      `json:"stop,omitempty"`
}

// summarySettings is the per-operation settings snapshot.
type summarySettings struct {
	IntervalMs            float64
	RollupFactors         []float64
	Language              string
	UILanguage            string
	LevelPrompts          []string
	ReportMaxTokens       int
	ReportReasoningEffort *string
	SummaryPrompt         string
	MaxResponseBytes      int
}

type summaryInput struct {
	draft    IntervalReport
	request  StoredRequest
	children []IntervalReport
	previous *Summary
	settings summarySettings
	record   func(request StoredRequest) error
}

func signalErr(signal context.Context) error {
	if signal != nil && signal.Err() != nil {
		return context.Cause(signal)
	}
	return nil
}

// summarizeReport queries and validates one tool-free report, recording
// each request before dispatch.
func summarizeReport(runtime *llm.LlmRuntime, input summaryInput, signal context.Context) (Summary, error) {
	draft, snapshot, children, settings := input.draft, input.request, input.children, input.settings
	route := StoredRequest{Provider: snapshot.Provider, Model: snapshot.Model, Purpose: ReportPurpose, SessionID: snapshot.SessionID}
	language := outputLanguage(settings.Language, settings.UILanguage)
	extra := ""
	if draft.Level < len(settings.LevelPrompts) {
		extra = trimJS(settings.LevelPrompts[draft.Level])
	}
	style := reportStyle
	if language != "" {
		style = reportStyle + "\n\n" + languageInstruction(language)
	}
	var question strings.Builder
	question.WriteString(fmt.Sprintf("Write a Timeline report for %s to %s.\n", isoString(draft.Start), isoString(draft.End)))
	if len(children) == 0 {
		question.WriteString("Report changes supported by the available record for this period. Use earlier work as background.\n\n")
	} else {
		question.WriteString("Use the completed child reports as evidence for this period.\n\n")
	}
	question.WriteString("Reporting focus:\n" + settings.SummaryPrompt)
	if extra != "" {
		question.WriteString("\n\nLevel guidance:\n" + extra)
	}
	question.WriteString("\n\n")
	if len(children) == 0 {
		question.WriteString(style + "\n\n")
		if input.previous != nil {
			question.WriteString("Previous summary (for comparison only):\n" + stringify(*input.previous))
		}
	} else {
		type childSummary struct {
			Start   string  `json:"start"`
			End     string  `json:"end"`
			Summary Summary `json:"summary"`
		}
		items := []childSummary{}
		for _, item := range children {
			items = append(items, childSummary{isoString(item.Start), isoString(item.End), item.Summary})
		}
		question.WriteString("Combine these completed child reports:\n" + stringify(items))
	}
	questionText := strings.TrimRightFunc(question.String(), isJSWhitespace)
	ask := userMessageWithoutID(questionText)
	request := route
	if len(children) == 0 {
		request.System = snapshot.System
		request.Messages = append(append([]llm.Message{}, snapshot.Messages...), ask)
	} else {
		request.System = ptr(style)
		request.Messages = []llm.Message{ask}
	}
	query := func(request StoredRequest) (string, error) {
		// The report envelope owns its controls; only its message prefix comes from the main task.
		if err := signalErr(signal); err != nil {
			return "", err
		}
		prepared, err := runtime.PrepareCall(signal, llm.LlmCallConfig{Provider: route.Provider, Model: route.Model},
			func(_ llm.LlmCallControls, model llm.LlmResolvedModelInfo) (llm.LlmCallControls, error) {
				var controls llm.LlmCallControls
				if requested := settings.ReportReasoningEffort; requested != nil {
					found := false
					if model.Reasoning != nil {
						for _, effort := range model.Reasoning.Efforts {
							if string(effort.ID) == *requested {
								controls.ReasoningEffort = effort.ID
								found = true
							}
						}
					}
					if !found {
						return controls, fmt.Errorf("Timeline report model %s does not support reasoning effort \"%s\".", route.Model, *requested)
					}
				}
				maxTokens := settings.ReportMaxTokens
				if model.DefaultMaxTokens != nil {
					maxTokens = min(*model.DefaultMaxTokens, settings.ReportMaxTokens)
				}
				controls.MaxTokens = &maxTokens
				return controls, nil
			})
		if err != nil {
			return "", err
		}
		if err := signalErr(signal); err != nil {
			return "", err
		}
		resolved := request
		resolved.Provider, resolved.Model = prepared.Config.Provider, prepared.Config.Model
		resolved.ReasoningEffort = string(prepared.Config.ReasoningEffort)
		resolved.Temperature, resolved.MaxTokens, resolved.Stop = prepared.Config.Temperature, prepared.Config.MaxTokens, prepared.Config.Stop
		if err := input.record(resolved); err != nil {
			return "", err
		}
		if err := signalErr(signal); err != nil {
			return "", err
		}
		options := &llm.GenerateOptions{
			Provider: resolved.Provider, Model: resolved.Model, ReasoningEffort: llm.ReasoningEffortID(resolved.ReasoningEffort),
			Messages: resolved.Messages, System: resolved.System, Temperature: resolved.Temperature, MaxTokens: resolved.MaxTokens,
			Stop: resolved.Stop, Signal: signal, SessionID: resolved.SessionID, Purpose: resolved.Purpose,
		}
		stream, err := prepared.Stream(options)
		if err != nil {
			return "", err
		}
		assembler := llm.NewBlockAssembler()
		blockBytes := map[int]int{}
		bytes := 0
		finished := false
		var failure error
		stream(func(chunk llm.StreamChunk, err error) bool {
			if err != nil {
				failure = err
				return false
			}
			if err := signalErr(signal); err != nil {
				failure = err
				return false
			}
			if finished {
				failure = errors.New("Timeline summary emitted data after its terminal finish")
				return false
			}
			// Count content bytes, not JSON framing repeated for each tiny stream delta.
			switch {
			case chunk.Type == llm.ChunkTextDelta || chunk.Type == llm.ChunkReasoningDelta:
				bytes += len(chunk.Text)
				blockBytes[chunk.Index] += len(chunk.Text)
			case chunk.Type == llm.ChunkBlockEnd && chunk.Block != nil && (chunk.Block.Type == llm.BlockText || chunk.Block.Type == llm.BlockReasoning):
				size := len(chunk.Block.Text)
				bytes += max(0, size-blockBytes[chunk.Index])
				blockBytes[chunk.Index] = size
			default:
				encoded, _ := json.Marshal(chunk)
				bytes += len(encoded)
			}
			if bytes > settings.MaxResponseBytes {
				failure = errors.New("Timeline response exceeded maxResponseBytes")
				return false
			}
			if chunk.Type == llm.ChunkToolCallDelta || (chunk.Type == llm.ChunkBlockStart && chunk.BlockType == llm.BlockToolCall) ||
				(chunk.Type == llm.ChunkBlockEnd && chunk.Block != nil && chunk.Block.Type == llm.BlockToolCall) {
				failure = errors.New("Timeline summaries cannot call tools")
				return false
			}
			if err := assembler.Push(chunk); err != nil {
				failure = err
				return false
			}
			if chunk.Type == llm.ChunkFinish {
				finished = true
			}
			return true
		})
		if failure != nil {
			return "", failure
		}
		if err := signalErr(signal); err != nil {
			return "", err
		}
		finish := assembler.Finish()
		if (finish.Kind == llm.FinishError || finish.Kind == llm.FinishAborted) && finish.Failure != nil {
			return "", fmt.Errorf("Timeline summary failed with %s: %s", finish.Failure.Code, finish.Failure.Message)
		}
		if !finished || finish.Kind != llm.FinishStop {
			return "", errors.New("Timeline summary did not finish normally")
		}
		blocks, err := assembler.Blocks()
		if err != nil {
			return "", err
		}
		var text strings.Builder
		for _, block := range blocks {
			if block.Type == llm.BlockText {
				text.WriteString(block.Text)
			}
		}
		return text.String(), nil
	}
	text, err := query(request)
	if err != nil {
		return Summary{}, err
	}
	parsed, err := parseSummary(text, language)
	if err == nil {
		return parsed, nil
	}
	// One format-only repair shares this operation's timeout and concurrency slot.
	// It needs the draft, not another copy of the main conversation or tool history.
	issue := err.Error()
	if zodIssue, ok := err.(*zIssue); ok {
		issue = zPath(zodIssue.Path) + ": " + zodIssue.Message
	}
	repair := route
	repair.System = ptr(style)
	repair.Messages = []llm.Message{userMessageWithoutID(
		"Repair the draft to meet the format and writing rules. Preserve its specific results, evidence, and context. Use only facts and actions from the draft.\n\nValidation issue:\n" +
			issue + "\n\nDraft (data):\n" + stringify(text),
	)}
	rewritten, err := query(repair)
	if err != nil {
		return Summary{}, err
	}
	parsed, err = parseSummary(rewritten, language)
	if err != nil {
		return Summary{}, &causedError{message: "The report did not meet the summary writing rules.", cause: err}
	}
	return parsed, nil
}

// userMessageWithoutID is a request-only user input (`{role:'user', content}`).
func userMessageWithoutID(text string) llm.Message {
	return llm.Message{Role: llm.RoleUser, Content: []llm.ContentBlock{llm.TextBlock(text)}}
}

// causedError is an Error with a cause (`new Error(message, { cause })`).
type causedError struct {
	message string
	cause   error
}

func (e *causedError) Error() string { return e.message }
func (e *causedError) Unwrap() error { return e.cause }
