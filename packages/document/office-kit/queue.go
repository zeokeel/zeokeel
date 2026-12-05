// Port of DSH packages/document/office-kit/src/queue.ts.
//
// Bounded source admission, shared content conversion, and caller-owned
// output delivery.

package officekit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sync"
)

// Operation kinds.
const (
	OperationPDF         = "pdf"
	OperationImages      = "images"
	OperationConvert     = "convert"
	OperationRecalculate = "recalculate"
)

// OfficeOperation is the engine operation applied to one admitted source; its
// JSON form distinguishes cached outputs. Kind is pdf | images | convert |
// recalculate; the other fields belong to the kinds DSH declares them on.
type OfficeOperation struct {
	Kind string `json:"kind"`
	// Renderer (images) is resolved before admission, so cached renderings
	// never cross backends.
	Renderer DocumentRenderer `json:"renderer,omitempty"`
	// Format (convert, recalculate).
	Format       string `json:"format,omitempty"`
	Pages        []int  `json:"pages,omitempty"`
	Sheet        string `json:"sheet,omitempty"`
	Range        string `json:"range,omitempty"`
	DPI          int    `json:"dpi,omitempty"`
	MaxImages    int    `json:"maxImages,omitempty"`
	MaxPixels    int64  `json:"maxPixels,omitempty"`
	MaxDimension int    `json:"maxDimension,omitempty"`
	MaxBytes     int64  `json:"maxBytes,omitempty"`
}

// Output kinds.
const (
	OutputPDF    = "pdf"
	OutputImages = "images"
	OutputFile   = "file"
)

// OfficeOperationOutput is the complete engine output for one operation kind:
// `pdf` (PDF), `images` (Images, PageCount, DPI), or `file` (Data, optional
// PageCount).
type OfficeOperationOutput struct {
	Kind         string
	PDF          []byte
	Images       []OfficeImage
	PageCount    *int
	DPI          int
	Data         []byte
	MissingFonts []string
}

// QueueRequest is one admitted operation on an authorized source.
type QueueRequest struct {
	Extension string
	Priority  OfficeKitPriority
	Source    OfficeKitSource
	Operation OfficeOperation
}

// QueueResult is caller-owned output with its converter-owned identity.
type QueueResult struct {
	OfficeOperationOutput
	CacheKey   OfficeKitKey
	Generation OfficeKitGeneration
}

// ConvertFunc executes one admitted conversion and settles after scratch
// cleanup.
type ConvertFunc func(bytes []byte, request QueueRequest, signal context.Context) (OfficeOperationOutput, error)

type queueResultOrError struct {
	result QueueResult
	err    error
}

type queueReader struct {
	job      *queueJob
	source   string
	priority OfficeKitPriority
	result   chan queueResultOrError
	settled  bool
}

type jobState int

const (
	jobQueued jobState = iota
	jobRunning
	jobFinished
)

type queueJob struct {
	request   QueueRequest
	operation string
	ctx       context.Context
	abort     context.CancelCauseFunc
	readers   map[*queueReader]struct{}
	sources   map[string]struct{}
	priority  OfficeKitPriority
	state     jobState
}

// orderedMap is a JS Map: insertion-ordered keys.
type orderedMap[K comparable, V any] struct {
	keys   []K
	values map[K]V
}

func newOrderedMap[K comparable, V any]() *orderedMap[K, V] {
	return &orderedMap[K, V]{values: map[K]V{}}
}

func (m *orderedMap[K, V]) get(key K) (V, bool) { v, ok := m.values[key]; return v, ok }
func (m *orderedMap[K, V]) size() int           { return len(m.keys) }

func (m *orderedMap[K, V]) set(key K, value V) {
	if _, ok := m.values[key]; !ok {
		m.keys = append(m.keys, key)
	}
	m.values[key] = value
}

func (m *orderedMap[K, V]) delete(key K) {
	if _, ok := m.values[key]; !ok {
		return
	}
	delete(m.values, key)
	for i, k := range m.keys {
		if k == key {
			m.keys = append(m.keys[:i], m.keys[i+1:]...)
			return
		}
	}
}

func (m *orderedMap[K, V]) clear() { m.keys = nil; m.values = map[K]V{} }

// outputBytes is the bytes a retained output occupies.
func outputBytes(output OfficeOperationOutput) int64 {
	switch output.Kind {
	case OutputPDF:
		return int64(len(output.PDF))
	case OutputFile:
		return int64(len(output.Data))
	default:
		var sum int64
		for _, image := range output.Images {
			sum += int64(len(image.PNG))
		}
		return sum
	}
}

func cloneBytes(data []byte) []byte {
	if data == nil {
		return nil
	}
	return append([]byte{}, data...)
}

// copyOutput is an independent copy of every byte array and list in an output.
func copyOutput(result QueueResult) QueueResult {
	out := result
	out.PDF = cloneBytes(result.PDF)
	out.Data = cloneBytes(result.Data)
	out.MissingFonts = append([]string{}, result.MissingFonts...)
	if result.Images != nil {
		out.Images = make([]OfficeImage, len(result.Images))
		for i, image := range result.Images {
			image.PNG = cloneBytes(image.PNG)
			out.Images[i] = image
		}
	}
	if result.PageCount != nil {
		count := *result.PageCount
		out.PageCount = &count
	}
	return out
}

// ConversionQueue: one converter generation owns every queued source,
// conversion, reader, and retained output.
type ConversionQueue struct {
	config     Config
	generation OfficeKitGeneration
	convert    ConvertFunc

	mu          sync.Mutex
	ready       *orderedMap[OfficeKitKey, QueueResult]
	aliases     *orderedMap[string, OfficeKitKey]
	sources     map[string]*queueJob
	digests     map[OfficeKitKey]*queueJob
	queue       []*queueJob
	tasks       sync.WaitGroup
	jobs        map[*queueJob]struct{}
	cachedBytes int64
	sourceBytes int64
	running     int
	background  int
	readers     int
	disposed    bool
}

// NewConversionQueue builds a queue over validated limits; generation
// prevents reuse after engine or font replacement.
func NewConversionQueue(config Config, generation OfficeKitGeneration, convert ConvertFunc) *ConversionQueue {
	return &ConversionQueue{
		config: config, generation: generation, convert: convert,
		ready: newOrderedMap[OfficeKitKey, QueueResult](), aliases: newOrderedMap[string, OfficeKitKey](),
		sources: map[string]*queueJob{}, digests: map[OfficeKitKey]*queueJob{}, jobs: map[*queueJob]struct{}{},
	}
}

func (q *ConversionQueue) busy() error {
	return NewOfficeKitError(CodeBusy, "The document converter has reached its admission limit.", nil)
}

func (q *ConversionQueue) unavailable() error {
	return NewOfficeKitError(CodeUnavailable, "The document converter is unavailable.", nil)
}

// Read admits metadata before loading source bytes and shares conversion
// across authorized readers. signal is this reader's cancellation; the final
// reader cancels shared work. It returns independent output bytes; busy or
// canceled readers fail without releasing active engine capacity early.
func (q *ConversionQueue) Read(request QueueRequest, signal context.Context) (QueueResult, error) {
	if err := signalErr(signal); err != nil {
		return QueueResult{}, err
	}
	q.mu.Lock()
	if q.disposed {
		q.mu.Unlock()
		return QueueResult{}, q.unavailable()
	}
	if request.Source.Bytes != nil && *request.Source.Bytes > q.config.MaxInputBytes {
		q.mu.Unlock()
		return QueueResult{}, NewOfficeKitError(CodeInputTooLarge, "The Office source exceeds maxInputBytes.", nil)
	}
	operationJSON, _ := json.Marshal(request.Operation)
	operation := string(operationJSON)
	sourceJSON, _ := json.Marshal([]any{request.Source.Key, request.Source.Version, request.Extension, operation})
	source := string(sourceJSON)
	if alias, ok := q.aliases.get(source); ok {
		if cached, ok := q.ready.get(alias); ok {
			q.ready.delete(cached.CacheKey)
			q.ready.set(cached.CacheKey, cached)
			q.aliases.delete(source)
			q.aliases.set(source, cached.CacheKey)
			q.mu.Unlock()
			return copyOutput(cached), nil
		}
	}
	readerLimit := q.config.MaxReaders
	if request.Priority == PriorityBackground {
		readerLimit--
	}
	if q.readers >= readerLimit || (request.Priority == PriorityBackground && q.config.MaxBackgroundConversions == 0) {
		q.mu.Unlock()
		return QueueResult{}, q.busy()
	}
	job := q.sources[source]
	if job == nil {
		if len(q.queue) >= q.config.MaxQueuedJobs {
			var obsolete *queueJob
			if request.Priority == PriorityForeground {
				for _, item := range q.queue {
					if item.priority == PriorityBackground {
						obsolete = item
						break
					}
				}
			}
			if obsolete == nil {
				q.mu.Unlock()
				return QueueResult{}, q.busy()
			}
			q.fail(obsolete, q.busy())
		}
		ctx, abort := context.WithCancelCause(context.Background())
		job = &queueJob{request: request, operation: operation, priority: request.Priority, ctx: ctx, abort: abort,
			readers: map[*queueReader]struct{}{}, sources: map[string]struct{}{source: {}}, state: jobQueued}
		q.sources[source] = job
		q.jobs[job] = struct{}{}
		q.queue = append(q.queue, job)
	}
	if request.Priority == PriorityForeground {
		job.priority = PriorityForeground
	}
	q.readers++
	reader := &queueReader{job: job, source: source, priority: request.Priority, result: make(chan queueResultOrError, 1)}
	job.readers[reader] = struct{}{}
	q.drain()
	q.mu.Unlock()

	var done <-chan struct{}
	if signal != nil {
		done = signal.Done()
	}
	select {
	case outcome := <-reader.result:
		return outcome.result, outcome.err
	case <-done:
		q.mu.Lock()
		if reader.settled {
			q.mu.Unlock()
			outcome := <-reader.result
			return outcome.result, outcome.err
		}
		reader.settled = true
		q.release(reader)
		if len(reader.job.readers) == 0 {
			q.cancel(reader.job)
		}
		// Cancellation or demotion can unblock queued background work.
		q.drain()
		q.mu.Unlock()
		return QueueResult{}, context.Cause(signal)
	}
}

// Dispose cancels all readers and waits until actual reads, conversions, and
// scratch cleanup finish.
func (q *ConversionQueue) Dispose() {
	q.mu.Lock()
	q.disposed = true
	for job := range q.jobs {
		q.fail(job, q.unavailable())
	}
	q.ready.clear()
	q.aliases.clear()
	q.cachedBytes = 0
	q.mu.Unlock()
	q.tasks.Wait()
}

// settle delivers an outcome to a reader still waiting (q.mu held).
func (r *queueReader) settle(outcome queueResultOrError) {
	if r.settled {
		return
	}
	r.settled = true
	r.result <- outcome
}

func (q *ConversionQueue) release(reader *queueReader) {
	job := reader.job
	delete(job.readers, reader)
	if job.state == jobQueued {
		job.priority = PriorityBackground
		for other := range job.readers {
			if other.priority == PriorityForeground {
				job.priority = PriorityForeground
				break
			}
		}
	}
	shared := false
	for other := range job.readers {
		if other.source == reader.source {
			shared = true
			break
		}
	}
	if !shared {
		delete(job.sources, reader.source)
		if q.sources[reader.source] == job {
			delete(q.sources, reader.source)
		}
	}
	q.readers--
}

func (q *ConversionQueue) cancel(job *queueJob) {
	job.abort(context.Canceled)
	if job.state == jobQueued {
		for i, item := range q.queue {
			if item == job {
				q.queue = append(q.queue[:i], q.queue[i+1:]...)
				break
			}
		}
		job.state = jobFinished
		delete(q.jobs, job)
	}
}

func (q *ConversionQueue) fail(job *queueJob, err error) {
	for reader := range job.readers {
		q.release(reader)
		reader.settle(queueResultOrError{err: err})
	}
	q.cancel(job)
}

func (q *ConversionQueue) reservation(job *queueJob) int64 {
	if job.request.Source.Bytes != nil {
		return max(1, *job.request.Source.Bytes)
	}
	return max(1, q.config.MaxInputBytes)
}

// drain starts eligible queued jobs (q.mu held).
func (q *ConversionQueue) drain() {
	for !q.disposed && q.running < q.config.MaxConcurrentConversions {
		backgroundLimit := min(q.config.MaxBackgroundConversions, max(1, q.config.MaxConcurrentConversions-1))
		eligible := func(job *queueJob) bool {
			return q.sourceBytes+q.reservation(job) <= q.config.MaxSourceBytes &&
				(job.priority == PriorityForeground || q.background < backgroundLimit)
		}
		foregroundWaiting := false
		for _, item := range q.queue {
			if item.priority == PriorityForeground {
				foregroundWaiting = true
				break
			}
		}
		var job *queueJob
		index := -1
		for i, item := range q.queue {
			if (!foregroundWaiting || item.priority == PriorityForeground) && eligible(item) {
				job, index = item, i
				break
			}
		}
		if job == nil {
			return
		}
		q.queue = append(q.queue[:index], q.queue[index+1:]...)
		job.state = jobRunning
		background := job.priority == PriorityBackground
		reserved := q.reservation(job)
		q.running++
		if background {
			q.background++
		}
		q.sourceBytes += reserved
		q.tasks.Add(1)
		go func() {
			defer q.tasks.Done()
			err := q.execute(job, reserved)
			q.mu.Lock()
			if err != nil {
				q.fail(job, err)
			}
			q.running--
			if background {
				q.background--
			}
			q.sourceBytes -= reserved
			job.state = jobFinished
			delete(q.jobs, job)
			q.drain()
			q.mu.Unlock()
		}()
	}
}

func (q *ConversionQueue) execute(job *queueJob, reserved int64) error {
	signal := job.ctx
	if err := signalErr(signal); err != nil {
		return err
	}
	input, err := job.request.Source.Read(signal, reserved)
	if err != nil {
		return err
	}
	if err := signalErr(signal); err != nil {
		return err
	}
	if input.Version != job.request.Source.Version {
		return NewOfficeKitError(CodeSourceChanged, "The source changed while waiting for conversion.", nil)
	}
	if int64(len(input.Bytes)) > reserved {
		return NewOfficeKitError(CodeInputTooLarge, "The source exceeds its reserved read capacity.", nil)
	}
	hash := sha256.New()
	hash.Write([]byte(job.request.Extension))
	hash.Write([]byte{0})
	hash.Write([]byte(job.operation))
	hash.Write([]byte{0})
	hash.Write(input.Bytes)
	key := OfficeKitKey(string(q.generation) + ":" + hex.EncodeToString(hash.Sum(nil)))
	q.mu.Lock()
	if cached, ok := q.ready.get(key); ok {
		q.ready.delete(key)
		q.ready.set(key, cached)
		q.finish(job, cached)
		q.mu.Unlock()
		return nil
	}
	if existing := q.digests[key]; existing != nil && existing.ctx.Err() == nil {
		if job.priority == PriorityForeground {
			existing.priority = PriorityForeground
		}
		for reader := range job.readers {
			reader.job = existing
			existing.readers[reader] = struct{}{}
		}
		job.readers = map[*queueReader]struct{}{}
		for source := range job.sources {
			existing.sources[source] = struct{}{}
			q.sources[source] = existing
		}
		job.sources = map[string]struct{}{}
		q.mu.Unlock()
		return nil
	}
	q.digests[key] = job
	q.mu.Unlock()
	converted, err := q.convert(input.Bytes, job.request, signal)
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.digests[key] == job {
		delete(q.digests, key)
	}
	if err != nil {
		return err
	}
	if err := signalErr(signal); err != nil {
		return err
	}
	result := QueueResult{OfficeOperationOutput: converted, CacheKey: key, Generation: q.generation}
	q.retain(result)
	q.finish(job, result)
	return nil
}

func (q *ConversionQueue) finish(job *queueJob, result QueueResult) {
	for source := range job.sources {
		delete(q.sources, source)
	}
	if _, ok := q.ready.get(result.CacheKey); ok {
		for source := range job.sources {
			q.aliases.delete(source)
			q.aliases.set(source, result.CacheKey)
			for q.aliases.size() > q.config.MaxSourceEntries {
				q.aliases.delete(q.aliases.keys[0])
			}
		}
	}
	for reader := range job.readers {
		q.release(reader)
		reader.settle(queueResultOrError{result: copyOutput(result)})
	}
}

func (q *ConversionQueue) retain(result QueueResult) {
	size := outputBytes(result.OfficeOperationOutput)
	if size > q.config.MaxCachedBytes {
		return
	}
	for q.ready.size() >= q.config.MaxCachedEntries || q.cachedBytes+size > q.config.MaxCachedBytes {
		key := q.ready.keys[0]
		oldest, _ := q.ready.get(key)
		q.ready.delete(key)
		q.cachedBytes -= outputBytes(oldest.OfficeOperationOutput)
		for _, source := range append([]string(nil), q.aliases.keys...) {
			if digest, _ := q.aliases.get(source); digest == key {
				q.aliases.delete(source)
			}
		}
	}
	q.ready.set(result.CacheKey, result)
	q.cachedBytes += size
}
