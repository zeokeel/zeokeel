// Remaining DSH packages/sdk/client/tests/sdk-client.spec.ts cases that
// PARITY.md listed as not yet translated: the timed-out request's transport
// bookkeeping, and the handshake that fails while its own cleanup also fails.
//
// DSH reads the transport's private `pending` map for the first case; the Go
// transport keeps that map private too, so this case asserts the same
// observable rule at the client boundary (the abandonment drops the entry and
// the client keeps serving) and leans on the transport's own in-package test
// (`packages/sdk/protocol/transport_test.go`: "the abandonment removed the
// pending entry") for the map itself. The second case uses the package's
// `Harness.closeClient` test seam exactly where DSH stubs
// `HarnessClient.prototype.close`.

package sdkclient

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/sdk/protocol"
)

// TestATimedOutRequestLeavesNoPendingTransportState ports "a timed-out request
// leaves no pending transport state": repeated bounded requests against a hung
// method each reject with the timeout and retain nothing per call.
func TestATimedOutRequestLeavesNoPendingTransportState(t *testing.T) {
	directory := t.TempDir()
	record := filepath.Join(directory, "requests.jsonl")
	client := newDSHClient(t, map[string]string{
		"FAKE_HANG_PROMPT":     "1",
		"FAKE_RECORD_REQUESTS": record,
	}, nil)
	if err := client.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, err := client.Initialize(protocol.InitializeParams{CWD: directory, Provider: "p", Model: "m"}); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	timeout := 50
	for round := 0; round < 3; round++ {
		_, err := client.Request(context.Background(), protocol.MethodSessionPrompt, map[string]any{
			"sessionId":     "s",
			"contentBlocks": []any{map[string]any{"type": "text", "text": "x"}},
		}, &timeout)
		var timeoutErr *RequestTimeoutError
		if !errors.As(err, &timeoutErr) {
			t.Fatalf("round %d: error = %v", round, err)
		}
	}
	// Every bounded request actually reached the runtime.
	prompts := 0
	for _, entry := range recordLines(t, record) {
		if entry["method"] == protocol.MethodSessionPrompt {
			prompts++
		}
	}
	if prompts != 3 {
		t.Fatalf("prompt requests = %d, want 3", prompts)
	}
	// Abandonment left nothing in the way: a responsive method answers at once.
	started := time.Now()
	if _, err := client.GetWorkingDirectory("s"); err != nil {
		t.Fatalf("the client must keep serving after abandoned requests: %v", err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("a live request waited %v behind abandoned state", elapsed)
	}
}

// TestPreservesBothInitializeAndCleanupFailures ports "preserves both initialize
// and SDK-owned cleanup failures": the joined error keeps both causes in order
// and the harness retains the failed client instead of spawning a replacement
// next to a process whose exit was not proved.
func TestPreservesBothInitializeAndCleanupFailures(t *testing.T) {
	harness := newDSHHarness(t, map[string]string{"FAKE_INIT_ERROR": "1"}, nil, HarnessOptions{})
	cleanupFailure := errors.New("scripted cleanup failure")
	harness.closeClient = func(*Client) error { return cleanupFailure }
	// The runtime answers initialize with its scripted typed failure.
	failedClient := harness.Client()
	failure := harness.Start()
	if failure == nil {
		t.Fatal("a failed handshake must report its failure")
	}
	if !errors.Is(failure, cleanupFailure) {
		t.Fatalf("the cleanup cause must be preserved: %v", failure)
	}
	var response *protocol.ResponseError
	if !errors.As(failure, &response) {
		t.Fatalf("the initialize cause must be preserved: %v", failure)
	}
	joined, ok := failure.(interface{ Unwrap() []error })
	if !ok {
		t.Fatalf("both causes must be joined: %v", failure)
	}
	causes := joined.Unwrap()
	if len(causes) != 2 || causes[1] != cleanupFailure {
		t.Fatalf("causes = %v", causes)
	}
	if harness.Client() != failedClient {
		t.Fatal("the failed client must be retained when cleanup also failed")
	}
}
