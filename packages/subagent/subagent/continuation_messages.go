// Port of DSH packages/subagent/subagent/src/continuation-messages.ts.
//
// Model-visible messages owned by continuable-subagent orchestration.

package subagent

import (
	"encoding/json"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// Message source kinds this package declares (DSH `MessageSourceMap` merge).
const (
	// SourceAgentMessage is a message another agent addressed to this one.
	SourceAgentMessage = "agent-message"
	// SourceSubagentSettled is the runtime's own account of a child settling.
	SourceSubagentSettled = "subagent-settled"
)

// agentMessageSource builds durable attribution for one Agent message.
func agentMessageSource(sender coreagent.Agent) llm.MessageSource {
	encoded, _ := newObjectWriter().
		field("kind", SourceAgentMessage).
		field("form", llm.ContextFormRelay).
		field("senderSessionId", string(sender.ID())).
		bytes()
	return llm.MessageSource{Kind: SourceAgentMessage, Raw: json.RawMessage(encoded)}
}

// CreateAgentMessage builds the model-visible and durable representation of
// one Agent message.
func CreateAgentMessage(
	sender coreagent.Agent,
	senderName string,
	content []llm.ContentBlock,
) llm.Message {
	blocks := make([]llm.ContentBlock, 0, len(content)+1)
	blocks = append(blocks, llm.TextBlock("Agent "+senderName+" sent a message: "))
	blocks = append(blocks, content...)
	return llm.CreateUserMessage(blocks, agentMessageSource(sender))
}

// resultDeliveryGuidance is the automatic result-delivery guidance appended to
// a parent-delivered child's initial task.
const resultDeliveryGuidance = "Your final answer is delivered automatically if your " +
	"parent is still online. Include the result and relevant evidence in that answer; the parent does not " +
	"receive your full transcript, tool output, or reasoning. If your last action is a message to your " +
	"parent, the completion notice omits your final answer; include the result and relevant evidence in that message."

// WithResultDeliveryGuidance appends automatic result-delivery guidance to a
// parent-delivered child's initial task.
func WithResultDeliveryGuidance(prompt []llm.ContentBlock) []llm.ContentBlock {
	out := make([]llm.ContentBlock, 0, len(prompt)+1)
	out = append(out, prompt...)
	return append(out, llm.TextBlock(resultDeliveryGuidance))
}

// settlementSummary is one line telling a parent that a background child is
// finished and why, in the parent's own task vocabulary.
func settlementSummary(childName string, stopReason StopReason, continuable bool) string {
	subject := "Background subagent " + childName
	switch stopReason {
	case StopCompleted:
		if continuable {
			return subject + " finished and will do no further work unless you send it more."
		}
		return subject + " finished. It cannot receive follow-up messages."
	case StopAborted:
		return subject + " was stopped before it finished."
	case StopMaxTokens:
		return subject + " ran out of room before it finished."
	// A pre-step rejection — a hook deny, a policy plugin — discarded input the
	// child had claimed, so the parent must not treat the task as done.
	case StopRefusal:
		return subject + " declined the task."
	case StopError:
		return subject + " failed before it finished."
	default:
		return subject + " ended abnormally (" + string(stopReason) + ") before it finished."
	}
}

// settlementSource builds the durable attribution of one settlement notice.
func settlementSource(childID session.SessionID, summary string, stopReason StopReason) llm.MessageSource {
	encoded, _ := newObjectWriter().
		field("kind", SourceSubagentSettled).
		field("form", llm.ContextFormNotice).
		field("summary", llm.BoundContextSummary(summary)).
		field("stopReason", string(stopReason)).
		field("senderSessionId", string(childID)).
		bytes()
	return llm.MessageSource{Kind: SourceSubagentSettled, Raw: json.RawMessage(encoded)}
}

// CreateSettlementMessage builds the runtime-owned settlement notice from the
// child's nonempty closing text.
//
// omitClosingText replaces the closing text when the child's last action was a
// message to its direct parent.
func CreateSettlementMessage(
	childID session.SessionID,
	childName string,
	terminal Result,
	continuable bool,
	omitClosingText bool,
) llm.Message {
	summary := settlementSummary(childName, terminal.StopReason, continuable)
	blocks := []llm.ContentBlock{llm.TextBlock(summary)}
	switch {
	case omitClosingText:
		blocks = append(blocks, llm.TextBlock("It sent you a message just before finishing, so its closing message is omitted."))
	default:
		closing := textBlocksOf(terminal.Output)
		if len(closing) == 0 {
			blocks = append(blocks, llm.TextBlock("It left no closing message."))
		} else {
			blocks = append(blocks, llm.TextBlock("Its closing message:"))
			blocks = append(blocks, closing...)
		}
	}
	if terminal.HasStructured {
		encoded, err := json.Marshal(terminal.Structured)
		if err != nil {
			encoded = []byte("null")
		}
		blocks = append(blocks, llm.TextBlock("Structured result: "+string(encoded)))
	}
	if terminal.Diagnostic != "" {
		blocks = append(blocks, llm.TextBlock(terminal.Diagnostic))
	}
	return llm.CreateUserMessage(blocks, settlementSource(childID, summary, terminal.StopReason))
}
