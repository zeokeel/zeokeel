// Ports DSH packages/shell/tool-bash/tests/tools.spec.ts (`background
// execution through the job runtime`) and tests/background.spec.ts
// (`foreground commands as jobs`): the job-backed surface of the tool against
// the REAL job registry, controller and shell tools.

package toolbash

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/jobs/jobs"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	"github.com/zeokeel/zeokeel/packages/shell/shell"
)

// jobsHarness is the full harness: the generic job runtime, its controller,
// the real local bash executor and this package.
func jobsHarness(t *testing.T) *env {
	t.Helper()
	return base(t).withFs(t.TempDir()).withJobs().withAgents().withSubprocess().withBash(nil).toolBash(nil)
}

// currentID is the newest job id the real registry returned, settled included.
func currentID(t *testing.T, e *env, owner *sessionID) string {
	t.Helper()
	listed := e.jobRegistry().List(owner)
	if len(listed) == 0 {
		t.Fatal("no job was registered")
	}
	return string(listed[len(listed)-1].ID)
}

// callUntilText repeats one call until its text contains expected.
func (e *env) callUntilText(agent coreagent.Agent, name string, args map[string]any, expected string) toolsResult {
	e.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var last toolsResult
	for time.Now().Before(deadline) {
		result := e.call(agent, name, args)
		last = toolsResult{IsError: result.IsError, text: text(result)}
		if strings.Contains(last.text, expected) {
			return last
		}
		time.Sleep(20 * time.Millisecond)
	}
	e.t.Fatalf("%s never contained %q; last = %q", name, expected, last.text)
	return last
}

// sessionID aliases the owner key the job registry fences reads with.
type sessionID = session.SessionID

// toolsResult is the projected result a poll keeps.
type toolsResult struct {
	IsError bool
	text    string
}

func TestRunInBackgroundAcksWithTheJobIDReadableThroughTheRealJobOutput(t *testing.T) {
	e := jobsHarness(t)
	started := e.call(nil, "bash", map[string]any{"command": "echo bg-ok", "description": "test command", "run_in_background": true})
	if started.IsError {
		t.Fatalf("%s", text(started))
	}
	id := currentID(t, e, nil)
	var value BackgroundValue
	if err := unmarshalResult(t, started, &value); err != nil {
		t.Fatal(err)
	}
	if value.Kind != KindBackground || value.JobID != id {
		t.Fatalf("%+v", value)
	}
	if got, want := text(started), "started background job "+id; got != want {
		t.Fatalf("%q != %q", got, want)
	}
	read := e.callUntilText(nil, "job_output", map[string]any{"job_id": id}, "bg-ok")
	if read.IsError {
		t.Fatalf("%s", read.text)
	}
	final := e.callUntilText(nil, "job_output", map[string]any{"job_id": id}, "[status: completed, exit code: 0]")
	if final.IsError {
		t.Fatalf("%s", final.text)
	}
}

func TestARunningBackgroundJobIsKillableThroughTheRealJobKill(t *testing.T) {
	e := jobsHarness(t)
	e.call(nil, "bash", map[string]any{"command": "sleep 60", "description": "test command", "run_in_background": true})
	id := currentID(t, e, nil)
	killed := e.call(nil, "job_kill", map[string]any{"job_id": id})
	if got, want := text(killed), "requested cancellation of job "+id; got != want {
		t.Fatalf("%q != %q", got, want)
	}
	final := e.callUntilText(nil, "job_output", map[string]any{"job_id": id, "wait": true}, "[status: killed, signal: SIGTERM]")
	if final.IsError {
		t.Fatalf("%s", final.text)
	}
}

func TestASelfSignalBackgroundExitIsReportedAsKilled(t *testing.T) {
	e := jobsHarness(t)
	e.call(nil, "bash", map[string]any{"command": "kill -TERM $$", "description": "test command", "run_in_background": true})
	id := currentID(t, e, nil)
	final := e.callUntilText(nil, "job_output", map[string]any{"job_id": id, "wait": true}, "[status: killed, signal: SIGTERM]")
	if final.IsError {
		t.Fatalf("%s", final.text)
	}
}

func TestABackgroundJobStartedByAnAgentIsRegisteredWithThatAgentAsOwner(t *testing.T) {
	e := jobsHarness(t)
	agent := e.sandboxAgent("", "")
	e.register(agent)
	started := e.call(agent, "bash", map[string]any{"command": "sleep 60", "description": "test command", "run_in_background": true})
	owner := agent.ID()
	id := currentID(t, e, &owner)
	if got, want := text(started), "started background job "+id; got != want {
		t.Fatalf("%q != %q", got, want)
	}
	anon := e.call(nil, "job_output", map[string]any{"job_id": id})
	if !anon.IsError || !strings.Contains(text(anon), "belongs to another session") {
		t.Fatalf("%s", text(anon))
	}
	if killed := e.call(agent, "job_kill", map[string]any{"job_id": id}); killed.IsError {
		t.Fatalf("%s", text(killed))
	}
	// Await the settlement so no orphan is left behind.
	e.callUntilText(agent, "job_output", map[string]any{"job_id": id, "wait": true}, "status")
}

func TestFailsLoudWhenTheJobRuntimeIsNotLoaded(t *testing.T) {
	e := foregroundOnly(t)
	result := e.call(nil, "bash", map[string]any{"command": "sleep 60", "description": "test command", "run_in_background": true})
	if !result.IsError || info(result).Name != "ToolContextUnavailableError" || info(result).Code != "TOOL_CONTEXT_UNAVAILABLE" {
		t.Fatalf("%s %+v", text(result), info(result))
	}
	if !strings.Contains(text(result), "background jobs unavailable: load @deepseek-ai/dsh-jobs and @deepseek-ai/dsh-tool-jobs") {
		t.Fatalf("%s", text(result))
	}
}

func TestEnableRunInBackgroundFalseRemovesTheParameterAndRejectsTheCall(t *testing.T) {
	e := base(t).withFs(t.TempDir()).withSubprocess().withBash(nil).toolBash(map[string]any{"enableRunInBackground": false})
	definition := e.definition("bash")
	order := propertyOrder(t, definition.Parameters)
	if strings.Join(order, ",") != "description,command,timeoutMs,workdir" {
		t.Fatalf("property order = %v", order)
	}
	if strings.Contains(definition.Description, "run_in_background") {
		t.Fatalf("description = %q", definition.Description)
	}
	forced := e.call(nil, "bash", map[string]any{"command": "echo hi", "description": "test command", "run_in_background": true})
	if !forced.IsError || info(forced).Name != "ToolArgsError" || info(forced).Code != "INVALID_ARGS" {
		t.Fatalf("%s %+v", text(forced), info(forced))
	}
	if !strings.Contains(text(forced), "invalid arguments: run_in_background is disabled for this deployment (enableRunInBackground: false)") {
		t.Fatalf("%s", text(forced))
	}
	if foreground := e.call(nil, "bash", map[string]any{"command": "echo hi", "description": "test command"}); foreground.IsError {
		t.Fatalf("%s", text(foreground))
	}
}

func TestACommandThatFinishesWithinTheWaitReturnsTheForegroundResultAndLeavesNoJob(t *testing.T) {
	e := jobsHarness(t)
	var seen eventLog
	e.jobRegistry().Events().Subscribe(jobs.JobEventFilter{Owners: "all"}, func(event jobs.JobEvent) {
		if event.Type == jobs.EventSettled {
			seen.add("settled:" + boolText(event.Awaited))
			return
		}
		seen.add(event.Type)
	})
	result := e.call(nil, "bash", map[string]any{"command": `printf "done\n"; printf "warn\n" >&2`, "description": "test command"})
	if result.IsError {
		t.Fatalf("%s", text(result))
	}
	if got, want := text(result), "done\n[stderr]\nwarn\n"; got != want {
		t.Fatalf("%q != %q", got, want)
	}
	if listed := e.jobRegistry().List(nil); len(listed) != 0 {
		t.Fatalf("jobs = %+v", listed)
	}
	// Registered at the start, settled while awaited, removed with the result.
	var filtered []string
	for _, event := range seen.list() {
		if event != jobs.EventOutput {
			filtered = append(filtered, event)
		}
	}
	if strings.Join(filtered, ",") != "registered,settled:true,removed" {
		t.Fatalf("events = %v", filtered)
	}
}

func TestKeepsATimedOutForegroundCommandRunningAsItsJobHandingOverTheOutputSoFar(t *testing.T) {
	e := jobsHarness(t)
	result := e.call(nil, "bash", map[string]any{
		"command": `printf "early-output\n"; sleep 5`, "description": "test command", "timeoutMs": 300,
	})
	var value PromotedValue
	if err := unmarshalResult(t, result, &value); err != nil {
		t.Fatal(err)
	}
	if value.Kind != KindPromoted {
		t.Fatalf("%s", text(result))
	}
	body := text(result)
	if !strings.Contains(body, "early-output") || !strings.Contains(body, "[still running after 300ms; moved to background job "+value.JobID+"]") {
		t.Fatalf("%q", body)
	}
	if strings.Index(body, "early-output") > strings.Index(body, "[still running") {
		t.Fatalf("%q", body)
	}
	// The hand-over was one consuming read: the next read repeats nothing.
	read, err := e.jobRegistry().Read(jobs.JobID(value.JobID), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(read.Chunks) != 0 {
		t.Fatalf("chunks = %+v", read.Chunks)
	}
	if _, err := e.jobRegistry().Kill(jobs.JobID(value.JobID), nil, "test cleanup"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		view, err := e.jobRegistry().Get(jobs.JobID(value.JobID), nil)
		if err == nil && view.Status == jobs.StatusKilled {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the promoted job never settled killed")
}

func TestAWaitThatExpiresBeforeTheProcessSpawnedEndsAsThePreparationTimeout(t *testing.T) {
	e := base(t).withFs(t.TempDir()).withJobs().withAgents().withSubprocess()
	executor := &blockingExecutor{}
	e.withShell(executor)
	e.toolBash(nil)
	result := e.call(nil, "bash", map[string]any{"command": "sleep 30", "description": "test command", "timeoutMs": 250})
	if result.IsError {
		t.Fatalf("%s", text(result))
	}
	var value ForegroundValue
	if err := unmarshalResult(t, result, &value); err != nil {
		t.Fatal(err)
	}
	if value.Kind != KindForeground || value.ExitCode != nil || value.Signal == nil || !value.TimedOut || value.Aborted || value.TimeoutMs != 250 {
		t.Fatalf("%+v", value)
	}
	if got, want := text(result), "(no output)\n[timed out after 250ms]\n[exit code: null]"; got != want {
		t.Fatalf("%q != %q", got, want)
	}
	if listed := e.jobRegistry().List(nil); len(listed) != 0 {
		t.Fatalf("jobs = %+v", listed)
	}
	if executor.starts != 1 {
		t.Fatalf("starts = %d", executor.starts)
	}
}

func TestCancellingTheCallKillsItsJobAndReportsTheStructuredAbort(t *testing.T) {
	e := jobsHarness(t)
	var seen eventLog
	e.jobRegistry().Events().Subscribe(jobs.JobEventFilter{Owners: "all"}, func(event jobs.JobEvent) {
		if event.Type == jobs.EventSettled {
			detail := ""
			if event.Job != nil && event.Job.Detail != nil {
				detail = *event.Job.Detail
			}
			status := ""
			if event.Job != nil {
				status = event.Job.Status
			}
			seen.add("settled:" + status + ":" + detail + ":" + boolText(event.Awaited))
			return
		}
		if event.Type != jobs.EventOutput {
			seen.add(event.Type)
		}
	})
	signal, cancel := context.WithCancel(context.Background())
	go func() {
		// Wait until the command's process published its first line, so the
		// kill reaches a live process (the signal detail is then SIGTERM)
		// instead of preparing one that never started.
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			var id jobs.JobID
			if listed := e.jobRegistry().List(nil); len(listed) > 0 {
				id = listed[0].ID
			}
			if id != "" {
				if read, err := e.jobRegistry().ReadAt(id, 0, nil); err == nil {
					text := ""
					for _, chunk := range read.Chunks {
						text += chunk.Text
					}
					if strings.Contains(text, "started") {
						break
					}
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
	}()
	result := e.callSignal(signal, nil, "bash", map[string]any{"command": `printf "started\n"; sleep 30`, "description": "test command"})
	if !result.IsError || info(result).Name != "AbortError" || info(result).Code != tools.ToolAborted {
		t.Fatalf("%s %+v", text(result), info(result))
	}
	// The kill is this call's own: the settlement was awaited (so no notice
	// follows the abort the result already carries) and the record left.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if len(e.jobRegistry().List(nil)) == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	joined := strings.Join(seen.list(), ",")
	if !strings.Contains(joined, "registered") || !strings.Contains(joined, "stopping") ||
		!strings.Contains(joined, "settled:killed:signal: SIGTERM; tool call aborted:true") || !strings.Contains(joined, "removed") {
		t.Fatalf("events = %v", seen.list())
	}
}

// blockingExecutor is a non-confining executor whose preparation only ends
// with the job's own cancellation.
type blockingExecutor struct {
	starts int
}

func (b *blockingExecutor) SandboxMode() sandbox.SandboxMode { return "" }

func (b *blockingExecutor) Resolve(request shell.ShellExecRequest) (shell.ShellExecSpec, error) {
	spec := shell.ShellExecSpec{Command: request.Command, TimeoutMs: 1000, OnExpiry: shell.ExpiryKill, StdoutMaxBytes: 64_000, Signal: request.Signal}
	if request.OnExpiry != "" {
		spec.OnExpiry = request.OnExpiry
	}
	if request.TimeoutMs != nil {
		spec.TimeoutMs = *request.TimeoutMs
	}
	if request.Workdir != nil {
		spec.Workdir = *request.Workdir
	}
	return spec, nil
}

func (b *blockingExecutor) Execute(spec shell.ShellExecSpec) (shell.ShellExecution, error) {
	b.starts++
	if spec.Signal == nil {
		return nil, errors.New("blockingExecutor: no signal")
	}
	<-spec.Signal.Done()
	return nil, errors.New("fixture preparation aborted")
}

// eventLog collects job events delivered from the registry's dispatch
// goroutine.
type eventLog struct {
	mu     sync.Mutex
	events []string
}

func (l *eventLog) add(event string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, event)
}

func (l *eventLog) list() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string{}, l.events...)
}

// boolText renders a bool the way the JS template literal does.
func boolText(value bool) string {
	if value {
		return "true"
	}
	return "false"
}

// TestRunsUnderTheDeadlineKillWhenTheRegistryRefusesTheJob is DSH's `runs
// under the deadline kill when the registry refuses the job at its start`:
// the per-owner admission budget is saturated, the promotion attempt is
// refused, and the timed-out command is killed in the foreground instead.
func TestRunsUnderTheDeadlineKillWhenTheRegistryRefusesTheJob(t *testing.T) {
	e := jobsHarness(t)
	settlers := make([]chan struct{}, 0, 10)
	for index := range 10 {
		settle := make(chan struct{})
		settlers = append(settlers, settle)
		if _, err := e.jobRegistry().Start(jobs.JobSpec{
			Kind:  "bash",
			Label: fmt.Sprintf("filler-%d", index),
			Run: func(jobs.JobHandle) (jobs.JobHooks, error) {
				return jobs.JobHooks{
					Cancel: func(string) error {
						select {
						case <-settle:
						default:
							close(settle)
						}
						return nil
					},
					Done: func() (jobs.JobOutcome, error) {
						<-settle
						return jobs.JobOutcome{Status: "killed"}, nil
					},
				}, nil
			},
		}); err != nil {
			t.Fatal(err)
		}
	}
	result := e.call(nil, "bash", map[string]any{"command": "sleep 30", "description": "test command", "timeoutMs": 250.0})
	body := text(result)
	if !strings.Contains(body, "[timed out after 250ms]") {
		t.Fatalf("%q", body)
	}
	if strings.Contains(body, "moved to background job") {
		t.Fatalf("%q", body)
	}
	if listed := e.jobRegistry().List(nil); len(listed) != 10 {
		t.Fatalf("jobs = %d", len(listed))
	}
	for _, settle := range settlers {
		select {
		case <-settle:
		default:
			close(settle)
		}
	}
}
