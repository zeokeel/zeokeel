// Port of the credential-file halves of DSH
// packages/experimental/liveshare/tests/owner-login-wire.spec.ts and
// tests/share-restore-credential.host.spec.ts.

package liveshare

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func signedCredential(t *testing.T, payload map[string]any) string {
	t.Helper()
	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return Base64URL(encoded) + ".signature"
}

func TestOwnerCredentialFileRoundTripsWithOwnerOnlyPermissions(t *testing.T) {
	file := filepath.Join(t.TempDir(), "nested", "owner-credential.json")
	display := "Owner"
	subject := "example:tenant-a:owner"
	stored := StoredOwnerCredential{Relay: "https://relay.example", Credential: "token.signature",
		ExpiresAt: stringPointer("2026-10-03T00:00:00.000Z"), DisplayName: &display, SubjectID: &subject}
	if err := SaveOwnerCredential(file, stored); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{
  "relay": "https://relay.example",
  "credential": "token.signature",
  "expiresAt": "2026-10-03T00:00:00.000Z",
  "displayName": "Owner",
  "subjectId": "example:tenant-a:owner"
}`
	if string(content) != want {
		t.Fatalf("credential file = %s", content)
	}
	if info, err := os.Stat(file); err == nil && info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", info.Mode().Perm())
	}
	loaded := LoadOwnerCredential(file)
	if loaded == nil || loaded.Relay != stored.Relay || loaded.Credential != stored.Credential ||
		loaded.ExpiresAt == nil || *loaded.ExpiresAt != *stored.ExpiresAt || loaded.DisplayName == nil || *loaded.DisplayName != display {
		t.Fatalf("loaded = %+v", loaded)
	}
	if err := ClearOwnerCredential(file); err != nil {
		t.Fatal(err)
	}
	if LoadOwnerCredential(file) != nil {
		t.Fatal("cleared credential still loads")
	}
	// An absent file is the ordinary first-run state; a corrupt one reads as no
	// credential.
	if LoadOwnerCredential(filepath.Join(t.TempDir(), "absent.json")) != nil {
		t.Fatal("absent file loaded")
	}
	broken := filepath.Join(t.TempDir(), "broken.json")
	if err := os.WriteFile(broken, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if LoadOwnerCredential(broken) != nil {
		t.Fatal("corrupt file loaded")
	}
}

func TestDecodeOwnerCredentialReadsTheSignedPayload(t *testing.T) {
	credential := signedCredential(t, map[string]any{
		"expiresAt":   float64(1790000000000),
		"displayName": "Owner",
		"subjectId":   "example:tenant-a:owner",
	})
	decoded := DecodeOwnerCredential(credential)
	if decoded == nil {
		t.Fatal("credential not decoded")
	}
	if decoded.ExpiresAt == nil || *decoded.ExpiresAt != isoFromMillis(1790000000000) {
		t.Fatalf("expiresAt = %v", decoded.ExpiresAt)
	}
	if decoded.DisplayName == nil || *decoded.DisplayName != "Owner" || decoded.SubjectID == nil ||
		*decoded.SubjectID != "example:tenant-a:owner" || decoded.AvatarURL != nil {
		t.Fatalf("decoded = %+v", decoded)
	}
	// A token that is not a signed payload carries nothing.
	for _, invalid := range []string{"", "no-dot", ".signature", "!!!.signature"} {
		if decoded := DecodeOwnerCredential(invalid); decoded != nil {
			t.Fatalf("%q decoded to %+v", invalid, decoded)
		}
	}
}

func TestOwnerCredentialState(t *testing.T) {
	now := time.Date(2026, 10, 2, 0, 0, 0, 0, time.UTC)
	future := StoredOwnerCredential{Relay: "https://relay.example", Credential: "token",
		ExpiresAt: stringPointer("2026-10-03T00:00:00.000Z")}
	past := future
	past.ExpiresAt = stringPointer("2026-10-01T00:00:00.000Z")
	noExpiry := future
	noExpiry.ExpiresAt = nil

	if state := OwnerCredentialState(nil, "https://relay.example", now); state != OwnerIdentityUnverified {
		t.Fatalf("nil state = %v", state)
	}
	if state := OwnerCredentialState(&future, "https://other.example", now); state != OwnerIdentityUnverified {
		t.Fatalf("other relay state = %v", state)
	}
	if state := OwnerCredentialState(&future, "https://relay.example", now); state != OwnerIdentityVerified {
		t.Fatalf("future state = %v", state)
	}
	if state := OwnerCredentialState(&past, "https://relay.example", now); state != OwnerIdentityExpired {
		t.Fatalf("past state = %v", state)
	}
	if state := OwnerCredentialState(&noExpiry, "https://relay.example", now); state != OwnerIdentityVerified {
		t.Fatalf("no-expiry state = %v", state)
	}
}

func TestReportedOwnerCredentialExpiry(t *testing.T) {
	if got := ReportedOwnerCredentialExpiry("2026-10-03T00:00:00Z"); got == nil || *got != "2026-10-03T00:00:00.000Z" {
		t.Fatalf("expiry = %v", got)
	}
	for _, invalid := range []any{nil, "", "banana", 7} {
		if got := ReportedOwnerCredentialExpiry(invalid); got != nil {
			t.Fatalf("%v reported %v", invalid, got)
		}
	}
}

func TestIdentitySubjectLabel(t *testing.T) {
	cases := map[string]string{
		"example:tenant-a:owner":     "owner",
		"  example:tenant-a:owner  ": "owner",
		"owner":                      "owner",
		"example:tenant-a:":          "example:tenant-a:",
		"":                           "",
	}
	for input, want := range cases {
		if got := IdentitySubjectLabel(input); got != want {
			t.Fatalf("IdentitySubjectLabel(%q) = %q, want %q", input, got, want)
		}
	}
}
