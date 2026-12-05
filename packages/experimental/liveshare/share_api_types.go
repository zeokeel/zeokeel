// Port of DSH packages/experimental/liveshare/src/share-api-types.ts.
//
// The owner-facing share records shared by the Host routes and the Typert
// Remote contract. Field names are the wire names; every optional field is a
// pointer so an absent value stays absent on the wire.

package liveshare

// OwnerIdentityState is whether this host currently holds an owner credential
// the Relay will accept.
type OwnerIdentityState string

// The credential states.
const (
	// OwnerIdentityVerified: a credential for the address is held.
	OwnerIdentityVerified OwnerIdentityState = "verified"
	// OwnerIdentityExpired: the held credential's signed expiry passed.
	OwnerIdentityExpired OwnerIdentityState = "expired"
	// OwnerIdentityUnverified: no credential for the address is held.
	OwnerIdentityUnverified OwnerIdentityState = "unverified"
	// OwnerIdentityRelayUnsupported: the Relay predates identity binding.
	OwnerIdentityRelayUnsupported OwnerIdentityState = "relay-unsupported"
)

// ClaimOutcome is the result of binding this host's existing shares to its
// verified identity.
type ClaimOutcome struct {
	Claimed int `json:"claimed"`
	Skipped int `json:"skipped"`
}

// OwnerIdentityStatus is one owner identity report. The credential itself is
// never part of it.
type OwnerIdentityStatus struct {
	State       OwnerIdentityState `json:"state"`
	Relay       string             `json:"relay"`
	DisplayName *string            `json:"displayName,omitempty"`
	SubjectID   *string            `json:"subjectId,omitempty"`
	AvatarURL   *string            `json:"avatarUrl,omitempty"`
	ExpiresAt   *string            `json:"expiresAt,omitempty"`
	Renewed     *bool              `json:"renewed,omitempty"`
	Claim       *ClaimOutcome      `json:"claim,omitempty"`
}

// ShareAccessSelection is one viewer identity selected by a share's ACL,
// resolved from its canonical key.
type ShareAccessSelection struct {
	ProviderID  string `json:"providerId"`
	TenantID    string `json:"tenantId"`
	SubjectID   string `json:"subjectId"`
	IdentityKey string `json:"identityKey"`
}

// ShareAccess is the confirmed ACL scope of one share.
type ShareAccess struct {
	Mode                          string                 `json:"mode"`
	Selected                      []ShareAccessSelection `json:"selected"`
	DeploymentAllowedSubjectIDs   []string               `json:"deploymentAllowedSubjectIds"`
	ShareAllowedSubjectIDs        []string               `json:"shareAllowedSubjectIds"`
	BroadenedByDeploymentSubjects bool                   `json:"broadenedByDeploymentSubjects"`
	IdentityKeyACL                bool                   `json:"identityKeyAcl"`
}

// ShareCapabilityGroup is one plugin's Remote methods.
type ShareCapabilityGroup struct {
	Plugin       string            `json:"plugin"`
	Package      *string           `json:"package,omitempty"`
	Titles       map[string]string `json:"titles,omitempty"`
	Endpoints    []string          `json:"endpoints"`
	Descriptions map[string]string `json:"descriptions,omitempty"`
}

// ViewerPluginAccess is the global switch over installed-plugin methods.
type ViewerPluginAccess string

// The global switch values.
const (
	ViewerPluginAccessAll    ViewerPluginAccess = "all"
	ViewerPluginAccessNone   ViewerPluginAccess = "none"
	ViewerPluginAccessCustom ViewerPluginAccess = "custom"
)

// ViewerPluginPolicy is one share's exposure for one plugin.
type ViewerPluginPolicy struct {
	Plugin    string    `json:"plugin"`
	Mode      string    `json:"mode"`
	Endpoints *[]string `json:"endpoints,omitempty"`
}

// OwnerShareView is one owner-created share as the management panel lists it.
type OwnerShareView struct {
	ShareID            string               `json:"shareId"`
	SessionID          string               `json:"sessionId"`
	SessionIDs         []string             `json:"sessionIds"`
	SessionTitle       string               `json:"sessionTitle"`
	Link               string               `json:"link"`
	CreatedAt          string               `json:"createdAt"`
	ExpiresAt          *string              `json:"expiresAt,omitempty"`
	AllowsFork         bool                 `json:"allowsFork"`
	SessionMode        string               `json:"sessionMode"`
	ViewerPluginAccess *ViewerPluginAccess  `json:"viewerPluginAccess,omitempty"`
	ViewerPlugins      []ViewerPluginPolicy `json:"viewerPlugins"`
	Online             bool                 `json:"online"`
	ReconnectStopped   *bool                `json:"reconnectStopped,omitempty"`
	Access             *ShareAccess         `json:"access,omitempty"`
}

// OwnerShareList is the owner's share list.
type OwnerShareList struct {
	Shares []OwnerShareView `json:"shares"`
}

// CreateShareRequest is one share-creation request.
type CreateShareRequest struct {
	SessionID         string    `json:"sessionId"`
	SessionTitle      *string   `json:"sessionTitle,omitempty"`
	AccessMode        *string   `json:"accessMode,omitempty"`
	TTLMinutes        *float64  `json:"ttlMinutes,omitempty"`
	AllowedSubjectIDs *[]string `json:"allowedSubjectIds,omitempty"`
	AllowsFork        *bool     `json:"allowsFork,omitempty"`
	SessionMode       *string   `json:"sessionMode,omitempty"`
}

// CreatedShare is one created share, echoing the values it was stored with.
type CreatedShare struct {
	Link        string      `json:"link"`
	ShareID     string      `json:"shareId"`
	SessionID   string      `json:"sessionId"`
	SessionIDs  []string    `json:"sessionIds"`
	SessionMode string      `json:"sessionMode"`
	Access      ShareAccess `json:"access"`
}

// AddShareSessionsRequest is one request to add source Sessions to a share.
type AddShareSessionsRequest struct {
	ShareID    string   `json:"shareId"`
	SessionIDs []string `json:"sessionIds"`
}

// ShareSessions is the source Sessions one share serves after an addition.
type ShareSessions struct {
	ShareID    string   `json:"shareId"`
	SessionIDs []string `json:"sessionIds"`
}

// ReconnectShareRequest names an existing share to reconnect.
type ReconnectShareRequest struct {
	ShareID string `json:"shareId"`
}

// StopShareRequest is one stop request.
type StopShareRequest struct {
	ShareID string `json:"shareId"`
}

// StopShareResult is one stopped share; Relay "unreachable" means the Relay row
// is still owed.
type StopShareResult struct {
	OK    bool    `json:"ok"`
	Relay *string `json:"relay,omitempty"`
}

// UpdateSharePermissionsRequest is one share permission update; every field may
// be omitted and keeps its stored value.
//
// TTLMinutes carries `ttlMinutes?: number | null`: TTLPresent records that the
// field was sent at all, because null clears the deadline while absent keeps it.
type UpdateSharePermissionsRequest struct {
	ShareID     string   `json:"shareId"`
	SessionMode *string  `json:"sessionMode,omitempty"`
	AllowsFork  *bool    `json:"allowsFork,omitempty"`
	TTLMinutes  *float64 `json:"ttlMinutes,omitempty"`
	TTLPresent  bool     `json:"-"`
}

// SharePermissions is the permissions one share now carries.
type SharePermissions struct {
	ShareID     string  `json:"shareId"`
	SessionMode string  `json:"sessionMode"`
	AllowsFork  bool    `json:"allowsFork"`
	ExpiresAt   *string `json:"expiresAt,omitempty"`
}

// SetShareCapabilitiesRequest is one share policy update.
type SetShareCapabilitiesRequest struct {
	ShareID            string                `json:"shareId"`
	ViewerPluginAccess *ViewerPluginAccess   `json:"viewerPluginAccess,omitempty"`
	ViewerPlugins      *[]ViewerPluginPolicy `json:"viewerPlugins,omitempty"`
}

// ShareCapabilities is one share's stored policies.
type ShareCapabilities struct {
	ShareID            string               `json:"shareId"`
	ViewerPluginAccess ViewerPluginAccess   `json:"viewerPluginAccess"`
	ViewerPlugins      []ViewerPluginPolicy `json:"viewerPlugins"`
}

// ShareCapabilityOffers are the installed plugins whose Remote methods the Host
// currently offers to share viewers.
type ShareCapabilityOffers struct {
	Capabilities []ShareCapabilityGroup `json:"capabilities"`
}

// OwnerRelayState is the address the owner saved in the Share dialog and the
// address new shares publish to.
type OwnerRelayState struct {
	Configured *string `json:"configured,omitempty"`
	Override   *string `json:"override,omitempty"`
	Effective  *string `json:"effective,omitempty"`
}

// SetRelayRequest is one Relay address selection; null clears the override.
type SetRelayRequest struct {
	RelayURL *string `json:"relayUrl"`
}

// OwnerIdentityRequest is one owner identity read, optionally for another Relay
// address.
type OwnerIdentityRequest struct {
	Relay *string `json:"relay,omitempty"`
}

// RelayConnectivityView is an anonymous connectivity check of the effective
// Relay.
type RelayConnectivityView struct {
	OK            bool    `json:"ok"`
	HTTPReachable bool    `json:"httpReachable"`
	Blocking      bool    `json:"blocking"`
	Error         *string `json:"error,omitempty"`
}

// TestPublishRequest is one owner identity read before a publish check.
type TestPublishRequest struct {
	SessionID string `json:"sessionId"`
}

// RelayPublishView is the permission check of one publish.
type RelayPublishView struct {
	OK       bool    `json:"ok"`
	Blocking bool    `json:"blocking"`
	Error    *string `json:"error,omitempty"`
}

// ShareAuditRequest is one audit read for one share.
type ShareAuditRequest struct {
	ShareID string `json:"shareId"`
}

// ShareAuditEntryView is one durable Relay audit entry.
type ShareAuditEntryView struct {
	ID        string  `json:"id"`
	Action    string  `json:"action"`
	CreatedAt string  `json:"createdAt"`
	Actor     *string `json:"actor,omitempty"`
	Detail    any     `json:"detail,omitempty"`
}

// ShareAudit is the Relay's durable audit trail for one share.
type ShareAudit struct {
	Events []ShareAuditEntryView `json:"events"`
}

// The `liveshareShares/` Remote failure codes (share-api-types.ts
// RemoteErrorDetailsMap).
const (
	CodeShareNotFound            = "liveshareShares/share-not-found"
	CodeShareExpired             = "liveshareShares/share-expired"
	CodeMissingShareID           = "liveshareShares/missing-share-id"
	CodeMissingSessionIDs        = "liveshareShares/missing-session-ids"
	CodeWorkspaceUnavailable     = "liveshareShares/workspace-unavailable"
	CodeSessionWorkspaceUnknown  = "liveshareShares/session-workspace-unknown"
	CodeSessionWorkspaceMismatch = "liveshareShares/session-workspace-mismatch"
	CodeMissingSessionID         = "liveshareShares/missing-session-id"
	CodeMissingPermission        = "liveshareShares/missing-permission"
	CodeInvalidAccessMode        = "liveshareShares/invalid-access-mode"
	CodeInvalidTTL               = "liveshareShares/invalid-ttl"
	CodeInvalidAllowsFork        = "liveshareShares/invalid-allows-fork"
	CodeInvalidSessionMode       = "liveshareShares/invalid-session-mode"
	CodeInvalidCapabilities      = "liveshareShares/invalid-capabilities"
	CodeInvalidRelay             = "liveshareShares/invalid-relay"
	CodeInvalidRelayURL          = "liveshareShares/invalid-relay-url"
	CodeRelayURLRequired         = "liveshareShares/relay-url-required"
	CodeOwnerLoginRequired       = "liveshareShares/owner-login-required"
	CodeRelayUpgradeRequired     = "liveshareShares/relay-upgrade-required"
	CodeRelayUnavailable         = "liveshareShares/relay-unavailable"
	CodeOwnerStateUnavailable    = "liveshareShares/owner-state-unavailable"
	CodeOwnerStateHeld           = "liveshareShares/owner-state-held"
	CodeUnknownPlugin            = "liveshareShares/unknown-plugin"
	CodeEndpointNotOffered       = "liveshareShares/endpoint-not-offered"
	CodeAuditUnavailable         = "liveshareShares/audit-unavailable"
)
