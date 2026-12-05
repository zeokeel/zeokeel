//go:build linux

// Linux halves of DSH packages/subprocess/subprocess-local/src/linux-scope.ts:
// the transient-scope launch for ordinary targets and terminals, the direct
// process signal helper, and the bootstrap invocation this build uses instead
// of DSH's private Node runner entry.

package subprocesslocal

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// ScopeBootstrapSubcommand is the reserved argv[1] under which this executable
// acts as the one-shot Linux scope bootstrap (deviation 2: DSH uses its private
// Node runner entry through the `DSH_SUBPROCESS_RUNNER` environment variable).
const ScopeBootstrapSubcommand = "__subprocess-scope-bootstrap"

// bootstrapInvocation is the bootstrap argv prefix: this executable plus the
// reserved subcommand.
func bootstrapInvocation(internals LinuxScopeInternals) ([]string, bool) {
	if len(internals.BootstrapInvocation) > 0 {
		return append([]string(nil), internals.BootstrapInvocation...), true
	}
	executable, err := os.Executable()
	if err != nil {
		return nil, false
	}
	return []string{executable, ScopeBootstrapSubcommand}, true
}

// bootstrapInvocationAvailable checks the concrete executable path without
// executing a probe mode (DSH runnerInvocationAvailable).
func bootstrapInvocationAvailable(invocation []string) bool {
	if len(invocation) == 0 || invocation[0] == "" {
		return false
	}
	if filepath.IsAbs(invocation[0]) {
		info, err := os.Stat(invocation[0])
		if err != nil || !info.Mode().IsRegular() || !canExecute(invocation[0], info) {
			return false
		}
	}
	return true
}

// linuxDirectProcessAbsent reports process.kill(pid, 0) === ESRCH.
func linuxDirectProcessAbsent(pid int) bool {
	if pid <= 0 {
		return true
	}
	return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}

// scopeBootstrapEnvironment is the environment the scope and its bootstrap see
// before target state is restored: the scrubbed parent environment plus
// SYSTEMD_LOG_TARGET=null so the client stays quiet. Target environment values
// travel in the launch request, so nothing here reaches the target.
func scopeBootstrapEnvironment() map[string]string {
	env := ChildEnv(nil)
	env["SYSTEMD_LOG_TARGET"] = "null"
	return env
}

// pipeFds lists the child-owned pipe endpoints a bootstrap may make blocking.
func pipeFds(spec subprocess.SpawnSpec) []int {
	var fds []int
	if spec.Stdio.Stdin.Kind != subprocess.StdinIgnore {
		fds = append(fds, 0)
	}
	if spec.Stdio.Stdout.Kind != subprocess.OutputInherit {
		fds = append(fds, 1)
	}
	if spec.Stdio.Stderr.Kind != subprocess.OutputInherit {
		fds = append(fds, 2)
	}
	return fds
}

// launchLinuxScope launches one ordinary target inside a transient user scope.
func launchLinuxScope(
	spec subprocess.SpawnSpec,
	targetEnv map[string]string,
	literalArgv LiteralArgvOptions,
	internals LinuxScopeInternals,
) (ManagedProcessLaunch, error) {
	invocation, ok := bootstrapInvocation(internals)
	if !ok {
		return ManagedProcessLaunch{}, errors.New("subprocess-local: the Linux scope bootstrap executable is unavailable")
	}
	request := LinuxLaunchRequest{Cwd: spec.Cwd, Env: targetEnv, PipeFds: pipeFds(spec)}
	if spec.Stdio.Control == "pipe" {
		request.Control = "pipe"
	}
	files, err := CreateLinuxLaunchFiles(request)
	if err != nil {
		return ManagedProcessLaunch{}, err
	}
	startup := newLinuxScopeStartup(files, "subprocess")
	unitBase := unitStem("dsh-subprocess")
	// The launch-request locator is this build's argv stand-in for DSH's
	// private DSH_SUBPROCESS_RUNNER environment selector.
	launchArgv := append(append([]string(nil), invocation...), files.RequestPath)

	cwd, cwdErr := os.Getwd()
	if cwdErr != nil {
		CleanupLinuxLaunchFiles(files)
		return ManagedProcessLaunch{}, cwdErr
	}
	launchEnv := scopeBootstrapEnvironment()
	launch := ManagedProcessLaunch{Direct: newPromise[subprocess.Outcome]()}
	resolved, resolveErr := lookPathIn(internals.systemdRun(), launchEnv, cwd)
	cmd := &exec.Cmd{
		Path: resolved,
		Args: append([]string{internals.systemdRun()}, scopeArgs(unitBase, literalArgv, launchArgv, spec.Argv)...),
		Dir:  cwd,
		Env:  environList(launchEnv),
	}
	if resolveErr != nil {
		cmd.Path = internals.systemdRun()
	}
	var parentEnds, childEnds []io.Closer
	closeAll := func(list []io.Closer) {
		for _, closer := range list {
			_ = closer.Close()
		}
	}
	if spec.Stdio.Stdin.Kind != subprocess.StdinIgnore {
		reader, writer, err := os.Pipe()
		if err != nil {
			closeAll(parentEnds)
			closeAll(childEnds)
			CleanupLinuxLaunchFiles(files)
			return ManagedProcessLaunch{}, err
		}
		cmd.Stdin = reader
		childEnds = append(childEnds, reader)
		parentEnds = append(parentEnds, writer)
		launch.Stdin = writer
	}
	output := func(mode subprocess.OutputMode, inherit *os.File) (io.ReadCloser, *os.File, error) {
		if mode.Kind == subprocess.OutputInherit {
			return nil, inherit, nil
		}
		reader, writer, err := os.Pipe()
		if err != nil {
			return nil, nil, err
		}
		childEnds = append(childEnds, writer)
		parentEnds = append(parentEnds, reader)
		return reader, writer, nil
	}
	var stdoutFile, stderrFile *os.File
	if launch.Stdout, stdoutFile, err = output(spec.Stdio.Stdout, os.Stdout); err != nil {
		closeAll(parentEnds)
		closeAll(childEnds)
		CleanupLinuxLaunchFiles(files)
		return ManagedProcessLaunch{}, err
	}
	if launch.Stderr, stderrFile, err = output(spec.Stdio.Stderr, os.Stderr); err != nil {
		closeAll(parentEnds)
		closeAll(childEnds)
		CleanupLinuxLaunchFiles(files)
		return ManagedProcessLaunch{}, err
	}
	cmd.Stdout, cmd.Stderr = stdoutFile, stderrFile
	if spec.Stdio.Control == "pipe" {
		parent, child, err := controlPair()
		if err != nil {
			closeAll(parentEnds)
			closeAll(childEnds)
			CleanupLinuxLaunchFiles(files)
			return ManagedProcessLaunch{}, err
		}
		cmd.ExtraFiles = make([]*os.File, subprocess.SubprocessControlFD-2)
		cmd.ExtraFiles[subprocess.SubprocessControlFD-3] = child
		childEnds = append(childEnds, child)
		launch.Control = parent
	}
	configureDetached(cmd, "linux")

	startErr := cmd.Start()
	closeAll(childEnds)
	if startErr != nil {
		// Node reports spawn failures asynchronously through `error`; the
		// handle exists and its outcome rejects.
		if launch.Stdin != nil {
			_ = launch.Stdin.Close()
		}
		for _, stream := range []io.ReadCloser{launch.Stdout, launch.Stderr} {
			if stream != nil {
				_ = stream.Close()
			}
		}
		launch.Direct.reject(startErr)
	} else {
		pid := cmd.Process.Pid
		go func() {
			_ = cmd.Wait()
			outcome, resolveErr := startup.ResolveOutcome(outcomeOf(cmd.ProcessState))
			if resolveErr != nil {
				launch.Direct.reject(resolveErr)
				return
			}
			launch.Direct.resolve(outcome)
		}()
		_ = pid
	}
	settled := make(chan struct{})
	go func() {
		<-launch.Direct.done
		close(settled)
	}()
	direct := directRange{
		running: func() bool {
			return cmd.Process != nil && !launch.Direct.settled()
		},
		signal: func(signal subprocess.TerminalSignal) bool {
			return signalScopeChildGroup(cmd, signal)
		},
		settled: settled,
	}
	launch.Owner = newSystemdScopeOwner(unitBase+".scope", startup, direct, internals)
	return launch, nil
}

// signalScopeChildGroup signals the direct process group, then the direct
// process, reporting whether the signal was submitted (or the PID is absent).
func signalScopeChildGroup(cmd *exec.Cmd, signal subprocess.TerminalSignal) bool {
	if cmd.Process == nil {
		return true
	}
	pid := cmd.Process.Pid
	groupSignalled := false
	func() {
		defer func() { _ = recover() }()
		groupSignalled = signalGroup(pid, signal) == nil
	}()
	if groupSignalled && signal == subprocess.SIGTERM {
		return true
	}
	// Group success can reflect another member; joining direct exit requires
	// its own SIGKILL submission.
	return signalLinuxDirectProcess(pid, func() bool {
		sendErr := func() (err error) {
			defer func() {
				if recovered := recover(); recovered != nil {
					err = errors.New("signal failed")
				}
			}()
			return cmd.Process.Signal(unixSignal(signal))
		}()
		return sendErr == nil
	})
}

// prepareLinuxTerminalScope prepares one Linux PTY scope using the same launch
// request and bootstrap core as an ordinary launch.
func prepareLinuxTerminalScope(
	spec subprocess.TerminalSpawnSpec,
	targetEnv map[string]string,
	literalArgv LiteralArgvOptions,
	internals LinuxScopeInternals,
) (*LinuxTerminalScopeLaunch, error) {
	invocation, ok := bootstrapInvocation(internals)
	if !ok {
		return nil, errors.New("subprocess-local: the Linux scope bootstrap executable is unavailable")
	}
	files, err := CreateLinuxLaunchFiles(LinuxLaunchRequest{Cwd: spec.Cwd, Env: targetEnv})
	if err != nil {
		return nil, err
	}
	startup := newLinuxScopeStartup(files, "terminal")
	unitBase := unitStem("dsh-terminal")
	cwd, cwdErr := os.Getwd()
	if cwdErr != nil {
		CleanupLinuxLaunchFiles(files)
		return nil, cwdErr
	}
	return &LinuxTerminalScopeLaunch{
		Command: internals.systemdRun(),
		Args:    scopeArgs(unitBase, literalArgv, append(append([]string(nil), invocation...), files.RequestPath), spec.Argv),
		Cwd:     cwd,
		Env:     scopeBootstrapEnvironment(),
		BindOwner: func(direct directRange) BoundProcessOwner {
			return newSystemdScopeOwner(unitBase+".scope", startup, direct, internals)
		},
		ResolveOutcome: startup.ResolveOutcome,
		Cleanup:        func() { CleanupLinuxLaunchFiles(files) },
	}, nil
}
