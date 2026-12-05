// Port of DSH packages/experimental/speech-to-text-sensevoice/tests/runtime.spec.ts:
// ONNX preparation reuses verified files and honors explicit offline
// deployments.

package speechtotextsensevoice

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	speechtotext "github.com/zeokeel/zeokeel/packages/experimental/speech-to-text"
)

var onnxBytes = []byte("pinned ONNX fixture")

func onnxAsset(name string) Asset {
	digest := sha256.Sum256(onnxBytes)
	return Asset{Name: name, URL: "https://huggingface.co/owner/model/resolve/revision/" + name, Bytes: int64(len(onnxBytes)), SHA256: hex.EncodeToString(digest[:])}
}

type fetchCall struct {
	url    string
	method string
}

// runtimeFetch records requests and answers through a replaceable reply.
type runtimeFetch struct {
	mu    sync.Mutex
	calls []fetchCall
	reply func(*http.Request) (*http.Response, error)
}

func (f *runtimeFetch) downloads() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, call := range f.calls {
		if call.method != http.MethodHead {
			out = append(out, call.url)
		}
	}
	return out
}

func (f *runtimeFetch) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *runtimeFetch) clear() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = nil
}

func (f *runtimeFetch) answer(reply func(*http.Request) (*http.Response, error)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reply = reply
}

// runtimeFixture pins a fake release and serves its bytes from every origin.
func runtimeFixture(t *testing.T) (string, *runtimeFetch) {
	root := t.TempDir()
	previousLock := readLock
	readLock = func() (RuntimeLock, error) {
		return RuntimeLock{Models: map[string]Asset{"int8": onnxAsset("model.int8.onnx"), "fp32": onnxAsset("model.onnx")},
			Tokens: onnxAsset("tokens.txt"), Vad: onnxAsset("silero_vad.onnx")}, nil
	}
	t.Cleanup(func() { readLock = previousLock })
	fetcher := &runtimeFetch{reply: func(request *http.Request) (*http.Response, error) { return ok(request, onnxBytes), nil }}
	stubFetch(t, func(request *http.Request) (*http.Response, error) {
		fetcher.mu.Lock()
		fetcher.calls = append(fetcher.calls, fetchCall{url: request.URL.String(), method: request.Method})
		reply := fetcher.reply
		fetcher.mu.Unlock()
		return reply(request)
	})
	return root, fetcher
}

func config(t *testing.T, raw map[string]any) PluginConfig {
	t.Helper()
	parsed, err := ParseConfig(raw)
	must(t, err)
	return parsed
}

func noContext() cordis.Context { return cordis.Context{} }

func prepareAll(t *testing.T, c PluginConfig) RuntimePaths {
	t.Helper()
	paths, err := PrepareRuntime(noContext(), c, context.Background(), nil)
	must(t, err)
	return paths
}

func TestRestoresVerifiedCachedModelsOnEveryProviderActivationWithoutDownloadsOrAWorker(t *testing.T) {
	root, fetcher := runtimeFixture(t)
	settings := map[string]any{"dataRoot": root}
	prepareAll(t, config(t, settings))
	fetcher.clear()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	spy := &spyRuntime{}
	activate(t, ctx, spyPlugin{spy}, nil)
	activate(t, ctx, &speechtotext.Plugin{}, map[string]any{"defaultProvider": "sensevoice-local", "language": "auto"})
	speech, _ := cordis.Get(ctx, speechtotext.Key)
	for activation := 0; activation < 2; activation++ {
		fiber := activate(t, ctx, Plugin{}, settings)
		eventually(t, func() bool {
			providers := speech.Snapshot().Providers
			return len(providers) == 1 && providers[0].Preparation.Phase == speechtotext.PhaseStandby
		})
		var steps [][2]string
		for _, step := range speech.Snapshot().Providers[0].Preparation.Steps {
			steps = append(steps, [2]string{step.Kind, step.Status})
		}
		want := [][2]string{{"check", "complete"}, {"model", "complete"}, {"vad", "complete"}, {"verify", "complete"}, {"load", "pending"}}
		if !reflect.DeepEqual(steps, want) || fetcher.count() != 0 || spy.count() != 0 {
			t.Fatalf("steps %v fetches %d spawns %d", steps, fetcher.count(), spy.count())
		}
		must(t, fiber.Dispose())
		if got := speech.Snapshot().Providers; len(got) != 0 {
			t.Fatalf("providers %v", got)
		}
	}
}

func TestRequiresPreparationForAMissingOrCorruptedCachedFile(t *testing.T) {
	for _, file := range []string{"model", "tokens", "vad"} {
		root, fetcher := runtimeFixture(t)
		c := config(t, map[string]any{"dataRoot": root})
		paths := prepareAll(t, c)
		fetcher.clear()
		inspected, err := InspectRuntime(c, context.Background())
		if err != nil || inspected == nil || !reflect.DeepEqual(*inspected, paths) {
			t.Fatalf("%s: %+v %v", file, inspected, err)
		}
		target := map[string]string{"model": paths.Model, "tokens": paths.Tokens, "vad": paths.Vad}[file]
		must(t, os.WriteFile(target, make([]byte, len(onnxBytes)), 0o600))
		if inspected, err := InspectRuntime(c, context.Background()); err != nil || inspected != nil {
			t.Fatalf("%s corrupted: %+v %v", file, inspected, err)
		}
		must(t, os.Remove(target))
		if inspected, err := InspectRuntime(c, context.Background()); err != nil || inspected != nil {
			t.Fatalf("%s missing: %+v %v", file, inspected, err)
		}
		if fetcher.count() != 0 {
			t.Fatal("fetched")
		}
	}
}

func TestInspectsAnEmptyCacheWithoutCreatingItAndRespectsPrecisionAndOfflinePaths(t *testing.T) {
	root, fetcher := runtimeFixture(t)
	missingRoot := filepath.Join(root, "absent")
	if inspected, err := InspectRuntime(config(t, map[string]any{"dataRoot": missingRoot}), context.Background()); err != nil || inspected != nil {
		t.Fatalf("%+v %v", inspected, err)
	}
	if _, err := os.Stat(missingRoot); err == nil {
		t.Fatal("cache created")
	}
	if fetcher.count() != 0 {
		t.Fatal("fetched")
	}
	c := config(t, map[string]any{"dataRoot": root})
	paths := prepareAll(t, c)
	if inspected, err := InspectRuntime(config(t, map[string]any{"dataRoot": root, "precision": "fp32"}), context.Background()); err != nil || inspected != nil {
		t.Fatalf("fp32 %+v %v", inspected, err)
	}
	offline := config(t, map[string]any{"dataRoot": root, "modelDirectory": filepath.Join(root, "models", "sensevoice-onnx"), "vadModelPath": paths.Vad})
	if inspected, err := InspectRuntime(offline, context.Background()); err != nil || inspected == nil || !reflect.DeepEqual(*inspected, paths) {
		t.Fatalf("offline %+v %v", inspected, err)
	}
}

func TestReportsFilesystemAccessErrorsInsteadOfTreatingUnreadableCachesAsAbsent(t *testing.T) {
	root, fetcher := runtimeFixture(t)
	failure := &CodedError{Code: "EACCES", Message: "cache is not readable"}
	previous := accessFile
	accessFile = func(string) error { return failure }
	t.Cleanup(func() { accessFile = previous })
	if _, err := InspectRuntime(config(t, map[string]any{"dataRoot": root}), context.Background()); err != failure {
		t.Fatalf("got %v", err)
	}
	if fetcher.count() != 0 {
		t.Fatal("fetched")
	}
}

func TestPreparesOnlyModelFilesOnEverySupportedPlatform(t *testing.T) {
	for _, target := range []string{"darwin-arm64", "darwin-x64", "linux-arm64", "linux-x64", "win32-x64"} {
		root, fetcher := runtimeFixture(t)
		previous := hostPlatform
		hostPlatform = func() string { return target }
		var mu sync.Mutex
		var reports []speechtotext.SpeechPreparationState
		c := config(t, map[string]any{"dataRoot": root, "modelOrigin": "https://mirror.example"})
		runtime, err := PrepareRuntime(noContext(), c, context.Background(), func(state speechtotext.SpeechPreparationState) {
			mu.Lock()
			reports = append(reports, state)
			mu.Unlock()
		})
		must(t, err)
		if data, _ := os.ReadFile(runtime.Model); !bytes.Equal(data, onnxBytes) || !strings.Contains(runtime.Tokens, "tokens.txt") || !strings.Contains(runtime.Vad, "silero_vad.onnx") {
			t.Fatalf("%s: %+v", target, runtime)
		}
		var stepsSeen, phasesSeen []string
		for _, state := range reports {
			stepsSeen = append(stepsSeen, state.Step)
			phasesSeen = append(phasesSeen, state.Phase)
		}
		for _, step := range []string{"model", "vad", "verify"} {
			if !slices.Contains(stepsSeen, step) {
				t.Fatalf("%s: steps %v", target, stepsSeen)
			}
		}
		if slices.Contains(phasesSeen, "installing") {
			t.Fatal("installing phase")
		}
		for _, call := range fetcher.downloads() {
			if !strings.HasPrefix(call, "https://mirror.example/") {
				t.Fatalf("%s: fetched %s", target, call)
			}
		}
		prepareAll(t, c)
		if fetcher.count() != 3 {
			t.Fatalf("%s: fetches %d", target, fetcher.count())
		}
		hostPlatform = previous
	}
}

func TestSelectsFP32ExplicitlyAndSkipsDownloadsForExistingModelPaths(t *testing.T) {
	root, fetcher := runtimeFixture(t)
	c := config(t, map[string]any{"dataRoot": root, "precision": "fp32"})
	runtime := prepareAll(t, c)
	if !strings.HasSuffix(runtime.Model, "model.onnx") {
		t.Fatalf("model %s", runtime.Model)
	}
	fetcher.clear()
	offline := prepareAll(t, config(t, map[string]any{"dataRoot": root, "precision": "fp32",
		"modelDirectory": filepath.Join(root, "models", "sensevoice-onnx"), "vadModelPath": runtime.Vad}))
	if !reflect.DeepEqual(offline, runtime) || fetcher.count() != 0 {
		t.Fatalf("offline %+v fetches %d", offline, fetcher.count())
	}
	must(t, os.Remove(runtime.Model))
	_, err := PrepareRuntime(noContext(), config(t, map[string]any{"dataRoot": root, "precision": "fp32", "modelDirectory": root, "vadModelPath": runtime.Vad}),
		context.Background(), nil)
	expectError(t, err, "")
}

func TestRejectsUnsupportedPlatformsInvalidModelPathsAndCancelledPreparation(t *testing.T) {
	root, _ := runtimeFixture(t)
	c := config(t, map[string]any{"dataRoot": root})
	previous := hostPlatform
	hostPlatform = func() string { return "win32-arm64" }
	_, err := PrepareRuntime(noContext(), c, context.Background(), nil)
	expectError(t, err, "unavailable")
	hostPlatform = previous
	must(t, os.MkdirAll(filepath.Join(root, "models", "sensevoice-onnx", "model.int8.onnx"), 0o755))
	_, err = PrepareRuntime(noContext(), c, context.Background(), nil)
	expectError(t, err, "")
	must(t, os.WriteFile(filepath.Join(root, "model.int8.onnx"), onnxBytes, 0o600))
	must(t, os.WriteFile(filepath.Join(root, "tokens.txt"), onnxBytes, 0o600))
	cancelled, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("cancelled"))
	_, err = PrepareRuntime(noContext(), config(t, map[string]any{"dataRoot": root, "modelDirectory": root, "vadModelPath": filepath.Join(root, "tokens.txt")}), cancelled, nil)
	expectError(t, err, "cancelled")
}

func TestRejectsCachedFilesChangedBeforeTheFinalVerificationStage(t *testing.T) {
	root, _ := runtimeFixture(t)
	_, err := PrepareRuntime(noContext(), config(t, map[string]any{"dataRoot": root}), context.Background(), func(state speechtotext.SpeechPreparationState) {
		if state.Step == "verify" {
			_ = os.WriteFile(filepath.Join(root, "models", "sensevoice-onnx", "model.int8.onnx"), []byte("changed"), 0o600)
		}
	})
	expectError(t, err, "verification failed")
}

func origins(calls []string) []string {
	var out []string
	for _, call := range calls {
		parsed, _ := url.Parse(call)
		out = append(out, parsed.Scheme+"://"+parsed.Host)
	}
	return out
}

func mirrorFirst(request *http.Request) (*http.Response, error) {
	if request.Method == http.MethodHead {
		status := 503
		if strings.HasPrefix(request.URL.String(), "https://hf-mirror.com/") {
			status = 200
		}
		return &http.Response{StatusCode: status, Body: http.NoBody, Request: request}, nil
	}
	return ok(request, onnxBytes), nil
}

func TestDownloadsMissingAssetsFromTheFirstResponsiveMirrorAndReusesVerifiedFilesWithoutProbes(t *testing.T) {
	root, fetcher := runtimeFixture(t)
	fetcher.answer(mirrorFirst)
	c := config(t, map[string]any{"dataRoot": root})
	prepareAll(t, c)
	var want []string
	for _, name := range []string{"model.int8.onnx", "tokens.txt", "silero_vad.onnx"} {
		want = append(want, "https://hf-mirror.com/owner/model/resolve/revision/"+name)
	}
	if got := fetcher.downloads(); !reflect.DeepEqual(got, want) {
		t.Fatalf("downloads %v", got)
	}
	fetcher.clear()
	prepareAll(t, c)
	if fetcher.count() != 0 {
		t.Fatal("fetched")
	}
}

func TestFallsBackAfterAFailureWithoutAcceptingUnverifiedBytes(t *testing.T) {
	for _, reason := range []string{"http", "network", "integrity"} {
		root, fetcher := runtimeFixture(t)
		fetcher.answer(func(request *http.Request) (*http.Response, error) {
			mirror := strings.HasPrefix(request.URL.String(), "https://hf-mirror.com/")
			if request.Method == http.MethodHead {
				return mirrorFirst(request)
			}
			if !mirror {
				return ok(request, onnxBytes), nil
			}
			switch reason {
			case "network":
				return nil, &url.Error{Op: "Get", URL: request.URL.String(), Err: errors.New("fetch failed")}
			case "http":
				return &http.Response{StatusCode: 503, Body: body([]byte("unavailable")), Request: request}, nil
			}
			return ok(request, []byte("corrupt")), nil
		})
		paths := prepareAll(t, config(t, map[string]any{"dataRoot": root}))
		if data, _ := os.ReadFile(paths.Model); !bytes.Equal(data, onnxBytes) {
			t.Fatalf("%s: model bytes", reason)
		}
		want := []string{"https://hf-mirror.com", "https://huggingface.co", "https://hf-mirror.com", "https://huggingface.co", "https://hf-mirror.com", "https://huggingface.co"}
		if got := origins(fetcher.downloads()); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: downloads %v", reason, got)
		}
	}
}

func TestDoesNotSwitchSourcesForALocalPublicationFailure(t *testing.T) {
	for _, code := range []string{"EACCES", "unclassified"} {
		root, fetcher := runtimeFixture(t)
		previous := renameFile
		failed := false
		renameFile = func(from, to string) error {
			if !failed {
				failed = true
				return &CodedError{Code: code, Message: "cannot publish"}
			}
			return previous(from, to)
		}
		_, err := PrepareRuntime(noContext(), config(t, map[string]any{"dataRoot": root}), context.Background(), nil)
		renameFile = previous
		want := "unknown"
		if code == "EACCES" {
			want = "storage"
		}
		if downloadReason(t, err).Download.Reason != want || len(fetcher.downloads()) != 1 {
			t.Fatalf("%s: %v downloads %d", code, err, len(fetcher.downloads()))
		}
	}
}

func TestDoesNotSwitchSourcesAfterCancellationDuringADownload(t *testing.T) {
	root, fetcher := runtimeFixture(t)
	signal, abort := context.WithCancelCause(context.Background())
	reason := errors.New("cancelled")
	fetcher.answer(func(request *http.Request) (*http.Response, error) {
		if request.Method == http.MethodHead {
			return &http.Response{StatusCode: 200, Body: http.NoBody, Request: request}, nil
		}
		abort(reason)
		return nil, reason
	})
	_, err := PrepareRuntime(noContext(), config(t, map[string]any{"dataRoot": root}), signal, nil)
	if err != reason || len(fetcher.downloads()) != 1 {
		t.Fatalf("got %v downloads %d", err, len(fetcher.downloads()))
	}
}

func TestReportsTheFinalSourceWhenEveryDownloadFails(t *testing.T) {
	root, fetcher := runtimeFixture(t)
	fetcher.answer(func(request *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 503, Body: http.NoBody, Request: request}, nil
	})
	_, err := PrepareRuntime(noContext(), config(t, map[string]any{"dataRoot": root}), context.Background(), nil)
	failure := downloadReason(t, err)
	if failure.Download.Source != "https://hf-mirror.com" || failure.Download.Reason != "http" || *failure.Download.Status != 503 {
		t.Fatalf("download %+v", failure.Download)
	}
	if len(fetcher.downloads()) != 2 {
		t.Fatalf("downloads %d", len(fetcher.downloads()))
	}
}
