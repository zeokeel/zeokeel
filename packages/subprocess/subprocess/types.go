// Port of DSH packages/subprocess/subprocess/src/types.ts.
//
// Vocabulary for the subprocess Service Definition: fully-specified spawn
// requests with Node-shaped per-stream stdio modes, bounded collected output
// with spill recovery, raw piped streams, and managed-range termination.
// Command defaulting, shell semantics, protocol framing, and presentation
// belong to consumers such as the bash executor seam.

package subprocess

import (
	"context"
	"io"
)

// DshEnvPrefix is the namespace prefix reserved for DeepSeek
// Harness-managed child environment facts.
const DshEnvPrefix = "DSH_"

// ZoekeelEnvPrefix is this port's namespace for the same managed child
// environment facts (HANDOFF §7 D15 renames non-home `DSH_*` to `ZEOKEEL_*`).
// DSH strips only `DSH_*`; a harness child here must not inherit the renamed
// facts either, so both prefixes are scrubbed.
const ZoekeelEnvPrefix = "ZEOKEEL_"

// CollectedOutput is one captured stream: the (possibly truncated) text plus
// recovery info.
type CollectedOutput struct {
	// Text is the collected text — the TAIL of the stream when truncated.
	Text string `json:"text"`
	// Truncated is true when bytes were dropped from Text.
	Truncated bool `json:"truncated"`
	// SpillPath names a file holding the COMPLETE stream, when truncated and available.
	SpillPath string `json:"spillPath,omitempty"`
}

// StdinKind discriminates SubprocessStdinMode.
type StdinKind string

// stdin dispositions: "ignore" leaves fd 0 on the null device; "pipe"
// exposes Handle.Stdin for the caller's ongoing protocol writes; "data"
// writes the bytes and closes (the batch shape, DSH `{ data }`).
const (
	StdinIgnore StdinKind = "ignore"
	StdinPipe   StdinKind = "pipe"
	StdinData   StdinKind = "data"
)

// StdinMode is the stdin disposition (DSH `SubprocessStdinMode`).
type StdinMode struct {
	Kind StdinKind
	// Data is written and closed when Kind is StdinData.
	Data string
}

// Spill is the full-stream spill file of a Collect (DSH `spill`).
type Spill struct {
	// MaxBytes is the whole-stream byte cap; a larger stream discards its
	// now-incomplete spill.
	MaxBytes int64
}

// Collect is bounded in-memory collection for one output stream, with an
// optional full-stream spill file (DSH `SubprocessCollect`). A nil Spill
// keeps only the in-memory tail.
type Collect struct {
	// MaxBytes is the in-memory cap in bytes; overflow keeps the TAIL.
	MaxBytes int64
	// Spill is the full-stream spill file; nil disables spilling entirely.
	Spill *Spill
}

// OutputKind discriminates SubprocessOutputMode.
type OutputKind string

// stdout/stderr dispositions: "pipe" exposes the raw reader; "inherit" passes
// the parent's descriptor through; "collect" buffers boundedly with
// offset-based reads.
const (
	OutputPipe    OutputKind = "pipe"
	OutputInherit OutputKind = "inherit"
	OutputCollect OutputKind = "collect"
)

// OutputMode is the stdout/stderr disposition (DSH `SubprocessOutputMode`).
type OutputMode struct {
	Kind OutputKind
	// Collect is required when Kind is OutputCollect.
	Collect *Collect
}

// Pipe is the 'pipe' output disposition.
func Pipe() OutputMode { return OutputMode{Kind: OutputPipe} }

// Inherit is the 'inherit' output disposition.
func Inherit() OutputMode { return OutputMode{Kind: OutputInherit} }

// Collected is a collect-mode output disposition.
func Collected(collect Collect) OutputMode {
	return OutputMode{Kind: OutputCollect, Collect: &collect}
}

// IsCollect reports whether the mode collects (DSH: a SubprocessCollect object).
func (m OutputMode) IsCollect() bool { return m.Kind == OutputCollect && m.Collect != nil }

// Stdio holds per-stream stdio dispositions, all explicit — this seam applies
// no defaults.
type Stdio struct {
	Stdin  StdinMode
	Stdout OutputMode
	Stderr OutputMode
	// Control requests a separate byte-mode duplex channel ("pipe"); ""
	// creates none.
	Control string
}

// SpawnSpec is a fully-specified spawn request (DSH `SubprocessSpawnSpec`).
// This seam applies no defaults.
type SpawnSpec struct {
	// Argv is the executable and arguments; Argv[0] is the program. Never
	// shell-interpreted here.
	Argv []string
	// Cwd is the working directory for the child.
	Cwd string
	// Stdio holds the per-stream stdio dispositions.
	Stdio Stdio
	// GraceMs is a positive finite grace period in milliseconds, no greater
	// than MAX_TIMER_DELAY_MS, available to the provider's termination
	// procedure and used for draining still-open collected pipes after the
	// process exits.
	GraceMs float64
	// Signal starts the terminate escalation on the managed range when it is
	// cancelled (DSH AbortSignal; the reason is context.Cause). Nil means no
	// cancellation.
	Signal context.Context
	// Env holds explicit environment entries merged onto the implementation's
	// scrubbed parent base. A non-nil value is a deliberate caller opt-in; a
	// nil value is a tombstone that removes an ordinary ambient entry.
	Env map[string]*string
}

// Outcome is the exit facts of one closed process — Node's `close`-event
// vocabulary. It carries no timeout classification and no output.
type Outcome struct {
	// ExitCode is nil when the process died from a signal.
	ExitCode *int `json:"exitCode"`
	// Signal is the terminating signal name (e.g. "SIGTERM"); "" on normal exit.
	Signal string `json:"signal,omitempty"`
}

// OutputRead is one incremental OutputReader read.
type OutputRead struct {
	// Text is the stream text from the requested offset (the whole retained
	// tail when lossy).
	Text string `json:"text"`
	// NextOffset is the whole-stream offset to resume from.
	NextOffset int64 `json:"nextOffset"`
	// Lossy is true when the requested offset slid out of the in-memory tail window.
	Lossy bool `json:"lossy"`
	// SpillPath is the full-stream spill file, when one was created and remains intact.
	SpillPath string `json:"spillPath,omitempty"`
}

// OutputReader is cursor-free incremental access to one collected output
// stream. Offsets are whole-stream byte coordinates owned by the caller.
type OutputReader interface {
	// ReadFromByte reads everything captured since fromByte (DSH `readFrom`;
	// renamed because `ReadFrom` is io.ReaderFrom's method name).
	ReadFromByte(fromByte int64) OutputRead
}

// CollectedOutputs are the offset-based readers for collect-mode streams.
type CollectedOutputs struct {
	// Stdout is present iff stdout is collected.
	Stdout OutputReader
	// Stderr is present iff stderr is collected.
	Stderr OutputReader
}

// Handle is a live subprocess and its provider-managed process range.
// Collected output remains readable after exit; piped streams belong to the
// caller.
type Handle interface {
	// Stdin is the child's stdin, non-nil iff spawned with StdinPipe.
	Stdin() io.WriteCloser
	// Stdout is the child's raw stdout, non-nil iff spawned with OutputPipe.
	Stdout() io.ReadCloser
	// Stderr is the child's raw stderr, non-nil iff spawned with OutputPipe.
	Stderr() io.ReadCloser
	// Control is the separate caller-owned byte channel when requested.
	Control() io.ReadWriteCloser
	// Collected returns the offset-based readers for collect-mode streams.
	Collected() CollectedOutputs
	// Done blocks until the spawned command's exit facts; it returns an
	// error for spawn or provider failures (DSH `done`).
	Done() (Outcome, error)
	// Settled is closed once Done would return without blocking.
	Settled() <-chan struct{}
	// Terminate begins the provider's documented termination procedure on
	// the managed range. Idempotent and a no-op once that range is gone.
	Terminate()
	// WaitForExit waits until the same managed range is empty. A nil ctx
	// waits without bound; it returns false when ctx ended first and an
	// error when the provider can no longer observe its managed range.
	WaitForExit(ctx context.Context) (bool, error)
}

// TerminalSignal is one signal supported by the terminal-process primitive.
type TerminalSignal string

// Supported terminal signals (member-identical to dsh-terminal's TerminalSignal).
const (
	SIGINT  TerminalSignal = "SIGINT"
	SIGTERM TerminalSignal = "SIGTERM"
	SIGKILL TerminalSignal = "SIGKILL"
	SIGTSTP TerminalSignal = "SIGTSTP"
	SIGHUP  TerminalSignal = "SIGHUP"
)

// TerminalEnvironment holds shell-selection facts from the provider's
// execution environment.
type TerminalEnvironment struct {
	// Platform is "posix" or "windows".
	Platform string `json:"platform"`
	// DefaultShell is the login or environment-selected shell, when resolvable.
	DefaultShell string `json:"defaultShell,omitempty"`
}

// TerminalSpawnSpec is a fully specified terminal-process spawn.
type TerminalSpawnSpec struct {
	Argv []string
	Cwd  string
	// Env is explicit environment layered after the provider's ambient scrub.
	Env  map[string]string
	Rows int
	Cols int
	// TerminalType is advertised to the child through TERM.
	TerminalType string
	// ShellActivity requests supported interactive-shell lifecycle observation.
	ShellActivity bool
	// GraceMs is the TERM-to-KILL cleanup grace for the complete session.
	GraceMs float64
	// Signal cancels terminal allocation; a published handle owns its later lifetime.
	Signal context.Context
}

// TerminalForeground is the current foreground process-group facts.
type TerminalForeground struct {
	ProcessGroupID int  `json:"processGroupId"`
	InputWaiting   bool `json:"inputWaiting"`
}

// TerminalActivity is the provider observation of shell lifecycle.
type TerminalActivity struct {
	// State is "idle", "busy" or "unknown".
	State string `json:"state"`
	// Revision changes with input, shell transitions, and changed observations.
	Revision int `json:"revision"`
}

// TerminalHandle is one live terminal process and its owned OS session.
type TerminalHandle interface {
	// Pid is the top-level terminal process id.
	Pid() int
	// Output is UTF-8 terminal output in delivery order; it reaches EOF after
	// queued output when the terminal exits.
	Output() io.Reader
	// Done blocks until the top-level process exits.
	Done() (Outcome, error)
	// Settled is closed once Done would return without blocking.
	Settled() <-chan struct{}
	// Write writes text to the terminal input without newline conversion.
	Write(data string) error
	// Resize changes the terminal dimensions.
	Resize(cols, rows int) error
	// InspectForeground returns the foreground group, nil when unresolvable.
	InspectForeground() (*TerminalForeground, error)
	// InspectActivity observes command activity.
	InspectActivity() (TerminalActivity, error)
	// SignalForeground delivers a signal to the foreground group and returns its id.
	SignalForeground(signal TerminalSignal) (int, error)
	// Terminate idempotently terminates every observable session member and
	// awaits quiescence.
	Terminate() error
}

// Str returns a pointer to value, for SpawnSpec.Env entries.
func Str(value string) *string { return &value }
