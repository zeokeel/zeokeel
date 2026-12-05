// Port of DSH packages/jobs/jobs/src/view.ts.
//
// Client-safe job vocabulary: the read-only projection of one job and the
// chunks its output ring hands out.

package jobs

import "github.com/zeokeel/zeokeel/packages/core/session"

// JobStatus is the job lifecycle: `running`, optionally `stopping`, then
// exactly one terminal status.
type JobStatus = string

// Job statuses.
const (
	StatusRunning   JobStatus = "running"
	StatusStopping  JobStatus = "stopping"
	StatusCompleted JobStatus = "completed"
	StatusKilled    JobStatus = "killed"
	StatusFailed    JobStatus = "failed"
)

// JobKind is a producer-defined job kind (DSH `JobKindMap`, extended by
// declaration merging); the registry treats every value as an opaque id
// namespace.
type JobKind = string

// KindBash is the `bash` kind the seam declares itself.
const KindBash JobKind = "bash"

// JobChannel is the stream label of one output chunk: `stdout` and `stderr`
// reach the model's consuming read; `log` marks producer narration only
// observers see. Consumers treat an unrecognized label like an absent one.
type JobChannel = string

// Output channels.
const (
	ChannelStdout JobChannel = "stdout"
	ChannelStderr JobChannel = "stderr"
	ChannelLog    JobChannel = "log"
)

// ActivityKind is the Workspace archive-admission family this seam merges
// into `SessionActivityKindMap` (`job`).
const ActivityKind = "job"

// JobChunk is one chunk of a job's output ring.
type JobChunk struct {
	// At is the absolute offset of the chunk's first byte.
	At int64 `json:"at"`
	// Text is the chunk text exactly as appended (possibly tail-trimmed).
	Text string `json:"text"`
	// Channel is the stream label, when the producer supplied one.
	Channel JobChannel `json:"channel,omitempty"`
	// GapBefore marks lost bytes immediately before this chunk.
	GapBefore bool `json:"gapBefore,omitempty"`
}

// JobOutput is the output ring's absolute coordinates and the
// complete-stream files behind it.
type JobOutput struct {
	// Total is the offset the next chunk starts at.
	Total int64 `json:"total"`
	// Earliest is the oldest retained byte.
	Earliest int64 `json:"earliest"`
	// SpillPaths lists the spill files the job's pull sources keep, absent
	// while no source keeps one.
	SpillPaths []string `json:"spillPaths,omitempty"`
}

// JobView is the read-only projection of one job — a fresh value per call
// (field order as DSH).
type JobView struct {
	ID JobID `json:"id"`
	// Kind is the producer kind, carried as an open string.
	Kind  string `json:"kind"`
	Label string `json:"label"`
	// Owner is the owning session; nil for an unowned job.
	Owner *session.SessionID `json:"owner,omitempty"`
	// OutputLimitBytes is the producer-owned cap for model-facing reads.
	OutputLimitBytes *int64    `json:"outputLimitBytes,omitempty"`
	Status           JobStatus `json:"status"`
	// Progress is the live progress line; cleared at settlement.
	Progress *string `json:"progress,omitempty"`
	// Detail is the terminal reason; a recorded kill reason is merged in.
	Detail *string `json:"detail,omitempty"`
	// ExitCode is the exit code of the process the job ran, once settled.
	ExitCode *int `json:"exitCode,omitempty"`
	// StartedAt is the epoch ms when the job was registered.
	StartedAt int64 `json:"startedAt"`
	// FinishedAt is the epoch ms when the job settled; nil while live.
	FinishedAt *int64    `json:"finishedAt,omitempty"`
	Output     JobOutput `json:"output"`
}
