// Port of DSH packages/experimental/speech-to-text/tests/service.spec.ts:
// provider routing, cancellation, and fiber-owned registration lifetimes.

package speechtotext

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

func errorContains(t *testing.T, err error, text string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), text) {
		t.Fatalf("error %v, want %q", err, text)
	}
}

// "shares Host preparation across observers and does not cancel work when observation ends"
func TestSharesHostPreparationAcrossObservers(t *testing.T) {
	service, _, _ := plain(t, map[string]any{"defaultProvider": "sensevoice-local", "language": "auto"})
	id := "local"
	prep := newPreparation(SpeechPreparationState{Phase: PhaseUnprepared})
	p := localProvider(id)
	p.Preparation = prep
	remove := register(t, service, p)
	stream := follow(service, context.Background())
	first, _ := stream.next(t)
	if len(first.Providers) != 1 || first.Providers[0].ID != id || first.Providers[0].Preparation.Phase != PhaseUnprepared {
		t.Fatalf("%+v", first)
	}
	must(t, service.Prepare(id, SpeechPreparationOptions{}))
	if len(prep.prepares) != 1 {
		t.Fatal(prep.prepares)
	}
	must(t, service.Prepare(id, SpeechPreparationOptions{DownloadSource: "https://mirror.example"}))
	if prep.prepares[1].DownloadSource != "https://mirror.example" {
		t.Fatal(prep.prepares)
	}
	total := 936.0
	state := SpeechPreparationState{Phase: PhaseDownloading, Resource: "model", CompletedBytes: 638, TotalBytes: &total}
	prep.set(state)
	next, _ := stream.next(t)
	if !reflect.DeepEqual(next.Providers[0].Preparation, state) {
		t.Fatalf("%+v", next.Providers[0].Preparation)
	}
	stream.stop()
	if _, ok := <-stream.items; ok {
		t.Fatal("stream continued")
	}
	if prep.cancels != 0 {
		t.Fatal("observation cancelled preparation")
	}
	must(t, service.CancelPreparation(id))
	if prep.cancels != 1 {
		t.Fatal(prep.cancels)
	}
	remove()
	if prep.unsubs != 1 {
		t.Fatal(prep.unsubs)
	}
	errorContains(t, service.Prepare(id, SpeechPreparationOptions{}), "unavailable")
	errorContains(t, service.CancelPreparation(id), "unavailable")
	aborted, cancel := context.WithCancel(context.Background())
	cancel()
	if err := service.Follow(aborted, func(SpeechSnapshot) error { return nil }); err == nil {
		t.Fatal("an aborted observer started")
	}
}

// "persists explicit provider and language changes through the profile and publishes them with readiness"
func TestPersistsExplicitChangesThroughTheProfile(t *testing.T) {
	l := mounted(t, map[string]any{"defaultProvider": "sensevoice-local", "language": "auto"})
	speech := l.speech
	register(t, speech, localProvider("sensevoice-local"))
	register(t, speech, localProvider("cloud"))
	stream := follow(speech, context.Background())
	t.Cleanup(stream.stop)
	first, _ := stream.next(t)
	if first.Selection.ProviderID != "sensevoice-local" || first.Selection.Language != "auto" {
		t.Fatalf("%+v", first.Selection)
	}
	must(t, speech.Configure(SpeechSelectionPatch{ProviderID: str("cloud")}))
	next, _ := stream.next(t)
	for next.Selection.ProviderID != "cloud" {
		next, _ = stream.next(t)
	}
	must(t, speech.Configure(SpeechSelectionPatch{Language: str("en")}))
	if got := speech.Snapshot().Selection; got != (SpeechSelection{Mode: "explicit", ProviderID: "cloud", Language: "en"}) {
		t.Fatal(got)
	}
	spec, err := speech.Resolve(SpeechRequest{Audio: audio})
	must(t, err)
	if spec.Provider.Info.ID != "cloud" || spec.Language != "en" {
		t.Fatalf("%+v", spec)
	}
	if got := l.writes(); !reflect.DeepEqual(got, []map[string]any{{"defaultProvider": "cloud"}, {"language": "en"}}) {
		t.Fatal(got)
	}
	errorContains(t, speech.Configure(SpeechSelectionPatch{ProviderID: str("missing")}), "unavailable")
	if err := speech.Configure(SpeechSelectionPatch{Language: str("")}); err == nil {
		t.Fatal("an empty language was saved")
	}
	if got := speech.Snapshot().Selection; got != (SpeechSelection{Mode: "explicit", ProviderID: "cloud", Language: "en"}) {
		t.Fatal(got)
	}
}

// "refuses to configure without the settings service or a profile entry"
func TestRefusesToConfigureWithoutSettingsOrEntry(t *testing.T) {
	speech, _, root := plain(t, map[string]any{"defaultProvider": "local", "language": "auto"})
	register(t, speech, localProvider("local"))
	errorContains(t, speech.Configure(SpeechSelectionPatch{Language: str("zh")}), "settings service")
	stub := &settingsStub{}
	_, err := root.Provide(settingsKey, SettingsUpdater(stub))
	must(t, err)
	errorContains(t, speech.Configure(SpeechSelectionPatch{Language: str("zh")}), "profile entry")
	if len(stub.writes) != 0 {
		t.Fatal(stub.writes)
	}
	if got := speech.Snapshot().Selection; got != (SpeechSelection{Mode: "explicit", ProviderID: "local", Language: "auto"}) {
		t.Fatal(got)
	}
}

// "ends waiting observers and rejects registration after service disposal"
func TestEndsObserversAndRejectsRegistrationAfterDisposal(t *testing.T) {
	service, fiber, _ := plain(t, map[string]any{"defaultProvider": "sensevoice-local", "language": "auto"})
	stream := follow(service, context.Background())
	stream.next(t)
	must(t, fiber.Dispose())
	if _, ok := stream.next(t); ok {
		t.Fatal("observer continued")
	}
	if err := <-stream.done; err != nil {
		t.Fatal(err)
	}
	_, err := service.Register(localProvider("late"))
	errorContains(t, err, "disposed")
}

// "speech providers › resolves composition defaults and explicit provider choices without fallback"
func TestResolvesDefaultsAndExplicitChoicesWithoutFallback(t *testing.T) {
	service, _, _ := plain(t, map[string]any{"defaultProvider": "local", "language": "zh"})
	a, b := localProvider("local"), localProvider("cloud")
	removeA, removeB := register(t, service, a), register(t, service, b)
	if got := service.ListProviders(); !reflect.DeepEqual(got, []SpeechProviderInfo{a.Info, b.Info}) {
		t.Fatal(got)
	}
	spec, err := service.Resolve(SpeechRequest{Audio: audio})
	must(t, err)
	if spec.Provider != a || spec.Language != "zh" || !reflect.DeepEqual(spec.Audio, audio) {
		t.Fatalf("%+v", spec)
	}
	explicit, err := service.Resolve(SpeechRequest{Audio: audio, ProviderID: b.Info.ID, Language: str("en")})
	must(t, err)
	if explicit.Provider != b || explicit.Language != "en" {
		t.Fatalf("%+v", explicit)
	}
	got, err := service.Transcribe(spec, context.Background())
	must(t, err)
	if got != result {
		t.Fatal(got)
	}
	_, err = service.Register(a)
	errorContains(t, err, "already registered")
	_, err = service.Resolve(SpeechRequest{Audio: audio, ProviderID: "missing"})
	errorContains(t, err, "unavailable")
	removeA()
	removeA()
	_, err = service.Transcribe(spec, context.Background())
	errorContains(t, err, "no longer registered")
	removeB()
}

// "speech providers › withdraws a provider before joining accepted work and keeps a replacement registration"
func TestWithdrawsBeforeJoiningAcceptedWork(t *testing.T) {
	service, _, _ := plain(t, map[string]any{"defaultProvider": "local", "language": "auto"})
	entered := make(chan struct{})
	p := localProvider("local")
	p.Transcribe = func(_ SpeechInput, signal context.Context) (Transcript, error) {
		close(entered)
		<-signal.Done()
		return result, nil
	}
	remove := register(t, service, p)
	spec, err := service.Resolve(SpeechRequest{Audio: audio})
	must(t, err)
	operation := make(chan error, 1)
	go func() { _, err := service.Transcribe(spec, context.Background()); operation <- err }()
	<-entered
	removing := make(chan struct{})
	go func() { remove(); close(removing) }()
	eventually(t, func() bool { return len(service.ListProviders()) == 0 })
	next := localProvider("local")
	removeNext := register(t, service, next)
	<-removing
	errorContains(t, <-operation, "unloaded")
	remove()
	if got := service.ListProviders(); !reflect.DeepEqual(got, []SpeechProviderInfo{next.Info}) {
		t.Fatal(got)
	}
	removeNext()
}

// "speech providers › rejects pre-aborted and withdrawn queued work before the recognizer starts"
//
// DSH queues the provider call behind a microtask, so a withdrawal issued in
// the same synchronous turn rejects it before the recognizer starts. Go runs
// the call on the caller's goroutine with no such turn; the Go spelling
// asserts the two observable halves: a pre-aborted caller and a withdrawn
// registration both reject without calling the recognizer.
func TestRejectsPreAbortedAndWithdrawnWorkBeforeTheRecognizerStarts(t *testing.T) {
	service, _, _ := plain(t, map[string]any{"defaultProvider": "local", "language": "auto"})
	calls := 0
	p := localProvider("local")
	p.Transcribe = func(SpeechInput, context.Context) (Transcript, error) { calls++; return result, nil }
	remove := register(t, service, p)
	spec, err := service.Resolve(SpeechRequest{Audio: audio})
	must(t, err)
	aborted, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("cancelled"))
	_, err = service.Transcribe(spec, aborted)
	errorContains(t, err, "cancelled")
	remove()
	_, err = service.Transcribe(spec, context.Background())
	if err == nil {
		t.Fatal("withdrawn work ran")
	}
	if calls != 0 {
		t.Fatal(calls)
	}
}

type contributor struct{ provider *SpeechProvider }

func (contributor) Name() string     { return "contributor" }
func (contributor) Inject() []string { return []string{ServiceName} }
func (c contributor) Activate(ctx cordis.Context, _ cordis.Value) error {
	speech, err := cordis.Require(ctx, Key)
	if err != nil {
		return err
	}
	dispose, err := speech.Register(c.provider)
	if err != nil {
		return err
	}
	_, err = ctx.Effect(func() cordis.Effect { return cordis.Effect{dispose} })
	return err
}

// "speech providers › removes a registration with its contributing fiber"
func TestRemovesARegistrationWithItsContributingFiber(t *testing.T) {
	service, _, root := plain(t, map[string]any{"defaultProvider": "sensevoice-local", "language": "auto"})
	fiber, err := root.Plugin(contributor{localProvider("sensevoice-local")}, nil)
	must(t, err)
	if len(service.ListProviders()) != 1 {
		t.Fatal(service.ListProviders())
	}
	must(t, fiber.Dispose())
	if len(service.ListProviders()) != 0 {
		t.Fatal(service.ListProviders())
	}
}

// "rejects language selections no provider lists before persistence or transcription"
func TestRejectsLanguagesNoProviderLists(t *testing.T) {
	l := mounted(t, map[string]any{"defaultProvider": "local", "language": "auto"})
	speech := l.speech
	rec := &recorder{}
	local := localProvider("local")
	local.Transcribe = rec.transcribe
	register(t, speech, local)
	cloud := localProvider("cloud")
	cloud.Transcribe = rec.transcribe
	cloud.Info.Languages = []string{"auto", "fr"}
	register(t, speech, cloud)
	errorContains(t, speech.Configure(SpeechSelectionPatch{Language: str("it")}), "No registered speech provider supports language: it")
	if len(l.writes()) != 0 {
		t.Fatal(l.writes())
	}
	_, err := speech.Resolve(SpeechRequest{Audio: audio, Language: str("it")})
	errorContains(t, err, "No registered speech provider supports language: it")
	if rec.count() != 0 {
		t.Fatal("transcribed")
	}
	must(t, speech.Configure(SpeechSelectionPatch{Language: str("fr")}))
	spec, err := speech.Resolve(SpeechRequest{Audio: audio})
	must(t, err)
	if spec.Provider.Info.ID != "local" || spec.Language != "auto" {
		t.Fatalf("%+v", spec)
	}
	must(t, speech.Configure(SpeechSelectionPatch{ProviderID: str("cloud")}))
	spec, err = speech.Resolve(SpeechRequest{Audio: audio})
	must(t, err)
	if spec.Provider.Info.ID != "cloud" || spec.Language != "fr" {
		t.Fatalf("%+v", spec)
	}
	if got := l.writes(); !reflect.DeepEqual(got, []map[string]any{{"language": "fr"}, {"defaultProvider": "cloud"}}) {
		t.Fatal(got)
	}
}

// "requires the composition to choose its default provider"
func TestRequiresTheCompositionToChooseItsDefaultProvider(t *testing.T) {
	if _, err := Config.Parse(map[string]any{}); err == nil {
		t.Fatal("a missing default provider was accepted")
	}
	var resolved PluginConfig
	value, err := Config.Parse(map[string]any{"defaultProvider": "custom", "language": "auto"})
	must(t, err)
	must(t, schemastery.Decode(value, &resolved))
	if volatileString(resolved.DefaultProvider) != "custom" || volatileString(resolved.Language) != "auto" {
		t.Fatalf("%+v", resolved)
	}
}

// "ends observers when the service unloads after a persisted selection"
func TestEndsObserversWhenTheServiceUnloadsAfterAPersistedSelection(t *testing.T) {
	l := mounted(t, map[string]any{"defaultProvider": "local", "language": "auto"})
	register(t, l.speech, localProvider("local"))
	must(t, l.speech.Configure(SpeechSelectionPatch{Language: str("zh")}))
	stream := follow(l.speech, context.Background())
	first, _ := stream.next(t)
	if first.Selection.Language != "zh" {
		t.Fatalf("%+v", first.Selection)
	}
	must(t, l.entry.Fiber().Dispose())
	select {
	case _, ok := <-stream.items:
		if ok {
			t.Fatal("observer continued")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("observer did not end")
	}
}
