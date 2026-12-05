// Go-only: the pre-commit validation point behind DSH's `internal/dispatch`
// veto of `session/event` (see PARITY.md, deviation 9). DSH's fence in
// `packages/terminal/terminal-bash/src/index.ts` throws from a global
// `internal/dispatch` hook before the candidate enters the log; the Go kernel's
// dispatch hook is observe-only and `session/event` is published after the
// commit, so the veto lives on the Session itself, at the same point in the
// append sequence (after surface validation, before the log changes).

package session

import "sync"

// AppendVeto inspects the frozen candidate event before it enters the log and
// refuses the append by returning an error; the log and surface stay unchanged
// and the error reaches the append caller (DSH: a throwing `internal/dispatch`
// listener). A veto runs while appends are serialized and with no Session lock
// held, so it may read the Session (snapshotEvents, projections) but must not
// append to it.
type AppendVeto func(s *Session, event SessionEvent) error

type appendVetoEntry struct{ veto AppendVeto }

// AddAppendVeto registers a pre-commit veto and returns an idempotent disposer
// that removes it. Vetoes run in registration order and the first error
// refuses the append. Registration changes during an append take effect on the
// next append, matching DSH's per-publication listener snapshot.
func (s *Session) AddAppendVeto(veto AppendVeto) (remove func()) {
	if veto == nil {
		return func() {}
	}
	entry := &appendVetoEntry{veto: veto}
	s.vetoMu.Lock()
	s.vetoes = append(s.vetoes, entry)
	s.vetoMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			s.vetoMu.Lock()
			defer s.vetoMu.Unlock()
			for i, candidate := range s.vetoes {
				if candidate == entry {
					s.vetoes = append(s.vetoes[:i], s.vetoes[i+1:]...)
					return
				}
			}
		})
	}
}

// runAppendVetoes runs the registered vetoes against one candidate. Called
// from commit with appendMu held and stateMu released.
func (s *Session) runAppendVetoes(event SessionEvent) error {
	s.vetoMu.Lock()
	if len(s.vetoes) == 0 {
		s.vetoMu.Unlock()
		return nil
	}
	vetoes := make([]AppendVeto, len(s.vetoes))
	for i, entry := range s.vetoes {
		vetoes[i] = entry.veto
	}
	s.vetoMu.Unlock()
	for _, veto := range vetoes {
		if err := veto(s, event); err != nil {
			return err
		}
	}
	return nil
}
