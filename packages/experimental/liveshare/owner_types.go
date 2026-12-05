// Port of DSH packages/experimental/liveshare/src/host/owner-types.ts.
//
// The share record the owner host persists and every extracted owner module
// reads. The type lives apart from the plugin assembly so the persistence,
// Relay authority, HTTP, and supervision modules do not import the assembly
// they are wired into.
//
// Go also keeps the narrow collaborator contracts here (TunnelSupervision,
// RelayAuthority, ViewerReadService, ForkRegistry, SourceAccessApplier): DSH
// wires those modules' objects through the `apply()` closure, while Go's
// consumers name only the methods they call. Their implementations are the
// next wave's port of host/tunnel-supervision.ts, host/relay-authority.ts,
// host/viewer-read.ts, host/fork-registry.ts and host/source-access.ts.

package liveshare

import (
	"context"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/packages/experimental/liveshare-protocol"
)

// ViewerSessionMode is what a viewer may do with the shared Session
// (host/fork-policy.ts).
type ViewerSessionMode string

// The two tiers.
const (
	// SessionModeView reads the shared Session and drives its loop inside the
	// granted workspace without writing it.
	SessionModeView ViewerSessionMode = "view"
	// SessionModeWrite also modifies the files inside that workspace.
	SessionModeWrite ViewerSessionMode = "write"
)

// OrderedMap is a string-keyed map that keeps JavaScript Map insertion order:
// the owner state file's share list and the owed-removal list follow it, so the
// disk format stays byte-compatible with DSH.
type OrderedMap[T any] struct {
	mu     sync.Mutex
	keys   []string
	values map[string]T
}

// NewOrderedMap returns an empty map.
func NewOrderedMap[T any]() *OrderedMap[T] {
	return &OrderedMap[T]{values: map[string]T{}}
}

// Get reads one entry.
func (m *OrderedMap[T]) Get(key string) (T, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	value, ok := m.values[key]
	return value, ok
}

// Set writes one entry, keeping a new key's position at the end.
func (m *OrderedMap[T]) Set(key string, value T) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.values[key]; !ok {
		m.keys = append(m.keys, key)
	}
	m.values[key] = value
}

// Delete removes one entry.
func (m *OrderedMap[T]) Delete(key string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.values[key]; !ok {
		return false
	}
	delete(m.values, key)
	for i, existing := range m.keys {
		if existing == key {
			m.keys = append(m.keys[:i], m.keys[i+1:]...)
			break
		}
	}
	return true
}

// Has reports whether one key is present.
func (m *OrderedMap[T]) Has(key string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.values[key]
	return ok
}

// Len is the number of entries.
func (m *OrderedMap[T]) Len() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.keys)
}

// Keys lists the keys in insertion order.
func (m *OrderedMap[T]) Keys() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string{}, m.keys...)
}

// Values lists the values in insertion order.
func (m *OrderedMap[T]) Values() []T {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]T, 0, len(m.keys))
	for _, key := range m.keys {
		out = append(out, m.values[key])
	}
	return out
}

// ShareAccessSummary is the ACL one share carried when it was stored, as both
// the loader and the owner view read it.
//
// A state file written before the allowlist mode was renamed from `approval`
// still carries that spelling, so the stored plane admits it and the loader
// maps it to OwnerShare's vocabulary; every wire and registration surface
// refuses it.
type ShareAccessSummary struct {
	Mode                          string                 `json:"mode"`
	Selected                      []ShareAccessSelection `json:"selected"`
	DeploymentAllowedSubjectIDs   []string               `json:"deploymentAllowedSubjectIds"`
	ShareAllowedSubjectIDs        []string               `json:"shareAllowedSubjectIds"`
	BroadenedByDeploymentSubjects bool                   `json:"broadenedByDeploymentSubjects"`
	IdentityKeyACL                bool                   `json:"identityKeyAcl"`
}

// OwnerShare is one share this host keeps in its owner state, as the worker and
// the client both read it.
type OwnerShare struct {
	ShareID string `json:"shareId"`
	// SessionIDs is every source Session this share serves, primary first.
	SessionIDs   []string `json:"sessionIds"`
	SessionTitle string   `json:"sessionTitle"`
	AccessMode   string   `json:"accessMode"`
	Link         string   `json:"link"`
	// Relay is the base URL this share was published to; an owner override
	// never rewrites existing shares.
	Relay              string               `json:"relay"`
	GatewayToken       string               `json:"gatewayToken"`
	AllowedSubjectIDs  []string             `json:"allowedSubjectIds"`
	Access             *ShareAccessSummary  `json:"access,omitempty"`
	Revision           int                  `json:"revision"`
	CreatedAt          string               `json:"createdAt"`
	ExpiresAt          *string              `json:"expiresAt,omitempty"`
	AllowsFork         bool                 `json:"allowsFork"`
	SessionMode        ViewerSessionMode    `json:"sessionMode"`
	ViewerPlugins      []ViewerPluginPolicy `json:"viewerPlugins,omitempty"`
	ViewerPluginAccess *ViewerPluginAccess  `json:"viewerPluginAccess,omitempty"`
	// ReconnectStopped is true while the worker has stopped automatically
	// reconnecting this offline share. Not persisted.
	ReconnectStopped bool `json:"reconnectStopped,omitempty"`
	Online           bool `json:"online"`
}

// PrimarySessionIDOf reads the primary source Session of a share.
func PrimarySessionIDOf(share OwnerShare) string {
	if len(share.SessionIDs) == 0 {
		panic("a share must carry at least one source Session")
	}
	return share.SessionIDs[0]
}

// ShareWaitResult is the settlement one add-share registration reaches.
type ShareWaitResult struct {
	OK bool
	// Error is the worker's message when the registration failed.
	Error *string
}

// OwnerIdentityOptions are the report facts a caller adds to one status.
type OwnerIdentityOptions struct {
	Renewed *bool
	Claim   *ClaimOutcome
}

// RelayFacts are the per-Relay facts this host has learned.
type RelayFacts struct {
	SupportsCredentials *bool
	Claim               *ClaimOutcome
}

// TunnelSupervision is the owner's worker channel: registration, expiry timers,
// Relay probes, and the IPC settlement of each add-share
// (host/tunnel-supervision.ts).
type TunnelSupervision interface {
	// Send queues one IPC command to the worker.
	Send(command liveshareprotocol.TunnelWorkerCommand)
	// ShareSpec projects one stored share onto its registration spec.
	ShareSpec(share OwnerShare, credential *StoredOwnerCredential) *liveshareprotocol.TunnelShareSpec
	// WaitForShare installs the waiter for one registration before it yields.
	WaitForShare(shareID string, timeout time.Duration) ShareWaitResult
	ScheduleShareExpiry(share OwnerShare)
	ClearShareExpiry(shareID string)
	ReconcileShareTitles(ctx context.Context) error
	FlushPendingRemovals()
	ArmPendingRemovalRetry()
	// DeleteRelayRow reports whether the Relay removed the row or carried none.
	DeleteRelayRow(ctx context.Context, relay, shareID, gatewayToken string) bool
	// CredentialForRelay is the credential to present to one address, if any.
	CredentialForRelay(relay string, credential *StoredOwnerCredential) *string
	OwnerIdentityStatus(relay string, options OwnerIdentityOptions, credential *StoredOwnerCredential) OwnerIdentityStatus
	FactsFor(relay string) RelayFacts
	ProbeRelayCredentialSupport(ctx context.Context, relay string) error
	ClaimOwnedShares(ctx context.Context, relay string, credential *string) (*ClaimOutcome, error)
	ReregisterOfflineShares(relay string, credential StoredOwnerCredential)
	ProbeRelayConnectivity(ctx context.Context, relay string) RelayConnectivityView
	ProbeRelayPublish(ctx context.Context, relay string, spec *liveshareprotocol.TunnelShareSpec) RelayPublishView
	// Dispose stops the worker and releases share access.
	Dispose(releaseViewerRead func()) error
}

// RelayAuthority reads and adopts the Relay's authority over this host's shares
// (host/relay-authority.ts).
type RelayAuthority interface {
	// ReadRelayAuthority re-reads one share's committed authority.
	ReadRelayAuthority(ctx context.Context, share OwnerShare) RelayAuthorityRead
	// DrivableModeOf is the tier the Relay committed, nil when unknown.
	DrivableModeOf(shareID string) *ViewerSessionMode
	ViewerAdmitted(shareID string, actor liveshareprotocol.ShareRpcActor) bool
	RefreshRelayAccess(ctx context.Context, shareID string) error
	// ForgetRelayAccess forgets one share's held authority after the worker
	// reconnected it.
	ForgetRelayAccess(shareID string)
	// InvalidateRelayAccess fences off one share's held authority and releases
	// the work admitted against it; stopTurn nil means "stop the turn".
	InvalidateRelayAccess(shareID string, stopTurn *bool)
	// ApplyRelayAccess adopts one Relay's statement of a share's access.
	ApplyRelayAccess(shareID string, state *liveshareprotocol.ShareAccessStateFrame)
}

// ViewerReadService is the owner-side viewer reader
// (host/viewer-read.ts).
type ViewerReadService interface {
	// Answer answers one forwarded viewer request.
	Answer(ctx context.Context, shareID string, request ViewerRequest, actor liveshareprotocol.ShareRpcActor) (ViewerAnswer, error)
	Close()
	CloseShare(shareID string)
	CancelPendingCalls(shareID string)
	// RecheckAdmission ends only calls, streams, and reader Peers whose reader
	// lost admission.
	RecheckAdmission(shareID string)
	// CloseViewerStreams releases the streams one reader of one share opened.
	CloseViewerStreams(shareID string, viewer liveshareprotocol.ShareRpcActor) int
}

// ForkRegistryService is the children this host created (host/fork-registry.ts).
type ForkRegistryService interface {
	// RevokeShare marks every child of one share revoked, keeping it as history.
	RevokeShare(ctx context.Context, shareID string, revokedAt string) error
	// Find returns one recorded child.
	Find(childSessionID string) *ForkRecord
	// ListForCreator lists the children one viewer created.
	ListForCreator(creator ForkCreator) []ForkRecord
	// ListForShare lists every child of one share.
	ListForShare(shareID string) []ForkRecord
	// AllowsPrompt decides whether one child may accept a prompt from a viewer.
	AllowsPrompt(childSessionID string, viewer ForkCreator) ForkPromptDecision
	// OperationOf returns the logical request one identity already produced.
	OperationOf(key string) *ForkOperation
	// RecordOperation records one served fork under its logical identity.
	RecordOperation(operation ForkOperation) error
	// ReserveOperation binds one logical request to its boundary.
	ReserveOperation(key string, boundary int64) error
	// Record writes one child record.
	Record(record ForkRecord) error
	// InstallEnforcement records that one child's limit is installed.
	InstallEnforcement(childSessionID string, ceiling ForkCeiling) bool
	// ReleaseEnforcement records that one child's guard is gone.
	ReleaseEnforcement(childSessionID string)
	// EnforcementInstalled reports whether one child's guard is live.
	EnforcementInstalled(childSessionID string) bool
	// EnforcedCeiling returns the ceiling installed for one child.
	EnforcedCeiling(childSessionID string) *ForkCeiling
}

// SourceAccessApplier installs the access layer one share's source Session needs
// (host/source-access.ts `apply`).
type SourceAccessApplier func(ctx context.Context, share OwnerShare, sessionID string, trigger string) error

// SourceAccessCancel stops work a share's grant admitted
// (host/source-access.ts).
type SourceAccessCancel interface {
	CancelShareTurn(shareID string)
	CancelChildTurns(shareID string, viewer *liveshareprotocol.ShareRpcActor)
	ReconcileSessionAccess(sessionID string)
}
