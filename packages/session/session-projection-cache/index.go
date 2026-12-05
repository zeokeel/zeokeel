// Port of DSH packages/session/session-projection-cache/src/index.ts.
//
// Persisted projection cache (`ctx.sessionProjectionCache`): durable
// checkpoints of every projection unit's state, one record per session. The
// cache is a fold shortcut, never an authority: a row is possibly stale but
// never wrong, every write path is fail-soft, and a `ver` mismatch discards
// the row instead of migrating it.

package sessionprojectioncache

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	storagedomain "github.com/zeokeel/zeokeel/packages/storage/storage-domain"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the Cordis service name (`ctx.sessionProjectionCache`).
const ServiceName = "sessionProjectionCache"

// Key is the `sessionProjectionCache` service.
var Key = cordis.NewServiceKey[*SessionProjectionCache](ServiceName)

const predecessorTitleKey = "title"

// Config is the plugin config: the two throttle triggers.
type Config struct {
	// WriteEveryEvents is committed events per session that force a durable write.
	WriteEveryEvents int `json:"writeEveryEvents"`
	// WriteIntervalMs is the longest time a dirty checkpoint may stay unwritten.
	WriteIntervalMs int `json:"writeIntervalMs"`
}

// ConfigSchema is the DSH `Config` schema.
var ConfigSchema = schemastery.Object(
	schemastery.Field("writeEveryEvents", schemastery.Natural().Min(1).Required()),
	schemastery.Field("writeIntervalMs", schemastery.Natural().Min(1).Required()),
)

// dirtyState is per-session write-behind bookkeeping.
type dirtyState struct {
	pending int
	timer   *time.Timer
}

// SessionProjectionCache is the persisted projection cache service.
type SessionProjectionCache struct {
	ctx         cordis.Context
	config      Config
	projections *sp.SessionProjectionRegistry
	sessions    *session.SessionStore
	table       *storagedomain.KvTable

	mu     sync.Mutex
	dirty  map[*session.Session]*dirtyState
	closed bool
	jobs   chan func()
	done   chan struct{}
}

// lifecycleIdentity is what a Session header alone witnesses.
type lifecycleIdentity struct {
	formatVersion int
	createdAt     int64
	cwd           *string
	isSeeded      bool
}

func lifecycleIdentityOf(header session.SessionHeader) lifecycleIdentity {
	identity := lifecycleIdentity{formatVersion: header.Version, createdAt: header.CreatedAt, isSeeded: header.IsSeeded}
	if header.Cwd != "" {
		cwd := header.Cwd
		identity.cwd = &cwd
	}
	return identity
}

func identityOf(header session.SessionHeader, inherited session.SessionLogOffset) (CheckpointIdentity, error) {
	if !header.IsSeeded && inherited != 0 {
		return CheckpointIdentity{}, errors.New("unseeded projection-cache identity inherited event count must be 0")
	}
	lifecycle := lifecycleIdentityOf(header)
	version, seeded, cut := lifecycle.formatVersion, lifecycle.isSeeded, int(inherited)
	return CheckpointIdentity{FormatVersion: &version, CreatedAt: lifecycle.createdAt, Cwd: lifecycle.cwd, IsSeeded: &seeded, InheritedEventCount: &cut}, nil
}

func identityMatches(stored, expected CheckpointIdentity) bool {
	inherited := 0
	if stored.InheritedEventCount != nil {
		inherited = *stored.InheritedEventCount
	}
	return currentLifecycleMatches(stored, lifecycleIdentity{
		formatVersion: *expected.FormatVersion, createdAt: expected.CreatedAt, cwd: expected.Cwd, isSeeded: *expected.IsSeeded,
	}) && inherited == *expected.InheritedEventCount
}

func currentLifecycleMatches(stored CheckpointIdentity, expected lifecycleIdentity) bool {
	return stored.FormatVersion != nil && *stored.FormatVersion == expected.formatVersion && lifecycleIdentityMatches(stored, expected)
}

func predecessorIdentityMatches(stored CheckpointIdentity, expected lifecycleIdentity) bool {
	predecessor := stored.FormatVersion == nil || *stored.FormatVersion < expected.formatVersion
	return predecessor && lifecycleIdentityMatches(stored, expected)
}

func lifecycleIdentityMatches(stored CheckpointIdentity, expected lifecycleIdentity) bool {
	sameCwd := (stored.Cwd == nil && expected.cwd == nil) || (stored.Cwd != nil && expected.cwd != nil && *stored.Cwd == *expected.cwd)
	seeded := stored.IsSeeded != nil && *stored.IsSeeded
	return stored.CreatedAt == expected.createdAt && sameCwd && seeded == expected.isSeeded
}

func (c *SessionProjectionCache) record(id session.SessionID) (CheckpointRecord, bool) {
	value, ok, err := c.table.Get(string(id))
	if err != nil || !ok {
		return CheckpointRecord{}, false
	}
	record, ok := value.(CheckpointRecord)
	return record, ok
}

func (c *SessionProjectionCache) recordFor(id session.SessionID, expected CheckpointIdentity) (CheckpointRecord, bool) {
	record, ok := c.record(id)
	if !ok || !identityMatches(record.Identity, expected) {
		return CheckpointRecord{}, false
	}
	return record, true
}

// CachedSnapshot is the zero-I/O listing read: whole values viewed straight
// from the stored rows of the record bound to the caller's lifecycle
// (format generation, createdAt, cwd, isSeeded). ok=false when no usable row
// exists.
func (c *SessionProjectionCache) CachedSnapshot(meta session.SessionHeader, keys sp.ProjectionKeySelection) (sp.ProjectionSnapshot, bool, error) {
	record, ok := c.record(meta.ID)
	if !ok || !currentLifecycleMatches(record.Identity, lifecycleIdentityOf(meta)) {
		return sp.ProjectionSnapshot{}, false, nil
	}
	return c.viewRecord(record, keys)
}

// CachedPredecessorTitle reads only a predecessor checkpoint's title as a
// zero-I/O listing hint.
func (c *SessionProjectionCache) CachedPredecessorTitle(meta session.SessionHeader) (sp.ProjectionSnapshot, bool, error) {
	record, ok := c.record(meta.ID)
	if !ok || !predecessorIdentityMatches(record.Identity, lifecycleIdentityOf(meta)) {
		return sp.ProjectionSnapshot{}, false, nil
	}
	return c.viewRecord(record, sp.KeySelection(predecessorTitleKey))
}

// viewRecord views selected wire rows as one block bound to the lowest
// served watermark.
func (c *SessionProjectionCache) viewRecord(record CheckpointRecord, keys sp.ProjectionKeySelection) (sp.ProjectionSnapshot, bool, error) {
	values, err := c.projections.ViewCheckpoint(record.Rows, keys)
	if err != nil {
		return sp.ProjectionSnapshot{}, false, err
	}
	asOfSeq, found := 0, false
	for key, row := range record.Rows {
		if _, ok := values[key]; !ok {
			continue
		}
		if !found || row.Seq < asOfSeq {
			asOfSeq, found = row.Seq, true
		}
	}
	if !found {
		return sp.ProjectionSnapshot{}, false, nil
	}
	return sp.ProjectionSnapshot{AsOfSeq: asOfSeq, Values: values}, true, nil
}

// HydratePrepared hydrates projection cells for an already-prepared Session
// without another persistence read. No checkpoint is written.
func (c *SessionProjectionCache) HydratePrepared(s *session.Session, events []session.SessionEvent) (sp.ProjectionSnapshot, error) {
	identity, err := identityOf(s.Header(), s.InheritedEventCount())
	if err != nil {
		return sp.ProjectionSnapshot{}, err
	}
	record, ok := c.recordFor(s.ID(), identity)
	if !ok {
		return c.projections.Hydrate(s, sp.ProjectionCheckpoint{}, events, 0)
	}
	snapshot, err := c.projections.Hydrate(s, record.Rows, events, 0)
	if err != nil {
		// Cached rows are disposable derived data. Retry from the exact log.
		return c.projections.Hydrate(s, sp.ProjectionCheckpoint{}, events, 0)
	}
	return snapshot, nil
}

// Write durably checkpoints one live session now. The registry cut is
// snapshotted at this boundary, the session is flushed when it is still in
// the store (the cache never leads the log), then its record is replaced.
// Not fail-soft.
func (c *SessionProjectionCache) Write(ctx context.Context, s *session.Session) error {
	rows, err := c.projections.Checkpoint(s)
	c.markClean(s)
	if err != nil {
		return err
	}
	return c.persist(ctx, s, rows)
}

func (c *SessionProjectionCache) persist(ctx context.Context, s *session.Session, rows sp.ProjectionCheckpoint) error {
	if current, ok := c.sessions.Get(s.ID()); ok && current == s {
		if _, err := c.sessions.Flush(ctx, s); err != nil {
			return err
		}
	}
	identity, err := identityOf(s.Header(), s.InheritedEventCount())
	if err != nil {
		return err
	}
	return c.put(s.ID(), identity, rows)
}

// ColdSnapshot cold-reads one session's projections from its complete log,
// seeding each unit from identity-checked cached rows, and writes the
// refreshed checkpoint back (fail-soft, in the background).
func (c *SessionProjectionCache) ColdSnapshot(meta session.SessionHeader, inherited session.SessionLogOffset, events []session.SessionEvent) (sp.ProjectionSnapshot, error) {
	identity, err := identityOf(meta, inherited)
	if err != nil {
		return sp.ProjectionSnapshot{}, err
	}
	rows := sp.ProjectionCheckpoint{}
	if record, ok := c.recordFor(meta.ID, identity); ok {
		rows = record.Rows
	}
	restored, err := c.projections.Restore(rows, events, 0, meta, inherited)
	if err != nil {
		return sp.ProjectionSnapshot{}, err
	}
	c.enqueue(func() {
		if err := c.put(meta.ID, identity, restored.Checkpoint); err != nil {
			c.ctx.Logger().Warn(fmt.Sprintf("session projection cache: cold-read write-back for %q failed (cache stays stale): %v", meta.ID, err), nil)
		}
	})
	return restored.Snapshot, nil
}

// --- write-behind (throttle + mandatory points) ---

func (c *SessionProjectionCache) installWritePath() error {
	if _, err := session.OnEvent(c.ctx, func(s *session.Session, event session.SessionEvent) {
		if event.Type == session.EventTurnEnd {
			c.flushSoft(s, "turn/end")
			return
		}
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			return
		}
		state := c.dirty[s]
		if state == nil {
			state = &dirtyState{}
			c.dirty[s] = state
		}
		state.pending++
		if state.pending >= c.config.WriteEveryEvents {
			c.mu.Unlock()
			c.flushSoft(s, "count threshold")
			return
		}
		if state.timer == nil {
			state.timer = time.AfterFunc(time.Duration(c.config.WriteIntervalMs)*time.Millisecond, func() {
				c.flushSoft(s, "interval")
			})
		}
		c.mu.Unlock()
	}); err != nil {
		return err
	}
	// Creation is the first mandatory point: the seed-derived cut.
	if _, err := session.OnCreated(c.ctx, func(s *session.Session) error {
		c.flushSoft(s, "create")
		return nil
	}); err != nil {
		return err
	}
	// Detach (the live-to-cold moment): the final mandatory point.
	_, err := session.OnDisposed(c.ctx, func(s *session.Session) {
		c.flushSoft(s, "detach")
		c.markClean(s)
		c.mu.Lock()
		delete(c.dirty, s)
		c.mu.Unlock()
	})
	return err
}

// flushSoft is one fail-soft durable checkpoint: the cut is taken now and
// the durable part runs on the cache's serial write worker.
func (c *SessionProjectionCache) flushSoft(s *session.Session, trigger string) {
	warn := func(err error) {
		c.ctx.Logger().Warn(fmt.Sprintf("session projection cache: %s write for %q failed (cache stays stale): %v", trigger, s.ID(), err), nil)
	}
	rows, err := c.projections.Checkpoint(s)
	c.markClean(s)
	if err != nil {
		warn(err)
		return
	}
	c.enqueue(func() {
		if err := c.persist(context.Background(), s, rows); err != nil {
			warn(err)
		}
	})
}

func (c *SessionProjectionCache) enqueue(job func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	c.jobs <- job
}

func (c *SessionProjectionCache) markClean(s *session.Session) {
	c.mu.Lock()
	defer c.mu.Unlock()
	state := c.dirty[s]
	if state == nil {
		return
	}
	state.pending = 0
	if state.timer != nil {
		state.timer.Stop()
		state.timer = nil
	}
}

func (c *SessionProjectionCache) put(id session.SessionID, identity CheckpointIdentity, rows sp.ProjectionCheckpoint) error {
	return c.table.Put(string(id), CheckpointRecord{Identity: identity, Rows: rows, rowOrder: c.projections.Keys()})
}

// Plugin mounts SessionProjectionCache (inject storageDomain,
// sessionProjections, sessions).
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return ServiceName }

// Inject implements the DSH `static inject`.
func (*Plugin) Inject() []string {
	return []string{storagedomain.ServiceName, sp.ServiceName, session.ServiceName}
}

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin: open the domain and install the
// write-behind listeners (DSH `Service.init`).
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	facility, _ := ctx.Get(storagedomain.Key)
	projections, _ := ctx.Get(sp.Key)
	sessions, _ := ctx.Get(session.Key)
	if facility == nil || projections == nil || sessions == nil {
		return errors.New("session projection cache: missing injected service")
	}
	domain, err := facility.Open(ProjectionCacheDomainSpec)
	if err != nil {
		return err
	}
	if _, err := ctx.EffectLabeled("sessionProjectionCache.domainClose", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() { _ = domain.Close() })}
	}); err != nil {
		_ = domain.Close()
		return err
	}
	table, err := domain.Table("sessions")
	if err != nil {
		return err
	}
	cache := &SessionProjectionCache{
		ctx: ctx, config: config, projections: projections, sessions: sessions, table: table,
		dirty: map[*session.Session]*dirtyState{}, jobs: make(chan func(), 1024), done: make(chan struct{}),
	}
	go func() {
		defer close(cache.done)
		for job := range cache.jobs {
			job()
		}
	}()
	// With the plugin: clear pending timers, stop accepting work, and drain
	// queued writes before the domain-close effect (registered earlier) runs.
	if _, err := ctx.EffectLabeled("sessionProjectionCache.timers", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() {
			cache.mu.Lock()
			for _, state := range cache.dirty {
				if state.timer != nil {
					state.timer.Stop()
				}
			}
			clear(cache.dirty)
			cache.closed = true
			close(cache.jobs)
			cache.mu.Unlock()
			<-cache.done
		})}
	}); err != nil {
		return err
	}
	if err := cache.installWritePath(); err != nil {
		return err
	}
	_, err = ctx.Provide(Key, cache)
	return err
}
