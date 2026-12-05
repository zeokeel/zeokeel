// Port of DSH packages/experimental/speech-to-text-sensevoice/src/recognizer.ts.
//
// One serial SenseVoice worker with request-owned cancellation and idle
// reclamation.

package speechtotextsensevoice

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	speechtotext "github.com/zeokeel/zeokeel/packages/experimental/speech-to-text"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

// Runtime preparation; tests replace them (DSH `vi.mock('../src/runtime.ts')`).
var (
	inspectRuntime = InspectRuntime
	prepareRuntime = PrepareRuntime
)

// performanceNow is DSH `performance.now()`; tests replace it.
var performanceNow = func() float64 { return float64(time.Since(processStart)) / float64(time.Millisecond) }

var processStart = time.Now()

// logWarn is DSH `ctx.logger.warn(message, error)`; tests replace it.
var logWarn = func(ctx cordis.Context, message string, err error) {
	ctx.Logger().Warn(fmt.Sprintf("%s: %v", message, err), nil)
}

// workerClient sends requests to the private loopback worker.
var workerClient = &http.Client{}

type worker struct {
	handle subprocess.Handle
	url    string
	token  string
	// closed is guarded by SenseVoiceWorker.mu.
	closed bool
}

// readyResult is the first settlement of a readiness wait.
type readyResult struct {
	port int
	err  error
}

// ReadReady reads one bounded worker readiness frame and rejects exit before
// readiness, returning the dynamically allocated loopback port. limit is the
// maximum readiness bytes; signal is the startup deadline or caller
// cancellation. Stdout keeps draining after readiness.
func ReadReady(handle subprocess.Handle, limit float64, signal context.Context) (int, error) {
	stdout := handle.Stdout()
	if stdout == nil {
		return 0, errors.New("Speech worker stdout is unavailable")
	}
	if signal.Err() != nil {
		return 0, context.Cause(signal)
	}
	results := make(chan readyResult, 1)
	settle := func(result readyResult) {
		select {
		case results <- result:
		default:
		}
	}
	var detached atomic.Bool
	go func() {
		var text []byte
		buffer := make([]byte, 4096)
		for {
			n, err := stdout.Read(buffer)
			if n > 0 && !detached.Load() {
				text = append(text, buffer[:n]...)
				if float64(len(text)) > limit {
					settle(readyResult{err: errors.New("Speech worker readiness exceeded its byte limit")})
					detached.Store(true)
				} else if end := bytes.IndexByte(text, '\n'); end >= 0 {
					port, parseErr := parseReady(text[:end])
					settle(readyResult{port: port, err: parseErr})
					detached.Store(true)
				}
			}
			if err != nil {
				if err != io.EOF && !detached.Load() {
					settle(readyResult{err: err})
				}
				return
			}
		}
	}()
	stopWatching := make(chan struct{})
	defer close(stopWatching)
	go func() {
		select {
		case <-handle.Settled():
			if _, err := handle.Done(); err != nil {
				settle(readyResult{err: err})
				return
			}
			stderr := "undefined"
			if reader := handle.Collected().Stderr; reader != nil {
				stderr = reader.ReadFromByte(0).Text
			}
			settle(readyResult{err: fmt.Errorf("Speech worker exited before readiness: %s", stderr)})
		case <-stopWatching:
		}
	}()
	defer detached.Store(true)
	select {
	case result := <-results:
		return result.port, result.err
	case <-signal.Done():
		return 0, context.Cause(signal)
	}
}

type invalidReadiness struct{ cause error }

func (e *invalidReadiness) Error() string { return "Invalid speech worker readiness" }
func (e *invalidReadiness) Unwrap() error { return e.cause }

// parseReady is the strict `{ port }` frame with an integer port in 1..65535.
func parseReady(line []byte) (int, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(line, &fields); err != nil {
		return 0, &invalidReadiness{err}
	}
	raw, ok := fields["port"]
	if !ok || len(fields) != 1 {
		return 0, &invalidReadiness{errors.New("readiness must be exactly { port }")}
	}
	var port float64
	if err := json.Unmarshal(raw, &port); err != nil {
		return 0, &invalidReadiness{err}
	}
	if port != math.Trunc(port) || port < 1 || port > 65535 {
		return 0, &invalidReadiness{fmt.Errorf("invalid port %v", port)}
	}
	return int(port), nil
}

// ReadTranscript decodes a bounded worker HTTP response; malformed worker
// output fails the request. limit is the maximum bytes retained before JSON
// parsing; marked input rejections fail with SpeechInputError.
func ReadTranscript(response *http.Response, limit float64) (speechtotext.Transcript, error) {
	if response.Body == nil || response.Body == http.NoBody {
		return speechtotext.Transcript{}, errors.New("Speech worker returned no response")
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, int64(limit)+1))
	if err != nil {
		return speechtotext.Transcript{}, err
	}
	if float64(len(data)) > limit {
		return speechtotext.Transcript{}, errors.New("Speech transcript exceeded its byte limit")
	}
	var value map[string]any
	if err := json.Unmarshal(data, &value); err != nil {
		return speechtotext.Transcript{}, err
	}
	if response.StatusCode < 200 || response.StatusCode > 299 {
		message, ok := value["error"].(string)
		code, hasCode := value["code"]
		if !ok || (hasCode && code != "invalid-input") {
			return speechtotext.Transcript{}, errors.New("Invalid speech worker failure")
		}
		if (response.StatusCode == 400 || response.StatusCode == 413) && hasCode {
			return speechtotext.Transcript{}, &SpeechInputError{Message: message}
		}
		return speechtotext.Transcript{}, errors.New(message)
	}
	text, textOK := value["text"].(string)
	audioSeconds, audioOK := value["audioSeconds"].(float64)
	inferenceSeconds, inferenceOK := value["inferenceSeconds"].(float64)
	if len(value) != 3 || !textOK || !audioOK || !inferenceOK || audioSeconds < 0 || inferenceSeconds < 0 {
		return speechtotext.Transcript{}, errors.New("Invalid speech worker transcript")
	}
	return speechtotext.Transcript{Text: text, AudioSeconds: audioSeconds, InferenceSeconds: inferenceSeconds}, nil
}

// link is one settlement of the serial queue (DSH `this.tail`); err is set
// only by a failed idle cleanup, which the next job inherits.
type link struct {
	done chan struct{}
	err  error
}

func settledLink() *link {
	l := &link{done: make(chan struct{})}
	close(l.done)
	return l
}

type preparationTask struct {
	signal         context.Context
	abort          context.CancelCauseFunc
	settled        chan struct{}
	completed      bool
	downloadSource string
}

// SenseVoiceWorker owns one worker across recordings and joins every accepted
// job on disposal.
type SenseVoiceWorker struct {
	ctx    cordis.Context
	config PluginConfig
	// DownloadSources are the configured origins available for explicit
	// downloads; offline deployments expose no choices.
	DownloadSources []string

	lifetime    context.Context
	endLifetime context.CancelCauseFunc

	mu             sync.Mutex
	worker         *worker
	tail           *link
	pending        int
	idle           *time.Timer
	runtime        *RuntimePaths
	state          speechtotext.SpeechPreparationState
	listeners      map[int]func()
	nextListener   int
	lastProgressAt float64
	preparing      *preparationTask
}

var _ speechtotext.SpeechPreparation = (*SenseVoiceWorker)(nil)

// NewSenseVoiceWorker builds the worker owner; it starts nothing.
func NewSenseVoiceWorker(ctx cordis.Context, config PluginConfig) *SenseVoiceWorker {
	w := &SenseVoiceWorker{ctx: ctx, config: config, tail: settledLink(), listeners: map[int]func(){}}
	w.lifetime, w.endLifetime = context.WithCancelCause(context.Background())
	w.DownloadSources = []string{}
	if config.ModelDirectory == "" || config.VadModelPath == "" {
		for _, configured := range config.origins() {
			if o := origin(configured); !slices.Contains(w.DownloadSources, o) {
				w.DownloadSources = append(w.DownloadSources, o)
			}
		}
	}
	kinds := []string{"check"}
	if config.ModelDirectory == "" {
		kinds = append(kinds, "model")
	}
	if config.VadModelPath == "" {
		kinds = append(kinds, "vad")
	}
	kinds = append(kinds, "verify", "load")
	steps := make([]speechtotext.SpeechPreparationStep, len(kinds))
	for index, kind := range kinds {
		steps[index] = speechtotext.SpeechPreparationStep{Kind: kind, Status: "pending"}
	}
	w.state = speechtotext.SpeechPreparationState{Phase: speechtotext.PhaseUnprepared, Steps: steps}
	return w
}

// Snapshot reads the current Host-owned preparation state.
func (w *SenseVoiceWorker) Snapshot() speechtotext.SpeechPreparationState {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.state
}

// Subscribe observes readiness and returns the subscription disposer.
func (w *SenseVoiceWorker) Subscribe(listener func()) func() {
	w.mu.Lock()
	defer w.mu.Unlock()
	id := w.nextListener
	w.nextListener++
	w.listeners[id] = listener
	return func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		delete(w.listeners, id)
	}
}

func epochMs() *float64 {
	value := now()
	return &value
}

func (w *SenseVoiceWorker) publish(state speechtotext.SpeechPreparationState) {
	w.mu.Lock()
	listeners := w.publishLocked(state)
	w.mu.Unlock()
	for _, listener := range listeners {
		listener()
	}
}

// publishLocked commits state and returns the listeners to notify; an
// intermediate download progress inside the throttle interval notifies none.
func (w *SenseVoiceWorker) publishLocked(state speechtotext.SpeechPreparationState) []func() {
	terminal := []string{speechtotext.PhaseReady, speechtotext.PhaseStandby, speechtotext.PhaseUnprepared, speechtotext.PhaseFailed, speechtotext.PhaseCancelled}
	if w.preparing != nil && slices.Contains(terminal, state.Phase) {
		w.preparing.completed = true
	}
	previous := w.state
	if state.Steps == nil {
		steps := make([]speechtotext.SpeechPreparationStep, len(previous.Steps))
		for index, item := range previous.Steps {
			switch {
			case state.Phase == speechtotext.PhaseReady:
				item.Status = "complete"
			case state.Step == "check" && item.Kind != "check":
				item = speechtotext.SpeechPreparationStep{Kind: item.Kind, Status: "pending"}
			case state.Step == item.Kind:
				if item.Status != "running" {
					item = speechtotext.SpeechPreparationStep{Kind: item.Kind, Status: "running", StartedAt: epochMs()}
				}
			case item.Status != "running":
			case state.Phase == speechtotext.PhaseStandby:
				item.Status = "cancelled"
			case state.Phase == speechtotext.PhaseFailed || state.Phase == speechtotext.PhaseCancelled:
				item.Status = state.Phase
			case state.Step != "":
				item.Status = "complete"
			}
			steps[index] = item
		}
		state.Steps = steps
	}
	w.state = state
	current := performanceNow()
	if state.Phase == speechtotext.PhaseDownloading && previous.Phase == speechtotext.PhaseDownloading && state.Resource == previous.Resource &&
		(state.TotalBytes == nil || state.CompletedBytes != *state.TotalBytes) && current-w.lastProgressAt < w.config.ProgressIntervalMs {
		return nil
	}
	w.lastProgressAt = current
	listeners := make([]func(), 0, len(w.listeners))
	ids := make([]int, 0, len(w.listeners))
	for id := range w.listeners {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		listeners = append(listeners, w.listeners[id])
	}
	return listeners
}

// Inspect inspects disk caches on activation; valid resources enter standby
// without starting a worker.
func (w *SenseVoiceWorker) Inspect() {
	_ = w.runPreparation(func(signal context.Context) error {
		inspection, err := timeout.NewDeadline(signal, w.config.PrepareTimeoutMs, "SPEECH_PREPARE_TIMEOUT")
		if err != nil {
			return err
		}
		defer inspection.Dispose()
		w.publish(speechtotext.SpeechPreparationState{Phase: speechtotext.PhaseChecking, Step: "check", StartedAt: now()})
		runtime, err := inspectRuntime(w.config, inspection.Signal)
		if err != nil {
			return err
		}
		if inspection.Signal.Err() != nil {
			return context.Cause(inspection.Signal)
		}
		w.mu.Lock()
		w.runtime = runtime
		previous := w.state.Steps
		w.mu.Unlock()
		phase := speechtotext.PhaseUnprepared
		if runtime != nil {
			phase = speechtotext.PhaseStandby
		}
		steps := make([]speechtotext.SpeechPreparationStep, len(previous))
		for index, item := range previous {
			status := "pending"
			if item.Kind == "check" || runtime != nil && item.Kind != "load" {
				status = "complete"
			}
			steps[index] = speechtotext.SpeechPreparationStep{Kind: item.Kind, Status: status}
		}
		w.publish(speechtotext.SpeechPreparationState{Phase: phase, Steps: steps})
		return nil
	}, "")
}

// Prepare starts or joins one Host-owned preparation task with a fixed
// download source: an omitted source uses deployment policy; a manual source
// must be advertised and disables fallback.
func (w *SenseVoiceWorker) Prepare(options speechtotext.SpeechPreparationOptions) error {
	source := options.DownloadSource
	if source != "" && !slices.Contains(w.DownloadSources, source) {
		return errors.New("Speech download source is unavailable")
	}
	config := w.config
	if source != "" {
		config.ModelOrigin = source
	}
	return w.runPreparation(func(signal context.Context) error {
		_, err := w.start(signal, config)
		return err
	}, source)
}

func (w *SenseVoiceWorker) runPreparation(run func(signal context.Context) error, downloadSource string) error {
	w.mu.Lock()
	if w.preparing != nil && w.preparing.downloadSource != downloadSource {
		w.mu.Unlock()
		return errors.New("Cancel preparation before changing its download source")
	}
	if w.preparing != nil || w.worker != nil {
		w.mu.Unlock()
		return nil
	}
	if w.lifetime.Err() != nil {
		w.mu.Unlock()
		return context.Cause(w.lifetime)
	}
	signal, abort := context.WithCancelCause(context.Background())
	task := &preparationTask{signal: signal, abort: abort, settled: make(chan struct{}), downloadSource: downloadSource}
	w.preparing = task
	w.mu.Unlock()
	admitted, err := w.admit(signal)
	go func() {
		defer abort(nil)
		if err == nil {
			err = admitted.run(run)
		}
		if err != nil && w.lifetime.Err() == nil {
			if signal.Err() != nil {
				w.publish(speechtotext.SpeechPreparationState{Phase: speechtotext.PhaseCancelled})
			} else {
				failed := speechtotext.SpeechPreparationState{Phase: speechtotext.PhaseFailed, Message: err.Error()}
				if download, ok := asDownloadError(err); ok {
					detail := download.Download
					failed.Download = &detail
				}
				w.publish(failed)
			}
		}
		w.mu.Lock()
		if w.preparing == task {
			w.preparing = nil
		}
		w.mu.Unlock()
		close(task.settled)
	}()
	return nil
}

// Cancel cancels unfinished preparation; completed readiness is retained. It
// returns after the queued or active work settles.
func (w *SenseVoiceWorker) Cancel() error {
	w.mu.Lock()
	task := w.preparing
	completed := task != nil && task.completed
	w.mu.Unlock()
	if task == nil {
		return nil
	}
	if !completed {
		w.publish(speechtotext.SpeechPreparationState{Phase: speechtotext.PhaseCancelling, StartedAt: now()})
		task.abort(errors.New("Speech preparation cancelled"))
	}
	<-task.settled
	return nil
}

// Transcribe queues one bounded recording; cancellation never leaves
// inference running after settlement. Verified resources accept recordings
// while the worker wakes; other preparation states reject without
// downloading. Cancelled waiting jobs never acquire the worker.
func (w *SenseVoiceWorker) Transcribe(input speechtotext.SpeechInput, signal context.Context) (speechtotext.Transcript, error) {
	admitted, err := w.admit(signal)
	if err != nil {
		return speechtotext.Transcript{}, err
	}
	var transcript speechtotext.Transcript
	err = admitted.run(func(combined context.Context) error {
		var runErr error
		transcript, runErr = w.execute(input, combined)
		return runErr
	})
	return transcript, err
}

// admission is one accepted job holding its place in the serial queue.
type admission struct {
	owner    *SenseVoiceWorker
	signal   context.Context
	combined context.Context
	release  func()
	previous *link
	self     *link
}

// aborted is the first abort of the caller signal or the provider lifetime.
func (a *admission) aborted() error {
	if a.signal.Err() != nil {
		return context.Cause(a.signal)
	}
	if a.owner.lifetime.Err() != nil {
		return context.Cause(a.owner.lifetime)
	}
	return nil
}

// admit accepts one job synchronously (DSH `enqueue` up to `this.pending++`).
func (w *SenseVoiceWorker) admit(signal context.Context) (*admission, error) {
	combined, cancel := context.WithCancelCause(signal)
	stop := context.AfterFunc(w.lifetime, func() { cancel(context.Cause(w.lifetime)) })
	release := func() { stop(); cancel(nil) }
	a := &admission{owner: w, signal: signal, combined: combined, release: release}
	if err := a.aborted(); err != nil {
		release()
		return nil, err
	}
	w.mu.Lock()
	if float64(w.pending) >= w.config.MaxPending {
		w.mu.Unlock()
		release()
		return nil, errors.New("Speech transcription queue is full")
	}
	if w.idle != nil {
		w.idle.Stop()
	}
	w.pending++
	a.previous = w.tail
	a.self = &link{done: make(chan struct{})}
	w.tail = a.self
	w.mu.Unlock()
	return a, nil
}

// run waits for the previous job, then runs unless aborted; the queue link
// settles after the pending count drops, arming idle reclamation.
func (a *admission) run(job func(signal context.Context) error) error {
	w := a.owner
	<-a.previous.done
	var err error
	switch {
	case a.previous.err != nil:
		err = a.previous.err
	default:
		if err = a.aborted(); err == nil {
			err = job(a.combined)
		}
	}
	a.release()
	w.mu.Lock()
	w.pending--
	if w.pending == 0 && w.lifetime.Err() == nil && w.config.IdleTimeoutMs > 0 {
		w.idle = time.AfterFunc(time.Duration(w.config.IdleTimeoutMs*float64(time.Millisecond)), w.reclaimIdle)
	}
	w.mu.Unlock()
	close(a.self.done)
	return err
}

// reclaimIdle appends worker cleanup to the queue.
func (w *SenseVoiceWorker) reclaimIdle() {
	w.mu.Lock()
	previous := w.tail
	self := &link{done: make(chan struct{})}
	w.tail = self
	w.mu.Unlock()
	go func() {
		<-previous.done
		if previous.err != nil {
			self.err = previous.err
		} else if err := w.stop(); err != nil {
			self.err = err
		}
		if self.err != nil {
			logWarn(w.ctx, "Speech worker idle cleanup failed", self.err)
		}
		close(self.done)
	}()
}

// launch is the worker's argv JSON: the configuration plus the runtime paths.
func launch(config PluginConfig, runtime RuntimePaths) (string, error) {
	var fields map[string]any
	data, err := json.Marshal(config)
	if err != nil {
		return "", err
	}
	if err := json.Unmarshal(data, &fields); err != nil {
		return "", err
	}
	fields["model"], fields["tokens"], fields["vad"], fields["worker"] = runtime.Model, runtime.Tokens, runtime.Vad, runtime.Worker
	data, err = json.Marshal(fields)
	return string(data), err
}

func (w *SenseVoiceWorker) start(signal context.Context, preparationConfig PluginConfig) (*worker, error) {
	w.mu.Lock()
	closed := w.worker != nil && w.worker.closed
	w.mu.Unlock()
	if closed {
		if err := w.stop(); err != nil {
			return nil, err
		}
	}
	w.mu.Lock()
	if w.worker != nil {
		current := w.worker
		w.mu.Unlock()
		return current, nil
	}
	runtime := w.runtime
	w.mu.Unlock()
	setup, err := timeout.NewDeadline(signal, w.config.PrepareTimeoutMs, "SPEECH_PREPARE_TIMEOUT")
	if err != nil {
		return nil, err
	}
	defer setup.Dispose()
	cached := runtime != nil
	if !cached {
		w.publish(speechtotext.SpeechPreparationState{Phase: speechtotext.PhaseChecking, Step: "check", StartedAt: now()})
		prepared, err := prepareRuntime(w.ctx, preparationConfig, setup.Signal, w.publish)
		if err != nil {
			return nil, err
		}
		runtime = &prepared
	}
	w.mu.Lock()
	w.runtime = runtime
	w.mu.Unlock()
	if setup.Signal.Err() != nil {
		return nil, context.Cause(setup.Signal)
	}
	phase := speechtotext.PhaseLoading
	if cached {
		phase = speechtotext.PhaseWaking
	}
	w.publish(speechtotext.SpeechPreparationState{Phase: phase, Step: "load", StartedAt: now()})
	if err := os.MkdirAll(w.config.DataRoot, 0o777); err != nil {
		return nil, err
	}
	if len(runtime.Worker) == 0 {
		return nil, errNativeRuntimeUnavailable
	}
	processes, err := cordis.Require(w.ctx, subprocess.Key)
	if err != nil {
		return nil, err
	}
	var secret [32]byte
	_, _ = rand.Read(secret[:])
	token := hex.EncodeToString(secret[:])
	payload, err := launch(w.config, *runtime)
	if err != nil {
		return nil, err
	}
	handle, err := processes.Spawn(subprocess.SpawnSpec{
		Argv: append(slices.Clone(runtime.Worker), payload), Cwd: w.config.DataRoot, GraceMs: w.config.GraceMs,
		Env:   map[string]*string{"DSH_SPEECH_TOKEN": subprocess.Str(token), "ELECTRON_RUN_AS_NODE": subprocess.Str("1")},
		Stdio: subprocess.Stdio{Stdin: subprocess.StdinMode{Kind: subprocess.StdinIgnore}, Stdout: subprocess.Pipe(), Stderr: subprocess.Collected(subprocess.Collect{MaxBytes: int64(w.config.MaxLogBytes)})},
	})
	if err != nil {
		return nil, err
	}
	port, err := ReadReady(handle, w.config.MaxLogBytes, setup.Signal)
	if err != nil {
		handle.Terminate()
		_, _ = handle.WaitForExit(context.Background())
		return nil, err
	}
	current := &worker{handle: handle, url: "http://127.0.0.1:" + strconv.Itoa(port), token: token}
	w.mu.Lock()
	w.worker = current
	w.mu.Unlock()
	w.publish(speechtotext.SpeechPreparationState{Phase: speechtotext.PhaseReady})
	go func() {
		<-handle.Settled()
		w.mu.Lock()
		if current.closed {
			w.mu.Unlock()
			return
		}
		current.closed = true
		w.mu.Unlock()
		w.publish(speechtotext.SpeechPreparationState{Phase: speechtotext.PhaseStandby})
	}()
	return current, nil
}

func (w *SenseVoiceWorker) execute(input speechtotext.SpeechInput, signal context.Context) (speechtotext.Transcript, error) {
	if phase := w.Snapshot().Phase; phase != speechtotext.PhaseReady && phase != speechtotext.PhaseStandby {
		return speechtotext.Transcript{}, errors.New("Prepare the local speech provider before recording")
	}
	transcript, err := func() (speechtotext.Transcript, error) {
		current, err := w.start(signal, w.config)
		if err != nil {
			return speechtotext.Transcript{}, err
		}
		call, err := timeout.NewDeadline(signal, w.config.InferenceTimeoutMs, "SPEECH_INFERENCE_TIMEOUT")
		if err != nil {
			return speechtotext.Transcript{}, err
		}
		defer call.Dispose()
		request, err := http.NewRequestWithContext(call.Signal, http.MethodPost,
			current.url+"/transcribe?language="+url.QueryEscape(input.Language), bytes.NewReader(input.Audio))
		if err != nil {
			return speechtotext.Transcript{}, err
		}
		request.Header.Set("authorization", "Bearer "+current.token)
		request.Header.Set("content-type", "audio/wav")
		response, err := workerClient.Do(request)
		if err != nil {
			if call.Signal.Err() != nil {
				return speechtotext.Transcript{}, context.Cause(call.Signal)
			}
			return speechtotext.Transcript{}, err
		}
		result, err := ReadTranscript(response, w.config.MaxResponseBytes)
		if call.Signal.Err() != nil {
			return speechtotext.Transcript{}, context.Cause(call.Signal)
		}
		return result, err
	}()
	if err == nil {
		return transcript, nil
	}
	var rejected *SpeechInputError
	if errors.As(err, &rejected) {
		return speechtotext.Transcript{}, err
	}
	if stopErr := w.stop(); stopErr != nil {
		return speechtotext.Transcript{}, stopErr
	}
	w.publish(speechtotext.SpeechPreparationState{Phase: speechtotext.PhaseStandby})
	return speechtotext.Transcript{}, err
}

// stop terminates the worker and joins its exit; a worker whose exit cannot
// be observed is retained, closed, for the next start to join again.
func (w *SenseVoiceWorker) stop() error {
	w.mu.Lock()
	current := w.worker
	if current == nil {
		w.mu.Unlock()
		return nil
	}
	current.closed = true
	w.mu.Unlock()
	current.handle.Terminate()
	if _, err := current.handle.WaitForExit(context.Background()); err != nil {
		return err
	}
	w.mu.Lock()
	if w.worker == current {
		w.worker = nil
	}
	w.mu.Unlock()
	w.publish(speechtotext.SpeechPreparationState{Phase: speechtotext.PhaseStandby})
	return nil
}

// Dispose stops the local recognizer; it returns after admission closes,
// queued jobs settle, and the managed worker exits.
func (w *SenseVoiceWorker) Dispose() error {
	w.mu.Lock()
	clear(w.listeners)
	w.mu.Unlock()
	w.endLifetime(errors.New("SenseVoice provider disposed"))
	w.mu.Lock()
	if w.idle != nil {
		w.idle.Stop()
	}
	tail := w.tail
	w.mu.Unlock()
	<-tail.done
	if err := w.stop(); err != nil {
		return err
	}
	if tail.err != nil {
		return tail.err
	}
	w.mu.Lock()
	task := w.preparing
	w.mu.Unlock()
	if task != nil {
		<-task.settled
	}
	return nil
}
