// Port of the injected-failure variants DSH covers in
// packages/bundle/headless/tests/terminal-failures.spec.ts. DSH patches
// `session.append`, `agent.whenIdle` and `subagents.waitForTreeWork`; this port
// injects at the same points with production seams: a Session append veto (the
// pre-commit refusal point) and the scripted Agent's own failure reporting, which
// is what the real loop emits after an append failure.

package headless

import (
	"errors"
	"strings"
	"testing"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// reportAgentError publishes the `agent/error` the real loop emits after a
// failed append.
func reportAgentError(agent coreagent.Agent, failure error) {
	agent.Ctx().Emit(coreagent.EventError, coreagent.ErrorPayload{Agent: agent, Error: failure})
}

// appendTurnForTest appends one turn and returns the failure instead of
// panicking, so a script can inject it exactly where DSH's spy throws.
func appendTurnForTest(live *session.Session, turn int, message llm.Message, text *string, completed bool) error {
	appended := &session.SurfaceIntent{SurfaceOp: session.AppendOp}
	if _, err := live.Append(session.EventTurnStart, session.TurnStartData{Turn: turn}, nil); err != nil {
		return err
	}
	if _, err := live.Append(session.EventStepStart, session.StepData{Turn: turn, Step: 1}, nil); err != nil {
		return err
	}
	if _, err := live.Append(session.EventUserMessage, message, appended); err != nil {
		return err
	}
	if text != nil {
		if _, err := live.Append(session.EventAssistantMessage, session.AssistantMessageData{
			Turn: turn, Step: 1, Stream: []llm.AssistantStreamRecord{},
			Message: llm.Message{
				Role: llm.RoleAssistant, ID: llm.MessageID("assistant-" + strings.Repeat("x", turn)),
				Content: []llm.ContentBlock{llm.TextBlock(*text)},
				Source:  llm.MessageSource{Kind: llm.SourceModel, Provider: "test-provider", Model: "test-model"},
			},
		}, appended); err != nil {
			return err
		}
	}
	if _, err := live.Append(session.EventStepEnd, session.StepData{Turn: turn, Step: 1}, nil); err != nil {
		return err
	}
	reason := session.TurnEndReason{Kind: "completed"}
	if !completed {
		reason = session.TurnEndReason{Kind: "aborted", Reason: &session.AgentCancelCause{Kind: "user"}}
	}
	_, err := live.Append(session.EventTurnEnd, session.TurnEndData{Turn: turn, Reason: reason}, nil)
	return err
}

// vetoTurnEvent refuses one event type of every turn at or after `fromTurn`.
func vetoTurnEvent(live *session.Session, eventType string, fromTurn int, message string) {
	live.AddAppendVeto(func(_ *session.Session, event session.SessionEvent) error {
		if event.Type != eventType {
			return nil
		}
		var data struct {
			Turn int `json:"turn"`
		}
		if event.DecodeData(&data) != nil || data.Turn < fromTurn {
			return nil
		}
		return errors.New(message)
	})
}

// vetoOnceTurnEvent refuses one later event type exactly once, so the next
// delivery can recover.
func vetoOnceTurnEvent(live *session.Session, eventType string, fromTurn int, message string) {
	fired := false
	live.AddAppendVeto(func(_ *session.Session, event session.SessionEvent) error {
		if fired || event.Type != eventType {
			return nil
		}
		var data struct {
			Turn int `json:"turn"`
		}
		if event.DecodeData(&data) != nil || data.Turn < fromTurn {
			return nil
		}
		fired = true
		return errors.New(message)
	})
}

// TestHeadlessFailsAfterALaterEventCannotCommit covers DSH's four
// (failedEvent × json) variants: a summary append that cannot commit fails the
// run with the durable error on stderr and no final line.
func TestHeadlessFailsAfterALaterEventCannotCommit(t *testing.T) {
	for _, failedEvent := range []string{session.EventTurnStart, session.EventTurnEnd} {
		for _, jsonMode := range []bool{false, true} {
			name := failedEvent + " json=" + boolName(jsonMode)
			t.Run(name, func(t *testing.T) {
				var b *bench
				b = newBench(t, &specScript{afterPrompt: func(live *session.Session, message llm.Message, agent coreagent.Agent) {
					if b.nextWake() > 1 {
						if err := appendTurnForTest(live, 2, message, textPtr("summary"), true); err != nil {
							reportAgentError(agent, err)
						}
						return
					}
					// First turn completes; the later summary is the one that fails.
					if err := appendTurnForTest(live, 1, message, textPtr("waiting"), true); err != nil {
						reportAgentError(agent, err)
						return
					}
					vetoTurnEvent(live, failedEvent, 2, "summary "+failedEvent+" unavailable")
					if err := agent.Followup(benchPromptMessage("child result")); err != nil {
						reportAgentError(agent, err)
					}
				}}, benchOptions{json: jsonMode})
				code, out, errText, _ := b.run()
				if code != 1 {
					t.Fatalf("exit code = %d", code)
				}
				wantErr := "dsh: summary " + failedEvent + " unavailable\n"
				if errText != wantErr {
					t.Fatalf("stderr = %q, want %q", errText, wantErr)
				}
				if jsonMode {
					event := lastLine(t, out)
					if event["type"] != "error" || event["message"] != "summary "+failedEvent+" unavailable" {
						t.Fatalf("last event = %v", event)
					}
					for _, line := range jsonLines(t, out) {
						if line["type"] == "final" {
							t.Fatal("a final line followed the failure")
						}
					}
				} else if out != "" {
					t.Fatalf("stdout = %q", out)
				}
			})
		}
	}
}

// boolName renders a boolean for a subtest name.
func boolName(value bool) string {
	if value {
		return "true"
	}
	return "false"
}

// TestHeadlessUsesTheDurableOutcomeAfterASummaryError reports the failure when
// no later durable terminal recovers it, and succeeds when one does.
func TestHeadlessUsesTheDurableOutcomeAfterASummaryError(t *testing.T) {
	for _, recover := range []bool{false, true} {
		name := "unrecovered"
		if recover {
			name = "recovered"
		}
		t.Run(name, func(t *testing.T) {
			var b *bench
			b = newBench(t, &specScript{afterPrompt: func(live *session.Session, message llm.Message, agent coreagent.Agent) {
				switch b.nextWake() {
				case 1:
					if err := appendTurnForTest(live, 1, message, textPtr("waiting"), true); err != nil {
						reportAgentError(agent, err)
						return
					}
					if err := agent.Followup(benchPromptMessage("child result")); err != nil {
						reportAgentError(agent, err)
					}
				case 2:
					// The woken turn fails at its hook: the error is reported and the
					// turn closes as a durable error reason (what the real loop does).
					failure := errors.New("summary hook failed")
					reportAgentError(agent, failure)
					if _, err := live.Append(session.EventTurnEnd, session.TurnEndData{Turn: 2, Reason: session.TurnEndReason{
						Kind: "error", Error: &llm.LlmFailure{Code: "UNKNOWN", Message: failure.Error()},
					}}, nil); err != nil {
						reportAgentError(agent, err)
					}
					if recover {
						if err := agent.Followup(benchPromptMessage("child result")); err != nil {
							reportAgentError(agent, err)
						}
					}
				default:
					if err := appendTurnForTest(live, 3, message, textPtr("recovered"), true); err != nil {
						reportAgentError(agent, err)
					}
				}
			}}, benchOptions{})
			code, out, errText, _ := b.run()
			if recover {
				if code != 0 || out != "recovered\n" || errText != "" {
					t.Fatalf("code = %d, out = %q, stderr = %q", code, out, errText)
				}
				return
			}
			if code != 1 || out != "waiting\n" || errText != "dsh: UNKNOWN: summary hook failed\n" {
				t.Fatalf("code = %d, out = %q, stderr = %q", code, out, errText)
			}
		})
	}
}

// firstText returns the first text block of one message.
func firstText(message llm.Message) string {
	for _, block := range message.Content {
		if block.Type == llm.BlockText {
			return block.Text
		}
	}
	return ""
}

// TestHeadlessAcceptsARecoveredSummaryAfterAMissingEvent keeps the successful
// summary after one refused lifecycle append.
func TestHeadlessAcceptsARecoveredSummaryAfterAMissingEvent(t *testing.T) {
	for _, failedEvent := range []string{session.EventTurnStart, session.EventTurnEnd} {
		t.Run(failedEvent, func(t *testing.T) {
			var b *bench
			b = newBench(t, &specScript{afterPrompt: func(live *session.Session, message llm.Message, agent coreagent.Agent) {
				switch b.nextWake() {
				case 1:
					if err := appendTurnForTest(live, 1, message, textPtr("waiting"), true); err != nil {
						reportAgentError(agent, err)
						return
					}
					vetoOnceTurnEvent(live, failedEvent, 2, "summary "+failedEvent+" unavailable")
					if err := agent.Followup(benchPromptMessage("child result")); err != nil {
						reportAgentError(agent, err)
					}
				case 2:
					if err := appendTurnForTest(live, 2, message, textPtr("missing"), true); err != nil {
						reportAgentError(agent, err)
					}
					// The next delivery runs in its own Turn and recovers the run.
					if err := agent.Followup(benchPromptMessage("child result")); err != nil {
						reportAgentError(agent, err)
					}
				default:
					if err := appendTurnForTest(live, 3, message, textPtr("recovered"), true); err != nil {
						reportAgentError(agent, err)
					}
				}
			}}, benchOptions{})
			if code, out, errText, _ := b.run(); code != 0 || out != "recovered\n" || errText != "" {
				t.Fatalf("code = %d, out = %q, stderr = %q", code, out, errText)
			}
		})
	}
}

// TestHeadlessIgnoresADifferentAgentFailureDuringCompletion ignores a failure
// that belongs to another Agent.
func TestHeadlessIgnoresADifferentAgentFailureDuringCompletion(t *testing.T) {
	cwd := processCwd()
	var b *bench
	b = newBench(t, &specScript{afterPrompt: func(live *session.Session, message llm.Message, agent coreagent.Agent) {
		if b.nextWake() == 1 {
			// Another Agent fails while this run completes; the runner filters it
			// out by subject identity.
			other, err := bOtherAgent(b, cwd)
			if err == nil {
				reportAgentError(other, errors.New("another Agent failed"))
			}
			if err := appendTurnForTest(live, 1, message, textPtr("waiting"), true); err != nil {
				reportAgentError(agent, err)
			}
		}
	}}, benchOptions{})
	if code, out, errText, _ := b.run(); code != 0 || out != "waiting\n" || errText != "" {
		t.Fatalf("code = %d, out = %q, stderr = %q", code, out, errText)
	}
}

// bOtherAgent creates a second scripted Agent under a different identity.
func bOtherAgent(b *bench, cwd string) (coreagent.Agent, error) {
	handle, err := b.agents.Create(b.root, coreagent.CreateAgentOptions{
		SessionID: "other", Meta: &coreagent.CreateAgentMeta{Cwd: cwd},
	})
	if err != nil {
		return nil, err
	}
	return handle.Agent, nil
}
