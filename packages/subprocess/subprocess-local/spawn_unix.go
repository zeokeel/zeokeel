//go:build unix

// POSIX halves of DSH spawn.ts: detached sessions, negative-PGID signalling,
// and the socketpair control channel.

package subprocesslocal

import (
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// configureDetached mirrors Node `detached: true` on POSIX (setsid: a new
// session whose process group id is the child's pid).
func configureDetached(cmd *exec.Cmd, _ string) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

// groupAlive probes the group with signal 0: ESRCH means absent, EPERM
// present; any other failure is indefinite.
func groupAlive(pid int) (alive bool, definite bool) {
	return classifyGroupProbe(syscall.Kill(-pid, 0))
}

// classifyGroupProbe is the probe's verdict for one signal-0 result: ESRCH
// means the group is gone, EPERM means it exists but belongs to another user
// (the "alive" branch DSH's spawn.spec.ts cannot produce as root), and any
// other failure is an indefinite answer. Kept separate so the EPERM branch is
// verified without a privileged host.
func classifyGroupProbe(err error) (alive bool, definite bool) {
	switch {
	case err == nil:
		return true, true
	case errors.Is(err, syscall.ESRCH):
		return false, true
	case errors.Is(err, syscall.EPERM):
		return true, true
	}
	return false, false
}

func signalGroup(pid int, signal subprocess.TerminalSignal) error {
	return syscall.Kill(-pid, unixSignal(signal))
}

func signalProcess(process *os.Process, signal subprocess.TerminalSignal) error {
	return process.Signal(unixSignal(signal))
}

// KillGroup sends signal to a detached POSIX process group. Never fails:
// delivery races process exit.
func KillGroup(pid int, signal subprocess.TerminalSignal) {
	if pid <= 0 {
		return
	}
	_ = signalGroup(pid, signal)
}

// TaskkillProcessTree is a no-op off Windows.
func TaskkillProcessTree(int) {}

// controlPair is Node's 'overlapped' stdio slot on POSIX: a connected
// stream socket pair; the parent end is a net.Conn (half-close capable).
func controlPair() (io.ReadWriteCloser, *os.File, error) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		return nil, nil, err
	}
	syscall.CloseOnExec(fds[0])
	parentFile := os.NewFile(uintptr(fds[0]), "subprocess-control")
	child := os.NewFile(uintptr(fds[1]), "subprocess-control-child")
	conn, err := net.FileConn(parentFile)
	_ = parentFile.Close()
	if err != nil {
		_ = child.Close()
		return nil, nil, err
	}
	return conn, child, nil
}

// outcomeOf maps a wait status to Node's close-event facts.
func outcomeOf(state *os.ProcessState) subprocess.Outcome {
	if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return subprocess.Outcome{Signal: unix.SignalName(status.Signal())}
	}
	code := state.ExitCode()
	return subprocess.Outcome{ExitCode: &code}
}
