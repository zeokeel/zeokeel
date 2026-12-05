// Port of DSH packages/util/ripgrep/tests/path.spec.ts and tests/stream.spec.ts.

package ripgrep

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

func resetResolution(t *testing.T) {
	t.Helper()
	saved := struct {
		goos       string
		executable func() (string, error)
		fileExists func(string) bool
		lookPath   func(string) (string, error)
	}{goos, executable, fileExists, lookPath}
	reset := func() {
		rgPathOnce = sync.Once{}
		rgPath, rgPathError = "", nil
	}
	reset()
	t.Cleanup(func() {
		goos, executable, fileExists, lookPath = saved.goos, saved.executable, saved.fileExists, saved.lookPath
		reset()
	})
}

func TestUsesTheNativeSidecarBesideTheCurrentExecutable(t *testing.T) {
	resetResolution(t)
	goos = "linux"
	executable = func() (string, error) { return "/runtime/dsh", nil }
	var probed []string
	fileExists = func(path string) bool { probed = append(probed, path); return true }
	got, err := ResolveRgPath()
	if err != nil || got != "/runtime/dsh-rg" || !slices.Equal(probed, []string{"/runtime/dsh-rg"}) {
		t.Fatalf("got %q %v probed %v", got, err, probed)
	}
}

func TestUsesAConventionalExecutableNameForTheWindowsSidecar(t *testing.T) {
	resetResolution(t)
	goos = "windows"
	if got := sidecarPath(`C:\runtime\deepseek-harness-sdk-runtime-win-x64.exe`); !strings.HasSuffix(got, "deepseek-harness-sdk-runtime-win-x64-rg.exe") {
		t.Fatalf("got %q", got)
	}
}

func TestFallsBackToRgOnPathWithoutASidecar(t *testing.T) {
	resetResolution(t)
	executable = func() (string, error) { return "/runtime/zeokeel", nil }
	fileExists = func(string) bool { return false }
	lookPath = func(name string) (string, error) { return "/usr/bin/" + name, nil }
	if got, err := ResolveRgPath(); err != nil || got != "/usr/bin/rg" {
		t.Fatalf("got %q %v", got, err)
	}
}

func TestReportsAMissingRipgrepOnceAndRemembersIt(t *testing.T) {
	resetResolution(t)
	fileExists = func(string) bool { return false }
	var lookups atomic.Int32
	lookPath = func(string) (string, error) { lookups.Add(1); return "", errors.New("not found") }
	for range 2 {
		if _, err := ResolveRgPath(); !errors.Is(err, ErrRipgrepNotFound) {
			t.Fatalf("err = %v", err)
		}
	}
	if lookups.Load() != 1 {
		t.Fatalf("resolved %d times", lookups.Load())
	}
}

// --- spawning ---

type spawnFunc func(subprocess.SpawnSpec) (subprocess.Handle, error)

func (f spawnFunc) Spawn(s subprocess.SpawnSpec) (subprocess.Handle, error) { return f(s) }

func TestForwardsExplicitSettingsAndPrependsNoConfig(t *testing.T) {
	resetResolution(t)
	executable = func() (string, error) { return "/runtime/dsh", nil }
	fileExists = func(string) bool { return true }
	child := &fakeHandle{}
	var seen subprocess.SpawnSpec
	got, err := SpawnRipgrep(spawnFunc(func(s subprocess.SpawnSpec) (subprocess.Handle, error) { seen = s; return child, nil }),
		subprocess.SpawnSpec{Argv: []string{"--files"}, Cwd: "/workspace"})
	if err != nil || got != subprocess.Handle(child) || seen.Cwd != "/workspace" || !slices.Equal(seen.Argv, []string{"/runtime/dsh-rg", "--no-config", "--files"}) {
		t.Fatalf("seen %+v err %v", seen, err)
	}
}

func TestPreservesSynchronousProviderFailures(t *testing.T) {
	resetResolution(t)
	executable = func() (string, error) { return "/runtime/dsh", nil }
	fileExists = func(string) bool { return true }
	failure := errors.New("cannot spawn")
	if _, err := SpawnRipgrep(spawnFunc(func(subprocess.SpawnSpec) (subprocess.Handle, error) { return nil, failure }), subprocess.SpawnSpec{Cwd: "/"}); err != failure {
		t.Fatalf("err = %v", err)
	}
}

// --- incremental stdout records ---

type outcome = subprocess.Outcome

// fakeHandle implements the subprocess.Handle methods ReadRipgrepLines uses;
// the embedded nil interface panics on any other call.
type fakeHandle struct {
	subprocess.Handle
	stdout      io.ReadCloser
	done        func() (outcome, error)
	terminated  atomic.Int32
	waited      atomic.Int32
	waitForExit func()
}

func (h *fakeHandle) Stdout() io.ReadCloser { return h.stdout }
func (h *fakeHandle) Done() (outcome, error) {
	if h.done == nil {
		return outcome{}, nil
	}
	return h.done()
}
func (h *fakeHandle) Terminate() { h.terminated.Add(1) }
func (h *fakeHandle) WaitForExit(context.Context) (bool, error) {
	h.waited.Add(1)
	if h.waitForExit != nil {
		h.waitForExit()
	}
	return true, nil
}

// chunks streams the given chunks one Read at a time.
type chunks struct{ parts [][]byte }

func (c *chunks) Read(p []byte) (int, error) {
	if len(c.parts) == 0 {
		return 0, io.EOF
	}
	n := copy(p, c.parts[0])
	c.parts[0] = c.parts[0][n:]
	if len(c.parts[0]) == 0 {
		c.parts = c.parts[1:]
	}
	return n, nil
}
func (c *chunks) Close() error { return nil }

func from(parts ...string) io.ReadCloser {
	c := &chunks{}
	for _, part := range parts {
		c.parts = append(c.parts, []byte(part))
	}
	return c
}

func collect(lines *[]string, keep bool) func(string) (bool, error) {
	return func(line string) (bool, error) { *lines = append(*lines, line); return keep, nil }
}

func TestDecodesSplitUTF8AndDelimiterChunksIncludingAnUnterminatedFinalRecord(t *testing.T) {
	bytes := "雪\x00two\x00tail"
	child := &fakeHandle{stdout: from(bytes[:1], bytes[1:4], bytes[4:])}
	var lines []string
	result, err := ReadRipgrepLines(child, 0, collect(&lines, true))
	if err != nil || result.Stopped || result.Outcome != (outcome{}) {
		t.Fatalf("result %+v err %v", result, err)
	}
	if !slices.Equal(lines, []string{"雪", "two", "tail"}) || child.terminated.Load() != 0 || child.waited.Load() != 1 {
		t.Fatalf("lines %q terminated %d waited %d", lines, child.terminated.Load(), child.waited.Load())
	}
}

func TestStopsCallbacksAtTheCapWhileDrainingSubsequentChunks(t *testing.T) {
	child := &fakeHandle{stdout: from("one\ntwo\n", "three\n")}
	var lines []string
	result, err := ReadRipgrepLines(child, '\n', collect(&lines, false))
	if err != nil || !result.Stopped || !slices.Equal(lines, []string{"one"}) || child.terminated.Load() != 1 {
		t.Fatalf("result %+v lines %q", result, lines)
	}
}

func TestAcceptsAnEmptyStreamAndCanStopAtTheFinalUnterminatedRecord(t *testing.T) {
	empty := &fakeHandle{stdout: from()}
	var lines []string
	if result, err := ReadRipgrepLines(empty, '\n', collect(&lines, true)); err != nil || result.Stopped || len(lines) != 0 {
		t.Fatalf("result %+v lines %q", result, lines)
	}
	child := &fakeHandle{stdout: from("last")}
	if result, err := ReadRipgrepLines(child, '\n', collect(&lines, false)); err != nil || !result.Stopped || child.terminated.Load() != 1 {
		t.Fatalf("result %+v", result)
	}
}

func TestReplacesInvalidUTF8(t *testing.T) {
	child := &fakeHandle{stdout: from("a\xffb\n")}
	var lines []string
	if _, err := ReadRipgrepLines(child, '\n', collect(&lines, true)); err != nil || lines[0] != "a\uFFFDb" {
		t.Fatalf("lines %q", lines)
	}
}

func TestTerminatesAHandleWithoutPipedStdoutAndWaitsForItsOutcome(t *testing.T) {
	child := &fakeHandle{done: func() (outcome, error) { return outcome{}, errors.New("launch failure") }}
	_, err := ReadRipgrepLines(child, '\n', func(string) (bool, error) { return true, nil })
	if err == nil || err.Error() != "ripgrep requires piped stdout" || child.terminated.Load() != 1 || child.waited.Load() != 1 {
		t.Fatalf("err %v", err)
	}
}

func TestPropagatesCallbackFailuresAfterTerminatingAndAwaitingCleanup(t *testing.T) {
	child := &fakeHandle{stdout: from("line\n")}
	failure := errors.New("consumer failed")
	_, err := ReadRipgrepLines(child, '\n', func(string) (bool, error) { return false, failure })
	if err != failure || child.terminated.Load() != 1 || child.waited.Load() != 1 {
		t.Fatalf("err %v", err)
	}
}

func TestSettlesAProviderFailureEvenIfStdoutStaysOpen(t *testing.T) {
	reader, writer := io.Pipe()
	defer writer.Close()
	failure := errors.New("provider failed")
	child := &fakeHandle{stdout: reader, done: func() (outcome, error) { return outcome{}, failure }}
	_, err := ReadRipgrepLines(child, '\n', func(string) (bool, error) { return true, nil })
	if err != failure || child.terminated.Load() != 1 {
		t.Fatalf("err %v", err)
	}
	if _, writeErr := writer.Write([]byte("x")); writeErr == nil {
		t.Fatal("stdout not destroyed")
	}
}

func TestWaitsForTheManagedProcessRangeAfterStdoutAndTheOutcomeFinish(t *testing.T) {
	release := make(chan struct{})
	entered := make(chan struct{})
	child := &fakeHandle{stdout: from("line\n"), waitForExit: func() { close(entered); <-release }}
	var settled atomic.Bool
	done := make(chan struct{})
	go func() {
		_, _ = ReadRipgrepLines(child, '\n', func(string) (bool, error) { return true, nil })
		settled.Store(true)
		close(done)
	}()
	<-entered
	if settled.Load() {
		t.Fatal("settled before the managed range emptied")
	}
	close(release)
	<-done
}
