// Port of DSH packages/boot/cmdline/tests/cmdline.spec.ts (the cases that do
// not depend on commander or a Node Loader tree).

package cmdline

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// demoProgram is the fixture app's flag family: one `--port`.
type demoProgram struct {
	action func(port *string) error
}

func (demoProgram) Name() string      { return "demo" }
func (p demoProgram) HasAction() bool { return p.action != nil }
func (p demoProgram) Parse(args []string, stdout, stderr io.Writer) error {
	var port *string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--help":
			io.WriteString(stdout, "Usage: demo [options]\n")
			return &CommanderError{Code: "commander.helpDisplayed", ExitCode: 0, Message: "(outputHelp)"}
		case "--port":
			i++
			value := args[i]
			port = &value
		default:
			io.WriteString(stderr, "error: unknown option\n")
			return &CommanderError{Code: "commander.unknownOption", ExitCode: 1, Message: "unknown option"}
		}
	}
	return p.action(port)
}

func resolveDemo(stderr io.Writer, values *map[string]any) func(*string) error {
	return func(port *string) error {
		*values = map[string]any{}
		if port == nil {
			return nil
		}
		for _, r := range *port {
			if r < '0' || r > '9' {
				msg := fmt.Sprintf("error: --port must be a number, got %q", *port)
				io.WriteString(stderr, msg+"\n")
				return &CommanderError{Code: "commander.error", ExitCode: 1, Message: msg}
			}
		}
		(*values)["port"] = *port
		return nil
	}
}

func withOutput(t *testing.T) *bytes.Buffer {
	var out bytes.Buffer
	restore := SetInternals(Streams{Stdout: &out, Stderr: &out})
	t.Cleanup(restore)
	return &out
}

func TestParseCmdline(t *testing.T) {
	cases := []struct {
		args  []string
		exits []int
		out   string
		port  any
	}{
		{args: []string{"--port", "8080"}, port: "8080"},
		{args: []string{}, port: nil},
		{args: []string{"--help"}, exits: []int{0}, out: "Usage: demo"},
		{args: []string{"--port", "abc"}, exits: []int{1}, out: "--port must be a number"},
	}
	for _, c := range cases {
		out := withOutput(t)
		root := cordis.Root()
		var exits []int
		if err := ProvideCmdline(root, CmdlineHost{Args: c.args, Exit: func(code int) { exits = append(exits, code) }}); err != nil {
			t.Fatal(err)
		}
		var values map[string]any
		// Help and a rejected argument are terminal: the action never runs, so
		// the caller learns the outcome through ErrTerminal rather than a nil
		// return, and no service was published.
		err := ParseCmdline(root, demoProgram{action: resolveDemo(out, &values)})
		if c.exits != nil {
			if !errors.Is(err, ErrTerminal) {
				t.Fatalf("%v: error = %v; want ErrTerminal", c.args, err)
			}
		} else if err != nil {
			t.Fatalf("%v: %v", c.args, err)
		}
		if fmt.Sprint(exits) != fmt.Sprint(c.exits) && !(len(exits) == 0 && len(c.exits) == 0) {
			t.Errorf("%v: exits %v", c.args, exits)
		}
		if !strings.Contains(out.String(), c.out) {
			t.Errorf("%v: out %q", c.args, out.String())
		}
		if c.exits == nil && values["port"] != c.port {
			t.Errorf("%v: values %v", c.args, values)
		}
	}
}

func TestParseCmdlineFailures(t *testing.T) {
	withOutput(t)
	root := cordis.Root()
	err := ParseCmdline(root, demoProgram{action: func(*string) error { return nil }})
	if err == nil || !strings.Contains(err.Error(), "the launcher must provide ctx.cmdlineArgs and ctx.appExit") {
		t.Fatalf("got %v", err)
	}
	if err := ProvideCmdline(root, CmdlineHost{Args: nil, Exit: func(int) {}}); err != nil {
		t.Fatal(err)
	}
	if err := ParseCmdline(root, demoProgram{}); err == nil || !strings.Contains(err.Error(), "no command in the program declares an action") {
		t.Fatalf("got %v", err)
	}
	exploded := errors.New("action exploded")
	if err := ParseCmdline(root, demoProgram{action: func(*string) error { return exploded }}); !errors.Is(err, exploded) {
		t.Fatalf("got %v", err)
	}
}

func TestProvideCmdlineSnapshot(t *testing.T) {
	root := cordis.Root()
	args := []string{"--resume", "abc"}
	if err := ProvideCmdline(root, CmdlineHost{Args: args, Exit: func(int) {}}); err != nil {
		t.Fatal(err)
	}
	args[0] = "--tampered"
	got, _ := root.Get(CmdlineArgsKey)
	first := got.Get()
	first[1] = "mutated"
	if fmt.Sprint(got.Get()) != "[--resume abc]" {
		t.Fatalf("got %v", got.Get())
	}
}

type testStdin struct {
	mu        sync.Mutex
	ended     bool
	listeners map[int]func()
	next      int
}

func (s *testStdin) ReadableEnded() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.ended }
func (s *testStdin) OnceEnd(listener func()) func() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listeners == nil {
		s.listeners = map[int]func(){}
	}
	id := s.next
	s.next++
	s.listeners[id] = listener
	return func() { s.mu.Lock(); delete(s.listeners, id); s.mu.Unlock() }
}
func (s *testStdin) end() {
	s.mu.Lock()
	s.ended = true
	listeners := s.listeners
	s.listeners = nil
	s.mu.Unlock()
	for _, listener := range listeners {
		listener()
	}
}

type readyNow struct{}

func (readyNow) OnReady(listener func()) func() { listener(); return func() {} }

type controlledReady struct {
	mu        sync.Mutex
	listeners []func()
}

func (c *controlledReady) OnReady(listener func()) func() {
	c.mu.Lock()
	c.listeners = append(c.listeners, listener)
	c.mu.Unlock()
	return func() {}
}
func (c *controlledReady) commit() {
	c.mu.Lock()
	listeners := c.listeners
	c.listeners = nil
	c.mu.Unlock()
	for _, l := range listeners {
		l()
	}
}

type probe struct{ ctx cordis.Context }

func (*probe) Name() string { return "probe" }
func (p *probe) Activate(ctx cordis.Context, _ cordis.Value) error {
	p.ctx = ctx
	return nil
}

func TestExitOnStdinEnd(t *testing.T) {
	stdin := &testStdin{}
	t.Cleanup(SetInternals(Streams{Stdin: stdin, Stdout: io.Discard, Stderr: io.Discard}))
	root := cordis.Root()
	var mu sync.Mutex
	var exits []int
	if err := ProvideCmdline(root, CmdlineHost{Exit: func(code int) { mu.Lock(); exits = append(exits, code); mu.Unlock() }, Ready: readyNow{}}); err != nil {
		t.Fatal(err)
	}
	p := &probe{}
	fiber, _ := root.Plugin(p, nil)
	if err := ExitOnStdinEnd(p.ctx, "test.stdin"); err != nil {
		t.Fatal(err)
	}
	stdin.end()
	if fmt.Sprint(exits) != "[0]" {
		t.Fatalf("exits %v", exits)
	}
	_ = fiber.Dispose()
	stdin.end()
	if fmt.Sprint(exits) != "[0]" {
		t.Fatalf("exits after dispose %v", exits)
	}

	// Already ended before binding.
	stdin2 := &testStdin{ended: true}
	defer SetInternals(Streams{Stdin: stdin2})()
	p2 := &probe{}
	_, _ = root.Plugin(p2, nil)
	if err := ExitOnStdinEnd(p2.ctx, "test.stdin"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		mu.Lock()
		n := len(exits)
		mu.Unlock()
		if n == 2 || time.Now().After(deadline) {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if fmt.Sprint(exits) != "[0 0]" {
		t.Fatalf("exits %v", exits)
	}
}

func TestExitOnStdinEndWaitsForReady(t *testing.T) {
	stdin := &testStdin{}
	t.Cleanup(SetInternals(Streams{Stdin: stdin}))
	root := cordis.Root()
	ready := &controlledReady{}
	var exits []int
	_ = ProvideCmdline(root, CmdlineHost{Exit: func(code int) { exits = append(exits, code) }, Ready: ready})
	if err := ExitOnStdinEnd(root, "test.stdin"); err != nil {
		t.Fatal(err)
	}
	stdin.end()
	if len(exits) != 0 {
		t.Fatal("exit before readiness")
	}
	ready.commit()
	if fmt.Sprint(exits) != "[0]" {
		t.Fatalf("exits %v", exits)
	}
}

func TestExitOnStdinEndFailsLoud(t *testing.T) {
	t.Cleanup(SetInternals(Streams{Stdin: &testStdin{}}))
	if err := ExitOnStdinEnd(cordis.Root(), "x"); err == nil || !strings.Contains(err.Error(), "launcher must provide ctx.appExit and ctx.appReady") {
		t.Fatalf("got %v", err)
	}
	root := cordis.Root()
	_ = ProvideCmdline(root, CmdlineHost{Exit: func(int) {}})
	if err := ExitOnStdinEnd(root, "x"); err == nil || !strings.Contains(err.Error(), "launcher must provide ctx.appExit and ctx.appReady") {
		t.Fatalf("got %v", err)
	}
}

// The launcher must install the process's own stdin before the tree mounts: a
// stdio app (acp, sdk) binds its lifetime to stdin EOF, and DSH's internals
// start as `{ stdin: process.stdin }`. Leaving Stdin nil made every stdio app
// fail at activation with "stdio app: no stdin is available".
func TestProcessInternalsProvideStdin(t *testing.T) {
	streams := ProcessStreams()
	if streams.Stdin == nil {
		t.Fatal("ProcessStreams().Stdin is nil; a stdio app cannot bind its lifetime")
	}
	if streams.Stdout == nil || streams.Stderr == nil {
		t.Fatalf("ProcessStreams() lost a stream: %+v", streams)
	}
}

// DefaultInternals is what a launcher installs: it must be the process streams,
// not a partially filled value.
func TestDefaultInternalsCarryStdin(t *testing.T) {
	restore := SetInternals(DefaultInternals())
	defer restore()
	if internals := Internals(); internals.Stdin == nil {
		t.Fatal("Internals().Stdin is nil after installing DefaultInternals")
	}
}

// Help is a terminal, successful outcome: commander never runs the action, so
// the app publishes no service, and the launcher must not audit the tree for
// the service it deliberately did not provide. Before ErrTerminal existed,
// `--profile headless --help` printed help and then exited 1 with
// "1 required plugin did not activate".
func TestParseCmdlineReportsHelpAsATerminalOutcome(t *testing.T) {
	root := cordis.Root()
	var exited []int
	if err := ProvideCmdline(root, CmdlineHost{Args: []string{"--help"}, Exit: func(code int) { exited = append(exited, code) }}); err != nil {
		t.Fatal(err)
	}
	program := &stubProgram{parse: func(args []string, stdout, stderr io.Writer) error {
		_, _ = io.WriteString(stdout, "usage\n")
		return &CommanderError{Code: "commander.helpDisplayed", ExitCode: 0, Message: "(outputHelp)"}
	}}
	if err := ParseCmdline(root, program); !errors.Is(err, ErrTerminal) {
		t.Fatalf("error = %v; want ErrTerminal", err)
	}
	if len(exited) != 1 || exited[0] != 0 {
		t.Fatalf("exit requests = %v; want [0]", exited)
	}
}

// A rejected invocation is terminal too, but it exits non-zero: the marker has
// to carry the code so the launcher can return it without an audit.
func TestParseCmdlineReportsRejectionWithItsExitCode(t *testing.T) {
	root := cordis.Root()
	var exited []int
	if err := ProvideCmdline(root, CmdlineHost{Args: []string{"--bogus"}, Exit: func(code int) { exited = append(exited, code) }}); err != nil {
		t.Fatal(err)
	}
	program := &stubProgram{parse: func(args []string, stdout, stderr io.Writer) error {
		return &CommanderError{Code: "commander.unknownOption", ExitCode: 1, Message: "error: unknown option '--bogus'"}
	}}
	err := ParseCmdline(root, program)
	if !errors.Is(err, ErrTerminal) {
		t.Fatalf("error = %v; want ErrTerminal", err)
	}
	if code, ok := TerminalExitCode(err); !ok || code != 1 {
		t.Fatalf("TerminalExitCode = %d,%v; want 1,true", code, ok)
	}
	if len(exited) != 1 || exited[0] != 1 {
		t.Fatalf("exit requests = %v; want [1]", exited)
	}
}

// A successful parse is not terminal: the action ran and published its service.
func TestParseCmdlineSucceedsAfterTheAction(t *testing.T) {
	root := cordis.Root()
	if err := ProvideCmdline(root, CmdlineHost{Args: []string{"a task"}, Exit: func(int) {}}); err != nil {
		t.Fatal(err)
	}
	ran := false
	program := &stubProgram{parse: func(args []string, stdout, stderr io.Writer) error {
		ran = true
		return nil
	}}
	if err := ParseCmdline(root, program); err != nil {
		t.Fatalf("error = %v; want nil", err)
	}
	if !ran {
		t.Fatal("the program's parse never ran")
	}
}

type stubProgram struct {
	parse func(args []string, stdout, stderr io.Writer) error
}

func (p *stubProgram) Name() string                           { return "stub" }
func (p *stubProgram) HasAction() bool                        { return true }
func (p *stubProgram) Parse(a []string, o, e io.Writer) error { return p.parse(a, o, e) }
