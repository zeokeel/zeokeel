//go:build windows

// Port of DSH packages/subprocess/subprocess-local/src/windows-job.ts.
//
// DEVIATION (PARITY.md): DSH launches a private Node runner that owns the
// kill-on-close Job and relays the target's result over IPC; Go creates the
// suspended target, assigns the Job, and resumes it in-process through
// win32-process, so the runner protocol (runner-protocol.ts, spawn-runner.ts)
// has no counterpart.

package subprocesslocal

import (
	"crypto/rand"
	"encoding/hex"
	"io"
	"os"
	"os/exec"
	"sync"

	"golang.org/x/sys/windows"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	win32process "github.com/zeokeel/zeokeel/packages/subprocess/win32-process"
)

// probeWindowsJob re-checks the current Job capability for every spawn.
func probeWindowsJob() bool { return win32process.ProbeCurrentTokenJobSupport() == nil }

type windowsJobOwner struct {
	job         windows.Handle
	mu          sync.Mutex
	terminated  bool
	closed      bool
	observation *promise[struct{}]
}

func (o *windowsJobOwner) Signal(subprocess.TerminalSignal, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.terminated || o.closed {
		return
	}
	o.terminated = true
	_ = win32process.TerminateJob(o.job, 1)
}

func (o *windowsJobOwner) WaitForExit() error {
	o.mu.Lock()
	if o.observation == nil {
		observation := newPromise[struct{}]()
		o.observation = observation
		go func() {
			for {
				o.mu.Lock()
				if o.closed {
					o.mu.Unlock()
					observation.resolve(struct{}{})
					return
				}
				empty, err := win32process.IsJobEmpty(o.job)
				o.mu.Unlock()
				if err != nil {
					observation.reject(subprocess.NewSubprocessError(
						"subprocess-local: Windows Job runner exited before proving its managed range empty",
						subprocess.CodeRunnerFailed, err))
					return
				}
				if empty {
					observation.resolve(struct{}{})
					return
				}
				sleepTick()
			}
		}()
	}
	observation := o.observation
	o.mu.Unlock()
	_, err := observation.wait()
	return err
}

func (o *windowsJobOwner) InspectTaskCount() (int, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return 0, false
	}
	count, err := win32process.JobActiveProcesses(o.job)
	return int(count), err == nil
}

func (o *windowsJobOwner) TerminateForHostExit() {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.closed {
		_ = win32process.TerminateJob(o.job, 1)
	}
}

func (o *windowsJobOwner) Cleanup() {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.closed {
		o.closed = true
		_ = windows.CloseHandle(o.job)
	}
}

func inheritablePipe() (read, write windows.Handle, err error) {
	err = windows.CreatePipe(&read, &write, nil, 0)
	return
}

// duplexPipe is the 'overlapped' control slot: a byte-mode duplex named pipe.
func duplexPipe() (server, client windows.Handle, err error) {
	suffix := make([]byte, 8)
	_, _ = rand.Read(suffix)
	name, _ := windows.UTF16PtrFromString(`\\.\pipe\dsh-subprocess-control-` + hex.EncodeToString(suffix))
	server, err = windows.CreateNamedPipe(name, windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_FIRST_PIPE_INSTANCE,
		windows.PIPE_TYPE_BYTE|windows.PIPE_READMODE_BYTE|windows.PIPE_WAIT, 1, 64*1024, 64*1024, 0, nil)
	if err != nil {
		return 0, 0, err
	}
	client, err = windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		_ = windows.CloseHandle(server)
		return 0, 0, err
	}
	return server, client, nil
}

// launchWindowsJob launches one target inside a kill-on-close Job.
func launchWindowsJob(spec subprocess.SpawnSpec, targetEnv map[string]string) (ManagedProcessLaunch, error) {
	direct := newPromise[subprocess.Outcome]()
	launch := ManagedProcessLaunch{Direct: direct}
	var childEnds []windows.Handle
	var parentFiles []io.Closer
	fail := func(err error) (ManagedProcessLaunch, error) {
		for _, handle := range childEnds {
			_ = windows.CloseHandle(handle)
		}
		for _, file := range parentFiles {
			_ = file.Close()
		}
		return ManagedProcessLaunch{}, err
	}
	var stdio win32process.ProcessStandardHandles
	if spec.Stdio.Stdin.Kind == subprocess.StdinIgnore {
		nul, _ := windows.UTF16PtrFromString("NUL")
		handle, err := windows.CreateFile(nul, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
		if err != nil {
			return fail(err)
		}
		childEnds = append(childEnds, handle)
		stdio.Stdin = handle
	} else {
		read, write, err := inheritablePipe()
		if err != nil {
			return fail(err)
		}
		childEnds = append(childEnds, read)
		file := os.NewFile(uintptr(write), "stdin")
		parentFiles = append(parentFiles, file)
		stdio.Stdin, launch.Stdin = read, file
	}
	output := func(mode subprocess.OutputMode, selector uint32, label string) (windows.Handle, io.ReadCloser, error) {
		if mode.Kind == subprocess.OutputInherit {
			handle, err := windows.GetStdHandle(selector)
			return handle, nil, err
		}
		read, write, err := inheritablePipe()
		if err != nil {
			return 0, nil, err
		}
		childEnds = append(childEnds, write)
		file := os.NewFile(uintptr(read), label)
		parentFiles = append(parentFiles, file)
		return write, file, nil
	}
	var err error
	if stdio.Stdout, launch.Stdout, err = output(spec.Stdio.Stdout, windows.STD_OUTPUT_HANDLE, "stdout"); err != nil {
		return fail(err)
	}
	if stdio.Stderr, launch.Stderr, err = output(spec.Stdio.Stderr, windows.STD_ERROR_HANDLE, "stderr"); err != nil {
		return fail(err)
	}
	if spec.Stdio.Control == "pipe" {
		server, client, err := duplexPipe()
		if err != nil {
			return fail(err)
		}
		childEnds = append(childEnds, client)
		file := os.NewFile(uintptr(server), "subprocess-control")
		parentFiles = append(parentFiles, file)
		stdio.Control, launch.Control = client, file
	}
	application, found := ResolveWindowsExecutable(spec.Argv[0], spec.Cwd, targetEnv, nil, nil)
	if !found {
		for _, handle := range childEnds {
			_ = windows.CloseHandle(handle)
		}
		direct.reject(&exec.Error{Name: spec.Argv[0], Err: exec.ErrNotFound})
		launch.Owner = &windowsJobOwner{closed: true}
		return launch, nil
	}
	spawned, spawnErr := win32process.SpawnCurrentTokenJobProcess(win32process.CurrentTokenProcessSpawnOptions{
		Command: spec.Argv[0], Args: spec.Argv[1:], Cwd: spec.Cwd,
		ApplicationName: application, Env: targetEnv, Stdio: stdio,
	})
	for _, handle := range childEnds {
		_ = windows.CloseHandle(handle)
	}
	if spawnErr != nil {
		direct.reject(spawnErr)
		launch.Owner = &windowsJobOwner{closed: true}
		return launch, nil
	}
	owner := &windowsJobOwner{job: spawned.Job}
	go func() {
		code, err := win32process.WaitForProcessExit(spawned.Process)
		if err != nil {
			direct.reject(err)
			return
		}
		exitCode := int(code)
		direct.resolve(subprocess.Outcome{ExitCode: &exitCode})
	}()
	launch.Owner = owner
	return launch, nil
}
