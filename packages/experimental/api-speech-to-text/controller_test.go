// Port of DSH packages/experimental/api-speech-to-text/tests/controller.spec.ts:
// authenticated speech domain methods validate audio before selecting a
// recognizer.

package apispeechtotext

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	speechtotext "github.com/zeokeel/zeokeel/packages/experimental/speech-to-text"
)

const id = "sensevoice-local"

// recognizer records calls and fails the next call when told to.
type recognizer struct {
	mu    sync.Mutex
	calls []speechtotext.SpeechInput
	fail  []error
}

func (r *recognizer) transcribe(input speechtotext.SpeechInput, _ context.Context) (speechtotext.Transcript, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, input)
	if len(r.fail) > 0 {
		err := r.fail[0]
		r.fail = r.fail[1:]
		return speechtotext.Transcript{}, err
	}
	return speechtotext.Transcript{Text: "你好", AudioSeconds: 1, InferenceSeconds: 0.1}, nil
}

func (r *recognizer) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.calls)
}

func (r *recognizer) last() speechtotext.SpeechInput {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls[len(r.calls)-1]
}

func (r *recognizer) failNext(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fail = append(r.fail, err)
}

func speechService(t *testing.T, config map[string]any) *speechtotext.SpeechToText {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	fiber, err := root.Plugin(&speechtotext.Plugin{}, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatal(err)
	}
	speech, _ := cordis.Get(root, speechtotext.Key)
	return speech
}

func fixture(t *testing.T, limits ...float64) (*SpeechController, *recognizer) {
	t.Helper()
	maxAudioBytes, maxDurationSeconds := 32044.0, 1.0
	if len(limits) > 0 {
		maxAudioBytes = limits[0]
	}
	if len(limits) > 1 {
		maxDurationSeconds = limits[1]
	}
	speech := speechService(t, map[string]any{"defaultProvider": id, "language": "auto"})
	recognize := &recognizer{}
	if _, err := speech.Register(&speechtotext.SpeechProvider{
		Info:       speechtotext.SpeechProviderInfo{ID: id, Name: "test", Location: speechtotext.LocationHostLocal, Languages: []string{"auto", "zh", "en", "ja"}},
		Transcribe: recognize.transcribe,
	}); err != nil {
		t.Fatal(err)
	}
	return NewSpeechController(speech, PluginConfig{MaxAudioBytes: maxAudioBytes, MaxDurationSeconds: maxDurationSeconds}), recognize
}

func recordingBytes() []byte {
	b := make([]byte, 32044)
	copy(b, "RIFF")
	binary.LittleEndian.PutUint32(b[4:], uint32(len(b)-8))
	copy(b[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(b[16:], 16)
	binary.LittleEndian.PutUint16(b[20:], 1)
	binary.LittleEndian.PutUint16(b[22:], 1)
	binary.LittleEndian.PutUint32(b[24:], 16000)
	binary.LittleEndian.PutUint32(b[28:], 32000)
	binary.LittleEndian.PutUint16(b[32:], 2)
	binary.LittleEndian.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	binary.LittleEndian.PutUint32(b[40:], 32000)
	return b
}

func recording() string { return base64.StdEncoding.EncodeToString(recordingBytes()) }

func str(value string) *string { return &value }

func TestListsLimitsWithoutInferenceAndForwardsExplicitProviderAndLanguage(t *testing.T) {
	api, recognize := fixture(t)
	catalog := api.Catalog()
	if catalog.Selection.ProviderID != id || catalog.MaxAudioBytes != 32044 || len(catalog.Providers) != 1 || catalog.Providers[0].ID != id {
		t.Fatalf("catalog %+v", catalog)
	}
	if recognize.count() != 0 {
		t.Fatal("inference before transcription")
	}
	if err := api.Prepare(id, speechtotext.SpeechPreparationOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := api.CancelPreparation(id); err != nil {
		t.Fatal(err)
	}
	lifetime, end := context.WithCancel(context.Background())
	frames := make(chan SpeechCatalog, 4)
	ended := make(chan error, 1)
	go func() {
		ended <- api.Follow(lifetime, func(catalog SpeechCatalog) error { frames <- catalog; return nil })
	}()
	first := <-frames
	if len(first.Providers) != 1 || first.Providers[0].ID != id || first.Providers[0].Preparation.Phase != speechtotext.PhaseReady {
		t.Fatalf("first frame %+v", first)
	}
	end()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("observation did not end")
	}
	transcript, err := api.Transcribe(TranscriptionRequest{AudioBase64: recording(), ProviderID: str(id), Language: str("zh")}, context.Background())
	if err != nil || transcript.Text != "你好" {
		t.Fatalf("got %+v, %v", transcript, err)
	}
	if recognize.last().Language != "zh" {
		t.Fatalf("language %q", recognize.last().Language)
	}
	if _, err := api.Transcribe(TranscriptionRequest{AudioBase64: recording()}, context.Background()); err != nil {
		t.Fatal(err)
	}
	if recognize.last().Language != "auto" {
		t.Fatalf("language %q", recognize.last().Language)
	}
}

// preparationSpy is a preparation owner recording prepare calls.
type preparationSpy struct {
	mu       sync.Mutex
	prepared []speechtotext.SpeechPreparationOptions
}

func (p *preparationSpy) Snapshot() speechtotext.SpeechPreparationState {
	return speechtotext.SpeechPreparationState{Phase: speechtotext.PhaseUnprepared}
}
func (p *preparationSpy) Subscribe(func()) func() { return func() {} }
func (p *preparationSpy) Prepare(options speechtotext.SpeechPreparationOptions) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.prepared = append(p.prepared, options)
	return nil
}
func (p *preparationSpy) Cancel() error { return nil }

func TestForwardsAnExplicitDownloadSourceToTheRegisteredPreparationOwner(t *testing.T) {
	speech := speechService(t, map[string]any{"defaultProvider": id})
	prepare := &preparationSpy{}
	if _, err := speech.Register(&speechtotext.SpeechProvider{
		Info: speechtotext.SpeechProviderInfo{ID: id, Name: "local", Location: speechtotext.LocationHostLocal, Languages: []string{"auto"},
			DownloadSources: []string{"https://hf-mirror.com"}},
		Preparation: prepare,
		Transcribe: func(speechtotext.SpeechInput, context.Context) (speechtotext.Transcript, error) {
			return speechtotext.Transcript{}, nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	api := NewSpeechController(speech, PluginConfig{MaxAudioBytes: 32044, MaxDurationSeconds: 1})
	if got := api.Catalog().Providers[0].DownloadSources; !reflect.DeepEqual(got, []string{"https://hf-mirror.com"}) {
		t.Fatalf("sources %v", got)
	}
	if err := api.Prepare(id, speechtotext.SpeechPreparationOptions{DownloadSource: "https://hf-mirror.com"}); err != nil {
		t.Fatal(err)
	}
	prepare.mu.Lock()
	defer prepare.mu.Unlock()
	if !reflect.DeepEqual(prepare.prepared, []speechtotext.SpeechPreparationOptions{{DownloadSource: "https://hf-mirror.com"}}) {
		t.Fatalf("prepared %+v", prepare.prepared)
	}
}

func expectRejects(t *testing.T, err error, contains string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), contains) {
		t.Fatalf("got %v, want %q", err, contains)
	}
}

func TestRejectsOversizedNoncanonicalMalformedAndOverlongAudioWithoutInference(t *testing.T) {
	api, recognize := fixture(t)
	for _, audio := range []string{strings.Repeat("x", 50000), "AAAA?", "", "QQ==", recording() + "\n"} {
		_, err := api.Transcribe(TranscriptionRequest{AudioBase64: audio}, context.Background())
		expectRejects(t, err, "")
	}
	small, _ := fixture(t, 32043)
	_, err := small.Transcribe(TranscriptionRequest{AudioBase64: recording()}, context.Background())
	expectRejects(t, err, "byte limit")
	oversized := base64.StdEncoding.EncodeToString(append(recordingBytes(), 0, 0))
	_, err = api.Transcribe(TranscriptionRequest{AudioBase64: oversized}, context.Background())
	expectRejects(t, err, "byte limit")
	short, _ := fixture(t, 32044, 0.5)
	_, err = short.Transcribe(TranscriptionRequest{AudioBase64: recording()}, context.Background())
	expectRejects(t, err, "exceeds")
	if recognize.count() != 0 {
		t.Fatal("inference on rejected audio")
	}
}

func remoteError(t *testing.T, err error) *gateway.RemoteError {
	t.Helper()
	var remote *gateway.RemoteError
	if !errors.As(err, &remote) {
		t.Fatalf("expected RemoteError, got %v", err)
	}
	return remote
}

func TestPreservesCancellationAndReportsRecognizerFailures(t *testing.T) {
	api, recognize := fixture(t)
	expectRejects(t, api.Configure(speechtotext.SpeechSelectionPatch{Language: str("zh")}), "settings service")
	aborted, abort := context.WithCancelCause(context.Background())
	abort(errors.New("cancel"))
	_, err := api.Transcribe(TranscriptionRequest{AudioBase64: recording()}, aborted)
	expectRejects(t, err, "cancel")
	recognize.failNext(errors.New("offline"))
	_, err = api.Transcribe(TranscriptionRequest{AudioBase64: recording()}, context.Background())
	if remote := remoteError(t, err); remote.Code != CodeTranscriptionFailed || remote.Message != "offline" {
		t.Fatalf("got %+v", remote)
	}
	// DSH also rejects with a non-Error reason ('failed'); a Go provider
	// always fails with an error value, whose message is the reason.
	recognize.failNext(errors.New("failed"))
	_, err = api.Transcribe(TranscriptionRequest{AudioBase64: recording()}, context.Background())
	if remote := remoteError(t, err); remote.Message != "failed" {
		t.Fatalf("got %+v", remote)
	}
	recognize.failNext(speechtotext.NewSpeechTranscriptionError("rate-limited", "HTTP 429", nil))
	_, err = api.Transcribe(TranscriptionRequest{AudioBase64: recording()}, context.Background())
	remote := remoteError(t, err)
	if remote.Code != CodeTranscriptionFailed || remote.Message != "HTTP 429" ||
		!reflect.DeepEqual(remote.Details, map[string]any{"reason": "HTTP 429", "code": "rate-limited"}) {
		t.Fatalf("got %+v", remote)
	}
}
