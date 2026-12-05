// Port of DSH packages/util/crypto/tests/uuid.spec.ts.

package crypto

import (
	"regexp"
	"strings"
	"testing"
)

var v4Shape = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestEmitsRFC9562V4Ids(t *testing.T) {
	for range 64 {
		if id := RandomUUID(); !v4Shape.MatchString(id) {
			t.Fatalf("bad id %q", id)
		}
	}
}

func TestEmitsDistinctIdsAcrossCalls(t *testing.T) {
	seen := map[string]bool{}
	for range 64 {
		seen[RandomUUID()] = true
	}
	if len(seen) != 64 {
		t.Fatalf("got %d distinct", len(seen))
	}
}

func TestEncodesEmptyBinaryAndMultiChunkByteArrays(t *testing.T) {
	if BytesToBase64(nil) != "" || BytesToBase64([]byte{0, 127, 128, 255}) != "AH+A/w==" {
		t.Fatal("encoding mismatch")
	}
	big := []byte(strings.Repeat("A", 0x8001))
	if BytesToBase64(big) != strings.Repeat("QUFB", 10923) {
		t.Fatal("multi-chunk mismatch")
	}
}
