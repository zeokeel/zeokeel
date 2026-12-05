// Port of DSH packages/experimental/speech-to-text-sensevoice/tests/provider.spec.ts
// (activation stays lazy and rejects relative deployment paths) and
// tests/provider-queue.spec.ts (verified models accept bounded concurrent
// recordings while the managed worker starts).

package speechtotextsensevoice

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	speechtotext "github.com/zeokeel/zeokeel/packages/experimental/speech-to-text"
)

type providerHost struct {
	ctx    cordis.Context
	speech *speechtotext.SpeechToText
	spy    *spyRuntime
}

func providerHostOf(t *testing.T) *providerHost {
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	spy := &spyRuntime{}
	activate(t, ctx, spyPlugin{spy}, nil)
	activate(t, ctx, &speechtotext.Plugin{}, map[string]any{"defaultProvider": "sensevoice-local", "language": "auto"})
	speech, _ := cordis.Get(ctx, speechtotext.Key)
	return &providerHost{ctx: ctx, speech: speech, spy: spy}
}

func (h *providerHost) transcribe(audio []byte, language *string, signal context.Context) (speechtotext.Transcript, error) {
	spec, err := h.speech.Resolve(speechtotext.SpeechRequest{Audio: audio, Language: language})
	if err != nil {
		return speechtotext.Transcript{}, err
	}
	return h.speech.Transcribe(spec, signal)
}

func TestRegistersEachPrecisionLazilyAndJoinsInferenceBeforeWithdrawalCompletes(t *testing.T) {
	for _, precision := range []string{"int8", "fp32"} {
		t.Run(precision, func(t *testing.T) {
			root := t.TempDir()
			newMock(t, root)
			h := providerHostOf(t)
			settings := map[string]any{"dataRoot": root, "precision": precision}
			if precision == "fp32" {
				settings["modelOrigin"] = "https://private.example"
			}
			fiber := activate(t, h.ctx, Plugin{}, settings)
			if h.spy.count() != 0 {
				t.Fatal("spawned on activation")
			}
			providers := h.speech.ListProviders()
			if len(providers) != 1 || providers[0].ID != "sensevoice-local" || providers[0].Location != speechtotext.LocationHostLocal ||
				!reflect.DeepEqual(providers[0].Languages, []string{"auto", "zh", "en", "yue", "ja", "ko"}) {
				t.Fatalf("providers %+v", providers)
			}
			estimate := 1e9
			if precision == "fp32" {
				estimate = 2e9
			}
			if got := *providers[0].SetupEstimate; got != (speechtotext.SpeechSetupEstimate{RecommendedDiskBytes: estimate, ExpectedMemoryBytes: estimate, MinimumMinutes: 1, MaximumMinutes: 10}) {
				t.Fatalf("estimate %+v", got)
			}
			if name := providers[0].Name; name != "SenseVoiceSmall ("+strings.ToUpper(precision)+")" {
				t.Fatalf("name %s", name)
			}
			eventually(t, func() bool {
				return h.speech.Snapshot().Providers[0].Preparation.Phase == speechtotext.PhaseUnprepared &&
					h.speech.Snapshot().Providers[0].Preparation.Steps[0].Status == "complete"
			})
			_, err := h.transcribe(nil, nil, context.Background())
			expectError(t, err, "Prepare")
			// Go-only in form: DSH stubs the worker's transcribe; here the
			// protocol worker holds a real inference that withdrawal joins.
			must(t, h.speech.Prepare("sensevoice-local", speechtotext.SpeechPreparationOptions{}))
			eventually(t, func() bool { return h.speech.Snapshot().Providers[0].Preparation.Phase == speechtotext.PhaseReady })
			hold := "zh"
			transcript, err := h.transcribe([]byte{1, 2}, &hold, context.Background())
			if err != nil || transcript.Text != "zh" {
				t.Fatalf("%+v %v", transcript, err)
			}
			pending := background(func() (speechtotext.Transcript, error) {
				spec, err := h.speech.Resolve(speechtotext.SpeechRequest{Audio: []byte{1, 2}})
				if err != nil {
					return speechtotext.Transcript{}, err
				}
				spec.Language = "hold"
				return h.speech.Transcribe(spec, context.Background())
			})
			eventually(t, func() bool { return strings.Contains(requests(t, root), "hold") })
			must(t, fiber.Dispose())
			select {
			case <-pending.done:
			default:
				t.Fatal("withdrawal completed before the inference settled")
			}
			if _, err := pending.wait(t); err == nil {
				t.Fatal("held inference succeeded")
			}
			if got := h.speech.ListProviders(); len(got) != 0 {
				t.Fatalf("providers %+v", got)
			}
			if exited, err := h.spy.handle(0).WaitForExit(context.Background()); err != nil || !exited {
				t.Fatalf("exit %v %v", exited, err)
			}
		})
	}
}

func TestRefusesRelativeRuntimeModelAndCachePathsBeforeRegistration(t *testing.T) {
	cwd, _ := os.Getwd()
	for _, field := range []string{"dataRoot", "modelDirectory", "vadModelPath"} {
		c := config(t, map[string]any{"dataRoot": cwd, field: "relative"})
		expectError(t, Apply(cordis.Root(), c), "absolute")
	}
	if _, err := ParseConfig(map[string]any{"dataRoot": cwd, "threads": 0}); err == nil {
		t.Fatal("threads 0 accepted")
	}
}

func TestRejectsInvalidDownloadSourceConfiguration(t *testing.T) {
	cwd, _ := os.Getwd()
	for _, override := range []map[string]any{
		{"modelOrigins": []any{}}, {"modelOrigins": []any{"https://example.com/path"}}, {"modelOrigins": []any{"https://user:secret@example.com"}},
		{"modelOrigin": "file:///models"}, {"modelProbeTimeoutMs": 0}, {"modelProbeTimeoutMs": 2_147_483_648},
	} {
		raw := map[string]any{"dataRoot": cwd}
		for key, value := range override {
			raw[key] = value
		}
		if _, err := ParseConfig(raw); err == nil {
			t.Fatalf("%v accepted", override)
		}
	}
}

func TestQueuesRecordingsDuringStartupAndHonorsWaitingCancellation(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		t.Run(map[bool]string{false: "kept", true: "cancelled"}[cancelled], func(t *testing.T) {
			root := t.TempDir()
			mock := newMock(t, root)
			startupEntered, releaseStartup := make(chan struct{}), make(chan struct{})
			var enteredOnce, releaseOnce sync.Once
			release := func() { releaseOnce.Do(func() { close(releaseStartup) }) }
			gate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				enteredOnce.Do(func() { close(startupEntered) })
				<-releaseStartup
				_, _ = w.Write([]byte("ready"))
			}))
			t.Cleanup(gate.Close)
			t.Cleanup(release)
			paths := &RuntimePaths{Tokens: root, Model: root, Vad: root, Worker: []string{testBinary(t), gatedWorkerCommand, gate.URL}}
			mock.onInspect(func(PluginConfig, context.Context) (*RuntimePaths, error) { return paths, nil })
			h := providerHostOf(t)
			activate(t, h.ctx, Plugin{}, map[string]any{"dataRoot": root, "idleTimeoutMs": 0, "maxPending": 2})
			eventually(t, func() bool {
				providers := h.speech.Snapshot().Providers
				return len(providers) == 1 && providers[0].Preparation.Phase == speechtotext.PhaseStandby
			})
			zh, en := "zh", "en"
			first := background(func() (speechtotext.Transcript, error) { return h.transcribe([]byte{1, 2}, &zh, context.Background()) })
			<-startupEntered
			if phase := h.speech.Snapshot().Providers[0].Preparation.Phase; phase != speechtotext.PhaseWaking {
				t.Fatalf("phase %s", phase)
			}
			waiting, abort := context.WithCancelCause(context.Background())
			defer abort(nil)
			second := background(func() (speechtotext.Transcript, error) { return h.transcribe([]byte{3, 4}, &en, waiting) })
			// DSH checks `enqueue` was called twice; the registered
			// preparation owner is the worker, whose queue holds both.
			spec, err := h.speech.Resolve(speechtotext.SpeechRequest{Audio: []byte{3, 4}, Language: &en})
			must(t, err)
			worker := spec.Provider.Preparation.(*SenseVoiceWorker)
			eventually(t, func() bool { worker.mu.Lock(); defer worker.mu.Unlock(); return worker.pending == 2 })
			_, err = h.speech.Transcribe(spec, context.Background())
			expectError(t, err, "queue is full")
			if cancelled {
				abort(errors.New("waiting recording cancelled"))
			}
			release()
			transcript, err := first.wait(t)
			if err != nil || transcript.Text != "zh" {
				t.Fatalf("first %+v %v", transcript, err)
			}
			transcript, err = second.wait(t)
			if cancelled {
				expectError(t, err, "waiting recording cancelled")
			} else if err != nil || transcript.Text != "en" {
				t.Fatalf("second %+v %v", transcript, err)
			}
			want := "zh\nen\n"
			if cancelled {
				want = "zh\n"
			}
			data, _ := os.ReadFile(filepath.Join(root, "requests"))
			if string(data) != want || h.spy.count() != 1 || len(mock.prepared()) != 0 {
				t.Fatalf("requests %q spawns %d prepared %d", data, h.spy.count(), len(mock.prepared()))
			}
		})
	}
}
