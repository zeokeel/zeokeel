// Port of DSH packages/session/session-persistence-jsonl/src/index.ts.
//
// The JSONL `sessionPersistence` backend: one directory per session under a
// project directory, a current v4 generation file (`session.v4.jsonl[.zstd]`),
// lazy materialization by no-overwrite publication, single-writer leases,
// torn-tail recovery, historical generation migration, and header-only
// stat/list.

package sessionpersistencejsonl

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	catalog "github.com/zeokeel/zeokeel/packages/session/session-format-catalog"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
)

// Name is the DSH plugin name.
const Name = "session-persistence-jsonl"

const (
	coldLogMemoMaxEntries   = 2
	defaultCompression      = CompressionZstd
	defaultListConcurrency  = 3
	errAbortedPreparation   = "session migration preparation aborted"
	locationKindJsonl       = "jsonl"
	duplicateIDMessage      = `duplicate JSONL session id "%s" appears in multiple project directories`
	refuseMaterializeFormat = `refusing to materialize "%s": a log already exists on disk (open it instead)`
)

var _ = errAbortedPreparation

// Config is the plugin configuration.
type Config struct {
	// Root is the sessions root directory (DSH profiles: dshHomePath('sessions')).
	Root string `json:"root"`
	// Compression is 'zstd' (default) or 'none'.
	Compression JsonlCompression `json:"compression,omitempty"`
	// ListConcurrency bounds parallel directory/header reads (default 3).
	ListConcurrency int `json:"listConcurrency,omitempty"`
}

type generationHeader struct {
	header       session.SessionHeader
	formatStatus sessionpersistence.FormatStatus
}

type storedLog struct {
	status              string // "current" | "prepared"
	meta                session.SessionHeader
	events              []session.SessionEvent
	tornTruncateTo      int
	recoveredTail       []session.SessionEvent
	inheritedEventCount session.SessionLogOffset
	revision            sessionpersistence.SessionPersistenceRevision

	validateRelatedSources func() error
	publicationSource      resolvedGeneration
	publication            *PreparedJsonlMigration
}

func (s *storedLog) readResult() sessionpersistence.SessionHandleReadResult {
	return sessionpersistence.SessionHandleReadResult{EventState: session.SeedSharedFrozen, Events: s.events}
}

type resolvedGeneration struct {
	sourcePath    string
	sourceVersion int
	currentPath   string
}

type listedHeader struct {
	revision string
	metadata *generationHeader
}

type listedArtifact struct {
	generationHeader
	path          string
	sourceVersion int
	identity      JsonlPhysicalIdentity
}

func fileRevision(identity JsonlPhysicalIdentity) sessionpersistence.SessionPersistenceRevision {
	return sessionpersistence.SessionPersistenceRevision(identity.String())
}

func corpusDigest(revisions [][2]string) string {
	byPath := map[string]string{}
	for _, entry := range revisions {
		byPath[entry[0]] = entry[1]
	}
	paths := make([]string, 0, len(byPath))
	for path := range byPath {
		paths = append(paths, path)
	}
	slices.SortFunc(paths, sf.CompareUTF16)
	hash := sha256.New()
	for _, path := range paths {
		line, _ := json.Marshal([]string{path, byPath[path]})
		hash.Write(jsJSONString(line))
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// jsJSONString undoes encoding/json's HTML escaping so the bytes match
// JSON.stringify.
func jsJSONString(raw []byte) []byte {
	raw = bytes.ReplaceAll(raw, []byte(`<`), []byte("<"))
	raw = bytes.ReplaceAll(raw, []byte(`>`), []byte(">"))
	raw = bytes.ReplaceAll(raw, []byte(`&`), []byte("&"))
	raw = bytes.ReplaceAll(raw, []byte(` `), []byte(" "))
	return bytes.ReplaceAll(raw, []byte(` `), []byte(" "))
}

func isNotExist(err error) bool { return errors.Is(err, fs.ErrNotExist) }

// JsonlSessionPersistence is the JSONL SessionPersistence backend.
type JsonlSessionPersistence struct {
	root        string
	compression JsonlCompression
	listSlots   chan struct{}
	tracker     *JsonlBackendTracker
	warn        func(string)

	rootOnce  sync.Once
	rootErr   error
	memoMu    sync.Mutex
	coldMemo  map[session.SessionID]*storedLog
	coldOrder []session.SessionID
	listed    map[string]listedHeader

	prepMu       sync.Mutex
	preparations map[session.SessionID]*migrationPreparation
}

type migrationPreparation struct {
	sourcePath     string
	sourceRevision sessionpersistence.SessionPersistenceRevision
	done           chan struct{}
	result         *storedLog
	err            error
}

var _ sessionpersistence.SessionPersistence = (*JsonlSessionPersistence)(nil)

// NewJsonlSessionPersistence creates the backend over config. tracker may be
// nil (a private tracker); warn receives backend warnings (may be nil).
func NewJsonlSessionPersistence(config Config, tracker *JsonlBackendTracker, warn func(string)) (*JsonlSessionPersistence, error) {
	if catalog.SessionFormatCatalog.CurrentVersion() != session.SessionFormatVersion {
		return nil, fmt.Errorf("session-persistence-jsonl: format catalog v%d does not match Session v%d", catalog.SessionFormatCatalog.CurrentVersion(), session.SessionFormatVersion)
	}
	root, err := filepath.Abs(config.Root)
	if err != nil {
		return nil, err
	}
	compression := config.Compression
	if compression == "" {
		compression = defaultCompression
	}
	if compression != CompressionZstd && compression != CompressionNone {
		return nil, fmt.Errorf("session-persistence-jsonl: unknown compression %q", string(compression))
	}
	concurrency := config.ListConcurrency
	if concurrency <= 0 {
		concurrency = defaultListConcurrency
	}
	if tracker == nil {
		tracker = NewJsonlBackendTracker(Name)
	}
	if warn == nil {
		warn = func(string) {}
	}
	p := &JsonlSessionPersistence{
		root: root, compression: compression, listSlots: make(chan struct{}, concurrency),
		tracker: tracker, warn: warn,
		coldMemo: map[session.SessionID]*storedLog{}, listed: map[string]listedHeader{},
		preparations: map[session.SessionID]*migrationPreparation{},
	}
	if _, err := os.ReadDir(root); err != nil && !isNotExist(err) {
		return nil, err
	}
	return p, nil
}

// Root returns the resolved storage root.
func (p *JsonlSessionPersistence) Root() string { return p.root }

// Compression returns the configured physical encoding.
func (p *JsonlSessionPersistence) Compression() JsonlCompression { return p.compression }

func (p *JsonlSessionPersistence) locate(meta session.SessionHeader) *sessionpersistence.SessionLocation {
	path, _ := LogPath(p.root, meta.Cwd, meta.ID, p.compression)
	return &sessionpersistence.SessionLocation{Kind: locationKindJsonl, Path: path}
}

// LegacySessionSnapshot is a stored session read for import elsewhere.
type LegacySessionSnapshot struct {
	Header              session.SessionHeader
	InheritedEventCount session.SessionLogOffset
	Events              []session.SessionEvent
}

// Prepare reads one stored session for import into another backend; commit
// revalidates related historical sources before publishing.
func (p *JsonlSessionPersistence) Prepare(ctx context.Context, id session.SessionID) (func(publish func(LegacySessionSnapshot) error) error, error) {
	if err := p.ensureRootEncoding(); err != nil {
		return nil, err
	}
	stored, err := p.requireStoredLog(ctx, id)
	if err != nil {
		return nil, err
	}
	snapshot := LegacySessionSnapshot{Header: stored.meta, InheritedEventCount: stored.inheritedEventCount, Events: stored.events}
	return func(publish func(LegacySessionSnapshot) error) error {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		if stored.status == "prepared" {
			if err := stored.validateRelatedSources(); err != nil {
				return err
			}
		}
		return publish(snapshot)
	}, nil
}

// HasStoredJsonl reports whether a materialized generation exists for id.
func (p *JsonlSessionPersistence) HasStoredJsonl(id session.SessionID) (bool, error) {
	if err := p.ensureRootEncoding(); err != nil {
		return false, err
	}
	selected, err := p.findLog(context.Background(), id)
	return selected != nil, err
}

// Create implements SessionPersistence.
func (p *JsonlSessionPersistence) Create(ctx context.Context, header session.SessionHeader, options *sessionpersistence.SessionPersistenceCreateOptions) (sessionpersistence.SessionHandle, error) {
	if options == nil {
		options = &sessionpersistence.SessionPersistenceCreateOptions{}
	}
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	snapshot, err := sessionpersistence.MaterializeCreateHeader(header)
	if err != nil {
		return nil, err
	}
	if _, err := ToHeaderLine(snapshot, options.InheritedEventCount); err != nil {
		return nil, err
	}
	inherited := session.SessionLogOffset(0)
	if options.InheritedEventCount != nil {
		inherited = *options.InheritedEventCount
	}
	if err := p.ensureRootEncoding(); err != nil {
		return nil, err
	}
	if p.tracker.hasPending(snapshot.ID) {
		return nil, &sessionpersistence.SessionAlreadyExistsError{SessionID: snapshot.ID}
	}
	existing, err := p.findLog(ctx, snapshot.ID)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		return nil, &sessionpersistence.SessionAlreadyExistsError{SessionID: snapshot.ID}
	}
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	if err := p.tracker.registerCreated(snapshot, inherited); err != nil {
		return nil, err
	}
	handle := p.tracker.adopt(newHandle(p, snapshot.ID, snapshot, sessionpersistence.AccessWrite, storageHandleState{
		materialized: false, tornTruncateTo: -1, inheritedEventCount: inherited,
	}, nil))
	if options.ParentSource == nil {
		return handle, nil
	}
	if len(options.ParentSource.Events) == 0 {
		err = handle.Flush(ctx)
	} else {
		err = handle.Append(ctx, options.ParentSource.Events)
	}
	if err != nil {
		if closeErr := handle.Close(); closeErr != nil {
			return nil, &aggregateError{msg: "Fork creation and handle cleanup failed", errs: []error{err, closeErr}}
		}
		return nil, err
	}
	return handle, nil
}

// Open implements SessionPersistence.
func (p *JsonlSessionPersistence) Open(ctx context.Context, id session.SessionID, access sessionpersistence.SessionAccess) (sessionpersistence.SessionHandle, error) {
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	if err := p.ensureRootEncoding(); err != nil {
		return nil, err
	}
	if access == sessionpersistence.AccessRead {
		p.tracker.waitClose(id)
		if err := ctxErr(ctx); err != nil {
			return nil, err
		}
		if pending, ok := p.tracker.pendingOf(id); ok {
			return p.tracker.adopt(newHandle(p, id, pending.header, sessionpersistence.AccessRead, storageHandleState{
				tornTruncateTo: -1, inheritedEventCount: pending.inheritedEventCount,
			}, nil)), nil
		}
		stored, err := p.requireStoredLog(ctx, id)
		var changed *JsonlGenerationSourceChangedError
		if errors.As(err, &changed) {
			stored, err = p.requireStoredLog(ctx, id)
		}
		if err != nil {
			return nil, err
		}
		state := storageHandleState{materialized: true, tornTruncateTo: -1, inheritedEventCount: stored.inheritedEventCount}
		if stored.status == "prepared" {
			primed := stored.readResult()
			state.primed = &primed
		}
		return p.tracker.adopt(newHandle(p, id, stored.meta, sessionpersistence.AccessRead, state, nil)), nil
	}
	if err := p.tracker.claimWrite(id); err != nil {
		return nil, err
	}
	var lease *SessionWriteLease
	handle, err := func() (*JsonlSessionHandle, error) {
		resolved, err := p.findLog(ctx, id)
		if err != nil {
			return nil, err
		}
		if resolved == nil {
			return nil, &sessionpersistence.SessionPersistenceNotFoundError{SessionID: id}
		}
		lease, err = AcquireSessionWriteLease(filepath.Dir(resolved.currentPath), id)
		if err != nil {
			return nil, err
		}
		stored, err := p.requireStoredLog(ctx, id)
		if err != nil {
			return nil, err
		}
		if err := ctxErr(ctx); err != nil {
			return nil, err
		}
		if stored.status == "prepared" {
			stored, err = p.publishStoredMigration(id, stored)
			if err != nil {
				return nil, err
			}
		}
		if err := ctxErr(ctx); err != nil {
			return nil, err
		}
		primed := stored.readResult()
		return newHandle(p, id, stored.meta, sessionpersistence.AccessWrite, storageHandleState{
			cursor:              len(stored.events),
			materialized:        true,
			tornTruncateTo:      stored.tornTruncateTo,
			recoveredTail:       stored.recoveredTail,
			hasRecoveredTail:    true,
			inheritedEventCount: stored.inheritedEventCount,
			primed:              &primed,
		}, lease), nil
	}()
	if err != nil {
		var releaseErr error
		if lease != nil {
			releaseErr = lease.Release()
		}
		p.tracker.releaseClaim(id)
		if releaseErr != nil {
			return nil, &aggregateError{msg: fmt.Sprintf(`session "%s": write open failed and its lock release failed`, string(id)), errs: []error{err, releaseErr}}
		}
		return nil, err
	}
	return p.tracker.adopt(handle), nil
}

// Flush implements SessionPersistence.
func (p *JsonlSessionPersistence) Flush(ctx context.Context) error { return p.tracker.flushAll(ctx) }

// Stat implements SessionPersistence.
func (p *JsonlSessionPersistence) Stat(ctx context.Context, id session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error) {
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	if err := p.ensureRootEncoding(); err != nil {
		return nil, err
	}
	if pending, ok := p.tracker.pendingOf(id); ok {
		return &sessionpersistence.SessionPersistenceSnapshot{Header: pending.header, Revision: pending.revision}, nil
	}
	selected, err := p.findLog(ctx, id)
	if err != nil || selected == nil {
		return nil, err
	}
	metadata, err := p.readGenerationHeader(ctx, *selected, id)
	if err != nil || metadata == nil {
		return nil, err
	}
	identity, err := statIdentity(selected.sourcePath)
	if err != nil {
		if isNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	revision := fileRevision(identity)
	if selected.sourceVersion < session.SessionFormatVersion {
		corpus, err := p.historicalCorpusRevision(ctx)
		if err != nil {
			return nil, err
		}
		revision = sessionpersistence.SessionPersistenceRevision(string(revision) + ":" + corpus)
	}
	size := identity.Size
	return &sessionpersistence.SessionPersistenceSnapshot{
		Header:       metadata.header,
		FormatStatus: metadata.formatStatus,
		Revision:     revision,
		SizeBytes:    &size,
		Location:     &sessionpersistence.SessionLocation{Kind: locationKindJsonl, Path: selected.sourcePath},
	}, nil
}

// List implements SessionPersistence.
func (p *JsonlSessionPersistence) List(ctx context.Context) ([]sessionpersistence.SessionPersistenceSnapshot, error) {
	pending := p.tracker.pendingEntries()
	artifacts, revisions, err := p.listArtifacts(ctx)
	if err != nil {
		return nil, err
	}
	corpus := ""
	for _, artifact := range artifacts {
		if artifact.sourceVersion < session.SessionFormatVersion {
			corpus = corpusDigest(revisions)
			break
		}
	}
	snapshots := []sessionpersistence.SessionPersistenceSnapshot{}
	listed := map[session.SessionID]bool{}
	for _, artifact := range artifacts {
		listed[artifact.header.ID] = true
		revision := fileRevision(artifact.identity)
		if artifact.sourceVersion < session.SessionFormatVersion {
			revision = sessionpersistence.SessionPersistenceRevision(string(revision) + ":" + corpus)
		}
		size := artifact.identity.Size
		snapshots = append(snapshots, sessionpersistence.SessionPersistenceSnapshot{
			Header:       artifact.header,
			FormatStatus: artifact.formatStatus,
			Revision:     revision,
			SizeBytes:    &size,
			Location:     &sessionpersistence.SessionLocation{Kind: locationKindJsonl, Path: artifact.path},
		})
	}
	for _, entry := range pending {
		if !listed[entry.header.ID] {
			snapshots = append(snapshots, sessionpersistence.SessionPersistenceSnapshot{Header: entry.header, Revision: entry.revision})
		}
	}
	return snapshots, ctxErr(ctx)
}

func (p *JsonlSessionPersistence) requireStoredLog(ctx context.Context, id session.SessionID) (*storedLog, error) {
	p.tracker.waitClose(id)
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	selected, err := p.findLog(ctx, id)
	if err != nil {
		return nil, err
	}
	if selected == nil {
		return nil, &sessionpersistence.SessionPersistenceNotFoundError{SessionID: id}
	}
	if selected.sourceVersion < session.SessionFormatVersion {
		identity, err := statIdentity(selected.sourcePath)
		if err != nil {
			return nil, err
		}
		return p.awaitMigration(ctx, id, *selected, fileRevision(identity))
	}
	if selected.sourceVersion > session.SessionFormatVersion {
		header, err := p.readGenerationHeader(ctx, *selected, id)
		if err != nil {
			return nil, err
		}
		if header == nil {
			return nil, &sessionpersistence.SessionPersistenceCorruptionError{
				Message: fmt.Sprintf(`session "%s": stored log has a malformed header (raw log: %s)`, string(id), selected.sourcePath),
				Cause:   errors.New("malformed Session header"),
			}
		}
		return nil, &sessionpersistence.SessionFormatUnsupportedError{
			Message:  fmt.Sprintf("%s (raw log: %s)", sessionpersistence.SessionFormatVersionRefusal(string(id), selected.sourceVersion), selected.sourcePath),
			Location: &sessionpersistence.SessionLocation{Kind: locationKindJsonl, Path: selected.sourcePath},
		}
	}
	return p.readCurrentLog(ctx, selected.sourcePath, id)
}

// awaitMigration shares one preparation per (id, source revision).
func (p *JsonlSessionPersistence) awaitMigration(ctx context.Context, id session.SessionID, selected resolvedGeneration, sourceRevision sessionpersistence.SessionPersistenceRevision) (*storedLog, error) {
	p.prepMu.Lock()
	preparation := p.preparations[id]
	if preparation == nil || preparation.sourcePath != selected.sourcePath || preparation.sourceRevision != sourceRevision {
		preparation = &migrationPreparation{sourcePath: selected.sourcePath, sourceRevision: sourceRevision, done: make(chan struct{})}
		p.preparations[id] = preparation
		created := preparation
		go func() {
			created.result, created.err = p.loadStoredMigration(id, selected, sourceRevision)
			p.prepMu.Lock()
			if p.preparations[id] == created {
				delete(p.preparations, id)
			}
			p.prepMu.Unlock()
			close(created.done)
		}()
	}
	p.prepMu.Unlock()
	select {
	case <-preparation.done:
		return preparation.result, preparation.err
	case <-ctxDone(ctx):
		return nil, ctx.Err()
	}
}

func (p *JsonlSessionPersistence) loadStoredMigration(id session.SessionID, selected resolvedGeneration, sourceRevision sessionpersistence.SessionPersistenceRevision) (*storedLog, error) {
	if memo := p.memoGet(id); memo != nil && memo.status == "prepared" && memo.revision == sourceRevision {
		if err := memo.validateRelatedSources(); err != nil {
			p.memoDelete(id)
			return nil, p.generationFailure(id, selected, err)
		}
		p.memoize(id, memo)
		return memo, nil
	}
	return p.prepareStoredMigration(id, selected)
}

func (p *JsonlSessionPersistence) prepareStoredMigration(id session.SessionID, selected resolvedGeneration) (*storedLog, error) {
	ctx := context.Background()
	children := func() ([]catalogSource, error) {
		artifacts, _, err := p.listArtifacts(ctx)
		if err != nil {
			return nil, err
		}
		var out []catalogSource
		for _, artifact := range artifacts {
			if artifact.header.Origin == session.OriginSubagent && artifact.header.ParentSession == id {
				out = append(out, catalogSource{header: artifact.header, path: artifact.path})
			}
		}
		return out, nil
	}
	var validateRelatedSources func() error
	prepared, err := func() (*PreparedJsonlMigration, error) {
		sources, err := children()
		if err != nil {
			return nil, err
		}
		related, err := prepareCatalogFacts(ctx, id, sources, p.compression)
		if err != nil {
			return nil, err
		}
		for _, failure := range related.failures {
			p.warn(fmt.Sprintf(`%s: session "%s" catalog retained a child with unknown descriptor (raw log: %s): %s`, Name, string(id), failure.path, jsErrorString(failure.err)))
		}
		membership := sourcePaths(sources)
		validateRelatedSources = func() error {
			current, err := children()
			if err != nil {
				return err
			}
			after := sourcePaths(current)
			for _, path := range after {
				if !slices.Contains(membership, path) {
					return &JsonlGenerationSourceChangedError{Path: path}
				}
			}
			for _, path := range membership {
				if !slices.Contains(after, path) {
					return &JsonlGenerationSourceChangedError{Path: path}
				}
			}
			return related.validate()
		}
		childCatalog, err := catalog.CreateSessionFormatCatalogWithChildren(related.facts)
		if err != nil {
			return nil, err
		}
		return PrepareJsonlMigration(ctx, PrepareJsonlMigrationOptions{
			SourcePath:    selected.sourcePath,
			SourceVersion: selected.sourceVersion,
			CurrentPath:   selected.currentPath,
			Compression:   p.compression,
			CreateRestore: func(header *sf.Object) (sf.Restore, error) {
				return childCatalog.CreateRestore(header, sf.RestoreOptions{Recovery: sf.RecoveryRecoverable, Validation: sf.ValidationTransformed})
			},
			ValidateRelatedSources: validateRelatedSources,
			ValidateHistoricalHeader: func(header *sf.Object) error {
				return p.validateSourceIdentity(selected, header, id)
			},
		})
	}()
	if err != nil {
		return nil, p.generationFailure(id, selected, err)
	}
	meta, err := HeaderFromLogical(prepared.Artifact.Header)
	if err != nil {
		return nil, err
	}
	if err := sessionpersistence.AssertStoredID(id, meta); err != nil {
		return nil, err
	}
	events, err := eventsFromValues(prepared.Artifact.Events)
	if err != nil {
		return nil, p.generationFailure(id, selected, err)
	}
	location := &sessionpersistence.SessionLocation{Kind: locationKindJsonl, Path: selected.sourcePath}
	if _, err := sessionpersistence.ValidateStoredEvents(meta, events, location); err != nil {
		return nil, err
	}
	stored := &storedLog{
		status:                 "prepared",
		validateRelatedSources: validateRelatedSources,
		meta:                   meta,
		events:                 events,
		tornTruncateTo:         -1,
		recoveredTail:          []session.SessionEvent{},
		inheritedEventCount:    session.SessionLogOffset(prepared.Artifact.InheritedEventCount),
		revision:               fileRevision(prepared.SourceIdentity),
		publicationSource:      selected,
		publication:            prepared,
	}
	p.memoize(id, stored)
	return stored, nil
}

func sourcePaths(sources []catalogSource) []string {
	out := make([]string, len(sources))
	for i, source := range sources {
		out[i] = source.path
	}
	slices.Sort(out)
	return out
}

func eventsFromValues(values []sf.Event) ([]session.SessionEvent, error) {
	events := make([]session.SessionEvent, len(values))
	for i, value := range values {
		event, err := session.EventFromValue(value)
		if err != nil {
			return nil, err
		}
		events[i] = event
	}
	return events, nil
}

func (p *JsonlSessionPersistence) publishStoredMigration(id session.SessionID, stored *storedLog) (*storedLog, error) {
	identity, err := stored.publication.Publish()
	if err != nil {
		if p.memoGet(id) == stored {
			p.memoDelete(id)
		}
		return nil, p.generationFailure(id, stored.publicationSource, err)
	}
	published := &storedLog{
		status:              "current",
		meta:                stored.meta,
		events:              stored.events,
		tornTruncateTo:      stored.tornTruncateTo,
		recoveredTail:       stored.recoveredTail,
		inheritedEventCount: stored.inheritedEventCount,
		revision:            fileRevision(identity),
	}
	p.memoize(id, published)
	return published, nil
}

func (p *JsonlSessionPersistence) generationFailure(id session.SessionID, selected resolvedGeneration, err error) error {
	var unsupported *JsonlGenerationUnsupportedMigrationError
	if errors.As(err, &unsupported) {
		return &sessionpersistence.SessionFormatUnsupportedError{
			Message:  fmt.Sprintf("%s; source v%d artifact remains unchanged (raw log: %s)", unsupported.Error(), unsupported.FromVersion, selected.sourcePath),
			Location: &sessionpersistence.SessionLocation{Kind: locationKindJsonl, Path: selected.sourcePath},
		}
	}
	var changed *JsonlGenerationSourceChangedError
	var refusal *sessionpersistence.SessionFormatUnsupportedError
	var corruption *sessionpersistence.SessionPersistenceCorruptionError
	if errors.As(err, &changed) || errors.As(err, &refusal) || errors.As(err, &corruption) || isErrno(err) ||
		errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return &sessionpersistence.SessionPersistenceCorruptionError{
		Message: fmt.Sprintf(`session "%s": stored log is corrupt: %s (raw log: %s)`, string(id), jsErrorString(err), selected.sourcePath),
		Cause:   err,
	}
}

func (p *JsonlSessionPersistence) readCurrentLog(ctx context.Context, path string, expectedID session.SessionID) (*storedLog, error) {
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	probe, err := statIdentity(path)
	if err != nil {
		return nil, err
	}
	if memo := p.memoGet(expectedID); memo != nil && memo.status == "current" && memo.revision == fileRevision(probe) {
		p.memoize(expectedID, memo)
		return memo, nil
	}
	current, err := ReadStableJsonlFile(ctx, path)
	if err != nil {
		return nil, err
	}
	return p.decodeStoredLog(ctx, path, expectedID, current.Bytes, fileRevision(current.Identity))
}

// readStoredLog implements jsonlHandleStorage.
func (p *JsonlSessionPersistence) readStoredLog(ctx context.Context, path string, expectedID session.SessionID) (sessionpersistence.SessionHandleReadResult, error) {
	stored, err := p.readCurrentLog(ctx, path, expectedID)
	if err != nil {
		return sessionpersistence.SessionHandleReadResult{}, err
	}
	return stored.readResult(), nil
}

type decodedLog struct {
	meta                session.SessionHeader
	inheritedEventCount session.SessionLogOffset
	events              []session.SessionEvent
	tornTruncateTo      int
	recoveredTail       []session.SessionEvent
}

func (p *JsonlSessionPersistence) decodeStoredLog(ctx context.Context, path string, expectedID session.SessionID, buffer []byte, revision sessionpersistence.SessionPersistenceRevision) (*storedLog, error) {
	var parsed decodedLog
	var err error
	if p.compression == CompressionZstd {
		parsed, err = readZstdPrefix(ctx, buffer)
	} else {
		var scan SessionLogScan
		scan, err = ScanLog(buffer)
		if err == nil {
			parsed = decodedLog{meta: scan.Meta, inheritedEventCount: scan.InheritedEventCount, events: scan.Events, tornTruncateTo: -1, recoveredTail: []session.SessionEvent{}}
			if scan.CommittedBytes < len(buffer) {
				parsed.tornTruncateTo = scan.CommittedBytes
			}
		}
	}
	if err != nil {
		if ctxErr(ctx) != nil {
			return nil, ctx.Err()
		}
		var refusal *sessionpersistence.SessionFormatUnsupportedError
		if errors.As(err, &refusal) {
			return nil, &sessionpersistence.SessionFormatUnsupportedError{
				Message:  fmt.Sprintf("%s (raw log: %s)", refusal.Message, path),
				Location: &sessionpersistence.SessionLocation{Kind: locationKindJsonl, Path: path},
			}
		}
		return nil, &sessionpersistence.SessionPersistenceCorruptionError{
			Message: fmt.Sprintf(`session "%s": stored log is corrupt: %s (raw log: %s)`, string(expectedID), jsErrorString(err), path),
			Cause:   err,
		}
	}
	if err := p.assertStoredIdentity(path, session.SessionFormatVersion, parsed.meta, expectedID); err != nil {
		return nil, err
	}
	if err := sessionpersistence.AssertStoredID(expectedID, parsed.meta); err != nil {
		return nil, err
	}
	if _, err := sessionpersistence.ValidateStoredEvents(parsed.meta, parsed.events, p.locate(parsed.meta)); err != nil {
		return nil, err
	}
	stored := &storedLog{
		status:              "current",
		meta:                parsed.meta,
		events:              parsed.events,
		tornTruncateTo:      parsed.tornTruncateTo,
		recoveredTail:       parsed.recoveredTail,
		inheritedEventCount: parsed.inheritedEventCount,
		revision:            revision,
	}
	p.memoize(expectedID, stored)
	return stored, nil
}

func (p *JsonlSessionPersistence) memoGet(id session.SessionID) *storedLog {
	p.memoMu.Lock()
	defer p.memoMu.Unlock()
	return p.coldMemo[id]
}

func (p *JsonlSessionPersistence) memoDelete(id session.SessionID) {
	p.memoMu.Lock()
	defer p.memoMu.Unlock()
	p.memoDeleteLocked(id)
}

func (p *JsonlSessionPersistence) memoDeleteLocked(id session.SessionID) {
	delete(p.coldMemo, id)
	p.coldOrder = slices.DeleteFunc(p.coldOrder, func(other session.SessionID) bool { return other == id })
}

// memoize keeps the two most recently used cold logs.
func (p *JsonlSessionPersistence) memoize(id session.SessionID, stored *storedLog) {
	p.memoMu.Lock()
	defer p.memoMu.Unlock()
	p.memoDeleteLocked(id)
	p.coldMemo[id] = stored
	p.coldOrder = append(p.coldOrder, id)
	for len(p.coldOrder) > coldLogMemoMaxEntries {
		p.memoDeleteLocked(p.coldOrder[0])
	}
}

// resolveCurrentLog implements jsonlHandleStorage.
func (p *JsonlSessionPersistence) resolveCurrentLog(ctx context.Context, id session.SessionID) (string, bool, error) {
	if err := p.ensureRootEncoding(); err != nil {
		return "", false, err
	}
	selected, err := p.findLog(ctx, id)
	if err != nil || selected == nil {
		return "", false, err
	}
	if selected.sourceVersion == session.SessionFormatVersion {
		return selected.sourcePath, true, nil
	}
	if selected.sourceVersion < session.SessionFormatVersion {
		return "", false, nil
	}
	return "", false, &sessionpersistence.SessionFormatUnsupportedError{
		Message:  fmt.Sprintf("%s (raw log: %s)", sessionpersistence.SessionFormatVersionRefusal(string(id), selected.sourceVersion), selected.sourcePath),
		Location: &sessionpersistence.SessionLocation{Kind: locationKindJsonl, Path: selected.sourcePath},
	}
}

// persistBatchRefusal is a Go-only test seam standing in for DSH lease.spec's
// spy on persistBatch (a drain failure); nil in production.
var persistBatchRefusal func(id session.SessionID) error

// persistBatch implements jsonlHandleStorage.
func (p *JsonlSessionPersistence) persistBatch(header session.SessionHeader, events []session.SessionEvent, isMaterialized bool, inherited session.SessionLogOffset) error {
	p.memoDelete(header.ID)
	if hook := persistBatchRefusal; hook != nil {
		if err := hook(header.ID); err != nil {
			return err
		}
	}
	if err := p.ensureRootEncoding(); err != nil {
		return err
	}
	if isMaterialized {
		return p.appendLines(header, events)
	}
	if err := p.materialize(header, inherited, events); err != nil {
		return err
	}
	p.tracker.materialized(header.ID)
	return nil
}

// persistHeader implements jsonlHandleStorage.
func (p *JsonlSessionPersistence) persistHeader(header session.SessionHeader, inherited session.SessionLogOffset) error {
	p.memoDelete(header.ID)
	if err := p.ensureRootEncoding(); err != nil {
		return err
	}
	if err := p.materialize(header, inherited, nil); err != nil {
		return err
	}
	p.tracker.materialized(header.ID)
	return nil
}

// truncateTornTail implements jsonlHandleStorage.
func (p *JsonlSessionPersistence) truncateTornTail(header session.SessionHeader, truncateTo int) error {
	p.memoDelete(header.ID)
	path, err := LogPath(p.root, header.Cwd, header.ID, p.compression)
	if err != nil {
		return err
	}
	if err := os.Truncate(path, int64(truncateTo)); err != nil {
		return err
	}
	if err := syncFile(path); err != nil {
		return err
	}
	p.warn(fmt.Sprintf(`%s: session "%s" recovered from a torn tail; incomplete tail bytes were discarded`, Name, string(header.ID)))
	return nil
}

func syncFile(path string) error {
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer file.Close()
	return file.Sync()
}

// hasPendingSession implements jsonlHandleStorage.
func (p *JsonlSessionPersistence) hasPendingSession(id session.SessionID) bool {
	return p.tracker.hasPending(id)
}

// releaseHandle implements jsonlHandleStorage.
func (p *JsonlSessionPersistence) releaseHandle(handle *JsonlSessionHandle, materialized bool) {
	p.tracker.release(handle, materialized)
}

// acquireWriteLease implements jsonlHandleStorage.
func (p *JsonlSessionPersistence) acquireWriteLease(header session.SessionHeader) (*SessionWriteLease, error) {
	if err := p.rejectOppositeArtifact(header.Cwd, header.ID); err != nil {
		return nil, err
	}
	dir, err := SessionDir(p.root, header.Cwd, header.ID)
	if err != nil {
		return nil, err
	}
	return AcquireSessionWriteLease(dir, header.ID)
}

func readZstdPrefix(ctx context.Context, buffer []byte) (decodedLog, error) {
	scan, err := ScanZstdFrames(buffer, 0)
	if err != nil {
		return decodedLog{}, err
	}
	if len(scan.Frames) == 0 {
		return decodedLog{}, errors.New("empty or header-less Zstandard session log")
	}
	var scanner *SessionLogScanner
	err = DecodeZstdFrames(buffer, scan.Frames, func(plaintext []byte) error {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		if scanner == nil {
			if err := assertIndependentHeaderFrame(plaintext); err != nil {
				return err
			}
			created, err := NewSessionLogScanner(plaintext, "")
			scanner = created
			return err
		}
		return scanner.Write(plaintext)
	})
	if err != nil {
		return decodedLog{}, err
	}
	complete := scanner.Checkpoint()
	if complete.CommittedBytes != complete.InputBytes {
		return decodedLog{}, errors.New("corrupt Zstandard session log: complete frame contains a torn JSONL record")
	}
	if scan.TornStart < 0 {
		prefix, err := scanner.Finish()
		if err != nil {
			return decodedLog{}, err
		}
		return decodedLog{meta: prefix.Meta, inheritedEventCount: prefix.InheritedEventCount, events: prefix.Events, tornTruncateTo: -1, recoveredTail: []session.SessionEvent{}}, nil
	}
	recovered, _ := DecompressZstdPrefix(buffer[scan.TornStart:])
	if err := ctxErr(ctx); err != nil {
		return decodedLog{}, err
	}
	if err := scanner.Write(recovered); err != nil {
		return decodedLog{}, err
	}
	prefix, err := scanner.Finish()
	if err != nil {
		return decodedLog{}, err
	}
	return decodedLog{
		meta:                prefix.Meta,
		inheritedEventCount: prefix.InheritedEventCount,
		events:              prefix.Events,
		tornTruncateTo:      scan.TornStart,
		recoveredTail:       append([]session.SessionEvent{}, prefix.Events[complete.EventCount:]...),
	}, nil
}

// limited runs task over items with the list concurrency bound, returning
// results in item order and the first failure in item order.
func limited[T, R any](p *JsonlSessionPersistence, items []T, task func(T) (R, error)) ([]R, []error) {
	results := make([]R, len(items))
	errs := make([]error, len(items))
	var wg sync.WaitGroup
	for i, item := range items {
		wg.Go(func() {
			p.listSlots <- struct{}{}
			defer func() { <-p.listSlots }()
			results[i], errs[i] = task(item)
		})
	}
	wg.Wait()
	return results, errs
}

func firstError(errs []error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func (p *JsonlSessionPersistence) listGenerations(ctx context.Context) ([]resolvedGeneration, error) {
	dirs, err := p.sessionDirectories(ctx)
	if err != nil {
		return nil, err
	}
	selected, errs := limited(p, dirs, func(dir string) (*resolvedGeneration, error) {
		if err := ctxErr(ctx); err != nil {
			return nil, err
		}
		return p.resolveGenerationInDirectory(dir)
	})
	if err := firstError(errs); err != nil {
		return nil, err
	}
	out := []resolvedGeneration{}
	for _, source := range selected {
		if source != nil {
			out = append(out, *source)
		}
	}
	return out, nil
}

func (p *JsonlSessionPersistence) sessionDirectories(ctx context.Context) ([]string, error) {
	projects, err := p.listProjectDirs()
	if err != nil {
		return nil, err
	}
	perProject, errs := limited(p, projects, func(project string) ([]string, error) {
		if err := ctxErr(ctx); err != nil {
			return nil, err
		}
		return p.listSessionDirs(project)
	})
	if err := firstError(errs); err != nil {
		return nil, err
	}
	var dirs []string
	for _, list := range perProject {
		dirs = append(dirs, list...)
	}
	return dirs, nil
}

func (p *JsonlSessionPersistence) historicalCorpusRevision(ctx context.Context) (string, error) {
	generations, err := p.listGenerations(ctx)
	if err != nil {
		return "", err
	}
	entries, errs := limited(p, generations, func(source resolvedGeneration) ([2]string, error) {
		identity, err := statIdentity(source.sourcePath)
		if err != nil {
			if isNotExist(err) {
				return [2]string{source.sourcePath, "missing"}, nil
			}
			return [2]string{}, err
		}
		return [2]string{source.sourcePath, string(fileRevision(identity))}, nil
	})
	if err := firstError(errs); err != nil {
		return "", err
	}
	return corpusDigest(entries), ctxErr(ctx)
}

func (p *JsonlSessionPersistence) listArtifacts(ctx context.Context) ([]listedArtifact, [][2]string, error) {
	if err := ctxErr(ctx); err != nil {
		return nil, nil, err
	}
	if err := p.ensureRootEncoding(); err != nil {
		return nil, nil, err
	}
	generations, err := p.listGenerations(ctx)
	if err != nil {
		return nil, nil, err
	}
	p.memoMu.Lock()
	previous := p.listed
	p.memoMu.Unlock()
	type outcome struct {
		selected resolvedGeneration
		revision string
		identity *JsonlPhysicalIdentity
		metadata *generationHeader
	}
	outcomes, errs := limited(p, generations, func(selected resolvedGeneration) (outcome, error) {
		if err := ctxErr(ctx); err != nil {
			return outcome{}, err
		}
		identity, err := statIdentity(selected.sourcePath)
		if err != nil {
			if isNotExist(err) {
				return outcome{selected: selected, revision: "missing"}, nil
			}
			return outcome{}, err
		}
		revision := string(fileRevision(identity))
		var metadata *generationHeader
		if memo, ok := previous[selected.sourcePath]; ok && memo.revision == revision {
			metadata = memo.metadata
		} else {
			metadata, err = p.readListedHeader(ctx, selected)
			if err != nil {
				return outcome{}, err
			}
		}
		return outcome{selected: selected, revision: revision, identity: &identity, metadata: metadata}, nil
	})
	if err := firstError(errs); err != nil {
		return nil, nil, err
	}
	listed := map[string]listedHeader{}
	var artifacts []listedArtifact
	var revisions [][2]string
	ids := map[session.SessionID]bool{}
	for _, item := range outcomes {
		revisions = append(revisions, [2]string{item.selected.sourcePath, item.revision})
		if item.identity == nil {
			continue
		}
		listed[item.selected.sourcePath] = listedHeader{revision: item.revision, metadata: item.metadata}
		if item.metadata == nil {
			continue
		}
		if ids[item.metadata.header.ID] {
			return nil, nil, fmt.Errorf(duplicateIDMessage, string(item.metadata.header.ID))
		}
		ids[item.metadata.header.ID] = true
		artifacts = append(artifacts, listedArtifact{generationHeader: *item.metadata, path: item.selected.sourcePath, sourceVersion: item.selected.sourceVersion, identity: *item.identity})
	}
	if err := ctxErr(ctx); err != nil {
		return nil, nil, err
	}
	p.memoMu.Lock()
	p.listed = listed
	p.memoMu.Unlock()
	return artifacts, revisions, nil
}

func (p *JsonlSessionPersistence) readListedHeader(ctx context.Context, selected resolvedGeneration) (*generationHeader, error) {
	header, err := p.readGenerationHeader(ctx, selected, "")
	if err != nil {
		var refusal *sessionpersistence.SessionFormatUnsupportedError
		var corruption *sessionpersistence.SessionPersistenceCorruptionError
		if errors.As(err, &refusal) || errors.As(err, &corruption) {
			return nil, nil
		}
		return nil, err
	}
	return header, nil
}

func (p *JsonlSessionPersistence) readGenerationHeader(ctx context.Context, selected resolvedGeneration, expectedID session.SessionID) (*generationHeader, error) {
	var first []byte
	var ok bool
	var err error
	if p.compression == CompressionZstd {
		first, ok, err = readFirstZstdLine(selected.sourcePath)
	} else {
		first, ok, err = readFirstLine(selected.sourcePath)
	}
	if err != nil {
		if isNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	value, err := sf.ParseJSON(first)
	if err != nil {
		return nil, nil
	}
	if err := AssertNoRetiredHeaderFields(value); err != nil {
		return nil, err
	}
	result := catalog.SessionFormatCatalog.ReadHeader(value)
	if result.HasStoredVersion && result.StoredVersion != selected.sourceVersion {
		return nil, fmt.Errorf("session generation filename identifies v%d, but its header identifies v%d", selected.sourceVersion, result.StoredVersion)
	}
	switch result.Status {
	case sf.HeaderUnsupported:
		reason := result.Reason
		if result.StoredVersion > session.SessionFormatVersion {
			physicalID := jsString(sf.Undefined)
			if o, isObject := value.(*sf.Object); isObject {
				physicalID = jsString(o.At("id"))
			}
			reason = sessionpersistence.SessionFormatVersionRefusal(physicalID, result.StoredVersion)
		}
		return nil, &sessionpersistence.SessionFormatUnsupportedError{
			Message:  fmt.Sprintf("%s (raw log: %s)", reason, selected.sourcePath),
			Location: &sessionpersistence.SessionLocation{Kind: locationKindJsonl, Path: selected.sourcePath},
		}
	case sf.HeaderMalformed:
		return nil, nil
	}
	header, err := HeaderFromLogical(result.Header)
	if err != nil {
		return nil, err
	}
	if err := p.assertStoredIdentity(selected.sourcePath, selected.sourceVersion, header, expectedID); err != nil {
		return nil, err
	}
	return &generationHeader{header: header, formatStatus: sessionpersistence.FormatStatus(result.Status)}, nil
}

func (p *JsonlSessionPersistence) materialize(meta session.SessionHeader, inherited session.SessionLogOffset, events []session.SessionEvent) error {
	project, err := ProjectDir(p.root, meta.Cwd)
	if err != nil {
		return err
	}
	dir, err := SessionDir(p.root, meta.Cwd, meta.ID)
	if err != nil {
		return err
	}
	finalPath, err := LogPath(p.root, meta.Cwd, meta.ID, p.compression)
	if err != nil {
		return err
	}
	if err := p.rejectOppositeArtifact(meta.Cwd, meta.ID); err != nil {
		return err
	}
	content, err := p.encodeMaterialization(meta, inherited, events)
	if err != nil {
		return err
	}
	if err := materializeDirs(p.root, project, dir); err != nil {
		return err
	}
	existing, err := p.resolveGenerationInDirectory(filepath.Dir(finalPath))
	if err != nil {
		return err
	}
	if existing != nil {
		return fmt.Errorf(refuseMaterializeFormat, string(meta.ID))
	}
	tmp, err := writeSyncedTempFile(finalPath, content)
	if err != nil {
		return err
	}
	if err := publishNewFile(tmp, finalPath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := syncDir(dir); err != nil {
		return err
	}
	_ = removeIfExists(tmp) // a redundant temp removal failure is harmless
	return nil
}

func writeSyncedTempFile(finalPath string, content []byte) (string, error) {
	tmp := finalPath + "." + randomToken(6) + ".tmp"
	file, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	_, err = file.Write(content)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return tmp, nil
}

// EncodeMaterialization renders the first write of a session: the header
// line (one frame) plus the initial batch (one frame).
func (p *JsonlSessionPersistence) encodeMaterialization(meta session.SessionHeader, inherited session.SessionLogOffset, events []session.SessionEvent) ([]byte, error) {
	var cut *session.SessionLogOffset
	if meta.IsSeeded {
		cut = &inherited
	}
	line, err := ToHeaderLine(meta, cut)
	if err != nil {
		return nil, err
	}
	headerJSON, err := sf.MarshalJS(line)
	if err != nil {
		return nil, err
	}
	header := append(headerJSON, '\n')
	if len(events) == 0 {
		if p.compression == CompressionNone {
			return header, nil
		}
		return CompressZstdFrame(header), nil
	}
	body, err := EventLines(events)
	if err != nil {
		return nil, err
	}
	body = append(body, '\n')
	if p.compression == CompressionNone {
		return append(header, body...), nil
	}
	return append(CompressZstdFrame(header), CompressZstdFrame(body)...), nil
}

func (p *JsonlSessionPersistence) encodeEventBatch(events []session.SessionEvent) ([]byte, error) {
	body, err := EventLines(events)
	if err != nil {
		return nil, err
	}
	body = append(body, '\n')
	if p.compression == CompressionZstd {
		return CompressZstdFrame(body), nil
	}
	return body, nil
}

func (p *JsonlSessionPersistence) appendLines(meta session.SessionHeader, events []session.SessionEvent) error {
	content, err := p.encodeEventBatch(events)
	if err != nil {
		return err
	}
	path, err := LogPath(p.root, meta.Cwd, meta.ID, p.compression)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o666)
	if err != nil {
		return err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return err
	}
	before := info.Size()
	_, err = file.Write(content)
	if err == nil {
		err = file.Sync()
	}
	if err != nil {
		_ = file.Close()
		if rollbackErr := rollbackAppend(path, before); rollbackErr != nil {
			return &aggregateError{msg: fmt.Sprintf(`failed to roll back append to "%s"`, path), errs: []error{err, rollbackErr}}
		}
		return err
	}
	return file.Close()
}

func rollbackAppend(path string, size int64) error {
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer file.Close()
	if err := file.Truncate(size); err != nil {
		return err
	}
	return file.Sync()
}

func readFirstLine(path string) ([]byte, bool, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer file.Close()
	var out []byte
	buf := make([]byte, 8192)
	for {
		n, err := file.Read(buf)
		if n > 0 {
			if nl := bytes.IndexByte(buf[:n], '\n'); nl != -1 {
				return append(out, buf[:nl]...), true, nil
			}
			out = append(out, buf[:n]...)
		}
		if err == io.EOF {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, err
		}
	}
}

func readFirstZstdLine(path string) ([]byte, bool, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer file.Close()
	var content []byte
	buf := make([]byte, 8192)
	for {
		n, err := file.Read(buf)
		if n == 0 && err == io.EOF {
			return nil, false, nil
		}
		if err != nil && err != io.EOF {
			return nil, false, err
		}
		content = append(content, buf[:n]...)
		line, ok, decodeErr := func() ([]byte, bool, error) {
			scan, err := ScanZstdFrames(content, 1)
			if err != nil {
				return nil, false, err
			}
			if len(scan.Frames) == 0 {
				return nil, false, nil
			}
			plaintext, err := DecompressZstdFrame(content[scan.Frames[0].Start:scan.Frames[0].End])
			if err != nil {
				return nil, false, err
			}
			if err := assertIndependentHeaderFrame(plaintext); err != nil {
				return nil, false, err
			}
			return plaintext[:len(plaintext)-1], true, nil
		}()
		if decodeErr != nil {
			return nil, false, &sessionpersistence.SessionPersistenceCorruptionError{
				Message: fmt.Sprintf("corrupt Zstandard session log: header frame failed validation: %s (raw log: %s)", jsErrorString(decodeErr), path),
				Cause:   decodeErr,
			}
		}
		if ok {
			return line, true, nil
		}
	}
}

func (p *JsonlSessionPersistence) resolveGenerationInDirectory(dir string) (*resolvedGeneration, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if isNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	latestVersion := -1
	latestPath := ""
	for _, entry := range entries {
		if version, ok := ParseGenerationLogFilename(entry.Name(), p.compression); ok {
			if version > latestVersion {
				latestVersion, latestPath = version, filepath.Join(dir, entry.Name())
			}
			continue
		}
		if _, ok := ParseGenerationLogFilename(entry.Name(), p.oppositeCompression()); ok {
			return nil, p.encodingMismatch(filepath.Join(dir, entry.Name()))
		}
	}
	if latestVersion < 0 {
		return nil, nil
	}
	return &resolvedGeneration{
		sourcePath:    latestPath,
		sourceVersion: latestVersion,
		currentPath:   filepath.Join(dir, GenerationLogFilename(catalog.SessionFormatCatalog.CurrentVersion(), p.compression)),
	}, nil
}

func (p *JsonlSessionPersistence) findLog(ctx context.Context, id session.SessionID) (*resolvedGeneration, error) {
	projects, err := p.listProjectDirs()
	if err != nil {
		return nil, err
	}
	encoded, err := EncodeSegment(string(id))
	if err != nil {
		return nil, err
	}
	var matches []resolvedGeneration
	for _, project := range projects {
		if err := ctxErr(ctx); err != nil {
			return nil, err
		}
		if err := p.rejectLegacyFlatArtifact(project, encoded); err != nil {
			return nil, err
		}
		selected, err := p.resolveGenerationInDirectory(filepath.Join(project, encoded))
		if err != nil {
			return nil, err
		}
		if selected != nil {
			matches = append(matches, *selected)
		}
	}
	if len(matches) > 1 {
		return nil, fmt.Errorf(duplicateIDMessage, string(id))
	}
	if len(matches) == 0 {
		return nil, ctxErr(ctx)
	}
	return &matches[0], ctxErr(ctx)
}

func (p *JsonlSessionPersistence) assertStoredIdentity(path string, version int, meta session.SessionHeader, expectedID session.SessionID) error {
	if expectedID != "" && meta.ID != expectedID {
		return fmt.Errorf(`corrupt session log "%s": requested id "%s" does not match header id "%s"`, path, string(expectedID), string(meta.ID))
	}
	expectedPath, err := GenerationLogPath(p.root, meta.Cwd, meta.ID, version, p.compression)
	if err != nil {
		return &wrappedError{msg: fmt.Sprintf(`corrupt session log "%s": header id cannot name a storage path`, path), cause: err}
	}
	if path != expectedPath && !sameFile(path, expectedPath) {
		return fmt.Errorf(`corrupt session log "%s": header id "%s" and cwd identify "%s"`, path, string(meta.ID), expectedPath)
	}
	return nil
}

func (p *JsonlSessionPersistence) validateSourceIdentity(selected resolvedGeneration, header *sf.Object, expectedID session.SessionID) error {
	result := catalog.SessionFormatCatalog.ReadHeader(header)
	if result.Status != sf.HeaderCurrent && result.Status != sf.HeaderMigrationRequired {
		return nil
	}
	current, err := HeaderFromLogical(result.Header)
	if err != nil {
		return err
	}
	return p.assertStoredIdentity(selected.sourcePath, selected.sourceVersion, current, expectedID)
}

func sameFile(path, expectedPath string) bool {
	actual, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	expected, err := filepath.EvalSymlinks(expectedPath)
	if err != nil {
		return false
	}
	return actual == expected
}

func (p *JsonlSessionPersistence) listProjectDirs() ([]string, error) {
	entries, err := os.ReadDir(p.root)
	if err != nil {
		if isNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []string
	for _, entry := range entries {
		if entry.IsDir() {
			out = append(out, filepath.Join(p.root, entry.Name()))
		}
	}
	return out, nil
}

func (p *JsonlSessionPersistence) listSessionDirs(project string) ([]string, error) {
	entries, err := os.ReadDir(project)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, entry := range entries {
		if entry.Type().IsRegular() && (strings.HasSuffix(entry.Name(), ".jsonl") || strings.HasSuffix(entry.Name(), ".jsonl.zstd")) {
			return nil, legacyLayout(filepath.Join(project, entry.Name()))
		}
	}
	for _, entry := range entries {
		if entry.IsDir() {
			out = append(out, filepath.Join(project, entry.Name()))
		}
	}
	return out, nil
}

func (p *JsonlSessionPersistence) ensureRootEncoding() error {
	p.rootOnce.Do(func() {
		dirs, err := p.sessionDirectories(context.Background())
		if err != nil {
			p.rootErr = err
			return
		}
		_, errs := limited(p, dirs, func(dir string) (struct{}, error) {
			incompatible, err := p.findOppositeGenerationInDirectory(dir)
			if err != nil {
				return struct{}{}, err
			}
			if incompatible != "" {
				return struct{}{}, p.encodingMismatch(incompatible)
			}
			return struct{}{}, nil
		})
		p.rootErr = firstError(errs)
	})
	return p.rootErr
}

func (p *JsonlSessionPersistence) rejectLegacyFlatArtifact(project, encoded string) error {
	for _, compression := range []JsonlCompression{CompressionZstd, CompressionNone} {
		path := filepath.Join(project, encoded+LogSuffix(compression))
		file, err := os.Open(path)
		if err == nil {
			_ = file.Close()
			return legacyLayout(path)
		}
		if !isNotExist(err) {
			return err
		}
	}
	return nil
}

func (p *JsonlSessionPersistence) rejectOppositeArtifact(cwd string, id session.SessionID) error {
	dir, err := SessionDir(p.root, cwd, id)
	if err != nil {
		return err
	}
	path, err := p.findOppositeGenerationInDirectory(dir)
	if err != nil {
		return err
	}
	if path != "" {
		return p.encodingMismatch(path)
	}
	return nil
}

func (p *JsonlSessionPersistence) findOppositeGenerationInDirectory(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if isNotExist(err) {
			return "", nil
		}
		return "", err
	}
	latestVersion, latest := -1, ""
	for _, entry := range entries {
		if version, ok := ParseGenerationLogFilename(entry.Name(), p.oppositeCompression()); ok && version > latestVersion {
			latestVersion, latest = version, entry.Name()
		}
	}
	if latest == "" {
		return "", nil
	}
	return filepath.Join(dir, latest), nil
}

func (p *JsonlSessionPersistence) oppositeCompression() JsonlCompression {
	if p.compression == CompressionZstd {
		return CompressionNone
	}
	return CompressionZstd
}

func jsQuote(s string) string { return sf.Stringify(s) }

func (p *JsonlSessionPersistence) encodingMismatch(path string) error {
	return fmt.Errorf("session artifact %s uses %s, but this backend is configured for compression %s; use a separate root or select the matching compression mode",
		jsQuote(path), LogSuffix(p.oppositeCompression()), jsQuote(string(p.compression)))
}

func legacyLayout(path string) error {
	return fmt.Errorf("session artifact %s uses the unsupported flat-file layout; use a separate root or move it into a project/session directory before loading", jsQuote(path))
}
