// Port of DSH packages/connector/cli-account/tests/executor.spec.ts.

package cliaccount

import (
	"context"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func newExecutor(s *scriptedSubprocess, timeoutMs float64) *CliCommandExecutor {
	return NewCliCommandExecutor(s, CliCommandExecutorOptions{Program: program, Executable: executable, CommandTimeoutMs: timeoutMs})
}

func within(t *testing.T, d time.Duration) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	t.Cleanup(cancel)
	return ctx
}

func TestExecutorVerifiesSpawnsAndReturnsOutput(t *testing.T) {
	s := newSubprocess()
	s.respond = func(p *scriptedProcess) {
		p.reply(cliReply{stdout: "authorized\n", stderr: "progress\n", exitCode: code(2)})
	}
	result, err := newExecutor(s, 5000).Run([]string{"auth", "status"}, within(t, 5*time.Second), nil)
	if err != nil {
		t.Fatal(err)
	}
	if *result.ExitCode != 2 || result.Stdout != "authorized\n" || result.Stderr != "progress\n" {
		t.Fatalf("%+v", result)
	}
	if !reflect.DeepEqual(s.lookups, []lookup{{executable, nil}}) {
		t.Fatalf("%+v", s.lookups)
	}
	p := s.processes[0]
	if !reflect.DeepEqual(p.spec.Argv, []string{executable, "auth", "status"}) || p.spec.Cwd != userHome() || p.spec.Env != nil ||
		p.spec.Stdio.Stdin.Kind != "ignore" || p.spec.Stdio.Stdout.Kind != "pipe" || p.spec.Stdio.Stderr.Kind != "pipe" {
		t.Fatalf("%+v", p.spec)
	}
	if !p.isTerminated() {
		t.Fatal("not terminated")
	}
}

func TestExecutorRejectsUnreportableCommands(t *testing.T) {
	for _, c := range []struct {
		reply   cliReply
		message string
	}{
		{cliReply{noExit: true, signal: "SIGKILL"}, "fixture-cli auth status exited with SIGKILL"},
		{cliReply{stdout: strings.Repeat("x", maxOutputBytes+1)}, "fixture-cli auth status output exceeded 1048576 bytes"},
	} {
		s := newSubprocess()
		reply := c.reply
		s.respond = func(p *scriptedProcess) { p.reply(reply) }
		_, err := newExecutor(s, 5000).Run([]string{"auth", "status"}, within(t, 5*time.Second), nil)
		if err == nil || err.Error() != c.message {
			t.Fatalf("%v, want %s", err, c.message)
		}
	}
}

func TestExecutorStopsReadingPipesHeldOpenAfterExit(t *testing.T) {
	saved := drainAfterExit
	drainAfterExit = 200 * time.Millisecond
	t.Cleanup(func() { drainAfterExit = saved })
	s := newSubprocess()
	s.respond = func(p *scriptedProcess) {
		p.setHold(false, true)
		go func() {
			time.Sleep(50 * time.Millisecond)
			p.write("stderr", "late\n")
		}()
		p.reply(cliReply{stdout: "{\"ok\":true}\n", stderr: "progress\n"})
	}
	started := time.Now()
	result, err := newExecutor(s, 5000).Run([]string{"auth", "status"}, context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed < 200*time.Millisecond {
		t.Fatalf("settled after %v", elapsed)
	}
	if result.Stdout != "{\"ok\":true}\n" || result.Stderr != "progress\nlate\n" {
		t.Fatalf("%+v", result)
	}
	if !s.processes[0].isTerminated() {
		t.Fatal("not terminated")
	}
}

func TestExecutorReportsLinesAndKeepsStderrTail(t *testing.T) {
	s := newSubprocess()
	s.respond = func(p *scriptedProcess) {
		p.write("stderr", "Open this link:\r\n  https://example.com/authorize?code=1\npart")
		p.write("stdout", "one\n")
		p.reply(cliReply{stdout: "two", stderr: "ial\n" + strings.Repeat("e", 5000), exitCode: code(3)})
	}
	var mu sync.Mutex
	var lines []string
	result, err := newExecutor(s, 5000).Run([]string{"auth", "login"}, within(t, 5*time.Second), &CliRunOptions{
		OnLine: func(stream, line string) error {
			mu.Lock()
			lines = append(lines, stream+":"+line)
			mu.Unlock()
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if *result.ExitCode != 3 || result.Stdout != "one\ntwo" || result.Stderr != strings.Repeat("e", stderrTailBytes) {
		t.Fatalf("%+v", result)
	}
	var out, errs []string
	for _, line := range lines {
		if strings.HasPrefix(line, "stdout:") {
			out = append(out, line)
		} else {
			errs = append(errs, line)
		}
	}
	if !reflect.DeepEqual(out, []string{"stdout:one", "stdout:two"}) ||
		!reflect.DeepEqual(errs, []string{"stderr:Open this link:", "stderr:  https://example.com/authorize?code=1", "stderr:partial"}) {
		t.Fatalf("%q", lines)
	}
}

func TestExecutorLoneCarriageReturnEndsLine(t *testing.T) {
	s := newSubprocess()
	logins := make(chan *scriptedProcess, 1)
	s.respond = func(p *scriptedProcess) { logins <- p }
	var mu sync.Mutex
	var lines []string
	snapshot := func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), lines...) }
	done := make(chan error, 1)
	go func() {
		_, err := newExecutor(s, 5000).Run([]string{"auth", "login"}, within(t, 5*time.Second), &CliRunOptions{
			OnLine: func(stream, line string) error {
				mu.Lock()
				lines = append(lines, stream+":"+line)
				mu.Unlock()
				return nil
			},
		})
		done <- err
	}()
	login := <-logins
	login.write("stdout", "https://example.com/device\r")
	waitFor(t, func() error {
		if !reflect.DeepEqual(snapshot(), []string{"stdout:https://example.com/device"}) {
			return errors.New("waiting for the first line")
		}
		return nil
	})
	login.write("stdout", "\nwaiting 1\rwaiting 2\r\nauthorized")
	login.reply(cliReply{})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := snapshot(); !reflect.DeepEqual(got, []string{"stdout:https://example.com/device", "stdout:waiting 1", "stdout:waiting 2", "stdout:authorized"}) {
		t.Fatalf("%q", got)
	}
}

func TestExecutorSkipsOverlongLines(t *testing.T) {
	s := newSubprocess()
	s.respond = func(p *scriptedProcess) {
		p.write("stderr", strings.Repeat("e", stderrTailBytes)+"\n"+strings.Repeat("e", stderrTailBytes+1))
		p.write("stderr", "e\n"+strings.Repeat("e", 3000))
		p.reply(cliReply{stderr: strings.Repeat("e", 3000) + "\nhttps://example.com/device\n" + strings.Repeat("汉", 1365) + "\n" + strings.Repeat("汉", 1366)})
	}
	var lines []string
	_, err := newExecutor(s, 5000).Run([]string{"auth", "login"}, within(t, 5*time.Second), &CliRunOptions{
		OnLine: func(stream, line string) error {
			prefix := []rune(line)
			if len(prefix) > 3 {
				prefix = prefix[:3]
			}
			lines = append(lines, stream+":"+strconv.Itoa(len(line))+":"+string(prefix))
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(lines, []string{"stderr:4096:eee", "stderr:26:htt", "stderr:4095:汉汉汉"}) {
		t.Fatalf("%q", lines)
	}
}

func TestExecutorOnLineErrorAfterTerminatingAndStoppingReaders(t *testing.T) {
	failure := errors.New("unreadable line")
	s := newSubprocess()
	var mu sync.Mutex
	var events []string
	snapshot := func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), events...) }
	s.respond = func(p *scriptedProcess) {
		p.setHold(false, true)
		p.write("stderr", "progress\npartial")
		waitFor(t, func() error {
			if !reflect.DeepEqual(snapshot(), []string{"stderr:progress"}) {
				return errors.New("waiting")
			}
			return nil
		})
		p.write("stdout", "unreadable\n")
	}
	_, err := newExecutor(s, 5000).Run([]string{"auth", "login"}, context.Background(), &CliRunOptions{
		OnLine: func(stream, line string) error {
			if stream == "stdout" {
				return failure
			}
			mu.Lock()
			events = append(events, stream+":"+line)
			mu.Unlock()
			return nil
		},
	})
	if err != failure {
		t.Fatal(err)
	}
	if got := snapshot(); !reflect.DeepEqual(got, []string{"stderr:progress", "stderr:partial"}) {
		t.Fatalf("%q", got)
	}
	if !s.processes[0].isTerminated() {
		t.Fatal("not terminated")
	}
}

func TestExecutorStderrTailByUTF8Bytes(t *testing.T) {
	for _, c := range []struct {
		name   string
		chunks []string
		tail   string
	}{
		{"three-byte characters in one read", []string{strings.Repeat("汉", 5000)}, strings.Repeat("汉", 1365)},
		{"three-byte characters across reads", []string{strings.Repeat("汉", 2000), strings.Repeat("汉", 3000)}, strings.Repeat("汉", 1365)},
		{"four-byte characters", []string{strings.Repeat("😀", 3000) + "x"}, strings.Repeat("😀", 1023) + "x"},
		{"an exact fit", []string{"a" + strings.Repeat("é", 2048)}, strings.Repeat("é", 2048)},
		{"a character split across reads", []string{"a\xe6", "\xb1\x89"}, "a汉"},
	} {
		s := newSubprocess()
		chunks := c.chunks
		s.respond = func(p *scriptedProcess) {
			for _, chunk := range chunks[:len(chunks)-1] {
				p.write("stderr", chunk)
			}
			p.reply(cliReply{stderr: chunks[len(chunks)-1]})
		}
		result, err := newExecutor(s, 5000).Run([]string{"auth", "status"}, within(t, 5*time.Second), nil)
		if err != nil {
			t.Fatal(err)
		}
		if result.Stderr != c.tail || len(result.Stderr) > stderrTailBytes || !utf8.ValidString(result.Stderr) {
			t.Fatalf("%s: %d bytes", c.name, len(result.Stderr))
		}
	}
}

func TestExecutorCommandDeadline(t *testing.T) {
	for _, phase := range []string{"lookup", "process"} {
		s := newSubprocess()
		if phase == "lookup" {
			s.lookup = func(signal context.Context) (string, error) {
				<-signal.Done()
				return "", context.Cause(signal)
			}
		} else {
			s.respond = func(*scriptedProcess) {}
		}
		_, err := newExecutor(s, 20).Run([]string{"auth", "status"}, context.Background(), nil)
		if err == nil || err.Error() != "fixture-cli auth status timed out after 20ms" {
			t.Fatalf("%s: %v", phase, err)
		}
		processes := s.all()
		if phase == "lookup" && len(processes) != 0 || phase == "process" && (len(processes) != 1 || !processes[0].isTerminated()) {
			t.Fatalf("%s: %d processes", phase, len(processes))
		}
	}
}

func TestExecutorAwaitsUserOutlastsCommandDeadline(t *testing.T) {
	s := newSubprocess()
	s.respond = func(p *scriptedProcess) {
		time.Sleep(60 * time.Millisecond)
		p.reply(cliReply{stdout: "done"})
	}
	result, err := newExecutor(s, 20).Run([]string{"auth", "login"}, context.Background(), &CliRunOptions{AwaitsUser: true})
	if err != nil || *result.ExitCode != 0 || result.Stdout != "done" {
		t.Fatal(result, err)
	}
}

func TestExecutorKeepsCallerDeadlineReason(t *testing.T) {
	s := newSubprocess()
	s.respond = func(*scriptedProcess) {}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err := newExecutor(s, 5000).Run([]string{"auth", "status"}, ctx, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}

func TestExecutorCancellationTerminatesAndReturnsCallerReason(t *testing.T) {
	s := newSubprocess()
	caller, abort := context.WithCancelCause(context.Background())
	s.respond = func(*scriptedProcess) { abort(errors.New("caller left")) }
	_, err := newExecutor(s, 5000).Run([]string{"auth", "login"}, caller, nil)
	if err == nil || err.Error() != "caller left" {
		t.Fatal(err)
	}
	if !s.processes[0].isTerminated() {
		t.Fatal("not terminated")
	}
}

func TestExecutorCancelledWithHeldPipes(t *testing.T) {
	saved := drainAfterExit
	drainAfterExit = 100 * time.Millisecond
	t.Cleanup(func() { drainAfterExit = saved })
	s := newSubprocess()
	caller, abort := context.WithCancelCause(context.Background())
	s.respond = func(p *scriptedProcess) {
		p.setHold(false, true)
		abort(errors.New("caller left"))
	}
	_, err := newExecutor(s, 5000).Run([]string{"auth", "login"}, caller, nil)
	if err == nil || err.Error() != "caller left" {
		t.Fatal(err)
	}
	if !s.processes[0].isTerminated() {
		t.Fatal("not terminated")
	}
}

func TestExecutorDisposalWaitsForExitAndRefusesLater(t *testing.T) {
	s := newSubprocess()
	s.respond = func(p *scriptedProcess) { p.setHold(true, false) }
	owner := newExecutor(s, 5000)
	pending := make(chan error, 1)
	go func() {
		_, err := owner.Run([]string{"auth", "status"}, context.Background(), nil)
		pending <- err
	}()
	waitFor(t, func() error {
		if len(s.all()) != 1 {
			return errors.New("no process")
		}
		return nil
	})
	disposed := make(chan struct{})
	go func() { owner.Dispose(); close(disposed) }()
	waitFor(t, func() error {
		if !s.all()[0].isTerminated() {
			return errors.New("not terminated")
		}
		return nil
	})
	select {
	case <-disposed:
		t.Fatal("disposed before the process exited")
	case <-time.After(20 * time.Millisecond):
	}
	s.all()[0].release()
	<-disposed
	if err := <-pending; err == nil || err.Error() != "fixture-cli: plugin disposed" {
		t.Fatal(err)
	}
	if _, err := owner.Run([]string{"auth", "status"}, context.Background(), nil); err == nil || err.Error() != "fixture-cli: plugin disposed" {
		t.Fatal(err)
	}
	if len(s.all()) != 1 {
		t.Fatal("spawned after disposal")
	}
}

func TestExecutorCommandLine(t *testing.T) {
	if got := newExecutor(newSubprocess(), 5000).CommandLine([]string{"auth", "show", "--status"}); got != "fixture-cli auth show --status" {
		t.Fatal(got)
	}
}
