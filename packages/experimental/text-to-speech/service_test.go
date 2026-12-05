// Port of DSH packages/experimental/text-to-speech/tests/service.spec.ts:
// registration lifetime, availability observation, explicit routing, the
// voice preference, and stream ownership of the registry.

package texttospeech

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

const id SynthesisProviderID = "tone"

func info() SynthesisProviderInfo {
	return SynthesisProviderInfo{
		ID: id, Name: "Tone", Location: LocationHostLocal, Audio: SynthesisAudioFormat{Encoding: EncodingPCMS16LE, SampleRate: 8000},
		MaxCharacters: 10, Voices: []string{"low", "high"},
	}
}

// chunks streams fixed chunks, recording a Close.
func chunks(closed *bool, values ...[]byte) AudioStream {
	index := 0
	return NewAudioStream(func() ([]byte, bool, error) {
		if index == len(values) {
			return nil, true, nil
		}
		index++
		return values[index-1], false, nil
	}, func() error {
		if closed != nil {
			*closed = true
		}
		return nil
	})
}

func provider() *SynthesisProvider {
	return &SynthesisProvider{Info: info(), Synthesize: func(_ context.Context, input SynthesisInput) AudioStream {
		return chunks(nil, []byte(input.Text))
	}}
}

func registryOf(t *testing.T, defaultProvider SynthesisProviderID) (cordis.Context, *cordis.Fiber, *TextToSpeech) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	fiber, err := root.Plugin(&Plugin{}, map[string]any{"defaultProvider": string(defaultProvider)})
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatal(err)
	}
	tts, _ := cordis.Get(root, Key)
	return root, fiber, tts
}

// mounted mounts the service behind Loader with a settings stub that writes
// patches back into its live entry config (DSH `liveConfig` + stub).
func mounted(t *testing.T, config map[string]any) (*TextToSpeech, *[]map[string]any) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	l, _, err := loader.Start(root, loader.Options{Builtins: map[string]registry.Factory{"group": loader.NewGroup}})
	if err != nil {
		t.Fatal(err)
	}
	l.SetBuiltin("live-0", func() cordis.Plugin { return &Plugin{} })
	entryID, err := l.Create(loader.EntryOptions{"id": Name, "name": "cordis:live-0", "config": config}, "", -1)
	if err != nil {
		t.Fatal(err)
	}
	entry, _ := l.Store(entryID)
	writes := &[]map[string]any{}
	stub := settingsStub(func(ns string, patch map[string]any) error {
		if ns != Name {
			t.Errorf("settings namespace %q", ns)
		}
		*writes = append(*writes, patch)
		next := map[string]any{}
		raw, _ := entry.Config().(map[string]any)
		for key, value := range raw {
			next[key] = value
		}
		for key, value := range patch {
			next[key] = value
		}
		return l.Update(entryID, loader.EntryOptions{"config": next})
	})
	withSettings(t, stub)
	tts, ok := cordis.Get(root, Key)
	if !ok {
		t.Fatalf("textToSpeech missing: %v", entry.Fiber().Error())
	}
	return tts, writes
}

type settingsStub func(ns string, patch map[string]any) error

func (s settingsStub) Update(ns string, patch any, _ *int) error {
	return s(ns, patch.(map[string]any))
}

func withSettings(t *testing.T, writer settingsWriter) {
	t.Helper()
	previous := lookupSettings
	lookupSettings = func(cordis.Context) (settingsWriter, bool) { return writer, writer != nil }
	t.Cleanup(func() { lookupSettings = previous })
}

func collect(t *testing.T, stream AudioStream, err error) string {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	var out []byte
	for {
		chunk, done, err := stream.Next()
		if err != nil {
			t.Fatal(err)
		}
		if done {
			return string(out)
		}
		out = append(out, chunk...)
	}
}

func resolve(t *testing.T, tts *TextToSpeech, text string, voice ...string) SynthesisSpec {
	t.Helper()
	request := SynthesisRequest{Text: text}
	if len(voice) > 0 {
		request.Voice = &voice[0]
	}
	spec, err := tts.Resolve(request)
	if err != nil {
		t.Fatal(err)
	}
	return spec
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

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestRegistersOnceReportsReadyAndWithdrawsIdempotently(t *testing.T) {
	_, _, tts := registryOf(t, id)
	if got := tts.Snapshot(); len(got.Providers) != 0 || got.Selected != id {
		t.Fatalf("%+v", got)
	}
	dispose, err := tts.Register(provider())
	if err != nil {
		t.Fatal(err)
	}
	want := []SynthesisProviderView{{SynthesisProviderInfo: info(), Availability: Ready(), Voice: "low"}}
	if got := tts.Snapshot().Providers; !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
	if _, err := tts.Register(provider()); errorText(err) != "Speech synthesis provider already registered: tone" {
		t.Fatal(err)
	}
	voiceless := provider()
	voiceless.Info.ID, voiceless.Info.Voices = "mute", nil
	if _, err := tts.Register(voiceless); errorText(err) != "Speech synthesis provider lists no voice: mute" {
		t.Fatal(err)
	}
	dispose()
	dispose()
	if len(tts.Snapshot().Providers) != 0 {
		t.Fatal("provider survived withdrawal")
	}
}

// availabilitySource is a provider-owned availability the test switches.
type availabilitySource struct {
	mu        sync.Mutex
	state     SynthesisAvailability
	listeners map[*func()]struct{}
}

func (a *availabilitySource) Snapshot() SynthesisAvailability {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.state
}

func (a *availabilitySource) Subscribe(listener func()) func() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.listeners == nil {
		a.listeners = map[*func()]struct{}{}
	}
	a.listeners[&listener] = struct{}{}
	return func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		delete(a.listeners, &listener)
	}
}

func (a *availabilitySource) change(next SynthesisAvailability) {
	a.mu.Lock()
	a.state = next
	listeners := make([]func(), 0, len(a.listeners))
	for listener := range a.listeners {
		listeners = append(listeners, *listener)
	}
	a.mu.Unlock()
	for _, listener := range listeners {
		listener()
	}
}

func (a *availabilitySource) count() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.listeners)
}

// follower collects snapshots in the background; gate, when set, holds each
// snapshot until released (a slow follower).
type follower struct {
	mu    sync.Mutex
	seen  []SynthesisSnapshot
	gate  chan struct{}
	done  chan error
	cause context.CancelFunc
}

func follow(tts *TextToSpeech, slow bool) *follower {
	ctx, cancel := context.WithCancel(context.Background())
	f := &follower{done: make(chan error, 1), cause: cancel}
	if slow {
		f.gate = make(chan struct{})
	}
	go func() {
		f.done <- tts.Follow(ctx, func(snapshot SynthesisSnapshot) error {
			f.mu.Lock()
			f.seen = append(f.seen, snapshot)
			gate := f.gate
			f.mu.Unlock()
			if gate != nil {
				<-gate
			}
			return nil
		})
	}()
	return f
}

func (f *follower) snapshots() []SynthesisSnapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]SynthesisSnapshot(nil), f.seen...)
}

func (f *follower) last() SynthesisSnapshot {
	seen := f.snapshots()
	if len(seen) == 0 {
		return SynthesisSnapshot{}
	}
	return seen[len(seen)-1]
}

func TestPublishesProviderAvailabilityAndDeliversOnlyTheLatestSnapshotToASlowFollower(t *testing.T) {
	_, _, tts := registryOf(t, id)
	source := &availabilitySource{state: Unavailable(ReasonSignInRequired)}
	following := follow(tts, false)
	eventually(t, func() bool { return len(following.snapshots()) == 1 })
	registered := provider()
	registered.Availability = source
	dispose, err := tts.Register(registered)
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool {
		providers := following.last().Providers
		return len(providers) == 1 && providers[0].Availability == Unavailable(ReasonSignInRequired)
	})
	// A slow follower: the next snapshot is held while two changes land, and
	// only the latest one follows it.
	following.mu.Lock()
	gate := make(chan struct{})
	following.gate = gate
	following.mu.Unlock()
	source.change(Failed("offline"))
	eventually(t, func() bool { return following.last().Providers[0].Availability == Failed("offline") })
	before := len(following.snapshots())
	source.change(Unavailable(ReasonSignInRequired))
	source.change(Ready())
	following.mu.Lock()
	following.gate = nil
	following.mu.Unlock()
	close(gate)
	eventually(t, func() bool { return following.last().Providers[0].Availability == Ready() })
	time.Sleep(20 * time.Millisecond)
	if got := len(following.snapshots()); got != before+1 {
		t.Fatalf("snapshots = %d, want %d", got, before+1)
	}
	dispose()
	if source.count() != 0 {
		t.Fatal("availability subscription survived withdrawal")
	}
	eventually(t, func() bool { return len(following.last().Providers) == 0 })
	following.cause()
	if err := <-following.done; err != nil {
		t.Fatal(err)
	}
	// An aborted observer never starts.
	stopped, cancel := context.WithCancel(context.Background())
	cancel()
	if err := tts.Follow(stopped, func(SynthesisSnapshot) error { return nil }); err == nil {
		t.Fatal("an aborted observer started")
	}
}

func TestResolvesTheConfiguredProviderAndRefusesAMissingProviderOrATextOverItsLimit(t *testing.T) {
	_, _, tts := registryOf(t, id)
	_, err := tts.Resolve(SynthesisRequest{Text: "hi"})
	var failure *SpeechSynthesisError
	if !errors.As(err, &failure) || failure.ErrorName() != "SpeechSynthesisError" || failure.Code != FailureServiceUnavailable ||
		failure.Error() != "Speech synthesis provider is unavailable: tone" {
		t.Fatalf("%#v", err)
	}
	registered := provider()
	if _, err := tts.Register(registered); err != nil {
		t.Fatal(err)
	}
	spec := resolve(t, tts, "hi")
	if spec.Provider != registered || spec.Text != "hi" || spec.Voice != "low" {
		t.Fatalf("%+v", spec)
	}
	if _, err := tts.Resolve(SynthesisRequest{Text: strings.Repeat("x", 11)}); errorText(err) != "Speech synthesis provider tone accepts at most 10 characters, got 11" {
		t.Fatal(err)
	}
}

func TestStreamsThroughExactlyTheResolvedProviderAndRejectsASpecWhoseRegistrationIsGone(t *testing.T) {
	_, _, tts := registryOf(t, id)
	dispose, _ := tts.Register(provider())
	spec := resolve(t, tts, "hello")
	stream, err := tts.Synthesize(spec, context.Background())
	if got := collect(t, stream, err); got != "hello" {
		t.Fatal(got)
	}
	aborted, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("caller left"))
	if _, err := tts.Synthesize(spec, aborted); errorText(err) != "caller left" {
		t.Fatal(err)
	}
	dispose()
	if _, err := tts.Synthesize(spec, context.Background()); errorText(err) != "Resolved speech synthesis provider is no longer registered" {
		t.Fatal(err)
	}
	if _, err := tts.Register(provider()); err != nil {
		t.Fatal(err)
	}
	if _, err := tts.Synthesize(spec, context.Background()); errorText(err) != "Resolved speech synthesis provider is no longer registered" {
		t.Fatal(err)
	}
}

func TestJoinsAProviderCallInFlightOnWithdrawalAndRejectsLaterPullsWithoutWaitingForAnIdleStream(t *testing.T) {
	_, _, tts := registryOf(t, id)
	release := make(chan struct{})
	var aborted sync.WaitGroup
	aborted.Add(1)
	var once sync.Once
	busy := provider()
	busy.Synthesize = func(ctx context.Context, _ SynthesisInput) AudioStream {
		step := 0
		context.AfterFunc(ctx, func() { once.Do(aborted.Done) })
		return NewAudioStream(func() ([]byte, bool, error) {
			step++
			if step == 1 {
				return []byte("a"), false, nil
			}
			<-release
			if ctx.Err() != nil {
				return nil, false, context.Cause(ctx)
			}
			return nil, true, nil
		}, nil)
	}
	dispose, _ := tts.Register(busy)
	idle, _ := tts.Synthesize(resolve(t, tts, "idle"), context.Background())
	stream, _ := tts.Synthesize(resolve(t, tts, "busy"), context.Background())
	if chunk, _, err := stream.Next(); err != nil || string(chunk) != "a" {
		t.Fatal(chunk, err)
	}
	pull := make(chan error, 1)
	go func() {
		_, _, err := stream.Next()
		pull <- err
	}()
	time.Sleep(10 * time.Millisecond)
	withdrawn := make(chan struct{})
	go func() {
		dispose()
		close(withdrawn)
	}()
	aborted.Wait()
	select {
	case <-withdrawn:
		t.Fatal("withdrawal did not join the call in flight")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	if err := <-pull; errorText(err) != "Speech synthesis provider unloaded" {
		t.Fatal(err)
	}
	<-withdrawn
	if _, _, err := stream.Next(); errorText(err) != "Speech synthesis provider unloaded" {
		t.Fatal(err)
	}
	if _, _, err := idle.Next(); errorText(err) != "Speech synthesis provider unloaded" {
		t.Fatal(err)
	}
}

func TestReturnsTheProviderStreamWhenTheConsumerStopsEarly(t *testing.T) {
	_, _, tts := registryOf(t, id)
	returned := false
	early := provider()
	early.Synthesize = func(context.Context, SynthesisInput) AudioStream {
		return chunks(&returned, []byte("a"), []byte("b"))
	}
	dispose, _ := tts.Register(early)
	stream, _ := tts.Synthesize(resolve(t, tts, "x"), context.Background())
	if chunk, _, _ := stream.Next(); string(chunk) != "a" {
		t.Fatal(chunk)
	}
	if err := stream.Close(); err != nil || !returned {
		t.Fatal("the provider stream was not returned", err)
	}
	dispose()
	// Also for a provider iterator without return.
	endless := provider()
	endless.Synthesize = func(context.Context, SynthesisInput) AudioStream {
		return NewAudioStream(func() ([]byte, bool, error) { return []byte("z"), false, nil }, nil)
	}
	if _, err := tts.Register(endless); err != nil {
		t.Fatal(err)
	}
	stream, _ = tts.Synthesize(resolve(t, tts, "x"), context.Background())
	if chunk, _, _ := stream.Next(); string(chunk) != "z" {
		t.Fatal(chunk)
	}
	if err := stream.Close(); err != nil {
		t.Fatal(err)
	}
	if _, done, err := stream.Next(); !done || err != nil {
		t.Fatal(done, err)
	}
}

func TestEndsFollowersWithdrawsProvidersAndRefusesRegistrationOnceDisposed(t *testing.T) {
	_, fiber, tts := registryOf(t, id)
	var mu sync.Mutex
	var counts []int
	done := make(chan error, 1)
	go func() {
		done <- tts.Follow(context.Background(), func(snapshot SynthesisSnapshot) error {
			mu.Lock()
			counts = append(counts, len(snapshot.Providers))
			first := len(counts) == 1
			mu.Unlock()
			// A change that lands while the follower handles a snapshot is
			// delivered next, without a wait.
			if first {
				if _, err := tts.Register(provider()); err != nil {
					return err
				}
			}
			return nil
		})
	}()
	eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return reflect.DeepEqual(counts, []int{0, 1})
	})
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(tts.Snapshot().Providers) != 0 {
		t.Fatal("provider survived disposal")
	}
	if _, err := tts.Register(provider()); errorText(err) != "Speech synthesis service disposed" {
		t.Fatal(err)
	}
}

func voiced() *SynthesisProvider {
	p := provider()
	p.Synthesize = func(_ context.Context, input SynthesisInput) AudioStream {
		return chunks(nil, []byte(input.Voice+":"+input.Text))
	}
	return p
}

func TestSpeaksInTheSavedVoiceWhileOfferedInTheDefaultOtherwiseAndInANamedOfferedVoice(t *testing.T) {
	tts, _ := mounted(t, map[string]any{"defaultProvider": string(id), "voice": "high"})
	if _, err := tts.Register(voiced()); err != nil {
		t.Fatal(err)
	}
	if voice := tts.Snapshot().Providers[0].Voice; voice != "high" {
		t.Fatal(voice)
	}
	stream, err := tts.Synthesize(resolve(t, tts, "a"), context.Background())
	if got := collect(t, stream, err); got != "high:a" {
		t.Fatal(got)
	}
	stream, err = tts.Synthesize(resolve(t, tts, "b", "low"), context.Background())
	if got := collect(t, stream, err); got != "low:b" {
		t.Fatal(got)
	}
	nasal := "nasal"
	if _, err := tts.Resolve(SynthesisRequest{Text: "c", Voice: &nasal}); errorText(err) != "Speech synthesis provider tone offers no voice nasal" {
		t.Fatal(err)
	}
	// A saved voice that the provider does not offer, as after the provider
	// was replaced, selects the provider's default.
	other, _ := mounted(t, map[string]any{"defaultProvider": string(id), "voice": "nasal"})
	if _, err := other.Register(voiced()); err != nil {
		t.Fatal(err)
	}
	if voice := other.Snapshot().Providers[0].Voice; voice != "low" {
		t.Fatal(voice)
	}
	if spec := resolve(t, other, "d"); spec.Voice != "low" {
		t.Fatal(spec.Voice)
	}
}

func TestSavesAnOfferedVoiceIntoTheProfileEntryAndReportsItToFollowers(t *testing.T) {
	tts, writes := mounted(t, map[string]any{"defaultProvider": string(id)})
	var failure *SpeechSynthesisError
	if err := tts.Configure(SynthesisSelectionPatch{Voice: "high"}); !errors.As(err, &failure) || failure.Code != FailureServiceUnavailable {
		t.Fatal(err)
	}
	if _, err := tts.Register(provider()); err != nil {
		t.Fatal(err)
	}
	following := follow(tts, false)
	voices := func() []string {
		var out []string
		for _, snapshot := range following.snapshots() {
			if len(snapshot.Providers) > 0 {
				out = append(out, snapshot.Providers[0].Voice)
			}
		}
		return out
	}
	eventually(t, func() bool { return reflect.DeepEqual(voices(), []string{"low"}) })
	if err := tts.Configure(SynthesisSelectionPatch{Voice: "nasal"}); errorText(err) != "Speech synthesis provider tone offers no voice nasal" {
		t.Fatal(err)
	}
	if len(*writes) != 0 {
		t.Fatal(*writes)
	}
	if err := tts.Configure(SynthesisSelectionPatch{Voice: "high"}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(*writes, []map[string]any{{"voice": "high"}}) {
		t.Fatal(*writes)
	}
	if spec := resolve(t, tts, "hi"); spec.Voice != "high" {
		t.Fatal(spec.Voice)
	}
	eventually(t, func() bool { v := voices(); return len(v) > 0 && v[len(v)-1] == "high" })
	following.cause()
	<-following.done
}

func TestRefusesToSaveAVoiceWithoutTheSettingsServiceOrAProfileEntry(t *testing.T) {
	_, _, tts := registryOf(t, id)
	if _, err := tts.Register(provider()); err != nil {
		t.Fatal(err)
	}
	withSettings(t, nil)
	if err := tts.Configure(SynthesisSelectionPatch{Voice: "high"}); !strings.Contains(errorText(err), "settings service and a profile entry") {
		t.Fatal(err)
	}
	called := false
	withSettings(t, settingsStub(func(string, map[string]any) error { called = true; return nil }))
	if err := tts.Configure(SynthesisSelectionPatch{Voice: "high"}); !strings.Contains(errorText(err), "settings service and a profile entry") {
		t.Fatal(err)
	}
	if called {
		t.Fatal("settings were written without a profile entry")
	}
}
