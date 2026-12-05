// Package cliaccounttest is Go-only test glue shared by the CLI app plugin
// specs (DSH: each connector's own `tests/harness.ts` — dsh-dingtalk,
// dsh-feishu, dsh-tencent-meeting, dsh-wecom): scripted CLI processes behind
// a `subprocess` runtime, and a Host with the skill registry, the system
// prompt, the Plugins page registry, `cliAccounts`, and `upstreamSkills`.
package cliaccounttest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	uica "github.com/zeokeel/zeokeel/packages/client/ui-connector-account"
	cliaccount "github.com/zeokeel/zeokeel/packages/connector/cli-account"
	upstreamskills "github.com/zeokeel/zeokeel/packages/connector/upstream-skills"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/skill/skill"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// Reply is the output and exit facts one scripted command reports. A nil
// ExitCode exits 0 unless NoExit is set (DSH `exitCode: null`).
type Reply struct {
	Stdout, Stderr string
	ExitCode       *int
	NoExit         bool
	Signal         string
}

// Code is a pointer to an exit code.
func Code(n int) *int { return &n }

// Process is a piped process whose managed range exits on termination.
type Process struct {
	Spec             subprocess.SpawnSpec
	stdoutR, stderrR *io.PipeReader
	stdoutW, stderrW *io.PipeWriter
	mu               sync.Mutex
	terminated       bool
	outcome          subprocess.Outcome
	settled, exited  chan struct{}
	settleOnce       sync.Once
	exitOnce         sync.Once
	closeOnce        sync.Once
}

func newProcess(spec subprocess.SpawnSpec) *Process {
	p := &Process{Spec: spec, settled: make(chan struct{}), exited: make(chan struct{})}
	p.stdoutR, p.stdoutW = io.Pipe()
	p.stderrR, p.stderrW = io.Pipe()
	if spec.Signal != nil {
		context.AfterFunc(spec.Signal, p.Terminate)
	}
	return p
}

// Args is the command's arguments after the executable, joined by spaces.
func (p *Process) Args() string { return strings.Join(p.Spec.Argv[1:], " ") }

// Write writes output while the command keeps running.
func (p *Process) Write(stream, text string) {
	if stream == "stdout" {
		_, _ = p.stdoutW.Write([]byte(text))
	} else {
		_, _ = p.stderrW.Write([]byte(text))
	}
}

// Reply finishes the command with the given output; the managed range stays
// alive until termination.
func (p *Process) Reply(r Reply) {
	if r.Stdout != "" {
		p.Write("stdout", r.Stdout)
	}
	if r.Stderr != "" {
		p.Write("stderr", r.Stderr)
	}
	p.close()
	exit := r.ExitCode
	if exit == nil && !r.NoExit {
		exit = Code(0)
	}
	p.settle(subprocess.Outcome{ExitCode: exit, Signal: r.Signal})
}

func (p *Process) settle(outcome subprocess.Outcome) {
	p.settleOnce.Do(func() {
		p.mu.Lock()
		p.outcome = outcome
		p.mu.Unlock()
		close(p.settled)
	})
}

func (p *Process) close() {
	p.closeOnce.Do(func() {
		_ = p.stdoutW.Close()
		_ = p.stderrW.Close()
	})
}

// Terminated reports whether the process was terminated.
func (p *Process) Terminated() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.terminated
}

// Stdin implements subprocess.Handle.
func (p *Process) Stdin() io.WriteCloser { return nil }

// Stdout implements subprocess.Handle.
func (p *Process) Stdout() io.ReadCloser { return p.stdoutR }

// Stderr implements subprocess.Handle.
func (p *Process) Stderr() io.ReadCloser { return p.stderrR }

// Control implements subprocess.Handle.
func (p *Process) Control() io.ReadWriteCloser { return nil }

// Collected implements subprocess.Handle.
func (p *Process) Collected() subprocess.CollectedOutputs { return subprocess.CollectedOutputs{} }

// Settled implements subprocess.Handle.
func (p *Process) Settled() <-chan struct{} { return p.settled }

// Done implements subprocess.Handle.
func (p *Process) Done() (subprocess.Outcome, error) {
	<-p.settled
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.outcome, nil
}

// Terminate implements subprocess.Handle.
func (p *Process) Terminate() {
	p.mu.Lock()
	p.terminated = true
	p.mu.Unlock()
	p.close()
	p.settle(subprocess.Outcome{Signal: "SIGTERM"})
	p.exitOnce.Do(func() { close(p.exited) })
}

// WaitForExit implements subprocess.Handle.
func (p *Process) WaitForExit(ctx context.Context) (bool, error) {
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

// Lookup is one recorded executable lookup.
type Lookup struct {
	Command string
	Env     map[string]string
}

// Subprocess is a Host subprocess runtime whose lookups and spawns are
// recorded and answered by the responder.
type Subprocess struct {
	mu        sync.Mutex
	lookups   []Lookup
	processes []*Process
	respond   func(p *Process)
}

// NewSubprocess answers each spawn with `{}` on stdout.
func NewSubprocess() *Subprocess {
	return &Subprocess{respond: func(p *Process) { p.Reply(Reply{Stdout: "{}"}) }}
}

// SetRespond replaces the responder.
func (s *Subprocess) SetRespond(respond func(p *Process)) {
	s.mu.Lock()
	s.respond = respond
	s.mu.Unlock()
}

// Processes is every spawned process, in order.
func (s *Subprocess) Processes() []*Process {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*Process(nil), s.processes...)
}

// Lookups is every executable lookup, in order.
func (s *Subprocess) Lookups() []Lookup {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Lookup(nil), s.lookups...)
}

// Commands is the arguments of every spawned process.
func (s *Subprocess) Commands() []string {
	var commands []string
	for _, p := range s.Processes() {
		commands = append(commands, p.Args())
	}
	return commands
}

// ResolveExecutable implements subprocess.Runtime; it returns the command.
func (s *Subprocess) ResolveExecutable(_ context.Context, command string, env map[string]string) (string, error) {
	s.mu.Lock()
	s.lookups = append(s.lookups, Lookup{command, env})
	s.mu.Unlock()
	return command, nil
}

// TerminalEnvironment implements subprocess.Runtime.
func (s *Subprocess) TerminalEnvironment(context.Context) (subprocess.TerminalEnvironment, error) {
	return subprocess.TerminalEnvironment{}, nil
}

// Spawn implements subprocess.Runtime.
func (s *Subprocess) Spawn(spec subprocess.SpawnSpec) (subprocess.Handle, error) {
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

// SpawnTerminal implements subprocess.Runtime.
func (s *Subprocess) SpawnTerminal(subprocess.TerminalSpawnSpec) (subprocess.TerminalHandle, error) {
	return nil, errors.New("CLI commands never allocate a terminal")
}

// Script answers commands by their joined arguments: a func handles the
// process; a Reply list answers in turn, repeating the last one. An unknown
// command exits 1.
type Script struct {
	mu       sync.Mutex
	handlers map[string]func(*Process)
	replies  map[string][]Reply
}

// NewScript creates an empty script.
func NewScript() *Script {
	return &Script{handlers: map[string]func(*Process){}, replies: map[string][]Reply{}}
}

// Handle sets the handler of args.
func (s *Script) Handle(args string, handler func(*Process)) {
	s.mu.Lock()
	delete(s.replies, args)
	s.handlers[args] = handler
	s.mu.Unlock()
}

// Replies sets the replies of args.
func (s *Script) Replies(args string, replies ...Reply) {
	s.mu.Lock()
	delete(s.handlers, args)
	s.replies[args] = replies
	s.mu.Unlock()
}

// Respond is a Subprocess responder.
func (s *Script) Respond(p *Process) {
	args := p.Args()
	s.mu.Lock()
	handler := s.handlers[args]
	replies := s.replies[args]
	var reply *Reply
	if len(replies) > 0 {
		r := replies[0]
		reply = &r
		if len(replies) > 1 {
			s.replies[args] = replies[1:]
		}
	}
	s.mu.Unlock()
	switch {
	case handler != nil:
		handler(p)
	case reply != nil:
		p.Reply(*reply)
	default:
		p.Reply(Reply{ExitCode: Code(1), Stderr: "unexpected: " + strings.Join(p.Spec.Argv, " ")})
	}
}

// Host is the services a CLI app plugin runs on, before the plugin loads.
type Host struct {
	T          *testing.T
	Ctx        cordis.Context
	Subprocess *Subprocess
	Prompt     *systemprompt.SystemPrompt
	Skills     *skill.SkillRegistry
	Accounts   *uica.ConnectorAccounts
}

// Logs returns the messages and fields logged at level (cordis.LogWarn,
// cordis.LogError, ...), in order.
func (h *Host) Logs(level cordis.LogLevel) []cordis.LogRecord {
	var out []cordis.LogRecord
	for _, record := range h.Ctx.LoggerService().Records() {
		if record.Level == level {
			out = append(out, record)
		}
	}
	return out
}

// Messages returns the messages logged at level.
func (h *Host) Messages(level cordis.LogLevel) []string {
	var out []string
	for _, record := range h.Logs(level) {
		out = append(out, record.Message)
	}
	return out
}

// NewHost starts a Host with the skill registry, a scripted subprocess
// runtime, the system prompt, the Plugins page registry, the CLI account
// Service with a 5-second command deadline, and the upstream skills Service
// configured by upstream (nil = its defaults).
func NewHost(t *testing.T, upstream map[string]any) *Host {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	s := NewSubprocess()
	if _, err := root.Provide(subprocess.Key, subprocess.Runtime(s)); err != nil {
		t.Fatal(err)
	}
	if upstream == nil {
		upstream = map[string]any{}
	}
	plugins := []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{skill.Plugin{}, nil},
		{session.Plugin{}, nil},
		{sp.Plugin{}, nil},
		{&systemprompt.Plugin{}, map[string]any{"includeRuntimeContext": false}},
		{uica.Plugin{}, nil},
		{cliaccount.Plugin{}, map[string]any{"commandTimeoutMs": 5_000}},
		{upstreamskills.Plugin{}, upstream},
	}
	for _, p := range plugins {
		fiber, err := root.Plugin(p.plugin, p.config)
		if err != nil {
			t.Fatal(err)
		}
		if fiber.ErrorDetail() != nil {
			t.Fatal(fiber.ErrorDetail())
		}
	}
	h := &Host{T: t, Ctx: root, Subprocess: s}
	h.Prompt, _ = cordis.Require(root, systemprompt.Key)
	h.Skills, _ = cordis.Require(root, skill.Key)
	h.Accounts, _ = cordis.Require(root, uica.Key)
	return h
}

// RequiredContext renders the runtime-context sections.
func (h *Host) RequiredContext() []llm.ContextSnapshotSection {
	h.T.Helper()
	assembly, err := h.Prompt.Assemble(context.Background(), &systemprompt.AssembleContext{})
	if err != nil {
		h.T.Fatal(err)
	}
	sections, err := systemprompt.RenderContextSections(assembly)
	if err != nil {
		h.T.Fatal(err)
	}
	return sections
}

// SkillNames lists the catalog as `<provider>/<source>/<name>`.
func (h *Host) SkillNames() []string {
	h.T.Helper()
	list, err := h.Skills.List(skill.SkillViewOptions{})
	if err != nil {
		h.T.Fatal(err)
	}
	names := []string{}
	for _, s := range list {
		names = append(names, s.Provider+"/"+s.Source+"/"+s.Name)
	}
	return names
}

// Entries reads the Plugins page entries once.
func (h *Host) Entries() []uica.ConnectorAccountEntry {
	h.T.Helper()
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	var entries []uica.ConnectorAccountEntry
	stop := errors.New("stop")
	err := h.Accounts.Watch(signal, func(view uica.ConnectorAccountsView) error {
		entries = view.Accounts
		return stop
	})
	if err != nil && !errors.Is(err, stop) {
		h.T.Fatal(err)
	}
	return entries
}

// WaitFor polls check until it reports nil, as vitest's vi.waitFor.
func WaitFor(t *testing.T, check func() error) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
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

// Eventually polls until check is true.
func Eventually(t *testing.T, describe string, check func() bool) {
	t.Helper()
	WaitFor(t, func() error {
		if !check() {
			return errors.New(describe)
		}
		return nil
	})
}

// ExecutableFileName names an executable as Windows does (`.exe`).
func ExecutableFileName(program string) string {
	if runtime.GOOS == "windows" {
		return program + ".exe"
	}
	return program
}

// BinDir creates a temporary directory holding an executable placeholder
// named program (`.exe` on Windows).
func BinDir(t *testing.T, program string) string {
	t.Helper()
	dir := t.TempDir()
	file := filepath.Join(dir, ExecutableFileName(program))
	if err := os.WriteFile(file, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// Settled waits until the handle's last result is id and returns the view.
func Settled(t *testing.T, handle *cliaccount.CliAccountHandle, id uica.ConnectorOperationID) cliaccount.CliAccountView {
	t.Helper()
	WaitFor(t, func() error {
		view := handle.Snapshot()
		if view.Result == nil || view.Result.ID != id {
			return fmt.Errorf("operation %s did not settle: %+v", id, view)
		}
		return nil
	})
	return handle.Snapshot()
}

// Load runs apply as a plugin that injects inject, and returns its fiber and
// the activation error.
func (h *Host) Load(inject []string, apply func(cordis.Context) error) (*cordis.Fiber, error) {
	h.T.Helper()
	fiber, err := h.Ctx.Inject(inject, apply)
	if err == nil && fiber != nil && fiber.ErrorDetail() != nil {
		err = fmt.Errorf("%v", fiber.ErrorDetail())
	}
	return fiber, err
}

// Start starts an operation as a page button does.
func (h *Host) Start(key, kind string) uica.ConnectorOperationID {
	h.T.Helper()
	id, err := h.Accounts.Start(key, kind)
	if err != nil {
		h.T.Fatal(err)
	}
	return id
}
