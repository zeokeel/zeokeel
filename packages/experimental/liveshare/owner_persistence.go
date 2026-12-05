// Port of DSH packages/experimental/liveshare/src/host/owner-persistence.ts.
//
// Owner state file: the Relay override, the shares this host restores, and the
// Relay rows it owes. One JSON document holds everything this host must survive
// a restart with, and every write is serialized per file so the newest content
// is the one that lands last.
//
// The file is a disk format shared with DSH: the document's members follow the
// object literal's order and the indent is two spaces, exactly as
// `JSON.stringify(document, null, 2)` writes it.

package liveshare

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"

	atomicwrite "github.com/zeokeel/zeokeel/packages/util/atomic-write"
)

// PersistedOwnerShare is one share as the owner state file stores it.
type PersistedOwnerShare struct {
	ShareID string `json:"shareId"`
	// SessionIDs is every source Session this share serves, primary first.
	// Absent on records written before a share could carry more than one
	// source; such a record reads its legacy SessionID instead.
	SessionIDs []string `json:"sessionIds,omitempty"`
	// SessionID is the legacy single source; read only, never written.
	SessionID          string               `json:"sessionId,omitempty"`
	SessionTitle       string               `json:"sessionTitle"`
	AccessMode         string               `json:"accessMode"`
	Relay              string               `json:"relay"`
	GatewayToken       string               `json:"gatewayToken"`
	AllowedSubjectIDs  []string             `json:"allowedSubjectIds"`
	Access             *ShareAccessSummary  `json:"access,omitempty"`
	CreatedAt          string               `json:"createdAt"`
	ExpiresAt          *string              `json:"expiresAt,omitempty"`
	AllowsFork         *bool                `json:"allowsFork,omitempty"`
	SessionMode        string               `json:"sessionMode"`
	ViewerPlugins      []ViewerPluginPolicy `json:"viewerPlugins,omitempty"`
	ViewerPluginAccess *string              `json:"viewerPluginAccess,omitempty"`
}

// PendingRelayRemoval is one Relay row this host stopped but has not deleted
// there yet.
type PendingRelayRemoval struct {
	Relay        string `json:"relay"`
	ShareID      string `json:"shareId"`
	GatewayToken string `json:"gatewayToken"`
}

// LoadedOwnerState is owner state read from disk.
type LoadedOwnerState struct {
	RelayURL        *string
	InstanceID      string
	Shares          *OrderedMap[OwnerShare]
	PendingRemovals *OrderedMap[PendingRelayRemoval]
}

// persistedDocument is the whole state file, in the object literal's order.
type persistedDocument struct {
	InstanceID      string                `json:"instanceId"`
	RelayURL        *string               `json:"relayUrl,omitempty"`
	Shares          []PersistedOwnerShare `json:"shares"`
	PendingRemovals []PendingRelayRemoval `json:"pendingRemovals,omitempty"`
}

// LoadOwnerState reads this host's owner state file, creating an empty state
// when it does not exist.
//
// Every stored share names the Relay it was published to, and a record without
// one is invalid: this build has no configured address to read such a share
// against, and LiveShare has never shipped a state file that omits the field.
func LoadOwnerState(file string) (*LoadedOwnerState, error) {
	content, err := os.ReadFile(file)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &LoadedOwnerState{InstanceID: newInstanceID(), Shares: NewOrderedMap[OwnerShare](),
				PendingRemovals: NewOrderedMap[PendingRelayRemoval]()}, nil
		}
		return nil, invalidStateFile(file)
	}
	var document persistedDocument
	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.UseNumber()
	if err := decoder.Decode(&document); err != nil {
		return nil, invalidStateFile(file)
	}
	if err := requireObjectWithShares(content); err != nil {
		return nil, invalidStateFile(file)
	}
	instanceID := document.InstanceID
	if instanceID == "" {
		instanceID = newInstanceID()
	}
	shares := NewOrderedMap[OwnerShare]()
	for _, persisted := range document.Shares {
		if !isPersistedOwnerShare(persisted) {
			return nil, invalidStateFile(file)
		}
		relay, err := NormalizeRelayURL(persisted.Relay)
		if err != nil {
			return nil, invalidStateFile(file)
		}
		share := OwnerShare{
			ShareID:           persisted.ShareID,
			SessionIDs:        restoredSessionIDs(persisted),
			SessionTitle:      persisted.SessionTitle,
			AccessMode:        storedAccessMode(persisted.AccessMode),
			Link:              relay + "/?shareId=" + jsEncodeURIComponent(persisted.ShareID),
			Relay:             relay,
			GatewayToken:      persisted.GatewayToken,
			AllowedSubjectIDs: append([]string{}, persisted.AllowedSubjectIDs...),
			Revision:          1,
			CreatedAt:         persisted.CreatedAt,
			// A record with no tier reads back as `view`; the record's own
			// switch decides forking.
			SessionMode: SessionModeView,
			AllowsFork:  persisted.AllowsFork != nil && *persisted.AllowsFork,
			Online:      false,
		}
		if persisted.SessionMode == string(SessionModeWrite) {
			share.SessionMode = SessionModeWrite
		}
		if persisted.Access != nil {
			summary := *persisted.Access
			summary.Mode = storedAccessMode(summary.Mode)
			share.Access = &summary
		}
		if persisted.ExpiresAt != nil {
			expires := *persisted.ExpiresAt
			share.ExpiresAt = &expires
		}
		if plugins := viewerPluginsOf(persisted); len(plugins) > 0 {
			share.ViewerPlugins = plugins
		}
		access := accessOf(persisted)
		share.ViewerPluginAccess = &access
		shares.Set(share.ShareID, share)
	}
	pendingRemovals := NewOrderedMap[PendingRelayRemoval]()
	for _, removal := range document.PendingRemovals {
		if removal.ShareID == "" || removal.Relay == "" || removal.GatewayToken == "" {
			return nil, invalidStateFile(file)
		}
		relay, err := NormalizeRelayURL(removal.Relay)
		if err != nil {
			return nil, invalidStateFile(file)
		}
		pendingRemovals.Set(removal.ShareID, PendingRelayRemoval{Relay: relay, ShareID: removal.ShareID, GatewayToken: removal.GatewayToken})
	}
	state := &LoadedOwnerState{InstanceID: instanceID, Shares: shares, PendingRemovals: pendingRemovals}
	if document.RelayURL != nil {
		if *document.RelayURL == "" {
			return nil, invalidStateFile(file)
		}
		normalized, err := NormalizeRelayURL(*document.RelayURL)
		if err != nil {
			return nil, invalidStateFile(file)
		}
		state.RelayURL = &normalized
	}
	return state, nil
}

// WriteOwnerState writes this host's owner state, serialized per file so the
// newest content lands last.
func WriteOwnerState(file string, relayURL *string, instanceID string, shares *OrderedMap[OwnerShare], pendingRemovals *OrderedMap[PendingRelayRemoval]) error {
	document := persistedDocument{InstanceID: instanceID}
	if relayURL != nil {
		relay := *relayURL
		document.RelayURL = &relay
	}
	for _, share := range shares.Values() {
		persisted := PersistedOwnerShare{
			ShareID:           share.ShareID,
			SessionIDs:        append([]string{}, share.SessionIDs...),
			SessionTitle:      share.SessionTitle,
			AccessMode:        share.AccessMode,
			Relay:             share.Relay,
			GatewayToken:      share.GatewayToken,
			AllowedSubjectIDs: append([]string{}, share.AllowedSubjectIDs...),
			Access:            share.Access,
			CreatedAt:         share.CreatedAt,
			SessionMode:       string(share.SessionMode),
		}
		if share.ExpiresAt != nil {
			expires := *share.ExpiresAt
			persisted.ExpiresAt = &expires
		}
		if share.AllowsFork {
			allows := true
			persisted.AllowsFork = &allows
		}
		if share.ViewerPlugins != nil {
			persisted.ViewerPlugins = share.ViewerPlugins
		}
		if share.ViewerPluginAccess != nil {
			access := string(*share.ViewerPluginAccess)
			persisted.ViewerPluginAccess = &access
		}
		document.Shares = append(document.Shares, persisted)
	}
	for _, removal := range pendingRemovals.Values() {
		document.PendingRemovals = append(document.PendingRemovals, PendingRelayRemoval{Relay: removal.Relay, ShareID: removal.ShareID, GatewayToken: removal.GatewayToken})
	}
	content, err := encodeOwnerStateDocument(document)
	if err != nil {
		return err
	}
	return enqueueOwnerStateWrite(file, content)
}

// encodeOwnerStateDocument writes the document the way JSON.stringify(doc, null,
// 2) does: two-space indent, no HTML escaping, no trailing newline.
func encodeOwnerStateDocument(document persistedDocument) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(document); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buffer.Bytes(), []byte("\n")), nil
}

// ownerStateWrites holds each state file's write chain, so the newest content is
// the one that lands last.
var (
	ownerStateWritesMu sync.Mutex
	ownerStateWrites   = map[string]*writeChain{}
)

// writeChain is one file's serialized writes; a failure is absorbed so the next
// write chained on it never observes a rejection.
type writeChain struct {
	mu      sync.Mutex
	pending error
}

// enqueueOwnerStateWrite appends one write to the file's chain and returns its
// own outcome.
func enqueueOwnerStateWrite(file string, content []byte) error {
	ownerStateWritesMu.Lock()
	chain, ok := ownerStateWrites[file]
	if !ok {
		chain = &writeChain{}
		ownerStateWrites[file] = chain
	}
	ownerStateWritesMu.Unlock()
	chain.mu.Lock()
	defer chain.mu.Unlock()
	err := atomicwrite.WriteFileAtomic(file, content, atomicwrite.WriteFileAtomicOptions{Mode: 0o600, DirMode: 0o700})
	chain.pending = nil
	return err
}

// newInstanceID mints one owner DSH instance id, kept in the owner state file.
func newInstanceID() string {
	var bytes [9]byte
	_, _ = rand.Read(bytes[:])
	return Base64URL(bytes[:])
}

func invalidStateFile(file string) error {
	return fmt.Errorf("liveshare-share-host: invalid owner state file %s", file)
}

// requireObjectWithShares re-reads the raw document's shape: a record whose
// `shares` member is an array (DSH `isRecord(parsed) && Array.isArray(parsed.shares)`).
func requireObjectWithShares(content []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(content))
	var value any
	if err := decoder.Decode(&value); err != nil {
		return err
	}
	record, ok := value.(map[string]any)
	if !ok {
		return errors.New("not a record")
	}
	if _, ok := record["shares"].([]any); !ok {
		return errors.New("no shares array")
	}
	return nil
}

// storedAccessMode maps the retired `approval` spelling to `selected`.
func storedAccessMode(mode string) string {
	if mode == "approval" {
		return "selected"
	}
	return mode
}

func isPersistedOwnerShare(persisted PersistedOwnerShare) bool {
	if persisted.ShareID == "" || persisted.SessionTitle == "" || persisted.Relay == "" || persisted.GatewayToken == "" || persisted.CreatedAt == "" {
		return false
	}
	if persisted.SessionIDs == nil {
		if persisted.SessionID == "" {
			return false
		}
	} else if !isSessionIDList(persisted.SessionIDs) {
		return false
	}
	switch persisted.AccessMode {
	case "open", "selected", "approval":
	default:
		return false
	}
	switch persisted.SessionMode {
	case "", string(SessionModeView), string(SessionModeWrite):
	default:
		return false
	}
	if persisted.ViewerPluginAccess != nil {
		switch *persisted.ViewerPluginAccess {
		case string(ViewerPluginAccessAll), string(ViewerPluginAccessNone), string(ViewerPluginAccessCustom):
		default:
			return false
		}
	}
	return persisted.Access == nil || isShareAccessSummary(persisted.Access)
}

func isSessionIDList(values []string) bool {
	if len(values) == 0 {
		return false
	}
	for _, value := range values {
		if value == "" {
			return false
		}
	}
	return true
}

// restoredSessionIDs reads a stored source list, deriving it from the legacy
// field for records written before it existed.
func restoredSessionIDs(persisted PersistedOwnerShare) []string {
	if persisted.SessionIDs != nil {
		return append([]string{}, persisted.SessionIDs...)
	}
	return []string{persisted.SessionID}
}

func viewerPluginsOf(persisted PersistedOwnerShare) []ViewerPluginPolicy {
	return persisted.ViewerPlugins
}

// accessOf reads one stored share's global plugin switch, migrating records
// written before `custom` existed.
func accessOf(persisted PersistedOwnerShare) ViewerPluginAccess {
	if persisted.ViewerPluginAccess != nil {
		switch *persisted.ViewerPluginAccess {
		case string(ViewerPluginAccessAll):
			return ViewerPluginAccessAll
		case string(ViewerPluginAccessCustom):
			return ViewerPluginAccessCustom
		}
	}
	if len(persisted.ViewerPlugins) > 0 {
		return ViewerPluginAccessCustom
	}
	return ViewerPluginAccessNone
}

func isShareAccessSummary(summary *ShareAccessSummary) bool {
	switch summary.Mode {
	case "open", "selected", "approval":
	default:
		return false
	}
	if !summary.IdentityKeyACL {
		return false
	}
	for _, selection := range summary.Selected {
		if selection.ProviderID == "" || selection.TenantID == "" || selection.SubjectID == "" || selection.IdentityKey == "" {
			return false
		}
	}
	return true
}
