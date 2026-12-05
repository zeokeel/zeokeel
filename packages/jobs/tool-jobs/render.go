// Port of DSH packages/jobs/tool-jobs/src/render.ts.
//
// Model-facing rendering of registry reads: the consuming delta as the shell
// tools have always shown it (stdout, then one marked stderr section), the
// `[status: …]` line, and the public job projection the tool schemas expose.

package tooljobs

import (
	"strings"

	"github.com/zeokeel/zeokeel/packages/jobs/jobs"
)

// PublicJobSnapshot is job state safe for model-authored programs; ownership
// and offsets are omitted (DSH field order).
type PublicJobSnapshot struct {
	ID     string         `json:"id"`
	Kind   string         `json:"kind"`
	Label  string         `json:"label"`
	Status jobs.JobStatus `json:"status"`
	// Detail is the live progress line while running, the terminal reason
	// once settled (nil = absent).
	Detail     *string `json:"detail,omitempty"`
	StartedAt  int64   `json:"startedAt"`
	FinishedAt *int64  `json:"finishedAt,omitempty"`
}

// JobDetail is the one-line qualifier the model reads beside a status: live
// progress while the job runs, the terminal reason once it settled; nil when
// the job carries neither.
func JobDetail(job jobs.JobView) *string {
	if job.Progress != nil {
		return job.Progress
	}
	return job.Detail
}

// PublicJob removes ownership, offsets, and limits from a registry projection.
func PublicJob(job jobs.JobView) PublicJobSnapshot {
	out := PublicJobSnapshot{ID: string(job.ID), Kind: job.Kind, Label: job.Label, Status: job.Status, StartedAt: job.StartedAt}
	if detail := JobDetail(job); detail != nil {
		value := *detail
		out.Detail = &value
	}
	if job.FinishedAt != nil {
		value := *job.FinishedAt
		out.FinishedAt = &value
	}
	return out
}

// StatusLine renders generic status with optional detail as a bracketed line.
func StatusLine(status jobs.JobStatus, detail *string) string {
	if detail != nil {
		return "[status: " + status + ", " + *detail + "]"
	}
	return "[status: " + status + "]"
}

func (s PublicJobSnapshot) statusLine() string { return StatusLine(s.Status, s.Detail) }

// RenderModelDelta renders one consuming read for the model: stdout and
// unlabeled chunks in order, then every stderr chunk in one `[stderr]`
// section, exactly as the shell tools render a foreground result. `log`
// chunks are producer narration for observers and never reach the model.
// Lost bytes — the cursor fell behind the ring's retention, or a
// model-visible chunk carries a producer-side gap — end the read with the
// shell tools' dropped-output notice, naming the job's spill files.
func RenderModelDelta(chunks []jobs.JobChunk, lossy bool, spillPaths []string) string {
	var out, err strings.Builder
	gap := false
	for _, chunk := range chunks {
		if chunk.Channel == jobs.ChannelLog {
			continue
		}
		if chunk.GapBefore {
			gap = true
		}
		if chunk.Channel == jobs.ChannelStderr {
			err.WriteString(chunk.Text)
		} else {
			out.WriteString(chunk.Text)
		}
	}
	body := out.String()
	if err.Len() > 0 {
		separator := ""
		if body != "" && !strings.HasSuffix(body, "\n") {
			separator = "\n"
		}
		body += separator + "[stderr]\n" + err.String()
	}
	if !lossy && !gap {
		return body
	}
	paths := "(unavailable)"
	if len(spillPaths) > 0 {
		paths = strings.Join(spillPaths, ", ")
	}
	notice := "[some output was dropped from memory; full output: " + paths + "]"
	if body != "" && !strings.HasSuffix(body, "\n") {
		body += "\n"
	}
	return body + notice
}
