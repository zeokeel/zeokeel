// Port of DSH packages/experimental/client-ui-forge/src/lenses.ts: the filter
// lenses registered on the forge panel host, the runs that classify one diff
// with one of them, and the kept results.

package clientuiforge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"

	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

// LensFiles is the files a lens kept, by path.
type LensFiles = map[string]ForgeLensKeep

// LensFailed is why a lens run produced no result.
type LensFailed struct {
	Message string
}

// Error is the message.
func (e *LensFailed) Error() string { return e.Message }

// Name is the JS error name.
func (e *LensFailed) Name() string { return "LensFailed" }

// LensWithdrawn is the reason a run stops when its lens's registration ends.
type LensWithdrawn struct {
	Message string
}

// Error is the message.
func (e *LensWithdrawn) Error() string { return e.Message }

// Name is the JS error name.
func (e *LensWithdrawn) Name() string { return "LensWithdrawn" }

// LensRegistration is one registered lens and the runs that use it.
type LensRegistration struct {
	// Lens is the lens as its plugin registered it.
	Lens ForgeLens
	// Lifetime aborts with a LensWithdrawn once the registration ends.
	Lifetime context.Context
	stop     context.CancelCauseFunc
	runs     *runSet
}

// runSet counts lens classifications a registration's disposer waits for.
type runSet struct {
	mu     sync.Mutex
	count  int
	closed bool
	idle   *sync.Cond
}

func (s *runSet) add() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.count++
	return true
}

func (s *runSet) done() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.count--
	if s.count == 0 && s.idle != nil {
		s.idle.Broadcast()
	}
}

func (s *runSet) closeAndWait() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	if s.idle == nil {
		s.idle = sync.NewCond(&s.mu)
	}
	for s.count > 0 {
		s.idle.Wait()
	}
}

// LensRegistry holds the lenses registered on one panel host.
type LensRegistry struct {
	mu       sync.Mutex
	entries  map[string]*LensRegistration
	order    []string
	listener func()
	closed   chan struct{}
	once     sync.Once
}

// NewLensRegistry builds an empty registry.
func NewLensRegistry() *LensRegistry {
	return &LensRegistry{entries: map[string]*LensRegistration{}, closed: make(chan struct{})}
}

// Add registers a lens and returns its disposer, which aborts the lens's
// running classifications and waits for them.
func (r *LensRegistry) Add(lens ForgeLens) (*LensRegistration, func() error, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, held := r.entries[lens.ID]; held {
		return nil, nil, fmt.Errorf("forge-panel: a lens %q is already registered", lens.ID)
	}
	lifetime, stop := context.WithCancelCause(context.Background())
	registration := &LensRegistration{Lens: lens, Lifetime: lifetime, stop: stop, runs: &runSet{}}
	r.entries[lens.ID] = registration
	r.order = append(r.order, lens.ID)
	r.changedLocked()
	return registration, func() error {
		r.mu.Lock()
		if held, ok := r.entries[lens.ID]; ok && held == registration {
			delete(r.entries, lens.ID)
			for index, id := range r.order {
				if id == lens.ID {
					r.order = append(r.order[:index:index], r.order[index+1:]...)
					break
				}
			}
		}
		r.changedLocked()
		r.mu.Unlock()
		stop(&LensWithdrawn{Message: fmt.Sprintf("the lens %q was unregistered", lens.ID)})
		registration.runs.closeAndWait()
		return nil
	}, nil
}

// Get finds a registered lens; nil while no lens holds the identity.
func (r *LensRegistry) Get(id string) *LensRegistration {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.entries[id]
}

// Registered is the list of registered lenses in registration order.
func (r *LensRegistry) Registered() []ForgeRegisteredLens {
	r.mu.Lock()
	defer r.mu.Unlock()
	lenses := make([]ForgeRegisteredLens, 0, len(r.order))
	for _, id := range r.order {
		if entry, ok := r.entries[id]; ok {
			lenses = append(lenses, ForgeRegisteredLens{ID: entry.Lens.ID, Version: entry.Lens.Version})
		}
	}
	return lenses
}

// Follow streams the registered lenses: the current list first, then the list
// after each change. The channel closes when signal aborts or the registry
// closes.
func (r *LensRegistry) Follow(signal context.Context) <-chan []ForgeRegisteredLens {
	stream := make(chan []ForgeRegisteredLens)
	wake := make(chan struct{}, 1)
	r.mu.Lock()
	r.listener = func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	r.mu.Unlock()
	go func() {
		defer close(stream)
		defer func() {
			r.mu.Lock()
			r.listener = nil
			r.mu.Unlock()
		}()
		for {
			select {
			case <-signal.Done():
				return
			case <-r.closed:
				return
			default:
			}
			select {
			case stream <- r.Registered():
			case <-signal.Done():
				return
			case <-r.closed:
				return
			}
			select {
			case <-wake:
			case <-signal.Done():
				return
			case <-r.closed:
				return
			}
		}
	}()
	return stream
}

// Close ends every follow stream.
func (r *LensRegistry) Close() {
	r.once.Do(func() { close(r.closed) })
}

func (r *LensRegistry) changedLocked() {
	if r.listener != nil {
		r.listener()
	}
}

// LensSubject is one diff a lens classifies, with the reader of its files' sides.
type LensSubject struct {
	Source ForgeLensSource
	Files  []ForgeLensFile
	// Read reads one side of a file of Files: the text, whether the side exists,
	// and the failure.
	Read func(side string, file ForgeLensFile, signal context.Context) (string, bool, error)
}

// LensLimits are the bounds of one lens run, from the panel's configuration.
type LensLimits struct {
	TimeoutMs      float64
	MaxReadBytes   int
	MaxResultBytes int
}

const lensTimeoutCode = "FORGE_LENS_TIMEOUT"

// RunLens classifies one diff with one lens.
func RunLens(
	caller context.Context, registration *LensRegistration, subject LensSubject, limits LensLimits,
	progress func(done, total int),
) (LensFiles, error) {
	fused, stopFused := context.WithCancel(caller)
	defer stopFused()
	go func() {
		select {
		case <-registration.Lifetime.Done():
			stopFused()
		case <-fused.Done():
		}
	}()
	operation, err := timeout.NewDeadline(fused, limits.TimeoutMs, lensTimeoutCode)
	if err != nil {
		return nil, err
	}
	defer operation.Dispose()
	byPath := map[string]ForgeLensFile{}
	for _, file := range subject.Files {
		byPath[file.Path] = file
	}
	read := 0
	overBudget := func() error {
		return &LensFailed{Message: fmt.Sprintf("the lens read more than maxLensReadBytes (%d bytes) of file text", limits.MaxReadBytes)}
	}
	input := ForgeLensInput{
		Source: subject.Source,
		Files:  subject.Files,
		Text: func(side, path string, inner context.Context) (string, bool, error) {
			file, known := byPath[path]
			if !known {
				return "", false, fmt.Errorf("forge-panel: %s is not a file of this diff", jsQuote(path))
			}
			if read > limits.MaxReadBytes {
				return "", false, overBudget()
			}
			readContext, stopRead := context.WithCancel(inner)
			defer stopRead()
			go func() {
				select {
				case <-operation.Signal.Done():
					stopRead()
				case <-readContext.Done():
				}
			}()
			text, exists, readErr := subject.Read(side, file, readContext)
			if readErr != nil {
				return "", false, readErr
			}
			if !exists {
				return "", false, nil
			}
			read += len(text)
			if read > limits.MaxReadBytes {
				return "", false, overBudget()
			}
			return text, true, nil
		},
		Progress: func(done, total int) {
			if operation.Signal.Err() == nil && progress != nil {
				progress(done, total)
			}
		},
	}
	if cause := operation.Signal.Err(); cause != nil {
		return nil, lensCause(caller, registration, operation, limits.TimeoutMs, cause)
	}
	type outcome struct {
		result ForgeLensResult
		err    error
	}
	finished := make(chan outcome, 1)
	if !registration.runs.add() {
		return nil, &LensFailed{Message: "the lens registration ended before the run started"}
	}
	go func() {
		defer registration.runs.done()
		result, classifyErr := registration.Lens.Classify(operation.Signal, input)
		finished <- outcome{result: result, err: classifyErr}
	}()
	var settled outcome
	select {
	case settled = <-finished:
	case <-operation.Signal.Done():
		settled = outcome{err: operation.Signal.Err()}
	}
	if settled.err != nil {
		return nil, lensCause(caller, registration, operation, limits.TimeoutMs, settled.err)
	}
	if read > limits.MaxReadBytes {
		return nil, overBudget()
	}
	files := LensFiles{}
	for path, keep := range settled.result.Files {
		if _, known := byPath[path]; known {
			files[path] = keep
		}
	}
	encoded, marshalErr := json.Marshal(files)
	if marshalErr == nil && len(encoded) > limits.MaxResultBytes {
		return nil, &LensFailed{Message: fmt.Sprintf("the lens result exceeds maxCachedLensBytes (%d bytes)", limits.MaxResultBytes)}
	}
	return files, nil
}

// lensCause maps a stopped run to DSH's error.
func lensCause(caller context.Context, registration *LensRegistration, operation *timeout.Deadline, timeoutMs float64, cause error) error {
	if caller.Err() != nil {
		return context.Cause(caller)
	}
	if registration.Lifetime.Err() != nil {
		return context.Cause(registration.Lifetime)
	}
	if timeout.TimeoutOf(operation.Signal, lensTimeoutCode) != nil {
		return &LensFailed{Message: fmt.Sprintf("the lens ran past lensTimeoutMs (%s ms)",
			strconv.FormatFloat(timeoutMs, 'f', -1, 64))}
	}
	var failed *LensFailed
	if errors.As(cause, &failed) {
		return failed
	}
	if cause == nil {
		cause = errors.New("the lens run stopped")
	}
	return &LensFailed{Message: "the lens failed: " + cause.Error()}
}

// LensFrames turns one run into frames: the latest progress whenever the lens
// reported some since the last frame, then the result. The error is delivered
// after the last progress frame.
func LensFrames(
	run func(progress func(done, total int)) (LensFiles, error),
) (<-chan ForgeLensFrame, <-chan error) {
	frames := make(chan ForgeLensFrame)
	failures := make(chan error, 1)
	go func() {
		defer close(frames)
		defer close(failures)
		type report struct{ done, total int }
		reports := make(chan report, 1)
		finished := make(chan struct{})
		var files LensFiles
		var runErr error
		go func() {
			defer close(finished)
			files, runErr = run(func(done, total int) {
				select {
				case reports <- report{done, total}:
				default:
					select {
					case <-reports:
					default:
					}
					select {
					case reports <- report{done, total}:
					default:
					}
				}
			})
		}()
		done := false
		for !done {
			select {
			case latest := <-reports:
				select {
				case <-finished:
					done = true
				default:
				}
				if !done {
					frames <- ForgeLensFrame{Kind: LensProgress, Done: latest.done, Total: latest.total}
				}
			case <-finished:
				done = true
			}
		}
		if runErr != nil {
			failures <- runErr
			return
		}
		frames <- ForgeLensFrame{Kind: LensResult, Files: files}
	}()
	return frames, failures
}

// LensCache keeps lens results for later requests, at most maxBytes of them as
// JSON, the least recently used dropped first.
type LensCache struct {
	mu       sync.Mutex
	maxBytes int
	entries  map[string]LensFiles
	order    []string
	bytes    int
}

// NewLensCache builds a cache bounded by the UTF-8 size of its results.
func NewLensCache(maxBytes int) *LensCache {
	return &LensCache{maxBytes: maxBytes, entries: map[string]LensFiles{}}
}

// Get reads a kept result, which becomes the most recently used.
func (c *LensCache) Get(key string) (LensFiles, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	files, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	c.touch(key)
	return files, true
}

// Set keeps a result no larger than maxBytes, replacing one under the same key
// and dropping the least recently used results until the rest fit.
func (c *LensCache) Set(key string, files LensFiles) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.remove(key)
	encoded, err := json.Marshal(files)
	bytes := len(encoded)
	if err != nil {
		bytes = 0
	}
	c.entries[key] = files
	c.order = append(c.order, key)
	c.bytes += bytes
	for c.bytes > c.maxBytes && len(c.order) > 0 {
		c.remove(c.order[0])
	}
}

func (c *LensCache) touch(key string) {
	for index, held := range c.order {
		if held == key {
			c.order = append(append(c.order[:index:index], c.order[index+1:]...), key)
			return
		}
	}
}

func (c *LensCache) remove(key string) {
	files, ok := c.entries[key]
	if !ok {
		return
	}
	encoded, _ := json.Marshal(files)
	delete(c.entries, key)
	c.bytes -= len(encoded)
	for index, held := range c.order {
		if held == key {
			c.order = append(c.order[:index:index], c.order[index+1:]...)
			return
		}
	}
}
