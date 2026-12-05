// Port of DSH packages/shell/tool-bash/src/background.ts.
//
// Generic-job adaptation for bash process handles: the terminal outcome the
// registry records, the pull sources it pumps, and the ring read a foreground
// call renders when it stops waiting.

package toolbash

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"

	"github.com/zeokeel/zeokeel/packages/jobs/jobs"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	"github.com/zeokeel/zeokeel/packages/shell/shell"
)

// ProcessJobHooks are job hooks plus the original error of a job that failed
// before its process produced an outcome.
type ProcessJobHooks struct {
	// Cancel requests termination; it settles Done.
	Cancel func(reason string) error
	// Done blocks until the producer released its resources.
	Done func() (jobs.JobOutcome, error)
	// Failure is the original failure of a job that failed before its
	// process produced an outcome (ok false while running or for a completed
	// or killed job); boxed as DSH boxes it so any error value is preserved.
	Failure func() (error, bool)
}

// sandboxNotes are the sandbox facts worth the terminal detail: a runner that
// never ran the command, or a denial (with the escalation hint this
// composition offers).
func sandboxNotes(sandboxInfo *shell.ShellSandboxInfo, escalationModes []sandbox.SandboxMode) []string {
	if sandboxInfo == nil {
		return nil
	}
	if boolean(sandboxInfo.RunnerFailed) {
		return []string{"[sandbox: the sandbox runner itself failed under " + sandboxInfo.Mode + " mode — the command did not run; this is a sandbox problem, not a command failure]"}
	}
	if sandboxInfo.Denied {
		notes := []string{sandbox.SandboxDenialMarker(sandboxInfo.Mode)}
		if len(escalationModes) > 0 {
			notes = append(notes, sandbox.EscalationHintMarker("command"))
		}
		return notes
	}
	return nil
}

// ProcessOutcome maps a settled background process onto the generic
// job-outcome vocabulary: `killed` stays `killed` (detail: the signal when one
// is known), everything else is `completed` with the exit code as detail. A
// nonzero command exit is reported, not failed, exactly like the foreground
// rendering. Sandbox facts join the detail, since a job's terminal reason is
// the one line every reader shows.
func ProcessOutcome(proc shell.ShellProcess, escalationModes []sandbox.SandboxMode) jobs.JobOutcome {
	var base jobs.JobOutcome
	if proc.Status() == shell.StatusKilled {
		detail := "killed before exit"
		if signal := proc.Signal(); signal != "" {
			detail = "signal: " + signal
		}
		base = jobs.JobOutcome{Status: jobs.StatusKilled, Detail: &detail}
	} else {
		code := 0
		if exit := proc.ExitCode(); exit != nil {
			code = *exit
		}
		detail := "exit code: " + strconv.Itoa(code)
		base = jobs.JobOutcome{Status: jobs.StatusCompleted, Detail: &detail, ExitCode: &code}
	}
	notes := sandboxNotes(proc.Sandbox(), escalationModes)
	if len(notes) == 0 {
		return base
	}
	joined := *base.Detail + "; " + strings.Join(notes, " ")
	base.Detail = &joined
	return base
}

// ProcessSources maps the process's observed streams to registry pull
// sources, stdout first. They bind lazily because the process is spawned
// inside the starter, after the registry admitted the job; a read before the
// spawn yields nothing, and the pump keeps the model's consuming cursor
// untouched.
func ProcessSources(proc func() *shell.ShellObservedStreams) []jobs.JobOutputSource {
	source := func(channel jobs.JobChannel) jobs.JobOutputSource {
		return jobs.JobOutputSource{
			Channel: channel,
			Read: func(fromByte int64) jobs.JobSourceRead {
				live := proc()
				if live == nil {
					return jobs.JobSourceRead{NextOffset: fromByte}
				}
				stream := live.Stdout
				if channel == jobs.ChannelStderr {
					stream = live.Stderr
				}
				if stream == nil {
					return jobs.JobSourceRead{NextOffset: fromByte}
				}
				read := stream.ReadFromByte(fromByte)
				return jobs.JobSourceRead{Text: read.Text, NextOffset: read.NextOffset, Lossy: read.Lossy, SpillPath: read.SpillPath}
			},
		}
	}
	return []jobs.JobOutputSource{source(jobs.ChannelStdout), source(jobs.ChannelStderr)}
}

// RingDelta is the ring chunks of one consuming registry read as the shell
// tools render a process read: stdout chunks in order, then every stderr
// chunk in one `[stderr]` section, so the output a foreground call hands over
// when it stops waiting reads exactly like the `job_output` reads that follow.
func RingDelta(chunks []jobs.JobChunk) string {
	var out, err strings.Builder
	for _, chunk := range chunks {
		if chunk.Channel == jobs.ChannelStderr {
			err.WriteString(chunk.Text)
			continue
		}
		out.WriteString(chunk.Text)
	}
	stdout := out.String()
	separator := ""
	if len(stdout) > 0 && !strings.HasSuffix(stdout, "\n") {
		separator = "\n"
	}
	if err.Len() > 0 {
		return stdout + separator + "[stderr]\n" + err.String()
	}
	return stdout
}

// ProcessJob adapts asynchronous shell preparation after job admission
// without exposing a partial process: it starts the process with job-owned
// cancellation and reports the settled process's outcome.
func ProcessJob(start func(signal context.Context) (shell.ShellProcess, error), outcome func(process shell.ShellProcess) jobs.JobOutcome) *ProcessJobHooks {
	signal, cancel := context.WithCancelCause(context.Background())
	var mu sync.Mutex
	var process shell.ShellProcess
	var failure error
	var hasFailure bool
	settled := make(chan jobs.JobOutcome, 1)
	go func() {
		started, err := start(signal)
		mu.Lock()
		process = started
		mu.Unlock()
		if err != nil {
			killed := signal.Err() != nil && started == nil
			if !killed {
				mu.Lock()
				failure, hasFailure = err, true
				mu.Unlock()
			}
			status := jobs.StatusFailed
			if killed {
				status = jobs.StatusKilled
			}
			detail := err.Error()
			settled <- jobs.JobOutcome{Status: status, Detail: &detail}
			return
		}
		if signal.Err() != nil {
			started.Kill()
		}
		<-started.Done()
		settled <- outcome(started)
	}()
	return &ProcessJobHooks{
		Cancel: func(reason string) error {
			if signal.Err() != nil {
				return nil
			}
			cancel(errors.New(reason))
			mu.Lock()
			live := process
			mu.Unlock()
			if live != nil {
				live.Kill()
			}
			return nil
		},
		Done: func() (jobs.JobOutcome, error) {
			return <-settled, nil
		},
		Failure: func() (error, bool) {
			mu.Lock()
			defer mu.Unlock()
			return failure, hasFailure
		},
	}
}
