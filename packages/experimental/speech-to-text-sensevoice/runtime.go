// Port of DSH packages/experimental/speech-to-text-sensevoice/src/runtime.ts.
//
// Verified runtime assets and managed command execution for local
// transcription.

package speechtotextsensevoice

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	speechtotext "github.com/zeokeel/zeokeel/packages/experimental/speech-to-text"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

// Asset is a release-pinned downloadable file.
type Asset struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

// RuntimeLock is the pinned model release (`runtime/assets.json`).
type RuntimeLock struct {
	Models map[string]Asset `json:"models"`
	Tokens Asset            `json:"tokens"`
	Vad    Asset            `json:"vad"`
}

// RuntimePaths are the prepared model and process paths, private to the
// local provider.
type RuntimePaths struct {
	Model  string `json:"model"`
	Tokens string `json:"tokens"`
	Vad    string `json:"vad"`
	// Worker is the argv prefix launching the recognition process; the
	// launch JSON is appended. Empty means this build has no worker.
	Worker []string `json:"worker"`
}

//go:embed runtime/assets.json
var assetsJSON []byte

// readLock reads the pinned release; tests replace it.
var readLock = func() (RuntimeLock, error) {
	var lock RuntimeLock
	err := json.Unmarshal(assetsJSON, &lock)
	return lock, err
}

// hostPlatform is `${process.platform}-${process.arch}`; tests replace it.
var hostPlatform = func() string {
	platform := runtime.GOOS
	if platform == "windows" {
		platform = "win32"
	}
	arch := runtime.GOARCH
	if arch == "amd64" {
		arch = "x64"
	}
	return platform + "-" + arch
}

// workerCommand is the argv prefix of the recognition process. DSH launches
// `src/worker.ts`, which loads the sherpa-onnx Node-API binding; this build
// bundles no native recognizer, so it is empty and loading fails with
// errNativeRuntimeUnavailable. Tests substitute a protocol fixture.
var workerCommand = func() []string { return nil }

// errNativeRuntimeUnavailable is the load failure of a build without the
// native recognizer.
var errNativeRuntimeUnavailable = errors.New("Local speech inference is unavailable: this build does not bundle the sherpa-onnx native runtime")

// File operations; tests replace them to inject filesystem failures.
var (
	accessFile = func(path string) error { _, err := os.Stat(path); return err }
	renameFile = os.Rename
)

func matchesAsset(path string, asset Asset, signal context.Context) (bool, error) {
	if signal.Err() != nil {
		return false, context.Cause(signal)
	}
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("Speech asset is not a regular file: %s", path)
	}
	if info.Size() != asset.Bytes {
		return false, nil
	}
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	defer file.Close()
	digest := sha256.New()
	if _, err := io.Copy(digest, contextReader{signal, file}); err != nil {
		return false, err
	}
	return hex.EncodeToString(digest.Sum(nil)) == asset.SHA256, nil
}

// contextReader stops a read at cancellation (DSH stream `{ signal }`).
type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if r.ctx.Err() != nil {
		return 0, context.Cause(r.ctx)
	}
	return r.reader.Read(p)
}

type resolved struct {
	lock      RuntimeLock
	modelRoot string
	paths     RuntimePaths
}

func resolveRuntime(config PluginConfig) (resolved, error) {
	supported := []string{"darwin-arm64", "darwin-x64", "linux-arm64", "linux-x64", "win32-x64"}
	if platform := hostPlatform(); !slices.Contains(supported, platform) {
		return resolved{}, fmt.Errorf("Local speech is unavailable for %s", platform)
	}
	lock, err := readLock()
	if err != nil {
		return resolved{}, err
	}
	modelRoot := config.ModelDirectory
	if modelRoot == "" {
		modelRoot = filepath.Join(config.DataRoot, "models", "sensevoice-onnx")
	}
	vad := config.VadModelPath
	if vad == "" {
		vad = filepath.Join(config.DataRoot, "models", "silero", lock.Vad.Name)
	}
	paths := RuntimePaths{Model: filepath.Join(modelRoot, lock.Models[config.Precision].Name), Tokens: filepath.Join(modelRoot, lock.Tokens.Name),
		Vad: vad, Worker: workerCommand()}
	return resolved{lock: lock, modelRoot: modelRoot, paths: paths}, nil
}

func verifyRuntime(config PluginConfig, paths RuntimePaths, lock RuntimeLock, signal context.Context) (bool, error) {
	if signal.Err() != nil {
		return false, context.Cause(signal)
	}
	for _, path := range []string{paths.Model, paths.Tokens, paths.Vad} {
		if err := accessFile(path); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return false, nil
			}
			return false, err
		}
	}
	type pair struct {
		path  string
		asset Asset
	}
	var verified []pair
	if config.ModelDirectory == "" {
		verified = append(verified, pair{paths.Model, lock.Models[config.Precision]}, pair{paths.Tokens, lock.Tokens})
	}
	if config.VadModelPath == "" {
		verified = append(verified, pair{paths.Vad, lock.Vad})
	}
	for _, entry := range verified {
		ok, err := matchesAsset(entry.path, entry.asset, signal)
		if err != nil || !ok {
			return false, err
		}
	}
	if signal.Err() != nil {
		return false, context.Cause(signal)
	}
	return true, nil
}

// InspectRuntime inspects existing models without downloading, writing files
// or starting the worker: cached paths when all files exist and managed
// assets match their pinned size and hash; otherwise nil.
func InspectRuntime(config PluginConfig, signal context.Context) (*RuntimePaths, error) {
	r, err := resolveRuntime(config)
	if err != nil {
		return nil, err
	}
	ok, err := verifyRuntime(config, r.paths, r.lock, signal)
	if err != nil || !ok {
		return nil, err
	}
	return &r.paths, nil
}

// Reporter is the Host-owned progress publisher.
type Reporter func(state speechtotext.SpeechPreparationState)

func randomUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// origin is `new URL(value).origin`; it carries no credentials or query.
func origin(value string) string {
	u, err := url.Parse(value)
	if err != nil {
		return value
	}
	return u.Scheme + "://" + u.Host
}

// DownloadAsset downloads into a unique partial file, verifies, then
// publishes it atomically, returning the verified local file path; failures
// carry localized-UI diagnostics through SpeechDownloadError.
func DownloadAsset(asset Asset, root string, signal context.Context, report Reporter) (string, error) {
	if report == nil {
		report = func(speechtotext.SpeechPreparationState) {}
	}
	if signal.Err() != nil {
		return "", context.Cause(signal)
	}
	destination := filepath.Join(root, asset.Name)
	partial := destination + "." + randomUUID() + ".part"
	source := origin(asset.URL)
	path, err := func() (string, error) {
		if err := os.MkdirAll(root, 0o777); err != nil {
			return "", err
		}
		if ok, err := matchesAsset(destination, asset, signal); err != nil || ok {
			return destination, err
		}
		defer os.Remove(partial)
		request, err := http.NewRequestWithContext(signal, http.MethodGet, asset.URL, nil)
		if err != nil {
			return "", err
		}
		response, err := fetch(request)
		if err != nil {
			return "", err
		}
		if response.Body != nil {
			defer response.Body.Close()
		}
		if response.Request != nil && response.Request.URL != nil {
			source = origin(response.Request.URL.String())
		}
		if response.StatusCode < 200 || response.StatusCode > 299 || response.Body == nil || response.Body == http.NoBody {
			status := response.StatusCode
			return "", NewSpeechDownloadError(speechtotext.SpeechDownloadFailure{Resource: asset.Name, Source: source, Reason: "http", Status: &status}, nil)
		}
		digest := sha256.New()
		completedBytes := int64(0)
		publish := func() {
			total := float64(asset.Bytes)
			report(speechtotext.SpeechPreparationState{Phase: speechtotext.PhaseDownloading, Resource: asset.Name,
				CompletedBytes: float64(completedBytes), TotalBytes: &total})
		}
		publish()
		file, err := os.OpenFile(partial, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return "", err
		}
		copyErr := copyVerified(file, contextReader{signal, response.Body}, digest, &completedBytes, asset, source, publish)
		closeErr := file.Close()
		if copyErr != nil {
			return "", copyErr
		}
		if closeErr != nil {
			return "", closeErr
		}
		if completedBytes != asset.Bytes || hex.EncodeToString(digest.Sum(nil)) != asset.SHA256 {
			return "", NewSpeechDownloadError(speechtotext.SpeechDownloadFailure{Resource: asset.Name, Source: source, Reason: "integrity"}, nil)
		}
		if signal.Err() != nil {
			return "", context.Cause(signal)
		}
		if err := renameFile(partial, destination); err != nil {
			return "", err
		}
		return destination, nil
	}()
	if err == nil {
		return path, nil
	}
	expired := timeout.TimeoutOf(signal, "")
	if _, ok := asDownloadError(err); (signal.Err() != nil && expired == nil) || ok {
		if signal.Err() != nil && expired == nil {
			return "", context.Cause(signal)
		}
		return "", err
	}
	failure := speechtotext.SpeechDownloadFailure{Resource: asset.Name, Source: source}
	if expired != nil {
		failure.Reason = "timeout"
	} else {
		kind := ClassifyDownloadFailure(err)
		failure.Reason, failure.Code = kind.Reason, kind.Code
	}
	return "", NewSpeechDownloadError(failure, err)
}

// copyVerified streams the body to the partial file, hashing each chunk and
// failing integrity as soon as the pinned size is exceeded.
func copyVerified(file *os.File, body io.Reader, digest hash.Hash, completed *int64, asset Asset, source string, publish func()) error {
	buffer := make([]byte, 64*1024)
	for {
		n, err := body.Read(buffer)
		if n > 0 {
			*completed += int64(n)
			if *completed > asset.Bytes {
				return NewSpeechDownloadError(speechtotext.SpeechDownloadFailure{Resource: asset.Name, Source: source, Reason: "integrity"}, nil)
			}
			digest.Write(buffer[:n])
			publish()
			if _, werr := file.Write(buffer[:n]); werr != nil {
				return werr
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func now() float64 { return float64(time.Now().UnixMilli()) }

// PrepareRuntime resolves the bundled native runtime and prepares verified
// ONNX models on demand, returning verified model and worker paths.
func PrepareRuntime(_ cordis.Context, config PluginConfig, signal context.Context, report Reporter) (RuntimePaths, error) {
	if report == nil {
		report = func(speechtotext.SpeechPreparationState) {}
	}
	r, err := resolveRuntime(config)
	if err != nil {
		return RuntimePaths{}, err
	}
	download := func(asset Asset, root string, step speechtotext.SpeechPreparationStepKind) error {
		if ok, err := matchesAsset(filepath.Join(root, asset.Name), asset, signal); err != nil || ok {
			return err
		}
		urls, err := OrderModelSources(asset.URL, config.origins(), config.ModelProbeTimeoutMs, signal)
		if err != nil {
			return err
		}
		for index, target := range urls {
			pinned := asset
			pinned.URL = target
			_, err := DownloadAsset(pinned, root, signal, func(state speechtotext.SpeechPreparationState) {
				state.Step = step
				report(state)
			})
			if err == nil {
				return nil
			}
			failure, ok := asDownloadError(err)
			if signal.Err() != nil || !ok || failure.Download.Reason == "storage" || failure.Download.Reason == "unknown" || index == len(urls)-1 {
				return err
			}
		}
		return nil
	}
	if config.ModelDirectory == "" {
		report(speechtotext.SpeechPreparationState{Phase: speechtotext.PhaseChecking, Step: "model", StartedAt: now()})
		if err := download(r.lock.Models[config.Precision], r.modelRoot, "model"); err != nil {
			return RuntimePaths{}, err
		}
		if err := download(r.lock.Tokens, r.modelRoot, "model"); err != nil {
			return RuntimePaths{}, err
		}
	}
	if config.VadModelPath == "" {
		report(speechtotext.SpeechPreparationState{Phase: speechtotext.PhaseChecking, Step: "vad", StartedAt: now()})
		if err := download(r.lock.Vad, filepath.Join(config.DataRoot, "models", "silero"), "vad"); err != nil {
			return RuntimePaths{}, err
		}
	}
	report(speechtotext.SpeechPreparationState{Phase: speechtotext.PhaseChecking, Step: "verify", StartedAt: now()})
	ok, err := verifyRuntime(config, r.paths, r.lock, signal)
	if err != nil {
		return RuntimePaths{}, err
	}
	if !ok {
		return RuntimePaths{}, errors.New("Speech model verification failed: missing or corrupted model files")
	}
	return r.paths, nil
}
