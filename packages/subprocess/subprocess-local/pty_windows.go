//go:build windows

// Windows PTY backend (DSH: node-pty's ConPTY with the bundled console host)
// over win32-process's CreatePseudoConsoleProcess.

package subprocesslocal

import (
	"sync"
	"time"

	"golang.org/x/sys/windows"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	win32process "github.com/zeokeel/zeokeel/packages/subprocess/win32-process"
)

type windowsPty struct {
	process   *win32process.PseudoConsoleProcess
	closeOnce sync.Once
}

func spawnPty(file string, args []string, cwd string, env map[string]string, cols, rows int) (ptyProcess, error) {
	process, err := win32process.CreatePseudoConsoleProcess(file, args, cwd, env, cols, rows)
	if err != nil {
		return nil, err
	}
	return &windowsPty{process: process}, nil
}

func (p *windowsPty) Pid() int                    { return int(p.process.Pid) }
func (p *windowsPty) Read(b []byte) (int, error)  { return p.process.Output.Read(b) }
func (p *windowsPty) Write(b []byte) (int, error) { return p.process.Input.Write(b) }
func (p *windowsPty) Resize(cols, rows int) error { return p.process.Resize(cols, rows) }

// Kill: Windows has no signals; every kill terminates the process.
func (p *windowsPty) Kill(subprocess.TerminalSignal) error {
	return windows.TerminateProcess(p.process.Process, 1)
}

func (p *windowsPty) Wait() subprocess.Outcome {
	_, _ = windows.WaitForSingleObject(p.process.Process, windows.INFINITE)
	var code uint32
	_ = windows.GetExitCodeProcess(p.process.Process, &code)
	exitCode := int(code)
	// Closing the console flushes and ends the output stream.
	go func() {
		time.Sleep(exitOutputDrain)
		p.Close()
	}()
	return subprocess.Outcome{ExitCode: &exitCode}
}

func (p *windowsPty) Close() {
	p.closeOnce.Do(func() {
		p.process.Close()
		_ = windows.CloseHandle(p.process.Process)
	})
}
