// Port of DSH packages/subagent/subagent/src/activation.ts.
//
// Execution-period records, capacity slots, child serialization, and local
// result capture.

package subagent

import (
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// Activation kinds.
const (
	// RegistrationLocal is a child Agent driven in this process.
	RegistrationLocal = "local"
	// RegistrationExternal is a backend execution with no local Agent.
	RegistrationExternal = "external"
)

// ActivationPool is process-local capacity shared by every member of a
// subagent tree.
type ActivationPool struct {
	mu    sync.Mutex
	slots map[int]struct{}
	next  int
}

// NewActivationPool builds an empty pool.
func NewActivationPool() *ActivationPool {
	return &ActivationPool{slots: map[int]struct{}{}}
}

// Size is the number of slots reserved by starting, resident, or stopping
// children.
func (p *ActivationPool) Size() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.slots)
}

// Reserve reserves before reconstruction; release also tolerates unpublished
// rollback. It fails with CodeActivationLimitReached when capacity is
// exhausted.
func (p *ActivationPool) Reserve(capacity int) (func(), error) {
	p.mu.Lock()
	if len(p.slots) >= capacity {
		p.mu.Unlock()
		return nil, NewSubagentError(
			"subagent limit reached (active child limit: "+itoa(capacity)+"); wait for an existing child to finish or complete this work with the current agents",
			CodeActivationLimitReached, nil)
	}
	// Go may give every `&struct{}{}` the same address (zero-sized values), so
	// slots are keyed by a counter instead of a pointer.
	p.next++
	slot := p.next
	p.slots[slot] = struct{}{}
	p.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			p.mu.Lock()
			delete(p.slots, slot)
			p.mu.Unlock()
		})
	}, nil
}

// closeHandle is one shared close transaction (DSH `closing?: Promise<void>`).
type closeHandle struct {
	done chan struct{}
	once sync.Once
	err  error
}

// newCloseHandle builds an unsettled transaction.
func newCloseHandle() *closeHandle { return &closeHandle{done: make(chan struct{})} }

// settle resolves the transaction.
func (h *closeHandle) settle(err error) {
	h.once.Do(func() {
		h.err = err
		close(h.done)
	})
}

// wait blocks for the transaction's outcome.
func (h *closeHandle) wait() error {
	<-h.done
	return h.err
}

// activation is one residency epoch for a local child or an external
// execution. The manager owns admission, execution handles, and resource
// release.
type activation struct {
	// releaseSlot returns this epoch's slot after its handle finished
	// disposal.
	releaseSlot func()
	// childID is the durable child this activation is an epoch of.
	childID session.SessionID
	// runID is the unique identity shared by this epoch's start/end pair.
	runID RunID
	// provider is the provider recorded at creation.
	provider string
	// kind is RegistrationLocal or RegistrationExternal.
	kind string
	// root is the exact live subagent tree root owning this instance.
	root coreagent.Agent
	// ancestors are the verified creation ancestors, from the tree root to
	// the direct creator.
	ancestors []session.SessionID
	// path is the slash-separated names from the root (nil = some link is
	// unnamed).
	path *string
	// delivery is `parent` or `caller`.
	delivery string
	// result is the settlement handle handed to the caller.
	result *ResultFuture
	// maintenance reports whether this local epoch was restored only to
	// record durable child state.
	maintenance bool

	// mu guards the mutable lifecycle fields below: Go runs the settlement
	// watcher, event listeners, and callers on different goroutines, where DSH
	// relies on its single-threaded event loop.
	mu sync.Mutex
	// closingV is the shared close transaction (nil before teardown).
	closingV *closeHandle
	// acceptedV reports whether local input was accepted or external startup
	// completed, including any required catalog publication.
	acceptedV bool

	// local-only state.
	handle          *coreagent.AgentHandle
	output          *AssistantOutputFold
	structured      *structuredAttachment
	work            *coreagent.ConsumedWorkFoldState
	failureAt       *session.SessionLogOffset
	poke            chan struct{}
	omitClosingText bool
	outputFailure   error
	hasOutputFail   bool
	workFailure     error
	hasWorkFail     bool

	// external-only state.
	run        *Run
	controller *abortController
}

// --- guarded lifecycle accessors ---

// closingHandle returns the shared close transaction (nil before teardown).
func (a *activation) closingHandle() *closeHandle {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.closingV
}

// beginClose installs handle as the close transaction unless one exists; it
// reports whether the caller won.
func (a *activation) beginClose(handle *closeHandle) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closingV != nil {
		return false
	}
	a.closingV = handle
	return true
}

// markAccepted records that input was accepted (or external startup finished).
func (a *activation) markAccepted() {
	a.mu.Lock()
	a.acceptedV = true
	a.mu.Unlock()
}

// isAccepted reports whether the activation's start edge was accepted.
func (a *activation) isAccepted() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.acceptedV
}

// rotatePoke renews the settlement observation channel and returns the new one.
func (a *activation) rotatePoke() chan struct{} {
	a.mu.Lock()
	defer a.mu.Unlock()
	close(a.poke)
	a.poke = make(chan struct{})
	return a.poke
}

// pokeChan reads the current settlement observation channel.
func (a *activation) pokeChan() chan struct{} {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.poke
}

// setFailureAt records (or clears) the live failure position.
func (a *activation) setFailureAt(at *session.SessionLogOffset) {
	a.mu.Lock()
	a.failureAt = at
	a.mu.Unlock()
}

// failurePosition reads the live failure position (nil = none).
func (a *activation) failurePosition() *session.SessionLogOffset {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.failureAt
}

// setOmitClosingText records whether the settlement notice omits closing text.
func (a *activation) setOmitClosingText(omit bool) {
	a.mu.Lock()
	a.omitClosingText = omit
	a.mu.Unlock()
}

// omitsClosingText reports whether the settlement notice omits closing text.
func (a *activation) omitsClosingText() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.omitClosingText
}

// agentOf reads the live Agent retained by local execution (nil for an
// external run).
func (a *activation) agentOf() coreagent.Agent {
	if a.kind != RegistrationLocal || a.handle == nil {
		return nil
	}
	return a.handle.Agent
}

// requireLocalActivation requires local residency before accepting further
// input; it fails with CodeNotContinuable for an external backend.
func requireLocalActivation(a *activation) (*activation, error) {
	if a.kind == RegistrationLocal {
		return a, nil
	}
	return nil, NewSubagentError("subagent \""+string(a.childID)+"\" does not accept follow-up input", CodeNotContinuable, nil)
}

// observeLocalFailure retains local failures whose turn ending could not be
// committed. wake notifies the settlement watcher when failure changes
// readiness.
func observeLocalFailure(a *activation, wake func()) {
	child := a.handle.Agent
	if _, err := coreagent.OnError(child.Ctx(), func(payload coreagent.ErrorPayload) error {
		if payload.Agent != child {
			return nil
		}
		at := child.Session().Seq()
		a.setFailureAt(&at)
		wake()
		return nil
	}); err != nil {
		return
	}
	if _, err := child.Ctx().On(session.EventSessionEvent, func(args []cordis.Value) cordis.EventResult {
		owner, event, ok := sessionEventArgs(args)
		if !ok {
			return cordis.Continue()
		}
		if owner == child.Session() && event.Type == session.EventTurnEnd {
			if at := a.failurePosition(); at != nil && session.SessionLogOffset(event.Seq) >= *at {
				a.setFailureAt(nil)
			}
		}
		return cordis.Continue()
	}); err != nil {
		return
	}
}

// foldLocalResult folds one committed child event into the result its epoch
// settles with. The dispatch discards a listener exception, so each fold keeps
// its first one and stops; captureLocalResult rethrows it.
//
// Go delivers this listener on whichever goroutine commits the session event
// (DSH has one event loop), so the fold and the settlement snapshot share the
// activation lock.
func foldLocalResult(a *activation, event session.SessionEvent) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.hasOutputFail {
		func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					a.outputFailure = asError(recovered)
					a.hasOutputFail = true
				}
			}()
			a.output.Push(event)
			// DSH's fold throws on an event it cannot read; the Go decoder
			// returns the error, so it is retained as the same first failure.
			if err := a.output.Failure(); err != nil {
				a.outputFailure = err
				a.hasOutputFail = true
			}
		}()
	}
	if !a.hasWorkFail {
		func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					a.workFailure = asError(recovered)
					a.hasWorkFail = true
				}
			}()
			a.work = coreagent.FoldConsumedWorkForEvent(a.work, event)
		}()
	}
}

// captureLocalResult captures local output and retains failures without a
// later committed turn ending.
func captureLocalResult(a *activation) (Result, error) {
	output, work, structured, outputFailure, workFailure, hasOutputFail, hasWorkFail := func() (
		[]llm.ContentBlock, coreagent.ConsumedWork, *structuredAttachment, error, error, bool, bool,
	) {
		a.mu.Lock()
		defer a.mu.Unlock()
		var consumed coreagent.ConsumedWork
		if a.work != nil {
			consumed = a.work.ConsumedWork
		}
		return a.output.Collect(), consumed, a.structured, a.outputFailure, a.workFailure, a.hasOutputFail, a.hasWorkFail
	}()
	if hasOutputFail {
		return Result{}, outputFailure
	}
	if a.failurePosition() == nil && hasWorkFail {
		return Result{}, workFailure
	}
	stopReason := StopError
	if a.failurePosition() == nil {
		stopReason = EpochStopReason(work)
	}
	result := Result{Output: output, StopReason: stopReason}
	if structured != nil {
		if captured, ok := structured.Captured(); ok {
			result.Structured = captured
			result.HasStructured = true
			return result, nil
		}
		if stopReason == StopCompleted {
			result.StopReason = StopError
		}
	}
	return result, nil
}

// ChildLock serializes each durable child's delivery, release, and disposal.
type ChildLock struct {
	mu    sync.Mutex
	tails map[session.SessionID]chan struct{}
}

// Run runs operation after every previously queued operation for childID.
func (l *ChildLock) Run(childID session.SessionID, operation func() (any, error)) (any, error) {
	l.mu.Lock()
	if l.tails == nil {
		l.tails = map[session.SessionID]chan struct{}{}
	}
	previous, ok := l.tails[childID]
	if !ok {
		closed := make(chan struct{})
		close(closed)
		previous = closed
	}
	done := make(chan struct{})
	l.tails[childID] = done
	l.mu.Unlock()
	<-previous
	value, err := operation()
	close(done)
	l.mu.Lock()
	if l.tails[childID] == done {
		delete(l.tails, childID)
	}
	l.mu.Unlock()
	return value, err
}

// asError normalizes a recovered panic value.
func asError(recovered any) error {
	if err, ok := recovered.(error); ok {
		return err
	}
	return &thrownValue{value: recovered}
}

// thrownValue is a non-error value a callback panicked with.
type thrownValue struct{ value any }

func (t *thrownValue) Error() string { return itoaValue(t.value) }

// textBlocksOf keeps only non-empty text blocks.
func textBlocksOf(output []llm.ContentBlock) []llm.ContentBlock {
	kept := []llm.ContentBlock{}
	for _, block := range output {
		if block.Type == llm.BlockText && block.Text != "" {
			kept = append(kept, block)
		}
	}
	return kept
}
