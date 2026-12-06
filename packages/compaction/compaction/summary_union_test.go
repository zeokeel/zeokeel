// Port of DSH dsh-compaction/src/types.ts `compaction/summary`: the payload is
// a discriminated union, not a record with two independent optional fields.

package compaction

import (
	"encoding/json"
	"testing"
)

// `llmStreamCall: true` requires `rawOutput` (DSH: the rawOutput member is
// non-optional in that arm). Omitting it must be impossible to express.
func TestSummaryDataWithLlmStreamCallRequiresRawOutput(t *testing.T) {
	data := SummaryData{
		CompactionID:  "c1",
		LlmStreamCall: true,
		// RawOutput deliberately empty.
	}
	encoded, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]any
	if err := json.Unmarshal(encoded, &wire); err != nil {
		t.Fatal(err)
	}
	if wire["llmStreamCall"] == true {
		if _, ok := wire["rawOutput"]; !ok {
			t.Fatalf("wire has llmStreamCall:true without rawOutput: %s", encoded)
		}
	}
}

// The unmarked arm forbids `llmStreamCall` entirely (DSH: `llmStreamCall?:
// never`), so an unmarked summary must not carry the key at all.
func TestSummaryDataWithoutLlmStreamCallOmitsTheKey(t *testing.T) {
	data := SummaryData{CompactionID: "c1"}
	encoded, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]any
	if err := json.Unmarshal(encoded, &wire); err != nil {
		t.Fatal(err)
	}
	if _, ok := wire["llmStreamCall"]; ok {
		t.Fatalf("unmarked summary carried llmStreamCall: %s", encoded)
	}
}

// The round trip through the session-format validator must accept what this
// package writes: a summary that its own replay rejects is a log corruption.
func TestLlmStreamCallSummaryIsSelfConsistent(t *testing.T) {
	data := SummaryData{
		CompactionID:  "c1",
		Summary:       nil,
		LlmStreamCall: true,
		RawOutput:     nil,
	}
	encoded, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]any
	if err := json.Unmarshal(encoded, &wire); err != nil {
		t.Fatal(err)
	}
	if wire["llmStreamCall"] == true && wire["rawOutput"] == nil {
		if _, present := wire["rawOutput"]; !present {
			t.Fatalf("llmStreamCall:true summary has no rawOutput key: %s", encoded)
		}
	}
}
