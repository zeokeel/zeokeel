// Port of DSH packages/experimental/liveshare/src/host/base64-url.ts.
//
// Unpadded base64url encoding for identifiers and credentials: the RFC 4648
// base64url form the Relay records use.

package liveshare

import "encoding/base64"

// Base64URL encodes bytes as unpadded base64url text.
func Base64URL(value []byte) string {
	return base64.RawURLEncoding.EncodeToString(value)
}

// FromBase64URL decodes unpadded base64url text.
func FromBase64URL(text string) []byte {
	decoded, err := base64.RawURLEncoding.DecodeString(text)
	if err != nil {
		// DSH's Buffer would also refuse; the callers treat a bad token as an
		// unreadable one.
		return nil
	}
	return decoded
}
