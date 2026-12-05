// Port of DSH packages/jobs/jobs-local/src/index.ts.
//
// Process-local provider for the background-job capability seam
// (`ctx.jobs`). It keeps every job — lifecycle state, the bounded output
// ring, and the model cursor — in memory and hands out fresh projections and
// chunk copies, never live state.
//
// Registrations outlive producer and controller fibers. Agent or service
// disposal cancels live work and awaits compliant producers; a throwing
// teardown cancel force-fails only the record and reports a possible orphan.

package jobslocal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/jobs/jobs"
	"github.com/zeokeel/zeokeel/packages/util/crypto"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// TASK_WAIT_TIMEOUT is the timeout code that distinguishes a bounded wait
// from caller cancellation.
const TASK_WAIT_TIMEOUT = "TASK_WAIT_TIMEOUT"

const (
	// defaultMaxConcurrentJobsPerOwner is the default maximum number of
	// active jobs in one exact-owner bucket.
	defaultMaxConcurrentJobsPerOwner = 10
	// defaultRetainBytes is the default live ring retention per job.
	defaultRetainBytes = 256 * 1024
	// defaultSettledRetainBytes is the default ring retention kept after
	// settlement.
	defaultSettledRetainBytes = 16 * 1024
	// defaultPumpPollMs is the default poll interval for pull sources.
	defaultPumpPollMs = 150
	// maxSafeInteger is JavaScript Number.MAX_SAFE_INTEGER.
	maxSafeInteger = 1<<53 - 1
)

// Config is the process-local job registry configuration (decoded after the
// schema filled the defaults).
type Config struct {
	// MaxConcurrentJobsPerOwner is the maximum `running` plus `stopping` jobs
	// per exact owner or in the shared unowned bucket.
	MaxConcurrentJobsPerOwner int64 `json:"maxConcurrentJobsPerOwner"`
	// RetainBytes is the live ring retention per job in UTF-8 bytes.
	RetainBytes int64 `json:"retainBytes"`
	// SettledRetainBytes is the ring retention kept after a job settles.
	// Settlement keeps every byte the model cursor has not consumed on top of
	// this cap; the first terminal model read then trims to it.
	SettledRetainBytes int64 `json:"settledRetainBytes"`
	// PumpPollMs is the poll interval for a job's pull sources.
	PumpPollMs float64 `json:"pumpPollMs"`
}

func positiveInteger(def float64) *schemastery.Schema {
	return schemastery.Number().Step(1).Min(1).Max(maxSafeInteger).Default(def)
}

// ConfigSchema is DSH `LocalJobRegistry.Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("maxConcurrentJobsPerOwner", positiveInteger(defaultMaxConcurrentJobsPerOwner)),
	schemastery.Field("retainBytes", positiveInteger(defaultRetainBytes)),
	schemastery.Field("settledRetainBytes", positiveInteger(defaultSettledRetainBytes)),
	schemastery.Field("pumpPollMs", positiveInteger(defaultPumpPollMs)),
)

// producerState is the producer-written state shared between the JobHandle
// and the registered record: the starter call writes through it before the
// commit, the same object serves the job for its whole life afterwards.
type producerState struct {
	// progress is the live progress line until settlement clears it.
	progress *string
	// job is the committed record; nil exactly during the starter call.
	job *trackedJob
}

// trackedJob is the registry's mutable per-job record (never handed out —
// see view). Guarded by registryCore.mu.
type trackedJob struct {
	id               jobs.JobID
	toolCall         *jobs.JobToolCall
	kind             jobs.JobKind
	label            string
	outputLimitBytes *int64
	// owner is the exact lifecycle owner; session-id authorization derives
	// from it.
	owner  coreagent.Agent
	cancel func(reason string) error
	status jobs.JobStatus
	ring   *OutputRing
	// modelCursor is the model's consuming cursor; ReadAt never moves it.
	modelCursor     int64
	resultDelivered bool
	state           *producerState
	detail          *string
	exitCode        *int
	result          *string
	startedAt       int64
	finishedAt      *int64
	killReason      *string
	settleCause     jobs.JobSettleCause
	// killing is open while killJob runs (cancel → stopping). The producer's
	// settlement waits for it, reproducing DSH's single-threaded order: a
	// settlement can never land between a kill's cancel and its `stopping`.
	killing chan struct{}
	// settled closes once the terminal record is committed.
	settled chan struct{}
	// waiters are the live waits; timeout/abort unregister before the job
	// settles.
	waiters map[chan struct{}]struct{}
	// pump is the registry-owned pump over the spec's pull sources.
	pump *PumpHandle
	// spillPaths is the spill file each pull source reported on its latest
	// read, by source index ("" while that source keeps none).
	spillPaths []string
}

func isTerminal(status jobs.JobStatus) bool {
	return status == jobs.StatusCompleted || status == jobs.StatusKilled || status == jobs.StatusFailed
}

// WaitAbortedError is the cancellation a wait reports when its caller's
// signal aborts; its name lets the tool registry classify it.
type WaitAbortedError struct{}

func (*WaitAbortedError) Error() string { return "wait aborted" }

// ErrorName returns `AbortError`.
func (*WaitAbortedError) ErrorName() string { return "AbortError" }

// ErrorCode returns `ABORTED` (DSH `TOOL_ABORTED`): the stable identity a
// tool result records when this cancellation is rethrown through the tools
// pipeline, so a consumer that only reads the code (Remote framing, error
// classification) still sees a cancellation.
func (*WaitAbortedError) ErrorCode() string { return "ABORTED" }

// randomUUID is the id source (a test seam for DSH's mocked randomUUID).
var randomUUID = func() string { return string(crypto.RandomUUID()) }

// now is the clock (Date.now()).
var now = func() int64 { return time.Now().UnixMilli() }

// registryCore is the one process-wide registry state shared by every
// context-bound LocalJobRegistry face.
type registryCore struct {
	config  Config
	selfCtx cordis.Context
	// layers hold controllers and scoped subscriptions by the scope that
	// registered them: a contribution files into its registering context's
	// scope, and a read unions the global layer with the owner's scope chain.
	layers *scope.ScopedLayers[*JobLayer]
	hub    *JobEventHub

	mu    sync.Mutex
	store map[jobs.JobID]*trackedJob
	order []jobs.JobID
	// ownerCleanups maps owner agents with attached scope cleanup to the
	// exact disposer (nil while the attach is in flight).
	ownerCleanups map[coreagent.Agent]*cordis.Disposer
}

// LocalJobRegistry is the in-memory `jobs` registry. See the Service
// Definition contract in packages/jobs/jobs for the ownership, isolation,
// and lifecycle semantics this implementation honors.
//
// DSH's service proxy binds `this.ctx` to the accessing context; Go has no
// proxy, so the value provided as `ctx.jobs` is bound to the service's own
// context (the global layer), and Bind returns a face bound to another
// context for scope-relative Events and AttachController.
type LocalJobRegistry struct {
	core *registryCore
	ctx  cordis.Context
}

var _ jobs.JobRegistry = (*LocalJobRegistry)(nil)

// ContextBinder is implemented by registries whose events and controllers
// are relative to the accessing context.
type ContextBinder interface {
	Bind(ctx cordis.Context) jobs.JobRegistry
}

// Bind returns the registry face whose Events subscriptions and attached
// controllers are effects of ctx (DSH: the service accessed as ctx.jobs).
func (r *LocalJobRegistry) Bind(ctx cordis.Context) jobs.JobRegistry {
	return &LocalJobRegistry{core: r.core, ctx: ctx}
}

func (c *registryCore) warn(message string) { c.selfCtx.Logger().Warn(message, nil) }

// boundEvents is the event stream bound to one accessing context.
type boundEvents struct {
	hub *JobEventHub
	ctx cordis.Context
}

func (e boundEvents) Subscribe(filter jobs.JobEventFilter, listener jobs.JobEventListener) func() {
	return e.hub.Subscribe(e.ctx, filter, listener)
}

// Events is the event stream bound to the accessing context: a
// subscription is an effect of that context, and `{ owners: 'scope' }`
// names its scope.
func (r *LocalJobRegistry) Events() jobs.JobEvents { return boundEvents{hub: r.core.hub, ctx: r.ctx} }

// Start preflights and atomically registers work.
func (r *LocalJobRegistry) Start(spec jobs.JobSpec) (jobs.JobID, error) {
	c := r.core
	owner, err := c.resolveOwner(spec.Owner)
	if err != nil {
		return "", err
	}
	if !c.servesOwner(owner) {
		return "", jobs.NewJobError(
			"background jobs unavailable: no job controller serves this agent (load @deepseek-ai/dsh-tool-jobs in its composition)",
			jobs.JOB_CONTROLLER_UNAVAILABLE, nil)
	}
	if len(spec.Kind) == 0 {
		return "", errors.New("invalid job kind: expected a non-empty string")
	}
	if len(spec.Label) == 0 {
		return "", errors.New("invalid job label: expected a non-empty string")
	}
	if spec.OutputLimitBytes != nil && (*spec.OutputLimitBytes <= 0 || *spec.OutputLimitBytes > maxSafeInteger) {
		return "", fmt.Errorf("invalid outputLimitBytes: expected a positive safe integer, got %d", *spec.OutputLimitBytes)
	}
	if spec.Run == nil {
		return "", errors.New("invalid job spec: run is required")
	}
	if owner != nil {
		if err := c.ensureOwnerCleanup(owner); err != nil {
			return "", err
		}
	}

	c.mu.Lock()
	active := c.activeJobCountLocked(owner)
	if active >= c.config.MaxConcurrentJobsPerOwner {
		c.mu.Unlock()
		return "", jobs.NewJobError(
			fmt.Sprintf("background job limit reached for this owner (limit: %d); use job_kill to stop an unneeded job, wait for it to finish, then retry", c.config.MaxConcurrentJobsPerOwner),
			jobs.JOB_LIMIT_REACHED, nil)
	}
	// The producer uses the same short UUID identity as controls and durable
	// lifecycle records. Retry a collision while this registry still holds an
	// earlier id.
	var id jobs.JobID
	for {
		id = spec.Kind + "-" + strings.ReplaceAll(randomUUID(), "-", "")[:16]
		if _, taken := c.store[id]; !taken {
			break
		}
	}
	c.mu.Unlock()

	var toolCall *jobs.JobToolCall
	if spec.ToolCall != nil {
		copied := *spec.ToolCall
		toolCall = &copied
	}
	ring := &OutputRing{}
	state := &producerState{}
	handle := &jobHandle{core: c, id: id, state: state, ring: ring}
	hooks, err := runContained(spec.Run, handle)
	if err != nil {
		return "", err
	}
	if hooks.Cancel == nil || hooks.Done == nil {
		return "", errors.New("invalid job hooks: cancel and done are required")
	}
	var outputLimit *int64
	if spec.OutputLimitBytes != nil {
		limit := *spec.OutputLimitBytes
		outputLimit = &limit
	}
	job := &trackedJob{
		id:               id,
		toolCall:         toolCall,
		kind:             spec.Kind,
		label:            spec.Label,
		outputLimitBytes: outputLimit,
		owner:            owner,
		cancel:           hooks.Cancel,
		status:           jobs.StatusRunning,
		ring:             ring,
		state:            state,
		startedAt:        now(),
		settled:          make(chan struct{}),
		waiters:          map[chan struct{}]struct{}{},
	}
	// Binding the shared producer state is the commit: writes staged inside
	// the starter are already in the ring and `state`, and every later handle
	// call reaches the registered record for its terminal checks and signals.
	c.mu.Lock()
	state.job = job
	c.store[id] = job
	c.order = append(c.order, id)
	view := c.viewLocked(job)
	c.mu.Unlock()
	c.recordSessionEvent(job, nil)
	// Registration is complete and cannot fail from here. The announcement
	// precedes the pump because the pump drains its sources once
	// synchronously, and that drain may append and announce output: a job's
	// first event is always `registered`.
	c.hub.Emit(jobs.JobEvent{Type: jobs.EventRegistered, Job: &view}, owner)

	type producerResult struct {
		outcome          jobs.JobOutcome
		producerReported bool
	}
	producerDone := make(chan producerResult, 1)
	producerFinished := make(chan struct{})
	go func() {
		outcome, err := doneContained(hooks.Done)
		if err != nil {
			// Contain a producer contract violation (`done` rejected) so
			// cleanup and waiters cannot hang.
			c.warn(fmt.Sprintf("jobs: job %s producer done promise rejected (producer contract violation): %s", id, jsString(err)))
			detail := jsString(err)
			producerDone <- producerResult{outcome: jobs.JobOutcome{Status: jobs.StatusFailed, Detail: &detail}}
		} else {
			producerDone <- producerResult{outcome: outcome, producerReported: true}
		}
		close(producerFinished)
	}()
	if len(spec.Output) > 0 {
		// The producer's settlement or a registry-forced one ends the pump;
		// the pump's final drain then lands before this registry trims the ring.
		until := make(chan struct{})
		go func() {
			select {
			case <-producerFinished:
			case <-job.settled:
			}
			close(until)
		}()
		sources := make([]jobs.JobOutputSource, len(spec.Output))
		for i, source := range spec.Output {
			sources[i] = c.guardSource(job, source)
		}
		pump, err := StartPump(sources, PumpSink{
			Append: func(text string, options jobs.JobAppendOptions) {
				c.appendRing(state, ring, text, options, "pump")
			},
			Spill: func(index int, path string) {
				c.mu.Lock()
				defer c.mu.Unlock()
				for len(job.spillPaths) <= index {
					job.spillPaths = append(job.spillPaths, "")
				}
				job.spillPaths[index] = path
			},
		}, c.config.PumpPollMs, until)
		if err != nil {
			return "", err
		}
		c.mu.Lock()
		job.pump = &pump
		c.mu.Unlock()
	}
	go func() {
		result := <-producerDone
		c.mu.Lock()
		killing := job.killing
		c.mu.Unlock()
		if killing != nil {
			<-killing
		}
		c.mu.Lock()
		pump := job.pump
		cause := job.settleCause
		c.mu.Unlock()
		if pump != nil {
			<-pump.Done
			c.mu.Lock()
			cause = job.settleCause
			c.mu.Unlock()
		}
		if cause == "" {
			cause = jobs.CauseProducer
		}
		c.settle(job, result.outcome, cause, result.producerReported)
	}()
	return id, nil
}

func runContained(run func(jobs.JobHandle) (jobs.JobHooks, error), handle jobs.JobHandle) (hooks jobs.JobHooks, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = panicError(recovered)
		}
	}()
	return run(handle)
}

func doneContained(done func() (jobs.JobOutcome, error)) (outcome jobs.JobOutcome, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = panicError(recovered)
		}
	}()
	return done()
}

func cancelContained(cancel func(string) error, reason string) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = panicError(recovered)
		}
	}()
	return cancel(reason)
}

func panicError(recovered any) error {
	if err, ok := recovered.(error); ok {
		return err
	}
	return fmt.Errorf("%v", recovered)
}

// List lists caller-owned and unowned jobs in registration order.
func (r *LocalJobRegistry) List(caller *session.SessionID) []jobs.JobView {
	c := r.core
	c.mu.Lock()
	defer c.mu.Unlock()
	out := []jobs.JobView{}
	for _, id := range c.order {
		job := c.store[id]
		if job.owner == nil || (caller != nil && job.owner.ID() == *caller) {
			out = append(out, c.viewLocked(job))
		}
	}
	return out
}

// Get projects one job without changing its cursor.
func (r *LocalJobRegistry) Get(id jobs.JobID, caller *session.SessionID) (jobs.JobView, error) {
	c := r.core
	c.mu.Lock()
	defer c.mu.Unlock()
	job, err := c.expectLocked(id, caller)
	if err != nil {
		return jobs.JobView{}, err
	}
	return c.viewLocked(job), nil
}

// Read consumes the ring from the model cursor; the result rides the first
// read after settlement. A terminal read is the point the settled stream
// drops to the settled cap: settlement kept every unconsumed byte for it.
func (r *LocalJobRegistry) Read(id jobs.JobID, caller *session.SessionID) (jobs.JobRead, error) {
	c := r.core
	c.mu.Lock()
	defer c.mu.Unlock()
	job, err := c.expectLocked(id, caller)
	if err != nil {
		return jobs.JobRead{}, err
	}
	read := job.ring.ReadFrom(job.modelCursor)
	job.modelCursor = job.ring.Total
	var result *string
	if isTerminal(job.status) && !job.resultDelivered && job.result != nil {
		result = job.result
		job.resultDelivered = true
	}
	if isTerminal(job.status) {
		job.ring.Trim(c.config.SettledRetainBytes)
	}
	return jobs.JobRead{Chunks: read.Chunks, Lossy: read.Lossy, Result: result, Job: c.viewLocked(job)}, nil
}

// ReadAt reads retained output without moving the model cursor.
func (r *LocalJobRegistry) ReadAt(id jobs.JobID, from int64, caller *session.SessionID) (jobs.JobOutputRead, error) {
	c := r.core
	c.mu.Lock()
	defer c.mu.Unlock()
	job, err := c.expectLocked(id, caller)
	if err != nil {
		return jobs.JobOutputRead{}, err
	}
	if from < 0 || from > maxSafeInteger {
		return jobs.JobOutputRead{}, fmt.Errorf("invalid output read offset: expected a non-negative safe integer, got %d", from)
	}
	return job.ring.ReadFrom(from), nil
}

// Kill requests cancellation, then marks the job stopping.
func (r *LocalJobRegistry) Kill(id jobs.JobID, caller *session.SessionID, reason string) (string, error) {
	c := r.core
	c.mu.Lock()
	job, err := c.expectLocked(id, caller)
	if err != nil {
		c.mu.Unlock()
		return "", err
	}
	c.mu.Unlock()
	return c.killJob(job, reason)
}

func (c *registryCore) killJob(job *trackedJob, reason string) (string, error) {
	c.mu.Lock()
	if isTerminal(job.status) {
		c.mu.Unlock()
		return jobs.KillAlreadyFinished, nil
	}
	cancel := job.cancel
	killing := make(chan struct{})
	outer := job.killing == nil
	if outer {
		job.killing = killing
	}
	c.mu.Unlock()
	release := func() {
		if !outer {
			return
		}
		c.mu.Lock()
		job.killing = nil
		c.mu.Unlock()
		close(killing)
	}
	// Cancel first so a failure leaves lifecycle state unchanged.
	if err := cancelContained(cancel, reason); err != nil {
		release()
		return "", err
	}
	c.mu.Lock()
	if isTerminal(job.status) {
		// Settled by another path (teardown) while the cancel ran.
		c.mu.Unlock()
		release()
		return jobs.KillRequested, nil
	}
	job.status = jobs.StatusStopping
	// Last writer wins on purpose: the detail reports the latest kill intent.
	if reason != "" {
		recorded := reason
		job.killReason = &recorded
	}
	job.settleCause = jobs.CauseKill
	view := c.viewLocked(job)
	c.mu.Unlock()
	c.hub.Emit(jobs.JobEvent{Type: jobs.EventStopping, Job: &view}, job.owner)
	release()
	return jobs.KillRequested, nil
}

// jsonNumber renders a number as JSON.stringify does (null when non-finite).
func jsonNumber(value float64) string {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return "null"
	}
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

// Wait waits for settlement or timeout without cancelling the job; signal
// cancels the wait itself (WaitAbortedError).
func (r *LocalJobRegistry) Wait(signal context.Context, id jobs.JobID, timeoutMs float64, caller *session.SessionID) (jobs.JobView, error) {
	c := r.core
	c.mu.Lock()
	job, err := c.expectLocked(id, caller)
	if err != nil {
		c.mu.Unlock()
		return jobs.JobView{}, err
	}
	if math.IsNaN(timeoutMs) || math.IsInf(timeoutMs, 0) || timeoutMs <= 0 {
		c.mu.Unlock()
		return jobs.JobView{}, fmt.Errorf("invalid wait timeout: expected a positive number of milliseconds, got %s", jsonNumber(timeoutMs))
	}
	if isTerminal(job.status) {
		defer c.mu.Unlock()
		return c.viewLocked(job), nil
	}
	if signal != nil && signal.Err() != nil {
		c.mu.Unlock()
		return jobs.JobView{}, &WaitAbortedError{}
	}
	released := make(chan struct{})
	job.waiters[released] = struct{}{}
	c.mu.Unlock()

	var aborted <-chan struct{}
	if signal != nil {
		aborted = signal.Done()
	}
	timer := time.NewTimer(time.Duration(timeoutMs * float64(time.Millisecond)))
	defer timer.Stop()
	select {
	case <-released:
	case <-timer.C:
		// A timed-out wait returns the live projection.
		c.mu.Lock()
		delete(job.waiters, released)
		c.mu.Unlock()
	case <-aborted:
		c.mu.Lock()
		_, owed := job.waiters[released]
		delete(job.waiters, released)
		c.mu.Unlock()
		// A settlement that already released this wait still delivers the
		// terminal projection it owes.
		if owed {
			return jobs.JobView{}, &WaitAbortedError{}
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.viewLocked(job), nil
}

// Remove drops one settled job's record and announces `removed`.
func (r *LocalJobRegistry) Remove(id jobs.JobID, caller *session.SessionID) error {
	c := r.core
	c.mu.Lock()
	job, err := c.expectLocked(id, caller)
	if err != nil {
		c.mu.Unlock()
		return err
	}
	if !isTerminal(job.status) {
		status := job.status
		c.mu.Unlock()
		return fmt.Errorf("job %s is still %s; kill it and wait for settlement before removing it", id, status)
	}
	c.mu.Unlock()
	c.drop([]*trackedJob{job})
	return nil
}

// AttachController attaches a controller effect-scoped to the bound
// context; one token per call keeps duplicate labels independently
// disposable.
func (r *LocalJobRegistry) AttachController(name string) func() {
	disposer, err := r.core.layers.Effect(r.ctx, func(layer *JobLayer) (func(), error) {
		return layer.Controllers.Append(name), nil
	}, scope.EffectOptions{Label: "jobs.attachController()"})
	if err != nil {
		r.core.warn(fmt.Sprintf("jobs: attachController(%q) refused: %s", name, err))
		return func() {}
	}
	return disposer.Dispose
}

// resolveOwner resolves a spec's owner session to its live Agent. An owned
// registration needs the agent registry, and the session must currently
// have a live instance: that instance's disposal cancels and drops the job.
func (c *registryCore) resolveOwner(id *session.SessionID) (coreagent.Agent, error) {
	if id == nil {
		return nil, nil
	}
	agents, ok := c.selfCtx.Get(coreagent.Key)
	if !ok || agents == nil {
		return nil, jobs.NewJobError("background job ownership requires the agent registry (load @deepseek-ai/dsh-agent)", jobs.JOB_OWNER_REGISTRY_UNAVAILABLE, nil)
	}
	owner, ok := agents.Get(*id)
	if !ok {
		return nil, jobs.NewJobError(fmt.Sprintf(`session "%s" has no live agent (background job owner must be live)`, *id), jobs.JOB_OWNER_NOT_LIVE, nil)
	}
	return owner, nil
}

// servesOwner reports whether an attached job controller can collect and
// stop work owned by owner. The global layer serves every owner; a scoped
// controller serves exactly the agents composed under it.
func (c *registryCore) servesOwner(owner coreagent.Agent) bool {
	if !c.layers.Global.Controllers.IsEmpty() {
		return true
	}
	var key scope.ScopeKey
	if owner != nil {
		key = scope.ScopeOf(owner.Ctx())
	}
	for _, layer := range c.layers.ChainLayers(key) {
		if !layer.Controllers.IsEmpty() {
			return true
		}
	}
	return false
}

// activeJobCountLocked counts authoritative active records for one exact
// owner or the shared unowned bucket.
func (c *registryCore) activeJobCountLocked(owner coreagent.Agent) int64 {
	var count int64
	for _, job := range c.store {
		if job.owner == owner && (job.status == jobs.StatusRunning || job.status == jobs.StatusStopping) {
			count++
		}
	}
	return count
}

// expectLocked looks up a job and enforces caller access: a job with an
// owner is reachable only by callers whose session id matches.
func (c *registryCore) expectLocked(id jobs.JobID, caller *session.SessionID) (*trackedJob, error) {
	job, ok := c.store[id]
	if !ok {
		return nil, jobs.NewJobError(fmt.Sprintf("unknown job %s", id), jobs.JOB_NOT_FOUND, nil)
	}
	if job.owner != nil && (caller == nil || job.owner.ID() != *caller) {
		return nil, jobs.NewJobError(fmt.Sprintf("job %s belongs to another session", job.id), jobs.JOB_FOREIGN_SESSION, nil)
	}
	return job, nil
}

// viewLocked projects a fresh read-only view from the mutable record.
func (c *registryCore) viewLocked(job *trackedJob) jobs.JobView {
	view := jobs.JobView{
		ID:        job.id,
		Kind:      job.kind,
		Label:     job.label,
		Status:    job.status,
		StartedAt: job.startedAt,
		Output:    jobs.JobOutput{Total: job.ring.Total, Earliest: job.ring.Earliest},
	}
	if job.owner != nil {
		owner := job.owner.ID()
		view.Owner = &owner
	}
	if job.outputLimitBytes != nil {
		limit := *job.outputLimitBytes
		view.OutputLimitBytes = &limit
	}
	if job.state.progress != nil {
		progress := *job.state.progress
		view.Progress = &progress
	}
	if job.detail != nil {
		detail := *job.detail
		view.Detail = &detail
	}
	if job.exitCode != nil {
		code := *job.exitCode
		view.ExitCode = &code
	}
	if job.finishedAt != nil {
		finished := *job.finishedAt
		view.FinishedAt = &finished
	}
	seen := map[string]bool{}
	for _, path := range job.spillPaths {
		if path != "" && !seen[path] {
			seen[path] = true
			view.Output.SpillPaths = append(view.Output.SpillPaths, path)
		}
	}
	return view
}

// settlement is the `job/settled` addition to the registration facts.
type settlement struct {
	finishedAt       int64
	status           jobs.JobStatus
	cause            jobs.JobSettleCause
	producerReported bool
	detail           *string
}

// recordSessionEvent publishes committed facts before live subscribers or
// completion waiters react. Recording cannot orphan already-started work or
// prevent waiter release: a failure is logged.
func (c *registryCore) recordSessionEvent(job *trackedJob, settled *settlement) {
	owner := job.owner
	if owner == nil {
		return
	}
	err := func() (err error) {
		defer func() {
			if recovered := recover(); recovered != nil {
				err = panicError(recovered)
			}
		}()
		if settled == nil {
			_, err = owner.Session().Append(jobs.EventJobRegistered, jobs.JobRegisteredData{
				JobID: job.id, Owner: owner.ID(), Kind: job.kind, Label: job.label, StartedAt: job.startedAt, ToolCall: job.toolCall,
			}, nil)
			return err
		}
		_, err = owner.Session().Append(jobs.EventJobSettled, jobs.JobSettledData{
			JobID: job.id, Owner: owner.ID(), Kind: job.kind, Label: job.label, StartedAt: job.startedAt, ToolCall: job.toolCall,
			FinishedAt: settled.finishedAt, Status: settled.status, Cause: settled.cause, ProducerReported: settled.producerReported, Detail: settled.detail,
		}, nil)
		return err
	}()
	if err != nil {
		c.warn(fmt.Sprintf("jobs: failed to record lifecycle for %s: %s", job.id, jsString(err)))
	}
}

// jobHandle is the producer face of one job.
type jobHandle struct {
	core  *registryCore
	id    jobs.JobID
	state *producerState
	ring  *OutputRing
}

func (h *jobHandle) ID() jobs.JobID { return h.id }

func (h *jobHandle) Append(text string, options jobs.JobAppendOptions) {
	h.core.appendRing(h.state, h.ring, text, options, "producer")
}

func (h *jobHandle) UpdateProgress(line string) { h.core.updateProgress(h.state, line) }

// appendRing appends one chunk to the ring. A producer chunk against a
// settled job is logged and dropped; the registry's own pump drains silently
// after settlement. A chunk staged inside the starter call is retained and
// signals no observer — the registration commit publishes it.
func (c *registryCore) appendRing(state *producerState, ring *OutputRing, text string, options jobs.JobAppendOptions, writer string) {
	c.mu.Lock()
	job := state.job
	if job != nil && isTerminal(job.status) {
		c.mu.Unlock()
		if writer == "producer" {
			c.warn(fmt.Sprintf("jobs: append to settled job %s dropped", job.id))
		}
		return
	}
	if !ring.Append(text, options, c.config.RetainBytes) || job == nil {
		c.mu.Unlock()
		return
	}
	event := c.outputEventLocked(job)
	c.mu.Unlock()
	c.hub.Emit(event, job.owner)
}

// guardSource contains a failing pull source: the first panic is logged, and
// the source reads as exhausted from then on, so the job runs to its own
// settlement with whatever the ring holds.
func (c *registryCore) guardSource(job *trackedJob, source jobs.JobOutputSource) jobs.JobOutputSource {
	failed := false
	return jobs.JobOutputSource{
		Channel: source.Channel,
		Read: func(fromByte int64) (read jobs.JobSourceRead) {
			if failed {
				return jobs.JobSourceRead{NextOffset: fromByte}
			}
			defer func() {
				if recovered := recover(); recovered != nil {
					failed = true
					c.warn(fmt.Sprintf("jobs: output source for %s failed; its stream stops here: %s", job.id, panicString(recovered)))
					read = jobs.JobSourceRead{NextOffset: fromByte}
				}
			}()
			return source.Read(fromByte)
		},
	}
}

// outputEventLocked is the `output` event for one job's current ring.
func (c *registryCore) outputEventLocked(job *trackedJob) jobs.JobEvent {
	event := jobs.JobEvent{Type: jobs.EventOutput, ID: job.id, Total: job.ring.Total}
	if job.owner != nil {
		owner := job.owner.ID()
		event.Owner = &owner
	}
	return event
}

// updateProgress replaces the live progress line; a write against a settled
// job is logged and dropped. A write staged inside the starter call seeds
// the registered projection and signals no observer.
func (c *registryCore) updateProgress(state *producerState, line string) {
	c.mu.Lock()
	job := state.job
	if job != nil && isTerminal(job.status) {
		c.mu.Unlock()
		c.warn(fmt.Sprintf("jobs: progress update on settled job %s dropped", job.id))
		return
	}
	progress := line
	state.progress = &progress
	if job == nil {
		c.mu.Unlock()
		return
	}
	view := c.viewLocked(job)
	c.mu.Unlock()
	c.hub.Emit(jobs.JobEvent{Type: jobs.EventProgress, Job: &view}, job.owner)
}

// settle records the first terminal outcome, releases waiters, then
// announces the settlement. First-wins preserves a teardown force-failure
// against late producer settlement. The settled event follows every
// released waiter and reports whether it released one.
func (c *registryCore) settle(job *trackedJob, outcome jobs.JobOutcome, cause jobs.JobSettleCause, producerReported bool) {
	c.mu.Lock()
	if isTerminal(job.status) {
		c.mu.Unlock()
		return
	}
	job.status = outcome.Status
	// A killed settlement carries the recorded kill reason in its detail:
	// producer facts first. A job that outran its kill request keeps the
	// producer detail alone.
	if outcome.Status == jobs.StatusKilled && job.killReason != nil {
		detail := *job.killReason
		if outcome.Detail != nil {
			detail = *outcome.Detail + "; " + *job.killReason
		}
		job.detail = &detail
	} else if outcome.Detail != nil {
		detail := *outcome.Detail
		job.detail = &detail
	}
	job.state.progress = nil
	job.exitCode = outcome.ExitCode
	job.result = outcome.Result
	finishedAt := now()
	job.finishedAt = &finishedAt
	record := &settlement{finishedAt: finishedAt, status: outcome.Status, cause: cause, producerReported: producerReported, detail: job.detail}
	c.mu.Unlock()
	c.recordSessionEvent(job, record)

	c.mu.Lock()
	// Settlement ends the stream: trim to the settled cap before any observer
	// reads the terminal projection, but never below the bytes the model
	// cursor has not consumed.
	job.ring.Trim(max(c.config.SettledRetainBytes, job.ring.Total-job.modelCursor))
	awaited := len(job.waiters) > 0
	for released := range job.waiters {
		close(released)
	}
	clear(job.waiters)
	close(job.settled)
	view := c.viewLocked(job)
	output := c.outputEventLocked(job)
	c.mu.Unlock()
	c.hub.Emit(jobs.JobEvent{Type: jobs.EventSettled, Job: &view, Cause: cause, Awaited: awaited}, job.owner)
	// The ring's stream ends with settlement; the signal follows the
	// committed settlement so an observer that wakes on it reads the
	// terminal state.
	c.hub.Emit(output, job.owner)
}

// ensureOwnerCleanup attaches one awaited cleanup through the exact owner's
// scope. This survives producer reloads and joins agent quiescence; the
// retained disposer lets service teardown detach the cross-fiber effect.
func (c *registryCore) ensureOwnerCleanup(owner coreagent.Agent) error {
	c.mu.Lock()
	if _, attached := c.ownerCleanups[owner]; attached {
		c.mu.Unlock()
		return nil
	}
	c.ownerCleanups[owner] = nil
	c.mu.Unlock()
	disposer, err := owner.Ctx().EffectLabeled("jobs.ownerCleanup()", func() cordis.Effect {
		return cordis.Effect{func() {
			c.mu.Lock()
			delete(c.ownerCleanups, owner)
			c.mu.Unlock()
			c.disposeOwned(owner)
		}}
	})
	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil {
		// A disposing scope rejects new effects; record only after attach succeeds.
		delete(c.ownerCleanups, owner)
		return err
	}
	if _, pending := c.ownerCleanups[owner]; pending {
		c.ownerCleanups[owner] = disposer
	}
	return nil
}

// disposeOwned cancels, awaits terminal records, and drops every job owned
// by one exact agent lifecycle.
func (c *registryCore) disposeOwned(owner coreagent.Agent) {
	c.mu.Lock()
	var owned []*trackedJob
	for _, id := range c.order {
		if job := c.store[id]; job.owner == owner {
			owned = append(owned, job)
		}
	}
	c.mu.Unlock()
	c.cancelForTeardown(owned, "owner disposed")
	for _, job := range owned {
		<-job.settled
	}
	c.drop(owned)
}

// drop drops settled records and announces each removal.
func (c *registryCore) drop(dropped []*trackedJob) {
	for _, job := range dropped {
		c.mu.Lock()
		if c.store[job.id] != job {
			c.mu.Unlock()
			continue
		}
		delete(c.store, job.id)
		for i, id := range c.order {
			if id == job.id {
				c.order = append(c.order[:i:i], c.order[i+1:]...)
				break
			}
		}
		view := c.viewLocked(job)
		c.mu.Unlock()
		c.hub.Emit(jobs.JobEvent{Type: jobs.EventRemoved, Job: &view}, job.owner)
	}
}

// disposeAll cancels live jobs, awaits settlement, drops every record, and
// detaches owner effects. Failing cancels are force-failed to avoid teardown
// deadlock.
func (c *registryCore) disposeAll() {
	c.mu.Lock()
	all := make([]*trackedJob, 0, len(c.order))
	for _, id := range c.order {
		all = append(all, c.store[id])
	}
	c.mu.Unlock()
	c.cancelForTeardown(all, "jobs service disposed")
	for _, job := range all {
		<-job.settled
	}
	// A subscriber mounted outside this service is still reachable here;
	// without the removals it keeps the rows it last received.
	c.drop(all)
	// Detach cross-fiber owner effects after the shared store is quiescent.
	c.mu.Lock()
	cleanups := make([]*cordis.Disposer, 0, len(c.ownerCleanups))
	for _, disposer := range c.ownerCleanups {
		if disposer != nil {
			cleanups = append(cleanups, disposer)
		}
	}
	clear(c.ownerCleanups)
	c.mu.Unlock()
	for _, disposer := range cleanups {
		disposer.Dispose()
	}
}

// cancelForTeardown cancels jobs during teardown with per-job containment. A
// failing cancel force-fails the record and reports a possible orphan.
func (c *registryCore) cancelForTeardown(targets []*trackedJob, reason string) {
	for _, job := range targets {
		c.mu.Lock()
		if isTerminal(job.status) {
			c.mu.Unlock()
			continue
		}
		// Whatever settles this job from here on, its owner or the service is
		// being destroyed: the settlement announces `teardown`.
		job.settleCause = jobs.CauseTeardown
		cancel := job.cancel
		c.mu.Unlock()
		if err := cancelContained(cancel, reason); err != nil {
			detail := "cancel threw during teardown; work may be orphaned: " + jsString(err)
			c.warn(fmt.Sprintf("jobs: cancel of %s threw during teardown; job record forced failed and work may be orphaned: %s", job.id, jsString(err)))
			c.settle(job, jobs.JobOutcome{Status: jobs.StatusFailed, Detail: &detail}, jobs.CauseTeardown, false)
			continue
		}
		c.mu.Lock()
		if isTerminal(job.status) {
			c.mu.Unlock()
			continue
		}
		job.status = jobs.StatusStopping
		view := c.viewLocked(job)
		c.mu.Unlock()
		// Announcing the transition keeps an observer from showing `running`
		// for a slow stop's whole window.
		c.hub.Emit(jobs.JobEvent{Type: jobs.EventStopping, Job: &view}, job.owner)
	}
}

// Plugin is the `@deepseek-ai/dsh-jobs-local` Loader row: it provides
// `ctx.jobs`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "jobs-local" }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	registry, err := New(ctx, config)
	if err != nil {
		return err
	}
	_, err = jobs.Provide(ctx, registry)
	return err
}

// New builds the registry over ctx (its teardown effect is attached to ctx)
// with an already-defaulted config.
func New(ctx cordis.Context, config Config) (*LocalJobRegistry, error) {
	layers, err := scope.NewScopedLayers(newJobLayer, nil)
	if err != nil {
		return nil, err
	}
	core := &registryCore{
		config:        config,
		selfCtx:       ctx,
		layers:        layers,
		store:         map[jobs.JobID]*trackedJob{},
		ownerCleanups: map[coreagent.Agent]*cordis.Disposer{},
	}
	core.hub = NewJobEventHub(layers, core.warn)
	if _, err := ctx.EffectLabeled("jobs teardown", func() cordis.Effect {
		return cordis.Effect{core.disposeAll}
	}); err != nil {
		return nil, err
	}
	return &LocalJobRegistry{core: core, ctx: ctx}, nil
}
