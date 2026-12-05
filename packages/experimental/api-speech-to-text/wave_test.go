// Port of DSH packages/experimental/api-speech-to-text/tests/wave.spec.ts:
// wire audio validation rejects malformed headers and inconsistent duration.

package apispeechtotext

import (
	"encoding/binary"
	"strings"
	"testing"

	speechtotext "github.com/zeokeel/zeokeel/packages/experimental/speech-to-text"
)

func wave() []byte { return recordingBytes() }

func expectWaveError(t *testing.T, audio []byte, max float64, contains string) {
	t.Helper()
	if _, err := speechtotext.ValidateWave(audio, max); err == nil || !strings.Contains(err.Error(), contains) {
		t.Fatalf("got %v, want %q", err, contains)
	}
}

func TestAcceptsCompletePCMAudioAndRejectsDurationBeyondTheCallerLimit(t *testing.T) {
	seconds, err := speechtotext.ValidateWave(wave(), 1)
	if err != nil || seconds != 1 {
		t.Fatalf("got %v, %v", seconds, err)
	}
	expectWaveError(t, wave(), 0.9, "exceeds")
}

func TestRejectsEachInconsistentRIFFFieldAndTruncatedRecordings(t *testing.T) {
	expectWaveError(t, []byte{}, 2, "canonical")
	for _, offset := range []int{0, 8, 12, 16, 20, 22, 24, 28, 32, 34, 36, 4, 40} {
		bytes := wave()
		bytes[offset] ^= 1
		expectWaveError(t, bytes, 2, "canonical")
	}
	odd := append(wave(), 0)
	binary.LittleEndian.PutUint32(odd[4:], uint32(len(odd)-8))
	binary.LittleEndian.PutUint32(odd[40:], uint32(len(odd)-44))
	expectWaveError(t, odd, 2, "canonical")
}
