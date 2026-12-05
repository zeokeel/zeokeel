// Port of DSH packages/experimental/liveshare/src/host/owner-credential-file.ts.
//
// Owner credential kept beside the owner state file, bound to one Relay address.
// The file is shared with DSH, so its members follow the object literal's order
// and its indent is two spaces, exactly as JSON.stringify(value, null, 2).

package liveshare

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// StoredOwnerCredential is one stored credential and the Relay address it was
// issued for.
type StoredOwnerCredential struct {
	// Relay is the normalized base URL the credential is bound to.
	Relay       string  `json:"relay"`
	Credential  string  `json:"credential"`
	ExpiresAt   *string `json:"expiresAt,omitempty"`
	DisplayName *string `json:"displayName,omitempty"`
	SubjectID   *string `json:"subjectId,omitempty"`
	// AvatarURL is a provider-issued avatar for display; absent when the
	// credential carries none.
	AvatarURL *string `json:"avatarUrl,omitempty"`
}

// DecodedOwnerCredential is the identity facts a credential's payload carries.
type DecodedOwnerCredential struct {
	ExpiresAt   *string
	DisplayName *string
	SubjectID   *string
	AvatarURL   *string
}

// LoadOwnerCredential reads the stored credential; nil when the file is absent
// or unreadable (the ordinary first-run state, or a corrupt record the owner
// re-verifies).
func LoadOwnerCredential(file string) *StoredOwnerCredential {
	content, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	var record map[string]any
	if err := json.Unmarshal(content, &record); err != nil {
		return nil
	}
	relay, _ := record["relay"].(string)
	credential, _ := record["credential"].(string)
	if relay == "" || credential == "" {
		return nil
	}
	stored := &StoredOwnerCredential{Relay: relay, Credential: credential}
	stored.ExpiresAt = optionalString(record["expiresAt"])
	stored.DisplayName = optionalString(record["displayName"])
	stored.SubjectID = optionalString(record["subjectId"])
	if avatar, ok := record["avatarUrl"].(string); ok && avatar != "" {
		stored.AvatarURL = &avatar
	}
	return stored
}

// SaveOwnerCredential persists one credential with owner-only permissions.
func SaveOwnerCredential(file string, value StoredOwnerCredential) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	content, err := encodeJSONDocument(value)
	if err != nil {
		return err
	}
	temporary := file + ".tmp"
	if err := os.WriteFile(temporary, content, 0o600); err != nil {
		return err
	}
	return os.Rename(temporary, file)
}

// encodeJSONDocument is JSON.stringify(value, null, 2).
func encodeJSONDocument(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buffer.Bytes(), []byte("\n")), nil
}

// DecodeOwnerCredential reads the identity facts out of a credential without
// verifying its signature; the Relay is the only party that can verify it, so
// these facts report status and expiry to the local browser and never authorize
// anything by themselves.
func DecodeOwnerCredential(credential string) *DecodedOwnerCredential {
	dot := lastIndexByte(credential, '.')
	if dot <= 0 {
		return nil
	}
	payload := FromBase64URL(credential[:dot])
	if payload == nil {
		return nil
	}
	var record map[string]any
	if err := json.Unmarshal(payload, &record); err != nil {
		return nil
	}
	decoded := &DecodedOwnerCredential{}
	if millis, ok := record["expiresAt"].(float64); ok {
		expires := isoFromMillis(millis)
		decoded.ExpiresAt = &expires
	}
	if value, ok := record["displayName"].(string); ok && value != "" {
		decoded.DisplayName = &value
	}
	if value, ok := record["subjectId"].(string); ok && value != "" {
		decoded.SubjectID = &value
	}
	if value, ok := record["avatarUrl"].(string); ok && value != "" {
		decoded.AvatarURL = &value
	}
	return decoded
}

// ReportedOwnerCredentialExpiry reads the horizon one Relay reported for a
// credential it accepted; the signed expiry is only its floor.
func ReportedOwnerCredentialExpiry(reported any) *string {
	text, ok := reported.(string)
	if !ok || text == "" {
		return nil
	}
	parsed, err := parseDateValue(text)
	if err != nil {
		return nil
	}
	iso := parsed.UTC().Format("2006-01-02T15:04:05.000Z")
	return &iso
}

// OwnerCredentialState reports the credential state for one Relay address.
func OwnerCredentialState(stored *StoredOwnerCredential, relay string, now time.Time) OwnerIdentityState {
	if stored == nil || stored.Relay != relay {
		return OwnerIdentityUnverified
	}
	if stored.ExpiresAt == nil {
		return OwnerIdentityVerified
	}
	expiresAt, err := parseDateValue(*stored.ExpiresAt)
	if err == nil && expiresAt.After(now) {
		return OwnerIdentityVerified
	}
	return OwnerIdentityExpired
}

// ClearOwnerCredential deletes the stored credential.
func ClearOwnerCredential(file string) error {
	err := os.Remove(file)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// isoFromMillis is `new Date(milliseconds).toISOString()`.
func isoFromMillis(millis float64) string {
	seconds := int64(millis) / 1000
	nanos := (int64(millis) % 1000) * int64(time.Millisecond)
	return time.Unix(seconds, nanos).UTC().Format("2006-01-02T15:04:05.000Z")
}

// parseDateValue reads one ISO-8601 time (the Date.parse grammar this protocol
// writes).
func parseDateValue(text string) (time.Time, error) {
	layouts := []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05.999999999", "2006-01-02T15:04:05", "2006-01-02"}
	var err error
	for _, layout := range layouts {
		var parsed time.Time
		parsed, err = time.Parse(layout, text)
		if err == nil {
			return parsed, nil
		}
	}
	return time.Time{}, err
}

// optionalString reads one member as an optional string.
func optionalString(value any) *string {
	text, ok := value.(string)
	if !ok {
		return nil
	}
	return &text
}

func lastIndexByte(value string, b byte) int {
	for i := len(value) - 1; i >= 0; i-- {
		if value[i] == b {
			return i
		}
	}
	return -1
}
