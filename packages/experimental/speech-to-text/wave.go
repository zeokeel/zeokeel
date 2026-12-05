// Port of DSH packages/experimental/speech-to-text/src/wave.ts (subpath export
// `@deepseek-ai/dsh-experimental-speech-to-text/wave`).
//
// Validate browser PCM WAV headers before retaining or forwarding audio.

package speechtotext

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"
)

var errNotCanonical = errors.New("Audio must be a canonical 16 kHz mono PCM16 WAV recording")

// ValidateWave reads a canonical 16 kHz mono PCM16 WAV recording, rejecting
// inconsistent lengths, and returns its duration in seconds.
func ValidateWave(audio []byte, maxDurationSeconds float64) (float64, error) {
	n := len(audio)
	if n < 46 {
		return 0, errNotCanonical
	}
	u32 := func(at int) int64 { return int64(binary.LittleEndian.Uint32(audio[at:])) }
	u16 := func(at int) uint16 { return binary.LittleEndian.Uint16(audio[at:]) }
	if string(audio[0:4]) != "RIFF" || string(audio[8:12]) != "WAVE" || string(audio[12:16]) != "fmt " ||
		u32(16) != 16 || u16(20) != 1 || u16(22) != 1 || u32(24) != 16000 || u32(28) != 32000 ||
		u16(32) != 2 || u16(34) != 16 || string(audio[36:40]) != "data" || u32(4) != int64(n-8) ||
		u32(40) != int64(n-44) || (n-44)%2 != 0 {
		return 0, errNotCanonical
	}
	seconds := float64(n-44) / 32000
	if seconds > maxDurationSeconds {
		return 0, fmt.Errorf("Audio exceeds %s seconds", JSNumber(maxDurationSeconds))
	}
	return seconds, nil
}

// JSNumber formats a number as JavaScript's String(number) does for the
// finite values configuration admits.
func JSNumber(value float64) string { return strconv.FormatFloat(value, 'f', -1, 64) }
