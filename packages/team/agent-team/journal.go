// Port of DSH packages/team/agent-team/src/journal.ts.
//
// Serialized Team transactions over the exact live Lead Session log.

package agentteam

import (
	"context"
	"errors"
	"strconv"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// TeamJournal owns per-Lead transaction order and committed Team event
// publication.
type TeamJournal struct {
	ctx        cordis.Context
	projection *sessionprojection.ProjectionHandle[*TeamProjectionState]
	mu         sync.Mutex
	tails      map[session.SessionID]*journalTail
}

// journalTail is one Lead's FIFO transaction queue.
type journalTail struct {
	mu   sync.Mutex
	refs int
}

// NewTeamJournal creates the journal for one Team service.
func NewTeamJournal(ctx cordis.Context, projection *sessionprojection.ProjectionHandle[*TeamProjectionState]) *TeamJournal {
	return &TeamJournal{ctx: ctx, projection: projection, tails: map[session.SessionID]*journalTail{}}
}

// state reads authoritative Team state for one exact live Lead.
func (j *TeamJournal) state(root agent.Agent) (*TeamProjectionState, error) {
	projection := j.projection.StateOf(root.Session())
	if projection == nil {
		return nil, NewTeamError("Agent Teams state is unavailable", CodeStateCorrupt)
	}
	if projection.Failure != "" {
		return nil, NewTeamError(projection.Failure, CodeStateCorrupt)
	}
	return projection, nil
}

// transact serializes one Lead's mutation operation behind the operations
// queued before it.
func transact[T any](j *TeamJournal, rootID session.SessionID, operation func() (T, error)) (T, error) {
	j.mu.Lock()
	tail := j.tails[rootID]
	if tail == nil {
		tail = &journalTail{}
		j.tails[rootID] = tail
	}
	tail.refs++
	j.mu.Unlock()

	tail.mu.Lock()
	defer func() {
		tail.mu.Unlock()
		j.mu.Lock()
		tail.refs--
		if tail.refs == 0 && j.tails[rootID] == tail {
			delete(j.tails, rootID)
		}
		j.mu.Unlock()
	}()
	return operation()
}

// appendAndFlush appends and flushes one task revision.
func (j *TeamJournal) appendAndFlush(root agent.Agent, task TeamTaskSnapshot) error {
	if _, err := root.Session().Append(EventTask, TeamTaskEvent{Version: 2, TeamID: NewTeamID(root.ID()), Task: task}, nil); err != nil {
		return err
	}
	participated := false
	flushErr := error(nil)
	if store, ok := cordis.Get(j.ctx, session.Key); ok && store != nil {
		participated, flushErr = store.Flush(context.Background(), root.Session())
	}
	if !participated && flushErr == nil {
		flushErr = errors.New("No session durability listener participated")
	}
	if flushErr != nil {
		return NewTeamErrorCause(
			`task "`+task.ID+`" revision `+strconv.FormatInt(task.Revision, 10)+` is visible, but persistence was not confirmed; read the task before retrying`,
			CodeTaskPersistenceUnconfirmed, flushErr)
	}
	return nil
}
