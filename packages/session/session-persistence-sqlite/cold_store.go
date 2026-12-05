// Port of the cold-archive half of DSH
// packages/session/session-persistence-sqlite/src/sqlite.ts (scheduleArchive,
// archiveCandidate, archiveHistory, coldRow, touch, archivedEvents,
// ensureWarm, warm).

package sessionpersistencesqlite

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
)

type archiveCandidate struct {
	sessionKey     int64
	sessionID      session.SessionID
	header         string
	headSegmentID  int64
	inheritedCount int64
	eventCount     int64
	lastOpenedAt   int64
}

func parseCandidate(raw row) (archiveCandidate, error) {
	var c archiveCandidate
	var ok [7]bool
	c.sessionKey, ok[0] = raw.int("session_key")
	var id string
	id, ok[1] = raw["session_id"].(string)
	c.sessionID = session.SessionID(id)
	c.header, ok[2] = raw["header"].(string)
	c.headSegmentID, ok[3] = raw.int("head_segment_id")
	c.inheritedCount, ok[4] = raw.int("inherited_count")
	c.eventCount, ok[5] = raw.int("event_count")
	c.lastOpenedAt, ok[6] = raw.int("last_opened_at")
	for _, valid := range ok {
		if !valid {
			return c, &zodIssue{"candidate", "invalid row"}
		}
	}
	if c.inheritedCount < 0 || c.eventCount <= 0 {
		return c, &zodIssue{"candidate", "invalid counts"}
	}
	return c, nil
}

func (s *SqliteStore) hasHandle(id session.SessionID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for handle := range s.handles {
		if handle.header.ID == id {
			return true
		}
	}
	return false
}

// scheduleArchive archives idle unshared root Segments in the background.
func (s *SqliteStore) scheduleArchive(db *conn, age time.Duration) {
	stop := s.archiveStop
	s.background.Add(1)
	go func() {
		defer s.background.Done()
		var after int64
		for {
			if stop.Err() != nil || s.assertHealthy() != nil {
				return
			}
			cutoff := time.Now().Add(-age).UnixMilli()
			var raw []row
			s.compaction.RLock()
			err := s.withDB(db, func() (err error) {
				raw, err = db.all(s.sql("cold/candidates"), after, cutoff, cutoff, archiveBatch)
				return
			})
			s.compaction.RUnlock()
			if err != nil {
				if stop.Err() == nil {
					s.opts.ReportArchive(err)
				}
				return
			}
			for _, value := range raw {
				if stop.Err() != nil {
					return
				}
				candidate, err := parseCandidate(value)
				if err != nil {
					s.opts.ReportArchive(err)
					return
				}
				after = candidate.sessionKey
				if err := s.archiveCandidate(stop, db, candidate); err != nil {
					if stop.Err() != nil {
						return
					}
					if !isOwned(err) {
						s.opts.ReportArchive(err)
					}
				}
			}
			wait := time.Duration(0)
			if len(raw) < archiveBatch {
				after = 0
				wait = archiveInterval
			}
			select {
			case <-time.After(wait):
			case <-stop.Done():
				return
			}
		}
	}()
}

func (s *SqliteStore) archiveCandidate(ctx context.Context, db *conn, candidate archiveCandidate) error {
	id := candidate.sessionID
	if s.hasHandle(id) {
		return nil
	}
	header, err := s.parseHeader(id, candidate.header)
	if err != nil {
		return err
	}
	if err := s.ensureDirectory(s.archiveDir); err != nil {
		return err
	}
	history := func(yield func(session.SessionEvent) error) error {
		defer func() {
			if !s.hasHandle(id) {
				s.mu.Lock()
				delete(s.chains, id)
				s.mu.Unlock()
			}
		}()
		for offset := int64(0); offset < candidate.eventCount; offset += codecGroupEvents {
			var cold *coldArchive
			if err := s.withDB(db, func() (err error) { cold, err = s.coldRow(db, id); return }); err != nil {
				return err
			}
			if cold != nil {
				return nil
			}
			events, err := s.read(ctx, header, int(offset), int(min(codecGroupEvents, candidate.eventCount-offset)))
			if err != nil {
				return err
			}
			for _, event := range events {
				if err := yield(event); err != nil {
					return err
				}
			}
		}
		return nil
	}
	archive, err := archiveSession(ctx, s.archiveDir, header, session.SessionLogOffset(candidate.inheritedCount), history, int(candidate.eventCount))
	if err != nil || archive == nil {
		return err
	}
	retained := false
	lease, err := s.acquireWriteLease(header, false)
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		err = s.commit(db, func() error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if s.hasHandle(id) {
				return nil
			}
			changed, err := db.run(s.sql("cold/record"), archive.Archive, archive.SHA256, archive.Bytes,
				string(id), candidate.headSegmentID, candidate.eventCount, candidate.lastOpenedAt)
			if err != nil || changed == 0 {
				return err
			}
			evicted, err := db.run(s.sql("cold/evict"), candidate.headSegmentID)
			if err != nil {
				return err
			}
			if evicted != candidate.eventCount {
				return harness("Cold Segment changed during eviction", "SESSION_STORAGE_CORRUPT", nil)
			}
			retained = true
			return nil
		})
	}
	// An unknown COMMIT outcome retains the file: the database may already refer to it.
	if lease != nil {
		if releaseErr := lease.Release(); releaseErr != nil && err == nil {
			err = releaseErr
		}
	}
	if !retained && s.assertHealthy() == nil {
		s.removeArchive(archive.Archive)
	}
	return err
}

// coldRow reads the cold archive locator of one Session; caller holds dbMu.
func (s *SqliteStore) coldRow(db *conn, id session.SessionID) (*coldArchive, error) {
	raw, err := db.get(s.sql("cold/archive-by-session"), string(id))
	if err != nil || raw == nil {
		return nil, err
	}
	archive, err := parseArchiveRow(raw)
	if err != nil {
		return nil, corruption(fmt.Sprintf(`session "%s": stored SQLite cold archive metadata is invalid`, id), err)
	}
	return &archive, nil
}

func (s *SqliteStore) removeArchive(name string) {
	inner := func() error { return os.Remove(filepath.Join(s.archiveDir, name+".jsonl.zst")) }
	if hook := archiveRemoveHook(); hook != nil {
		inner = func() error { return hook(inner) }
	}
	if err := inner(); err != nil && !errors.Is(err, os.ErrNotExist) {
		s.opts.ReportArchive(err)
	}
}

// archiveRemoveSeams is a Go-only test seam standing in for the vitest spy
// cold.spec.ts installs on `node:fs/promises`'s `rm`: it refuses one archive
// removal, as a failing unlink would. Nil in production.
var archiveRemoveSeams struct {
	mu    sync.RWMutex
	inner func(func() error) error
}

// setArchiveRemoveSeam installs or clears the archive-removal override.
func setArchiveRemoveSeam(hook func(inner func() error) error) {
	archiveRemoveSeams.mu.Lock()
	defer archiveRemoveSeams.mu.Unlock()
	archiveRemoveSeams.inner = hook
}

func archiveRemoveHook() func(inner func() error) error {
	archiveRemoveSeams.mu.RLock()
	defer archiveRemoveSeams.mu.RUnlock()
	return archiveRemoveSeams.inner
}

// touch advances the idle watermark when archiving is enabled.
func (s *SqliteStore) touch(db *conn, id session.SessionID) error {
	if s.coldAfter <= 0 {
		return nil
	}
	now := time.Now().UnixMilli()
	s.compaction.RLock()
	defer s.compaction.RUnlock()
	err := s.withDB(db, func() error {
		s.mu.Lock()
		closing := s.closing
		s.mu.Unlock()
		if closing {
			return nil
		}
		_, err := db.run(s.sql("cold/touch"), now, string(id), now-archiveInterval.Milliseconds())
		return err
	})
	if err != nil {
		if !isBusy(err) {
			return err
		}
		s.opts.ReportArchive(err)
	}
	return nil
}

func (s *SqliteStore) archivedEvents(ctx context.Context, header session.SessionHeader, locator coldArchive, r metadata) ([]session.SessionEvent, error) {
	snapshot, err := readArchive(ctx, s.archiveDir, locator)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var unsupported *sessionpersistence.SessionFormatUnsupportedError
		if errors.As(err, &unsupported) {
			return nil, err
		}
		return nil, corruption(fmt.Sprintf(`Session "%s" cold archive cannot be read`, header.ID), err)
	}
	if !reflect.DeepEqual(headerObject(snapshot.meta).Keys(), headerObject(header).Keys()) || headerJSON(snapshot.meta) != headerJSON(header) ||
		int64(snapshot.inheritedEventCount) != r.inheritedCount || int64(len(snapshot.events)) != r.eventCount {
		return nil, corruption(fmt.Sprintf(`Session "%s" cold archive does not match its SQLite metadata`, header.ID), errors.New("Archive identity or range mismatch"))
	}
	events, err := sessionpersistence.ValidateStoredEvents(header, snapshot.events, &sessionpersistence.SessionLocation{Kind: "sqlite", Path: s.Path})
	if err != nil {
		return nil, err
	}
	if err := sessionpersistence.AssertContiguous(header.ID, events, 0); err != nil {
		return nil, err
	}
	return events, nil
}

// ensureWarm restores a cold Session's payloads inline; nil when the
// Session is not cold. Concurrent callers share one restore (DSH shares it
// with abort reference counting; Go waits on the shared result).
func (s *SqliteStore) ensureWarm(ctx context.Context, db *conn, header session.SessionHeader, r metadata) ([]session.SessionEvent, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	entry := s.warming[header.ID]
	if entry == nil {
		s.mu.Unlock()
		var locator *coldArchive
		if err := s.withDB(db, func() (err error) { locator, err = s.coldRow(db, header.ID); return }); err != nil {
			return nil, err
		}
		if locator == nil {
			return nil, nil
		}
		s.mu.Lock()
		if entry = s.warming[header.ID]; entry == nil {
			entry = &warmEntry{done: make(chan struct{})}
			s.warming[header.ID] = entry
			s.background.Add(1)
			go func() {
				defer s.background.Done()
				entry.events, entry.err = s.warm(s.archiveStop, db, header, r, *locator)
				s.mu.Lock()
				if s.warming[header.ID] == entry {
					delete(s.warming, header.ID)
				}
				s.mu.Unlock()
				close(entry.done)
			}()
		}
	}
	s.mu.Unlock()
	select {
	case <-entry.done:
		return entry.events, entry.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *SqliteStore) warm(ctx context.Context, db *conn, header session.SessionHeader, r metadata, locator coldArchive) ([]session.SessionEvent, error) {
	currentArchive := func() string {
		var current *coldArchive
		_ = s.withDB(db, func() (err error) { current, err = s.coldRow(db, header.ID); return })
		if current == nil {
			return ""
		}
		return current.Archive
	}
	events, err := s.archivedEvents(ctx, header, locator, r)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if checkErr := s.check(); checkErr != nil {
			return nil, checkErr
		}
		if currentArchive() != locator.Archive {
			return nil, nil
		}
		return nil, err
	}
	encoded := s.encodeBatch(events)
	var lease releaser
	defer func() {
		if lease != nil {
			_ = lease.Release()
		}
	}()
	until := time.Now().Add(busyTimeoutMs * time.Millisecond)
	for currentArchive() == locator.Archive {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := s.check(); err != nil {
			return nil, err
		}
		lease, err = s.acquireWriteLease(header, false)
		if err == nil {
			break
		}
		if !isOwned(err) {
			return nil, err
		}
		if time.Now().After(until) {
			return nil, harness("Cold Session is locked by another opener", "SESSION_STORAGE_LOCKED", err)
		}
		if err := sleepCtx(ctx, 50*time.Millisecond); err != nil {
			return nil, err
		}
	}
	if lease == nil {
		return events, nil
	}
	restored := false
	err = s.commit(db, func() error {
		if err := s.check(); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		current, err := s.coldRow(db, header.ID)
		if err != nil || current == nil || current.Archive != locator.Archive {
			return err
		}
		restore := s.sql("cold/restore")
		for _, e := range encoded {
			r := e.row
			changed, err := db.run(restore, r.Codec, r.Data, locator.SegmentID, r.Seq, r.Type, r.Time, r.SurfaceOp, r.SourceSeqs, r.Ignorable)
			if err != nil {
				return err
			}
			if changed != 1 {
				return harness("Cold Segment is incomplete", "SESSION_STORAGE_CORRUPT", nil)
			}
			if err := s.derived.insert(db, locator.SegmentID, r.Seq, e.derived); err != nil {
				return err
			}
		}
		if _, err := db.run(s.sql("cold/forget"), locator.SegmentID); err != nil {
			return err
		}
		now := time.Now().UnixMilli()
		if _, err := db.run(s.sql("cold/touch"), now, string(header.ID), now); err != nil {
			return err
		}
		restored = true
		return nil
	})
	if err != nil {
		if isBusy(err) {
			return nil, s.lockOutcome(err)
		}
		return nil, err
	}
	if restored {
		s.removeArchive(locator.Archive)
	}
	return events, nil
}
