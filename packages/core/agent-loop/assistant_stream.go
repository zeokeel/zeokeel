// Port of DSH packages/core/agent-loop/src/assistant-stream.ts.
//
// Process-local assistant attempt framing and durable stream accumulation.

package agentloop

import (
	"encoding/json"
	"fmt"
	"time"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// AssistantStreamAttempt folds one model attempt into one compact stream plus
// ordered transient frames.
type AssistantStreamAttempt struct {
	accumulator  llm.AssistantStreamAccumulator
	assembler    *llm.BlockAssembler
	index        int
	terminal     bool
	nextRevision func() int
	emit         func(frame coreagent.AssistantStreamFrame)

	// AttemptID is the attempt identity unique within this Agent lifecycle.
	AttemptID llm.LlmAttemptID
	// Turn is the durable turn owning the request.
	Turn int
	// Step is the durable step owning the request.
	Step int
}

// NewAssistantStreamAttempt builds one attempt: sessionID is embedded only in
// the Agent-lifecycle-local attempt id, attempt is the attached-Session-local
// attempt counter, nextRevision allocates the next emitted frame revision,
// and emit is the agent-scoped notification publisher.
func NewAssistantStreamAttempt(sessionID session.SessionID, attempt int, nextRevision func() int, turn, step int, emit func(frame coreagent.AssistantStreamFrame)) *AssistantStreamAttempt {
	return &AssistantStreamAttempt{
		assembler:    llm.NewBlockAssembler(),
		nextRevision: nextRevision,
		emit:         emit,
		AttemptID:    llm.LlmAttemptID(fmt.Sprintf("%s:%d", sessionID, attempt)),
		Turn:         turn,
		Step:         step,
	}
}

// Ended reports whether this started attempt has emitted its terminal frame.
func (a *AssistantStreamAttempt) Ended() bool { return a.terminal }

// Start publishes the opening marker before the first delivered chunk.
func (a *AssistantStreamAttempt) Start() {
	a.emit(coreagent.AssistantStreamFrame{
		Type: coreagent.FrameStart, AttemptID: a.AttemptID, Revision: a.nextRevision(), Turn: a.Turn, Step: a.Step,
	})
}

// Push snapshots one chunk once, then feeds durable compaction, assembly, and
// live publication.
func (a *AssistantStreamAttempt) Push(chunk llm.StreamChunk) error {
	timed, err := a.accumulator.Push(llm.TimedStreamChunk{Time: time.Now().UnixMilli(), Chunk: chunk})
	if err != nil {
		return err
	}
	if err := a.assembler.Push(timed.Chunk); err != nil {
		return err
	}
	published := timed.Chunk
	a.emit(coreagent.AssistantStreamFrame{
		Type: coreagent.FrameChunk, AttemptID: a.AttemptID, Revision: a.nextRevision(),
		Index: a.index, Time: timed.Time, Chunk: &published,
	})
	a.index++
	return nil
}

// Settle publishes terminal settlement after the matching durable event
// commits. eventType is `assistant/message` or `assistant/attempt`; appendFn
// is the synchronous durable append returning its committed seq.
func (a *AssistantStreamAttempt) Settle(eventType string, appendFn func() (session.SessionSeq, error)) error {
	seq, err := appendFn()
	if err != nil {
		a.Abandon()
		return err
	}
	a.terminal = true
	a.emit(coreagent.AssistantStreamFrame{
		Type: coreagent.FrameEnd, AttemptID: a.AttemptID, Revision: a.nextRevision(), Index: a.index,
		Outcome: &coreagent.AssistantOutcome{Kind: "committed", EventType: eventType, Seq: seq},
	})
	return nil
}

// Abandon publishes abandonment when no durable attempt event can be
// committed.
func (a *AssistantStreamAttempt) Abandon() {
	a.terminal = true
	a.emit(coreagent.AssistantStreamFrame{
		Type: coreagent.FrameEnd, AttemptID: a.AttemptID, Revision: a.nextRevision(), Index: a.index,
		Outcome: &coreagent.AssistantOutcome{Kind: "abandoned"},
	})
}

// Stream is the exact compact stream for the final durable event.
func (a *AssistantStreamAttempt) Stream() []llm.AssistantStreamRecord {
	return a.accumulator.Snapshot()
}

// Blocks are the canonical completed-message blocks from the same chunks.
func (a *AssistantStreamAttempt) Blocks() ([]llm.ContentBlock, error) { return a.assembler.Blocks() }

// InterruptedBlocks is the safe visible prefix when cancellation interrupts
// the attempt.
func (a *AssistantStreamAttempt) InterruptedBlocks() []llm.ContentBlock {
	return a.assembler.InterruptedBlocks()
}

// Usage is the latest adapter-reported usage in the stream (nil = none).
func (a *AssistantStreamAttempt) Usage() *llm.TokenUsage { return a.assembler.Usage() }

// Finish is the terminal reason, defaulting to stop when the stream omitted
// one.
func (a *AssistantStreamAttempt) Finish() llm.FinishReason { return a.assembler.Finish() }

// ReplayState is the replay state carried by the terminal finish record, as
// the lossless JSON an assistant source keeps (nil = absent).
func (a *AssistantStreamAttempt) ReplayState() (json.RawMessage, error) {
	envelope, err := a.assembler.ReplayState()
	if err != nil || envelope == nil {
		return nil, err
	}
	return json.Marshal(envelope)
}
