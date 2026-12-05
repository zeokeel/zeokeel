// Port of DSH packages/experimental/read-aloud/tests/controller.spec.ts:
// availability, voices, planning, segment synthesis, and the audition through
// the read-aloud Remote methods.

package readaloud

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/session"
	texttospeech "github.com/zeokeel/zeokeel/packages/experimental/text-to-speech"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
)

const (
	providerID = texttospeech.SynthesisProviderID("tone")
	storedID   = "stored"
	liveID     = "live"
	firstID    = "m-first"
)

// markdown is two sentences of 3.5 s each: with a 3 s target they are two
// segments, and the line break between them is in neither.
const markdown = "**第一句**话在这里说完整了十五个字。\n\n```sh\nskip me\n```\n\n第二句话也在这里说完整了十五个字。"

var planned = []TextRange{{0, 16}, {17, 34}}

type fixtureOptions struct {
	synthesize   func(ctx context.Context, input texttospeech.SynthesisInput) texttospeech.AudioStream
	unregistered bool
	// voice is the saved voice preference.
	voice string
}

type controllerFixture struct {
	api *ReadAloudController
	tts *texttospeech.TextToSpeech

	mu      sync.Mutex
	spoken  []string
	voices  []string
	opened  []*logDouble
	flushed []string
}

func (f *controllerFixture) spokenTexts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.spoken...)
}

// toneAudio is 1000 bytes; at 1000 samples per second a frame is 400 bytes.
func toneAudio() []byte {
	audio := make([]byte, 1000)
	for index := range audio {
		audio[index] = byte(index % 251)
	}
	return audio
}

// unevenChunks streams the audio in chunks of 333 and 667 bytes.
func unevenChunks() texttospeech.AudioStream {
	audio := toneAudio()
	parts := [][]byte{audio[:333], audio[333:]}
	return texttospeech.NewAudioStream(func() ([]byte, bool, error) {
		if len(parts) == 0 {
			return nil, true, nil
		}
		part := parts[0]
		parts = parts[1:]
		return part, false, nil
	}, func() error { return nil })
}

type fakePersistence struct {
	sessionpersistence.SessionPersistence
	fixture *controllerFixture
	events  []session.SessionEvent
}

func (p *fakePersistence) Stat(_ context.Context, id session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error) {
	if id != storedID {
		return nil, nil
	}
	count := len(p.events)
	return &sessionpersistence.SessionPersistenceSnapshot{EventCount: &count}, nil
}

func (p *fakePersistence) Open(context.Context, session.SessionID, sessionpersistence.SessionAccess) (sessionpersistence.SessionHandle, error) {
	log := logHandle(p.events)
	p.fixture.mu.Lock()
	p.fixture.opened = append(p.fixture.opened, log)
	p.fixture.mu.Unlock()
	return log, nil
}

func mountSynthesis(t *testing.T, voice string) *texttospeech.TextToSpeech {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	config := map[string]any{"defaultProvider": string(providerID)}
	if voice != "" {
		config["voice"] = voice
	}
	fiber, err := root.Plugin(&texttospeech.Plugin{}, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatal(err)
	}
	tts, _ := cordis.Get(root, texttospeech.Key)
	return tts
}

func fixture(t *testing.T, options fixtureOptions) *controllerFixture {
	t.Helper()
	f := &controllerFixture{tts: mountSynthesis(t, options.voice)}
	synthesize := options.synthesize
	if synthesize == nil {
		synthesize = func(context.Context, texttospeech.SynthesisInput) texttospeech.AudioStream { return unevenChunks() }
	}
	provider := &texttospeech.SynthesisProvider{
		Info: texttospeech.SynthesisProviderInfo{
			ID: providerID, Name: "Tone", Location: texttospeech.LocationHostLocal,
			Audio:         texttospeech.SynthesisAudioFormat{Encoding: texttospeech.EncodingPCMS16LE, SampleRate: 1000},
			MaxCharacters: 1000, Voices: []string{"low", "high"},
		},
		Synthesize: func(ctx context.Context, input texttospeech.SynthesisInput) texttospeech.AudioStream {
			f.mu.Lock()
			f.spoken = append(f.spoken, input.Text)
			f.voices = append(f.voices, input.Voice)
			f.mu.Unlock()
			return synthesize(ctx, input)
		},
	}
	if !options.unregistered {
		if _, err := f.tts.Register(provider); err != nil {
			t.Fatal(err)
		}
	}
	events := []session.SessionEvent{prompt(0), reply(1, firstID, markdown), prompt(2), reply(3, "m-code", "```ts\nconst a = 1\n```")}
	f.api = &ReadAloudController{
		config:      Config{SegmentSeconds: 3, DispatchBelowSeconds: 2},
		tts:         f.tts,
		persistence: &fakePersistence{fixture: f, events: events},
		live: func(id string) *liveSession {
			if id != liveID {
				return nil
			}
			return &liveSession{length: len(events), flush: func(context.Context) error {
				f.mu.Lock()
				f.flushed = append(f.flushed, id)
				f.mu.Unlock()
				return nil
			}}
		},
	}
	return f
}

func cancelled(cause string) context.Context {
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New(cause))
	return ctx
}

func collectFrames(stream func(yield func(AudioFrame) error) error) ([][]byte, error) {
	out := [][]byte{}
	err := stream(func(frame AudioFrame) error {
		pcm, err := base64.StdEncoding.DecodeString(frame.PCM)
		if err != nil {
			return err
		}
		out = append(out, pcm)
		return nil
	})
	return out, err
}

func frameSizes(frames [][]byte) []int {
	sizes := []int{}
	for _, frame := range frames {
		sizes = append(sizes, len(frame))
	}
	return sizes
}

func expectRemote(t *testing.T, err error, code string, details map[string]any) *gateway.RemoteError {
	t.Helper()
	var remote *gateway.RemoteError
	if !errors.As(err, &remote) {
		t.Fatalf("not a RemoteError: %v", err)
	}
	if remote.Code != code {
		t.Fatalf("code %q, want %q (%v)", remote.Code, code, err)
	}
	got := remote.Details
	for key, want := range details {
		if got[key] != want {
			t.Fatalf("details %v, want %s=%v", got, key, want)
		}
	}
	return remote
}

func (f *controllerFixture) synthesize(request SegmentRequest, signal context.Context) ([][]byte, error) {
	return collectFrames(func(yield func(AudioFrame) error) error { return f.api.Synthesize(request, signal, yield) })
}

func (f *controllerFixture) sample(request SampleRequest, signal context.Context) ([][]byte, error) {
	return collectFrames(func(yield func(AudioFrame) error) error { return f.api.Sample(request, signal, yield) })
}

func segmentRequest(seq int, voice string, segment TextRange) SegmentRequest {
	return SegmentRequest{
		SessionID: storedID, MessageID: firstID, Seq: float64(seq), Voice: voice, Start: float64(segment.Start), End: float64(segment.End),
	}
}

type availability struct {
	mu        sync.Mutex
	current   texttospeech.SynthesisAvailability
	listeners map[*func()]struct{}
}

func (a *availability) Snapshot() texttospeech.SynthesisAvailability {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.current
}

func (a *availability) Subscribe(listener func()) func() {
	a.mu.Lock()
	defer a.mu.Unlock()
	key := &listener
	a.listeners[key] = struct{}{}
	return func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		delete(a.listeners, key)
	}
}

func (a *availability) change(next texttospeech.SynthesisAvailability) {
	a.mu.Lock()
	a.current = next
	listeners := []func(){}
	for listener := range a.listeners {
		listeners = append(listeners, *listener)
	}
	a.mu.Unlock()
	for _, listener := range listeners {
		listener()
	}
}

func eventually(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestFollowsAvailabilityAsOneStateWithTheProvidersVoicesAndReportsEachChangeOnce(t *testing.T) {
	source := &availability{current: texttospeech.Unavailable(texttospeech.ReasonSignInRequired), listeners: map[*func()]struct{}{}}
	f := fixture(t, fixtureOptions{unregistered: true})
	stop, cancel := context.WithCancel(context.Background())
	var mu sync.Mutex
	statuses := []ReadAloudStatus{}
	seen := func() []string {
		mu.Lock()
		defer mu.Unlock()
		states := []string{}
		for _, status := range statuses {
			states = append(states, status.State)
		}
		return states
	}
	done := make(chan error, 1)
	go func() {
		done <- f.api.Follow(stop, func(status ReadAloudStatus) error {
			mu.Lock()
			statuses = append(statuses, status)
			mu.Unlock()
			return nil
		})
	}()
	expectSeen := func(want ...string) {
		t.Helper()
		eventually(t, func() bool { return reflect.DeepEqual(seen(), want) })
	}
	expectSeen("unavailable")
	if !reflect.DeepEqual(statuses[0], ReadAloudStatus{State: StateUnavailable}) {
		t.Fatal(statuses[0])
	}
	if _, err := f.tts.Register(&texttospeech.SynthesisProvider{
		Info: texttospeech.SynthesisProviderInfo{
			ID: providerID, Name: "Tone", Location: texttospeech.LocationCloud,
			Audio:         texttospeech.SynthesisAudioFormat{Encoding: texttospeech.EncodingPCMS16LE, SampleRate: 1000},
			MaxCharacters: 10, Voices: []string{"solo"},
		},
		Availability: source,
		Synthesize: func(context.Context, texttospeech.SynthesisInput) texttospeech.AudioStream {
			return texttospeech.NewAudioStream(func() ([]byte, bool, error) { return nil, true, nil }, nil)
		},
	}); err != nil {
		t.Fatal(err)
	}
	expectSeen("unavailable", "sign-in-required")
	mu.Lock()
	second := statuses[1]
	mu.Unlock()
	if !reflect.DeepEqual(second, ReadAloudStatus{State: StateSignInRequired, Synthesis: &SynthesisFacts{Voices: []string{"solo"}, Voice: "solo", SampleRate: 1000}}) {
		t.Fatalf("%+v", second)
	}
	source.change(texttospeech.Unavailable(texttospeech.ReasonSignInRequired))
	source.change(texttospeech.Ready())
	expectSeen("unavailable", "sign-in-required", "ready")
	source.change(texttospeech.Failed("settings"))
	expectSeen("unavailable", "sign-in-required", "ready", "unavailable")
	// A second failure is a new snapshot with the same state, which is not
	// reported again.
	source.change(texttospeech.Failed("still failing"))
	time.Sleep(10 * time.Millisecond)
	source.change(texttospeech.Ready())
	expectSeen("unavailable", "sign-in-required", "ready", "unavailable", "ready")
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestPlansAStoredReplyFromItsReadableTextAndClosesTheLogItRead(t *testing.T) {
	f := fixture(t, fixtureOptions{})
	never := context.Background()
	plan, err := f.api.Plan(ReadingTarget{SessionID: storedID, MessageID: firstID}, never)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(plan, &ReadingPlan{Seq: 1, Segments: planned, DispatchBelowMs: 2000, SampleRate: 1000, Voice: "low"}) {
		t.Fatalf("%+v", plan)
	}
	if len(f.flushed) != 0 || len(f.opened) != 1 || !f.opened[0].closed {
		t.Fatalf("flushed %v opened %v", f.flushed, f.opened)
	}
	code, err := f.api.Plan(ReadingTarget{SessionID: storedID, MessageID: "m-code"}, never)
	if err != nil || code.Seq != 3 || len(code.Segments) != 0 {
		t.Fatalf("%+v %v", code, err)
	}
	// The plan fixes the voice that is saved when it is made.
	high, err := fixture(t, fixtureOptions{voice: "high"}).api.Plan(ReadingTarget{SessionID: storedID, MessageID: firstID}, never)
	if err != nil || high.Voice != "high" {
		t.Fatalf("%+v %v", high, err)
	}
}

func TestFlushesALiveSessionBeforeReadingAndUsesItsLogLength(t *testing.T) {
	f := fixture(t, fixtureOptions{})
	plan, err := f.api.Plan(ReadingTarget{SessionID: liveID, MessageID: firstID}, context.Background())
	if err != nil || plan.Seq != 1 || !reflect.DeepEqual(plan.Segments, planned) {
		t.Fatalf("%+v %v", plan, err)
	}
	if !reflect.DeepEqual(f.flushed, []string{liveID}) {
		t.Fatal(f.flushed)
	}
	expectReads(t, f.opened[0], readCall{0, 4})
}

func TestRefusesAPlanForAnUnknownSessionOrMessageWithoutAProviderAndAfterCancellation(t *testing.T) {
	f := fixture(t, fixtureOptions{})
	never := context.Background()
	missing := map[string]any{"reason": "message-not-found"}
	_, err := f.api.Plan(ReadingTarget{SessionID: "gone", MessageID: firstID}, never)
	expectRemote(t, err, ErrMessageNotFound, missing)
	if len(f.opened) != 0 {
		t.Fatal(f.opened)
	}
	_, err = f.api.Plan(ReadingTarget{SessionID: storedID, MessageID: "gone"}, never)
	expectRemote(t, err, ErrMessageNotFound, missing)
	if _, err = f.api.Plan(ReadingTarget{SessionID: storedID, MessageID: firstID}, cancelled("listener left")); err == nil || err.Error() != "listener left" {
		t.Fatal(err)
	}
	_, err = fixture(t, fixtureOptions{unregistered: true}).api.Plan(ReadingTarget{SessionID: storedID, MessageID: firstID}, never)
	expectRemote(t, err, ErrSynthesisFailed, map[string]any{"code": "service-unavailable", "reason": "Speech synthesis provider is unavailable: tone"})
}

func TestSpeaksExactlyThePlannedSegmentInThePlansVoiceAndFramesTheAudioInWholeSamples(t *testing.T) {
	f := fixture(t, fixtureOptions{})
	never := context.Background()
	audio, err := f.synthesize(segmentRequest(1, "high", planned[1]), never)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(f.spoken, []string{"第二句话也在这里说完整了十五个字。"}) {
		t.Fatal(f.spoken)
	}
	if !reflect.DeepEqual(frameSizes(audio), []int{400, 400, 200}) {
		t.Fatal(frameSizes(audio))
	}
	if !bytes.Equal(bytes.Join(audio, nil), toneAudio()) {
		t.Fatal("frames do not join to the provider audio")
	}
	if _, err := f.synthesize(segmentRequest(1, "high", planned[0]), never); err != nil {
		t.Fatal(err)
	}
	if f.spoken[1] != "第一句话在这里说完整了十五个字。" {
		t.Fatal(f.spoken[1])
	}
	if !reflect.DeepEqual(f.voices, []string{"high", "high"}) {
		t.Fatal(f.voices)
	}
}

func TestRefusesARangeThatIsNoSegmentAVoiceNotOfferedAndAPositionThatHoldsAnotherEvent(t *testing.T) {
	f := fixture(t, fixtureOptions{})
	never := context.Background()
	_, err := f.synthesize(segmentRequest(1, "low", TextRange{0, 5}), never)
	expectRemote(t, err, ErrStalePlan, map[string]any{"reason": "range-mismatch"})
	_, err = f.synthesize(segmentRequest(1, "nasal", planned[0]), never)
	expectRemote(t, err, ErrStalePlan, map[string]any{"reason": "voice-not-offered"})
	_, err = f.synthesize(segmentRequest(2, "low", planned[0]), never)
	expectRemote(t, err, ErrMessageNotFound, nil)
	if _, err = f.synthesize(segmentRequest(1, "low", planned[0]), cancelled("listener left")); err == nil || err.Error() != "listener left" {
		t.Fatal(err)
	}
	if len(f.spoken) != 0 {
		t.Fatal(f.spoken)
	}
}

func failingStream(err error) func(context.Context, texttospeech.SynthesisInput) texttospeech.AudioStream {
	return func(context.Context, texttospeech.SynthesisInput) texttospeech.AudioStream {
		return texttospeech.NewAudioStream(func() ([]byte, bool, error) { return nil, false, err }, nil)
	}
}

func TestReportsAClassifiedProviderFailureWithItsCodeAndAnyOtherFailureWithItsReason(t *testing.T) {
	request := segmentRequest(1, "low", planned[0])
	never := context.Background()
	classified := fixture(t, fixtureOptions{synthesize: failingStream(texttospeech.NewSpeechSynthesisError(texttospeech.FailureRateLimited, "HTTP 429: busy", nil))})
	_, err := classified.synthesize(request, never)
	expectRemote(t, err, ErrSynthesisFailed, map[string]any{"code": "rate-limited", "reason": "HTTP 429: busy"})
	plain := fixture(t, fixtureOptions{synthesize: failingStream(errors.New("socket closed"))})
	_, err = plain.synthesize(request, never)
	remote := expectRemote(t, err, ErrSynthesisFailed, map[string]any{"reason": "socket closed"})
	if _, ok := remote.Details["code"]; ok {
		t.Fatal(remote.Details)
	}
}

func TestPropagatesTheCallerCancellationInsteadOfASynthesisFailure(t *testing.T) {
	caller, cancel := context.WithCancelCause(context.Background())
	f := fixture(t, fixtureOptions{synthesize: func(ctx context.Context, _ texttospeech.SynthesisInput) texttospeech.AudioStream {
		first := true
		return texttospeech.NewAudioStream(func() ([]byte, bool, error) {
			if first {
				first = false
				return make([]byte, 400), false, nil
			}
			<-ctx.Done()
			return nil, false, context.Cause(ctx)
		}, nil)
	}})
	frames := 0
	err := f.api.Synthesize(segmentRequest(1, "low", planned[0]), caller, func(AudioFrame) error {
		frames++
		cancel(errors.New("listener left"))
		return nil
	})
	if frames != 1 || err == nil || err.Error() != "listener left" {
		t.Fatalf("frames %d, err %v", frames, err)
	}
	var remote *gateway.RemoteError
	if errors.As(err, &remote) {
		t.Fatal("cancellation reported as a synthesis failure")
	}
}

func TestNamesTheSessionEachReadingMethodTouchesSoAccessIsDecidedPerSession(t *testing.T) {
	readers := map[string]map[string]gateway.ResourceReader{}
	// The surface is static (gateway.Declare); the readers still come from the
	// declared methods, which is what the Gateway reads at call time.
	for _, method := range readAloudMethods {
		readers[method.Method] = method.Resources
	}
	if readers["follow"] != nil {
		t.Fatal("follow names a resource")
	}
	if id, _ := readers["plan"]["session"](ReadingTarget{SessionID: storedID, MessageID: firstID}); id != storedID {
		t.Fatal(id)
	}
	if id, _ := readers["synthesize"]["session"](SegmentRequest{SessionID: liveID, MessageID: firstID, Seq: 1, Voice: "low", Start: 0, End: 16}); id != liveID {
		t.Fatal(id)
	}
	// Saving the preference and the audition touch no Session.
	for _, method := range []string{"configure", "sample"} {
		resources, ok := readers[method]
		if !ok || resources != nil {
			t.Fatalf("%s: registered %v, resources %v", method, ok, resources)
		}
	}
}

func TestSavesTheVoiceThroughTheSynthesisRegistry(t *testing.T) {
	// The registry's own Configure decides; without a settings service and
	// a profile entry it refuses with its own message.
	f := fixture(t, fixtureOptions{})
	err := f.api.Configure(VoiceSelection{Voice: "high"})
	if err == nil || err.Error() != f.tts.Configure(texttospeech.SynthesisSelectionPatch{Voice: "high"}).Error() {
		t.Fatal(err)
	}
}

func TestSpeaksTheHostsSampleSentenceInTheRequestedVoiceAndLanguage(t *testing.T) {
	f := fixture(t, fixtureOptions{})
	never := context.Background()
	audio, err := f.sample(SampleRequest{Voice: "high", Language: "zh"}, never)
	if err != nil || !reflect.DeepEqual(frameSizes(audio), []int{400, 400, 200}) {
		t.Fatalf("%v %v", frameSizes(audio), err)
	}
	// A language without a sentence of its own, and a name inherited from
	// Object in DSH, hear the English sentence.
	for _, language := range []string{"ja", "de", "constructor"} {
		if _, err := f.sample(SampleRequest{Voice: "low", Language: language}, never); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(f.spoken, []string{
		"你好，这是语音朗读的试听。", "こんにちは、読み上げの試聴です。", "Hello, this is how read aloud sounds.", "Hello, this is how read aloud sounds.",
	}) {
		t.Fatal(f.spoken)
	}
	if !reflect.DeepEqual(f.voices, []string{"high", "low", "low", "low"}) {
		t.Fatal(f.voices)
	}
}

func TestReportsARefusedVoiceAndAMissingProviderAsAuditionFailuresAndPropagatesCancellation(t *testing.T) {
	f := fixture(t, fixtureOptions{})
	never := context.Background()
	_, err := f.sample(SampleRequest{Voice: "nasal", Language: "en"}, never)
	remote := expectRemote(t, err, ErrSynthesisFailed, map[string]any{"reason": "Speech synthesis provider tone offers no voice nasal"})
	if _, ok := remote.Details["code"]; ok {
		t.Fatal(remote.Details)
	}
	_, err = fixture(t, fixtureOptions{unregistered: true}).sample(SampleRequest{Voice: "low", Language: "en"}, never)
	expectRemote(t, err, ErrSynthesisFailed, map[string]any{"code": "service-unavailable"})
	if _, err = f.sample(SampleRequest{Voice: "low", Language: "en"}, cancelled("listener left")); err == nil || err.Error() != "listener left" {
		t.Fatal(err)
	}
	if len(f.spokenTexts()) != 0 {
		t.Fatal(f.spoken)
	}
}
