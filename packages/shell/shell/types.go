// Port of DSH packages/shell/shell/src/types.ts.
//
// Execution types for the bash executor seam. The managed-environment and
// captured-output vocabulary is owned by the subprocess seam and re-exported
// here so bash consumers keep one import root.

package shell

import (
	"context"

	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// DSH_ENV_PREFIX re-exports the subprocess seam's managed-namespace prefix.
const DSH_ENV_PREFIX = subprocess.DshEnvPrefix

// CollectedOutput re-exports the subprocess seam's captured stream.
type CollectedOutput = subprocess.CollectedOutput

// DshEnvironment is the trusted `DSH_*` variables for one execution.
type DshEnvironment = map[string]string

// ShellObservedStreams are non-consuming offset readers over a background
// process's captured streams.
type ShellObservedStreams struct {
	Stdout subprocess.OutputReader
	Stderr subprocess.OutputReader
}

// ShellSandboxInfo is the sandbox facts for one run, present iff a
// sandboxing executor handled it.
type ShellSandboxInfo struct {
	// Mode is the mode the command actually ran under.
	Mode sandbox.SandboxMode `json:"mode"`
	// Denied reports whether the sandbox denied a file operation.
	Denied bool `json:"denied"`
	// Enforcement is how completely the selected runner enforced the mode.
	Enforcement sandbox.SandboxEnforcement `json:"enforcement,omitempty"`
	// RunnerFailed reports whether the sandbox runner failed before the command could run.
	RunnerFailed *bool `json:"runnerFailed,omitempty"`
}

// ShellExpiryPolicy is `kill` (the default) or `none`.
type ShellExpiryPolicy = string

// Expiry policies.
const (
	ExpiryKill ShellExpiryPolicy = "kill"
	ExpiryNone ShellExpiryPolicy = "none"
)

// ShellExecRequest is a caller's execution REQUEST; nil/zero optional fields
// are filled by ShellExecutor.Resolve.
type ShellExecRequest struct {
	Command string
	// Workdir overrides the working directory (nil: implementation-configured).
	Workdir *string
	// TimeoutMs overrides the timeout (implementations cap it).
	TimeoutMs *float64
	// OnExpiry is the deadline policy ("" means `kill`).
	OnExpiry ShellExpiryPolicy
	// StdoutMaxBytes is the foreground stdout capture budget (nil: executor default).
	StdoutMaxBytes *float64
	// Signal is the abort signal (DSH AbortSignal); nil means none.
	Signal context.Context
	// Stdin is written to the command's stdin, then closed; nil leaves it empty.
	Stdin *string
	// Env holds ordinary environment entries merged after the credential scrub.
	Env map[string]string
	// DshEnv holds harness-owned `DSH_*` variables, merged last.
	DshEnv DshEnvironment
	// SandboxPolicy is the fully resolved per-call sandbox policy.
	SandboxPolicy *sandbox.SandboxExecutionPolicy
}

// ShellExecSpec is a resolved execution spec.
type ShellExecSpec struct {
	Command        string
	Workdir        string
	TimeoutMs      float64
	OnExpiry       ShellExpiryPolicy
	StdoutMaxBytes float64
	Signal         context.Context
	Stdin          *string
	Env            map[string]string
	DshEnv         DshEnvironment
	SandboxPolicy  *sandbox.SandboxExecutionPolicy
}

// ShellRunResult is the outcome of a foreground run.
type ShellRunResult struct {
	// ExitCode is nil when preparation expired or the process died from a signal.
	ExitCode *int `json:"exitCode"`
	// Signal is the terminating signal, "" when none (DSH null).
	Signal string `json:"signal"`
	// TimedOut is true when the executor's own timeout was the FIRST cause.
	TimedOut bool `json:"timedOut"`
	// Aborted is true when the caller's signal was the FIRST cause.
	Aborted bool `json:"aborted"`
	// TimeoutMs is the effective timeout applied to this run.
	TimeoutMs float64         `json:"timeoutMs"`
	Stdout    CollectedOutput `json:"stdout"`
	Stderr    CollectedOutput `json:"stderr"`
	// Sandbox holds sandbox execution facts, nil for an unsandboxed executor.
	Sandbox *ShellSandboxInfo `json:"sandbox,omitempty"`
}

// ShellProcessStatus is `running`, `completed`, or `killed`.
type ShellProcessStatus = string

// Process statuses.
const (
	StatusRunning   ShellProcessStatus = "running"
	StatusCompleted ShellProcessStatus = "completed"
	StatusKilled    ShellProcessStatus = "killed"
)

// ShellProcessRead is one incremental ReadOutput read.
type ShellProcessRead struct {
	Delta           string `json:"delta"`
	Lossy           bool   `json:"lossy"`
	StdoutSpillPath string `json:"stdoutSpillPath,omitempty"`
	StderrSpillPath string `json:"stderrSpillPath,omitempty"`
}

// ShellProcess is a background process handle.
type ShellProcess interface {
	// Status is the process lifecycle state.
	Status() ShellProcessStatus
	// ExitCode is the exit code once finished (nil when killed by signal / running).
	ExitCode() *int
	// Signal is the terminating signal name, "" when none.
	Signal() string
	// Done is closed when the underlying process settles (DSH `done`, never rejects).
	Done() <-chan struct{}
	// Sandbox is the sandbox facts, stamped once a confined process settles.
	Sandbox() *ShellSandboxInfo
	// ReadOutput reads output produced since the previous read (consuming).
	ReadOutput() ShellProcessRead
	// Observed returns the non-consuming offset readers.
	Observed() ShellObservedStreams
	// Kill terminates the provider-managed range; false when already finished.
	Kill() bool
}

// ShellExecution is the one execution handle Execute returns.
type ShellExecution interface {
	ShellProcess
	// Result blocks for the foreground projection; it fails only for
	// infrastructure failures.
	Result() (ShellRunResult, error)
}
