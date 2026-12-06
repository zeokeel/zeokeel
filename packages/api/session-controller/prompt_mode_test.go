// Port of the descriptor's strict codec check (DSH
// dsh-api-session-controller/lib/typert.host.js declares
// `"mode":{"type":"string","enum":["queue","steer"]}` inside a parameter whose
// `strictCodec` runs `codec.create().parse(value)`).

package sessioncontroller

import "testing"

// The delivered mode decides steering versus following. DSH's strict boundary
// codec rejects a value outside the enum, so a client typo fails loudly; a
// missing check would silently turn every typo into a followup.
func TestPromptModeOutsideTheEnumIsRejected(t *testing.T) {
	for _, mode := range []string{"bogusmode", "QUEUE", "queued", "steer ", ""} {
		request := SessionPromptRequest{
			RequestID: "req-1",
			SessionID: "session-1",
			Mode:      mode,
			Content:   []PromptContentPart{{Type: PromptPartText, Text: "hi"}},
		}
		if err := ValidatePromptRequest(request); err == nil {
			t.Fatalf("mode %q was accepted; the descriptor's enum is queue|steer", mode)
		}
	}
}

func TestPromptModeInsideTheEnumIsAccepted(t *testing.T) {
	for _, mode := range []string{PromptModeQueue, PromptModeSteer} {
		request := SessionPromptRequest{
			RequestID: "req-1",
			SessionID: "session-1",
			Mode:      mode,
			Content:   []PromptContentPart{{Type: PromptPartText, Text: "hi"}},
		}
		if err := ValidatePromptRequest(request); err != nil {
			t.Fatalf("mode %q was rejected: %v", mode, err)
		}
	}
}

// A missing mode is a required-field failure: the descriptor lists `mode` in
// `required`, so DSH reports gateway/arguments-invalid rather than defaulting.
func TestPromptWithoutAModeIsRejected(t *testing.T) {
	request := SessionPromptRequest{
		RequestID: "req-1",
		SessionID: "session-1",
		Content:   []PromptContentPart{{Type: PromptPartText, Text: "hi"}},
	}
	if err := ValidatePromptRequest(request); err == nil {
		t.Fatal("a prompt without a mode was accepted; the descriptor requires it")
	}
}
