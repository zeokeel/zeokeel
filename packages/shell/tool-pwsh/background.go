// Port of DSH packages/shell/tool-pwsh/src/background.ts.
//
// Generic-job adaptation for pwsh process handles — the shell-agnostic twin
// of dsh-tool-bash's background adaptation. Both tools register the same job
// vocabulary, so the Go port shares the adaptation (the `pwsh` kind is the
// only difference, supplied by the caller).

package toolpwsh

import (
	"context"

	"github.com/zeokeel/zeokeel/packages/jobs/jobs"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	"github.com/zeokeel/zeokeel/packages/shell/shell"
	"github.com/zeokeel/zeokeel/packages/shell/tool-bash"
)

// ProcessOutcome maps a settled background pwsh process onto the job-outcome
// vocabulary.
func ProcessOutcome(proc shell.ShellProcess, escalationModes []sandbox.SandboxMode) jobs.JobOutcome {
	return toolbash.ProcessOutcome(proc, escalationModes)
}

// ProcessSources are the process's non-consuming stream readers as registry
// pull sources.
func ProcessSources(proc func() *shell.ShellObservedStreams) []jobs.JobOutputSource {
	return toolbash.ProcessSources(proc)
}

// RingDelta renders the ring chunks of one consuming registry read.
func RingDelta(chunks []jobs.JobChunk) string { return toolbash.RingDelta(chunks) }

// ProcessJob adapts asynchronous shell preparation after job admission.
func ProcessJob(start func(signal context.Context) (shell.ShellProcess, error), outcome func(process shell.ShellProcess) jobs.JobOutcome) *toolbash.ProcessJobHooks {
	return toolbash.ProcessJob(start, outcome)
}
