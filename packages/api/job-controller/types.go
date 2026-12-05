// Port of DSH packages/api/job-controller/src/types.ts. The job vocabulary
// is @deepseek-ai/dsh-jobs (packages/jobs/jobs).

package jobcontroller

import (
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/jobs/jobs"
)

// JobsServiceName is the `ctx.jobs` service key owned by @deepseek-ai/dsh-jobs.
const JobsServiceName = jobs.ServiceName

// JobsKey resolves the job registry.
var JobsKey = jobs.Key

// Job vocabulary re-exported from @deepseek-ai/dsh-jobs.
type (
	JobChunk      = jobs.JobChunk
	JobOutput     = jobs.JobOutput
	JobView       = jobs.JobView
	JobOutputRead = jobs.JobOutputRead
	JobEvent      = jobs.JobEvent
	JobRegistry   = jobs.JobRegistry
)

// JobListRequest targets one `job.list` stream.
type JobListRequest struct {
	SessionID session.SessionID `json:"sessionId"`
}

// JobListFrame is one whole-set `job.list` frame.
type JobListFrame struct {
	Type string    `json:"type"`
	Jobs []JobView `json:"jobs"`
}

// JobKillRequest is a human-initiated cancellation of one job visible to a session.
type JobKillRequest struct {
	SessionID session.SessionID `json:"sessionId"`
	JobID     jobs.JobID        `json:"jobId"`
}

// JobKillValue is the receipt after the registry accepted the kill request.
type JobKillValue struct {
	Outcome string `json:"outcome"`
}

// JobFollowRequest targets one `job.follow` stream.
type JobFollowRequest struct {
	SessionID *session.SessionID `json:"sessionId,omitempty"`
	JobID     jobs.JobID         `json:"jobId"`
	From      *float64           `json:"from,omitempty"`
}

// JobFollowFrame is `opened` (Job, From), `output` (Chunks, Next, Lossy) or
// `status` (Job).
type JobFollowFrame interface{ isFollowFrame() }

// OpenedFrame anchors one observation generation.
type OpenedFrame struct {
	Type string  `json:"type"`
	Job  JobView `json:"job"`
	From int64   `json:"from"`
}

// OutputFrame is one coalesced output batch.
type OutputFrame struct {
	Type   string     `json:"type"`
	Chunks []JobChunk `json:"chunks"`
	Next   int64      `json:"next"`
	Lossy  bool       `json:"lossy,omitempty"`
}

// StatusFrame is the terminal projection.
type StatusFrame struct {
	Type string  `json:"type"`
	Job  JobView `json:"job"`
}

func (OpenedFrame) isFollowFrame() {}
func (OutputFrame) isFollowFrame() {}
func (StatusFrame) isFollowFrame() {}

// CodeNotFound is the RemoteError code of a kill whose row is gone.
const CodeNotFound = "job/not-found"
