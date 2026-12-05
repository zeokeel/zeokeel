// Port of DSH packages/util/crypto/src/index.ts.
//
// UUID minting that works in every context DSH ships to; in Go there is no
// secure-context restriction, but keeping one implementation preserves the
// exact v4 bit layout callers depend on.

package crypto

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
)

// Uuid is an RFC 9562 UUID string, the shape `crypto.randomUUID` declares.
type Uuid = string

// BytesToBase64 encodes bytes as canonical (padded, standard-alphabet) base64.
func BytesToBase64(data []byte) string {
	return base64.StdEncoding.EncodeToString(data)
}

// RandomUUID returns a random v4 UUID in lowercase hex.
func RandomUUID() Uuid {
	var bytes [16]byte
	_, _ = rand.Read(bytes[:])
	// RFC 9562 §5.4: version 4 in the high nibble of byte 6, variant 10 in byte 8.
	bytes[6] = (bytes[6] & 0x0f) | 0x40
	bytes[8] = (bytes[8] & 0x3f) | 0x80
	h := hex.EncodeToString(bytes[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}
