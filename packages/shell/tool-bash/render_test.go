// Ports DSH packages/shell/tool-bash/tests/tools.spec.ts (the `renderResult`,
// `renderJobRead` and `processOutcome` describes) and
// tests/background.spec.ts (`processSources`, `ringDelta`, `renderPromoted`).
// The renderers are pure, so every case is ported verbatim.

package toolbash

import (
	"strconv"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/jobs/jobs"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	"github.com/zeokeel/zeokeel/packages/shell/shell"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// baseResult is the DSH `base`: a clean exit 0.
func baseResult() RenderableResult {
	return RenderableResult{ExitCode: intPointer(0), TimeoutMs: 1000}
}

func TestRenderResultRendersStderrOnlyOutputWithoutAStdoutPrefix(t *testing.T) {
	result := baseResult()
	result.Stderr = shell.CollectedOutput{Text: "err\n"}
	if got, want := RenderResult(result, nil), "[stderr]\nerr\n"; got != want {
		t.Fatalf("%q != %q", got, want)
	}
}

func TestRenderResultAddsASeparatorWhenStdoutDoesNotEndWithANewline(t *testing.T) {
	result := baseResult()
	result.Stdout = shell.CollectedOutput{Text: "out"}
	result.Stderr = shell.CollectedOutput{Text: "err"}
	if got, want := RenderResult(result, nil), "out\n[stderr]\nerr"; got != want {
		t.Fatalf("%q != %q", got, want)
	}
}

func TestRenderResultAppendsExitCodeMarkersAfterANewlineForUnterminatedOutput(t *testing.T) {
	result := baseResult()
	result.ExitCode = intPointer(7)
	result.Stdout = shell.CollectedOutput{Text: "x"}
	if got, want := RenderResult(result, nil), "x\n[exit code: 7]"; got != want {
		t.Fatalf("%q != %q", got, want)
	}
}

func TestRenderResultRendersSignalKillsWithoutTheTimeoutMarker(t *testing.T) {
	result := baseResult()
	result.Signal = "SIGKILL"
	if got, want := RenderResult(result, nil), "(no output)\n[killed by signal: SIGKILL]"; got != want {
		t.Fatalf("%q != %q", got, want)
	}
}

func TestRenderResultReportsATimeoutThatExitedZeroWithoutAKillMarker(t *testing.T) {
	result := baseResult()
	result.ExitCode = intPointer(0)
	result.TimedOut = true
	if got, want := RenderResult(result, nil), "(no output)\n[timed out after 1000ms]"; got != want {
		t.Fatalf("%q != %q", got, want)
	}
}

func TestRenderResultOrdersTheTimeoutMarkerBeforeAKillMarker(t *testing.T) {
	result := baseResult()
	result.Signal = "SIGTERM"
	result.TimedOut = true
	if got, want := RenderResult(result, nil), "(no output)\n[timed out after 1000ms]\n[killed by signal: SIGTERM]"; got != want {
		t.Fatalf("%q != %q", got, want)
	}
}

func TestRenderResultReportsAnOutsideStopAheadOfTheSignalMarker(t *testing.T) {
	result := baseResult()
	result.Signal = "SIGTERM"
	result.Stopped = stringPointer("cancelled by the user")
	if got, want := RenderResult(result, nil), "(no output)\n[stopped: cancelled by the user]\n[killed by signal: SIGTERM]"; got != want {
		t.Fatalf("%q != %q", got, want)
	}
}

func TestRenderResultNotesTruncationWithAFallbackWhenTheSpillPathIsMissing(t *testing.T) {
	result := baseResult()
	result.Stdout = shell.CollectedOutput{Text: "tail", Truncated: true}
	if got, want := RenderResult(result, nil), "tail\n[output truncated; full output: (unavailable)]"; got != want {
		t.Fatalf("%q != %q", got, want)
	}
}

func TestRenderResultReportsSandboxDenialsBeforeExitStatusAndHintsOnlyWithEscalation(t *testing.T) {
	result := baseResult()
	result.ExitCode = intPointer(1)
	result.Stderr = shell.CollectedOutput{Text: "denied"}
	result.Sandbox = &shell.ShellSandboxInfo{Mode: sandbox.ModeReadOnly, Denied: true}
	if got := RenderResult(result, nil); got != "[stderr]\ndenied\n[sandbox: file access denied under read-only mode]\n[exit code: 1]" {
		t.Fatalf("%q", got)
	}
	if got := RenderResult(result, []sandbox.SandboxMode{sandbox.ModeWorkspaceWrite}); !strings.Contains(got, "[sandbox: escalation available") {
		t.Fatalf("%q", got)
	}
	result.Sandbox = &shell.ShellSandboxInfo{Mode: sandbox.ModeReadOnly}
	if got := RenderResult(result, []sandbox.SandboxMode{sandbox.ModeWorkspaceWrite}); strings.Contains(got, "[sandbox:") {
		t.Fatalf("%q", got)
	}
}

func TestRenderResultStampsANullExitCodeAsTheMarker(t *testing.T) {
	// DSH's `exitCode !== 0` is true for null; the preparation-timeout
	// projection renders `[exit code: null]`.
	result := baseResult()
	result.ExitCode = nil
	result.TimeoutMs = 100
	result.TimedOut = true
	if got, want := RenderResult(result, nil), "(no output)\n[timed out after 100ms]\n[exit code: null]"; got != want {
		t.Fatalf("%q != %q", got, want)
	}
}

func TestRenderJobReadReturnsTheDeltaVerbatimForALosslessRead(t *testing.T) {
	if got := RenderJobRead("out\n", false, nil, nil, nil); got != "out\n" {
		t.Fatalf("%q", got)
	}
	if got := RenderJobRead("", false, nil, nil, nil); got != "" {
		t.Fatalf("%q", got)
	}
}

func TestRenderJobReadAppendsTheLossNoticeWithTheAvailableSpillPaths(t *testing.T) {
	if got, want := RenderJobRead("out\n", true, []string{"/spill/out.log"}, nil, nil),
		"out\n[some output was dropped from memory; full output: /spill/out.log]"; got != want {
		t.Fatalf("%q != %q", got, want)
	}
	if got, want := RenderJobRead("out\n", true, []string{"/spill/out.log", "/spill/err.log"}, nil, nil),
		"out\n[some output was dropped from memory; full output: /spill/out.log, /spill/err.log]"; got != want {
		t.Fatalf("%q != %q", got, want)
	}
}

func TestRenderJobReadReportsUnavailableWhenALossyReadHasNoSafeSpillPath(t *testing.T) {
	if got, want := RenderJobRead("out\n", true, nil, nil, nil),
		"out\n[some output was dropped from memory; full output: (unavailable)]"; got != want {
		t.Fatalf("%q != %q", got, want)
	}
}

func TestRenderJobReadAnEmptyLossyDeltaIsTheNoticeAlone(t *testing.T) {
	if got, want := RenderJobRead("", true, []string{"/spill/err.log"}, nil, nil),
		"[some output was dropped from memory; full output: /spill/err.log]"; got != want {
		t.Fatalf("%q != %q", got, want)
	}
}

func TestRenderJobReadInsertsTheSeparatingNewlineOnlyWhenTheDeltaLacksOne(t *testing.T) {
	if got, want := RenderJobRead("tail", true, nil, nil, nil),
		"tail\n[some output was dropped from memory; full output: (unavailable)]"; got != want {
		t.Fatalf("%q != %q", got, want)
	}
	if got, want := RenderJobRead("tail\n", true, nil, nil, nil),
		"tail\n[some output was dropped from memory; full output: (unavailable)]"; got != want {
		t.Fatalf("%q != %q", got, want)
	}
}

func TestRenderJobReadAppendsSettledSandboxDenialAndRunnerFailureFacts(t *testing.T) {
	if got := RenderJobRead("out\n", false, nil, &shell.ShellSandboxInfo{Mode: sandbox.ModeReadOnly, Denied: true},
		[]sandbox.SandboxMode{sandbox.ModeWorkspaceWrite}); !strings.Contains(got, "[sandbox: escalation available") {
		t.Fatalf("%q", got)
	}
	if got, want := RenderJobRead("tail", false, nil, &shell.ShellSandboxInfo{Mode: sandbox.ModeReadOnly, Denied: true}, nil),
		"tail\n[sandbox: file access denied under read-only mode]"; got != want {
		t.Fatalf("%q != %q", got, want)
	}
	runner := RenderJobRead("", false, nil, &shell.ShellSandboxInfo{Mode: sandbox.ModeWorkspaceWrite, Denied: true, RunnerFailed: boolPointer(true)},
		[]sandbox.SandboxMode{sandbox.ModeDangerFullAccess})
	if !strings.Contains(runner, "sandbox runner itself failed under workspace-write mode") {
		t.Fatalf("%q", runner)
	}
	if strings.Contains(runner, "file access denied") {
		t.Fatalf("%q", runner)
	}
}

func TestRenderPromotedPinsTheTextWithAndWithoutPrePromotionOutput(t *testing.T) {
	if got, want := RenderPromoted(PromotedValue{JobID: "bash-1", TimeoutMs: 100, Output: "so far"}), "so far\n[still running after 100ms; moved to background job bash-1]"; got != want {
		t.Fatalf("%q != %q", got, want)
	}
	if got, want := RenderPromoted(PromotedValue{JobID: "bash-1", TimeoutMs: 100, Output: "so far\n"}), "so far\n[still running after 100ms; moved to background job bash-1]"; got != want {
		t.Fatalf("%q != %q", got, want)
	}
	if got, want := RenderPromoted(PromotedValue{JobID: "bash-2", TimeoutMs: 5}), "[still running after 5ms; moved to background job bash-2]"; got != want {
		t.Fatalf("%q != %q", got, want)
	}
}

func TestProcessOutcomeMapsASignalKilledProcessToKilledWithTheSignalDetail(t *testing.T) {
	outcome := ProcessOutcome(&killedBySignalExecution{}, nil)
	if outcome.Status != jobs.StatusKilled || outcome.Detail == nil || *outcome.Detail != "signal: SIGTERM" {
		t.Fatalf("%+v", outcome)
	}
}

func TestProcessOutcomeMapsAKilledProcessWithoutARecordedSignal(t *testing.T) {
	proc := &killedExecution{}
	outcome := ProcessOutcome(proc, nil)
	if outcome.Status != jobs.StatusKilled || outcome.Detail == nil || *outcome.Detail != "killed before exit" {
		t.Fatalf("%+v", outcome)
	}
}

func TestProcessOutcomeMapsACompletedProcessToItsExitCode(t *testing.T) {
	outcome := ProcessOutcome(&fakeExecution{result: shell.ShellRunResult{ExitCode: intPointer(3)}}, nil)
	if outcome.Status != jobs.StatusCompleted || outcome.Detail == nil || *outcome.Detail != "exit code: 3" ||
		outcome.ExitCode == nil || *outcome.ExitCode != 3 {
		t.Fatalf("%+v", outcome)
	}
}

func TestProcessOutcomeDefensivelyReadsANullExitCodeAsZero(t *testing.T) {
	outcome := ProcessOutcome(&fakeExecution{}, nil)
	if outcome.Status != jobs.StatusCompleted || outcome.Detail == nil || *outcome.Detail != "exit code: 0" ||
		outcome.ExitCode == nil || *outcome.ExitCode != 0 {
		t.Fatalf("%+v", outcome)
	}
}

func TestProcessOutcomeAppendsSandboxFactsToTheTerminalDetail(t *testing.T) {
	denied := ProcessOutcome(&fakeExecution{result: shell.ShellRunResult{
		ExitCode: intPointer(1),
		Sandbox:  &shell.ShellSandboxInfo{Mode: sandbox.ModeReadOnly, Denied: true},
	}}, []sandbox.SandboxMode{sandbox.ModeWorkspaceWrite})
	want := "exit code: 1; " + sandbox.SandboxDenialMarker(sandbox.ModeReadOnly) + " " + sandbox.EscalationHintMarker("command")
	if denied.Detail == nil || *denied.Detail != want {
		t.Fatalf("%q", *denied.Detail)
	}
	without := ProcessOutcome(&fakeExecution{result: shell.ShellRunResult{
		ExitCode: intPointer(1),
		Sandbox:  &shell.ShellSandboxInfo{Mode: sandbox.ModeReadOnly, Denied: true},
	}}, nil)
	if without.Detail == nil || *without.Detail != "exit code: 1; "+sandbox.SandboxDenialMarker(sandbox.ModeReadOnly) {
		t.Fatalf("%q", *without.Detail)
	}
	runnerFailed := ProcessOutcome(&fakeExecution{result: shell.ShellRunResult{
		ExitCode: intPointer(1),
		Sandbox:  &shell.ShellSandboxInfo{Mode: sandbox.ModeReadOnly, RunnerFailed: boolPointer(true)},
	}}, nil)
	if !strings.Contains(*runnerFailed.Detail, "the sandbox runner itself failed under read-only mode") {
		t.Fatalf("%q", *runnerFailed.Detail)
	}
	clean := ProcessOutcome(&fakeExecution{result: shell.ShellRunResult{
		Sandbox: &shell.ShellSandboxInfo{Mode: sandbox.ModeReadOnly},
	}}, nil)
	if clean.Detail == nil || *clean.Detail != "exit code: 0" {
		t.Fatalf("%q", *clean.Detail)
	}
}

func TestProcessSourcesReadsNothingWhileTheProcessIsNotSpawnedYet(t *testing.T) {
	sources := ProcessSources(func() *shell.ShellObservedStreams { return nil })
	if len(sources) != 2 || sources[0].Channel != jobs.ChannelStdout || sources[1].Channel != jobs.ChannelStderr {
		t.Fatalf("%+v", sources)
	}
	read := sources[0].Read(7)
	if read.Text != "" || read.NextOffset != 7 || read.Lossy {
		t.Fatalf("%+v", read)
	}
}

func TestProcessSourcesForwardsEachReadToTheMatchingStreamReaderAtItsOwnOffset(t *testing.T) {
	var stdoutOffset, stderrOffset int64
	streams := shell.ShellObservedStreams{Stdout: recordingReader{offset: &stdoutOffset}, Stderr: recordingReader{offset: &stderrOffset}}
	sources := ProcessSources(func() *shell.ShellObservedStreams { return &streams })
	if read := sources[0].Read(4); read.Text != "stream@4" || read.NextOffset != 5 {
		t.Fatalf("%+v", read)
	}
	if stdoutOffset != 4 || stderrOffset != 0 {
		t.Fatalf("offsets = %d/%d", stdoutOffset, stderrOffset)
	}
	if read := sources[1].Read(9); read.Text != "stream@9" || read.NextOffset != 10 {
		t.Fatalf("%+v", read)
	}
	if stderrOffset != 9 {
		t.Fatalf("stderr offset = %d", stderrOffset)
	}
}

func TestProcessSourcesPassesALossyReadsSpillFileThrough(t *testing.T) {
	streams := shell.ShellObservedStreams{Stdout: lossyReader{}, Stderr: silentReader{}}
	sources := ProcessSources(func() *shell.ShellObservedStreams { return &streams })
	read := sources[0].Read(0)
	if !read.Lossy || read.SpillPath != "/spill/out.log" || read.Text != "tail" {
		t.Fatalf("%+v", read)
	}
}

func TestRingDeltaRendersStdoutChunksInOrderAndEveryStderrChunkInOneTrailingSection(t *testing.T) {
	chunks := []jobs.JobChunk{
		{At: 0, Text: "out-1", Channel: jobs.ChannelStdout},
		{At: 5, Text: "err-1", Channel: jobs.ChannelStderr},
		{At: 10, Text: "out-2\n", Channel: jobs.ChannelStdout},
		{At: 16, Text: "err-2\n", Channel: jobs.ChannelStderr},
	}
	if got, want := RingDelta(chunks), "out-1out-2\n[stderr]\nerr-1err-2\n"; got != want {
		t.Fatalf("%q != %q", got, want)
	}
	if got := RingDelta([]jobs.JobChunk{{Text: "only\n", Channel: jobs.ChannelStdout}}); got != "only\n" {
		t.Fatalf("%q", got)
	}
	if got := RingDelta(nil); got != "" {
		t.Fatalf("%q", got)
	}
}

// killedExecution is a handle that reports a killed status without a signal.
type killedExecution struct{ fakeExecution }

func (k *killedExecution) Status() shell.ShellProcessStatus { return shell.StatusKilled }

// killedBySignalExecution is a handle killed by SIGTERM.
type killedBySignalExecution struct{ fakeExecution }

func (k *killedBySignalExecution) Status() shell.ShellProcessStatus { return shell.StatusKilled }
func (k *killedBySignalExecution) Signal() string                   { return "SIGTERM" }

// recordingReader records the requested offset.
type recordingReader struct{ offset *int64 }

func (r recordingReader) ReadFromByte(fromByte int64) subprocess.OutputRead {
	*r.offset = fromByte
	return subprocess.OutputRead{Text: "stream@" + strconv.FormatInt(fromByte, 10), NextOffset: fromByte + 1}
}

// lossyReader always reports a loss with a spill file.
type lossyReader struct{}

func (lossyReader) ReadFromByte(int64) subprocess.OutputRead {
	return subprocess.OutputRead{Text: "tail", NextOffset: 4, Lossy: true, SpillPath: "/spill/out.log"}
}
