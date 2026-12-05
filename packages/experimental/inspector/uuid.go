// Random identities for Inspector generations and object registries.
//
// DSH mints `crypto.randomUUID()` and base64url tokens with node:crypto. Go's
// crypto/rand produces the same shapes.

package inspector

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
)

// RandomUUID is `crypto.randomUUID()`: a lower-case RFC 4122 version 4 UUID.
func RandomUUID() string {
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		panic("inspector: crypto/rand is unavailable: " + err.Error())
	}
	bytes[6] = (bytes[6] & 0x0f) | 0x40
	bytes[8] = (bytes[8] & 0x3f) | 0x80
	var encoded [36]byte
	hex.Encode(encoded[0:8], bytes[0:4])
	encoded[8] = '-'
	hex.Encode(encoded[9:13], bytes[4:6])
	encoded[13] = '-'
	hex.Encode(encoded[14:18], bytes[6:8])
	encoded[18] = '-'
	hex.Encode(encoded[19:23], bytes[8:10])
	encoded[23] = '-'
	hex.Encode(encoded[24:36], bytes[10:16])
	return string(encoded[:])
}

// RandomBase64URL is `randomBytes(size).toString('base64url')`.
func RandomBase64URL(size int) string {
	bytes := make([]byte, size)
	if _, err := rand.Read(bytes); err != nil {
		panic("inspector: crypto/rand is unavailable: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(bytes)
}
