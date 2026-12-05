// Port of DSH packages/workspace/workspace/src/entity.ts.
//
// Package-private workspace entity: the single Workspace implementation.
// Holds a record snapshot that is swapped in place after each durable
// mutation; every write funnels through the private mutate so `updatedAt`
// stamping and invalid-account pruning happen exactly once.

package workspace

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"sync"

	"github.com/zeokeel/zeokeel/packages/core/session"
	storagedomain "github.com/zeokeel/zeokeel/packages/storage/storage-domain"
)

// WorkspaceMoveInvalidError is an InsertSessionBefore request naming a
// session or anchor not on the account (storage failures stay plain errors).
type WorkspaceMoveInvalidError struct{ Message string }

func (e *WorkspaceMoveInvalidError) Error() string { return e.Message }

// ErrorName is the JavaScript `name`.
func (e *WorkspaceMoveInvalidError) ErrorName() string { return "WorkspaceMoveInvalidError" }

// entityHost is the registry-owned machinery an entity mutates through.
type entityHost interface {
	table() (*storagedomain.KvTable, error)
	candidateMatches(id session.SessionID, path string) bool
	readSessionHeader(id session.SessionID) (session.SessionHeader, error)
	sessionHeader(id session.SessionID) session.SessionHeader
	rememberSessionPath(id session.SessionID, path string)
}

// errUnchanged is the chain-slot abort sentinel thrown by the update fn when
// the record needs no change; only mutate observes it.
var errUnchanged = errors.New("workspace record unchanged (internal sentinel)")

// entity is the single Workspace implementation; constructed only by the registry.
type entity struct {
	host entityHost
	id   WorkspaceID

	mu     sync.RWMutex
	record WorkspaceRecord
}

var _ Workspace = (*entity)(nil)

func newEntity(host entityHost, id WorkspaceID, record WorkspaceRecord) *entity {
	return &entity{host: host, id: id, record: record}
}

func (e *entity) snapshot() WorkspaceRecord {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.record
}

func (e *entity) ID() WorkspaceID                 { return e.id }
func (e *entity) Path() string                    { return e.snapshot().Path }
func (e *entity) Title() string                   { return e.snapshot().Title }
func (e *entity) CreatedAt() string               { return e.snapshot().CreatedAt }
func (e *entity) UpdatedAt() string               { return e.snapshot().UpdatedAt }
func (e *entity) recordSnapshot() WorkspaceRecord { return e.snapshot() }

func (e *entity) SessionIDs() []session.SessionID {
	record := e.snapshot()
	out := []session.SessionID{}
	for _, id := range record.SessionIDs {
		if e.host.candidateMatches(id, record.Path) {
			out = append(out, id)
		}
	}
	return out
}

// GetSessionHeaders reads the registry's header index without persistence I/O.
func (e *entity) GetSessionHeaders() []session.SessionHeader {
	ids := e.SessionIDs()
	out := make([]session.SessionHeader, len(ids))
	for i, id := range ids {
		out[i] = e.host.sessionHeader(id)
	}
	return out
}

func (e *entity) SetTitle(title string) error {
	return e.mutate(func(record WorkspaceRecord) (WorkspaceRecord, bool, error) {
		record.Title = title
		return record, true, nil
	})
}

func (e *entity) AttachSession(sessionID session.SessionID) error {
	record := e.snapshot()
	if !slices.Contains(record.SessionIDs, sessionID) {
		header, err := e.host.readSessionHeader(sessionID)
		if err != nil {
			return err
		}
		if header.Cwd == "" {
			return fmt.Errorf("cannot attach session '%s' to workspace '%s': its stored header carries no cwd to validate against", sessionID, record.Path)
		}
		cwd, err := RealpathNormalize(header.Cwd)
		if err != nil {
			return fmt.Errorf("cannot attach session '%s' to workspace '%s': its cwd '%s' does not resolve, so it cannot be validated: %w", sessionID, record.Path, header.Cwd, err)
		}
		isDir, err := statDir(cwd)
		if err != nil {
			return err
		}
		if !isDir {
			return fmt.Errorf("cannot attach session '%s' to workspace '%s': its cwd '%s' is not a directory", sessionID, record.Path, header.Cwd)
		}
		if cwd != record.Path {
			return fmt.Errorf("cannot attach session '%s' to workspace '%s': its cwd resolves to '%s'", sessionID, record.Path, cwd)
		}
		e.host.rememberSessionPath(sessionID, cwd)
	}
	return e.mutate(func(record WorkspaceRecord) (WorkspaceRecord, bool, error) {
		if slices.Contains(record.SessionIDs, sessionID) {
			return record, false, nil
		}
		record.SessionIDs = append([]session.SessionID{sessionID}, record.SessionIDs...)
		return record, true, nil
	})
}

func (e *entity) InsertSessionBefore(sessionID, beforeSessionID session.SessionID) error {
	return e.mutate(func(record WorkspaceRecord) (WorkspaceRecord, bool, error) {
		if !slices.Contains(record.SessionIDs, sessionID) {
			return record, false, &WorkspaceMoveInvalidError{fmt.Sprintf("cannot move session '%s' in workspace '%s': the session is not accounted", sessionID, record.Path)}
		}
		if beforeSessionID != "" && !slices.Contains(record.SessionIDs, beforeSessionID) {
			return record, false, &WorkspaceMoveInvalidError{fmt.Sprintf("cannot move session '%s' before '%s' in workspace '%s': the anchor session is not accounted", sessionID, beforeSessionID, record.Path)}
		}
		if beforeSessionID == sessionID {
			return record, false, nil
		}
		without := slices.DeleteFunc(slices.Clone(record.SessionIDs), func(id session.SessionID) bool { return id == sessionID })
		at := len(without)
		if beforeSessionID != "" {
			at = slices.Index(without, beforeSessionID)
		}
		next := slices.Insert(without, at, sessionID)
		if slices.Equal(next, record.SessionIDs) {
			return record, false, nil
		}
		record.SessionIDs = next
		return record, true, nil
	})
}

func (e *entity) DetachSession(sessionID session.SessionID) error {
	return e.mutate(func(record WorkspaceRecord) (WorkspaceRecord, bool, error) {
		if !slices.Contains(record.SessionIDs, sessionID) {
			return record, false, nil
		}
		record.SessionIDs = slices.DeleteFunc(slices.Clone(record.SessionIDs), func(id session.SessionID) bool { return id == sessionID })
		return record, true, nil
	})
}

// Status is the live directory check; any stat failure means missing-dir and
// the record itself never mutates.
func (e *entity) Status() Status {
	info, err := os.Stat(e.snapshot().Path)
	if err != nil || !info.IsDir() {
		return StatusMissingDir
	}
	return StatusOK
}

// mutate is the single write path: fn runs on the domain write chain with
// the value current at its slot (changed=false is DSH returning `current`
// verbatim), filtered candidates are pruned, `updatedAt` is stamped, and the
// snapshot is swapped. A no-op slot neither writes nor emits.
func (e *entity) mutate(fn func(record WorkspaceRecord) (WorkspaceRecord, bool, error)) error {
	table, err := e.host.table()
	if err != nil {
		return err
	}
	next, err := table.UpdateE(string(e.id), func(value any) (any, error) {
		current, _ := value.(WorkspaceRecord)
		current.SessionIDs = slices.Clone(current.SessionIDs)
		changed, didChange, err := fn(current)
		if err != nil {
			return nil, err
		}
		sessionIDs := []session.SessionID{}
		for _, id := range changed.SessionIDs {
			if e.host.candidateMatches(id, changed.Path) {
				sessionIDs = append(sessionIDs, id)
			}
		}
		if !didChange && len(sessionIDs) == len(current.SessionIDs) {
			return nil, errUnchanged
		}
		changed.SessionIDs = sessionIDs
		changed.UpdatedAt = isoNow()
		return changed, nil
	})
	if errors.Is(err, errUnchanged) {
		return nil
	}
	if err != nil {
		return err
	}
	e.mu.Lock()
	e.record = next.(WorkspaceRecord)
	e.mu.Unlock()
	return nil
}
