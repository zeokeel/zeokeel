// Held-input lifecycle cases of DSH
// packages/experimental/cua/tests/run-code-composition.spec.ts. DSH's
// vi.spyOn seams map to Go listeners (tools/execute, tools/post-execute,
// tools/result), the native fixture's controlled replies, a Session append
// veto, and a log exporter.

package cua

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	toolregistryptc "github.com/zeokeel/zeokeel/packages/core/tool-registry-ptc"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// heldComposition is the spec's `setup(programs, 'macos', undefined, true, true)`.
func heldComposition(t *testing.T, programs []string) *composition {
	t.Helper()
	return setupComposition(t, programs, compositionOptions{presetFree: true, heldInputState: true})
}

// signalOnce is a PromiseWithResolvers<void>.
type signalOnce struct {
	once sync.Once
	ch   chan struct{}
}

func newSignal() *signalOnce { return &signalOnce{ch: make(chan struct{})} }
func (s *signalOnce) fire()  { s.once.Do(func() { close(s.ch) }) }
func (s *signalOnce) wait()  { <-s.ch }
func (s *signalOnce) fired() bool {
	select {
	case <-s.ch:
		return true
	default:
		return false
	}
}

func waitFor(t *testing.T, what string, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(60 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// background runs the turn and returns its completion.
func (c *composition) background() <-chan error {
	done := make(chan error, 1)
	go func() { done <- c.run() }()
	return done
}

func awaitRun(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(2 * time.Minute):
		t.Fatal("turn did not settle")
	}
}

// agentErrors records `agent/error` payload errors.
func (c *composition) agentErrors() func() []error {
	c.t.Helper()
	var mu sync.Mutex
	var errs []error
	if _, err := agent.OnError(c.ctx, func(payload agent.ErrorPayload) error {
		mu.Lock()
		errs = append(errs, payload.Error)
		mu.Unlock()
		return nil
	}); err != nil {
		c.t.Fatal(err)
	}
	return func() []error {
		mu.Lock()
		defer mu.Unlock()
		return append([]error(nil), errs...)
	}
}

func errorCode(err error) string {
	var native *NativeError
	if errors.As(err, &native) && native.HarnessError != nil {
		return native.Code
	}
	return ""
}

func hasCode(errs []error, code string) bool {
	for _, err := range errs {
		if errorCode(err) == code {
			return true
		}
	}
	return false
}

// nextReleaseNotice resolves when the Agent's inbox receives a
// `cua-inputs-released` notice, capturing the fixture events at that point.
func (c *composition) nextReleaseNotice() (*signalOnce, func() []string) {
	c.t.Helper()
	recorded := newSignal()
	var mu sync.Mutex
	var events []string
	if _, err := agent.OnInboxInserted(c.ctx, func(payload agent.InboxInsertedPayload) error {
		if payload.Agent == c.agent && payload.Message.Source.Kind == "cua-inputs-released" {
			mu.Lock()
			if events == nil {
				events = c.native.snapshotEvents()
			}
			mu.Unlock()
			recorded.fire()
		}
		return nil
	}); err != nil {
		c.t.Fatal(err)
	}
	return recorded, func() []string { mu.Lock(); defer mu.Unlock(); return events }
}

func (c *composition) nextStepKinds() []string {
	out := []string{}
	for _, message := range c.agent.Inbox().NextStep() {
		out = append(out, message.Source.Kind)
	}
	return out
}

func (c *composition) historyJSON() string {
	messages, _ := c.agent.Session().DeriveMessages()
	return mustJSON(messages)
}

// releasedSpliced reports whether a `cua-inputs-released` notice entered the inbox log.
func (c *composition) releasedSpliced() bool {
	for _, event := range c.events(agent.EventInboxSpliced) {
		if strings.Contains(mustJSON(event["inserted"]), `"cua-inputs-released"`) {
			return true
		}
	}
	return false
}

func (c *composition) countCalls(methods ...string) int {
	count := 0
	for _, call := range c.native.snapshotCalls() {
		for _, method := range methods {
			if call.Method == method {
				count++
			}
		}
	}
	return count
}

func (c *composition) lastRequestJSON() string {
	requests := c.model.snapshot()
	if len(requests) == 0 {
		return ""
	}
	return mustJSON(requests[len(requests)-1].Messages)
}

// admittedCua resolves when a nested `cua` execution enters the pipeline
// (DSH resolves after calling next() without awaiting it).
func (c *composition) admittedCua() *signalOnce {
	c.t.Helper()
	admitted := newSignal()
	if _, err := tools.OnExecute(c.ctx, func(_ context.Context, exec *tools.ToolExecution, next func() (tools.ToolExecutionResult, error)) (tools.ToolExecutionResult, error) {
		if exec.Name == "cua" {
			admitted.fire()
		}
		return next()
	}); err != nil {
		c.t.Fatal(err)
	}
	return admitted
}

// mountRunCode mounts the agent-scoped PTC registry that offers run_code.
func (c *composition) mountRunCode() {
	c.t.Helper()
	fiber, err := c.agent.Ctx().Plugin(&toolregistryptc.Plugin{}, nil)
	if err != nil {
		c.t.Fatal(err)
	}
	if err := fiber.AwaitSettled(); err != nil || fiber.State() != cordis.Active {
		c.t.Fatalf("run_code registry: %v %v", fiber.State(), err)
	}
	c.model.setToolName("run_code")
}

func blockDecision(text string, info *tools.ToolErrorInfo) tools.PostToolDecision {
	return tools.PostToolDecision{Kind: tools.DecisionBlock, Feedback: []llm.ContentBlock{llm.TextBlock(text)}, Info: info}
}

func TestRunCodePublishesThePolicyErrorWhileSubsequentCuaWaitsForCleanup(t *testing.T) {
	for _, tc := range []struct{ tool, cleanup string }{
		{"run_code", "confirmed"}, {"cua_run_code", "confirmed"}, {"cua_run_code", "refused"},
	} {
		t.Run(tc.tool+"/"+tc.cleanup, func(t *testing.T) {
			program := func(code string) string {
				if tc.tool == "run_code" {
					return "await tools.cua_run_code({ code: " + mustJSON(code) + `, description: "Use the fixture" })`
				}
				return code
			}
			f := heldComposition(t, []string{program(holdProgram)})
			if tc.tool == "run_code" {
				f.mountRunCode()
			}
			var policyMu sync.Mutex
			policy := true
			if _, err := tools.OnPostExecuteWithOptions(f.ctx, cordis.EventOptions{Prepend: true}, func(_ context.Context, exec *tools.ToolExecution, _ tools.ToolExecutionResult, next func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
				policyMu.Lock()
				active := policy
				policyMu.Unlock()
				if active && exec.Name == tc.tool {
					return blockDecision("Policy rejected output", &tools.ToolErrorInfo{Name: "HookError", Code: "HOOK_BLOCKED"}), nil
				}
				return next()
			}); err != nil {
				t.Fatal(err)
			}
			// DSH spies on NativeClient.request for the sendKeyEvent signal; the
			// nested cua execution's signal is the same cancellation.
			var signalMu sync.Mutex
			var keySignal context.Context
			var stoppedAtResult *bool
			if _, err := tools.OnResult(f.ctx, func(exec *tools.ToolExecution, result tools.ToolExecutionResult) error {
				signalMu.Lock()
				defer signalMu.Unlock()
				if exec.Name == "cua" && keySignal == nil && strings.Contains(string(exec.Arguments), "sendKeyEvent") {
					keySignal = exec.Signal
				}
				if exec.Name == tc.tool && result.IsError && keySignal != nil {
					stopped := keySignal.Err() != nil
					stoppedAtResult = &stopped
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			reported := f.agentErrors()
			notice, _ := f.nextReleaseNotice()
			release := f.native.controlNext("releaseHeldInputs", false, false)
			running := f.background()
			waitFor(t, "release request", release.entered)
			var following <-chan error
			before := len(f.native.snapshotCalls())
			func() {
				defer func() {
					if tc.cleanup == "refused" {
						release.reply(map[string]any{"code": "INPUT_CLEANUP_FAILED", "message": "Fixture refused release"})
					} else {
						release.reply(nil)
					}
				}()
				awaitRun(t, running)
				signalMu.Lock()
				expectTrue(t, stoppedAtResult != nil && *stoppedAtResult, "nested signal not aborted at the result")
				signalMu.Unlock()
				expectTrue(t, reflect.DeepEqual(f.native.heldKeys(), []string{"w"}), "%v", f.native.heldKeys())
				results := f.events(session.EventToolResult)
				expectTrue(t, len(results) > 0, "no tool result")
				first := mustJSON(results[0])
				expectTrue(t, strings.Contains(first, `"code":"HOOK_BLOCKED"`) && strings.Contains(first, `"isError":true`) &&
					strings.Contains(first, `"text":"Policy rejected output"`), "%s", first)
				requests := f.model.snapshot()
				expectTrue(t, !strings.Contains(mustJSON(requests[1].Messages), "CUA inputs were released"), "release notice before cleanup")
				expectTrue(t, len(f.reminders("cua-held-inputs")) == 0, "%q", f.reminders("cua-held-inputs"))
				policyMu.Lock()
				policy = false
				policyMu.Unlock()
				admitted := f.admittedCua()
				f.model.restart([]string{program(`await app.sendKeyEvent("d", "down")`)})
				following = f.background()
				waitFor(t, "admitted cua", admitted.ch)
				time.Sleep(50 * time.Millisecond)
				expectTrue(t, len(f.native.snapshotCalls()) == before, "native call before cleanup settled")
			}()
			awaitRun(t, following)
			if tc.cleanup == "confirmed" {
				waitFor(t, "release notice", notice.ch)
				expectTrue(t, reflect.DeepEqual(f.native.snapshotEvents(), []string{"w:down", "w:up", "d:down"}), "%v", f.native.snapshotEvents())
				expectTrue(t, strings.Contains(f.lastRequestJSON(), "CUA inputs were released during cleanup"), "no release notice in the last request")
			} else {
				expectTrue(t, hasCode(reported(), "INPUT_CLEANUP_FAILED"), "%v", reported())
				expectTrue(t, len(f.native.snapshotCalls()) == before, "native call after refused cleanup")
				expectTrue(t, strings.Contains(f.historyJSON(), "INPUT_CLEANUP_UNCONFIRMED"), "no INPUT_CLEANUP_UNCONFIRMED")
				expectTrue(t, !f.releasedSpliced(), "release notice after refusal")
			}
		})
	}
}

func TestRunCodeCleansUpARejectedNestedProgramHandledByItsEnclosingRunCode(t *testing.T) {
	f := heldComposition(t, []string{`try { await tools.cua_run_code({ code: ` + mustJSON(holdProgram) + `, description: "Hold W" }) } catch { inspect("handled") }`})
	f.mountRunCode()
	if _, err := tools.OnPostExecute(f.ctx, func(_ context.Context, exec *tools.ToolExecution, _ tools.ToolExecutionResult, next func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
		if exec.Name == "cua_run_code" && exec.Parent != nil {
			return blockDecision("Nested policy refusal", nil), nil
		}
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	f.mustRun()
	expectTrue(t, reflect.DeepEqual(f.native.snapshotEvents(), []string{"w:down", "w:up"}), "%v", f.native.snapshotEvents())
	results := f.events(session.EventToolResult)
	expectTrue(t, len(results) > 0 && strings.Contains(mustJSON(results[0]), `"isError":false`), "%v", results)
}

// executeProgram runs one cua_run_code call through tools.execute under the
// Agent's initiator (DSH `ctx.agents.withInitiator(agent, () => ctx.tools.execute(...))`).
func (c *composition) executeProgram(id, code string) tools.ToolExecutionResult {
	c.t.Helper()
	agents, _ := cordis.Get(c.ctx, agent.Key)
	arguments, _ := json.Marshal(map[string]string{"code": code, "description": id})
	var batch tools.ToolBatchResult
	err := agents.WithInitiator(context.Background(), c.agent, func(ctx context.Context) error {
		var err error
		batch, err = c.tools.Execute(tools.ToolBatchInput{Agent: c.agent, Signal: ctx,
			Calls: []llm.ContentBlock{llm.ToolCallBlock(llm.ToolCallID(id), "cua_run_code", string(arguments))}})
		return err
	})
	if err != nil {
		c.t.Fatal(err)
	}
	if len(batch.Results) != 1 {
		c.t.Fatalf("%+v", batch)
	}
	return batch.Results[0].Result
}

func TestRunCodeALatePolicyRefusalClosesOnlyTheCapturedOwner(t *testing.T) {
	f := heldComposition(t, []string{holdProgram})
	entered, finish := newSignal(), newSignal()
	if _, err := tools.OnPostExecute(f.ctx, func(_ context.Context, exec *tools.ToolExecution, _ tools.ToolExecutionResult, next func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
		if exec.CallID != "cua-program-1" {
			return next()
		}
		entered.fire()
		finish.wait()
		return blockDecision("Late refusal", nil), nil
	}); err != nil {
		t.Fatal(err)
	}
	running := f.background()
	waitFor(t, "late policy", entered.ch)
	opened := f.native.snapshotState().OpenedChannels
	func() {
		defer func() { finish.fire(); awaitRun(t, running) }()
		if err := f.programs().ReleaseInputs(context.Background(), f.agent); err != nil {
			t.Fatal(err)
		}
		result := f.executeProgram("hold-d", `await app.sendKeyEvent("d", "down")`)
		expectTrue(t, !result.IsError, "%+v", result)
		if _, err := tools.OnPreExecute(f.ctx, func(_ context.Context, exec *tools.ToolExecution, next func() (tools.PreToolDecision, error)) (tools.PreToolDecision, error) {
			if exec.CallID == "denied" {
				return tools.DenyDecision("Not admitted", nil), nil
			}
			return next()
		}); err != nil {
			t.Fatal(err)
		}
		expectTrue(t, f.executeProgram("denied", `inspect("unused")`).IsError, "denied call succeeded")
	}()
	result := f.executeProgram("release-d", `await app.sendKeyEvent("d", "up")`)
	expectTrue(t, !result.IsError, "%+v", result)
	expectTrue(t, reflect.DeepEqual(f.native.snapshotEvents(), []string{"w:down", "w:up", "d:down", "d:up"}), "%v", f.native.snapshotEvents())
	expectTrue(t, f.native.snapshotState().OpenedChannels == opened, "reopened the connection")
	expectTrue(t, f.releaseCalls() == 1, "release calls %d", f.releaseCalls())
}

func TestRunCodeReleasesAPreviousHoldWhenDownstreamExecutionThrows(t *testing.T) {
	f := heldComposition(t, []string{holdProgram})
	f.mustRun()
	f.model.restart([]string{`inspect("unreachable")`})
	if _, err := tools.OnExecute(f.ctx, func(_ context.Context, exec *tools.ToolExecution, next func() (tools.ToolExecutionResult, error)) (tools.ToolExecutionResult, error) {
		if exec.Name == "cua_run_code" {
			return tools.ToolExecutionResult{}, errors.New("Executor middleware failed")
		}
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	f.mustRun()
	expectTrue(t, reflect.DeepEqual(f.native.snapshotEvents(), []string{"w:down", "w:up"}), "%v", f.native.snapshotEvents())
	expectTrue(t, strings.Contains(f.historyJSON(), "Executor middleware failed"), "middleware failure missing")
}

func TestRunCodeReturnsToIdleWhileNewCuaInputWaitsForCleanup(t *testing.T) {
	for _, tc := range []struct{ ending, outcome string }{
		{"model failure", "confirmed"}, {"thinking stop", "confirmed"}, {"thinking stop", "refused"},
	} {
		t.Run(tc.ending+"/"+tc.outcome, func(t *testing.T) {
			f := heldComposition(t, []string{holdProgram})
			thinking := newSignal()
			if tc.ending == "model failure" {
				f.mustRun()
				f.model.restart([]string{})
			}
			f.model.setBeforeStream(func(index int, options *llm.GenerateOptions) error {
				if tc.ending == "model failure" {
					return errors.New("Model failed with W held from an earlier turn")
				}
				if index != 1 {
					return nil
				}
				thinking.fire()
				<-options.Signal.Done()
				return options.Signal.Err()
			})
			release := f.native.controlNext("releaseHeldInputs", false, false)
			notice, noticeEvents := f.nextReleaseNotice()
			reported := f.agentErrors()
			idle := f.background()
			if tc.ending == "thinking stop" {
				waitFor(t, "thinking", thinking.ch)
				if err := f.agent.Cancel(session.AgentCancelCause{Kind: "user"}, &agent.CancelOptions{KeepInbox: true}); err != nil {
					t.Fatal(err)
				}
			}
			waitFor(t, "release request", release.entered)
			var following <-chan error
			before := len(f.native.snapshotCalls())
			func() {
				defer func() {
					if tc.outcome == "refused" {
						release.reply(map[string]any{"code": "INPUT_CLEANUP_FAILED", "message": "Release refused after idle"})
					} else {
						release.reply(nil)
					}
				}()
				awaitRun(t, idle)
				expectTrue(t, reflect.DeepEqual(f.native.heldKeys(), []string{"w"}), "%v", f.native.heldKeys())
				expectTrue(t, !contains(f.nextStepKinds(), "cua-inputs-released"), "%v", f.nextStepKinds())
				ends := f.events(session.EventTurnEnd)
				want := "error"
				if tc.ending == "thinking stop" {
					want = "aborted"
				}
				reason, _ := ends[len(ends)-1]["reason"].(map[string]any)
				expectTrue(t, reason["kind"] == want, "%v", ends[len(ends)-1])
				admitted := f.admittedCua()
				f.model.setBeforeStream(nil)
				f.model.restart([]string{`await app.sendKeyEvent("d", "down")`})
				following = f.background()
				waitFor(t, "admitted cua", admitted.ch)
				time.Sleep(50 * time.Millisecond)
				expectTrue(t, len(f.native.snapshotCalls()) == before, "native call before cleanup settled")
			}()
			awaitRun(t, following)
			if tc.outcome == "confirmed" {
				waitFor(t, "release notice", notice.ch)
				expectTrue(t, reflect.DeepEqual(noticeEvents(), []string{"w:down", "w:up"}), "%v", noticeEvents())
				expectTrue(t, reflect.DeepEqual(f.native.snapshotEvents(), []string{"w:down", "w:up", "d:down"}), "%v", f.native.snapshotEvents())
			} else {
				poll(t, "reported refusal", func() bool {
					for _, err := range reported() {
						if strings.Contains(err.Error(), "Release refused after idle") && errorCode(err) == "INPUT_CLEANUP_FAILED" {
							return true
						}
					}
					return false
				})
				expectTrue(t, len(f.native.snapshotCalls()) == before, "native call after refused cleanup")
				expectTrue(t, strings.Contains(f.historyJSON(), "INPUT_CLEANUP_UNCONFIRMED"), "no INPUT_CLEANUP_UNCONFIRMED")
				expectTrue(t, !f.releasedSpliced(), "release notice after refusal")
			}
		})
	}
}

// errorLog captures error-level kernel log records.
type errorLog struct {
	mu      sync.Mutex
	records []string
}

func (l *errorLog) Export(record cordis.LogRecord) {
	if record.Level != cordis.LogError {
		return
	}
	l.mu.Lock()
	l.records = append(l.records, record.Message)
	l.mu.Unlock()
}

func (l *errorLog) matching(text string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := []string{}
	for _, record := range l.records {
		if strings.Contains(record, text) {
			out = append(out, record)
		}
	}
	return out
}

func TestRunCodeWaitsForAgentReleaseBeforeTheWindowsHelperRuntimeCloses(t *testing.T) {
	for _, outcome := range []string{"closes", "fails to close"} {
		t.Run(outcome, func(t *testing.T) {
			failure := errors.New("Windows helper lease could not close")
			var mu sync.Mutex
			calls, closedAtDispose := 0, -1
			f := setupComposition(t, []string{holdWindowProgram}, compositionOptions{platform: "windows", presetFree: true, heldInputState: true,
				disposeNative: func(state fixtureState) error {
					mu.Lock()
					calls++
					closedAtDispose = state.ClosedChannels
					mu.Unlock()
					if outcome == "fails to close" {
						return failure
					}
					return nil
				}})
			log := &errorLog{}
			f.ctx.LoggerService().Exporter(log)
			f.mustRun()
			release := f.native.controlNext("releaseHeldInputs", false, false)
			closing := make(chan error, 1)
			go func() { closing <- f.provider.Dispose() }()
			waitFor(t, "release request", release.entered)
			mu.Lock()
			early := calls
			mu.Unlock()
			release.reply(nil)
			expectTrue(t, early == 0, "disposeNative before Agent release")
			<-closing
			mu.Lock()
			expectTrue(t, calls == 1 && closedAtDispose == 1, "calls %d closed %d", calls, closedAtDispose)
			mu.Unlock()
			expectTrue(t, len(f.native.heldKeys()) == 0, "%v", f.native.heldKeys())
			reports := log.matching("dsh-cua helper cleanup failed")
			if outcome == "fails to close" {
				expectTrue(t, len(reports) == 1 && strings.Contains(reports[0], failure.Error()), "%q", reports)
			} else {
				expectTrue(t, len(reports) == 0, "%q", reports)
			}
		})
	}
}

func TestRunCodeJoinsBackgroundCleanupOnConcurrentProviderDisposal(t *testing.T) {
	for _, tc := range []struct{ ending, outcome string }{
		{"model error", "confirmed"}, {"model error", "refused"}, {"post-policy error", "confirmed"}, {"post-policy error", "refused"},
	} {
		t.Run(tc.ending+"/"+tc.outcome, func(t *testing.T) {
			f := heldComposition(t, []string{holdProgram})
			if tc.ending == "model error" {
				f.model.setBeforeStream(func(index int, _ *llm.GenerateOptions) error {
					if index == 1 {
						return errors.New("Model failed")
					}
					return nil
				})
			} else if _, err := tools.OnPostExecute(f.ctx, func(_ context.Context, exec *tools.ToolExecution, _ tools.ToolExecutionResult, next func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
				if exec.Name == "cua_run_code" {
					return blockDecision("Policy rejected output", nil), nil
				}
				return next()
			}); err != nil {
				t.Fatal(err)
			}
			reported := f.agentErrors()
			release := f.native.controlNext("releaseHeldInputs", false, false)
			idle := f.background()
			waitFor(t, "release request", release.entered)
			awaitRun(t, idle)
			// DSH registers an extra cleanup on the NativeClient to observe that
			// disposal reached the connection; the Go port observes that the
			// disposal stays pending while the background release is held.
			closing := make(chan error, 1)
			go func() { closing <- f.provider.Dispose() }()
			func() {
				defer func() {
					if tc.outcome == "refused" {
						release.reply(map[string]any{"code": "INPUT_CLEANUP_FAILED", "message": "Release refused during disposal"})
					} else {
						release.reply(nil)
					}
					<-closing
				}()
				time.Sleep(100 * time.Millisecond)
				select {
				case <-closing:
					t.Error("provider disposal finished before the background release")
				default:
				}
				expectTrue(t, f.native.snapshotState().ClosedChannels == 0, "closed before release")
			}()
			expectTrue(t, f.releaseCalls() == 1, "release calls %d", f.releaseCalls())
			expectTrue(t, f.native.snapshotState().ClosedChannels == 1, "%+v", f.native.snapshotState())
			if tc.outcome == "confirmed" {
				expectTrue(t, reflect.DeepEqual(f.native.snapshotEvents(), []string{"w:down", "w:up", "native-close"}), "%v", f.native.snapshotEvents())
			} else {
				expectTrue(t, hasCode(reported(), "INPUT_CLEANUP_FAILED"), "%v", reported())
				expectTrue(t, !contains(f.nextStepKinds(), "cua-inputs-released"), "%v", f.nextStepKinds())
			}
		})
	}
}

func TestRunCodeAwaitsNativeReleaseWhenTheOwnerIsDisposedAfterACompletedTurn(t *testing.T) {
	for _, owner := range []string{"agent", "provider", "context"} {
		t.Run(owner, func(t *testing.T) {
			f := heldComposition(t, []string{holdProgram})
			f.mustRun()
			expectTrue(t, len(f.native.heldKeys()) == 1, "%v", f.native.heldKeys())
			release := f.native.controlNext("releaseHeldInputs", false, false)
			closing := make(chan error, 1)
			go func() {
				switch owner {
				case "agent":
					closing <- f.handle.Dispose()
				case "provider":
					closing <- f.provider.Dispose()
				default:
					closing <- f.ctx.DisposeAll()
				}
			}()
			waitFor(t, "release request", release.entered)
			select {
			case <-closing:
				t.Error("disposal finished before the native release")
			default:
			}
			expectTrue(t, f.native.snapshotState().ClosedChannels == 0, "closed before release")
			release.reply(nil)
			<-closing
			expectTrue(t, len(f.native.heldKeys()) == 0, "%v", f.native.heldKeys())
			expectTrue(t, f.native.snapshotState().ClosedChannels == 1, "%+v", f.native.snapshotState())
		})
	}
}

func TestRunCodeLeavesProvidersWithoutHeldInputStateOnTheirProtocol(t *testing.T) {
	f := setupComposition(t, []string{holdWindowProgram, `await win.sendKeyEvent("w", "up")`}, compositionOptions{platform: "windows", presetFree: true})
	f.mustRun()
	for _, call := range f.native.snapshotCalls() {
		if call.Method == "sendKeyEvent" {
			_, has := call.Params["taskId"]
			expectTrue(t, !has, "%v", call.Params)
		}
	}
	expectTrue(t, f.countCalls("getHeldInputs", "releaseHeldInputs") == 0, "held-input protocol used")
	expectTrue(t, len(f.reminders("cua-held-inputs")) == 0, "%q", f.reminders("cua-held-inputs"))
}

func TestRunCodeReportsAndReleasesOnlyTheOwningTaskInputs(t *testing.T) {
	f := heldComposition(t, []string{holdProgram})
	peerModel := &programModel{programs: []string{strings.Replace(holdProgram, `"w"`, `"d"`, 1)}, toolName: "cua_run_code", gates: map[int]<-chan struct{}{}}
	llmRuntime, _ := cordis.Get(f.ctx, llm.Key)
	if _, err := llmRuntime.RegisterAdapter(f.ctx, []string{"peer-fixture"}, peerModel); err != nil {
		t.Fatal(err)
	}
	agents, _ := cordis.Get(f.ctx, agent.Key)
	peer, err := agents.Create(f.ctx, agent.CreateAgentOptions{SessionID: "peer-held-input", Meta: &agent.CreateAgentMeta{Cwd: f.dir},
		AgentOptions: &agent.AgentOptions{Provider: "peer-fixture", Model: "vision"}})
	if err != nil {
		t.Fatal(err)
	}
	f.mustRun()
	if err := peer.Agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("Hold D")}, llm.MessageSource{Kind: "user"})); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := peer.Agent.WhenIdle(ctx); err != nil {
		t.Fatal(err)
	}
	expectTrue(t, !strings.Contains(strings.Join(f.reminders("cua-held-inputs"), ""), `Key "d"`), "owner sees the peer key")
	peerView := &composition{t: t, agent: peer.Agent}
	expectTrue(t, !strings.Contains(strings.Join(peerView.reminders("cua-held-inputs"), ""), `Key "w"`), "peer sees the owner key")
	if err := f.handle.Dispose(); err != nil {
		t.Fatal(err)
	}
	expectTrue(t, reflect.DeepEqual(f.native.heldKeys(), []string{"d"}), "%v", f.native.heldKeys())
	if err := peer.Dispose(); err != nil {
		t.Fatal(err)
	}
	expectTrue(t, len(f.native.heldKeys()) == 0, "%v", f.native.heldKeys())
}

func TestRunCodeReportsNativeConnectionLossAfterADispatchedDown(t *testing.T) {
	f := heldComposition(t, []string{holdProgram})
	down := f.native.controlNext("sendKeyEvent", true, false)
	running := f.background()
	waitFor(t, "down request", down.entered)
	down.disconnect()
	awaitRun(t, running)
	expectTrue(t, strings.Contains(f.historyJSON(), "INPUT_CLEANUP_UNCONFIRMED"), "no INPUT_CLEANUP_UNCONFIRMED")
	calls := len(f.native.snapshotCalls())
	f.model.restart([]string{holdProgram})
	f.mustRun()
	expectTrue(t, len(f.native.snapshotCalls()) == calls, "native input after connection loss")
}

func TestRunCodeReportsCleanupRefusalWhenUserStopArrivesAsTheProgramReturns(t *testing.T) {
	f := heldComposition(t, []string{holdProgram})
	if _, err := tools.OnExecute(f.ctx, func(_ context.Context, exec *tools.ToolExecution, next func() (tools.ToolExecutionResult, error)) (tools.ToolExecutionResult, error) {
		result, err := next()
		if exec.Name == "cua_run_code" && exec.Parent == nil {
			_ = f.agent.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
		}
		return result, err
	}); err != nil {
		t.Fatal(err)
	}
	release := f.native.controlNext("releaseHeldInputs", false, false)
	running := f.background()
	waitFor(t, "release request", release.entered)
	release.reply(map[string]any{"code": "INPUT_CLEANUP_FAILED", "message": "Release refused during stop"})
	awaitRun(t, running)
	expectTrue(t, strings.Contains(f.historyJSON(), "Release refused during stop"), "refusal missing from history")
}

func TestRunCodeEmitsOnlyTheFinalOuterReminderForANestedProgram(t *testing.T) {
	f := heldComposition(t, []string{`await tools.cua_run_code({ code: ` + mustJSON(holdProgram) + `, description: "Hold W" })`})
	f.mountRunCode()
	f.mustRun()
	expectTrue(t, len(f.reminders("cua-held-inputs")) == 1, "%q", f.reminders("cua-held-inputs"))
	expectTrue(t, f.countCalls("getHeldInputs") == 1, "getHeldInputs calls %d", f.countCalls("getHeldInputs"))
	expectTrue(t, reflect.DeepEqual(f.native.heldKeys(), []string{"w"}), "%v", f.native.heldKeys())
}

func TestRunCodeIgnoresTurnEndingsFromSessionsWithoutAnAgent(t *testing.T) {
	f := heldComposition(t, []string{holdProgram})
	f.mustRun()
	store, _ := cordis.Get(f.ctx, session.Key)
	unattached, err := store.Create(f.ctx, "unattached-input-session", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := unattached.Append(session.EventTurnStart, session.TurnStartData{Turn: 1}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := unattached.Append(session.EventTurnEnd, map[string]any{"turn": 1,
		"reason": map[string]any{"kind": "error", "error": map[string]any{"code": "UNKNOWN", "message": "Unrelated failure"}}}, nil); err != nil {
		t.Fatal(err)
	}
	expectTrue(t, reflect.DeepEqual(f.native.heldKeys(), []string{"w"}), "%v", f.native.heldKeys())
}

func TestRunCodeRecordsReleaseAfterAThinkingPause(t *testing.T) {
	f := heldComposition(t, []string{holdProgram})
	thinking := newSignal()
	f.model.setBeforeStream(func(index int, options *llm.GenerateOptions) error {
		if index != 1 {
			return nil
		}
		thinking.fire()
		<-options.Signal.Done()
		return options.Signal.Err()
	})
	release := f.native.controlNext("releaseHeldInputs", false, false)
	notice, _ := f.nextReleaseNotice()
	running := f.background()
	waitFor(t, "thinking", thinking.ch)
	if err := f.agent.Cancel(session.AgentCancelCause{Kind: "user"}, nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "release request", release.entered)
	release.reply(nil)
	awaitRun(t, running)
	waitFor(t, "release notice", notice.ch)
	expectTrue(t, len(f.native.heldKeys()) == 0, "%v", f.native.heldKeys())
	expectTrue(t, contains(f.nextStepKinds(), "cua-inputs-released"), "%v", f.nextStepKinds())
	f.model.setBeforeStream(nil)
	f.model.restart([]string{`inspect("resumed")`})
	f.mustRun()
	expectTrue(t, len(f.reminders("cua-inputs-released")) == 1, "%q", f.reminders("cua-inputs-released"))
	expectTrue(t, strings.Contains(mustJSON(f.model.snapshot()[0].Messages), "CUA inputs were released during cleanup"), "no notice in the resumed request")
}

func TestRunCodeRemovesAPendingHeldReminderWhenAPausePreservesTheInbox(t *testing.T) {
	f := heldComposition(t, []string{holdProgram})
	inserted := newSignal()
	if _, err := agent.OnInboxInserted(f.ctx, func(payload agent.InboxInsertedPayload) error {
		if payload.Agent != f.agent || payload.Message.Source.Kind != "cua-held-inputs" {
			return nil
		}
		inserted.fire()
		return payload.Agent.Cancel(session.AgentCancelCause{Kind: "user"}, &agent.CancelOptions{KeepInbox: true})
	}); err != nil {
		t.Fatal(err)
	}
	release := f.native.controlNext("releaseHeldInputs", false, false)
	notice, _ := f.nextReleaseNotice()
	running := f.background()
	waitFor(t, "held reminder", inserted.ch)
	waitFor(t, "release request", release.entered)
	if err := f.agent.Inject(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("Keep this pending instruction")}, llm.MessageSource{Kind: "user"})); err != nil {
		t.Fatal(err)
	}
	release.reply(nil)
	awaitRun(t, running)
	waitFor(t, "release notice", notice.ch)
	kinds := f.nextStepKinds()
	expectTrue(t, contains(kinds, "cua-inputs-released") && !contains(kinds, "cua-held-inputs"), "%v", kinds)
	f.model.restart([]string{`inspect("resumed")`})
	f.mustRun()
	resumed := mustJSON(f.model.snapshot()[0].Messages)
	expectTrue(t, strings.Contains(resumed, "Keep this pending instruction"), "pending instruction lost")
	expectTrue(t, strings.Contains(resumed, "CUA inputs were released during cleanup"), "no release notice")
	expectTrue(t, !strings.Contains(resumed, "CUA inputs are still held"), "stale held reminder")
}

func TestRunCodeDropsADelayedHeldReminderAfterCancellationReleasedTheInput(t *testing.T) {
	f := heldComposition(t, []string{holdProgram})
	post, finish, released := newSignal(), newSignal(), newSignal()
	if _, err := tools.OnPostExecute(f.ctx, func(_ context.Context, exec *tools.ToolExecution, _ tools.ToolExecutionResult, next func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
		decision, err := next()
		if exec.Name == "cua_run_code" && exec.Parent == nil {
			post.fire()
			finish.wait()
		}
		return decision, err
	}); err != nil {
		t.Fatal(err)
	}
	f.onSessionEvent(func(event session.SessionEvent) {
		if event.Type == agent.EventInboxSpliced && strings.Contains(mustJSON(event.Data), `"cua-inputs-released"`) {
			released.fire()
		}
	})
	running := f.background()
	waitFor(t, "post-execute", post.ch)
	func() {
		defer func() { finish.fire(); awaitRun(t, running) }()
		if err := f.agent.Cancel(session.AgentCancelCause{Kind: "user"}, nil); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "release notice", released.ch)
		expectTrue(t, len(f.native.heldKeys()) == 0, "%v", f.native.heldKeys())
	}()
	expectTrue(t, !contains(f.nextStepKinds(), "cua-held-inputs"), "%v", f.nextStepKinds())
	f.model.restart([]string{`inspect("resumed")`})
	f.mustRun()
	expectTrue(t, len(f.reminders("cua-held-inputs")) == 0, "%q", f.reminders("cua-held-inputs"))
	expectTrue(t, len(f.reminders("cua-inputs-released")) == 1, "%q", f.reminders("cua-inputs-released"))
}

func TestRunCodeDoesNotReportHeldInputOnStopRaces(t *testing.T) {
	for _, order := range []string{"reply before stop", "stop before reply"} {
		t.Run(order, func(t *testing.T) {
			f := heldComposition(t, []string{holdProgram})
			// DSH calls query.reply() and agent.cancel() in one tick, so the
			// cancellation is always observed before the program continues.
			// Go has no shared tick: hold the program's post-execute until the
			// cancel has been issued so the turn cannot end first.
			stopped := newSignal()
			if _, err := tools.OnPostExecute(f.ctx, func(_ context.Context, exec *tools.ToolExecution, _ tools.ToolExecutionResult, next func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
				if exec.Name == "cua_run_code" && exec.Parent == nil {
					stopped.wait()
				}
				return next()
			}); err != nil {
				t.Fatal(err)
			}
			query := f.native.controlNext("getHeldInputs", true, order == "stop before reply")
			running := f.background()
			waitFor(t, "held-state query", query.entered)
			if order == "reply before stop" {
				query.reply(nil)
			}
			err := f.agent.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
			stopped.fire()
			if err != nil {
				t.Fatal(err)
			}
			if order == "stop before reply" {
				waitFor(t, "query cancellation", query.cancelled)
				query.reply(map[string]any{"code": "NATIVE_CANCELLED", "message": "Held-state query cancelled"})
			}
			awaitRun(t, running)
			// The turn's abort may release on a cleanup goroutine (DSH's `void
			// owner.close()`, which JS microtask order settles before `await
			// running` resumes). Wait for that release to settle.
			eventually(t, "held input released", func() bool {
				return len(f.native.heldKeys()) == 0 && !contains(f.nextStepKinds(), "cua-held-inputs")
			})
		})
	}
}

func TestRunCodeReportsNoticeWriteFailureWithoutTreatingReleaseAsUnknown(t *testing.T) {
	f := heldComposition(t, []string{holdProgram + `; throw Error("failed program")`})
	reported := f.agentErrors()
	// DSH makes agent.inject throw once; the Go seam refuses the notice's
	// inbox splice once, which is the write inject performs.
	var once sync.Once
	f.agent.Session().AddAppendVeto(func(_ *session.Session, event session.SessionEvent) error {
		var refused error
		if event.Type == agent.EventInboxSpliced && strings.Contains(mustJSON(event.Data), `"cua-inputs-released"`) {
			once.Do(func() { refused = errors.New("Notice write failed") })
		}
		return refused
	})
	f.mustRun()
	errs := reported()
	expectTrue(t, len(errs) == 1 && errorCode(errs[0]) == "INPUT_NOTICE_FAILED", "%v", errs)
	expectTrue(t, len(f.native.heldKeys()) == 0, "%v", f.native.heldKeys())
	f.model.restart([]string{holdProgram})
	f.mustRun()
	expectTrue(t, reflect.DeepEqual(f.native.heldKeys(), []string{"w"}), "%v", f.native.heldKeys())
}
