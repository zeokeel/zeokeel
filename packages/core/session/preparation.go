// Port of DSH packages/core/session/src/preparation.ts.
//
// Ownership of one unpublished Session before registry publication.

package session

import "sync"

// SessionPreparationOptions configures a preparation whose provider retains
// unpublished state.
type SessionPreparationOptions struct {
	// Release releases provider-owned state when the Session was not published.
	Release func()
}

// SessionPreparation is one exact unpublished Session and the provider state
// that keeps it usable. Dispose is synchronous and idempotent (DSH
// Symbol.dispose).
type SessionPreparation struct {
	// Session is the exact Session to use for setup and publication.
	Session *Session
	options SessionPreparationOptions
	once    sync.Once
}

// NewSessionPreparation wraps an unpublished Session in one preparation lifetime.
func NewSessionPreparation(session *Session, options *SessionPreparationOptions) *SessionPreparation {
	p := &SessionPreparation{Session: session}
	if options != nil {
		p.options = *options
	}
	return p
}

// Dispose releases provider state once when this preparation leaves its caller.
func (p *SessionPreparation) Dispose() {
	p.once.Do(func() {
		if p.options.Release != nil {
			p.options.Release()
		}
	})
}
