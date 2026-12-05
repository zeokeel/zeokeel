// End-to-end test (Go-only): the `speech/*` Remote methods over the real
// Gateway, with the wire names of the published
// `@deepseek-ai/dsh-experimental-api-speech-to-text/remote` client.

package apispeechtotext

import (
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	speechtotext "github.com/zeokeel/zeokeel/packages/experimental/speech-to-text"
)

func TestE2ESpeechRemoteOverTheGateway(t *testing.T) {
	h := gatewaytest.Compose(t,
		gatewaytest.Step{Plugin: &speechtotext.Plugin{}, Config: map[string]any{"defaultProvider": id, "language": "auto"}},
		gatewaytest.Step{Plugin: Plugin{}, Config: map[string]any{"maxAudioBytes": 32044, "maxDurationSeconds": 1}},
	)
	speech, _ := cordis.Get(h.Root, speechtotext.Key)
	recognize := &recognizer{}
	prepare := &preparationSpy{}
	if _, err := speech.Register(&speechtotext.SpeechProvider{
		Info:        speechtotext.SpeechProviderInfo{ID: id, Name: "test", Location: speechtotext.LocationHostLocal, Languages: []string{"auto", "zh"}},
		Preparation: prepare,
		Transcribe:  recognize.transcribe,
	}); err != nil {
		t.Fatal(err)
	}
	if _, ok := cordis.Get(h.Root, Key); !ok {
		t.Fatal("speechController not live")
	}

	status, body := h.Call(t, "speech/catalog", `{}`)
	if status != 200 || !strings.Contains(body, `"maxAudioBytes":32044`) || !strings.Contains(body, `"maxDurationSeconds":1`) ||
		!strings.Contains(body, `"selection":{"mode":"explicit","providerId":"sensevoice-local","language":"auto"}`) {
		t.Fatalf("catalog %d %s", status, body)
	}

	status, body = h.Call(t, "speech/transcribe", `{"request":{"audioBase64":"`+recording()+`","language":"zh"}}`)
	if status != 200 || body != gatewaytest.Value(`{"text":"你好","audioSeconds":1,"inferenceSeconds":0.1}`) {
		t.Fatalf("transcribe %d %s", status, body)
	}
	if recognize.last().Language != "zh" {
		t.Fatalf("language %q", recognize.last().Language)
	}
	_, body = h.Call(t, "speech/transcribe", `{"request":{"audioBase64":"`+strings.Repeat("x", 50000)+`"}}`)
	if !strings.Contains(body, `"code":"speech/invalid-audio"`) || !strings.Contains(body, `"reason":"encoding-or-size"`) {
		t.Fatalf("oversized %s", body)
	}
	recognize.failNext(speechtotext.NewSpeechTranscriptionError("rate-limited", "HTTP 429", nil))
	_, body = h.Call(t, "speech/transcribe", `{"request":{"audioBase64":"`+recording()+`"}}`)
	if !strings.Contains(body, `"code":"speech/transcription-failed"`) || !strings.Contains(body, `"code":"rate-limited"`) {
		t.Fatalf("failed %s", body)
	}

	status, body = h.Call(t, "speech/prepare", `{"providerId":"sensevoice-local","options":{"downloadSource":"https://hf-mirror.com"}}`)
	if status != 200 {
		t.Fatalf("prepare %d %s", status, body)
	}
	if status, body = h.Call(t, "speech/prepare", `{"providerId":"sensevoice-local"}`); status != 200 {
		t.Fatalf("prepare without options %d %s", status, body)
	}
	prepare.mu.Lock()
	prepared := append([]speechtotext.SpeechPreparationOptions(nil), prepare.prepared...)
	prepare.mu.Unlock()
	if len(prepared) != 2 || prepared[0].DownloadSource != "https://hf-mirror.com" || prepared[1].DownloadSource != "" {
		t.Fatalf("prepared %+v", prepared)
	}
	if status, body = h.Call(t, "speech/cancelPreparation", `{"providerId":"sensevoice-local"}`); status != 200 {
		t.Fatalf("cancelPreparation %d %s", status, body)
	}
	_, body = h.Call(t, "speech/configure", `{"patch":{"language":"zh"}}`)
	if !strings.Contains(body, "settings service") {
		t.Fatalf("configure %s", body)
	}

	mux := h.Dial(t)
	mux.Open("s1", "speech/follow", `{}`)
	if frame := mux.Read(); !strings.Contains(frame, `"providers":[{`) || !strings.Contains(frame, `"maxAudioBytes":32044`) {
		t.Fatalf("follow frame %s", frame)
	}
}
