// Port of DSH packages/workflow/tool-workflow/src/record.ts.
//
// Live-progress mirror for background workflow runs: streams the engine's
// `workflow/phase`, `workflow/log`, and member lifecycle events into the
// owning job's output ring as `log` chunks — observer-only narration the
// model's `job_output` never renders — and keeps the job's live progress line
// on the current phase. Appends against a settled job log and drop inside the
// registry, so a straggling event after settlement is harmless.

package toolworkflow

import (
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/jobs/jobs"
	"github.com/zeokeel/zeokeel/packages/workflow/workflow"
)

// WorkflowRecordMirror are the job-ring taps for the background runs the tool
// tracks.
type WorkflowRecordMirror interface {
	// Start routes a run's progress events into a job's ring.
	Start(runID workflow.WorkflowRunID, job jobs.JobHandle)
	// Stop stops routing a settled or abandoned run (idempotent).
	Stop(runID workflow.WorkflowRunID)
}

// mirror is the run-to-ring mirror.
type mirror struct {
	mu     sync.Mutex
	active map[workflow.WorkflowRunID]jobs.JobHandle
}

// CreateWorkflowRecordMirror creates the mirror and subscribes the engine's
// live progress events for the runs it tracks.
func CreateWorkflowRecordMirror(ctx cordis.Context) (WorkflowRecordMirror, error) {
	m := &mirror{active: map[workflow.WorkflowRunID]jobs.JobHandle{}}
	if _, err := workflow.OnPhase(ctx, func(info workflow.WorkflowRunInfo, title string) error {
		if job := m.job(info.ID); job != nil {
			job.UpdateProgress(title)
			job.Append("▸ "+title+"\n", jobs.JobAppendOptions{Channel: jobs.ChannelLog})
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if _, err := workflow.OnLog(ctx, func(info workflow.WorkflowRunInfo, message string) error {
		if job := m.job(info.ID); job != nil {
			job.Append(message+"\n", jobs.JobAppendOptions{Channel: jobs.ChannelLog})
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if _, err := workflow.OnAgentStart(ctx, func(info workflow.WorkflowRunInfo, agent workflow.WorkflowAgentInfo) error {
		if job := m.job(info.ID); job != nil {
			job.Append("agent #"+itoa(agent.Seq)+" "+agent.Label+" started\n", jobs.JobAppendOptions{Channel: jobs.ChannelLog})
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if _, err := workflow.OnAgentEnd(ctx, func(info workflow.WorkflowRunInfo, agent workflow.WorkflowAgentEndInfo) error {
		if job := m.job(info.ID); job != nil {
			job.Append("agent #"+itoa(agent.Seq)+" "+agent.Outcome+"\n", jobs.JobAppendOptions{Channel: jobs.ChannelLog})
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return m, nil
}

// job reads the track record of one run.
func (m *mirror) job(runID workflow.WorkflowRunID) jobs.JobHandle {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.active[runID]
}

// Start implements WorkflowRecordMirror.
func (m *mirror) Start(runID workflow.WorkflowRunID, job jobs.JobHandle) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.active[runID] = job
}

// Stop implements WorkflowRecordMirror.
func (m *mirror) Stop(runID workflow.WorkflowRunID) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.active, runID)
}
