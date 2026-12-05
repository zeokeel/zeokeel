// Port of DSH packages/experimental/speech-to-text-deepseek/src/availability.ts.
//
// Recording readiness derived from the configured DeepSeek credentials;
// nothing is downloaded or contacted.

package speechtotextdeepseek

import (
	"sync"

	speechtotext "github.com/zeokeel/zeokeel/packages/experimental/speech-to-text"
)

// ReadinessInspection inspects whether recordings can be sent now and
// returns the complete state to publish.
type ReadinessInspection func() (speechtotext.SpeechPreparationState, error)

// CloudReadiness is Host-owned cloud readiness; the latest inspection wins and
// disposal stops publication.
type CloudReadiness struct {
	inspection ReadinessInspection

	mu         sync.Mutex
	state      speechtotext.SpeechPreparationState
	listeners  map[int]func()
	next       int
	generation int
	closed     bool
}

var _ speechtotext.SpeechPreparation = (*CloudReadiness)(nil)

// NewCloudReadiness builds readiness around a credential check, rerun
// whenever a credential may have changed.
func NewCloudReadiness(inspection ReadinessInspection) *CloudReadiness {
	return &CloudReadiness{inspection: inspection, listeners: map[int]func(){},
		state: speechtotext.SpeechPreparationState{Phase: speechtotext.PhaseUnavailable, Reason: speechtotext.ReasonSignInRequired}}
}

// Snapshot returns the latest published state.
func (r *CloudReadiness) Snapshot() speechtotext.SpeechPreparationState {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.state
}

// Subscribe registers an invalidation callback and returns its disposer.
func (r *CloudReadiness) Subscribe(listener func()) func() {
	r.mu.Lock()
	defer r.mu.Unlock()
	id := r.next
	r.next++
	r.listeners[id] = listener
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		delete(r.listeners, id)
	}
}

// Prepare re-inspects the credentials; cloud recognition has no resources to
// download.
func (r *CloudReadiness) Prepare(speechtotext.SpeechPreparationOptions) error {
	go r.Refresh()
	return nil
}

// Cancel is a no-op: nothing runs between inspections, so there is no
// preparation to cancel.
func (r *CloudReadiness) Cancel() error { return nil }

// Refresh runs the inspection; an older inspection that settles later is
// discarded, and a failure publishes `failed`. It returns after this
// inspection settles.
func (r *CloudReadiness) Refresh() {
	r.mu.Lock()
	r.generation++
	generation := r.generation
	r.mu.Unlock()
	next, err := r.inspection()
	if err != nil {
		next = speechtotext.SpeechPreparationState{Phase: speechtotext.PhaseFailed, Message: err.Error()}
	}
	r.mu.Lock()
	if generation != r.generation || r.closed {
		r.mu.Unlock()
		return
	}
	r.state = next
	listeners := make([]func(), 0, len(r.listeners))
	for _, listener := range r.listeners {
		listeners = append(listeners, listener)
	}
	r.mu.Unlock()
	for _, listener := range listeners {
		listener()
	}
}

// Dispose stops publishing; later inspections settle without notifying.
func (r *CloudReadiness) Dispose() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	clear(r.listeners)
}
