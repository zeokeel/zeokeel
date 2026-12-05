// Port of the `executeArgv` half of DSH packages/shell/bash-local/src/index.ts
// (mirrored call-for-call by dsh-pwsh-local, which reuses this engine in Go).

package bashlocal

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/zeokeel/zeokeel/packages/shell/shell"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

// Budgets are the per-spawn budgets an executor supplies to ctx.subprocess.
type Budgets struct {
	MaxOutputBytes float64
	MaxSpillBytes  float64
	GraceMs        float64
}

// Engine is the shared execution mechanics of the local shell executors.
type Engine struct {
	// Prefix names the executor in diagnostics (`bash-local`).
	Prefix string
	// Subprocess returns the mounted ctx.subprocess.
	Subprocess func() (subprocess.Runtime, bool)
	// Budgets returns the live budgets.
	Budgets func() Budgets
	// EnvOverrides are merged first into every spawn's explicit env.
	EnvOverrides map[string]string
	// OnProcessDone is the settlement hook for subclasses that attach
	// execution facts to a process (DSH protected `onProcessDone`); it runs
	// after exit facts or provider-failure output are stamped and before
	// Done closes. nil is the empty base implementation.
	OnProcessDone func(proc *Execution, stderr string, providerRejected bool, providerErr error)
}

// Prepare produces the argv using the execution cancellation signal.
type Prepare func(signal context.Context) ([]string, error)

// emptyReader serves no output.
type emptyReader struct{}

func (emptyReader) ReadFromByte(int64) subprocess.OutputRead {
	return subprocess.OutputRead{}
}

// Execution is the live handle ExecuteArgv returns (shell.ShellExecution).
type Execution struct {
	mu       sync.Mutex
	status   shell.ShellProcessStatus
	exitCode *int
	signal   string
	sandbox  *shell.ShellSandboxInfo
	done     chan struct{}

	running   subprocess.Handle
	collected struct{ stdout, stderr subprocess.OutputReader }
	observed  shell.ShellObservedStreams

	providerFailure         *providerFailure
	providerFailureReported bool
	stdoutOffset            int64
	stderrOffset            int64

	classify   func() (timedOut, aborted bool)
	timeoutMs  float64
	resultOnce sync.Once
	result     shell.ShellRunResult
	resultErr  error
}

type providerFailure struct {
	err  error
	note string
}

var _ shell.ShellExecution = (*Execution)(nil)

// Status implements shell.ShellProcess.
func (e *Execution) Status() shell.ShellProcessStatus {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.status
}

// ExitCode implements shell.ShellProcess.
func (e *Execution) ExitCode() *int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.exitCode
}

// Signal implements shell.ShellProcess.
func (e *Execution) Signal() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.signal
}

// Done implements shell.ShellProcess.
func (e *Execution) Done() <-chan struct{} { return e.done }

// Sandbox implements shell.ShellProcess.
func (e *Execution) Sandbox() *shell.ShellSandboxInfo {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.sandbox
}

// SetSandbox stamps sandbox facts (for sandboxing subclasses' hooks).
func (e *Execution) SetSandbox(info *shell.ShellSandboxInfo) {
	e.mu.Lock()
	e.sandbox = info
	e.mu.Unlock()
}

// Observed implements shell.ShellProcess.
func (e *Execution) Observed() shell.ShellObservedStreams { return e.observed }

// observedStderr serves the provider-failure note as the whole stream once
// the provider rejected.
type observedStderr struct{ e *Execution }

func (o observedStderr) ReadFromByte(fromByte int64) subprocess.OutputRead {
	o.e.mu.Lock()
	failure := o.e.providerFailure
	o.e.mu.Unlock()
	if failure == nil {
		return o.e.collected.stderr.ReadFromByte(fromByte)
	}
	note := []byte(failure.note)
	start := min(fromByte, int64(len(note)))
	return subprocess.OutputRead{Text: string(note[start:]), NextOffset: int64(len(note))}
}

// ReadOutput implements shell.ShellProcess.
func (e *Execution) ReadOutput() shell.ShellProcessRead {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := e.collected.stdout.ReadFromByte(e.stdoutOffset)
	errRead := e.collected.stderr.ReadFromByte(e.stderrOffset)
	e.stdoutOffset = out.NextOffset
	e.stderrOffset = errRead.NextOffset
	failure := ""
	if e.providerFailure != nil && !e.providerFailureReported {
		e.providerFailureReported = true
		failure = e.providerFailure.note
	}
	failureSeparator := ""
	if errRead.Text != "" && !strings.HasSuffix(errRead.Text, "\n") {
		failureSeparator = "\n"
	}
	errText := errRead.Text
	if failure != "" {
		errText += failureSeparator + failure
	}
	separator := ""
	if out.Text != "" && !strings.HasSuffix(out.Text, "\n") {
		separator = "\n"
	}
	delta := out.Text
	if errText != "" {
		delta += separator + "[stderr]\n" + errText
	}
	return shell.ShellProcessRead{
		Delta:           delta,
		Lossy:           out.Lossy || errRead.Lossy,
		StdoutSpillPath: out.SpillPath,
		StderrSpillPath: errRead.SpillPath,
	}
}

// Kill implements shell.ShellProcess.
func (e *Execution) Kill() bool {
	e.mu.Lock()
	if e.status != shell.StatusRunning {
		e.mu.Unlock()
		return false
	}
	e.status = shell.StatusKilled
	// Record the terminating signal this request sends (SIGTERM, the
	// provider's terminate signal). A provider that rejects its wait instead of
	// resolving an outcome after termination cannot report the signal back, so
	// the requested one is the only evidence left; without it a killed job/read
	// renders "killed before exit" instead of DSH's "signal: SIGTERM".
	if e.signal == "" {
		e.signal = string(subprocess.SIGTERM)
	}
	running := e.running
	e.mu.Unlock()
	if running != nil {
		running.Terminate()
	}
	return true
}

// Result implements shell.ShellExecution: settles when the process closes;
// memoized.
func (e *Execution) Result() (shell.ShellRunResult, error) {
	e.resultOnce.Do(func() {
		<-e.done
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.providerFailure != nil {
			e.resultErr = e.providerFailure.err
			return
		}
		timedOut, aborted := e.classify()
		e.result = shell.ShellRunResult{
			ExitCode:  e.exitCode,
			Signal:    e.signal,
			TimedOut:  timedOut,
			Aborted:   aborted,
			TimeoutMs: e.timeoutMs,
			Stdout:    finalOutput(e.collected.stdout),
			Stderr:    finalOutput(e.collected.stderr),
		}
	})
	return e.result, e.resultErr
}

// finalOutput projects a settled collect-mode reader into CollectedOutput.
func finalOutput(reader subprocess.OutputReader) shell.CollectedOutput {
	read := reader.ReadFromByte(0)
	return shell.CollectedOutput{Text: read.Text, Truncated: read.Lossy, SpillPath: read.SpillPath}
}

// spawnSpec maps one resolved spec plus argv onto a fully-specified spawn.
func (g *Engine) spawnSpec(spec shell.ShellExecSpec, argv []string, signal context.Context) subprocess.SpawnSpec {
	budgets := g.Budgets()
	collect := func(maxBytes float64) subprocess.OutputMode {
		return subprocess.Collected(subprocess.Collect{MaxBytes: int64(maxBytes), Spill: &subprocess.Spill{MaxBytes: int64(budgets.MaxSpillBytes)}})
	}
	stdin := subprocess.StdinMode{Kind: subprocess.StdinIgnore}
	if spec.Stdin != nil {
		stdin = subprocess.StdinMode{Kind: subprocess.StdinData, Data: *spec.Stdin}
	}
	// One explicit env map, layered so the trusted dshEnv snapshot beats both
	// the caller's env and the terminal overrides.
	env := map[string]*string{}
	for _, layer := range []map[string]string{g.EnvOverrides, spec.Env, spec.DshEnv} {
		for k, v := range layer {
			env[k] = subprocess.Str(v)
		}
	}
	return subprocess.SpawnSpec{
		Argv: append([]string{}, argv...),
		Cwd:  spec.Workdir,
		Stdio: subprocess.Stdio{
			Stdin:  stdin,
			Stdout: collect(spec.StdoutMaxBytes),
			Stderr: collect(budgets.MaxOutputBytes),
		},
		GraceMs: budgets.GraceMs,
		Signal:  signal,
		Env:     env,
	}
}

// ExecuteArgv executes an explicit argv (or the argv prepare produces under
// the execution cancellation signal) with this executor's lifecycle,
// environment, output, deadline, and cancellation semantics. onStarted
// installs provider facts synchronously before the handle can settle. A
// spawn rejection settles the handle as killed while Result carries the
// same failure.
func (g *Engine) ExecuteArgv(spec shell.ShellExecSpec, argv []string, prepare Prepare, onStarted func(*Execution)) (*Execution, error) {
	var spawnSignal context.Context
	var classify func() (bool, bool)
	disarm := func() {}
	if spec.OnExpiry == shell.ExpiryKill {
		d, err := timeout.NewDeadline(spec.Signal, spec.TimeoutMs, "BASH_TIMEOUT")
		if err != nil {
			return nil, err
		}
		spawnSignal = d.Signal
		classify = func() (bool, bool) {
			timedOut := timeout.TimeoutOf(d.Signal, "BASH_TIMEOUT") != nil
			return timedOut, d.Signal.Err() != nil && !timedOut
		}
		disarm = d.Dispose
	} else {
		spawnSignal = spec.Signal
		classify = func() (bool, bool) { return false, spec.Signal != nil && spec.Signal.Err() != nil }
	}

	preparationTimedOut := false
	if prepare != nil {
		signal := spawnSignal
		if signal == nil {
			signal = context.Background()
		}
		type prepared struct {
			argv []string
			err  error
		}
		result := make(chan prepared, 1)
		go func() {
			if signal.Err() != nil {
				result <- prepared{err: context.Cause(signal)}
				return
			}
			a, err := prepare(signal)
			result <- prepared{a, err}
		}()
		var err error
		select {
		case r := <-result:
			argv, err = r.argv, r.err
			if err == nil && signal.Err() != nil {
				err = context.Cause(signal)
			}
		case <-signal.Done():
			err = context.Cause(signal)
		}
		if err != nil {
			if timedOut, _ := classify(); !timedOut {
				disarm()
				return nil, err
			}
			preparationTimedOut = true
		}
	}

	var running subprocess.Handle
	var syncSpawnErr error
	if !preparationTimedOut {
		runtime, ok := g.Subprocess()
		if !ok {
			syncSpawnErr = errors.New(g.Prefix + `: service "subprocess" is not available`)
		} else {
			running, syncSpawnErr = runtime.Spawn(g.spawnSpec(spec, argv, spawnSignal))
		}
	}
	proc := &Execution{status: shell.StatusRunning, done: make(chan struct{}), classify: classify, timeoutMs: spec.TimeoutMs}
	proc.collected.stdout, proc.collected.stderr = emptyReader{}, emptyReader{}
	if running != nil {
		collected := running.Collected()
		if collected.Stdout == nil || collected.Stderr == nil {
			return nil, errors.New(g.Prefix + ": subprocess implementation dropped a requested collect stream")
		}
		proc.running = running
		proc.collected.stdout, proc.collected.stderr = collected.Stdout, collected.Stderr
	}
	proc.observed = shell.ShellObservedStreams{Stdout: proc.collected.stdout, Stderr: observedStderr{proc}}

	// onStarted installs provider facts before the handle can settle.
	if !preparationTimedOut && onStarted != nil {
		onStarted(proc)
	}
	go func() {
		var outcome subprocess.Outcome
		var err error
		switch {
		case preparationTimedOut:
		case running == nil:
			err = syncSpawnErr
		default:
			outcome, err = running.Done()
		}
		aborted := spawnSignal != nil && spawnSignal.Err() != nil
		proc.mu.Lock()
		if err == nil {
			// Any signal termination is killed, including a command signaling itself.
			if proc.status == shell.StatusRunning {
				if aborted || outcome.Signal != "" {
					proc.status = shell.StatusKilled
				} else {
					proc.status = shell.StatusCompleted
				}
			}
			proc.exitCode, proc.signal = outcome.ExitCode, outcome.Signal
			proc.mu.Unlock()
			g.onProcessDone(proc, proc.collected.stderr.ReadFromByte(0).Text, false, nil)
		} else if running != nil && (proc.status == shell.StatusKilled || aborted) {
			// A rejection following this execution's own termination reports
			// its terminal outcome, not a provider failure.
			proc.status = shell.StatusKilled
			proc.mu.Unlock()
			g.onProcessDone(proc, proc.collected.stderr.ReadFromByte(0).Text, false, nil)
		} else {
			proc.status = shell.StatusKilled
			detail := errorDetail(err)
			proc.providerFailure = &providerFailure{err: err, note: "subprocess failed before reporting an outcome: " + detail}
			note := proc.providerFailure.note
			proc.mu.Unlock()
			g.onProcessDone(proc, note, true, err)
		}
		disarm()
		close(proc.done)
	}()
	return proc, nil
}

func (g *Engine) onProcessDone(proc *Execution, stderr string, rejected bool, err error) {
	if g.OnProcessDone != nil {
		g.OnProcessDone(proc, stderr, rejected, err)
	}
}

// errorDetail is JS String(error): `<Name>: <message>`, keeping the fallback
// when formatting itself panics.
func errorDetail(err error) (detail string) {
	detail = "unprintable provider failure"
	defer func() { _ = recover() }()
	if err == nil {
		return "undefined"
	}
	name := "Error"
	if named, ok := err.(interface{ ErrorName() string }); ok {
		name = named.ErrorName()
	}
	return fmt.Sprintf("%s: %s", name, err.Error())
}
