// Port of DSH packages/subagent/subagent/tests/run-settlement.spec.ts.
//
// The shared settlement helper: an out-of-process run result never rejects
// after publication, provider-authored diagnostics obey the same byte limit
// with a visible truncation marker, and local cancellation wins over an
// attempt that already resolved.

package subagent

import (
	"context"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// TestSettleRunResultBoundsMultibyteDiagnostics proves an exactly-sized
// diagnostic is untouched while an oversized one is cut on a rune boundary
// with a visible marker.
func TestSettleRunResultBoundsMultibyteDiagnostics(t *testing.T) {
	exact := strings.Repeat("x", MAX_SUBAGENT_DIAGNOSTIC_BYTES)
	oversized := strings.Repeat("权限", MAX_SUBAGENT_DIAGNOSTIC_BYTES)

	exactResult := SettleRunResult(RunResultSettlement{
		Attempt:           func() (Result, error) { return Result{}, errors.New("provider failed") },
		CollectOutput:     func() []llm.ContentBlock { return nil },
		CollectDiagnostic: func() string { return exact },
		Cancelled:         func() bool { return false },
		Signal:            context.Background(),
		OnAbort:           func() {},
	})
	if exactResult.Diagnostic != exact {
		t.Fatalf("an exactly sized diagnostic must be unchanged (%d bytes)", len(exactResult.Diagnostic))
	}

	result := SettleRunResult(RunResultSettlement{
		Attempt:           func() (Result, error) { return Result{}, errors.New("provider failed") },
		CollectOutput:     func() []llm.ContentBlock { return nil },
		CollectDiagnostic: func() string { return oversized },
		Cancelled:         func() bool { return false },
		Signal:            context.Background(),
		OnAbort:           func() {},
	})
	limited := result.Diagnostic
	if len(limited) > MAX_SUBAGENT_DIAGNOSTIC_BYTES {
		t.Fatalf("limited length = %d", len(limited))
	}
	if !strings.HasSuffix(limited, "[diagnostic truncated]") {
		t.Fatalf("truncation must be visible: %q", limited)
	}
	if strings.ContainsRune(limited, utf8.RuneError) {
		t.Fatal("truncation must not split a rune")
	}
	if result.StopReason != StopError {
		t.Fatalf("stop = %q", result.StopReason)
	}
}

// TestSettleRunResultAppliesTheLimitToProviderResults proves provider-returned
// results get the same diagnostic rules, a plain failure keeps its exact
// shape, and a locally cancelled attempt settles aborted with the partial
// output.
func TestSettleRunResultAppliesTheLimitToProviderResults(t *testing.T) {
	oversized := strings.Repeat("权限", MAX_SUBAGENT_DIAGNOSTIC_BYTES)

	failed := SettleRunResult(RunResultSettlement{
		Attempt: func() (Result, error) {
			return Result{Diagnostic: oversized, StopReason: StopError}, nil
		},
		CollectOutput: func() []llm.ContentBlock { return nil },
		Cancelled:     func() bool { return false },
		Signal:        context.Background(),
		OnAbort:       func() {},
	})
	if len(failed.Diagnostic) > MAX_SUBAGENT_DIAGNOSTIC_BYTES {
		t.Fatalf("provider diagnostic length = %d", len(failed.Diagnostic))
	}
	if !strings.HasSuffix(failed.Diagnostic, DiagnosticTruncationSuffix) {
		t.Fatalf("provider diagnostic = %q", failed.Diagnostic)
	}

	plain := SettleRunResult(RunResultSettlement{
		Attempt:       func() (Result, error) { return Result{StopReason: StopError}, nil },
		CollectOutput: func() []llm.ContentBlock { return nil },
		Cancelled:     func() bool { return false },
		Signal:        context.Background(),
		OnAbort:       func() {},
	})
	if plain.StopReason != StopError || plain.Diagnostic != "" || len(plain.Output) != 0 {
		t.Fatalf("plain failure = %+v", plain)
	}

	cancelled := SettleRunResult(RunResultSettlement{
		Attempt:       func() (Result, error) { return Result{StopReason: StopCompleted}, nil },
		CollectOutput: func() []llm.ContentBlock { return []llm.ContentBlock{llm.TextBlock("partial")} },
		Cancelled:     func() bool { return true },
		Signal:        context.Background(),
		OnAbort:       func() {},
	})
	if cancelled.StopReason != StopAborted || len(cancelled.Output) != 1 || cancelled.Output[0].Text != "partial" {
		t.Fatalf("cancelled = %+v", cancelled)
	}
}
