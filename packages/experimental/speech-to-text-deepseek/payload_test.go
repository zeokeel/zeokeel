// Port of DSH packages/experimental/speech-to-text-deepseek/tests/payload.spec.ts:
// schema defaults, recording checks, and the multipart body of a recognition
// request.

package speechtotextdeepseek

import (
	"bytes"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"reflect"
	"testing"

	speechtotext "github.com/zeokeel/zeokeel/packages/experimental/speech-to-text"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

func TestConfigurationDefaultsToTheServiceLimits(t *testing.T) {
	value, err := Config.Parse(map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	var config PluginConfig
	if err := schemastery.Decode(value, &config); err != nil {
		t.Fatal(err)
	}
	want := ResolvedOptions{ProviderID: "deepseek-asr", TimeoutMs: 30_000, MaxRequestBytes: 8 * 1024 * 1024, MaxDurationSeconds: 120, MaxResponseBytes: 64 * 1024}
	if got := ResolveOptions(config); got != want {
		t.Fatalf("got %+v", got)
	}
}

func TestMeasuresCanonicalWAVRecordings(t *testing.T) {
	seconds, err := RecordingSeconds(wave(64_000), 120, 1<<20)
	if err != nil || seconds != 2 {
		t.Fatalf("got %v, %v", seconds, err)
	}
}

func invalidAudio(t *testing.T, err error, message string) {
	t.Helper()
	var failure *speechtotext.SpeechTranscriptionError
	if !errors.As(err, &failure) || failure.Code != "invalid-audio" || (message != "" && failure.Message != message) {
		t.Fatalf("got %v", err)
	}
}

func TestClassifiesMalformedOverlongAndOversizedRecordingsAsInvalidAudio(t *testing.T) {
	_, err := RecordingSeconds(make([]byte, 10), 120, 1<<20)
	invalidAudio(t, err, "")
	_, err = RecordingSeconds(wave(64_000), 1, 1<<20)
	invalidAudio(t, err, "Audio exceeds 1 seconds")
	_, err = RecordingSeconds(wave(1000), 120, 1000)
	invalidAudio(t, err, "Recording is 1044 bytes; the service accepts 1000")
}

func TestSendsTheWAVBytesUnchangedAsTheSingleFileField(t *testing.T) {
	recording := wave(6)
	encoded := EncodeMultipart(recording)
	mediaType, params, err := mime.ParseMediaType(encoded.ContentType)
	if err != nil || mediaType != "multipart/form-data" {
		t.Fatalf("content type %q: %v", encoded.ContentType, err)
	}
	reader := multipart.NewReader(bytes.NewReader(encoded.Body), params["boundary"])
	var names []string
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, part.FormName())
		if part.FileName() != "recording.wav" || part.Header.Get("Content-Type") != "audio/wav" {
			t.Fatalf("file %q %q", part.FileName(), part.Header.Get("Content-Type"))
		}
		data, _ := io.ReadAll(part)
		if !bytes.Equal(data, recording) {
			t.Fatal("recording changed")
		}
	}
	if !reflect.DeepEqual(names, []string{"file"}) {
		t.Fatalf("fields %v", names)
	}
}
