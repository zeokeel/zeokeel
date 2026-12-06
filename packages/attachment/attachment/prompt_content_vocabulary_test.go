package attachment

import (
	"strings"
	"testing"
)

// DSH never produces an `INVALID_PROMPT_CONTENT` code: the prompt vocabulary
// is enforced by the gateway parameter's strict codec, which reports
// `gateway/arguments-invalid` / `gateway/bad-request`. Adding a code outside
// the DSH vocabulary makes `CodeOf` recognise a value no DSH host can emit, so
// a client keyed on codes would branch on something that never happens.
func TestPromptContentRefusalCarriesNoInventedCode(t *testing.T) {
	err := NewPromptContentError(`unknown prompt content type "bogus"`)
	if code := CodeOf(err); code != "" {
		t.Fatalf("CodeOf = %q; the refusal must not claim a code outside DSH's vocabulary", code)
	}
	if !strings.Contains(err.Error(), "unknown prompt content type") {
		t.Fatalf("message = %q", err.Error())
	}
}

// The refusal is still a caller error the admission seam reports, and its
// message stays actionable.
func TestPromptContentRefusalIsStillReturned(t *testing.T) {
	store := newFake()
	_, err := AdmitPromptContent(store, []AttachmentAdmissionPart{{Type: "bogus"}})
	if err == nil {
		t.Fatal("an unknown part type was admitted")
	}
	if IsImageAdmissionError(err) {
		t.Fatalf("a vocabulary error was classed as an image admission failure: %v", err)
	}
}
