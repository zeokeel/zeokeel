// Port of DSH packages/subagent/subagent/src/assistant-output.ts.
//
// Canonical selection of a child's final assistant output: select the last
// non-empty assistant message; if none exists, select the accumulated
// assistant text. Selection is independent of the run's stop reason.

package subagent

import (
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// AssistantOutputFold is the incremental fold of the selection rule, for
// backends that observe a child's output as it streams: session-event
// backends push each event, and transports without session events push raw
// text into the same streamed fallback.
type AssistantOutputFold struct {
	message []llm.ContentBlock
	partial []string
	failure error
}

// Failure reports the first event the fold could not read. DSH's fold throws on
// such an event and its caller keeps the first error; the Go decoder returns
// one instead, so the fold retains it here and stops reading. A reader that
// must not silently truncate a child's output consults this before Collect.
func (f *AssistantOutputFold) Failure() error { return f.failure }

// Push folds one session event: a non-empty assistant message becomes the
// candidate final answer and discards the streamed fallback. Before one
// exists, the stream of an empty message or of a log-only attempt extends that
// fallback. Every other event contributes nothing.
func (f *AssistantOutputFold) Push(event session.SessionEvent) {
	if f.failure != nil {
		return
	}
	switch event.Type {
	case session.EventAssistantMessage:
		data, err := session.DecodeData[session.AssistantMessageData](event)
		if err != nil {
			f.failure = err
			return
		}
		if len(data.Message.Content) > 0 {
			f.message = data.Message.Content
			f.partial = nil
		}
		f.PushText(llm.JoinAssistantStreamText(data.Stream))
	case session.EventAssistantAttempt:
		data, err := session.DecodeData[session.AssistantAttemptData](event)
		if err != nil {
			f.failure = err
			return
		}
		f.PushText(llm.JoinAssistantStreamText(data.Stream))
	}
}

// PushText extends the streamed fallback with text observed outside session
// events. The fallback is discarded once a non-empty message exists.
func (f *AssistantOutputFold) PushText(text string) {
	if f.message == nil && text != "" {
		f.partial = append(f.partial, text)
	}
}

// Collect selects the final output folded so far: the last non-empty assistant
// message, else the accumulated streamed text, or nil when the child produced
// neither.
func (f *AssistantOutputFold) Collect() []llm.ContentBlock {
	if f.message != nil {
		return f.message
	}
	text := ""
	for _, piece := range f.partial {
		text += piece
	}
	if text == "" {
		return nil
	}
	return []llm.ContentBlock{llm.TextBlock(text)}
}

// FinalAssistantOutput applies the selection rule to one complete child-owned
// event suffix.
func FinalAssistantOutput(events []session.SessionEvent) []llm.ContentBlock {
	fold := &AssistantOutputFold{}
	for _, event := range events {
		fold.Push(event)
	}
	return fold.Collect()
}
