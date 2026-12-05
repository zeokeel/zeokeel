// Port of DSH packages/session/session-persistence-sqlite/src/persistence.ts.
//
// SQLite Session persistence and durable takeover of legacy JSONL
// identities. Routing records under `<root>/.segments/<sha256(id)>.json`
// select the SQLite backend for a Session.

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

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	jsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
)

// JsonlBackend is the historical JSONL reads the service uses; no JSONL
// writes or live handles.
type JsonlBackend interface {
	Stat(ctx context.Context, id session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error)
	HasStoredJsonl(id session.SessionID) (bool, error)
	Prepare(ctx context.Context, id session.SessionID) (func(publish func(jsonl.LegacySessionSnapshot) error) error, error)
	List(ctx context.Context) ([]sessionpersistence.SessionPersistenceSnapshot, error)
}

// DescribeDerivationFailure words one derived-table failure for the log.
func DescribeDerivationFailure(failure DerivationFailure) string {
	switch failure.Kind {
	case "row":
		segment := ""
		if failure.Segment != nil {
			segment = fmt.Sprintf(" in Segment %d", *failure.Segment)
		}
		return fmt.Sprintf("Derived table %s skipped the row of event %d%s; its later skipped rows are not logged until restart: %s",
			failure.Derivation, failure.Seq, segment, jsErrorString(failure.Err))
	case "event":
		return fmt.Sprintf("Derived tables passed over stored event %d, which cannot be decoded; later undecodable events are not logged until restart: %s",
			failure.EventNo, jsErrorString(failure.Err))
	default:
		return "Derived tables stopped rebuilding and resume at the next start: " + jsErrorString(failure.Err)
	}
}

// Logger receives the provider's reports.
type Logger interface {
	Info(message string)
	Warn(message string)
	Error(message string)
}

// SqliteSessionPersistence routes the logical Session API; Segment
// identifiers never cross this service.
type SqliteSessionPersistence struct {
	directory string
	sqlite    *SqliteStore
	migration *LegacySessionMigration
	rootPath  string
	jsonl     JsonlBackend
	listSlots chan struct{}

	mu              sync.Mutex
	publishedRoutes map[session.SessionID]bool

	// Spec is the Go-only double for the DSH spies the agent-loop fork-source
	// spec installs on `ctx.sessionPersistence.stat`/`open`/`create` (nil =
	// production behavior; production never sets it).
	Spec *Spec
}

// Spec observes one persistence entry point. Every field is nil in
// production; a test installs one to assert a fork never reads its parent and
// to inspect the creation options a sharing backend receives.
type Spec struct {
	Create func(header session.SessionHeader, options *sessionpersistence.SessionPersistenceCreateOptions)
	Stat   func(id session.SessionID)
	Open   func(id session.SessionID)
}

var _ sessionpersistence.SessionPersistence = (*SqliteSessionPersistence)(nil)

// NewSqliteSessionPersistence builds the provider over config.
func NewSqliteSessionPersistence(config Config, jsonlBackend JsonlBackend, logger Logger) (*SqliteSessionPersistence, error) {
	root, err := filepath.Abs(config.Root)
	if err != nil {
		return nil, err
	}
	concurrency := config.ListConcurrency
	if concurrency <= 0 {
		concurrency = 3
	}
	p := &SqliteSessionPersistence{rootPath: root, directory: filepath.Join(root, ".segments"), jsonl: jsonlBackend,
		listSlots: make(chan struct{}, concurrency), publishedRoutes: map[session.SessionID]bool{}}
	compression := EventCompression(config.Compression)
	if compression == "" {
		compression = CompressionZstd
	}
	coldAfter := 30
	if config.ColdAfterDays != nil {
		coldAfter = *config.ColdAfterDays
	}
	sql := SqlFiles{}
	p.sqlite = NewSqliteStore(SqliteStoreOptions{
		Path:                 filepath.Join(p.directory, "sessions.sqlite"),
		LegacyRoot:           root,
		Compression:          compression,
		SQL:                  sql,
		Derivations:          BuiltinDerivations(sql),
		Publish:              p.publish,
		AcquireCreationLease: p.acquireCreationLease,
		Report: func(id session.SessionID, err error) {
			logger.Error(fmt.Sprintf("Segment persistence failed for %s; durability checkpoint will reject: %s", id, jsErrorString(err)))
		},
		ReportDerivation: func(failure DerivationFailure) { logger.Warn(DescribeDerivationFailure(failure)) },
		ReportSetAside: func(detail string, err error) {
			logger.Warn(fmt.Sprintf("The Session database upgrade set aside the %s, which holds data that cannot be read; reads that reach it are refused: %s", detail, jsErrorString(err)))
		},
		ReportRecovery: func(detail string) { logger.Error(detail) },
		ColdAfterDays:  coldAfter,
		ReportArchive: func(err error) {
			logger.Warn("SQLite Session archive maintenance failed: " + jsErrorString(err))
		},
		Recovery: Recovery(config.Recovery),
		ReportUpgrade: func(from, to int) {
			logger.Info(fmt.Sprintf("Upgrading the Session database from schema version %d to %d; Sessions open when it finishes", from, to))
		},
	})
	p.migration = newLegacySessionMigration(jsonlBackend, p.sqlite, func(id session.SessionID) (bool, error) {
		snapshot, err := p.selected(context.Background(), id)
		return snapshot != nil, err
	}, p.publish)
	return p, nil
}

// Store exposes the underlying store (Go-only, tests and session-query).
func (p *SqliteSessionPersistence) Store() *SqliteStore { return p.sqlite }

// Start initializes SQLite before a Session is created or opened.
func (p *SqliteSessionPersistence) Start() error { return p.sqlite.Start() }

// acquireCreationLease claims the existing artifact lock before a new
// Session first commits.
func (p *SqliteSessionPersistence) acquireCreationLease(header session.SessionHeader) (releaser, error) {
	dir, err := jsonl.SessionDir(p.rootPath, header.Cwd, header.ID)
	if err != nil {
		return nil, err
	}
	lease, err := jsonl.AcquireSessionWriteLease(dir, header.ID)
	if err != nil {
		return nil, err
	}
	stored, err := p.jsonl.HasStoredJsonl(header.ID)
	if err == nil && stored {
		err = &sessionpersistence.SessionAlreadyExistsError{SessionID: header.ID}
	}
	if err != nil {
		if releaseErr := lease.Release(); releaseErr != nil {
			return nil, aggregate("Session creation and lock release failed", err, releaseErr)
		}
		return nil, err
	}
	return lease, nil
}

func (p *SqliteSessionPersistence) markerPath(id session.SessionID) string {
	sum := sha256.Sum256([]byte(id))
	return filepath.Join(p.directory, hex.EncodeToString(sum[:])+".json")
}

// routingReadSeam is a Go-only seam standing in for the vitest
// `node:fs/promises` readFile spy of list-concurrency.spec.ts: it reports each
// routing record read. Nil in production.
var routingReadSeam struct {
	mu   sync.RWMutex
	hook func(path string)
}

// setRoutingReadSeam installs or clears the routing-record read observer.
func setRoutingReadSeam(hook func(path string)) {
	routingReadSeam.mu.Lock()
	defer routingReadSeam.mu.Unlock()
	routingReadSeam.hook = hook
}

func noteRoutingRead(path string) {
	routingReadSeam.mu.RLock()
	hook := routingReadSeam.hook
	routingReadSeam.mu.RUnlock()
	if hook != nil {
		hook(path)
	}
}

// readMarker decodes one routing record and requires it to name id in the
// configured database.
func (p *SqliteSessionPersistence) readMarker(text []byte, path string, id session.SessionID) error {
	noteRoutingRead(path)
	value, err := sf.ParseJSON(text)
	var stored *sf.Object
	if err == nil {
		var ok bool
		stored, ok = sf.AsObject(value)
		if !ok || stored.Len() != 2 {
			err = &zodIssue{"", "invalid routing record"}
		} else if _, ok := stored.At("id").(string); !ok {
			err = &zodIssue{"id", "expected string"}
		} else if _, ok := stored.At("database").(string); !ok {
			err = &zodIssue{"database", "expected string"}
		}
	}
	if err != nil {
		return harness("Stored Segment routing record is invalid: "+path, "SESSION_STORAGE_CORRUPT", err)
	}
	if stored.At("id") != string(id) || stored.At("database") != p.sqlite.Path {
		return harness("Recorded Segment storage differs from the configured database; restore the original configuration", "SESSION_STORAGE_IDENTITY", nil)
	}
	return nil
}

func (p *SqliteSessionPersistence) selected(ctx context.Context, id session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error) {
	path := p.markerPath(id)
	text, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		if err := p.sqlite.AssertRoutingDatabase(); err != nil {
			return nil, err
		}
		return p.sqlite.Stat(ctx, id)
	}
	if err := p.readMarker(text, path, id); err != nil {
		return nil, err
	}
	if err := p.sqlite.AssertRoutingDatabase(); err != nil {
		return nil, err
	}
	snapshot, err := p.sqlite.Stat(ctx, id)
	if err != nil {
		return nil, err
	}
	if snapshot == nil {
		if ok, err := p.sqlite.HasDatabase(); err != nil {
			return nil, err
		} else if !ok {
			return nil, harness("Recorded Segment database is missing; restore it before opening the Session", "SESSION_STORAGE_MISSING", nil)
		}
		return nil, &sessionpersistence.SessionPersistenceNotFoundError{SessionID: id}
	}
	return snapshot, nil
}

// publish atomically publishes durable backend selection once per Session
// after the database commit.
func (p *SqliteSessionPersistence) publish(id session.SessionID) error {
	p.mu.Lock()
	done := p.publishedRoutes[id]
	p.mu.Unlock()
	if done {
		return nil
	}
	if err := os.MkdirAll(p.directory, 0o700); err != nil {
		return err
	}
	path := p.markerPath(id)
	if text, err := os.ReadFile(path); err == nil {
		if err := p.readMarker(text, path, id); err != nil {
			return err
		}
		if err := syncDirectory(p.directory); err != nil {
			return err
		}
		p.markPublished(id)
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	temporary := filepath.Join(p.directory, ".route-"+randomUUID()+".tmp")
	content := sf.Stringify(sf.NewObject("id", string(id), "database", p.sqlite.Path)) + "\n"
	if err := publishNewFile(temporary, path, []byte(content)); err != nil {
		if !errors.Is(err, fs.ErrExist) {
			return err
		}
		text, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		if err := p.readMarker(text, path, id); err != nil {
			return err
		}
		if err := syncDirectory(p.directory); err != nil {
			return err
		}
	}
	p.markPublished(id)
	return nil
}

// routingNames reads the routing directory names within the shared list
// budget, so routing scans and JSONL listing never exceed the configured
// concurrency.
func (p *SqliteSessionPersistence) routingNames(ctx context.Context) ([]string, error) {
	select {
	case p.listSlots <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-p.listSlots }()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(p.directory)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(entries))
	for index, entry := range entries {
		names[index] = entry.Name()
	}
	return names, nil
}

func (p *SqliteSessionPersistence) markPublished(id session.SessionID) {
	p.mu.Lock()
	p.publishedRoutes[id] = true
	p.mu.Unlock()
}

// Create implements SessionPersistence.
func (p *SqliteSessionPersistence) Create(ctx context.Context, header session.SessionHeader, options *sessionpersistence.SessionPersistenceCreateOptions) (sessionpersistence.SessionHandle, error) {
	if p.Spec != nil && p.Spec.Create != nil {
		p.Spec.Create(header, options)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	snapshot, err := sessionpersistence.MaterializeCreateHeader(header)
	if err != nil {
		return nil, err
	}
	if err := p.Start(); err != nil {
		return nil, err
	}
	if err := p.sqlite.AssertRoutingDatabase(); err != nil {
		return nil, err
	}
	if stored, err := p.jsonl.HasStoredJsonl(snapshot.ID); err != nil {
		return nil, err
	} else if stored {
		return nil, &sessionpersistence.SessionAlreadyExistsError{SessionID: snapshot.ID}
	}
	handle, err := p.sqlite.Create(ctx, snapshot, options)
	if err != nil {
		return nil, err
	}
	return handle, nil
}

// Open implements SessionPersistence.
func (p *SqliteSessionPersistence) Open(ctx context.Context, id session.SessionID, access sessionpersistence.SessionAccess) (sessionpersistence.SessionHandle, error) {
	if p.Spec != nil && p.Spec.Open != nil {
		p.Spec.Open(id)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := p.Start(); err != nil {
		return nil, err
	}
	selected, err := p.selected(ctx, id)
	if err != nil {
		return nil, err
	}
	if selected != nil {
		handle, err := p.sqlite.Open(ctx, id, access, nil)
		if err != nil {
			return nil, err
		}
		return handle, nil
	}
	return p.migration.open(ctx, id, access)
}

// Stat implements SessionPersistence.
func (p *SqliteSessionPersistence) Stat(ctx context.Context, id session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error) {
	if p.Spec != nil && p.Spec.Stat != nil {
		p.Spec.Stat(id)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	snapshot, err := p.selected(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if snapshot == nil {
		return p.jsonl.Stat(ctx, id)
	}
	return snapshot, nil
}

// List implements SessionPersistence.
func (p *SqliteSessionPersistence) List(ctx context.Context) ([]sessionpersistence.SessionPersistenceSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := p.sqlite.AssertRoutingDatabase(); err != nil {
		return nil, err
	}
	// Routing records publish after their commit, so reading them first
	// guarantees each one's row is in the later scan; an unreadable directory
	// cannot prove that, so the listing refuses.
	if _, err := p.routingNames(ctx); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	var segmented, entries []sessionpersistence.SessionPersistenceSnapshot
	var omitted map[session.SessionID]bool
	var scanErr, listErr error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); segmented, omitted, scanErr = p.sqlite.Scan(ctx) }()
	go func() { defer wg.Done(); entries, listErr = p.jsonl.List(ctx) }()
	wg.Wait()
	if scanErr != nil {
		return nil, scanErr
	}
	if listErr != nil {
		return nil, listErr
	}
	known := map[session.SessionID]bool{}
	for _, entry := range segmented {
		known[entry.Header.ID] = true
	}
	for id := range omitted {
		known[id] = true
	}
	routed := map[string]bool{}
	for id := range known {
		routed[filepath.Base(p.markerPath(id))] = true
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// The scan above may have recovered an unreadable database and moved the
	// records aside with its bytes, so the directory is read again; a vanished
	// directory then means no record is left to report (DSH swallows this
	// read, and only this one).
	names, _ := p.routingNames(ctx)
	for _, name := range names {
		if strings.HasSuffix(name, ".json") && !routed[name] {
			return nil, harness("Recorded Segment Session is missing; restore its database before listing Sessions", "SESSION_STORAGE_MISSING", nil)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := make([]sessionpersistence.SessionPersistenceSnapshot, 0, len(entries)+len(segmented))
	for _, entry := range entries {
		if !known[entry.Header.ID] {
			out = append(out, entry)
		}
	}
	return append(out, segmented...), nil
}

// Flush implements SessionPersistence.
func (p *SqliteSessionPersistence) Flush(ctx context.Context) error { return p.sqlite.Flush(ctx) }

// CompactStorage reclaims unused SQLite pages and truncates the WAL on an
// isolated connection (internal to this provider, as in DSH).
func (p *SqliteSessionPersistence) CompactStorage() (SessionStorageCompaction, error) {
	return p.sqlite.CompactStorage()
}

// Close stops admission, settles imports, and closes the store.
func (p *SqliteSessionPersistence) Close() error {
	p.migration.close()
	return p.sqlite.Close()
}
