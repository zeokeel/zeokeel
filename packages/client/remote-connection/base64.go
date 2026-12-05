// Port of DSH packages/client/remote-connection/src/base64.ts (Host half).

package remoteconnection

import "encoding/base64"

// encodeBase64URL encodes bytes as unpadded base64url.
func encodeBase64URL(data []byte) string { return base64.RawURLEncoding.EncodeToString(data) }

// decodeBase64URL decodes only canonical, nonempty URL-safe base64 text;
// ok is false for an invalid alphabet, padding, or trailing bits.
func decodeBase64URL(value string) ([]byte, bool) {
	if value == "" {
		return nil, false
	}
	data, err := base64.RawURLEncoding.Strict().DecodeString(value)
	if err != nil || encodeBase64URL(data) != value {
		return nil, false
	}
	return data, true
}
