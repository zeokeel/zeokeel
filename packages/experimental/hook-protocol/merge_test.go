// Port of DSH packages/experimental/hook-protocol/tests/merge.spec.ts.

package hookprotocol_test

import (
	"reflect"
	"testing"

	hookprotocol "github.com/zeokeel/zeokeel/packages/experimental/hook-protocol"
)

// outputOf builds a HookOutput with the required stream fields defaulted.
func outputOf(over ...func(*hookprotocol.HookOutput)) hookprotocol.HookOutput {
	exit := 0
	out := hookprotocol.HookOutput{ExitCode: &exit}
	for _, apply := range over {
		apply(&out)
	}
	return out
}

func decisionIs(value hookprotocol.Decision) func(*hookprotocol.HookOutput) {
	return func(out *hookprotocol.HookOutput) { out.Decision = value }
}

func reasonIs(value string) func(*hookprotocol.HookOutput) {
	return func(out *hookprotocol.HookOutput) { out.Reason = value }
}

func continueIs(value bool) func(*hookprotocol.HookOutput) {
	return func(out *hookprotocol.HookOutput) { out.Continue = &value }
}

func stopReasonIs(value string) func(*hookprotocol.HookOutput) {
	return func(out *hookprotocol.HookOutput) { out.StopReason = &value }
}

func contextIs(value string) func(*hookprotocol.HookOutput) {
	return func(out *hookprotocol.HookOutput) { out.AdditionalContext = value }
}

func systemIs(value string) func(*hookprotocol.HookOutput) {
	return func(out *hookprotocol.HookOutput) { out.SystemMessage = value }
}

func TestMergeHookOutputsPermissionPrecedence(t *testing.T) {
	t.Run("empty list yields a neutral outcome", func(t *testing.T) {
		merged := hookprotocol.MergeHookOutputs(nil)
		if merged.Decision != hookprotocol.MergedDecisionNone {
			t.Fatalf("decision = %q", merged.Decision)
		}
		if merged.Stop {
			t.Fatal("stop = true")
		}
		if !reflect.DeepEqual(merged.AdditionalContext, []string{}) {
			t.Fatalf("additionalContext = %v", merged.AdditionalContext)
		}
		if !reflect.DeepEqual(merged.SystemMessages, []string{}) {
			t.Fatalf("systemMessages = %v", merged.SystemMessages)
		}
	})

	t.Run("a single allow yields allow", func(t *testing.T) {
		if got := hookprotocol.MergeHookOutputs([]hookprotocol.HookOutput{outputOf(decisionIs(hookprotocol.DecisionAllow))}); got.Decision != hookprotocol.MergedDecisionAllow {
			t.Fatalf("decision = %q", got.Decision)
		}
		if got := hookprotocol.MergeHookOutputs([]hookprotocol.HookOutput{outputOf(decisionIs(hookprotocol.DecisionApprove))}); got.Decision != hookprotocol.MergedDecisionAllow {
			t.Fatalf("decision = %q", got.Decision)
		}
	})

	t.Run("deny beats ask beats allow regardless of order", func(t *testing.T) {
		allow := decisionIs(hookprotocol.DecisionAllow)
		ask := decisionIs(hookprotocol.DecisionAsk)
		deny := decisionIs(hookprotocol.DecisionDeny)
		block := decisionIs(hookprotocol.DecisionBlock)
		if got := hookprotocol.MergeHookOutputs([]hookprotocol.HookOutput{outputOf(allow), outputOf(ask)}); got.Decision != hookprotocol.MergedDecisionAsk {
			t.Fatalf("decision = %q", got.Decision)
		}
		if got := hookprotocol.MergeHookOutputs([]hookprotocol.HookOutput{outputOf(ask), outputOf(deny)}); got.Decision != hookprotocol.MergedDecisionDeny {
			t.Fatalf("decision = %q", got.Decision)
		}
		if got := hookprotocol.MergeHookOutputs([]hookprotocol.HookOutput{outputOf(deny), outputOf(allow)}); got.Decision != hookprotocol.MergedDecisionDeny {
			t.Fatalf("decision = %q", got.Decision)
		}
		// block folds to deny
		if got := hookprotocol.MergeHookOutputs([]hookprotocol.HookOutput{outputOf(allow), outputOf(block)}); got.Decision != hookprotocol.MergedDecisionDeny {
			t.Fatalf("decision = %q", got.Decision)
		}
	})

	t.Run("no decision anywhere yields none", func(t *testing.T) {
		if got := hookprotocol.MergeHookOutputs([]hookprotocol.HookOutput{outputOf(), outputOf()}); got.Decision != hookprotocol.MergedDecisionNone {
			t.Fatalf("decision = %q", got.Decision)
		}
	})
}

func TestMergeHookOutputsAccumulation(t *testing.T) {
	t.Run("joins block/deny reasons with a blank line (only from blocking hooks)", func(t *testing.T) {
		merged := hookprotocol.MergeHookOutputs([]hookprotocol.HookOutput{
			outputOf(decisionIs(hookprotocol.DecisionDeny), reasonIs("first objection")),
			outputOf(decisionIs(hookprotocol.DecisionAllow), reasonIs("this allow reason is NOT collected")),
			outputOf(decisionIs(hookprotocol.DecisionBlock), reasonIs("second objection")),
		})
		if merged.Reason == nil || *merged.Reason != "first objection\n\nsecond objection" {
			t.Fatalf("reason = %v", merged.Reason)
		}
	})

	t.Run("no reason when nothing blocked", func(t *testing.T) {
		if got := hookprotocol.MergeHookOutputs([]hookprotocol.HookOutput{outputOf(decisionIs(hookprotocol.DecisionAllow))}); got.Reason != nil {
			t.Fatalf("reason = %q", *got.Reason)
		}
	})

	t.Run("surfaces the reason of the WINNING decision: an ask-winning outcome shows the ask reason", func(t *testing.T) {
		merged := hookprotocol.MergeHookOutputs([]hookprotocol.HookOutput{
			outputOf(decisionIs(hookprotocol.DecisionAllow), reasonIs("allow reason — not surfaced")),
			outputOf(decisionIs(hookprotocol.DecisionAsk), reasonIs("needs approval")),
		})
		if merged.Decision != hookprotocol.MergedDecisionAsk {
			t.Fatalf("decision = %q", merged.Decision)
		}
		if merged.Reason == nil || *merged.Reason != "needs approval" {
			t.Fatalf("reason = %v", merged.Reason)
		}
	})

	t.Run("when deny wins over ask, the ask reasons are dropped (only the winning rank's reasons)", func(t *testing.T) {
		merged := hookprotocol.MergeHookOutputs([]hookprotocol.HookOutput{
			outputOf(decisionIs(hookprotocol.DecisionAsk), reasonIs("ask reason — not surfaced once deny wins")),
			outputOf(decisionIs(hookprotocol.DecisionDeny), reasonIs("the real objection")),
		})
		if merged.Decision != hookprotocol.MergedDecisionDeny {
			t.Fatalf("decision = %q", merged.Decision)
		}
		if merged.Reason == nil || *merged.Reason != "the real objection" {
			t.Fatalf("reason = %v", merged.Reason)
		}
	})

	t.Run("stop is sticky on the first continue:false, capturing its stopReason", func(t *testing.T) {
		merged := hookprotocol.MergeHookOutputs([]hookprotocol.HookOutput{
			outputOf(continueIs(true)),
			outputOf(continueIs(false), stopReasonIs("halt now")),
			outputOf(continueIs(false), stopReasonIs("second halt — ignored")),
		})
		if !merged.Stop {
			t.Fatal("stop = false")
		}
		if merged.StopReason == nil || *merged.StopReason != "halt now" {
			t.Fatalf("stopReason = %v", merged.StopReason)
		}
	})

	t.Run("no stop when every hook continues", func(t *testing.T) {
		merged := hookprotocol.MergeHookOutputs([]hookprotocol.HookOutput{outputOf(continueIs(true)), outputOf()})
		if merged.Stop {
			t.Fatal("stop = true")
		}
		if merged.StopReason != nil {
			t.Fatalf("stopReason = %q", *merged.StopReason)
		}
	})

	t.Run("a continue:false with no stopReason stops with an absent reason", func(t *testing.T) {
		merged := hookprotocol.MergeHookOutputs([]hookprotocol.HookOutput{outputOf(continueIs(false))})
		if !merged.Stop {
			t.Fatal("stop = false")
		}
		if merged.StopReason != nil {
			t.Fatalf("stopReason = %q", *merged.StopReason)
		}
	})

	t.Run("collects additionalContext and systemMessages in hook order, skipping empties", func(t *testing.T) {
		merged := hookprotocol.MergeHookOutputs([]hookprotocol.HookOutput{
			outputOf(contextIs("ctx-A"), systemIs("warn-A")),
			outputOf(contextIs(""), systemIs("")), // empties skipped
			outputOf(contextIs("ctx-B")),
			outputOf(systemIs("warn-B")),
		})
		if !reflect.DeepEqual(merged.AdditionalContext, []string{"ctx-A", "ctx-B"}) {
			t.Fatalf("additionalContext = %v", merged.AdditionalContext)
		}
		if !reflect.DeepEqual(merged.SystemMessages, []string{"warn-A", "warn-B"}) {
			t.Fatalf("systemMessages = %v", merged.SystemMessages)
		}
	})
}
