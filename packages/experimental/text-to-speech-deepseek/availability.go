// Port of DSH packages/experimental/text-to-speech-deepseek/src/availability.ts.
//
// Synthesis availability derived from the configured DeepSeek credentials; no
// service is contacted.

package texttospeechdeepseek

import (
	"sync"

	texttospeech "github.com/zeokeel/zeokeel/packages/experimental/text-to-speech"
)

// CredentialAvailability is the published credential state. The newest
// inspection wins, and a stopped source publishes nothing.
type CredentialAvailability struct {
	inspect func() (texttospeech.SynthesisAvailability, error)

	mu        sync.Mutex
	current   texttospeech.SynthesisAvailability
	listeners map[*func()]struct{}
	round     uint64
	stopped   bool
}

// NewCredentialAvailability starts unavailable; inspect is the credential
// check, rerun whenever a credential may have changed.
func NewCredentialAvailability(inspect func() (texttospeech.SynthesisAvailability, error)) *CredentialAvailability {
	return &CredentialAvailability{
		inspect: inspect, current: texttospeech.Unavailable(texttospeech.ReasonSignInRequired), listeners: map[*func()]struct{}{},
	}
}

// Snapshot returns the latest published state.
func (a *CredentialAvailability) Snapshot() texttospeech.SynthesisAvailability {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.current
}

// Subscribe registers an invalidation callback and returns its disposer.
func (a *CredentialAvailability) Subscribe(listener func()) func() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.listeners[&listener] = struct{}{}
	return func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		delete(a.listeners, &listener)
	}
}

// Refresh inspects the credentials and publishes the result; a failed
// inspection publishes `failed`. It returns after this inspection settles,
// whether or not a newer one replaced it.
func (a *CredentialAvailability) Refresh() {
	a.mu.Lock()
	a.round++
	round := a.round
	a.mu.Unlock()
	next, err := a.inspect()
	if err != nil {
		next = texttospeech.Failed(err.Error())
	}
	a.mu.Lock()
	if round != a.round || a.stopped {
		a.mu.Unlock()
		return
	}
	a.current = next
	listeners := make([]func(), 0, len(a.listeners))
	for listener := range a.listeners {
		listeners = append(listeners, *listener)
	}
	a.mu.Unlock()
	for _, listener := range listeners {
		listener()
	}
}

// Stop stops publishing; inspections still running settle without notifying.
func (a *CredentialAvailability) Stop() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.stopped = true
	clear(a.listeners)
}
