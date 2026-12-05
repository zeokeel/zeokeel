// Port of DSH packages/jobs/jobs/src/types.ts.
//
// Types shared by job producers, the registry, and its consumers. The
// client-safe projection vocabulary lives in view.go; the service seam in
// index.go.

package jobs

import (
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// Session event types this seam declares (DSH `SessionEventMap` merges).
const (
	// EventJobRegistered is the log-only job registration.
	EventJobRegistered = "job/registered"
	// EventJobSettled is the log-only terminal record, paired by jobId.
	EventJobSettled = "job/settled"
)

// JobToolCall is the tool dispatch that created a job; nested calls retain
// their root invocation.
type JobToolCall struct {
	// CallID is the exact invocation, including a PTC sub-call.
	CallID llm.ToolCallID `json:"callId"`
	// RootCallID is the root model-requested invocation owning this execution.
	RootCallID llm.ToolCallID `json:"rootCallId"`
}

// JobRegisteredData is the `job/registered` payload: durable identity and
// registration time of one owned job execution (field order as DSH).
type JobRegisteredData struct {
	JobID JobID `json:"jobId"`
	// Owner is the original owner; copied history does not transfer ownership.
	Owner session.SessionID `json:"owner"`
	Kind  string            `json:"kind"`
	Label string            `json:"label"`
	// StartedAt is the Unix epoch ms when registration committed.
	StartedAt int64        `json:"startedAt"`
	ToolCall  *JobToolCall `json:"toolCall,omitempty"`
}

// JobSettledData is the `job/settled` payload: registration facts plus
// settlement time, outcome, and producer acknowledgement.
type JobSettledData struct {
	JobID     JobID             `json:"jobId"`
	Owner     session.SessionID `json:"owner"`
	Kind      string            `json:"kind"`
	Label     string            `json:"label"`
	StartedAt int64             `json:"startedAt"`
	ToolCall  *JobToolCall      `json:"toolCall,omitempty"`
	// FinishedAt is the Unix epoch ms when the registry committed the record.
	FinishedAt int64 `json:"finishedAt"`
	// Status is the recorded terminal outcome.
	Status string `json:"status"`
	// Cause is the source of the termination request, or producer completion.
	Cause JobSettleCause `json:"cause"`
	// ProducerReported is true when done fulfilled; false for rejection or
	// forced failure.
	ProducerReported bool `json:"producerReported"`
	// Detail is the terminal reason, including a recorded kill reason.
	Detail *string `json:"detail,omitempty"`
}

// JobOutcome is the terminal result a producer supplies through JobHooks.Done.
type JobOutcome struct {
	// Status is `completed`, `killed`, or `failed`.
	Status string
	// Detail is the terminal reason rendered into status lines (nil = absent).
	Detail *string
	// ExitCode is the exit code of the process the job ran, if any.
	ExitCode *int
	// Result is the return value for value-shaped jobs, handed out once by
	// the model's next Read.
	Result *string
}

// JobSourceRead is one incremental read from a JobOutputSource.
type JobSourceRead struct {
	// Text is the text captured since the requested offset.
	Text string
	// NextOffset is the whole-stream offset to resume from.
	NextOffset int64
	// Lossy is true when the requested offset slid out of the retained window.
	Lossy bool
	// SpillPath is the host path of a file holding the complete stream,
	// reported on every read ("" = none).
	SpillPath string
}

// JobOutputSource is a pull source the registry pumps into the job's output
// ring — the subprocess `readFrom` family.
type JobOutputSource struct {
	// Channel is the stream label attached to every chunk ("" = none).
	Channel JobChannel
	// Read reads everything captured since fromByte without consuming it.
	Read func(fromByte int64) JobSourceRead
}

// JobAppendOptions are the options for one JobHandle.Append.
type JobAppendOptions struct {
	// Channel is the stream label for the chunk ("" = none).
	Channel JobChannel
	// GapBefore marks that producer-side bytes before this chunk were lost.
	GapBefore bool
}

// JobHandle is the producer face of one registered job, valid for the job's
// whole life. Writes after settlement log and drop instead of failing.
type JobHandle interface {
	// ID is the registry-issued id.
	ID() JobID
	// Append appends one chunk to the output ring; an empty chunk is dropped.
	Append(text string, options JobAppendOptions)
	// UpdateProgress replaces the live progress line.
	UpdateProgress(line string)
}

// JobHooks are the hooks through which the runtime controls and observes
// producer work.
type JobHooks struct {
	// Cancel requests termination. It must be synchronous, idempotent, and
	// eventually settle Done; errors propagate. reason "" means absent.
	Cancel func(reason string) error
	// Done blocks until the producer released its resources (DSH `done`
	// Promise). An error is converted to `failed` by the runtime.
	Done func() (JobOutcome, error)
}

// JobSpec is the producer declaration passed to JobRegistry.Start.
type JobSpec struct {
	// Kind is the producer kind — also the id prefix.
	Kind JobKind
	// Label is the one-line model-facing label.
	Label string
	// Owner is the owning session; nil creates an unowned job.
	Owner *session.SessionID
	// ToolCall is the creating tool invocation.
	ToolCall *JobToolCall
	// OutputLimitBytes optionally caps each model-facing notice or read.
	OutputLimitBytes *int64
	// Output are pull sources the registry pumps into the ring.
	Output []JobOutputSource
	// Run starts the work after preflight and synchronously returns its
	// hooks; an error leaves nothing registered.
	Run func(job JobHandle) (JobHooks, error)
}

// JobRead is the output and post-read state returned by the consuming Read.
type JobRead struct {
	// Chunks are ring chunks appended since the model cursor, in offset order.
	Chunks []JobChunk
	// Lossy is true when the cursor fell below the oldest retained byte.
	Lossy bool
	// Result is the producer's JobOutcome.Result, handed out once.
	Result *string
	// Job is the job's state at read time.
	Job JobView
}

// JobOutputRead is the result of one non-consuming ReadAt.
type JobOutputRead struct {
	// Chunks are retained chunks overlapping [from, total), in offset order.
	Chunks []JobChunk
	// Next is the offset to resume from — the ring's current total.
	Next int64
	// Lossy is true when from fell below the oldest retained byte.
	Lossy bool
}

// JobSettleCause is why a job settled.
type JobSettleCause = string

// Settle causes.
const (
	CauseProducer JobSettleCause = "producer"
	CauseKill     JobSettleCause = "kill"
	CauseTeardown JobSettleCause = "teardown"
)

// Job event types.
const (
	EventRegistered = "registered"
	EventProgress   = "progress"
	EventStopping   = "stopping"
	EventRemoved    = "removed"
	EventSettled    = "settled"
	EventOutput     = "output"
)

// JobEvent is one lifecycle or output event. Lifecycle events
// (`registered` | `progress` | `stopping` | `removed` | `settled`) carry Job;
// `settled` also Cause and Awaited; `output` carries only ID, Owner and Total.
type JobEvent struct {
	Type string
	// Job is the projection after the commit (lifecycle events).
	Job *JobView
	// Cause is the settle cause (`settled`).
	Cause JobSettleCause
	// Awaited reports whether this settlement released a live Wait (`settled`).
	Awaited bool
	// ID is the job id (`output`).
	ID JobID
	// Owner is the owning session (`output`), nil for an unowned job.
	Owner *session.SessionID
	// Total is the ring's total after the append (`output`).
	Total int64
}

// JobEventFilter selects who a subscription hears about: Owner set delivers
// that session's jobs plus every unowned job; otherwise Owners is `all` or
// `scope` (the owners composed under the subscribing context).
type JobEventFilter struct {
	Owner  *session.SessionID
	Owners string
}

// JobEventListener is an event callback; contained by the registry.
type JobEventListener func(event JobEvent)

// JobEvents is the registry's event stream.
type JobEvents interface {
	// Subscribe registers an effect-scoped listener. Events are dispatched
	// synchronously after the commit they announce.
	Subscribe(filter JobEventFilter, listener JobEventListener) func()
}
