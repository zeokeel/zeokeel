// Port of DSH packages/connector/cli-account/tests/harness.ts: scripted CLI
// processes for CLI account specs.

package cliaccount

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

const (
	program    = "fixture-cli"
	executable = "/fixture/bin/fixture-cli"
)

type cliReply struct {
	stdout, stderr string
	exitCode       *int
	noExit         bool // exitCode: null
	signal         string
}

func code(n int) *int { return &n }

// scriptedProcess is a piped process whose managed range exits on
// termination unless held.
type scriptedProcess struct {
	spec                 subprocess.SpawnSpec
	stdoutR, stderrR     *io.PipeReader
	stdoutW, stderrW     *io.PipeWriter
	mu                   sync.Mutex
	terminated           bool
	holdExit, holdPipes  bool
	outcome              subprocess.Outcome
	settled, exited      chan struct{}
	settleOnce, exitOnce sync.Once
	closeOnce            sync.Once
}

func newProcess(spec subprocess.SpawnSpec) *scriptedProcess {
	p := &scriptedProcess{spec: spec, settled: make(chan struct{}), exited: make(chan struct{})}
	p.stdoutR, p.stdoutW = io.Pipe()
	p.stderrR, p.stderrW = io.Pipe()
	if spec.Signal != nil {
		context.AfterFunc(spec.Signal, p.Terminate)
	}
	return p
}

func (p *scriptedProcess) write(stream, text string) {
	if stream == "stdout" {
		_, _ = p.stdoutW.Write([]byte(text))
	} else {
		_, _ = p.stderrW.Write([]byte(text))
	}
}

func (p *scriptedProcess) reply(r cliReply) {
	if r.stdout != "" {
		p.write("stdout", r.stdout)
	}
	if r.stderr != "" {
		p.write("stderr", r.stderr)
	}
	p.close()
	exit := r.exitCode
	if exit == nil && !r.noExit {
		exit = code(0)
	}
	p.settle(subprocess.Outcome{ExitCode: exit, Signal: r.signal})
}

func (p *scriptedProcess) settle(outcome subprocess.Outcome) {
	p.settleOnce.Do(func() {
		p.mu.Lock()
		p.outcome = outcome
		p.mu.Unlock()
		close(p.settled)
	})
}

func (p *scriptedProcess) close() {
	p.mu.Lock()
	hold := p.holdPipes
	p.mu.Unlock()
	if hold {
		return
	}
	p.closeOnce.Do(func() {
		_ = p.stdoutW.Close()
		_ = p.stderrW.Close()
	})
}

func (p *scriptedProcess) isTerminated() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.terminated
}

func (p *scriptedProcess) setHold(exit, pipes bool) {
	p.mu.Lock()
	p.holdExit, p.holdPipes = exit, pipes
	p.mu.Unlock()
}

func (p *scriptedProcess) release() { p.exitOnce.Do(func() { close(p.exited) }) }

func (p *scriptedProcess) Stdin() io.WriteCloser       { return nil }
func (p *scriptedProcess) Stdout() io.ReadCloser       { return p.stdoutR }
func (p *scriptedProcess) Stderr() io.ReadCloser       { return p.stderrR }
func (p *scriptedProcess) Control() io.ReadWriteCloser { return nil }
func (p *scriptedProcess) Collected() subprocess.CollectedOutputs {
	return subprocess.CollectedOutputs{}
}
func (p *scriptedProcess) Settled() <-chan struct{} { return p.settled }
func (p *scriptedProcess) Done() (subprocess.Outcome, error) {
	<-p.settled
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.outcome, nil
}
func (p *scriptedProcess) Terminate() {
	p.mu.Lock()
	p.terminated = true
	hold := p.holdExit
	p.mu.Unlock()
	p.close()
	p.settle(subprocess.Outcome{Signal: "SIGTERM"})
	if !hold {
		p.release()
	}
}
func (p *scriptedProcess) WaitForExit(ctx context.Context) (bool, error) {
	if ctx == nil {
		<-p.exited
		return true, nil
	}
	select {
	case <-p.exited:
		return true, nil
	case <-ctx.Done():
		return false, nil
	}
}

type lookup struct {
	command string
	env     map[string]string
}

// scriptedSubprocess is a Host subprocess runtime whose lookups and spawns
// are recorded and answered by respond.
type scriptedSubprocess struct {
	mu        sync.Mutex
	lookups   []lookup
	processes []*scriptedProcess
	lookup    func(signal context.Context) (string, error)
	respond   func(p *scriptedProcess)
}

func newSubprocess() *scriptedSubprocess {
	return &scriptedSubprocess{
		lookup:  func(context.Context) (string, error) { return executable, nil },
		respond: func(p *scriptedProcess) { p.reply(cliReply{stdout: "{}"}) },
	}
}

func (s *scriptedSubprocess) setRespond(respond func(p *scriptedProcess)) {
	s.mu.Lock()
	s.respond = respond
	s.mu.Unlock()
}

func (s *scriptedSubprocess) all() []*scriptedProcess {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*scriptedProcess(nil), s.processes...)
}

func (s *scriptedSubprocess) ResolveExecutable(ctx context.Context, command string, env map[string]string) (string, error) {
	s.mu.Lock()
	s.lookups = append(s.lookups, lookup{command, env})
	fn := s.lookup
	s.mu.Unlock()
	return fn(ctx)
}

func (s *scriptedSubprocess) TerminalEnvironment(context.Context) (subprocess.TerminalEnvironment, error) {
	return subprocess.TerminalEnvironment{}, nil
}

func (s *scriptedSubprocess) Spawn(spec subprocess.SpawnSpec) (subprocess.Handle, error) {
	if spec.Signal != nil && spec.Signal.Err() != nil {
		return nil, context.Cause(spec.Signal)
	}
	p := newProcess(spec)
	s.mu.Lock()
	s.processes = append(s.processes, p)
	respond := s.respond
	s.mu.Unlock()
	go respond(p)
	return p, nil
}

func (s *scriptedSubprocess) SpawnTerminal(subprocess.TerminalSpawnSpec) (subprocess.TerminalHandle, error) {
	return nil, errors.New("CLI account commands never allocate a terminal")
}

// waitFor polls check until it reports nil, as vitest's vi.waitFor.
func waitFor(t *testing.T, check func() error) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		err := check()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond)
	}
}
