// Port of DSH packages/session/session-persistence-jsonl/src/lease.ts.
//
// The cross-process single-writer lease of one session directory. POSIX holds
// a non-blocking exclusive flock(2) on `session.lock` (the same file and
// mechanism as DSH's @deepseek-ai/node-addon-system/flock, so a DSH process
// and a ZeoKeel process exclude each other); Windows holds DSH's named kernel
// semaphore derived from the lock path (lease_windows.go).

package sessionpersistencejsonl

import (
	"sync"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
)

// LeaseFilename is the per-session lock file name.
const LeaseFilename = "session.lock"

// SessionWriteLease is one held cross-process write lease.
type SessionWriteLease struct {
	once sync.Once
	held heldLock
	err  error
}

// leaseRefusals are Go-only test seams standing in for DSH lease.spec.ts's
// module mocks of node:fs/promises and the flock addon: an injected refusal is
// the only deterministic way to exercise the error paths on POSIX. They are
// nil in production.
var leaseRefusals struct {
	open       func(path string) error
	tryLock    func(fd int) error
	beforeStat func(path string)
	stat       func(path string) error
	released   func() error
}

// AcquireSessionWriteLease takes the lease of dir or fails with
// *SessionAlreadyOwnedError when another holder has it.
func AcquireSessionWriteLease(dir string, id session.SessionID) (*SessionWriteLease, error) {
	held, err := acquireLock(dir, id)
	if err != nil {
		return nil, err
	}
	return &SessionWriteLease{held: held}, nil
}

// Release drops the lease; idempotent.
func (l *SessionWriteLease) Release() error {
	l.once.Do(func() {
		l.err = l.held.release()
		if hook := leaseRefusals.released; hook != nil {
			// Like DSH's spy: the real release ran, then the failure surfaces.
			if err := hook(); err != nil {
				l.err = err
			}
		}
	})
	return l.err
}

type heldLock interface{ release() error }

func alreadyOwned(id session.SessionID) error {
	return &sessionpersistence.SessionAlreadyOwnedError{SessionID: id}
}
