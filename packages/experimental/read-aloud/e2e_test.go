// Go-only: the readAloud Remote namespace through the real gateway
// transport, with wire names and shapes per DSH lib/typert.remote-client.js.

package readaloud

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	"github.com/zeokeel/zeokeel/packages/core/session"
	texttospeech "github.com/zeokeel/zeokeel/packages/experimental/text-to-speech"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
)

// storagePlugin provides a fixed stored log as `ctx.sessionPersistence`.
type storagePlugin struct{ persistence *fakePersistence }

func (storagePlugin) Name() string { return "read-aloud-e2e-storage" }
func (p storagePlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(sessionpersistence.Key, sessionpersistence.SessionPersistence(p.persistence))
	return err
}

// tonePlugin registers the tone provider with `ctx.textToSpeech`.
type tonePlugin struct{}

func (tonePlugin) Name() string     { return "read-aloud-e2e-tone" }
func (tonePlugin) Inject() []string { return []string{texttospeech.ServiceName} }
func (tonePlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	tts, err := cordis.Require(ctx, texttospeech.Key)
	if err != nil {
		return err
	}
	_, err = tts.Register(&texttospeech.SynthesisProvider{
		Info: texttospeech.SynthesisProviderInfo{
			ID: providerID, Name: "Tone", Location: texttospeech.LocationHostLocal,
			Audio:         texttospeech.SynthesisAudioFormat{Encoding: texttospeech.EncodingPCMS16LE, SampleRate: 1000},
			MaxCharacters: 1000, Voices: []string{"low", "high"},
		},
		Synthesize: func(context.Context, texttospeech.SynthesisInput) texttospeech.AudioStream { return unevenChunks() },
	})
	return err
}

func TestReadAloudRemoteOverTheGateway(t *testing.T) {
	events := []session.SessionEvent{prompt(0), reply(1, firstID, markdown)}
	h := gatewaytest.Compose(t,
		gatewaytest.Step{Plugin: &texttospeech.Plugin{}, Config: map[string]any{"defaultProvider": string(providerID)}},
		gatewaytest.Step{Plugin: tonePlugin{}},
		gatewaytest.Step{Plugin: session.Plugin{}},
		gatewaytest.Step{Plugin: storagePlugin{&fakePersistence{fixture: &controllerFixture{}, events: events}}},
		gatewaytest.Step{Plugin: Plugin{}, Config: map[string]any{"segmentSeconds": 5, "dispatchBelowSeconds": 2}},
	)
	status, body := h.Call(t, "readAloud/plan", `{"target":{"sessionId":"stored","messageId":"m-first"}}`)
	want := gatewaytest.Value(`{"seq":1,"segments":[{"start":0,"end":34}],"dispatchBelowMs":2000,"sampleRate":1000,"voice":"low"}`)
	if status != 200 || body != want {
		t.Fatalf("plan: %d %s", status, body)
	}
	status, body = h.Call(t, "readAloud/plan", `{"target":{"sessionId":"stored","messageId":"gone"}}`)
	if !strings.Contains(body, `"readAloud/message-not-found"`) || !strings.Contains(body, `"reason":"message-not-found"`) {
		t.Fatalf("missing: %d %s", status, body)
	}

	mux := h.Dial(t)
	mux.Open("f", "readAloud/follow", `{}`)
	if got, want := mux.Read(), `{"type":"item","streamId":"f","value":{"state":"ready","synthesis":{"voices":["low","high"],"voice":"low","sampleRate":1000}}}`; got != want {
		t.Fatalf("follow frame %s, want %s", got, want)
	}
	mux.Open("s", "readAloud/sample", `{"request":{"voice":"high","language":"zh"}}`)
	var audio []byte
	for len(audio) < 1000 {
		var frame struct {
			Type     string `json:"type"`
			StreamID string `json:"streamId"`
			Value    struct {
				PCM string `json:"pcm"`
			} `json:"value"`
		}
		text := mux.Read()
		if err := json.Unmarshal([]byte(text), &frame); err != nil || frame.Type != "item" || frame.StreamID != "s" {
			t.Fatalf("sample frame %s", text)
		}
		pcm, err := base64.StdEncoding.DecodeString(frame.Value.PCM)
		if err != nil {
			t.Fatal(err)
		}
		audio = append(audio, pcm...)
	}
	if string(audio) != string(toneAudio()) {
		t.Fatal("sample audio differs from the provider audio")
	}
	if got := mux.Read(); got != `{"type":"end","streamId":"s"}` {
		t.Fatalf("sample end %s", got)
	}
	mux.Open("x", "readAloud/synthesize", `{"request":{"seq":1,"voice":"low","sessionId":"stored","messageId":"m-first","start":0,"end":5}}`)
	if frame := mux.Read(); !strings.Contains(frame, `"readAloud/stale-plan"`) || !strings.Contains(frame, `"range-mismatch"`) {
		t.Fatalf("stale frame %s", frame)
	}
}
