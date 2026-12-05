// Port of DSH packages/shell/tool-bash/src/render.ts.
//
// Model-facing result rendering for the bash tool.

package toolbash

import (
	"strconv"
	"strings"

	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	"github.com/zeokeel/zeokeel/packages/shell/shell"
)

// RenderableResult is the shape RenderResult renders: the executor's
// foreground projection plus the outside-stop reason.
type RenderableResult struct {
	// ExitCode is nil when preparation expired or a signal ended the process.
	ExitCode *int
	// Signal is the terminating signal name, "" when none.
	Signal string
	// TimedOut is true when the executor's own timeout was the first cause.
	TimedOut bool
	// Aborted is true when the caller's signal was the first cause.
	Aborted bool
	// Stopped is the reason an outside kill gave, nil when not stopped.
	Stopped *string
	// TimeoutMs is the effective timeout applied to the run.
	TimeoutMs float64
	Stdout    shell.CollectedOutput
	Stderr    shell.CollectedOutput
	// Sandbox holds the sandbox facts, nil for an unsandboxed executor.
	Sandbox *shell.ShellSandboxInfo
}

// jsNumber renders a JS number the way template literals do.
func jsNumber(value float64) string {
	return strconv.FormatFloat(value, 'f', -1, 64)
}

// streamText appends the truncation notice (with the full-output spill path)
// to a stream's text.
func streamText(output shell.CollectedOutput) string {
	if !output.Truncated {
		return output.Text
	}
	full := "(unavailable)"
	if output.SpillPath != "" {
		full = output.SpillPath
	}
	return output.Text + "\n[output truncated; full output: " + full + "]"
}

// RenderResult shapes one finished run into the text the model sees: stdout,
// then a marked stderr section, then exit-status markers. Non-zero exits are
// reported, not errored — the model decides how to react; only
// infrastructure failures (spawn errors, aborts) surface as isError results.
func RenderResult(result RenderableResult, escalationModes []sandbox.SandboxMode) string {
	out := streamText(result.Stdout)
	err := streamText(result.Stderr)

	body := out
	if len(err) > 0 {
		// Single newline between sections (stdout usually ends with one already).
		if len(body) > 0 && !strings.HasSuffix(body, "\n") {
			body += "\n"
		}
		body += "[stderr]\n" + err
	}
	if len(body) == 0 {
		body = "(no output)"
	}

	var markers []string
	// Keep the exit marker last because ParseExitStatus anchors there.
	if result.Sandbox != nil && result.Sandbox.Denied {
		markers = append(markers, sandbox.SandboxDenialMarker(result.Sandbox.Mode))
		// Hint only when the composition exposes escalation, before the final exit marker.
		if len(escalationModes) > 0 {
			markers = append(markers, sandbox.EscalationHintMarker("command"))
		}
	}
	// A command may trap SIGTERM and exit 0 after timeout; still report interruption.
	if result.TimedOut {
		markers = append(markers, "[timed out after "+jsNumber(result.TimeoutMs)+"ms]")
	}
	// A kill from outside the call (the human stopping its job) is not a
	// command failure: the reason tells the model not to retry.
	if result.Stopped != nil {
		markers = append(markers, "[stopped: "+*result.Stopped+"]")
	}
	if result.Signal != "" {
		markers = append(markers, "[killed by signal: "+result.Signal+"]")
	} else if result.ExitCode == nil {
		// DSH's `exitCode !== 0` is true for null, which renders as `null`.
		markers = append(markers, "[exit code: null]")
	} else if *result.ExitCode != 0 {
		markers = append(markers, "[exit code: "+strconv.Itoa(*result.ExitCode)+"]")
	}
	if len(markers) == 0 {
		return body
	}

	if !strings.HasSuffix(body, "\n") {
		body += "\n"
	}
	return body + strings.Join(markers, "\n")
}

// RenderPromoted shapes a foreground call that stopped waiting into the text
// the model sees: the output captured so far (one consuming registry read
// taken at that point, so `job_output` continues exactly after it), then the
// still-running marker.
func RenderPromoted(promoted PromotedValue) string {
	body := ""
	if len(promoted.Output) > 0 {
		body = promoted.Output
		if !strings.HasSuffix(body, "\n") {
			body += "\n"
		}
	}
	return body + "[still running after " + jsNumber(promoted.TimeoutMs) + "ms; moved to background job " + promoted.JobID + "]"
}

// RenderJobRead shapes the one consuming registry read a foreground call
// embeds in its result when it stops waiting: the output produced so far,
// plus the dropped-output notice (naming the job's spill files) when the
// model cursor fell behind the ring, and the sandbox notices.
func RenderJobRead(delta string, lossy bool, spillPaths []string, sandboxInfo *shell.ShellSandboxInfo, escalationModes []sandbox.SandboxMode) string {
	var notices []string
	if lossy {
		full := "(unavailable)"
		if len(spillPaths) > 0 {
			full = strings.Join(spillPaths, ", ")
		}
		notices = append(notices, "[some output was dropped from memory; full output: "+full+"]")
	}
	if sandboxInfo != nil && boolean(sandboxInfo.RunnerFailed) {
		notices = append(notices, "[sandbox: the sandbox runner itself failed under "+sandboxInfo.Mode+" mode — the command did not run; this is a sandbox problem, not a command failure]")
	} else if sandboxInfo != nil && sandboxInfo.Denied {
		notices = append(notices, sandbox.SandboxDenialMarker(sandboxInfo.Mode))
		if len(escalationModes) > 0 {
			notices = append(notices, sandbox.EscalationHintMarker("command"))
		}
	}
	if len(notices) == 0 {
		return delta
	}
	separator := ""
	if len(delta) > 0 && !strings.HasSuffix(delta, "\n") {
		separator = "\n"
	}
	return delta + separator + strings.Join(notices, "\n")
}

// boolean reads a tri-state flag as JS truthiness reads it.
func boolean(value *bool) bool { return value != nil && *value }
