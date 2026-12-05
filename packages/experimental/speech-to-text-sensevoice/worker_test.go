// Port of DSH packages/experimental/speech-to-text-sensevoice/tests/worker.spec.ts:
// local provider queueing, cancellation and process cleanup with real managed
// subprocesses (this test binary as the protocol worker).

package speechtotextsensevoice

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	speechtotext "github.com/zeokeel/zeokeel/packages/experimental/speech-to-text"
)

func background0() context.Context { return context.Background() }

func TestKeepsOneWorkerWarmAcrossRecordingsAndJoinsItsExitOnDisposal(t *testing.T) {
	f := fixture(t, nil, nil)
	if f.spy.count() != 0 {
		t.Fatal("spawned before preparation")
	}
	prepare(t, f.worker)
	for _, language := range []string{"zh", "en"} {
		transcript, err := dictate(f.worker, language, background0())
		if err != nil || transcript.Text != language {
			t.Fatalf("%s: %+v %v", language, transcript, err)
		}
	}
	if f.spy.count() != 1 {
		t.Fatalf("spawns %d", f.spy.count())
	}
	handle := f.spy.handle(0)
	must(t, f.worker.Dispose())
	if exited, err := handle.WaitForExit(context.Background()); err != nil || !exited {
		t.Fatalf("exit %v %v", exited, err)
	}
	_, err := dictate(f.worker, "en", background0())
	expectError(t, err, "disposed")
}

func TestPinsAManualSourceToOnePreparationWithoutChangingDeploymentDefaults(t *testing.T) {
	f := fixture(t, nil, nil)
	if !reflect.DeepEqual(f.worker.DownloadSources, []string{"https://huggingface.co", "https://hf-mirror.com"}) {
		t.Fatalf("sources %v", f.worker.DownloadSources)
	}
	must(t, f.worker.Prepare(speechtotext.SpeechPreparationOptions{DownloadSource: "https://hf-mirror.com"}))
	eventually(t, func() bool { return f.worker.phase() == speechtotext.PhaseReady })
	if prepared := f.mock.prepared(); len(prepared) != 1 || prepared[0].ModelOrigin != "https://hf-mirror.com" {
		t.Fatalf("prepared %+v", prepared)
	}
	if f.worker.config.ModelOrigin != "" {
		t.Fatal("deployment default changed")
	}
}

func TestRejectsUnadvertisedSourcesAndPreservesPrivateAndOfflineDeployments(t *testing.T) {
	f := fixture(t, nil, map[string]any{"modelOrigin": "https://private.example/"})
	if !reflect.DeepEqual(f.worker.DownloadSources, []string{"https://private.example"}) {
		t.Fatalf("sources %v", f.worker.DownloadSources)
	}
	expectError(t, f.worker.Prepare(speechtotext.SpeechPreparationOptions{DownloadSource: "https://hf-mirror.com"}), "unavailable")
	if len(f.mock.prepared()) != 0 {
		t.Fatal("prepared")
	}
	cwd, _ := os.Getwd()
	offline := fixture(t, f.mock, map[string]any{"modelDirectory": cwd, "vadModelPath": cwd})
	if len(offline.worker.DownloadSources) != 0 {
		t.Fatalf("offline sources %v", offline.worker.DownloadSources)
	}
	expectError(t, offline.worker.Prepare(speechtotext.SpeechPreparationOptions{DownloadSource: "https://huggingface.co"}), "unavailable")
}

// blockUntilAborted is a preparation that waits for cancellation.
func blockUntilAborted(entered chan<- struct{}, message string) func(cordis.Context, PluginConfig, context.Context, Reporter) (RuntimePaths, error) {
	return func(_ cordis.Context, _ PluginConfig, signal context.Context, _ Reporter) (RuntimePaths, error) {
		if entered != nil {
			close(entered)
		}
		<-signal.Done()
		return RuntimePaths{}, errors.New(message)
	}
}

func TestJoinsMatchingRequestsAndRefusesToChangeTheSourceOfActivePreparation(t *testing.T) {
	f := fixture(t, nil, nil)
	entered := make(chan struct{})
	f.mock.mu.Lock()
	f.mock.prepareResult = blockUntilAborted(entered, "preparation cancelled")
	f.mock.mu.Unlock()
	must(t, f.worker.Prepare(speechtotext.SpeechPreparationOptions{DownloadSource: "https://hf-mirror.com"}))
	<-entered
	must(t, f.worker.Prepare(speechtotext.SpeechPreparationOptions{DownloadSource: "https://hf-mirror.com"}))
	expectError(t, f.worker.Prepare(speechtotext.SpeechPreparationOptions{DownloadSource: "https://huggingface.co"}), "Cancel preparation")
	if len(f.mock.prepared()) != 1 {
		t.Fatalf("prepared %d", len(f.mock.prepared()))
	}
	must(t, f.worker.Cancel())
	if f.worker.phase() != speechtotext.PhaseCancelled {
		t.Fatalf("phase %s", f.worker.phase())
	}
}

// phases records every published phase.
type phases struct {
	mu   sync.Mutex
	seen []string
}

func observe(worker *SenseVoiceWorker) (*phases, func()) {
	p := &phases{}
	return p, worker.Subscribe(func() {
		phase := worker.Snapshot().Phase
		p.mu.Lock()
		p.seen = append(p.seen, phase)
		p.mu.Unlock()
	})
}

func (p *phases) contains(phase string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Contains(p.seen, phase)
}

func cachedPaths(t *testing.T, root string) *RuntimePaths {
	return &RuntimePaths{Tokens: root, Model: root, Vad: root, Worker: fixtureWorker(t)}
}

func TestWakesVerifiedCachesOnTheFirstRecordingWithoutPreparingThemAgain(t *testing.T) {
	f := fixture(t, nil, nil)
	// The first inspection settles only after the second request joins it,
	// as a DSH inspection settles after the synchronous calls.
	joined := make(chan struct{})
	paths := cachedPaths(t, f.root)
	f.mock.onInspect(func(PluginConfig, context.Context) (*RuntimePaths, error) { <-joined; return paths, nil })
	seen, _ := observe(f.worker)
	f.worker.Inspect()
	f.worker.Inspect()
	close(joined)
	eventually(t, func() bool { return f.worker.phase() == speechtotext.PhaseStandby })
	if f.mock.inspections() != 1 || f.spy.count() != 0 {
		t.Fatalf("inspections %d spawns %d", f.mock.inspections(), f.spy.count())
	}
	transcript, err := dictate(f.worker, "zh", background0())
	if err != nil || transcript.Text != "zh" {
		t.Fatalf("%+v %v", transcript, err)
	}
	if !seen.contains(speechtotext.PhaseWaking) || seen.contains(speechtotext.PhaseLoading) {
		t.Fatalf("phases %v", seen.seen)
	}
	if len(f.mock.prepared()) != 0 || f.spy.count() != 1 {
		t.Fatalf("prepared %d spawns %d", len(f.mock.prepared()), f.spy.count())
	}
}

func TestKeepsAbsentCachesUnpreparedAndReportsUnreadableCachesAsRetryableFailures(t *testing.T) {
	f := fixture(t, nil, nil)
	f.mock.inspectReturns(nil, nil)
	f.worker.Inspect()
	eventually(t, func() bool { return f.worker.Snapshot().Steps[0].Status == "complete" })
	if f.worker.phase() != speechtotext.PhaseUnprepared || f.spy.count() != 0 || len(f.mock.prepared()) != 0 {
		t.Fatalf("phase %s", f.worker.phase())
	}
	f.mock.inspectReturns(nil, errors.New("cache unreadable"))
	f.worker.Inspect()
	eventually(t, func() bool {
		s := f.worker.Snapshot()
		return s.Phase == speechtotext.PhaseFailed && s.Message == "cache unreadable"
	})
	must(t, f.worker.Prepare(speechtotext.SpeechPreparationOptions{}))
	eventually(t, func() bool { return f.worker.phase() == speechtotext.PhaseReady })
	if len(f.mock.prepared()) != 1 {
		t.Fatalf("prepared %d", len(f.mock.prepared()))
	}
}

func TestCancelsCacheInspectionAndJoinsItWithoutLateNotificationsWhenTheProviderUnloads(t *testing.T) {
	f := fixture(t, nil, nil)
	entered, released := make(chan struct{}), make(chan struct{})
	f.mock.onInspect(func(_ PluginConfig, signal context.Context) (*RuntimePaths, error) {
		close(entered)
		<-released
		if signal.Err() != nil {
			return nil, context.Cause(signal)
		}
		return nil, nil
	})
	var mu sync.Mutex
	changed := 0
	f.worker.Subscribe(func() { mu.Lock(); changed++; mu.Unlock() })
	f.worker.Inspect()
	<-entered
	cancelled := make(chan struct{})
	go func() { _ = f.worker.Cancel(); close(cancelled) }()
	eventually(t, func() bool { return f.worker.phase() == speechtotext.PhaseCancelling })
	disposed := make(chan struct{})
	go func() { _ = f.worker.Dispose(); close(disposed) }()
	eventually(t, func() bool { return f.worker.lifetime.Err() != nil })
	mu.Lock()
	notifications := changed
	mu.Unlock()
	select {
	case <-disposed:
		t.Fatal("disposal settled before the inspection")
	case <-time.After(20 * time.Millisecond):
	}
	close(released)
	<-cancelled
	<-disposed
	mu.Lock()
	defer mu.Unlock()
	if changed != notifications {
		t.Fatalf("late notifications %d → %d", notifications, changed)
	}
	if len(f.mock.prepared()) != 0 {
		t.Fatal("prepared")
	}
}

func TestCancelsActiveInferenceBeforeTheNextRecordingCanAcquireAFreshWorker(t *testing.T) {
	f := fixture(t, nil, nil)
	prepare(t, f.worker)
	cancelCtx, cancel := context.WithCancelCause(context.Background())
	first := background(func() (speechtotext.Transcript, error) { return dictate(f.worker, "hold", cancelCtx) })
	eventually(t, func() bool { return requests(t, f.root) == "hold\n" })
	next := background(func() (speechtotext.Transcript, error) { return dictate(f.worker, "en", background0()) })
	cancel(errors.New("cancel"))
	_, err := first.wait(t)
	expectError(t, err, "")
	transcript, err := next.wait(t)
	if err != nil || transcript.Text != "en" {
		t.Fatalf("%+v %v", transcript, err)
	}
	if f.spy.count() != 2 {
		t.Fatalf("spawns %d", f.spy.count())
	}
	if exited, err := f.spy.handle(0).WaitForExit(context.Background()); err != nil || !exited {
		t.Fatalf("exit %v %v", exited, err)
	}
}

func TestBoundsTheQueueAndNeverExecutesACancelledWaitingRecording(t *testing.T) {
	f := fixture(t, nil, map[string]any{"maxPending": 2})
	prepare(t, f.worker)
	active, abortActive := context.WithCancelCause(context.Background())
	waiting, abortWaiting := context.WithCancelCause(context.Background())
	first := background(func() (speechtotext.Transcript, error) { return dictate(f.worker, "hold", active) })
	eventually(t, func() bool { return requests(t, f.root) == "hold\n" })
	second := background(func() (speechtotext.Transcript, error) { return dictate(f.worker, "discard", waiting) })
	eventually(t, func() bool { f.worker.mu.Lock(); defer f.worker.mu.Unlock(); return f.worker.pending == 2 })
	_, err := dictate(f.worker, "full", background0())
	expectError(t, err, "queue is full")
	abortWaiting(errors.New("waiting cancelled"))
	abortActive(errors.New("active cancelled"))
	_, err = first.wait(t)
	expectError(t, err, "")
	_, err = second.wait(t)
	expectError(t, err, "waiting cancelled")
	if got := requests(t, f.root); got != "hold\n" {
		t.Fatalf("requests %q", got)
	}
}

func TestJoinsRunningAndWaitingRequestsWhenItsProviderIsDisposed(t *testing.T) {
	f := fixture(t, nil, nil)
	prepare(t, f.worker)
	first := background(func() (speechtotext.Transcript, error) { return dictate(f.worker, "hold", background0()) })
	eventually(t, func() bool { return requests(t, f.root) == "hold\n" })
	second := background(func() (speechtotext.Transcript, error) { return dictate(f.worker, "discard", background0()) })
	eventually(t, func() bool { f.worker.mu.Lock(); defer f.worker.mu.Unlock(); return f.worker.pending == 2 })
	must(t, f.worker.Dispose())
	_, err := first.wait(t)
	expectError(t, err, "")
	_, err = second.wait(t)
	expectError(t, err, "disposed")
	if got := requests(t, f.root); got != "hold\n" {
		t.Fatalf("requests %q", got)
	}
}

func TestStopsAnIdleWorkerAndReloadsItOnDemand(t *testing.T) {
	f := fixture(t, nil, map[string]any{"idleTimeoutMs": 25})
	prepare(t, f.worker)
	_, err := dictate(f.worker, "en", background0())
	must(t, err)
	first := f.spy.handle(0)
	_, _ = first.Done()
	transcript, err := dictate(f.worker, "zh", background0())
	if err != nil || transcript.Text != "zh" {
		t.Fatalf("%+v %v", transcript, err)
	}
	if f.spy.count() != 2 || len(f.mock.prepared()) != 1 {
		t.Fatalf("spawns %d prepared %d", f.spy.count(), len(f.mock.prepared()))
	}
}

func TestOwnsOnePreparationTaskAcrossRepeatedRequestsAndReportsWarmStandby(t *testing.T) {
	f := fixture(t, nil, map[string]any{"idleTimeoutMs": 100})
	seen, stop := observe(f.worker)
	if f.worker.phase() != speechtotext.PhaseUnprepared {
		t.Fatalf("phase %s", f.worker.phase())
	}
	must(t, f.worker.Prepare(speechtotext.SpeechPreparationOptions{}))
	must(t, f.worker.Prepare(speechtotext.SpeechPreparationOptions{}))
	eventually(t, func() bool { return f.worker.phase() == speechtotext.PhaseReady })
	must(t, f.worker.Prepare(speechtotext.SpeechPreparationOptions{}))
	if f.spy.count() != 1 {
		t.Fatalf("spawns %d", f.spy.count())
	}
	eventually(t, func() bool { return f.worker.phase() == speechtotext.PhaseStandby })
	must(t, f.worker.Prepare(speechtotext.SpeechPreparationOptions{}))
	eventually(t, func() bool { return f.worker.phase() == speechtotext.PhaseReady })
	if !seen.contains(speechtotext.PhaseWaking) || len(f.mock.prepared()) != 1 {
		t.Fatalf("phases %v prepared %d", seen.seen, len(f.mock.prepared()))
	}
	stop()
}

func TestCancelsHostPreparationRetainsRetryAdmissionAndExposesPreparationFailure(t *testing.T) {
	f := fixture(t, nil, nil)
	f.mock.onPrepare(blockUntilAborted(nil, "cancelled"))
	must(t, f.worker.Prepare(speechtotext.SpeechPreparationOptions{}))
	eventually(t, func() bool { return f.worker.phase() == speechtotext.PhaseChecking })
	must(t, f.worker.Cancel())
	if f.worker.phase() != speechtotext.PhaseCancelled {
		t.Fatalf("phase %s", f.worker.phase())
	}
	must(t, f.worker.Cancel())
	f.mock.prepareFails(errors.New("download unavailable"))
	must(t, f.worker.Prepare(speechtotext.SpeechPreparationOptions{}))
	eventually(t, func() bool {
		s := f.worker.Snapshot()
		return s.Phase == speechtotext.PhaseFailed && s.Message == "download unavailable"
	})
	must(t, f.worker.Prepare(speechtotext.SpeechPreparationOptions{}))
	eventually(t, func() bool { return f.worker.phase() == speechtotext.PhaseReady })
}

func TestRecoversAfterAProviderErrorOrUnexpectedWorkerExit(t *testing.T) {
	f := fixture(t, nil, nil)
	prepare(t, f.worker)
	_, err := dictate(f.worker, "error", background0())
	expectError(t, err, "provider failed")
	_, err = dictate(f.worker, "crash", background0())
	expectError(t, err, "")
	transcript, err := dictate(f.worker, "zh", background0())
	if err != nil || transcript.Text != "zh" {
		t.Fatalf("%+v %v", transcript, err)
	}
}

func TestPublishesSafeDownloadDiagnosticsAndClearsThemAfterASuccessfulRetry(t *testing.T) {
	f := fixture(t, nil, nil)
	download := speechtotext.SpeechDownloadFailure{Resource: "model.int8.onnx", Source: "https://mirror.example", Reason: "dns", Code: "ENOTFOUND"}
	f.mock.prepareFails(NewSpeechDownloadError(download, errors.New("private details")))
	must(t, f.worker.Prepare(speechtotext.SpeechPreparationOptions{}))
	eventually(t, func() bool {
		s := f.worker.Snapshot()
		return s.Phase == speechtotext.PhaseFailed && s.Download != nil && reflect.DeepEqual(*s.Download, download)
	})
	data, _ := json.Marshal(f.worker.Snapshot())
	if strings.Contains(string(data), "private details") {
		t.Fatalf("snapshot %s", data)
	}
	prepare(t, f.worker)
	if s := f.worker.Snapshot(); s.Phase != speechtotext.PhaseReady || s.Download != nil {
		t.Fatalf("snapshot %+v", s)
	}
}

func TestAppliesInferenceDeadlinesAndReportsRuntimePreparationFailure(t *testing.T) {
	f := fixture(t, nil, map[string]any{"inferenceTimeoutMs": 100})
	prepare(t, f.worker)
	_, err := dictate(f.worker, "hold", background0())
	expectError(t, err, "SPEECH_INFERENCE_TIMEOUT")
	fresh := fixture(t, f.mock, nil)
	f.mock.prepareFails(errors.New("runtime missing"))
	must(t, fresh.worker.Prepare(speechtotext.SpeechPreparationOptions{}))
	eventually(t, func() bool {
		s := fresh.worker.Snapshot()
		return s.Phase == speechtotext.PhaseFailed && s.Message == "runtime missing"
	})
	must(t, fresh.worker.Cancel())
	if fresh.worker.phase() != speechtotext.PhaseFailed {
		t.Fatalf("phase %s", fresh.worker.phase())
	}
	_, err = dictate(fresh.worker, "zh", background0())
	expectError(t, err, "Prepare")
}

func TestRetainsCompleteDownloadSnapshotsWhileThrottlingOnlyIntermediateNotifications(t *testing.T) {
	f := fixture(t, nil, map[string]any{"progressIntervalMs": 100})
	var clockMu sync.Mutex
	clock := 0.0
	previous := performanceNow
	performanceNow = func() float64 { clockMu.Lock(); defer clockMu.Unlock(); return clock }
	t.Cleanup(func() { performanceNow = previous })
	var mu sync.Mutex
	var updates []speechtotext.SpeechPreparationState
	f.worker.Subscribe(func() { s := f.worker.Snapshot(); mu.Lock(); updates = append(updates, s); mu.Unlock() })
	defaultPrepare := f.mock.prepareResult
	total := 10.0
	downloading := func(resource string, completed float64) speechtotext.SpeechPreparationState {
		return speechtotext.SpeechPreparationState{Phase: speechtotext.PhaseDownloading, Resource: resource, CompletedBytes: completed, TotalBytes: &total}
	}
	failures := make(chan string, 4)
	f.mock.onPrepare(func(ctx cordis.Context, config PluginConfig, signal context.Context, report Reporter) (RuntimePaths, error) {
		report(downloading("model", 0))
		report(downloading("model", 2))
		if s := f.worker.Snapshot(); s.Phase != speechtotext.PhaseDownloading || s.CompletedBytes != 2 {
			failures <- "snapshot did not retain the throttled progress"
		}
		mu.Lock()
		for _, update := range updates {
			if update.Phase == speechtotext.PhaseDownloading && update.CompletedBytes == 2 {
				failures <- "throttled progress notified"
			}
		}
		mu.Unlock()
		clockMu.Lock()
		clock = 101
		clockMu.Unlock()
		report(downloading("model", 5))
		report(downloading("model", 10))
		report(downloading("vad", 0))
		return defaultPrepare(ctx, config, signal, report)
	})
	must(t, f.worker.Prepare(speechtotext.SpeechPreparationOptions{}))
	eventually(t, func() bool { return f.worker.phase() == speechtotext.PhaseReady })
	close(failures)
	for failure := range failures {
		t.Fatal(failure)
	}
	mu.Lock()
	defer mu.Unlock()
	has := func(resource string, completed float64) bool {
		return slices.ContainsFunc(updates, func(s speechtotext.SpeechPreparationState) bool {
			return s.Phase == speechtotext.PhaseDownloading && s.Resource == resource && s.CompletedBytes == completed
		})
	}
	if !has("model", 10) || !has("vad", 0) {
		t.Fatalf("updates %+v", updates)
	}
}

func TestJoinsAWorkerThatExitsBeforeReadinessAndExposesRetryablePreparationErrors(t *testing.T) {
	f := fixture(t, nil, nil)
	f.mock.prepareReturns(RuntimePaths{Tokens: f.root, Model: f.root, Vad: f.root, Worker: []string{testBinary(t), exitWorkerCommand}})
	must(t, f.worker.Prepare(speechtotext.SpeechPreparationOptions{}))
	eventually(t, func() bool { return f.worker.phase() == speechtotext.PhaseFailed })
	if message := f.worker.Snapshot().Message; !strings.Contains(message, "Speech worker exited before readiness: Cannot find worker") {
		t.Fatalf("message %q", message)
	}
	if exited, err := f.spy.handle(0).WaitForExit(context.Background()); err != nil || !exited {
		t.Fatalf("exit %v %v", exited, err)
	}
	next := fixture(t, f.mock, nil)
	f.mock.prepareFails(errors.New("download interrupted"))
	must(t, next.worker.Prepare(speechtotext.SpeechPreparationOptions{}))
	eventually(t, func() bool {
		s := next.worker.Snapshot()
		return s.Phase == speechtotext.PhaseFailed && s.Message == "download interrupted"
	})
}

func TestReclaimsTheProcessRangeAfterAnUnexpectedIdleExitBeforeReplacingTheWorker(t *testing.T) {
	f := fixture(t, nil, nil)
	prepare(t, f.worker)
	_, err := dictate(f.worker, "en", background0())
	must(t, err)
	handle := f.spy.handle(0)
	handle.Terminate()
	eventually(t, func() bool { return f.worker.phase() == speechtotext.PhaseStandby })
	transcript, err := dictate(f.worker, "zh", background0())
	if err != nil || transcript.Text != "zh" {
		t.Fatalf("%+v %v", transcript, err)
	}
	if exited, err := handle.WaitForExit(context.Background()); err != nil || !exited {
		t.Fatalf("exit %v %v", exited, err)
	}
	if f.spy.count() != 2 {
		t.Fatalf("spawns %d", f.spy.count())
	}
}

func TestRetainsAWorkerWhoseIdleCleanupCannotObserveExitUntilThatRangeIsJoined(t *testing.T) {
	f := fixture(t, nil, map[string]any{"idleTimeoutMs": 100})
	prepare(t, f.worker)
	_, err := dictate(f.worker, "en", background0())
	must(t, err)
	handle := f.spy.handle(0)
	failure := errors.New("range observation failed")
	var mu sync.Mutex
	var warned []error
	previous := logWarn
	logWarn = func(_ cordis.Context, message string, err error) {
		if message == "Speech worker idle cleanup failed" {
			mu.Lock()
			warned = append(warned, err)
			mu.Unlock()
		}
	}
	t.Cleanup(func() { logWarn = previous })
	handle.failNextWait(failure)
	eventually(t, func() bool { mu.Lock(); defer mu.Unlock(); return len(warned) == 1 && warned[0] == failure })
	if _, err := dictate(f.worker, "zh", background0()); err != failure {
		t.Fatalf("got %v", err)
	}
	if f.spy.count() != 1 {
		t.Fatalf("spawns %d", f.spy.count())
	}
	transcript, err := dictate(f.worker, "zh", background0())
	if err != nil || transcript.Text != "zh" {
		t.Fatalf("%+v %v", transcript, err)
	}
	handle.mu.Lock()
	waits := append([]bool(nil), handle.waits...)
	handle.mu.Unlock()
	if len(waits) == 0 || !waits[len(waits)-1] || f.spy.count() != 2 {
		t.Fatalf("waits %v spawns %d", waits, f.spy.count())
	}
}

func stepStatuses(worker *SenseVoiceWorker) [][2]string {
	var out [][2]string
	for _, step := range worker.Snapshot().Steps {
		out = append(out, [2]string{step.Kind, step.Status})
	}
	return out
}

func stepOf(worker *SenseVoiceWorker, kind string) speechtotext.SpeechPreparationStep {
	for _, step := range worker.Snapshot().Steps {
		if step.Kind == kind {
			return step
		}
	}
	return speechtotext.SpeechPreparationStep{}
}

func TestRetainsCompletedPreparationStepsWhenCancellationSettlesTheActiveStep(t *testing.T) {
	f := fixture(t, nil, nil)
	entered := make(chan struct{})
	failures := make(chan string, 1)
	f.mock.onPrepare(func(_ cordis.Context, _ PluginConfig, signal context.Context, report Reporter) (RuntimePaths, error) {
		one := 1.0
		for _, step := range []string{"model", "vad"} {
			report(speechtotext.SpeechPreparationState{Phase: speechtotext.PhaseDownloading, Step: step, Resource: step, CompletedBytes: 1, TotalBytes: &one})
		}
		report(speechtotext.SpeechPreparationState{Phase: speechtotext.PhaseChecking, Step: "verify", StartedAt: now()})
		before := stepOf(f.worker, "verify").StartedAt
		time.Sleep(2 * time.Millisecond)
		report(speechtotext.SpeechPreparationState{Phase: speechtotext.PhaseChecking, Step: "verify", StartedAt: now()})
		if after := stepOf(f.worker, "verify").StartedAt; before == nil || after == nil || *after != *before {
			failures <- "verify restarted its clock"
		}
		close(entered)
		<-signal.Done()
		return RuntimePaths{}, errors.New("setup cancelled")
	})
	must(t, f.worker.Prepare(speechtotext.SpeechPreparationOptions{}))
	<-entered
	want := [][2]string{{"check", "complete"}, {"model", "complete"}, {"vad", "complete"}, {"verify", "running"}, {"load", "pending"}}
	if got := stepStatuses(f.worker); !reflect.DeepEqual(got, want) {
		t.Fatalf("steps %v", got)
	}
	must(t, f.worker.Cancel())
	select {
	case failure := <-failures:
		t.Fatal(failure)
	default:
	}
	if status := stepOf(f.worker, "verify").Status; status != "cancelled" {
		t.Fatalf("verify %s", status)
	}
	must(t, f.worker.Prepare(speechtotext.SpeechPreparationOptions{}))
	eventually(t, func() bool { return f.worker.phase() == speechtotext.PhaseReady })
	for _, step := range f.worker.Snapshot().Steps {
		if step.Status != "complete" {
			t.Fatalf("steps %v", stepStatuses(f.worker))
		}
	}
}

func TestOmitsPreparationStepsSuppliedByExplicitDeploymentPaths(t *testing.T) {
	cwd, _ := os.Getwd()
	f := fixture(t, nil, map[string]any{"modelDirectory": cwd, "vadModelPath": cwd})
	var kinds []string
	for _, step := range f.worker.Snapshot().Steps {
		kinds = append(kinds, step.Kind)
	}
	if !reflect.DeepEqual(kinds, []string{"check", "verify", "load"}) {
		t.Fatalf("kinds %v", kinds)
	}
	must(t, f.worker.Prepare(speechtotext.SpeechPreparationOptions{}))
	eventually(t, func() bool { return f.worker.phase() == speechtotext.PhaseReady })
}

func TestReturnsPreparedResourcesToStandbyWhenTheUserCancelsAnIdleWakeUp(t *testing.T) {
	f := fixture(t, nil, map[string]any{"idleTimeoutMs": 100})
	prepare(t, f.worker)
	_, err := dictate(f.worker, "en", background0())
	must(t, err)
	eventually(t, func() bool { return f.worker.phase() == speechtotext.PhaseStandby })
	cancelCtx, cancel := context.WithCancelCause(context.Background())
	unsubscribe := f.worker.Subscribe(func() {
		if f.worker.Snapshot().Phase == speechtotext.PhaseWaking {
			cancel(errors.New("recording cancelled"))
		}
	})
	_, err = dictate(f.worker, "zh", cancelCtx)
	expectError(t, err, "recording cancelled")
	if f.worker.phase() != speechtotext.PhaseStandby || stepOf(f.worker, "load").Status != "cancelled" {
		t.Fatalf("phase %s load %s", f.worker.phase(), stepOf(f.worker, "load").Status)
	}
	unsubscribe()
	transcript, err := dictate(f.worker, "zh", background0())
	if err != nil || transcript.Text != "zh" {
		t.Fatalf("%+v %v", transcript, err)
	}
}

func TestRequiresExplicitPreparationBeforeDirectTranscriptionWithoutStartingDownloads(t *testing.T) {
	f := fixture(t, nil, nil)
	_, err := dictate(f.worker, "zh", background0())
	expectError(t, err, "Prepare")
	if f.worker.phase() != speechtotext.PhaseUnprepared || len(f.mock.prepared()) != 0 || f.spy.count() != 0 {
		t.Fatalf("phase %s", f.worker.phase())
	}
}

func TestRechecksReadinessAfterAQueuedCacheInspectionWithoutImplicitlyDownloading(t *testing.T) {
	f := fixture(t, nil, nil)
	f.mock.inspectReturns(cachedPaths(t, f.root), nil)
	f.worker.Inspect()
	eventually(t, func() bool { return f.worker.phase() == speechtotext.PhaseStandby })
	f.mock.inspectReturns(nil, nil)
	f.worker.Inspect()
	_, err := dictate(f.worker, "zh", background0())
	expectError(t, err, "Prepare")
	if f.worker.phase() != speechtotext.PhaseUnprepared || len(f.mock.prepared()) != 0 || f.spy.count() != 0 {
		t.Fatalf("phase %s", f.worker.phase())
	}
}

func TestJoinsCancellationAtACommittedPhaseWithoutReplacingItsResult(t *testing.T) {
	for _, phase := range []string{speechtotext.PhaseReady, speechtotext.PhaseStandby, speechtotext.PhaseUnprepared, speechtotext.PhaseFailed} {
		t.Run(phase, func(t *testing.T) {
			f := fixture(t, nil, nil)
			cancellation := make(chan chan error, 1)
			unsubscribe := f.worker.Subscribe(func() {
				if f.worker.Snapshot().Phase == phase {
					result := make(chan error, 1)
					select {
					case cancellation <- result:
						// DSH `worker.cancel()` reads the task synchronously
						// inside the listener; the join runs alongside.
						f.worker.mu.Lock()
						task := f.worker.preparing
						f.worker.mu.Unlock()
						go func() {
							if task != nil {
								<-task.settled
							}
							result <- f.worker.Cancel()
						}()
					default:
					}
				}
			})
			defer unsubscribe()
			switch phase {
			case speechtotext.PhaseReady:
				must(t, f.worker.Prepare(speechtotext.SpeechPreparationOptions{}))
			case speechtotext.PhaseFailed:
				f.mock.inspectReturns(nil, errors.New("cache unavailable"))
				f.worker.Inspect()
			case speechtotext.PhaseStandby:
				f.mock.inspectReturns(cachedPaths(t, f.root), nil)
				f.worker.Inspect()
			default:
				f.mock.inspectReturns(nil, nil)
				f.worker.Inspect()
			}
			select {
			case result := <-cancellation:
				must(t, <-result)
			case <-time.After(10 * time.Second):
				t.Fatal("phase not reached")
			}
			if f.worker.phase() != phase {
				t.Fatalf("phase %s", f.worker.phase())
			}
			if phase == speechtotext.PhaseReady || phase == speechtotext.PhaseStandby {
				transcript, err := dictate(f.worker, "zh", background0())
				if err != nil || transcript.Text != "zh" || f.spy.count() != 1 {
					t.Fatalf("%+v %v spawns %d", transcript, err, f.spy.count())
				}
				return
			}
			_, err := dictate(f.worker, "zh", background0())
			expectError(t, err, "Prepare")
			if f.spy.count() != 0 {
				t.Fatal("spawned")
			}
			unsubscribe()
			prepare(t, f.worker)
		})
	}
}

func TestCancelsAQueuedPreparationBeforeAnyResourcesAreAcquired(t *testing.T) {
	f := fixture(t, nil, nil)
	// Hold the queue so the preparation is still waiting when it is
	// cancelled (DSH: the job starts only after the current microtask).
	f.worker.mu.Lock()
	gate := &link{done: make(chan struct{})}
	f.worker.tail = gate
	f.worker.mu.Unlock()
	must(t, f.worker.Prepare(speechtotext.SpeechPreparationOptions{}))
	cancelled := make(chan struct{})
	go func() { _ = f.worker.Cancel(); close(cancelled) }()
	eventually(t, func() bool { return f.worker.phase() == speechtotext.PhaseCancelling })
	close(gate.done)
	<-cancelled
	if f.worker.phase() != speechtotext.PhaseCancelled || len(f.mock.prepared()) != 0 || f.spy.count() != 0 {
		t.Fatalf("phase %s", f.worker.phase())
	}
}

func TestReusesALoadedWorkerOnlyAfterExplicitlyClassifiedInputRejection(t *testing.T) {
	f := fixture(t, nil, nil)
	prepare(t, f.worker)
	_, err := dictate(f.worker, "invalid-input", background0())
	expectError(t, err, "invalid input")
	if f.worker.phase() != speechtotext.PhaseReady {
		t.Fatalf("phase %s", f.worker.phase())
	}
	transcript, err := dictate(f.worker, "en", background0())
	if err != nil || transcript.Text != "en" || f.spy.count() != 1 {
		t.Fatalf("%+v %v", transcript, err)
	}
	_, err = dictate(f.worker, "error", background0())
	expectError(t, err, "provider failed")
	if f.worker.phase() != speechtotext.PhaseStandby {
		t.Fatalf("phase %s", f.worker.phase())
	}
	transcript, err = dictate(f.worker, "zh", background0())
	if err != nil || transcript.Text != "zh" || f.spy.count() != 2 {
		t.Fatalf("%+v %v spawns %d", transcript, err, f.spy.count())
	}
}

func TestLaunchesTheWorkerWithTheConfigurationAndRuntimePathsAsJSON(t *testing.T) {
	f := fixture(t, nil, nil)
	prepare(t, f.worker)
	f.spy.mu.Lock()
	spec := f.spy.specs[0]
	f.spy.mu.Unlock()
	var launch map[string]any
	must(t, json.Unmarshal([]byte(spec.Argv[len(spec.Argv)-1]), &launch))
	if launch["dataRoot"] != f.root || launch["model"] != f.root || launch["precision"] != "int8" || spec.Cwd != f.root {
		t.Fatalf("launch %v cwd %s", launch, spec.Cwd)
	}
	if token := spec.Env["DSH_SPEECH_TOKEN"]; token == nil || len(*token) != 64 || *spec.Env["ELECTRON_RUN_AS_NODE"] != "1" {
		t.Fatalf("env %v", spec.Env)
	}
	if _, err := os.Stat(filepath.Join(f.root)); err != nil {
		t.Fatal(err)
	}
}
