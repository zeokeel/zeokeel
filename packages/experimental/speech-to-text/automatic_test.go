// Port of DSH packages/experimental/speech-to-text/tests/automatic.spec.ts:
// automatic provider preference, readiness-driven routing, and the language
// rules.

package speechtotext

import (
	"context"
	"reflect"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// "rejects an automatic preference without an order and reserves the automatic id"
func TestRejectsAutomaticPreferenceWithoutAnOrder(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	for _, config := range []map[string]any{
		{"defaultProvider": "auto", "language": "auto"},
		{"defaultProvider": "local", "autoOrder": []any{"auto"}},
	} {
		fiber, err := root.Plugin(&Plugin{}, config)
		if err == nil {
			err = fiber.Error()
		}
		if err == nil {
			t.Fatalf("accepted %v", config)
		}
	}
	if _, err := New(root, PluginConfig{AutoOrder: []string{}}, ""); err != nil {
		t.Fatal(err)
	}
	speech, _, _ := plain(t, map[string]any{"defaultProvider": "local", "autoOrder": []any{"local"}})
	p, _ := provider("auto", []string{"auto"}, nil)
	_, err := speech.Register(p)
	errorContains(t, err, "reserved")
}

// "routes automatic selection to the first available provider and follows availability changes"
func TestRoutesAutomaticSelectionToTheFirstAvailableProvider(t *testing.T) {
	l := mounted(t, map[string]any{"defaultProvider": "auto", "autoOrder": []any{"cloud", "local"}, "language": "zh"})
	speech := l.speech
	if got := speech.Snapshot().Selection; got != (SpeechSelection{Mode: "auto", ProviderID: "cloud", Language: "auto"}) {
		t.Fatal(got)
	}
	cloudPrep := newPreparation(SpeechPreparationState{Phase: PhaseUnavailable, Reason: ReasonSignInRequired})
	localPrep := newPreparation(SpeechPreparationState{Phase: PhaseUnprepared})
	cloud, _ := provider("cloud", []string{"auto"}, cloudPrep)
	local, _ := provider("local", []string{"auto", "zh"}, localPrep)
	register(t, speech, cloud)
	if speech.Snapshot().Selection.ProviderID != "cloud" {
		t.Fatal(speech.Snapshot().Selection)
	}
	register(t, speech, local)
	stream := follow(speech, context.Background())
	t.Cleanup(stream.stop)
	first, _ := stream.next(t)
	if first.Selection.Mode != "auto" || first.Selection.ProviderID != "local" {
		t.Fatal(first.Selection)
	}
	spec, err := speech.Resolve(SpeechRequest{Audio: audio})
	must(t, err)
	if spec.Provider != local || spec.Language != "zh" {
		t.Fatalf("%+v", spec)
	}
	cloudPrep.set(SpeechPreparationState{Phase: PhaseReady})
	next, _ := stream.next(t)
	if next.Selection != (SpeechSelection{Mode: "auto", ProviderID: "cloud", Language: "zh"}) {
		t.Fatal(next.Selection)
	}
	spec, err = speech.Resolve(SpeechRequest{Audio: audio})
	must(t, err)
	if spec.Provider != cloud || spec.Language != "auto" || !reflect.DeepEqual(spec.Audio, audio) {
		t.Fatalf("%+v", spec)
	}
	spec, err = speech.Resolve(SpeechRequest{Audio: audio, ProviderID: local.Info.ID})
	must(t, err)
	if spec.Provider != local || spec.Language != "zh" {
		t.Fatalf("%+v", spec)
	}
	localPrep.set(SpeechPreparationState{Phase: PhaseUnavailable, Reason: ReasonSignInRequired})
	cloudPrep.set(SpeechPreparationState{Phase: PhaseUnavailable, Reason: ReasonSignInRequired})
	if speech.Snapshot().Selection.ProviderID != "cloud" {
		t.Fatal(speech.Snapshot().Selection)
	}
}

// "prefers a provider that records now over an earlier one that needs preparation, and skips failed ones"
func TestPrefersAProviderThatRecordsNow(t *testing.T) {
	l := mounted(t, map[string]any{"defaultProvider": "auto", "autoOrder": []any{"local", "cloud"}, "language": "auto"})
	speech := l.speech
	localPrep, cloudPrep := newPreparation(SpeechPreparationState{Phase: PhaseUnprepared}), newPreparation(SpeechPreparationState{Phase: PhaseReady})
	local, _ := provider("local", []string{"auto"}, localPrep)
	cloud, _ := provider("cloud", []string{"auto"}, cloudPrep)
	register(t, speech, local)
	register(t, speech, cloud)
	selected := func() string { return speech.Snapshot().Selection.ProviderID }
	if selected() != "cloud" {
		t.Fatal(selected())
	}
	cloudPrep.set(SpeechPreparationState{Phase: PhaseFailed, Message: "settings do not resolve"})
	if selected() != "local" {
		t.Fatal(selected())
	}
	localPrep.set(SpeechPreparationState{Phase: PhaseFailed, Message: "download failed"})
	if selected() != "local" {
		t.Fatal(selected())
	}
	for _, phase := range []string{PhaseStandby, PhaseWaking} {
		cloudPrep.set(SpeechPreparationState{Phase: phase})
		if selected() != "cloud" {
			t.Fatal(phase, selected())
		}
	}
}

// "saves any language some provider lists and gives each provider auto for hints it does not list"
func TestSavesAnyLanguageSomeProviderLists(t *testing.T) {
	l := mounted(t, map[string]any{"defaultProvider": "local", "autoOrder": []any{"cloud", "local"}, "language": "auto"})
	speech := l.speech
	cloud, cloudCalls := provider("cloud", []string{"auto", "zh", "es"}, nil)
	local, localCalls := provider("local", []string{"auto", "zh"}, nil)
	register(t, speech, cloud)
	register(t, speech, local)
	errorContains(t, speech.Configure(SpeechSelectionPatch{ProviderID: str("auto"), Language: str("fr")}), "No registered speech provider supports language: fr")
	must(t, speech.Configure(SpeechSelectionPatch{ProviderID: str("auto"), Language: str("es")}))
	if got := speech.Snapshot().Selection; got != (SpeechSelection{Mode: "auto", ProviderID: "cloud", Language: "es"}) {
		t.Fatal(got)
	}
	spec, err := speech.Resolve(SpeechRequest{Audio: audio})
	must(t, err)
	if spec.Provider != cloud || spec.Language != "es" {
		t.Fatalf("%+v", spec)
	}
	localSpec, err := speech.Resolve(SpeechRequest{Audio: audio, ProviderID: local.Info.ID})
	must(t, err)
	if localSpec.Provider != local || localSpec.Language != "auto" {
		t.Fatalf("%+v", localSpec)
	}
	_, err = speech.Resolve(SpeechRequest{Audio: audio, Language: str("fr")})
	errorContains(t, err, "No registered speech provider supports language: fr")
	_, err = speech.Transcribe(spec, context.Background())
	must(t, err)
	if got := cloudCalls.last(); got.Language != "es" || !reflect.DeepEqual(got.Audio, audio) {
		t.Fatalf("%+v", got)
	}
	_, err = speech.Transcribe(localSpec, context.Background())
	must(t, err)
	if got := localCalls.last(); got.Language != "auto" {
		t.Fatalf("%+v", got)
	}
	must(t, speech.Configure(SpeechSelectionPatch{ProviderID: str("local")}))
	if got := speech.Snapshot().Selection; got != (SpeechSelection{Mode: "explicit", ProviderID: "local", Language: "es"}) {
		t.Fatal(got)
	}
	if got := l.writes(); !reflect.DeepEqual(got, []map[string]any{{"defaultProvider": "auto", "language": "es"}, {"defaultProvider": "local"}}) {
		t.Fatal(got)
	}
}

// "treats a provider without preparation as ready to record"
func TestTreatsAProviderWithoutPreparationAsReady(t *testing.T) {
	l := mounted(t, map[string]any{"defaultProvider": "auto", "autoOrder": []any{"local", "plain"}, "language": "auto"})
	local, _ := provider("local", []string{"auto"}, newPreparation(SpeechPreparationState{Phase: PhaseUnprepared}))
	register(t, l.speech, local)
	plainProvider, _ := provider("plain", []string{"auto"}, nil)
	plainProvider.Info.Location = LocationHostLocal
	register(t, l.speech, plainProvider)
	if got := l.speech.Snapshot().Selection.ProviderID; got != "plain" {
		t.Fatal(got)
	}
}

// "falls back to automatic detection for a saved hint no registered provider lists"
func TestFallsBackToAutomaticDetectionForAnUnlistedSavedHint(t *testing.T) {
	l := mounted(t, map[string]any{"defaultProvider": "local", "autoOrder": []any{"local"}, "language": "es"})
	cloud, _ := provider("cloud", []string{"auto", "es"}, nil)
	local, _ := provider("local", []string{"auto", "zh"}, nil)
	removeCloud := register(t, l.speech, cloud)
	register(t, l.speech, local)
	if got := l.speech.Snapshot().Selection.Language; got != "es" {
		t.Fatal(got)
	}
	removeCloud()
	if got := l.speech.Snapshot().Selection; got != (SpeechSelection{Mode: "explicit", ProviderID: "local", Language: "auto"}) {
		t.Fatal(got)
	}
	spec, err := l.speech.Resolve(SpeechRequest{Audio: audio})
	must(t, err)
	if spec.Provider != local || spec.Language != "auto" {
		t.Fatalf("%+v", spec)
	}
}

// "requires every provider to accept automatic language detection"
func TestRequiresEveryProviderToAcceptAutomaticDetection(t *testing.T) {
	speech, _, _ := plain(t, map[string]any{"defaultProvider": "local", "autoOrder": []any{"local"}})
	p, _ := provider("local", []string{"zh"}, nil)
	_, err := speech.Register(p)
	errorContains(t, err, "must accept the language hint `auto`")
}

// "checks only registered automatic providers when saving the automatic preference"
func TestChecksOnlyRegisteredAutomaticProviders(t *testing.T) {
	l := mounted(t, map[string]any{"defaultProvider": "local", "autoOrder": []any{"cloud", "local"}, "language": "zh"})
	local, _ := provider("local", []string{"auto", "zh"}, nil)
	register(t, l.speech, local)
	must(t, l.speech.Configure(SpeechSelectionPatch{ProviderID: str("auto")}))
	if got := l.speech.Snapshot().Selection; got != (SpeechSelection{Mode: "auto", ProviderID: "local", Language: "zh"}) {
		t.Fatal(got)
	}
	if got := l.writes(); !reflect.DeepEqual(got, []map[string]any{{"defaultProvider": "auto"}}) {
		t.Fatal(got)
	}
}

// "fails explicitly when the live preference becomes automatic without an order"
func TestFailsWhenTheLivePreferenceBecomesAutomaticWithoutAnOrder(t *testing.T) {
	l := mounted(t, map[string]any{"defaultProvider": "local", "language": "auto"})
	local, _ := provider("local", []string{"auto"}, nil)
	register(t, l.speech, local)
	errorContains(t, l.speech.Configure(SpeechSelectionPatch{ProviderID: str("auto")}), "non-empty autoOrder")
	must(t, l.update(map[string]any{"defaultProvider": "auto"}))
	_, err := l.speech.Resolve(SpeechRequest{Audio: audio})
	errorContains(t, err, "non-empty autoOrder")
	spec, err := l.speech.Resolve(SpeechRequest{Audio: audio, ProviderID: "local"})
	must(t, err)
	if spec.Language != "auto" {
		t.Fatal(spec.Language)
	}
}
