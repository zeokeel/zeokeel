// Internal unit tests for the SDK adapter's pure helpers.

package subagentdshsdk

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// turnEndReasonOf builds one terminal reason.
func turnEndReasonOf(kind string) session.TurnEndReason {
	return session.TurnEndReason{Kind: kind}
}

// abortedByDispose is a `disposed` abort.
func abortedByDispose() *session.TurnEndReason {
	return &session.TurnEndReason{Kind: "aborted", Reason: &session.TurnEndCancelCause{Kind: "disposed"}}
}

// abortedByUser is a user abort.
func abortedByUser() *session.TurnEndReason {
	return &session.TurnEndReason{Kind: "aborted", Reason: &session.TurnEndCancelCause{Kind: "user"}}
}

// TestResolveSdkRoutePrefersRequestedFields proves the route merge.
func TestResolveSdkRoutePrefersRequestedFields(t *testing.T) {
	cap := 128
	config := Config{Provider: "deepseek-official", Model: "deepseek-v4-flash"}
	if route := resolveSdkRoute(config, nil); route.Provider != "deepseek-official" || route.Model != "deepseek-v4-flash" || route.MaxTokens != nil {
		t.Fatalf("default route = %+v", route)
	}
	route := resolveSdkRoute(config, &agent.AgentOptions{
		Provider: "other", Model: "m2", ReasoningEffort: llm.ReasoningEffortID("high"), MaxTokens: &cap,
	})
	if route.Provider != "other" || route.Model != "m2" || route.ReasoningEffort != "high" || route.MaxTokens == nil || *route.MaxTokens != 128 {
		t.Fatalf("merged route = %+v", route)
	}
	// An instance-level default cap survives a request that does not override it.
	config.MaxTokens = &cap
	if route := resolveSdkRoute(config, &agent.AgentOptions{Model: "m3"}); route.MaxTokens == nil || *route.MaxTokens != 128 {
		t.Fatalf("instance cap = %+v", route)
	}
}

// TestResolveConfiguredFileRejectsNonFiles proves the load-time file check.
func TestResolveConfiguredFileRejectsNonFiles(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "patch.yml")
	if err := os.WriteFile(file, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	resolved, err := resolveConfiguredFile("dshBin", file)
	if err != nil || resolved != file {
		t.Fatalf("resolved = %q, %v", resolved, err)
	}
	if _, err := resolveConfiguredFile("dshBin", dir); err == nil {
		t.Fatal("a directory must be rejected")
	} else if _, ok := err.(*TypeError); !ok {
		t.Fatalf("error type = %T", err)
	}
	if _, err := resolveConfiguredFile("patches[0]", filepath.Join(dir, "missing.yml")); err == nil {
		t.Fatal("a missing file must be rejected")
	}
}

// TestEnvironmentListMergesScrubAndExplicitEntries proves the child
// environment carries the shared scrub plus this adapter's explicit facts.
func TestEnvironmentListMergesScrubAndExplicitEntries(t *testing.T) {
	t.Setenv("DSH_SUBAGENT_SDK_TEST_SECRET_KEY", "leak")
	environment := environmentList(map[string]string{"DEEPSEEK_API_KEY": "child-key"})
	joined := ""
	for _, entry := range environment {
		if entry == "DSH_SUBAGENT_SDK_TEST_SECRET_KEY=leak" {
			t.Fatalf("a credential-shaped ambient entry leaked: %s", entry)
		}
		joined += entry + ";"
	}
	if !containsEntry(environment, "DEEPSEEK_API_KEY=child-key") {
		t.Fatalf("the explicit child key is missing: %s", joined)
	}
}

// containsEntry reports whether one exact environment entry is present.
func containsEntry(environment []string, want string) bool {
	for _, entry := range environment {
		if entry == want {
			return true
		}
	}
	return false
}

// TestSdkChildOutcomeMapping proves the terminal-reason vocabulary.
func TestSdkChildOutcomeMapping(t *testing.T) {
	if stop, diagnostic := SdkChildOutcome(nil); stop != "error" || diagnostic == "" {
		t.Fatalf("missing terminal = %q, %q", stop, diagnostic)
	}
	cases := []struct {
		reason     string
		stop       string
		diagnostic bool
	}{
		{"completed", "completed", false},
		{"max-tokens", "max-tokens", false},
		{"blocked", "refusal", false},
		{"error", "error", true},
		{"interrupted", "error", false},
		{"future", "error", true},
	}
	for _, testCase := range cases {
		reason := turnEndReasonOf(testCase.reason)
		stop, diagnostic := SdkChildOutcome(&reason)
		if string(stop) != testCase.stop {
			t.Fatalf("%s: stop = %q", testCase.reason, stop)
		}
		if testCase.diagnostic != (diagnostic != "") {
			t.Fatalf("%s: diagnostic = %q", testCase.reason, diagnostic)
		}
	}
	if stop, diagnostic := SdkChildOutcome(abortedByDispose()); stop != "aborted" || diagnostic == "" {
		t.Fatalf("disposed = %q, %q", stop, diagnostic)
	}
	if stop, diagnostic := SdkChildOutcome(abortedByUser()); stop != "aborted" || diagnostic != "" {
		t.Fatalf("user abort = %q, %q", stop, diagnostic)
	}
}
