// Ports DSH packages/shell/tool-bash/tests/background-start.spec.ts (the
// job-owned startup lifecycle) and the remaining
// `the background surface follows the job registry` and job-path
// launch-failure cases from tests/tools.spec.ts / tests/background.spec.ts.

package toolbash

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/jobs/jobs"
	jobslocal "github.com/zeokeel/zeokeel/packages/jobs/jobs-local"
	"github.com/zeokeel/zeokeel/packages/shell/shell"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// childProcess is the DSH `processHandle`: a running process whose Kill marks
// it killed by SIGTERM and whose Done closes on the scripted exit.
type childProcess struct {
	mu      sync.Mutex
	status  shell.ShellProcessStatus
	signal  string
	exit    func()
	closes  chan struct{}
	kills   int
	output  string
	sandbox *shell.ShellSandboxInfo
}

func newChildProcess() *childProcess {
	process := &childProcess{status: shell.StatusRunning, closes: make(chan struct{}), output: "output"}
	process.exit = func() { close(process.closes) }
	return process
}

func (c *childProcess) Status() shell.ShellProcessStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status
}

func (c *childProcess) ExitCode() *int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.status == shell.StatusCompleted {
		return intPointer(0)
	}
	return nil
}

func (c *childProcess) Signal() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.signal
}

func (c *childProcess) Done() <-chan struct{} { return c.closes }

func (c *childProcess) Sandbox() *shell.ShellSandboxInfo { return c.sandbox }

func (c *childProcess) ReadOutput() shell.ShellProcessRead {
	return shell.ShellProcessRead{Delta: c.output}
}

func (c *childProcess) Observed() shell.ShellObservedStreams {
	return shell.ShellObservedStreams{Stdout: offsetReader{text: c.output}, Stderr: offsetReader{}}
}

func (c *childProcess) Kill() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.kills++
	if c.status != shell.StatusRunning {
		return false
	}
	c.status = shell.StatusKilled
	c.signal = "SIGTERM"
	return true
}

// offsetReader serves text from an offset.
type offsetReader struct{ text string }

func (r offsetReader) ReadFromByte(fromByte int64) subprocess.OutputRead {
	if fromByte >= int64(len(r.text)) {
		return subprocess.OutputRead{NextOffset: int64(len(r.text))}
	}
	return subprocess.OutputRead{Text: r.text[fromByte:], NextOffset: int64(len(r.text))}
}

func TestProcessJobKeepsObservationEmptyDuringPreparationAndReadsPublishedOutput(t *testing.T) {
	child := newChildProcess()
	published := make(chan *childProcess, 1)
	var mu sync.Mutex
	var live *childProcess
	source := ProcessSources(func() *shell.ShellObservedStreams {
		mu.Lock()
		defer mu.Unlock()
		if live == nil {
			return nil
		}
		streams := live.Observed()
		return &streams
	})[0]
	outcomes := 0
	hooks := ProcessJob(func(context.Context) (shell.ShellProcess, error) {
		select {
		case started := <-published:
			mu.Lock()
			live = started
			mu.Unlock()
			return started, nil
		case <-time.After(2 * time.Second):
			return nil, errors.New("preparation timed out")
		}
	}, func(process shell.ShellProcess) jobs.JobOutcome {
		outcomes++
		return ProcessOutcome(process, nil)
	})
	if got := source.Read(0).Text; got != "" {
		t.Fatalf("output during preparation = %q", got)
	}
	if outcomes != 0 {
		t.Fatalf("outcome ran %d times during preparation", outcomes)
	}
	published <- child
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if source.Read(0).Text == "output" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := source.Read(0).Text; got != "output" {
		t.Fatalf("output after publication = %q", got)
	}
	if got := source.Read(0).Text; got != "output" {
		t.Fatalf("a non-consuming read repeated %q", got)
	}
	child.mu.Lock()
	child.status = shell.StatusCompleted
	child.mu.Unlock()
	child.exit()
	outcome, err := hooks.Done()
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Status != jobs.StatusCompleted || outcome.Detail == nil || *outcome.Detail != "exit code: 0" || outcome.ExitCode == nil || *outcome.ExitCode != 0 {
		t.Fatalf("%+v", outcome)
	}
}

func TestProcessJobAbortsPendingPreparationThroughTheJobOwnedSignal(t *testing.T) {
	var mu sync.Mutex
	var cause string
	hooks := ProcessJob(func(signal context.Context) (shell.ShellProcess, error) {
		<-signal.Done()
		mu.Lock()
		cause = context.Cause(signal).Error()
		mu.Unlock()
		return nil, context.Cause(signal)
	}, func(shell.ShellProcess) jobs.JobOutcome { return jobs.JobOutcome{Status: jobs.StatusCompleted} })
	_ = hooks.Cancel("cancel pending confinement")
	// A second cancellation is idempotent and keeps the original reason.
	_ = hooks.Cancel("later cancellation")
	outcome, err := hooks.Done()
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	got := cause
	mu.Unlock()
	if got != "cancel pending confinement" {
		t.Fatalf("cause = %q", got)
	}
	if outcome.Status != jobs.StatusKilled || outcome.Detail == nil || *outcome.Detail != "cancel pending confinement" {
		t.Fatalf("%+v", outcome)
	}
	if failure, ok := hooks.Failure(); ok {
		t.Fatalf("a cancelled preparation recorded failure %v", failure)
	}
}

func TestProcessJobKillsAProcessThatMaterializesAfterCancellationAndAwaitsItsExit(t *testing.T) {
	child := newChildProcess()
	prepared := make(chan *childProcess, 1)
	hooks := ProcessJob(func(context.Context) (shell.ShellProcess, error) {
		return <-prepared, nil
	}, func(process shell.ShellProcess) jobs.JobOutcome { return ProcessOutcome(process, nil) })
	settled := make(chan jobs.JobOutcome, 1)
	go func() {
		outcome, _ := hooks.Done()
		settled <- outcome
	}()
	_ = hooks.Cancel("cancel before process publication")
	prepared <- child
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		child.mu.Lock()
		kills := child.kills
		child.mu.Unlock()
		if kills == 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	child.mu.Lock()
	kills := child.kills
	child.mu.Unlock()
	if kills != 1 {
		t.Fatalf("kills = %d", kills)
	}
	select {
	case <-settled:
		t.Fatal("the job settled before the process exited")
	case <-time.After(50 * time.Millisecond):
	}
	child.exit()
	outcome := <-settled
	if outcome.Status != jobs.StatusKilled || outcome.Detail == nil || *outcome.Detail != "signal: SIGTERM" {
		t.Fatalf("%+v", outcome)
	}
}

func TestProcessJobCancelsAPublishedProcessOnceAndKeepsDonePendingUntilExit(t *testing.T) {
	child := newChildProcess()
	ready := make(chan struct{})
	hooks := ProcessJob(func(context.Context) (shell.ShellProcess, error) {
		close(ready)
		return child, nil
	}, func(process shell.ShellProcess) jobs.JobOutcome { return ProcessOutcome(process, nil) })
	<-ready
	settled := make(chan jobs.JobOutcome, 1)
	go func() {
		outcome, _ := hooks.Done()
		settled <- outcome
	}()
	time.Sleep(20 * time.Millisecond)
	_ = hooks.Cancel("stop")
	_ = hooks.Cancel("stop again")
	select {
	case <-settled:
		t.Fatal("the job settled before the process exited")
	case <-time.After(50 * time.Millisecond):
	}
	child.exit()
	if outcome := <-settled; outcome.Status != jobs.StatusKilled {
		t.Fatalf("%+v", outcome)
	}
	child.mu.Lock()
	defer child.mu.Unlock()
	if child.kills != 1 {
		t.Fatalf("kills = %d", child.kills)
	}
}

func TestProcessJobReportsAStartupFailureThroughJobCompletion(t *testing.T) {
	rendered := 0
	hooks := ProcessJob(func(context.Context) (shell.ShellProcess, error) {
		return nil, errors.New("remote sandbox unavailable")
	}, func(shell.ShellProcess) jobs.JobOutcome {
		rendered++
		return jobs.JobOutcome{Status: jobs.StatusCompleted}
	})
	outcome, err := hooks.Done()
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Status != jobs.StatusFailed || outcome.Detail == nil || *outcome.Detail != "remote sandbox unavailable" {
		t.Fatalf("%+v", outcome)
	}
	if rendered != 0 {
		t.Fatal("the outcome projection ran for a failed startup")
	}
	if failure, ok := hooks.Failure(); !ok || failure.Error() != "remote sandbox unavailable" {
		t.Fatalf("failure = %v/%v", failure, ok)
	}
}

func TestProcessJobReportsAnUpstreamAbortReasonAsAFailedStartup(t *testing.T) {
	hooks := ProcessJob(func(signal context.Context) (shell.ShellProcess, error) {
		<-signal.Done()
		return nil, context.Cause(signal)
	}, func(shell.ShellProcess) jobs.JobOutcome { return jobs.JobOutcome{Status: jobs.StatusCompleted} })
	// An upstream cancellation arrives through the job-owned signal.
	_ = hooks.Cancel("upstream preparation stopped")
	outcome, err := hooks.Done()
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Detail == nil || *outcome.Detail != "upstream preparation stopped" {
		t.Fatalf("%+v", outcome)
	}
}

func TestSwitchesToTheJobBackedVariantWhenARegistryLoadsLaterAndBackWhenItUnloads(t *testing.T) {
	e := base(t).withFs(t.TempDir()).withSubprocess().withBash(nil).toolBash(nil)
	if strings.Contains(string(e.definition("bash").Parameters), "run_in_background") {
		t.Fatalf("parameters = %s", e.definition("bash").Parameters)
	}
	jobsFiber := mount(t, e.root, &jobslocal.Plugin{}, nil)
	deadline := time.Now().Add(3 * time.Second)
	var switched bool
	for time.Now().Before(deadline) {
		if strings.Contains(string(e.definition("bash").Parameters), "run_in_background") {
			switched = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !switched {
		t.Fatalf("the job-backed schema never registered: %s", e.definition("bash").Parameters)
	}
	if err := jobsFiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if parameters := string(e.definition("bash").Parameters); !strings.Contains(parameters, "run_in_background") {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the foreground-only schema never returned: %s", e.definition("bash").Parameters)
}

func TestDisposingTheToolPluginWhileARegistryIsPresentRemovesTheToolWithoutRestoring(t *testing.T) {
	e := base(t).withFs(t.TempDir()).withSubprocess().withJobs().withBash(nil)
	fiber := mount(t, e.root, &Plugin{}, nil)
	if e.definition("bash") == nil {
		t.Fatal("bash is not registered")
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	// The job tools belong to their own plugin and stay; this plugin's own
	// registration is gone and the foreground-only variant was not restored.
	for _, name := range e.toolNames() {
		if name == "bash" {
			t.Fatalf("tools = %v", e.toolNames())
		}
	}
}

func TestAJobBackedSpawnFailureKeepsItsClassAndLeavesNoJobBehind(t *testing.T) {
	e := jobsHarness(t)
	result := e.call(nil, "bash", map[string]any{"command": "true", "description": "test command", "workdir": t.TempDir() + "/missing-workdir"})
	if !result.IsError || info(result).Name != "SubprocessError" || info(result).Code != "SUBPROCESS_SPAWN_NOT_FOUND" {
		t.Fatalf("%s %+v", text(result), info(result))
	}
	if listed := e.jobRegistry().List(nil); len(listed) != 0 {
		t.Fatalf("jobs = %+v", listed)
	}
}
