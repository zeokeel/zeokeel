// Port of DSH packages/session/session-persistence-sqlite/src/sqlite.ts.
//
// SQLite event rows keyed by Session id, projected through SessionPersistence
// handles. DSH runs on one event loop; Go serializes connection use with
// dbMu and guards the in-memory tables with mu (lock order: dbMu → mu).

package sessionpersistencesqlite

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	jsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
)

const (
	// busyTimeoutMs is the SQLite busy handler wait shared by every opener.
	busyTimeoutMs = 5000
	// liveWriteBatchMaxDelay matches the JSONL backend.
	liveWriteBatchMaxDelay = 200 * time.Millisecond
	// liveWriteBatchMaxEvents bounds one handle's batch.
	liveWriteBatchMaxEvents = 256
	// rebuildBusyRetry is the pause before a derived-table rebuild retries a locked database.
	rebuildBusyRetry = time.Second
	archiveInterval  = time.Hour
	archiveBatch     = 32
	codecGroupEvents = 256
	// commitGroupMaxEvents bounds one group commit (DSH COMMIT_GROUP_MAX_EVENTS).
	commitGroupMaxEvents = 1024
	// commitCoalescePoll/Max bound the wait that lets concurrent writers join a
	// group. DSH yields to its event loop once before taking a group, so every
	// append already admitted in that turn shares the transaction; Go has no
	// single event loop, so the drain waits until no append is still encoding
	// and a poll observed no new arrival. DSH has no numeric counterpart: its
	// wait is one event-loop turn, not a duration. Max is therefore a Go-only
	// bound — far above the handful of polls a healthy round needs, so it does
	// not split a round that is still arriving, and finite so a round that can
	// never complete cannot pin the drain (and every append behind it) forever.
	commitCoalescePoll = 500 * time.Microsecond
	commitCoalesceMax  = 2 * time.Second
)

// leaseAcquiredHook and restoreReadHook are Go-only seams standing in for
// DSH open-lifecycle.spec.ts's vitest spies: cancellation arriving right after
// a lease is acquired and right after the write-open restore read. Nil in
// production.
var (
	leaseAcquiredHook func(header session.SessionHeader)
	restoreReadHook   func()
)

// appendGroupBarrier is a Go-only test seam: when set, the drain keeps polling
// a stable queue until the barrier reports that every expected batch is
// admitted, which pins exactly which batches share one group commit.
var appendGroupBarrier func(queued int) bool

// Recovery is how an open recovers a database it cannot use: `replace`
// (default) moves a damaged file aside, `report` refuses.
type Recovery string

// Recovery modes.
const (
	RecoveryReplace Recovery = "replace"
	RecoveryReport  Recovery = "report"
)

// replaceDatabase tags one open that must replace its damaged file.
type replaceDatabase struct{ wrapped error }

func (e *replaceDatabase) Error() string { return e.wrapped.Error() }
func (e *replaceDatabase) Unwrap() error { return e.wrapped }

// metadata is one `session_heads` row.
type metadata struct {
	header          string
	eventCount      int64
	baseSeq         int64
	headSegmentID   int64
	headSegmentUUID string
	inheritedCount  int64
}

// segment is one `segment_extents` row.
type segment struct {
	id         int64
	uuid       string
	parentID   *int64
	baseSeq    int64
	eventCount int64
}

// encodedEvent is one event encoded before its transaction.
type encodedEvent struct {
	row     eventRow
	derived []derivedRow
}

// releaser is a held lease.
type releaser interface{ Release() error }

type releaseFunc func() error

func (f releaseFunc) Release() error { return f() }

// SqliteStoreOptions are the resolved settings and provider callbacks.
type SqliteStoreOptions struct {
	Path                 string
	LegacyRoot           string
	Compression          EventCompression
	SQL                  SqlFiles
	Derivations          []*Derivation
	Publish              func(id session.SessionID) error
	AcquireCreationLease func(header session.SessionHeader) (releaser, error)
	Report               func(id session.SessionID, err error)
	ReportDerivation     func(DerivationFailure)
	ReportUpgrade        func(from, to int)
	ReportSetAside       func(detail string, err error)
	ReportRecovery       func(detail string)
	Recovery             Recovery
	ColdAfterDays        int
	ReportArchive        func(err error)
}

type pendingCreate struct {
	header         session.SessionHeader
	inheritedCount int64
	head           string
}

type chain struct {
	head  int64
	nodes map[int64]segment
}

type warmEntry struct {
	done   chan struct{}
	events []session.SessionEvent
	err    error
}

// SqliteStore is Session persistence over private predecessor-linked
// Segments in one SQLite database.
type SqliteStore struct {
	Path        string
	opts        SqliteStoreOptions
	derived     *DerivedTables
	coldAfter   time.Duration
	archiveDir  string
	archiveStop context.Context
	stopArchive context.CancelFunc
	background  sync.WaitGroup

	initMu    sync.Mutex
	db        *conn
	upgrading bool

	dbMu       sync.Mutex
	compaction sync.RWMutex

	appendMu       sync.Mutex
	appendQueue    []*pendingAppend
	appendInFlight int
	appendDraining bool

	mu             sync.Mutex
	failure        error
	closing        bool
	closeDone      chan struct{}
	closeErr       error
	compacting     bool
	pendingCreates map[session.SessionID]pendingCreate
	creating       map[session.SessionID]bool
	chains         map[session.SessionID]*chain
	handles        map[*SqliteSessionHandle]bool
	writers        map[session.SessionID]*SqliteSessionHandle
	warming        map[session.SessionID]*warmEntry
	directorySyncs map[string]bool
}

// NewSqliteStore builds a store; the database opens on first use.
func NewSqliteStore(options SqliteStoreOptions) *SqliteStore {
	if options.Recovery == "" {
		options.Recovery = RecoveryReplace
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &SqliteStore{Path: options.Path, opts: options, archiveDir: options.Path + ".cold", archiveStop: ctx, stopArchive: cancel,
		pendingCreates: map[session.SessionID]pendingCreate{}, creating: map[session.SessionID]bool{},
		chains: map[session.SessionID]*chain{}, handles: map[*SqliteSessionHandle]bool{},
		writers: map[session.SessionID]*SqliteSessionHandle{}, warming: map[session.SessionID]*warmEntry{}, directorySyncs: map[string]bool{}}
	s.derived = NewDerivedTables(options.Derivations, options.ReportDerivation, options.SQL)
	if options.ColdAfterDays > 0 {
		s.coldAfter = time.Duration(options.ColdAfterDays) * 24 * time.Hour
	}
	return s
}

func (s *SqliteStore) sql(name string) string { return s.opts.SQL.Text(name) }

func (s *SqliteStore) parseHeader(id session.SessionID, text string) (session.SessionHeader, error) {
	value, err := sf.ParseJSON([]byte(text))
	if err != nil {
		return session.SessionHeader{}, corruption(fmt.Sprintf(`session "%s": stored SQLite header is not valid JSON`, id), err)
	}
	var version sf.Value = sf.Undefined
	if o, ok := sf.AsObject(value); ok {
		version = o.At("version")
	}
	if !sf.IsSafeInteger(version) {
		return session.SessionHeader{}, corruption(fmt.Sprintf(`session "%s": stored SQLite header has no valid version`, id), errors.New("missing or invalid session version"))
	}
	if n, _ := sf.AsNumber(version); int(n) != session.SessionFormatVersion {
		return session.SessionHeader{}, &sessionpersistence.SessionFormatUnsupportedError{Message: sessionpersistence.SessionFormatVersionRefusal(string(id), int(n))}
	}
	header, err := decodeHeader(value)
	if err != nil {
		return session.SessionHeader{}, corruption(fmt.Sprintf(`session "%s": stored SQLite header is invalid`, id), err)
	}
	return header, nil
}

func (s *SqliteStore) assertHealthy() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.failure
}

func (s *SqliteStore) setFailure(err error) {
	s.mu.Lock()
	s.failure = err
	s.mu.Unlock()
}

func (s *SqliteStore) check() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		return harness("SQLite persistence is closing", "SESSION_STORAGE_CLOSED", nil)
	}
	return s.failure
}

func (s *SqliteStore) isReady() bool {
	s.initMu.Lock()
	defer s.initMu.Unlock()
	return s.db != nil
}

// database opens (once) and returns the connection.
func (s *SqliteStore) database() (*conn, error) {
	if err := s.assertHealthy(); err != nil {
		return nil, err
	}
	s.initMu.Lock()
	defer s.initMu.Unlock()
	if s.db != nil {
		return s.db, nil
	}
	db, err := s.initialize()
	if err != nil {
		// A failed upgrade fails the same way on unchanged data.
		if s.upgrading {
			s.setFailure(err)
		}
		return nil, err
	}
	s.db = db
	return db, nil
}

func (s *SqliteStore) databaseFileExists() (bool, error) {
	if _, err := os.Stat(s.Path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func (s *SqliteStore) exists() (bool, error) {
	if s.isReady() {
		return true, nil
	}
	return s.databaseFileExists()
}

// HasDatabase reports whether the database file exists without opening it.
func (s *SqliteStore) HasDatabase() (bool, error) { return s.exists() }

// AssertRoutingDatabase refuses to use or create a database while routing
// records claim one that is missing (`report`), or reports and ignores them
// (`replace`).
func (s *SqliteStore) AssertRoutingDatabase() error {
	if s.isReady() {
		return nil
	}
	return s.assertRoutingDatabase()
}

func (s *SqliteStore) assertRoutingDatabase() error {
	if ok, err := s.databaseFileExists(); err != nil || ok {
		return err
	}
	entries, err := os.ReadDir(filepath.Join(s.opts.LegacyRoot, ".segments"))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	orphaned := 0
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".json") {
			orphaned++
		}
	}
	if orphaned == 0 {
		return nil
	}
	if ok, err := s.databaseFileExists(); err != nil || ok {
		return err
	}
	if s.opts.Recovery == RecoveryReplace {
		s.opts.ReportRecovery(fmt.Sprintf(`SQLite Session database "%s" is missing while %d routing record(s) remain; `, s.Path, orphaned) +
			"a new empty database replaces it. The Sessions those records name stay recoverable from a backup, because the " +
			"records are kept and a restored database is read through them")
		return nil
	}
	return harness("The Segment database is missing but routing records remain; restore the database before using Sessions", "SESSION_STORAGE_MISSING", nil)
}

// initialize prepares the database; a damaged file is moved aside under
// `replace` and a new one created.
func (s *SqliteStore) initialize() (*conn, error) {
	db, err := s.openDatabase()
	if err == nil {
		return db, nil
	}
	var replace *replaceDatabase
	if !errors.As(err, &replace) {
		return nil, err
	}
	if !s.setAside() {
		return nil, replace.wrapped
	}
	return s.openDatabase()
}

// setAside moves a damaged database, its journal, archives and the routing
// records that name it aside.
func (s *SqliteStore) setAside() bool {
	stamp := strings.NewReplacer(":", "-", ".", "-").Replace(time.Now().UTC().Format("2006-01-02T15:04:05.000Z"))
	aside := s.Path + ".unreadable-" + stamp
	for _, move := range [][2]string{{s.Path, aside}, {s.Path + "-wal", aside + "-wal"}, {s.Path + "-shm", aside + "-shm"}, {s.archiveDir, aside + ".cold"}} {
		if err := os.Rename(move[0], move[1]); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false
		}
	}
	records := filepath.Join(s.opts.LegacyRoot, ".segments")
	if entries, err := os.ReadDir(records); err == nil {
		for _, entry := range entries {
			name := entry.Name()
			if !strings.HasSuffix(name, ".json") {
				continue
			}
			if err := os.Rename(filepath.Join(records, name), filepath.Join(records, name+".unreadable-"+stamp)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return false
			}
		}
	}
	s.opts.ReportRecovery(fmt.Sprintf(`SQLite Session database "%s" cannot be read; it and the routing records naming its `, s.Path) +
		fmt.Sprintf(`Sessions were moved to "%s". A new empty database replaces it, and the moved files hold every `, filepath.Base(aside)) +
		"stored Session")
	return true
}

func (s *SqliteStore) lockOutcome(err error) error {
	return harness(fmt.Sprintf(`SQLite Session database "%s" is locked by another process, which may be writing it; `, s.Path)+
		"close every other DSH process that uses this storage root and open the Session again", "SESSION_STORAGE_LOCKED", err)
}

// openDatabase opens, creates, and validates the configured database.
func (s *SqliteStore) openDatabase() (*conn, error) {
	if err := s.assertRoutingDatabase(); err != nil {
		return nil, err
	}
	if err := s.ensureDirectory(filepath.Dir(s.Path)); err != nil {
		return nil, err
	}
	if err := s.ensureDirectory(filepath.Join(s.opts.LegacyRoot, ".segments")); err != nil {
		return nil, err
	}
	if file, err := os.OpenFile(s.Path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600); err == nil {
		_ = file.Close()
	} else if !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	db, err := s.configure()
	if err == nil {
		return db, nil
	}
	if isHarness(err) || isCorruptionOrUnsupported(err) {
		return nil, err
	}
	if isBusy(err) {
		return nil, s.lockOutcome(err)
	}
	if isUnreadable(err) {
		damaged := corruption(fmt.Sprintf(`SQLite persistence database "%s" is unreadable`, s.Path), err)
		if s.opts.Recovery == RecoveryReplace {
			return nil, &replaceDatabase{wrapped: damaged}
		}
		return nil, damaged
	}
	return nil, err
}

func (s *SqliteStore) configure() (*conn, error) {
	db, err := openConn(s.Path, busyTimeoutMs)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*conn, error) { _ = db.close(); return nil, err }
	// A 16 KiB page cuts the padding large `data` values leave at the end of
	// a page; WAL requires the change before the first write.
	if _, err := db.exec("PRAGMA foreign_keys = ON; PRAGMA synchronous = FULL; PRAGMA page_size = 16384; PRAGMA journal_size_limit = 67108864;"); err != nil {
		return fail(err)
	}
	deadline := time.Now().Add(busyTimeoutMs * time.Millisecond)
	for {
		_, err := db.exec("PRAGMA journal_mode = WAL")
		if err == nil {
			break
		}
		if !isBusy(err) {
			return fail(err)
		}
		if time.Now().After(deadline) {
			return fail(s.lockOutcome(err))
		}
		time.Sleep(time.Millisecond)
	}
	err = s.transaction(db, func() error {
		if err := prepareSchema(db, MigrationOptions{Path: s.Path, Compression: s.opts.Compression, SQL: s.opts.SQL,
			OnStep: func(step Migration) {
				s.upgrading = true
				s.opts.ReportUpgrade(step.From, step.To)
			},
			OnSetAside: s.opts.ReportSetAside}, Migrations); err != nil {
			return err
		}
		any, err := db.get(s.sql("store/any-event"))
		if err != nil {
			return err
		}
		return s.derived.install(db, any != nil)
	}, "IMMEDIATE")
	if err != nil {
		return fail(err)
	}
	s.upgrading = false
	s.scheduleRebuild(db)
	if s.coldAfter > 0 {
		s.scheduleArchive(db, s.coldAfter)
	}
	return db, nil
}

// transaction runs operation in BEGIN mode … COMMIT; an unknown outcome
// poisons the store.
func (s *SqliteStore) transaction(db *conn, operation func() error, mode string) error {
	if err := s.assertHealthy(); err != nil {
		return err
	}
	if _, err := db.exec("BEGIN " + mode); err != nil {
		return err
	}
	if err := operation(); err != nil {
		if db.isTransaction() {
			if _, rollbackErr := db.exec("ROLLBACK"); rollbackErr != nil {
				failure := unknownOutcome(aggregate("SQLite operation and rollback failed", err, rollbackErr))
				s.setFailure(failure)
				return failure
			}
		}
		return err
	}
	if _, commitErr := db.exec("COMMIT"); commitErr != nil {
		failure := unknownOutcome(commitErr)
		if db.isTransaction() {
			if _, rollbackErr := db.exec("ROLLBACK"); rollbackErr != nil {
				failure = unknownOutcome(aggregate("SQLite COMMIT and ROLLBACK failed", commitErr, rollbackErr))
			}
		}
		s.setFailure(failure)
		return failure
	}
	return nil
}

// withDB runs fn with exclusive use of the connection.
func (s *SqliteStore) withDB(db *conn, fn func() error) error {
	s.dbMu.Lock()
	defer s.dbMu.Unlock()
	return fn()
}

// commit waits for compaction, then runs one immediate transaction.
func (s *SqliteStore) commit(db *conn, write func() error) error {
	s.compaction.RLock()
	defer s.compaction.RUnlock()
	if err := s.assertHealthy(); err != nil {
		return err
	}
	return s.withDB(db, func() error { return s.transaction(db, write, "IMMEDIATE") })
}

func (s *SqliteStore) parseMetadata(raw row, id session.SessionID) (metadata, error) {
	var m metadata
	var ok [6]bool
	m.header, ok[0] = raw["header"].(string)
	m.eventCount, ok[1] = raw.int("event_count")
	m.baseSeq, ok[2] = raw.int("base_seq")
	m.headSegmentID, ok[3] = raw.int("head_segment_id")
	m.headSegmentUUID, ok[4] = raw["head_segment_uuid"].(string)
	m.inheritedCount, ok[5] = raw.int("inherited_count")
	for _, valid := range ok {
		if !valid {
			return m, corruption(fmt.Sprintf(`session "%s": stored SQLite Session metadata is invalid`, id), &zodIssue{"metadata", "invalid row"})
		}
	}
	if m.eventCount < 0 || m.baseSeq < 0 || m.inheritedCount < 0 {
		return m, corruption(fmt.Sprintf(`session "%s": stored SQLite Session metadata is invalid`, id), &zodIssue{"metadata", "negative count"})
	}
	return m, nil
}

// row reads one Session's metadata; caller holds dbMu.
func (s *SqliteStore) row(db *conn, id session.SessionID) (*metadata, error) {
	if err := s.assertHealthy(); err != nil {
		return nil, err
	}
	raw, err := db.get(s.sql("store/session-by-id"), string(id))
	if err != nil || raw == nil {
		return nil, err
	}
	m, err := s.parseMetadata(raw, id)
	if err != nil {
		return nil, err
	}
	return &m, nil
}

func parseSegment(raw row) (segment, bool) {
	var sg segment
	var ok1, ok2, ok3, ok4 bool
	sg.id, ok1 = raw.int("segment_id")
	sg.uuid, ok2 = raw["segment_uuid"].(string)
	sg.baseSeq, ok3 = raw.int("base_seq")
	sg.eventCount, ok4 = raw.int("event_count")
	if !ok1 || !ok2 || !ok3 || !ok4 || sg.eventCount < 0 || sg.baseSeq < 0 {
		return sg, false
	}
	if raw.isNull("parent_id") {
		return sg, sg.baseSeq == 0
	}
	parent, ok := raw.int("parent_id")
	if !ok {
		return sg, false
	}
	sg.parentID = &parent
	return sg, true
}

func (s *SqliteStore) segment(db *conn, id int64) (segment, error) {
	raw, err := db.get(s.sql("store/segment-by-id"), id)
	if err != nil {
		return segment{}, err
	}
	if raw == nil {
		return segment{}, harness("Session references a missing segment", "SESSION_STORAGE_CORRUPT", nil)
	}
	sg, ok := parseSegment(raw)
	if !ok {
		return segment{}, corruption(fmt.Sprintf("stored SQLite segment %d metadata is invalid", id), &zodIssue{"segment", "invalid row"})
	}
	return sg, nil
}

func (s *SqliteStore) parents(db *conn, id, offset int64, nodes map[int64]segment) error {
	rows, err := db.all(s.sql("store/segment-ancestors"), id, offset)
	if err != nil {
		return err
	}
	for _, raw := range rows {
		sg, ok := parseSegment(raw)
		if !ok {
			return corruption("Stored SQLite predecessor metadata is invalid", &zodIssue{"segment", "invalid row"})
		}
		nodes[sg.id] = sg
	}
	return nil
}

func (s *SqliteStore) newSegment(db *conn, uuid string, parent *segment, end int64) (int64, error) {
	var base int64
	var parentID any
	if parent != nil {
		base = parent.baseSeq + end
		parentID = parent.id
	}
	return db.insert(s.sql("store/insert-segment"), uuid, parentID, base)
}

func (s *SqliteStore) insertSession(db *conn, header session.SessionHeader, head, inheritedCount int64, encoded []encodedEvent) error {
	var openedAt int64
	if s.coldAfter > 0 {
		openedAt = time.Now().UnixMilli()
	}
	if _, err := db.run(s.sql("store/insert-session"), string(header.ID), headerJSON(header), head, inheritedCount, openedAt); err != nil {
		return err
	}
	return s.insertEvents(db, head, encoded)
}

func (s *SqliteStore) insertEvents(db *conn, segment int64, encoded []encodedEvent) error {
	insert := s.sql("store/insert-event")
	for _, e := range encoded {
		if _, err := db.run(insert, append([]any{segment}, e.row.args()...)...); err != nil {
			return err
		}
		if err := s.derived.insert(db, segment, e.row.Seq, e.derived); err != nil {
			return err
		}
	}
	return nil
}

// encodeBatch serializes, compresses and derives a batch before its transaction.
func (s *SqliteStore) encodeBatch(batch []session.SessionEvent) []encodedEvent {
	encoded := make([]encodedEvent, len(batch))
	for i, event := range batch {
		envelope := event.ToObject()
		encoded[i] = encodedEvent{row: encodeRow(envelope, s.opts.Compression), derived: s.derived.rows(envelope, nil, nil)}
	}
	return encoded
}

// scheduleRebuild rebuilds derived tables that are behind after open, one
// bounded transaction at a time.
func (s *SqliteStore) scheduleRebuild(db *conn) {
	s.background.Add(1)
	go func() {
		defer s.background.Done()
		for {
			if s.archiveStop.Err() != nil || s.assertHealthy() != nil {
				return
			}
			more := false
			err := s.commit(db, func() error {
				var err error
				more, err = s.derived.rebuild(db)
				return err
			})
			if err != nil {
				if !isBusy(err) {
					if s.archiveStop.Err() == nil {
						s.opts.ReportDerivation(DerivationFailure{Kind: "rebuild", Err: err})
					}
					return
				}
				select {
				case <-time.After(rebuildBusyRetry):
				case <-s.archiveStop.Done():
					return
				}
				continue
			}
			if !more {
				return
			}
		}
	}()
}

// cut locates the Segment a fork of source at end attaches to.
func (s *SqliteStore) cut(db *conn, source metadata, end int64) (*segment, int64, error) {
	if end == 0 {
		return nil, 0, nil
	}
	tail, err := s.segment(db, source.headSegmentID)
	if err != nil {
		return nil, 0, err
	}
	if end >= tail.baseSeq {
		return &tail, end - tail.baseSeq, nil
	}
	raw, err := db.get(s.sql("store/fork-attachment"), tail.id, end)
	if err != nil {
		return nil, 0, err
	}
	if raw == nil {
		return nil, 0, harness("Invalid Session segment chain", "SESSION_STORAGE_CORRUPT", nil)
	}
	parent, ok := parseSegment(raw)
	visible, ok2 := raw.int("visible_end")
	if !ok || !ok2 || visible < 0 {
		return nil, 0, corruption("Stored SQLite predecessor metadata is invalid", &zodIssue{"segment", "invalid row"})
	}
	within := end - parent.baseSeq
	if within > visible || within > parent.eventCount {
		return nil, 0, harness("Invalid segment offset", "SESSION_STORAGE_CORRUPT", nil)
	}
	return &parent, within, nil
}

// Create reserves a fresh Session, or commits fork history and its shared
// prefix in one transaction.
func (s *SqliteStore) Create(ctx context.Context, header session.SessionHeader, options *sessionpersistence.SessionPersistenceCreateOptions) (*SqliteSessionHandle, error) {
	if err := s.check(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if options == nil {
		options = &sessionpersistence.SessionPersistenceCreateOptions{}
	}
	meta, err := materializeHeader(header, options.InheritedEventCount)
	if err != nil {
		return nil, err
	}
	var inheritedCount int64
	if options.InheritedEventCount != nil {
		inheritedCount = int64(*options.InheritedEventCount)
	}
	s.mu.Lock()
	_, pending := s.pendingCreates[meta.ID]
	_, writing := s.writers[meta.ID]
	if s.creating[meta.ID] || pending || writing {
		s.mu.Unlock()
		return nil, &sessionpersistence.SessionAlreadyExistsError{SessionID: meta.ID}
	}
	s.creating[meta.ID] = true
	s.mu.Unlock()
	reserved := false
	defer func() {
		s.mu.Lock()
		delete(s.creating, meta.ID)
		if !reserved {
			delete(s.pendingCreates, meta.ID)
		}
		s.mu.Unlock()
	}()
	if snapshot, err := s.Stat(ctx, meta.ID); err != nil {
		return nil, err
	} else if snapshot != nil {
		return nil, &sessionpersistence.SessionAlreadyExistsError{SessionID: meta.ID}
	}
	if err := s.AssertRoutingDatabase(); err != nil {
		return nil, err
	}
	if err := s.check(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if options.ParentSource != nil {
		handle, err := s.createFork(ctx, meta, inheritedCount, options.ParentSource)
		reserved = err == nil
		return handle, err
	}
	s.mu.Lock()
	s.pendingCreates[meta.ID] = pendingCreate{header: meta, inheritedCount: inheritedCount, head: randomUUID()}
	s.mu.Unlock()
	handle, err := s.admit(meta, sessionpersistence.AccessWrite, inheritedCount, true, nil)
	reserved = err == nil
	return handle, err
}

// createFork shares the parent's persisted prefix and commits the child's
// remaining events under one creation lease.
func (s *SqliteStore) createFork(ctx context.Context, header session.SessionHeader, inheritedCount int64, source *sessionpersistence.ParentSource) (*SqliteSessionHandle, error) {
	s.mu.Lock()
	writer := s.writers[source.SessionID]
	s.mu.Unlock()
	if writer != nil {
		if err := writer.drainForFork(ctx); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	end := int(source.EndSeq)
	if end > len(source.Events) {
		end = len(source.Events)
	}
	events, err := sessionpersistence.MaterializeAppendBatch(source.Events[end:])
	if err != nil {
		return nil, err
	}
	if err := sessionpersistence.AssertContiguous(header.ID, events, int(source.EndSeq)); err != nil {
		return nil, err
	}
	encoded := s.encodeBatch(events)
	db, err := s.database()
	if err != nil {
		return nil, err
	}
	lease, err := s.acquireWriteLease(header, true)
	if err != nil {
		return nil, err
	}
	handle, err := s.admit(header, sessionpersistence.AccessWrite, inheritedCount, false, lease)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*SqliteSessionHandle, error) {
		if closeErr := handle.Close(); closeErr != nil {
			return nil, aggregate("Fork creation and handle cleanup failed", err, closeErr)
		}
		return nil, err
	}
	for {
		if source.EndSeq > 0 {
			var parentRow *metadata
			if err := s.withDB(db, func() (err error) { parentRow, err = s.row(db, source.SessionID); return }); err != nil {
				return fail(err)
			}
			if parentRow != nil {
				parentHeader, err := s.parseHeader(source.SessionID, parentRow.header)
				if err != nil {
					return fail(err)
				}
				if _, err := s.ensureWarm(ctx, db, parentHeader, *parentRow); err != nil {
					return fail(err)
				}
			}
		}
		if err := s.check(); err != nil {
			return fail(err)
		}
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		committed := false
		err := s.commit(db, func() error {
			if err := s.check(); err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if existing, err := s.row(db, header.ID); err != nil {
				return err
			} else if existing != nil {
				return &sessionpersistence.SessionAlreadyExistsError{SessionID: header.ID}
			}
			parent, err := s.row(db, source.SessionID)
			if err != nil {
				return err
			}
			if parent == nil {
				return &sessionpersistence.SessionPersistenceNotFoundError{SessionID: source.SessionID}
			}
			if int64(source.EndSeq) > parent.eventCount {
				return harness(fmt.Sprintf(`Parent Session "%s" is not persisted through %d events`, source.SessionID, source.EndSeq), "SESSION_FORK_PREFIX_NOT_PERSISTED", nil)
			}
			if source.EndSeq > 0 {
				if cold, err := s.coldRow(db, source.SessionID); err != nil {
					return err
				} else if cold != nil {
					return nil
				}
			}
			at, within, err := s.cut(db, *parent, int64(source.EndSeq))
			if err != nil {
				return err
			}
			head, err := s.newSegment(db, randomUUID(), at, within)
			if err != nil {
				return err
			}
			if err := s.insertSession(db, header, head, inheritedCount, encoded); err != nil {
				return err
			}
			committed = true
			return nil
		})
		if err != nil {
			return fail(err)
		}
		if committed {
			break
		}
	}
	if err := s.route(header.ID); err != nil {
		return fail(err)
	}
	return handle, nil
}

// Open acquires a handle; a write open reads the stored log once to validate
// it before the restore read.
func (s *SqliteStore) Open(ctx context.Context, id session.SessionID, access sessionpersistence.SessionAccess, ownership releaser) (*SqliteSessionHandle, error) {
	if err := s.check(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if access == sessionpersistence.AccessRead {
		s.mu.Lock()
		writer := s.writers[id]
		s.mu.Unlock()
		if writer != nil {
			if err := writer.awaitClosing(); err != nil {
				return nil, err
			}
		}
	}
	if err := s.check(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	pending, isPending := s.pendingCreates[id]
	s.mu.Unlock()
	if isPending {
		return s.admit(pending.header, access, pending.inheritedCount, false, nil)
	}
	if ok, err := s.exists(); err != nil {
		return nil, err
	} else if !ok {
		return nil, &sessionpersistence.SessionPersistenceNotFoundError{SessionID: id}
	}
	db, err := s.database()
	if err != nil {
		return nil, err
	}
	var meta *metadata
	if err := s.withDB(db, func() (err error) { meta, err = s.row(db, id); return }); err != nil {
		return nil, err
	}
	if meta == nil {
		return nil, &sessionpersistence.SessionPersistenceNotFoundError{SessionID: id}
	}
	header, err := s.parseHeader(id, meta.header)
	if err != nil {
		return nil, err
	}
	if header.ID != id {
		return nil, harness("SQLite Session identity mismatch", "SESSION_STORAGE_CORRUPT", nil)
	}
	retriedLease := false
	for {
		if err := s.check(); err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		s.mu.Lock()
		_, writing := s.writers[id]
		s.mu.Unlock()
		if access == sessionpersistence.AccessWrite && writing {
			return nil, &sessionpersistence.SessionAlreadyOwnedError{SessionID: id}
		}
		primed, err := s.ensureWarm(ctx, db, header, *meta)
		if err != nil {
			return nil, err
		}
		handle, err := s.admit(header, access, meta.inheritedCount, false, ownership)
		if err != nil {
			if !isOwned(err) || retriedLease {
				return nil, err
			}
			retriedLease = true
			if err := sleepCtx(ctx, 50*time.Millisecond); err != nil {
				return nil, err
			}
			continue
		}
		again, err := s.openAdmitted(ctx, db, handle, access, primed)
		if err != nil {
			if closeErr := handle.Close(); closeErr != nil {
				return nil, aggregate("SQLite open and handle cleanup failed", err, closeErr)
			}
			return nil, err
		}
		if again {
			continue
		}
		return handle, nil
	}
}

func (s *SqliteStore) openAdmitted(ctx context.Context, db *conn, handle *SqliteSessionHandle, access sessionpersistence.SessionAccess, primed []session.SessionEvent) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if access == sessionpersistence.AccessWrite {
		var cold *coldArchive
		if err := s.withDB(db, func() (err error) { cold, err = s.coldRow(db, handle.header.ID); return }); err != nil {
			return false, err
		}
		if cold != nil {
			return true, handle.Close()
		}
	}
	if primed == nil {
		if err := s.touch(db, handle.header.ID); err != nil {
			return false, err
		}
	}
	if access == sessionpersistence.AccessWrite {
		var current *metadata
		if primed != nil {
			if err := s.withDB(db, func() (err error) { current, err = s.row(db, handle.header.ID); return }); err != nil {
				return false, err
			}
		}
		if primed != nil && current != nil && current.eventCount == int64(len(primed)) {
			handle.prime(primed)
		} else {
			events, err := s.read(ctx, handle.header, 0, sessionpersistence.ReadAll)
			if err != nil {
				return false, err
			}
			if hook := restoreReadHook; hook != nil {
				hook()
			}
			handle.prime(events)
		}
	}
	if err := s.check(); err != nil {
		return false, err
	}
	return false, ctx.Err()
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// AcquireSessionLease claims existing Session ownership for a legacy import.
func (s *SqliteStore) AcquireSessionLease(header session.SessionHeader) (releaser, error) {
	if err := s.check(); err != nil {
		return nil, err
	}
	return s.acquireWriteLease(header, false)
}

// ImportLegacy imports a validated legacy log as one independent root
// Segment under caller-held Session ownership.
func (s *SqliteStore) ImportLegacy(ctx context.Context, header session.SessionHeader, inheritedCount session.SessionLogOffset, events []session.SessionEvent) error {
	if err := s.check(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	stored, err := materializeHeader(header, &inheritedCount)
	if err != nil {
		return err
	}
	batch, err := sessionpersistence.MaterializeAppendBatch(events)
	if err != nil {
		return err
	}
	if err := sessionpersistence.AssertContiguous(header.ID, batch, 0); err != nil {
		return err
	}
	encoded := s.encodeBatch(batch)
	db, err := s.database()
	if err != nil {
		return err
	}
	if err := s.check(); err != nil {
		return err
	}
	if err := s.commit(db, func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if existing, err := s.row(db, header.ID); err != nil {
			return err
		} else if existing != nil {
			return &sessionpersistence.SessionAlreadyExistsError{SessionID: header.ID}
		}
		head, err := s.newSegment(db, randomUUID(), nil, 0)
		if err != nil {
			return err
		}
		return s.insertSession(db, stored, head, int64(inheritedCount), encoded)
	}); err != nil {
		return err
	}
	return s.route(header.ID)
}

// route publishes routing after a commit.
func (s *SqliteStore) route(id session.SessionID) error {
	if err := s.opts.Publish(id); err != nil {
		return harness("Session history committed, but routing publication failed; close and reopen the Session", "SESSION_STORAGE_PUBLICATION", err)
	}
	return nil
}

// acquireWriteLease holds both database-wide Session ownership and the
// root's artifact/creation guards.
func (s *SqliteStore) acquireWriteLease(header session.SessionHeader, created bool) (releaser, error) {
	if _, err := s.database(); err != nil {
		return nil, err
	}
	database, err := filepath.EvalSymlinks(s.Path)
	if err != nil {
		return nil, err
	}
	if abs, err := filepath.Abs(database); err == nil {
		database = abs
	}
	sum := sha256.Sum256([]byte(header.ID))
	shared, err := jsonl.AcquireSessionWriteLease(filepath.Join(database+".session-locks", hex.EncodeToString(sum[:])), header.ID)
	if err != nil {
		return nil, err
	}
	var artifact releaser
	if created {
		artifact, err = s.opts.AcquireCreationLease(header)
	} else {
		var dir string
		dir, err = jsonl.SessionDir(s.opts.LegacyRoot, header.Cwd, header.ID)
		if err == nil {
			artifact, err = jsonl.AcquireSessionWriteLease(dir, header.ID)
		}
	}
	if err != nil {
		if releaseErr := shared.Release(); releaseErr != nil {
			return nil, aggregate("SQLite write ownership acquisition and rollback failed", err, releaseErr)
		}
		return nil, err
	}
	if hook := leaseAcquiredHook; hook != nil {
		hook(header)
	}
	return releaseFunc(func() error {
		var failures []error
		if err := artifact.Release(); err != nil {
			failures = append(failures, err)
		}
		if err := shared.Release(); err != nil {
			failures = append(failures, err)
		}
		if len(failures) > 1 {
			return aggregate("SQLite write ownership release failed", failures...)
		}
		if len(failures) == 1 {
			return failures[0]
		}
		return nil
	}), nil
}

// admit admits a handle. A write open takes the cross-process lease now; a
// created Session takes it immediately before its first commit.
func (s *SqliteStore) admit(header session.SessionHeader, access sessionpersistence.SessionAccess, inheritedCount int64, created bool, ownership releaser) (*SqliteSessionHandle, error) {
	s.mu.Lock()
	_, writing := s.writers[header.ID]
	s.mu.Unlock()
	if access == sessionpersistence.AccessWrite && writing {
		return nil, &sessionpersistence.SessionAlreadyOwnedError{SessionID: header.ID}
	}
	var lease releaser
	if access == sessionpersistence.AccessWrite && !created {
		if ownership != nil {
			lease = ownership
		} else {
			var err error
			if lease, err = s.acquireWriteLease(header, false); err != nil {
				return nil, err
			}
		}
	}
	if err := s.check(); err != nil {
		if lease != nil {
			_ = lease.Release()
		}
		return nil, err
	}
	var leaseMu sync.Mutex
	handle := newHandle(header, access, s, session.SessionLogOffset(inheritedCount))
	handle.release = func() error {
		s.mu.Lock()
		delete(s.handles, handle)
		still := false
		for other := range s.handles {
			if other.header.ID == header.ID {
				still = true
			}
		}
		if !still {
			delete(s.chains, header.ID)
		}
		if access == sessionpersistence.AccessWrite && s.writers[header.ID] == handle {
			delete(s.writers, header.ID)
			delete(s.pendingCreates, header.ID)
		}
		s.mu.Unlock()
		leaseMu.Lock()
		defer leaseMu.Unlock()
		if lease != nil {
			return releaseHandleLease(lease)
		}
		return nil
	}
	handle.acquireLease = func() error {
		leaseMu.Lock()
		defer leaseMu.Unlock()
		if lease == nil {
			l, err := s.acquireWriteLease(header, true)
			if err != nil {
				return err
			}
			lease = l
		}
		return nil
	}
	s.mu.Lock()
	if access == sessionpersistence.AccessWrite {
		if _, taken := s.writers[header.ID]; taken {
			s.mu.Unlock()
			if lease != nil && ownership == nil {
				_ = lease.Release()
			}
			return nil, &sessionpersistence.SessionAlreadyOwnedError{SessionID: header.ID}
		}
		s.writers[header.ID] = handle
	}
	s.handles[handle] = true
	s.mu.Unlock()
	return handle, nil
}

// readPlan is what the snapshot transaction of read returns.
type readPlan struct {
	rows           []eventRow
	inheritedCount int64
	complete       bool
	archive        *coldArchive
	meta           metadata
}

// read reads only the requested indexed slice, validating the decoded event
// vocabulary.
func (s *SqliteStore) read(ctx context.Context, header session.SessionHeader, offset, length int) ([]session.SessionEvent, error) {
	if err := s.assertHealthy(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	_, pending := s.pendingCreates[header.ID]
	s.mu.Unlock()
	if pending {
		return []session.SessionEvent{}, nil
	}
	db, err := s.database()
	if err != nil {
		return nil, err
	}
	var plan readPlan
	err = s.withDB(db, func() error {
		return s.transaction(db, func() (err error) { plan, err = s.planRead(db, header, int64(offset), int64(length)); return }, "DEFERRED")
	})
	if err != nil {
		return nil, err
	}
	if plan.archive != nil {
		events, err := s.archivedEvents(ctx, header, *plan.archive, plan.meta)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if checkErr := s.check(); checkErr != nil {
				return nil, checkErr
			}
			var current *coldArchive
			_ = s.withDB(db, func() (err error) { current, err = s.coldRow(db, header.ID); return })
			if current == nil || current.Archive != plan.archive.Archive {
				return s.read(ctx, header, offset, length)
			}
			return nil, err
		}
		return sliceEvents(events, offset, length), nil
	}
	decoded := make([]session.SessionEvent, 0, len(plan.rows))
	for index, r := range plan.rows {
		value, err := decodeRow(r)
		var event session.SessionEvent
		if err == nil {
			event, err = decodeEvent(value)
		}
		if err != nil {
			if sf.IsUnsupportedMigration(err) {
				return nil, s.unsupported(err.Error())
			}
			return nil, corruption(fmt.Sprintf(`session "%s": stored event at index %d is invalid`, header.ID, offset+index), err)
		}
		decoded = append(decoded, event)
	}
	if plan.complete {
		if err := restoreV4(header, session.SessionLogOffset(plan.inheritedCount), decoded); err != nil {
			if sf.IsUnsupportedMigration(err) {
				return nil, s.unsupported(err.Error())
			}
			return nil, corruption(fmt.Sprintf(`session "%s": stored V4 relationships are invalid`, header.ID), err)
		}
	}
	events, err := sessionpersistence.ValidateStoredEvents(header, decoded, &sessionpersistence.SessionLocation{Kind: "sqlite", Path: s.Path})
	if err != nil {
		return nil, err
	}
	if err := sessionpersistence.AssertContiguous(header.ID, events, offset); err != nil {
		return nil, err
	}
	return events, nil
}

// unsupported classifies a stored-artifact refusal with this database's
// location, as DSH's validateStoredEvents does.
func (s *SqliteStore) unsupported(message string) error {
	return &sessionpersistence.SessionFormatUnsupportedError{
		Message:  message,
		Location: &sessionpersistence.SessionLocation{Kind: "sqlite", Path: s.Path},
	}
}

func sliceEvents(events []session.SessionEvent, offset, length int) []session.SessionEvent {
	if offset >= len(events) {
		return []session.SessionEvent{}
	}
	end := len(events)
	if length < end-offset {
		end = offset + length
	}
	return append([]session.SessionEvent(nil), events[offset:end]...)
}

func (s *SqliteStore) planRead(db *conn, header session.SessionHeader, offset, length int64) (readPlan, error) {
	meta, err := s.row(db, header.ID)
	if err != nil {
		return readPlan{}, err
	}
	if meta == nil {
		return readPlan{}, &sessionpersistence.SessionPersistenceNotFoundError{SessionID: header.ID}
	}
	s.mu.Lock()
	cached := s.chains[header.ID]
	if cached == nil || cached.head != meta.headSegmentID {
		cached = &chain{head: meta.headSegmentID, nodes: map[int64]segment{}}
		s.chains[header.ID] = cached
	}
	nodes := map[int64]segment{}
	for k, v := range cached.nodes {
		nodes[k] = v
	}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if current := s.chains[header.ID]; current != nil {
			for k, v := range nodes {
				current.nodes[k] = v
			}
		}
		s.mu.Unlock()
	}()
	type rangeEnd struct {
		segment segment
		end     int64
	}
	visited := map[int64]bool{}
	var ranges []rangeEnd
	current, err := s.segment(db, meta.headSegmentID)
	if err != nil {
		return readPlan{}, err
	}
	end := meta.eventCount - current.baseSeq
	nodes[current.id] = current
	for {
		if visited[current.id] || end < 0 || end > current.eventCount {
			return readPlan{}, harness("Invalid Session segment chain", "SESSION_STORAGE_CORRUPT", nil)
		}
		visited[current.id] = true
		ranges = append(ranges, rangeEnd{current, end})
		if current.parentID == nil || current.baseSeq <= offset {
			break
		}
		child := current
		if _, ok := nodes[*child.parentID]; !ok {
			if err := s.parents(db, child.id, offset, nodes); err != nil {
				return readPlan{}, err
			}
		}
		parent, ok := nodes[*child.parentID]
		if !ok {
			if parent, err = s.segment(db, *child.parentID); err != nil {
				return readPlan{}, err
			}
		}
		current = parent
		nodes[current.id] = current
		end = child.baseSeq - current.baseSeq
	}
	var rows []eventRow
	stop := offset + min(length, max(0, meta.eventCount-offset))
	query := s.sql("store/events-in-range")
	for i := len(ranges) - 1; i >= 0; i-- {
		sg, segmentEnd := ranges[i].segment, ranges[i].end
		start, finish := max(sg.baseSeq, offset), min(sg.baseSeq+segmentEnd, stop)
		if finish <= start {
			continue
		}
		expected := start
		selected, err := db.all(query, sg.id, start, finish)
		if err != nil {
			return readPlan{}, err
		}
		for _, raw := range selected {
			r, err := parseEventRow(raw)
			if err != nil {
				return readPlan{}, corruption(fmt.Sprintf(`session "%s": stored SQLite event row is invalid`, header.ID), err)
			}
			if r.Seq != expected {
				break
			}
			if r.Codec == EventCodecCold {
				archive, err := s.coldRow(db, header.ID)
				if err != nil {
					return readPlan{}, err
				}
				if archive == nil {
					return readPlan{}, harness("Cold event has no archive record", "SESSION_STORAGE_CORRUPT", nil)
				}
				return readPlan{archive: archive, meta: *meta}, nil
			}
			rows = append(rows, r)
			expected++
		}
		if expected != finish {
			return readPlan{}, harness("SQLite segment is incomplete", "SESSION_STORAGE_CORRUPT", nil)
		}
	}
	return readPlan{rows: rows, inheritedCount: meta.inheritedCount, complete: offset == 0 && stop == meta.eventCount}, nil
}

// append inserts a new suffix atomically. Batches queued by concurrent writers
// share one transaction with a savepoint per batch (DSH's group commit), so a
// checkpoint round costs one commit and one fsync, and a batch that fails on
// its own terms rejects alone.
func (s *SqliteStore) append(header session.SessionHeader, batch []session.SessionEvent) error {
	if hook := appendWriteHook(); hook != nil {
		return hook(header, batch, func() error { return s.appendLocked(header, batch) })
	}
	return s.appendLocked(header, batch)
}

// appendWriteHook holds one append batch, as DSH's normal-fork cases hold one
// parent batch by spying `SqliteStore.append`; nil in production.
func appendWriteHook() appendHookFunc {
	appendSeams.mu.RLock()
	defer appendSeams.mu.RUnlock()
	return appendSeams.write
}

var appendSeams struct {
	mu    sync.RWMutex
	write appendHookFunc
}

// appendHookFunc wraps one append batch: inner performs the write.
type appendHookFunc func(header session.SessionHeader, batch []session.SessionEvent, inner func() error) error

// setAppendWriteSeam installs or clears the append-batch override.
func setAppendWriteSeam(hook appendHookFunc) {
	appendSeams.mu.Lock()
	defer appendSeams.mu.Unlock()
	appendSeams.write = hook
}

// appendLocked is the store's append path with the seam already consumed.
func (s *SqliteStore) appendLocked(header session.SessionHeader, batch []session.SessionEvent) error {
	// Count this caller from admission to enqueue so the drain waits for every
	// concurrent append (including its encode) before taking a group.
	s.appendMu.Lock()
	s.appendInFlight++
	s.appendMu.Unlock()
	admitted := true
	defer func() {
		if admitted {
			s.appendMu.Lock()
			s.appendInFlight--
			s.appendMu.Unlock()
		}
	}()
	db, err := s.database()
	if err != nil {
		return err
	}
	encoded := s.encodeBatch(batch)
	entry := &pendingAppend{header: header, batch: batch, encoded: encoded, done: make(chan error, 1)}
	s.appendMu.Lock()
	s.appendQueue = append(s.appendQueue, entry)
	s.appendInFlight--
	admitted = false
	if !s.appendDraining {
		s.appendDraining = true
		go s.drainCommits(db)
	}
	s.appendMu.Unlock()
	return <-entry.done
}

// pendingAppend is one admitted batch awaiting its group commit.
type pendingAppend struct {
	header  session.SessionHeader
	batch   []session.SessionEvent
	encoded []encodedEvent
	done    chan error
}

// coalesceCommits waits until no concurrent append is still encoding and a
// poll observed no new arrival, so batches admitted in one round share one
// transaction (DSH's single event-loop yield before taking a group).
func (s *SqliteStore) coalesceCommits() {
	deadline := time.Now().Add(commitCoalesceMax)
	previous := -1
	for {
		s.appendMu.Lock()
		inFlight, queued := s.appendInFlight, len(s.appendQueue)
		s.appendMu.Unlock()
		if inFlight == 0 && queued == previous {
			if barrier := appendGroupBarrier; barrier != nil && !barrier(queued) {
				if time.Now().After(deadline) {
					return
				}
				time.Sleep(commitCoalescePoll)
				continue
			}
			return
		}
		previous = queued
		if time.Now().After(deadline) {
			return
		}
		time.Sleep(commitCoalescePoll)
	}
}

// drainCommits commits queued batches a group at a time until the queue empties.
func (s *SqliteStore) drainCommits(db *conn) {
	for {
		s.appendMu.Lock()
		if len(s.appendQueue) == 0 {
			s.appendDraining = false
			s.appendMu.Unlock()
			return
		}
		s.appendMu.Unlock()
		s.coalesceCommits()
		s.commitAppendGroup(db, s.takeCommitGroup())
	}
}

// takeCommitGroup dequeues the next group: consecutive batches up to the event
// cap, always at least one.
func (s *SqliteStore) takeCommitGroup() []*pendingAppend {
	s.appendMu.Lock()
	defer s.appendMu.Unlock()
	events, count := 0, 0
	for _, entry := range s.appendQueue {
		if count > 0 && events+len(entry.batch) > commitGroupMaxEvents {
			break
		}
		events += len(entry.batch)
		count++
	}
	group := append([]*pendingAppend(nil), s.appendQueue[:count]...)
	s.appendQueue = append([]*pendingAppend(nil), s.appendQueue[count:]...)
	return group
}

// commitAppendGroup commits one group; a batch that fails on its own terms
// rolls back to its savepoint and rejects alone, while a transaction-ending
// error rejects every batch of the group.
func (s *SqliteStore) commitAppendGroup(db *conn, group []*pendingAppend) {
	failures := make(map[*pendingAppend]error, len(group))
	err := s.commit(db, func() error {
		for _, entry := range group {
			if _, err := db.exec("SAVEPOINT batch"); err != nil {
				return err
			}
			err := func() error {
				r, err := s.ensureRow(db, entry.header)
				if err != nil {
					return err
				}
				if err := sessionpersistence.AssertContiguous(entry.header.ID, entry.batch, int(r.eventCount)); err != nil {
					return err
				}
				return s.insertEvents(db, r.headSegmentID, entry.encoded)
			}()
			if err != nil {
				if !db.isTransaction() {
					return err
				}
				if _, rollbackErr := db.exec("ROLLBACK TO batch; RELEASE batch"); rollbackErr != nil {
					return aggregate("SQLite batch and its savepoint rollback failed", err, rollbackErr)
				}
				failures[entry] = err
				continue
			}
			if _, err := db.exec("RELEASE batch"); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		for _, entry := range group {
			entry.done <- err
		}
		return
	}
	for _, entry := range group {
		if failure, failed := failures[entry]; failed {
			entry.done <- failure
			continue
		}
		s.mu.Lock()
		delete(s.pendingCreates, entry.header.ID)
		s.mu.Unlock()
		// Publication runs concurrently with the next group, as in DSH.
		go func(entry *pendingAppend) { entry.done <- s.route(entry.header.ID) }(entry)
	}
}

func (s *SqliteStore) ensureRow(db *conn, header session.SessionHeader) (*metadata, error) {
	r, err := s.row(db, header.ID)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	pending, isPending := s.pendingCreates[header.ID]
	s.mu.Unlock()
	if r != nil {
		if isPending {
			return nil, &sessionpersistence.SessionAlreadyExistsError{SessionID: header.ID}
		}
		return r, nil
	}
	if !isPending {
		return nil, &sessionpersistence.SessionPersistenceNotFoundError{SessionID: header.ID}
	}
	head, err := s.newSegment(db, pending.head, nil, 0)
	if err != nil {
		return nil, err
	}
	cut := session.SessionLogOffset(pending.inheritedCount)
	stored, err := materializeHeader(header, &cut)
	if err != nil {
		return nil, err
	}
	if err := s.insertSession(db, stored, head, pending.inheritedCount, nil); err != nil {
		return nil, err
	}
	if r, err = s.row(db, header.ID); err != nil {
		return nil, err
	}
	if r == nil {
		return nil, harness("Committed Session metadata is unavailable", "SESSION_STORAGE_CORRUPT", nil)
	}
	return r, nil
}

// materialize commits a pending empty Session at its durability barrier.
func (s *SqliteStore) materialize(header session.SessionHeader) error {
	if err := s.assertHealthy(); err != nil {
		return err
	}
	s.mu.Lock()
	_, pending := s.pendingCreates[header.ID]
	s.mu.Unlock()
	if !pending {
		return nil
	}
	db, err := s.database()
	if err != nil {
		return err
	}
	if err := s.commit(db, func() error { _, err := s.ensureRow(db, header); return err }); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.pendingCreates, header.ID)
	s.mu.Unlock()
	return s.route(header.ID)
}

// Stat observes metadata without querying any event payloads.
func (s *SqliteStore) Stat(ctx context.Context, id session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error) {
	if err := s.check(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	pending, isPending := s.pendingCreates[id]
	s.mu.Unlock()
	if isPending {
		return &sessionpersistence.SessionPersistenceSnapshot{Header: pending.header, Revision: sessionpersistence.SessionPersistenceRevision("pending:" + pending.head)}, nil
	}
	if ok, err := s.exists(); err != nil || !ok {
		return nil, err
	}
	db, err := s.database()
	if err != nil {
		return nil, err
	}
	var r *metadata
	if err := s.withDB(db, func() (err error) { r, err = s.row(db, id); return }); err != nil || r == nil {
		return nil, err
	}
	header, err := s.parseHeader(id, r.header)
	if err != nil {
		return nil, err
	}
	return s.snapshot(id, *r, header)
}

func (s *SqliteStore) snapshot(id session.SessionID, r metadata, header session.SessionHeader) (*sessionpersistence.SessionPersistenceSnapshot, error) {
	if header.ID != id {
		return nil, harness("SQLite Session identity mismatch", "SESSION_STORAGE_CORRUPT", nil)
	}
	count := int(r.eventCount)
	return &sessionpersistence.SessionPersistenceSnapshot{Header: header, FormatStatus: sessionpersistence.FormatCurrent, EventCount: &count,
		Revision: sessionpersistence.SessionPersistenceRevision(fmt.Sprintf("%s:%d", r.headSegmentUUID, r.eventCount))}, nil
}

// Start opens or creates the configured database and validates its schema.
func (s *SqliteStore) Start() error {
	if err := s.check(); err != nil {
		return err
	}
	_, err := s.database()
	return err
}

// CompactStorage reclaims space without starting, replacing, or upgrading a
// database.
func (s *SqliteStore) CompactStorage() (SessionStorageCompaction, error) {
	if err := s.check(); err != nil {
		return SessionStorageCompaction{}, err
	}
	if !s.isReady() {
		return SessionStorageCompaction{}, harness("Open the SQLite Session store before compacting it", "SESSION_STORAGE_NOT_READY", nil)
	}
	s.compaction.Lock()
	defer s.compaction.Unlock()
	inner := func() (SessionStorageCompaction, error) {
		if err := s.assertHealthy(); err != nil {
			return SessionStorageCompaction{}, err
		}
		return vacuumStorage(s.Path, s.opts.SQL)
	}
	if hook := compactionHook(); hook != nil {
		return hook(inner)
	}
	return inner()
}

// compactionSeams is a Go-only test seam standing in for the vitest
// `vacuumStorage` spy cold.spec.ts installs: it holds one accepted compaction
// so a case can prove writes wait for it and disposal joins it. Nil in
// production.
var compactionSeams struct {
	mu   sync.RWMutex
	hold func(inner func() (SessionStorageCompaction, error)) (SessionStorageCompaction, error)
}

// setCompactionSeam installs or clears the compaction override.
func setCompactionSeam(hold func(inner func() (SessionStorageCompaction, error)) (SessionStorageCompaction, error)) {
	compactionSeams.mu.Lock()
	defer compactionSeams.mu.Unlock()
	compactionSeams.hold = hold
}

func compactionHook() func(inner func() (SessionStorageCompaction, error)) (SessionStorageCompaction, error) {
	compactionSeams.mu.RLock()
	defer compactionSeams.mu.RUnlock()
	return compactionSeams.hold
}

// Scan lists Sessions, omitting rows whose stored header is corrupt or of
// an unsupported version.
func (s *SqliteStore) Scan(ctx context.Context) ([]sessionpersistence.SessionPersistenceSnapshot, map[session.SessionID]bool, error) {
	if err := s.check(); err != nil {
		return nil, nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	s.mu.Lock()
	pending := make([]session.SessionID, 0, len(s.pendingCreates))
	for id := range s.pendingCreates {
		pending = append(pending, id)
	}
	s.mu.Unlock()
	var entries []sessionpersistence.SessionPersistenceSnapshot
	omitted, seen := map[session.SessionID]bool{}, map[session.SessionID]bool{}
	if ok, err := scanExists(s); err != nil {
		return nil, nil, err
	} else if ok {
		db, err := s.database()
		if err != nil {
			return nil, nil, err
		}
		err = s.withDB(db, func() error {
			return s.transaction(db, func() error {
				rows, err := db.all(s.sql("store/sessions"))
				if err != nil {
					return err
				}
				for _, stored := range rows {
					if err := ctx.Err(); err != nil {
						return err
					}
					rawID, ok := stored["session_id"].(string)
					if !ok {
						return &zodIssue{"session_id", "expected string"}
					}
					id := session.SessionID(rawID)
					seen[id] = true
					r, err := s.parseMetadata(stored, id)
					if err != nil {
						return err
					}
					header, err := s.parseHeader(id, r.header)
					if err != nil {
						if !isCorruptionOrUnsupported(err) {
							return err
						}
						omitted[id] = true
						continue
					}
					snapshot, err := s.snapshot(id, r, header)
					if err != nil {
						return err
					}
					entries = append(entries, *snapshot)
				}
				return nil
			}, "DEFERRED")
		})
		if err != nil {
			return nil, nil, err
		}
	}
	for _, id := range pending {
		if seen[id] {
			continue
		}
		entry, err := s.Stat(ctx, id)
		if err != nil {
			return nil, nil, err
		}
		if entry != nil {
			entries = append(entries, *entry)
		}
	}
	return entries, omitted, nil
}

// scanSeams are Go-only seams for Scan: DSH's listing cases replace the store's
// own `exists` probe to materialize a Session after the pending snapshot was
// captured, and count prepared statements through a DatabaseSync spy.
var scanSeams struct {
	mu     sync.RWMutex
	exists func(store *SqliteStore) (bool, error)
}

// setScanExistsSeam installs or clears the existence-probe override.
func setScanExistsSeam(hook func(store *SqliteStore) (bool, error)) {
	scanSeams.mu.Lock()
	defer scanSeams.mu.Unlock()
	scanSeams.exists = hook
}

// scanExists is the store's existence probe during Scan.
func scanExists(store *SqliteStore) (bool, error) {
	scanSeams.mu.RLock()
	hook := scanSeams.exists
	scanSeams.mu.RUnlock()
	if hook != nil {
		return hook(store)
	}
	return store.exists()
}

// leaseSeams releases one handle's write lease, overridable in tests
// (DSH patches SessionWriteLease.prototype.release for its close-aggregation
// cases).
var leaseSeams struct {
	mu      sync.RWMutex
	release func(inner func() error) error
}

// setLeaseReleaseSeam installs or clears the lease-release override.
func setLeaseReleaseSeam(hook func(inner func() error) error) {
	leaseSeams.mu.Lock()
	defer leaseSeams.mu.Unlock()
	leaseSeams.release = hook
}

func releaseHandleLease(lease releaser) error {
	inner := func() error { return lease.Release() }
	leaseSeams.mu.RLock()
	hook := leaseSeams.release
	leaseSeams.mu.RUnlock()
	if hook != nil {
		return hook(inner)
	}
	return inner()
}

// reportFailure reports a background failure while retaining it.
func (s *SqliteStore) reportFailure(id session.SessionID, err error) { s.opts.Report(id, err) }

// Flush joins all admitted writer operations.
func (s *SqliteStore) Flush(ctx context.Context) error {
	if err := s.check(); err != nil {
		return err
	}
	s.mu.Lock()
	writers := make([]*SqliteSessionHandle, 0, len(s.writers))
	for _, handle := range s.writers {
		writers = append(writers, handle)
	}
	s.mu.Unlock()
	var failures []error
	for _, handle := range writers {
		if err := handle.Flush(ctx); err != nil {
			var closed *sessionpersistence.SessionHandleClosedError
			if errors.As(err, &closed) {
				if err := handle.Close(); err != nil {
					failures = append(failures, err)
				}
				continue
			}
			failures = append(failures, err)
		}
	}
	if len(failures) > 0 {
		return aggregate("SQLite flush failed", failures...)
	}
	return nil
}

// writer returns the live write handle of id, if any.
func (s *SqliteStore) writer(id session.SessionID) *SqliteSessionHandle {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writers[id]
}

// Close drains admitted handles before closing the database connection.
func (s *SqliteStore) Close() error {
	s.mu.Lock()
	if s.closeDone != nil {
		done := s.closeDone
		s.mu.Unlock()
		<-done
		return s.closeErr
	}
	s.closing = true
	s.closeDone = make(chan struct{})
	handles := make([]*SqliteSessionHandle, 0, len(s.handles))
	for handle := range s.handles {
		handles = append(handles, handle)
	}
	s.mu.Unlock()
	s.stopArchive()
	s.compaction.Lock()
	s.compaction.Unlock()
	var failures []error
	for _, handle := range handles {
		if err := handle.Close(); err != nil {
			failures = append(failures, err)
		}
	}
	s.background.Wait()
	s.initMu.Lock()
	db := s.db
	s.initMu.Unlock()
	if db != nil {
		s.dbMu.Lock()
		// PRAGMA optimize analyzes the tables whose rows changed.
		if _, err := db.exec(s.sql("store/reoptimize")); err != nil {
			failures = append(failures, err)
		}
		if err := db.close(); err != nil {
			failures = append(failures, err)
		}
		s.dbMu.Unlock()
	}
	if len(failures) > 0 {
		s.closeErr = aggregate("SQLite disposal failed", failures...)
	}
	close(s.closeDone)
	return s.closeErr
}
