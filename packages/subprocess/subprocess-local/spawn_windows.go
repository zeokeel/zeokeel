//go:build windows

// Windows halves of DSH spawn.ts: hidden windows, taskkill tree termination.

package subprocesslocal

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"strconv"
	"syscall"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

func configureDetached(cmd *exec.Cmd, _ string) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}

// groupAlive: Windows has no process groups; liveness follows the direct child.
func groupAlive(int) (bool, bool) { return false, false }

func signalGroup(int, subprocess.TerminalSignal) error {
	return errors.New("process groups are unavailable on Windows")
}

func signalProcess(process *os.Process, _ subprocess.TerminalSignal) error { return process.Kill() }

// KillGroup is a no-op on Windows (no POSIX groups).
func KillGroup(int, subprocess.TerminalSignal) {}

// TaskkillProcessTree terminates one Windows process tree with
// `taskkill /T /F`; the outcome is deliberately unchecked.
func TaskkillProcessTree(pid int) {
	if pid <= 0 {
		return
	}
	cmd := exec.Command("taskkill", "/PID", strconv.Itoa(pid), "/T", "/F")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = cmd.Run()
}

// controlPair: Windows children need the CRT descriptor table to see fd 7,
// which os/exec cannot write; the ordinary fallback refuses the request (the
// Job path supports it).
func controlPair() (io.ReadWriteCloser, *os.File, error) {
	return nil, nil, errors.New("subprocess-local: the control channel requires the Windows Job runner")
}

func outcomeOf(state *os.ProcessState) subprocess.Outcome {
	code := state.ExitCode()
	return subprocess.Outcome{ExitCode: &code}
}
