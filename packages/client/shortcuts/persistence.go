// Port of DSH packages/client/shortcuts/src/persistence.ts.
//
// Serialized preference transactions; storage owners publish only accepted
// writes or read diagnostics.

package shortcuts

import (
	"encoding/json"
	"log"
	"sync"
	"sync/atomic"

	"github.com/zeokeel/zeokeel/packages/util/crypto"
)

// ShortcutRevision is the opaque accepted-state identity, invalidated by
// configuration and catalog changes.
type ShortcutRevision string

// SnapshotStatus is the read state of a snapshot.
type SnapshotStatus string

// Snapshot statuses.
const (
	StatusLoading    SnapshotStatus = "loading"
	StatusReady      SnapshotStatus = "ready"
	StatusUnreadable SnapshotStatus = "unreadable"
)

// SnapshotError is a read diagnostic: "read", "invalid", "future", or "" (null).
type SnapshotError string

// SnapshotErrorRead is a storage read failure.
const SnapshotErrorRead SnapshotError = "read"

// MarshalJSON writes the empty error as null.
func (e SnapshotError) MarshalJSON() ([]byte, error) {
	if e == "" {
		return []byte("null"), nil
	}
	return json.Marshal(string(e))
}

// ShortcutConfigSnapshot is the read state; failures retain the last accepted
// document, and loading does not enable commands.
type ShortcutConfigSnapshot struct {
	Revision ShortcutRevision `json:"revision"`
	// Sequence is monotonic within one storage-owner lifetime; clients discard out-of-order IPC replies.
	Sequence      int              `json:"sequence"`
	Document      ShortcutDocument `json:"document"`
	Status        SnapshotStatus   `json:"status"`
	Error         SnapshotError    `json:"error"`
	UsingDefaults bool             `json:"usingDefaults"`
}

// SaveStatus classifies an edit outcome.
type SaveStatus string

// Save statuses.
const (
	SaveSaved       SaveStatus = "saved"
	SaveStale       SaveStatus = "stale"
	SaveUnreadable  SaveStatus = "unreadable"
	SaveWriteFailed SaveStatus = "write-failed"
	SaveNotReady    SaveStatus = "not-ready"
	SaveConflict    SaveStatus = "conflict"
)

// ShortcutSaveResult is an edit outcome; failures never replace effective preferences.
type ShortcutSaveResult struct {
	Status    SaveStatus             `json:"status"`
	Snapshot  ShortcutConfigSnapshot `json:"snapshot"`
	Issue     BindingIssue           `json:"issue,omitempty"`
	Conflicts []ShortcutCommandID    `json:"conflicts,omitempty"`
}

// ShortcutStorage owns path/origin isolation and complete replacement on
// successful writes. Read returns nil for a missing document.
type ShortcutStorage interface {
	Read() (*string, error)
	Write(raw string) error
}

// DesktopShortcutsAPI is the restricted Desktop preload API; file paths and
// accelerators never cross from the Renderer.
type DesktopShortcutsAPI interface {
	Get(definitions []ShortcutDefinition) (ShortcutConfigSnapshot, error)
	Edit(edit ShortcutEdit, revision ShortcutRevision) (ShortcutSaveResult, error)
	Subscribe(listener func(ShortcutConfigSnapshot)) (unsubscribe func())
	Recording(active bool) error
}

func newRevision() ShortcutRevision { return ShortcutRevision(crypto.RandomUUID()) }

// InitialShortcutConfig creates a disabled initial snapshot for asynchronous
// adapter startup.
func InitialShortcutConfig() ShortcutConfigSnapshot {
	return ShortcutConfigSnapshot{
		Revision: newRevision(), Document: ShortcutDocument{SchemaVersion: 1, Profiles: ShortcutProfiles{}},
		Status: StatusLoading, UsingDefaults: true,
	}
}

// ShortcutPersistence is the single-writer coordinator shared by
// localStorage and the Desktop atomic file adapter.
//
// Go: DSH chains operations on a promise queue; here queue serializes
// ReadCurrent/Edit, and mu guards the state SetDefinitions also touches.
// publish runs under mu and must not call back into the coordinator.
type ShortcutPersistence struct {
	storage           ShortcutStorage
	runtime           ShortcutRuntime
	platform          ShortcutPlatform
	rereadBeforeWrite bool
	publish           func(ShortcutConfigSnapshot)

	queue  sync.Mutex
	mu     sync.Mutex
	active atomic.Bool

	snapshot ShortcutConfigSnapshot
	// raw is the last read document; rawKnown is false before the first read (DSH undefined).
	raw         *string
	rawKnown    bool
	definitions []ShortcutDefinition
	hasCatalog  bool
}

// NewShortcutPersistence creates the coordinator.
func NewShortcutPersistence(storage ShortcutStorage, runtime ShortcutRuntime, platform ShortcutPlatform,
	rereadBeforeWrite bool, publish func(ShortcutConfigSnapshot)) *ShortcutPersistence {
	p := &ShortcutPersistence{storage: storage, runtime: runtime, platform: platform,
		rereadBeforeWrite: rereadBeforeWrite, publish: publish, snapshot: InitialShortcutConfig()}
	p.active.Store(true)
	return p
}

// SetDefinitions installs or revokes (nil) a product catalog and invalidates
// drafts from its previous lifetime.
func (p *ShortcutPersistence) SetDefinitions(definitions []ShortcutDefinition) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.definitions, p.hasCatalog = definitions, definitions != nil
	p.accept(p.snapshot)
}

// Dispose stops accepting edits or publishing late completions.
func (p *ShortcutPersistence) Dispose() { p.active.Store(false) }

// Snapshot returns the currently accepted snapshot.
func (p *ShortcutPersistence) Snapshot() ShortcutConfigSnapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.snapshot
}

// ReadCurrent reads the current file; failures retain the last accepted
// document and disable ordinary writes.
func (p *ShortcutPersistence) ReadCurrent() ShortcutConfigSnapshot {
	p.queue.Lock()
	defer p.queue.Unlock()
	return p.read()
}

// Edit compares the draft revision, validates the complete candidate, then
// persists before publishing. An unsupported binding code is an error (DSH rejects).
func (p *ShortcutPersistence) Edit(edit ShortcutEdit, revision ShortcutRevision) (ShortcutSaveResult, error) {
	p.queue.Lock()
	defer p.queue.Unlock()
	if p.rereadBeforeWrite {
		p.read()
	}
	p.mu.Lock()
	result := func(status SaveStatus) ShortcutSaveResult {
		return ShortcutSaveResult{Status: status, Snapshot: p.snapshot}
	}
	if !p.active.Load() || !p.hasCatalog || p.snapshot.Status == StatusLoading {
		defer p.mu.Unlock()
		return result(SaveNotReady), nil
	}
	if revision != p.snapshot.Revision {
		defer p.mu.Unlock()
		return result(SaveStale), nil
	}
	if p.snapshot.Status == StatusUnreadable {
		defer p.mu.Unlock()
		return result(SaveUnreadable), nil
	}
	if edit.Type == EditSet || edit.Type == EditReset {
		known := false
		for _, row := range p.definitions {
			if row.ID == edit.ID && row.Fixed == nil {
				known = true
			}
		}
		if !known {
			defer p.mu.Unlock()
			return result(SaveNotReady), nil
		}
	}
	document := EditShortcutDocument(p.snapshot.Document, edit, p.runtime, p.platform)
	rows, err := EffectiveShortcuts(p.definitions, document, p.runtime, p.platform)
	if err != nil {
		p.mu.Unlock()
		return ShortcutSaveResult{}, err
	}
	var invalid, displaced *EffectiveShortcut
	for i := range rows {
		row := &rows[i]
		if invalid == nil && (edit.Type == EditResetAll || row.ID == edit.ID) && (row.Issue != "" || len(row.Conflicts) > 0) {
			invalid = row
		}
		if displaced == nil && edit.Type == EditSet {
			// An explicit edit must not silently disable another command's default binding.
			for _, id := range row.Conflicts {
				if id == edit.ID {
					displaced = row
					break
				}
			}
		}
	}
	if invalid != nil || displaced != nil {
		defer p.mu.Unlock()
		out := result(SaveConflict)
		if invalid != nil && invalid.Issue != "" {
			out.Issue = invalid.Issue
		}
		switch {
		case invalid != nil && len(invalid.Conflicts) > 0:
			out.Conflicts = invalid.Conflicts
		case displaced == nil:
			out.Conflicts = []ShortcutCommandID{}
		default:
			out.Conflicts = []ShortcutCommandID{displaced.ID}
		}
		return out, nil
	}
	p.mu.Unlock()
	encoded, err := stringifyIndented(document)
	if err != nil {
		return ShortcutSaveResult{}, err
	}
	raw := encoded + "\n"
	writeErr := p.storage.Write(raw)
	p.mu.Lock()
	defer p.mu.Unlock()
	if writeErr != nil {
		// The adapter retains the previous complete document when a write fails.
		return result(SaveWriteFailed), nil
	}
	p.raw, p.rawKnown = &raw, true
	next := p.snapshot
	next.Document, next.Status, next.Error, next.UsingDefaults = document, StatusReady, "", false
	p.accept(next)
	return result(SaveSaved), nil
}

// accept installs snapshot with the next sequence and a fresh revision and
// publishes it while active. Caller holds mu.
func (p *ShortcutPersistence) accept(snapshot ShortcutConfigSnapshot) {
	snapshot.Sequence = p.snapshot.Sequence + 1
	snapshot.Revision = newRevision()
	p.snapshot = snapshot
	if !p.active.Load() {
		return
	}
	func() {
		defer func() {
			if r := recover(); r != nil {
				log.Println("Shortcut configuration subscriber failed:", r)
			}
		}()
		p.publish(p.snapshot)
	}()
}

func sameRaw(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// read runs under queue.
func (p *ShortcutPersistence) read() ShortcutConfigSnapshot {
	raw, err := p.storage.Read()
	p.mu.Lock()
	defer p.mu.Unlock()
	if err != nil {
		if p.snapshot.Error != SnapshotErrorRead {
			next := p.snapshot
			next.Status, next.Error = StatusUnreadable, SnapshotErrorRead
			p.accept(next)
		}
		return p.snapshot
	}
	if p.rawKnown && sameRaw(raw, p.raw) && p.snapshot.Error != SnapshotErrorRead {
		return p.snapshot
	}
	p.raw, p.rawKnown = raw, true
	document, failure := ParseShortcutDocument(raw)
	next := p.snapshot
	if failure != "" {
		next.Status, next.Error = StatusUnreadable, SnapshotError(failure)
	} else {
		next.Document, next.Status, next.Error, next.UsingDefaults = document, StatusReady, "", raw == nil
	}
	p.accept(next)
	return p.snapshot
}
