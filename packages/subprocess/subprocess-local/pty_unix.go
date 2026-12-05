//go:build unix

// POSIX PTY backend (DSH: node-pty's UnixTerminal) over creack/pty.

package subprocesslocal

import (
	"os"
	"os/exec"
	"sync"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

type unixPty struct {
	cmd       *exec.Cmd
	master    *os.File
	closeOnce sync.Once
}

// spawnPty starts file with args in a new session whose controlling terminal
// is a fresh PTY of cols×rows.
func spawnPty(file string, args []string, cwd string, env map[string]string, cols, rows int) (ptyProcess, error) {
	path, err := lookPathIn(file, env, cwd)
	if err != nil {
		return nil, err
	}
	cmd := &exec.Cmd{Path: path, Args: append([]string{file}, args...), Dir: cwd, Env: environList(env)}
	master, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
	if err != nil {
		return nil, err
	}
	return &unixPty{cmd: cmd, master: master}, nil
}

func (p *unixPty) Pid() int                    { return p.cmd.Process.Pid }
func (p *unixPty) Read(b []byte) (int, error)  { return p.master.Read(b) }
func (p *unixPty) Write(b []byte) (int, error) { return p.master.Write(b) }

func (p *unixPty) Resize(cols, rows int) error {
	return pty.Setsize(p.master, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
}

func (p *unixPty) Kill(signal subprocess.TerminalSignal) error {
	return p.cmd.Process.Signal(unixSignal(signal))
}

func (p *unixPty) Wait() subprocess.Outcome {
	_ = p.cmd.Wait()
	return outcomeOf(p.cmd.ProcessState)
}

func (p *unixPty) Close() { p.closeOnce.Do(func() { _ = p.master.Close() }) }

// pendingOutput reports the bytes queued on the PTY master that the reader
// has not consumed yet (FIONREAD); 0 when the probe is unavailable.
func (p *unixPty) pendingOutput() int {
	conn, err := p.master.SyscallConn()
	if err != nil {
		return 0
	}
	pending := 0
	_ = conn.Control(func(fd uintptr) {
		if n, err := unix.IoctlGetInt(int(fd), ioctlPendingInput); err == nil {
			pending = n
		}
	})
	return pending
}
