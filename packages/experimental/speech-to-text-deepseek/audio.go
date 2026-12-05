// Port of DSH packages/experimental/speech-to-text-deepseek/src/audio.ts.
//
// Recording checks and the multipart body of a DeepSeek speech recognition
// request.

package speechtotextdeepseek

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"fmt"

	speechtotext "github.com/zeokeel/zeokeel/packages/experimental/speech-to-text"
)

// RecordingSeconds checks a recording against the service limits before it
// is uploaded and returns its duration in seconds. A malformed, overlong, or
// oversized recording fails with code `invalid-audio`.
func RecordingSeconds(audio []byte, maxDurationSeconds float64, maxBytes int64) (float64, error) {
	seconds, err := speechtotext.ValidateWave(audio, maxDurationSeconds)
	if err != nil {
		// ValidateWave reports every rejection as an error whose message names
		// the violated constraint.
		return 0, speechtotext.NewSpeechTranscriptionError("invalid-audio", err.Error(), err)
	}
	if int64(len(audio)) > maxBytes {
		return 0, speechtotext.NewSpeechTranscriptionError("invalid-audio",
			fmt.Sprintf("Recording is %d bytes; the service accepts %d", len(audio), maxBytes), nil)
	}
	return seconds, nil
}

// MultipartBody is one encoded `multipart/form-data` request body.
type MultipartBody struct {
	Body        []byte
	ContentType string
}

// randomUUID is crypto.randomUUID: a version 4 UUID.
func randomUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// EncodeMultipart encodes the recording as the service's single `file` field.
func EncodeMultipart(recording []byte) MultipartBody {
	boundary := "dsh-speech-" + randomUUID()
	var body bytes.Buffer
	body.WriteString("--" + boundary + "\r\nContent-Disposition: form-data; name=\"file\"; filename=\"recording.wav\"\r\nContent-Type: audio/wav\r\n\r\n")
	body.Write(recording)
	body.WriteString("\r\n--" + boundary + "--\r\n")
	return MultipartBody{Body: body.Bytes(), ContentType: "multipart/form-data; boundary=" + boundary}
}
