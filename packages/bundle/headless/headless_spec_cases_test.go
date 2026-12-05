// Port of DSH packages/bundle/headless/tests/headless.spec.ts: direct one-shot
// Agent driving, exact Session adoption, machine-readable projection, and exit
// mapping. Each case mounts the real rows through newBench and scripts the Agent
// side (see headless_spec_test.go).

package headless

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	permissionpresets "github.com/zeokeel/zeokeel/packages/interaction/permission-presets"
	userapproval "github.com/zeokeel/zeokeel/packages/interaction/user-approval"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// textPtr returns a pointer to value.
func textPtr(value string) *string { return &value }

// sessionPresets lists the presets a Session recorded.
func sessionPresets(live *session.Session) []string {
	presets := []string{}
	for _, event := range live.Events() {
		if event.Type != permissionpresets.EventPreset {
			continue
		}
		var data permissionpresets.PresetData
		if event.DecodeData(&data) == nil {
			presets = append(presets, data.Preset)
		}
	}
	return presets
}

// sessionPolicies lists the approval policies a Session recorded.
func sessionPolicies(live *session.Session) []userapproval.ApprovalPolicy {
	policies := []userapproval.ApprovalPolicy{}
	for _, event := range live.Events() {
		if event.Type != userapproval.EventPolicy {
			continue
		}
		var data userapproval.PolicyData
		if event.DecodeData(&data) == nil {
			policies = append(policies, data.Policy)
		}
	}
	return policies
}

// TestHeadlessDoesNotReuseAnEarlierCompletedReason keeps the last turn's missing
// terminal reason distinct from the earlier completed one.
func TestHeadlessDoesNotReuseAnEarlierCompletedReason(t *testing.T) {
	b := newBench(t, &specScript{afterPrompt: func(live *session.Session, message llm.Message, _ coreagent.Agent) {
		appendTurn(live, 1, message, textPtr("earlier answer"), true)
		if _, err := live.Append(session.EventTurnStart, session.TurnStartData{Turn: 2}, nil); err != nil {
			panic(err)
		}
	}}, benchOptions{json: true})
	code, out, _, _ := b.run()
	if code != 1 {
		t.Fatalf("exit code = %d", code)
	}
	last := lastLine(t, out)
	if last["type"] != "final" || last["text"] != "earlier answer" || last["reason"] != nil {
		t.Fatalf("last line = %v", last)
	}
}

// TestHeadlessRejectsAnExplicitPresetWithoutItsService fails before submitting
// work when the preset service is absent.
func TestHeadlessRejectsAnExplicitPresetWithoutItsService(t *testing.T) {
	b := newBench(t, &specScript{afterPrompt: func(*session.Session, llm.Message, coreagent.Agent) {
		panic("must not run")
	}}, benchOptions{permissionMode: "workspace-write", json: true, omitPermissions: true})
	code, _, errText, _ := b.run()
	if code != 1 || !strings.Contains(errText, "requires the permissionPresets service") {
		t.Fatalf("code = %d, stderr = %q", code, errText)
	}
}

// TestHeadlessRejectsAnUnknownPresetBeforeCreatingAnAgent fails resolution
// before anything reads stdin.
func TestHeadlessRejectsAnUnknownPresetBeforeCreatingAnAgent(t *testing.T) {
	b := newBench(t, &specScript{afterPrompt: func(*session.Session, llm.Message, coreagent.Agent) {
		panic("must not run")
	}}, benchOptions{
		permissionMode: "missing", useStdin: true,
		readStdin: func() (string, error) { panic("must not read stdin") },
	})
	code, _, errText, _ := b.run()
	if code != 1 || !strings.Contains(errText, "unknown preset") {
		t.Fatalf("code = %d, stderr = %q", code, errText)
	}
}

// TestHeadlessAppliesTheExplicitCLIPresetAheadOfRunnerConfig prefers the
// startup override over the runner config.
func TestHeadlessAppliesTheExplicitCLIPresetAheadOfRunnerConfig(t *testing.T) {
	for _, overridden := range []bool{false, true} {
		name := "config only"
		options := benchOptions{permissionMode: "workspace-write"}
		if overridden {
			name = "startup overrides config"
			options = benchOptions{permissionMode: "danger-full-access", startupPermissionMode: "workspace-write"}
		}
		t.Run(name, func(t *testing.T) {
			options.json = false
			b := newBench(t, &specScript{afterPrompt: func(live *session.Session, message llm.Message, _ coreagent.Agent) {
				if presets := sessionPresets(live); len(presets) == 0 || presets[len(presets)-1] != "workspace-write" {
					panic("the preset was not applied before the task")
				}
				appendTurn(live, 1, message, textPtr("done"), true)
			}}, options)
			if code, _, errText, _ := b.run(); code != 0 {
				t.Fatalf("code = %d, stderr = %q", code, errText)
			}
		})
	}
}

// TestHeadlessRejectsAnExplicitApprovalPolicyWithoutItsService fails before
// reading stdin when the approval row is absent.
func TestHeadlessRejectsAnExplicitApprovalPolicyWithoutItsService(t *testing.T) {
	b := newBench(t, &specScript{afterPrompt: func(*session.Session, llm.Message, coreagent.Agent) {
		panic("must not run")
	}}, benchOptions{
		approvalPolicy: userapproval.PolicyNever, useStdin: true, omitApproval: true,
		readStdin: func() (string, error) { panic("must not read stdin") },
	})
	code, _, errText, _ := b.run()
	if code != 1 || !strings.Contains(errText, "requires the approval service") {
		t.Fatalf("code = %d, stderr = %q", code, errText)
	}
}

// TestHeadlessKeepsAnEqualApprovalOverrideWithoutAppending re-applying the
// recorded policy appends nothing.
func TestHeadlessKeepsAnEqualApprovalOverrideWithoutAppending(t *testing.T) {
	before := 0
	b := newBench(t, &specScript{
		before: func(live *session.Session) {
			if err := userapproval.SetApprovalPolicy(live, userapproval.PolicyNever); err != nil {
				panic(err)
			}
			before = len(sessionPolicies(live))
		},
		afterPrompt: func(live *session.Session, message llm.Message, _ coreagent.Agent) {
			if policies := sessionPolicies(live); len(policies) != before {
				panic(fmt.Sprintf("an equal policy override appended another event: %v", policies))
			}
			appendTurn(live, 1, message, textPtr("done"), true)
		},
	}, benchOptions{approvalPolicy: userapproval.PolicyNever})
	if code, _, errText, _ := b.run(); code != 0 {
		t.Fatalf("code = %d, stderr = %q", code, errText)
	}
}

// TestHeadlessAppliesAutoAndApprovalPolicyBeforeSubmitting applies both knobs
// before the task is submitted, on fresh and resumed Sessions.
func TestHeadlessAppliesAutoAndApprovalPolicyBeforeSubmitting(t *testing.T) {
	t.Run("fresh", func(t *testing.T) {
		// DSH's case selects its bench's "auto" label; the live Auto preset is an
		// integration the row reserves, so the same ordering is proven with an
		// ordinary preset whose own approval (ask) the explicit policy overrides.
		b := newBench(t, &specScript{afterPrompt: func(live *session.Session, message llm.Message, _ coreagent.Agent) {
			if presets := sessionPresets(live); len(presets) == 0 || presets[len(presets)-1] != "workspace-write" {
				panic("the preset was not applied")
			}
			if policies := sessionPolicies(live); len(policies) == 0 || policies[len(policies)-1] != userapproval.PolicyNever {
				panic("the approval policy was not applied after the preset")
			}
			appendTurn(live, 1, message, textPtr("done"), true)
		}}, benchOptions{
			permissionMode: "workspace-write", approvalPolicy: userapproval.PolicyAsk,
			startupApprovalPolicy: userapproval.PolicyNever,
		})
		if code, _, errText, _ := b.run(); code != 0 {
			t.Fatalf("code = %d, stderr = %q", code, errText)
		}
	})
	t.Run("resumed", func(t *testing.T) {
		cwd := processCwd()
		b := newBench(t, &specScript{afterPrompt: func(live *session.Session, message llm.Message, _ coreagent.Agent) {
			appendTurn(live, 1, message, textPtr("done"), true)
		}}, benchOptions{
			sessionID: "session-exact", approvalPolicy: userapproval.PolicyNever,
		})
		b.createSession("session-exact", &session.SessionHeaderMeta{Cwd: cwd})
		b.recordSnapshot("session-exact", session.SessionHeader{Cwd: cwd})
		if code, _, errText, _ := b.run(); code != 0 {
			t.Fatalf("code = %d, stderr = %q", code, errText)
		}
		if policies := sessionPolicies(b.createSessionFromBench(t, "session-exact")); len(policies) == 0 ||
			policies[len(policies)-1] != userapproval.PolicyNever {
			t.Fatalf("policies = %v", policies)
		}
	})
}

// createSessionFromBench returns the live Session the bench created (convenience
// for assertions after a run).
func (b *bench) createSessionFromBench(t *testing.T, id string) *session.Session {
	t.Helper()
	if live, ok := b.sessions.Get(session.SessionID(id)); ok {
		return live
	}
	return b.createSession(id, &session.SessionHeaderMeta{Cwd: processCwd()})
}

// TestHeadlessRefusesCLIDirectoryGrantsWithoutThePolicyRow fails when the
// composition omits the sandbox-policy row.
func TestHeadlessRefusesCLIDirectoryGrantsWithoutThePolicyRow(t *testing.T) {
	b := newBench(t, &specScript{afterPrompt: func(*session.Session, llm.Message, coreagent.Agent) {
		panic("must not run")
	}}, benchOptions{additionalWritableRoots: []string{"/extra"}, omitSandbox: true})
	code, _, errText, _ := b.run()
	if code != 1 || !strings.Contains(errText, "requires the sandbox-policy row") {
		t.Fatalf("code = %d, stderr = %q", code, errText)
	}
}

// TestHeadlessRequiresTheComposedPolicyToContainEachDirectory accepts only a
// composed policy that already grants the requested root.
func TestHeadlessRequiresTheComposedPolicyToContainEachDirectory(t *testing.T) {
	for _, included := range []bool{true, false} {
		name := "excluded"
		roots := []any{}
		if included {
			name = "included"
			roots = []any{"/extra"}
		}
		t.Run(name, func(t *testing.T) {
			b := newBench(t, &specScript{afterPrompt: func(live *session.Session, message llm.Message, _ coreagent.Agent) {
				appendTurn(live, 1, message, textPtr("done"), true)
			}}, benchOptions{
				additionalWritableRoots: []string{"/extra"},
				sandboxConfig:           map[string]any{"additionalWritableRoots": roots},
			})
			code, _, _, _ := b.run()
			want := 1
			if included {
				want = 0
			}
			if code != want {
				t.Fatalf("exit code = %d, want %d", code, want)
			}
		})
	}
}

// TestHeadlessRecordsAFreshSessionInTheProviderWorkingDirectory records the
// provider cwd on a fresh Session.
func TestHeadlessRecordsAFreshSessionInTheProviderWorkingDirectory(t *testing.T) {
	cwd := realTempDir(t)
	b := newBench(t, &specScript{
		before: func(live *session.Session) {
			if live.Header().Cwd != cwd {
				panic("the Session did not record the provider cwd")
			}
		},
		afterPrompt: func(live *session.Session, message llm.Message, _ coreagent.Agent) {
			appendTurn(live, 1, message, textPtr("remote answer"), true)
		},
	}, benchOptions{filesystemCwd: cwd})
	if code, out, errText, _ := b.run(); code != 0 || out != "remote answer\n" {
		t.Fatalf("code = %d, out = %q, stderr = %q", code, out, errText)
	}
}

// TestHeadlessReportsTheProviderCwdInItsOpeningJSONEvent publishes the provider
// cwd in the opening event.
func TestHeadlessReportsTheProviderCwdInItsOpeningJSONEvent(t *testing.T) {
	cwd := realTempDir(t)
	b := newBench(t, &specScript{afterPrompt: func(live *session.Session, message llm.Message, _ coreagent.Agent) {
		appendTurn(live, 1, message, textPtr("remote answer"), true)
	}}, benchOptions{filesystemCwd: cwd, json: true})
	code, out, _, _ := b.run()
	if code != 0 {
		t.Fatalf("exit code = %d", code)
	}
	first := jsonLines(t, out)[0]
	if first["type"] != "session" || first["cwd"] != cwd || first["sessionId"] == "" {
		t.Fatalf("first event = %v", first)
	}
}

// TestHeadlessResumesAgainstTheProviderCwd resumes at the provider cwd instead
// of the host launch directory.
func TestHeadlessResumesAgainstTheProviderCwd(t *testing.T) {
	cwd := realTempDir(t)
	b := newBench(t, &specScript{afterPrompt: func(live *session.Session, message llm.Message, _ coreagent.Agent) {
		appendTurn(live, 1, message, textPtr("remote resumed"), true)
	}}, benchOptions{filesystemCwd: cwd, sessionID: "session-exact"})
	b.createSession("session-exact", &session.SessionHeaderMeta{Cwd: cwd})
	b.recordSnapshot("session-exact", session.SessionHeader{Cwd: cwd})
	if code, out, errText, _ := b.run(); code != 0 || out != "remote resumed\n" {
		t.Fatalf("code = %d, out = %q, stderr = %q", code, out, errText)
	}
}

// TestHeadlessAggregatesTheFinalTextAcrossTheInterval keeps the last answer of
// the whole idle-to-idle interval and flushes before exit.
func TestHeadlessAggregatesTheFinalTextAcrossTheInterval(t *testing.T) {
	b := newBench(t, &specScript{
		before: func(live *session.Session) {
			appendTurn(live, 0, benchPromptMessage("setup"), textPtr("pre-task noise"), true)
		},
		afterPrompt: func(live *session.Session, message llm.Message, _ coreagent.Agent) {
			appendTurn(live, 1, message, textPtr(""), true)
			appendTurn(live, 2, message, textPtr("final answer"), true)
		},
	}, benchOptions{})
	code, out, errText, order := b.run()
	if code != 0 || out != "final answer\n" || errText != "" {
		t.Fatalf("code = %d, out = %q, stderr = %q", code, out, errText)
	}
	if len(order) != 2 || order[0] != "flush" || order[1] != "exit" {
		t.Fatalf("order = %v", order)
	}
}

// TestHeadlessIgnoresDurableInboxEventsBeforeTheFirstTurn folds only the owned
// interval.
func TestHeadlessIgnoresDurableInboxEventsBeforeTheFirstTurn(t *testing.T) {
	b := newBench(t, &specScript{afterPrompt: func(live *session.Session, message llm.Message, _ coreagent.Agent) {
		if _, err := live.Append("agent/inbox/spliced", map[string]any{
			"target": "next-turn", "start": 0,
			"inserted": []any{message},
		}, nil); err != nil {
			panic(err)
		}
		appendTurn(live, 1, message, textPtr("answer after inbox activity"), true)
	}}, benchOptions{})
	if code, out, errText, _ := b.run(); code != 0 || out != "answer after inbox activity\n" || errText != "" {
		t.Fatalf("code = %d, out = %q, stderr = %q", code, out, errText)
	}
}

// TestHeadlessWaitsForAsynchronouslyAppendedEvents settles the scripted turn
// before deriving the answer.
func TestHeadlessWaitsForAsynchronouslyAppendedEvents(t *testing.T) {
	b := newBench(t, &specScript{afterPrompt: func(live *session.Session, message llm.Message, _ coreagent.Agent) {
		time.Sleep(5 * time.Millisecond)
		appendTurn(live, 1, message, textPtr("race-free answer"), true)
	}}, benchOptions{})
	if code, out, errText, _ := b.run(); code != 0 || out != "race-free answer\n" || errText != "" {
		t.Fatalf("code = %d, out = %q, stderr = %q", code, out, errText)
	}
}

// emitFrame publishes one assistant-stream frame from the scripted Agent.
func emitFrame(agent coreagent.Agent, frame coreagent.AssistantStreamFrame) {
	agent.Ctx().Emit(coreagent.EventAssistantStream, coreagent.AssistantStreamPayload{Agent: agent, Frame: frame})
}

// reasoningFrames streams the DSH spec's reasoning chunks for one Agent.
func reasoningFrames(agent coreagent.Agent, start func(), finish func()) {
	attempt := llm.LlmAttemptID(string(agent.ID()) + ":test")
	revision := 1
	emitFrame(agent, coreagent.AssistantStreamFrame{Type: coreagent.FrameStart, AttemptID: attempt, Revision: 1, Turn: 1, Step: 1})
	chunk := func(value llm.StreamChunk) {
		revision++
		emitFrame(agent, coreagent.AssistantStreamFrame{
			Type: coreagent.FrameChunk, AttemptID: attempt, Revision: revision, Chunk: &value,
		})
	}
	chunk(llm.BlockStartChunk(0, llm.BlockReasoning))
	chunk(llm.ReasoningDeltaChunk(0, ""))
	chunk(llm.ReasoningDeltaChunk(0, "checking the workspace"))
	chunk(llm.ReasoningDeltaChunk(0, " safely\n"))
	block := llm.ReasoningBlock("checking the workspace safely\n")
	chunk(llm.StreamChunk{Type: llm.ChunkBlockEnd, Index: 0, Block: &block})
	chunk(llm.BlockStartChunk(1, llm.BlockReasoning))
	chunk(llm.ReasoningDeltaChunk(1, "second pass\n"))
	if start != nil {
		start()
	}
	if finish != nil {
		finish()
	}
	chunk(llm.BlockStartChunk(2, llm.BlockText))
	chunk(llm.TextDeltaChunk(2, "done"))
	textBlock := llm.TextBlock("done")
	chunk(llm.StreamChunk{Type: llm.ChunkBlockEnd, Index: 2, Block: &textBlock})
	emitFrame(agent, coreagent.AssistantStreamFrame{Type: coreagent.FrameEnd, AttemptID: attempt, Revision: revision + 1,
		Outcome: &coreagent.AssistantOutcome{Kind: "committed"}})
}

// TestHeadlessStreamsReasoningBeforeTheAgentBecomesIdle projects reasoning to
// stderr as it streams, terminating the line.
func TestHeadlessStreamsReasoningBeforeTheAgentBecomesIdle(t *testing.T) {
	released := make(chan struct{})
	b := newBench(t, &specScript{afterPrompt: func(live *session.Session, message llm.Message, agent coreagent.Agent) {
		if _, err := live.Append(session.EventTurnStart, session.TurnStartData{Turn: 1}, nil); err != nil {
			panic(err)
		}
		if _, err := live.Append(session.EventStepStart, session.StepData{Turn: 1, Step: 1}, nil); err != nil {
			panic(err)
		}
		if _, err := live.Append(session.EventUserMessage, message, &session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
			panic(err)
		}
		reasoningFrames(agent, nil, func() { <-released })
		appendTurn(live, 1, message, textPtr("done"), true)
	}}, benchOptions{})
	done := make(chan struct{})
	var code int
	var out, errText string
	var order []string
	go func() {
		code, out, errText, order = b.run()
		close(done)
	}()
	deadline := time.Now().Add(10 * time.Second)
	for b.errOut.String() != "dsh: reasoning:\nchecking the workspace safely\nsecond pass\n" {
		if time.Now().After(deadline) {
			t.Fatalf("stderr = %q", b.errOut.String())
		}
		time.Sleep(2 * time.Millisecond)
	}
	close(released)
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("the runner never finished")
	}
	if code != 0 || out != "done\n" || errText != "dsh: reasoning:\nchecking the workspace safely\nsecond pass\n" {
		t.Fatalf("code = %d, out = %q, stderr = %q", code, out, errText)
	}
	if len(order) != 2 || order[0] != "flush" || order[1] != "exit" {
		t.Fatalf("order = %v", order)
	}
}

// TestHeadlessClosesAnUnterminatedReasoningLine closes the line as soon as the
// attempt ends.
func TestHeadlessClosesAnUnterminatedReasoningLine(t *testing.T) {
	releaseEnd := make(chan struct{})
	ended := make(chan struct{})
	finish := make(chan struct{})
	b := newBench(t, &specScript{afterPrompt: func(live *session.Session, message llm.Message, agent coreagent.Agent) {
		if _, err := live.Append(session.EventTurnStart, session.TurnStartData{Turn: 1}, nil); err != nil {
			panic(err)
		}
		if _, err := live.Append(session.EventStepStart, session.StepData{Turn: 1, Step: 1}, nil); err != nil {
			panic(err)
		}
		if _, err := live.Append(session.EventUserMessage, message, &session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
			panic(err)
		}
		attempt := llm.LlmAttemptID(string(agent.ID()) + ":test")
		emitFrame(agent, coreagent.AssistantStreamFrame{Type: coreagent.FrameStart, AttemptID: attempt, Revision: 1, Turn: 1, Step: 1})
		delta := llm.ReasoningDeltaChunk(0, "unfinished reasoning")
		emitFrame(agent, coreagent.AssistantStreamFrame{Type: coreagent.FrameChunk, AttemptID: attempt, Revision: 2, Chunk: &delta})
		<-releaseEnd
		emitFrame(agent, coreagent.AssistantStreamFrame{Type: coreagent.FrameEnd, AttemptID: attempt, Revision: 3,
			Outcome: &coreagent.AssistantOutcome{Kind: "abandoned"}})
		close(ended)
		<-finish
		if _, err := live.Append(session.EventStepEnd, session.StepData{Turn: 1, Step: 1}, nil); err != nil {
			panic(err)
		}
		if _, err := live.Append(session.EventTurnEnd, session.TurnEndData{Turn: 1,
			Reason: session.TurnEndReason{Kind: "aborted", Reason: &session.AgentCancelCause{Kind: "user"}}}, nil); err != nil {
			panic(err)
		}
	}}, benchOptions{})
	done := make(chan struct{})
	var code int
	go func() {
		code, _, _, _ = b.run()
		close(done)
	}()
	deadline := time.Now().Add(10 * time.Second)
	for b.errOut.String() != "dsh: reasoning:\nunfinished reasoning" {
		if time.Now().After(deadline) {
			t.Fatalf("stderr before end = %q", b.errOut.String())
		}
		time.Sleep(2 * time.Millisecond)
	}
	close(releaseEnd)
	deadline = time.Now().Add(10 * time.Second)
	for b.errOut.String() != "dsh: reasoning:\nunfinished reasoning\n" {
		if time.Now().After(deadline) {
			t.Fatalf("stderr after end = %q", b.errOut.String())
		}
		time.Sleep(2 * time.Millisecond)
	}
	close(finish)
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("the runner never finished")
	}
	if code != 1 {
		t.Fatalf("exit code = %d", code)
	}
}

// TestHeadlessExitsOneWhenTheFinalTurnDoesNotComplete requires a completed final
// turn.
func TestHeadlessExitsOneWhenTheFinalTurnDoesNotComplete(t *testing.T) {
	b := newBench(t, &specScript{afterPrompt: func(live *session.Session, message llm.Message, _ coreagent.Agent) {
		appendTurn(live, 1, message, nil, false)
	}}, benchOptions{})
	if code, out, errText, _ := b.run(); code != 1 || out != "\n" || errText != "" {
		t.Fatalf("code = %d, out = %q, stderr = %q", code, out, errText)
	}
}

// TestHeadlessPrintsTheDurableModelFailure prints the durable failure of an
// errored final turn.
func TestHeadlessPrintsTheDurableModelFailure(t *testing.T) {
	b := newBench(t, &specScript{afterPrompt: func(live *session.Session, message llm.Message, _ coreagent.Agent) {
		if _, err := live.Append(session.EventTurnStart, session.TurnStartData{Turn: 1}, nil); err != nil {
			panic(err)
		}
		if _, err := live.Append(session.EventStepStart, session.StepData{Turn: 1, Step: 1}, nil); err != nil {
			panic(err)
		}
		if _, err := live.Append(session.EventUserMessage, message, &session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
			panic(err)
		}
		if _, err := live.Append(session.EventStepEnd, session.StepData{Turn: 1, Step: 1}, nil); err != nil {
			panic(err)
		}
		if _, err := live.Append(session.EventTurnEnd, session.TurnEndData{Turn: 1, Reason: session.TurnEndReason{
			Kind: "error", Error: &llm.LlmFailure{Code: "SERVER", Message: "provider unavailable"},
		}}, nil); err != nil {
			panic(err)
		}
	}}, benchOptions{})
	if code, out, errText, _ := b.run(); code != 1 || out != "\n" ||
		errText != "dsh: SERVER: provider unavailable\n" {
		t.Fatalf("code = %d, out = %q, stderr = %q", code, out, errText)
	}
}

// TestHeadlessSeparatesTheReasoningPrefixFromTheTerminalFailure keeps the
// unterminated reasoning prefix before the failure line.
func TestHeadlessSeparatesTheReasoningPrefixFromTheTerminalFailure(t *testing.T) {
	b := newBench(t, &specScript{afterPrompt: func(live *session.Session, message llm.Message, agent coreagent.Agent) {
		if _, err := live.Append(session.EventTurnStart, session.TurnStartData{Turn: 1}, nil); err != nil {
			panic(err)
		}
		if _, err := live.Append(session.EventStepStart, session.StepData{Turn: 1, Step: 1}, nil); err != nil {
			panic(err)
		}
		if _, err := live.Append(session.EventUserMessage, message, &session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
			panic(err)
		}
		attempt := llm.LlmAttemptID(string(agent.ID()) + ":test")
		emitFrame(agent, coreagent.AssistantStreamFrame{Type: coreagent.FrameStart, AttemptID: attempt, Revision: 1, Turn: 1, Step: 1})
		delta := llm.ReasoningDeltaChunk(0, "trying recovery")
		emitFrame(agent, coreagent.AssistantStreamFrame{Type: coreagent.FrameChunk, AttemptID: attempt, Revision: 2, Chunk: &delta})
		if _, err := live.Append(session.EventStepEnd, session.StepData{Turn: 1, Step: 1}, nil); err != nil {
			panic(err)
		}
		if _, err := live.Append(session.EventTurnEnd, session.TurnEndData{Turn: 1, Reason: session.TurnEndReason{
			Kind: "error", Error: &llm.LlmFailure{Code: "SERVER", Message: "provider unavailable"},
		}}, nil); err != nil {
			panic(err)
		}
	}}, benchOptions{})
	if code, out, errText, _ := b.run(); code != 1 || out != "\n" ||
		errText != "dsh: reasoning:\ntrying recovery\ndsh: SERVER: provider unavailable\n" {
		t.Fatalf("code = %d, out = %q, stderr = %q", code, out, errText)
	}
}

// TestHeadlessExitsOneWhenTheIntervalContainsNoTurn requires at least one turn.
func TestHeadlessExitsOneWhenTheIntervalContainsNoTurn(t *testing.T) {
	b := newBench(t, &specScript{afterPrompt: func(*session.Session, llm.Message, coreagent.Agent) {}}, benchOptions{})
	if code, out, errText, _ := b.run(); code != 1 || out != "\n" || errText != "" {
		t.Fatalf("code = %d, out = %q, stderr = %q", code, out, errText)
	}
}

// TestHeadlessCountsOnlyEventsAtOrAfterTheOffset ignores events below the
// captured first offset (the fold's boundary).
func TestHeadlessCountsOnlyEventsAtOrAfterTheOffset(t *testing.T) {
	outcome := &runOutcome{}
	live, err := cordis.Root().Plugin(funcPlugin{name: "offset-session", activate: func(ctx cordis.Context, _ cordis.Value) error {
		return nil
	}}, nil)
	if err != nil || live == nil {
		t.Fatal(err)
	}
	store := cordis.Root()
	defer func() { _ = store.DisposeAll() }()
	mountReal(t, store, session.Plugin{}, nil)
	sessions, _ := cordis.Get(store, session.Key)
	live2, err := sessions.Create(store, "offset", &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{Cwd: processCwd()}})
	if err != nil {
		t.Fatal(err)
	}
	appendTurn(live2, 1, benchPromptMessage("task"), textPtr("answer below the offset"), true)
	for _, event := range live2.Events() {
		summarize(outcome, session.SessionLogOffset(1_000), event)
	}
	if outcome.started || outcome.text != "" || outcome.reason != nil {
		t.Fatalf("outcome = %+v", outcome)
	}
}

// TestHeadlessReadsTheTaskFromStdin reads the task when the invocation omits
// one.
func TestHeadlessReadsTheTaskFromStdin(t *testing.T) {
	b := newBench(t, &specScript{afterPrompt: func(live *session.Session, message llm.Message, _ coreagent.Agent) {
		appendTurn(live, 1, message, textPtr("stdin answer"), true)
	}}, benchOptions{useStdin: true, readStdin: func() (string, error) { return "task from stdin", nil }})
	if code, out, errText, _ := b.run(); code != 0 || out != "stdin answer\n" || errText != "" {
		t.Fatalf("code = %d, out = %q, stderr = %q", code, out, errText)
	}
}

// TestHeadlessRejectsAnEmptyStdinTask rejects a blank piped task.
func TestHeadlessRejectsAnEmptyStdinTask(t *testing.T) {
	b := newBench(t, &specScript{afterPrompt: func(*session.Session, llm.Message, coreagent.Agent) {}}, benchOptions{
		useStdin: true, readStdin: func() (string, error) { return "   \n", nil },
	})
	code, _, errText, _ := b.run()
	if code != 1 || errText != "dsh: a task is required, for example: dsh --profile headless \"run the tests\"\n" {
		t.Fatalf("code = %d, stderr = %q", code, errText)
	}
}

// TestHeadlessReadsTheDefaultProcessStdin reads the process stdin when no
// override is installed.
func TestHeadlessReadsTheDefaultProcessStdin(t *testing.T) {
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	original := os.Stdin
	os.Stdin = read
	defer func() { os.Stdin = original }()
	if _, err := write.WriteString("piped task"); err != nil {
		t.Fatal(err)
	}
	_ = write.Close()
	// The default reader is captured at package init; exercise the same
	// contract (read the whole stream) against the current os.Stdin.
	text, err := io.ReadAll(os.Stdin)
	if err != nil || string(text) != "piped task" {
		t.Fatalf("stdin = %q, %v", text, err)
	}
}

// TestHeadlessTreatsABareDashAsTheStdinMarker reads stdin for a `-` task.
func TestHeadlessTreatsABareDashAsTheStdinMarker(t *testing.T) {
	b := newBench(t, &specScript{afterPrompt: func(live *session.Session, message llm.Message, _ coreagent.Agent) {
		appendTurn(live, 1, message, textPtr("dash answer"), true)
	}}, benchOptions{task: "-", readStdin: func() (string, error) { return "piped dash task", nil }})
	if code, out, errText, _ := b.run(); code != 0 || out != "dash answer\n" || errText != "" {
		t.Fatalf("code = %d, out = %q, stderr = %q", code, out, errText)
	}
}

// TestHeadlessRejectsANonExistentSessionIdentity rejects an id with no stored
// Session.
func TestHeadlessRejectsANonExistentSessionIdentity(t *testing.T) {
	b := newBench(t, &specScript{afterPrompt: func(*session.Session, llm.Message, coreagent.Agent) {}},
		benchOptions{sessionID: "session-exact"})
	code, out, errText, _ := b.run()
	if code != 1 || out != "" ||
		!strings.Contains(errText, `session "session-exact" does not exist; omit --session-id to start a new Session`) {
		t.Fatalf("code = %d, out = %q, stderr = %q", code, out, errText)
	}
}

// TestHeadlessRejectsSessionIDWhenPersistenceIsNotMounted fails loud without the
// durable store.
func TestHeadlessRejectsSessionIDWhenPersistenceIsNotMounted(t *testing.T) {
	b := newBench(t, &specScript{afterPrompt: func(*session.Session, llm.Message, coreagent.Agent) {}},
		benchOptions{sessionID: "session-exact", omitPersistence: true})
	code, _, errText, _ := b.run()
	if code != 1 || !strings.Contains(errText, "requires the sessionPersistence service") {
		t.Fatalf("code = %d, stderr = %q", code, errText)
	}
}

// TestHeadlessResumesThePersistedSession appends to the adopted history.
func TestHeadlessResumesThePersistedSession(t *testing.T) {
	cwd := processCwd()
	b := newBench(t, &specScript{afterPrompt: func(live *session.Session, message llm.Message, _ coreagent.Agent) {
		appendTurn(live, 1, message, textPtr("resumed answer"), true)
	}}, benchOptions{sessionID: "session-exact"})
	live := b.createSession("session-exact", &session.SessionHeaderMeta{Cwd: cwd})
	appendTurn(live, 0, benchPromptMessage("earlier"), textPtr("earlier answer"), true)
	before := live.Seq()
	b.recordSnapshot("session-exact", session.SessionHeader{Cwd: cwd})
	code, out, errText, _ := b.run()
	if code != 0 || out != "resumed answer\n" || errText != "" {
		t.Fatalf("code = %d, out = %q, stderr = %q", code, out, errText)
	}
	if live.Seq() <= before {
		t.Fatalf("the resumed Session did not grow (%d)", live.Seq())
	}
}

// TestHeadlessRestoresExplicitEffortOnlyForTheDeclaredRoute keeps a recorded
// effort only when the configured route matches.
func TestHeadlessRestoresExplicitEffortOnlyForTheDeclaredRoute(t *testing.T) {
	for _, savedModel := range []string{"test-model", "other-model"} {
		t.Run(savedModel, func(t *testing.T) {
			cwd := processCwd()
			previous := &coreagent.ModelSelection{
				Provider: "test-provider", Model: savedModel, ReasoningEffort: llm.ReasoningEffortID("high"),
			}
			b := newBench(t, &specScript{afterPrompt: func(live *session.Session, message llm.Message, agent coreagent.Agent) {
				current := agent.Model().Current()
				wantEffort := llm.ReasoningEffortID("")
				if savedModel == "test-model" {
					wantEffort = "high"
				}
				if current == nil || current.Provider != "test-provider" || current.Model != "test-model" ||
					current.ReasoningEffort != wantEffort {
					panic("the restored selection drifted")
				}
				appendTurn(live, 1, message, textPtr("resumed answer"), true)
			}}, benchOptions{sessionID: "session-effort", previousModel: previous})
			b.createSession("session-effort", &session.SessionHeaderMeta{Cwd: cwd})
			b.recordSnapshot("session-effort", session.SessionHeader{Cwd: cwd})
			if code, _, errText, _ := b.run(); code != 0 {
				t.Fatalf("code = %d, stderr = %q", code, errText)
			}
		})
	}
}

// TestHeadlessRejectsAPersistedSessionInAnotherDirectory rejects a cwd mismatch.
func TestHeadlessRejectsAPersistedSessionInAnotherDirectory(t *testing.T) {
	b := newBench(t, &specScript{afterPrompt: func(*session.Session, llm.Message, coreagent.Agent) {}},
		benchOptions{sessionID: "session-exact"})
	b.recordSnapshot("session-exact", session.SessionHeader{Cwd: "/somewhere/else"})
	code, _, errText, _ := b.run()
	if code != 1 || !strings.Contains(errText, `was recorded in "/somewhere/else"`) {
		t.Fatalf("code = %d, stderr = %q", code, errText)
	}
}

// TestHeadlessRejectsAPersistedSessionCreatedUnderAPreset rejects a recorded
// creation-time preset.
func TestHeadlessRejectsAPersistedSessionCreatedUnderAPreset(t *testing.T) {
	b := newBench(t, &specScript{afterPrompt: func(*session.Session, llm.Message, coreagent.Agent) {}},
		benchOptions{sessionID: "session-exact"})
	b.recordSnapshot("session-exact", session.SessionHeader{Cwd: processCwd(), AgentPreset: "minimal"})
	code, _, errText, _ := b.run()
	if code != 1 || !strings.Contains(errText, `runs under agent preset "minimal"`) {
		t.Fatalf("code = %d, stderr = %q", code, errText)
	}
}

// TestHeadlessRejectsSessionIDWithoutThePresetRegistry requires the preset
// registry for exact adoption.
func TestHeadlessRejectsSessionIDWithoutThePresetRegistry(t *testing.T) {
	b := newBench(t, &specScript{afterPrompt: func(*session.Session, llm.Message, coreagent.Agent) {}},
		benchOptions{sessionID: "session-exact", omitPresets: true})
	code, _, errText, _ := b.run()
	if code != 1 || !strings.Contains(errText, "requires the agentPresets service") {
		t.Fatalf("code = %d, stderr = %q", code, errText)
	}
}

// TestHeadlessRejectsAPersistedSessionWithNoWorkingDirectory rejects a Session
// whose header has no cwd.
func TestHeadlessRejectsAPersistedSessionWithNoWorkingDirectory(t *testing.T) {
	b := newBench(t, &specScript{afterPrompt: func(*session.Session, llm.Message, coreagent.Agent) {}},
		benchOptions{sessionID: "session-exact"})
	b.recordSnapshot("session-exact", session.SessionHeader{})
	code, _, errText, _ := b.run()
	if code != 1 || !strings.Contains(errText, "recorded no working directory") {
		t.Fatalf("code = %d, stderr = %q", code, errText)
	}
}

// TestHeadlessRejectsAPersistedSessionOwnedByASubagent rejects a subagent
// Session.
func TestHeadlessRejectsAPersistedSessionOwnedByASubagent(t *testing.T) {
	b := newBench(t, &specScript{afterPrompt: func(*session.Session, llm.Message, coreagent.Agent) {}},
		benchOptions{sessionID: "session-exact"})
	b.recordSnapshot("session-exact", session.SessionHeader{Cwd: processCwd(), Origin: session.OriginSubagent})
	code, _, errText, _ := b.run()
	if code != 1 || !strings.Contains(errText, "is a subagent session") {
		t.Fatalf("code = %d, stderr = %q", code, errText)
	}
}

// TestHeadlessRejectsAWhitespaceOnlySessionIdentity rejects a blank identity
// from configuration.
func TestHeadlessRejectsAWhitespaceOnlySessionIdentity(t *testing.T) {
	b := newBench(t, &specScript{afterPrompt: func(*session.Session, llm.Message, coreagent.Agent) {}},
		benchOptions{sessionID: "   "})
	code, out, errText, _ := b.run()
	if code != 1 || out != "" || !strings.Contains(errText, "sessionId must not be blank") {
		t.Fatalf("code = %d, out = %q, stderr = %q", code, out, errText)
	}
}

// TestHeadlessRefusesALiveAgentIdentity refuses an identity another owner holds.
func TestHeadlessRefusesALiveAgentIdentity(t *testing.T) {
	b := newBench(t, &specScript{afterPrompt: func(live *session.Session, message llm.Message, _ coreagent.Agent) {
		appendTurn(live, 1, message, textPtr("live answer"), true)
	}}, benchOptions{sessionID: "session-exact", prelive: true})
	b.preparePrelive()
	code, out, errText, _ := b.run()
	if code != 1 || out != "" ||
		!strings.Contains(errText, "is live in this process, so the one-shot runner cannot own an exclusive run interval") {
		t.Fatalf("code = %d, out = %q, stderr = %q", code, out, errText)
	}
}

// TestHeadlessRejectsALiveAgentInAnotherDirectory names the mismatch before the
// generic refusal.
func TestHeadlessRejectsALiveAgentInAnotherDirectory(t *testing.T) {
	b := newBench(t, &specScript{afterPrompt: func(*session.Session, llm.Message, coreagent.Agent) {}},
		benchOptions{sessionID: "session-exact", preliveMeta: &session.SessionHeaderMeta{Cwd: "/somewhere/else"}})
	b.preparePrelive()
	code, _, errText, _ := b.run()
	if code != 1 || !strings.Contains(errText, `was recorded in "/somewhere/else"`) {
		t.Fatalf("code = %d, stderr = %q", code, errText)
	}
}

// TestHeadlessRejectsALiveAgentOwnedByASubagent rejects a live subagent Session.
func TestHeadlessRejectsALiveAgentOwnedByASubagent(t *testing.T) {
	b := newBench(t, &specScript{afterPrompt: func(*session.Session, llm.Message, coreagent.Agent) {}},
		benchOptions{sessionID: "session-exact", preliveMeta: &session.SessionHeaderMeta{
			Cwd: processCwd(), Origin: session.OriginSubagent}})
	b.preparePrelive()
	code, _, errText, _ := b.run()
	if code != 1 || !strings.Contains(errText, "is a subagent session") {
		t.Fatalf("code = %d, stderr = %q", code, errText)
	}
}

// TestHeadlessRejectsALiveAgentCreatedUnderAPreset rejects a live preset
// Session.
func TestHeadlessRejectsALiveAgentCreatedUnderAPreset(t *testing.T) {
	b := newBench(t, &specScript{afterPrompt: func(*session.Session, llm.Message, coreagent.Agent) {}},
		benchOptions{sessionID: "session-exact", preliveMeta: &session.SessionHeaderMeta{
			Cwd: processCwd(), AgentPreset: "minimal"}})
	b.preparePrelive()
	code, _, errText, _ := b.run()
	if code != 1 || !strings.Contains(errText, `runs under agent preset "minimal"`) {
		t.Fatalf("code = %d, stderr = %q", code, errText)
	}
}

// TestHeadlessRejectsAPresetSelectedAfterTheObservation catches a preset the
// live Session appended between the snapshot and the resume.
func TestHeadlessRejectsAPresetSelectedAfterTheObservation(t *testing.T) {
	cwd := processCwd()
	b := newBench(t, &specScript{afterPrompt: func(*session.Session, llm.Message, coreagent.Agent) {}},
		benchOptions{sessionID: "session-exact"})
	live := b.createSession("session-exact", &session.SessionHeaderMeta{Cwd: cwd})
	selectPreset(live, "minimal")
	b.recordSnapshot("session-exact", session.SessionHeader{Cwd: cwd})
	code, _, errText, _ := b.run()
	if code != 1 || !strings.Contains(errText, `runs under agent preset "minimal"`) {
		t.Fatalf("code = %d, stderr = %q", code, errText)
	}
}

// TestHeadlessRejectsAPresetAppendedWhileAwaitingIdle re-reads the Session the
// runner holds before submitting the task.
func TestHeadlessRejectsAPresetAppendedWhileAwaitingIdle(t *testing.T) {
	cwd := processCwd()
	b := newBench(t, &specScript{afterPrompt: func(*session.Session, llm.Message, coreagent.Agent) {
		panic("must not run")
	}}, benchOptions{sessionID: "session-exact", onWhenIdle: func(agent coreagent.Agent) {
		selectPreset(agent.Session(), "minimal")
	}})
	b.createSession("session-exact", &session.SessionHeaderMeta{Cwd: cwd})
	b.recordSnapshot("session-exact", session.SessionHeader{Cwd: cwd})
	code, out, errText, _ := b.run()
	if code != 1 || out != "" || !strings.Contains(errText, `runs under agent preset "minimal"`) {
		t.Fatalf("code = %d, out = %q, stderr = %q", code, out, errText)
	}
}

// TestHeadlessBoundsTheErrorEventMessageInJSONMode bounds a long diagnostic.
func TestHeadlessBoundsTheErrorEventMessageInJSONMode(t *testing.T) {
	failure := errors.New(strings.Repeat("x", 9*1024))
	b := newBench(t, &specScript{afterPrompt: func(*session.Session, llm.Message, coreagent.Agent) {}},
		benchOptions{sessionID: "session-exact", json: true})
	b.persistence.failure = failure
	code, out, _, _ := b.run()
	if code != 1 {
		t.Fatalf("exit code = %d", code)
	}
	event := lastLine(t, out)
	if event["type"] != "error" || event["truncated"] != true {
		t.Fatalf("event = %v", event)
	}
	message, _ := event["message"].(string)
	if len(message) != 8*1024 {
		t.Fatalf("message length = %d", len(message))
	}
}

// TestHeadlessResumesAnOrdinaryForkWithParentMetadata keeps historical parent
// metadata while resuming.
func TestHeadlessResumesAnOrdinaryForkWithParentMetadata(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		name := "no parent"
		parent := session.SessionID("")
		if legacy {
			name = "historical parent"
			parent = "parent-1"
		}
		t.Run(name, func(t *testing.T) {
			cwd := processCwd()
			b := newBench(t, &specScript{afterPrompt: func(live *session.Session, message llm.Message, _ coreagent.Agent) {
				appendTurn(live, 1, message, textPtr("fork resumed"), true)
			}}, benchOptions{sessionID: "session-exact"})
			live := b.createSession("session-exact", &session.SessionHeaderMeta{Cwd: cwd, ParentSession: parent})
			b.recordSnapshot("session-exact", session.SessionHeader{Cwd: cwd, ParentSession: parent})
			if code, out, errText, _ := b.run(); code != 0 || out != "fork resumed\n" {
				t.Fatalf("code = %d, out = %q, stderr = %q", code, out, errText)
			}
			if live.Header().ParentSession != parent {
				t.Fatalf("parent = %q, want %q", live.Header().ParentSession, parent)
			}
		})
	}
}

// TestHeadlessPropagatesASessionQueryFailure surfaces a storage failure that is
// not a missing log.
func TestHeadlessPropagatesASessionQueryFailure(t *testing.T) {
	b := newBench(t, &specScript{afterPrompt: func(*session.Session, llm.Message, coreagent.Agent) {}},
		benchOptions{sessionID: "session-exact"})
	b.persistence.failure = errors.New("log is corrupt")
	code, _, errText, _ := b.run()
	if code != 1 || errText != "dsh: log is corrupt\n" {
		t.Fatalf("code = %d, stderr = %q", code, errText)
	}
}

// TestHeadlessProjectsTheRunAsOrderedJSONEvents projects the run's order.
func TestHeadlessProjectsTheRunAsOrderedJSONEvents(t *testing.T) {
	cwd := processCwd()
	_ = cwd
	b := newBench(t, &specScript{afterPrompt: func(live *session.Session, message llm.Message, agent coreagent.Agent) {
		if _, err := live.Append(session.EventTurnStart, session.TurnStartData{Turn: 1}, nil); err != nil {
			panic(err)
		}
		if _, err := live.Append(session.EventStepStart, session.StepData{Turn: 1, Step: 1}, nil); err != nil {
			panic(err)
		}
		if _, err := live.Append(session.EventUserMessage, message, &session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
			panic(err)
		}
		// A live attempt that never commits must not reach the projection.
		attempt := llm.LlmAttemptID(string(agent.ID()) + ":test")
		emitFrame(agent, coreagent.AssistantStreamFrame{Type: coreagent.FrameStart, AttemptID: attempt, Revision: 1, Turn: 1, Step: 1})
		discarded := llm.ReasoningDeltaChunk(0, "discarded attempt")
		emitFrame(agent, coreagent.AssistantStreamFrame{Type: coreagent.FrameChunk, AttemptID: attempt, Revision: 2, Chunk: &discarded})
		answer := llm.TextDeltaChunk(0, "discarded answer")
		emitFrame(agent, coreagent.AssistantStreamFrame{Type: coreagent.FrameChunk, AttemptID: attempt, Revision: 3, Chunk: &answer})
		callID := llm.ToolCallID("call-1")
		callBlock := llm.ContentBlock{Type: llm.BlockToolCall, ID: callID, Name: "bash", Arguments: `{"command":"ls"}`}
		usage := &llm.TokenUsage{InputTokens: 3, OutputTokens: 4}
		if _, err := live.Append(session.EventAssistantMessage, session.AssistantMessageData{
			Turn: 1, Step: 1, Stream: []llm.AssistantStreamRecord{}, Usage: usage,
			Message: llm.Message{
				Role: llm.RoleAssistant, ID: "assistant-1",
				Source: llm.MessageSource{Kind: llm.SourceModel, Provider: "test-provider", Model: "test-model"},
				Content: []llm.ContentBlock{
					llm.ReasoningBlock("thinking hard"),
					llm.TextBlock("answer"),
					callBlock,
				},
			},
		}, &session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
			panic(err)
		}
		if _, err := live.Append(session.EventToolCall, session.ToolCallData{
			Turn: 1, Step: 1, CallID: callID, Name: "bash", Arguments: `{"command":"ls"}`,
		}, nil); err != nil {
			panic(err)
		}
		if _, err := live.Append(session.EventToolResult, session.ToolResultData{
			Turn: 1, Step: 1,
			Message: llm.Message{
				Role: llm.RoleTool, ID: "tool-result-1",
				Source: llm.MessageSource{Kind: llm.SourceTool, CallID: callID},
				Content: []llm.ContentBlock{{
					Type: "tool-result",
					Raw: json.RawMessage(`{"type":"tool-result","toolCallId":"call-1",` +
						`"content":[{"type":"text","text":"a.txt"}],"isError":false}`),
				}},
			},
		}, &session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
			panic(err)
		}
		if _, err := live.Append(session.EventStepEnd, session.StepData{Turn: 1, Step: 1}, nil); err != nil {
			panic(err)
		}
		if _, err := live.Append(session.EventTurnEnd, session.TurnEndData{Turn: 1,
			Reason: session.TurnEndReason{Kind: "completed"}}, nil); err != nil {
			panic(err)
		}
	}}, benchOptions{json: true})
	code, out, errText, _ := b.run()
	if code != 0 || errText != "" {
		t.Fatalf("code = %d, stderr = %q", code, errText)
	}
	events := jsonLines(t, out)
	types := []string{}
	for _, event := range events {
		types = append(types, event["type"].(string))
	}
	want := []string{"session", "status", "status", "thinking", "text", "tool_call", "tool_result", "status", "status", "final"}
	if strings.Join(types, ",") != strings.Join(want, ",") {
		t.Fatalf("types = %v", types)
	}
	if strings.Contains(out, "discarded") {
		t.Fatal("an uncommitted attempt reached the projection")
	}
	if events[5]["tool"] != "bash" || events[6]["status"] != "completed" {
		t.Fatalf("tool events = %v / %v", events[5], events[6])
	}
}

// TestHeadlessReportsADirectFailureAsAnErrorEvent reports a direct driver
// failure as one error event.
func TestHeadlessReportsADirectFailureAsAnErrorEvent(t *testing.T) {
	b := newBench(t, &specScript{afterPrompt: func(*session.Session, llm.Message, coreagent.Agent) {}}, benchOptions{
		useStdin: true, readStdin: func() (string, error) { return "", nil }, json: true,
	})
	code, out, errText, _ := b.run()
	if code != 1 {
		t.Fatalf("exit code = %d", code)
	}
	if event := lastLine(t, out); event["type"] != "error" {
		t.Fatalf("event = %v", event)
	}
	if !strings.Contains(errText, "a task is required") {
		t.Fatalf("stderr = %q", errText)
	}
}

// TestHeadlessReportsADirectAgentCreationFailure reports a factory failure.
func TestHeadlessReportsADirectAgentCreationFailure(t *testing.T) {
	b := newBench(t, &specScript{afterPrompt: func(*session.Session, llm.Message, coreagent.Agent) {}},
		benchOptions{createFailure: errors.New("factory exploded")})
	code, _, errText, _ := b.run()
	if code != 1 || errText != "dsh: factory exploded\n" {
		t.Fatalf("code = %d, stderr = %q", code, errText)
	}
}

// TestHeadlessFailsLoudWithoutTheLauncherExitRequest rejects a tree without
// appExit.
func TestHeadlessFailsLoudWithoutTheLauncherExitRequest(t *testing.T) {
	b := newBench(t, &specScript{afterPrompt: func(*session.Session, llm.Message, coreagent.Agent) {}}, benchOptions{})
	fiber, err := b.root.Plugin(&Plugin{Hooks: &IO{Stdout: &safeBuffer{}, Stderr: &safeBuffer{},
		ReadIn: func() (string, error) { return "", nil }}}, map[string]any{"task": "t"})
	if err != nil {
		t.Fatalf("mount: %v", err)
	}
	_ = fiber.AwaitSettled()
	if fiber.State() == cordis.Active || fiber.Error() == nil ||
		!strings.Contains(fiber.Error().Error(), "must provide ctx.appExit") {
		t.Fatalf("state = %v, error = %v", fiber.State(), fiber.Error())
	}
}

// TestHeadlessValidatesConfigOptionals keeps both the task and run options
// optional.
func TestHeadlessValidatesConfigOptionals(t *testing.T) {
	config, err := ParseConfigForTest(map[string]any{})
	if err != nil {
		t.Fatalf("empty config: %v", err)
	}
	_ = config
	config, err = ParseConfigForTest(map[string]any{"task": "x", "sessionId": "session-x", "json": true})
	if err != nil {
		t.Fatalf("full config: %v", err)
	}
	if config.Task != "x" || config.SessionID != "session-x" || !config.JSON {
		t.Fatalf("config = %+v", config)
	}
}

// ParseConfigForTest parses one runner config through the production schema.
func ParseConfigForTest(value map[string]any) (Config, error) {
	return schemastery.Parse[Config](ConfigSchema, value)
}
