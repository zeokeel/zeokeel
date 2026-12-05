// Ports DSH packages/context/session-reference/tests/session-reference.spec.ts
// (`session reference URI and inline mentions`).

package sessionreference

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
)

func TestRoundTripsArbitrarySessionIDsAndReplacesMentionsWithReadableLabels(t *testing.T) {
	ids := []string{"plain", "with space", "üñïçødé", "dsh-session:", "a/b?c#d"}
	for _, id := range ids {
		encoded := EncodeSessionReferenceURI(session.SessionID(id))
		if !strings.HasPrefix(encoded, SESSION_REFERENCE_SCHEME) {
			t.Fatalf("%q: %q", id, encoded)
		}
		decoded, err := DecodeSessionReferenceURI(encoded)
		if err != nil || string(decoded) != id {
			t.Fatalf("%q: %q (%v)", id, decoded, err)
		}
	}
	mention := FormatSessionReferenceMention(SessionReferenceInput{
		SessionID: "s-1", Label: stringPointer("Review the auth change"),
	})
	if mention != "@[Review the auth change]("+EncodeSessionReferenceURI("s-1")+")" {
		t.Fatalf("%q", mention)
	}
	// A bracket in the label is escaped so the mention stays parseable.
	escaped := FormatSessionReferenceMention(SessionReferenceInput{SessionID: "s-1", Label: stringPointer("a]b")})
	parsed, err := ParseSessionReferenceText(escaped)
	if err != nil || len(parsed.References) != 1 || *parsed.References[0].Label != "a]b" {
		t.Fatalf("%q -> %+v (%v)", escaped, parsed, err)
	}
	if parsed.Text != "@a]b" {
		t.Fatalf("%q", parsed.Text)
	}

	uri := EncodeSessionReferenceURI("other")
	text := "Please look at @[the other one](" + uri + ") and also " + uri + " twice"
	parsedText, err := ParseSessionReferenceText(text)
	if err != nil {
		t.Fatal(err)
	}
	if parsedText.Text != "Please look at @the other one and also @other twice" {
		t.Fatalf("%q", parsedText.Text)
	}
	if len(parsedText.References) != 2 {
		t.Fatalf("%+v", parsedText.References)
	}
	if *parsedText.References[0].Label != "the other one" || *parsedText.References[1].Label != "other" {
		t.Fatalf("%+v", parsedText.References)
	}
}

func TestRejectsMalformedExplicitReferencesAndBareCandidates(t *testing.T) {
	cases := []string{
		"@[bad](dsh-session:%%%)",
		"see dsh-session:IiJ",
	}
	for _, text := range cases {
		if _, err := ParseSessionReferenceText(text); err == nil {
			t.Fatalf("%q was accepted", text)
		}
	}
	// A URI without the scheme, a non-string payload, and a non-canonical
	// base64url payload all fail at the URI boundary.
	if _, err := DecodeSessionReferenceURI("https://example.test"); err == nil {
		t.Fatal("a foreign scheme was decoded")
	}
	if _, err := DecodeSessionReferenceURI("dsh-session:IiJ"); err == nil {
		t.Fatal(`the JSON string "..." payload decoded`)
	}
	nonString := SESSION_REFERENCE_SCHEME + base64URL(`{"id":"x"}`)
	if _, err := DecodeSessionReferenceURI(nonString); err == nil {
		t.Fatal("an object payload decoded as a session id")
	}
	// A bare token that is not base64url-shaped is left as text.
	parsed, err := ParseSessionReferenceText("see dsh-session:!!! here")
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Text != "see dsh-session:!!! here" || len(parsed.References) != 0 {
		t.Fatalf("%+v", parsed)
	}
}

func TestSerializationKeepsTheValueAndEscapesOnlyTheOpeningAngle(t *testing.T) {
	value := map[string]any{"text": "a < b > c & d"}
	encoded, err := StringifyTagSafeJSON(value)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(encoded, "<") {
		t.Fatalf("%q", encoded)
	}
	if !strings.Contains(encoded, "\\u003c") || !strings.Contains(encoded, "> c & d") {
		t.Fatalf("%q", encoded)
	}
}

// base64URL encodes one value the way Buffer's base64url does.
func base64URL(value string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(value))
}

// stringPointer returns a pointer to value.
func stringPointer(value string) *string { return &value }
