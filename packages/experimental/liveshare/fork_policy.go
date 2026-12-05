// Port of DSH packages/experimental/liveshare/src/host/fork-policy.ts.
//
// Who may fork a shared session, at which boundary, and under which permission
// ceiling. A fork creates a new session that the viewer owns while the source
// session stays untouched, so this decision binds the child to the trusted
// viewer subject the Relay asserted and to the share that granted it.

package liveshare

import "time"

// ModeAllowsSessionWrite reports whether one mode includes writing the source
// session.
func ModeAllowsSessionWrite(mode ViewerSessionMode) bool { return mode == SessionModeWrite }

// ParseSessionMode reads one mode from owner input; ok is false when the value
// is neither a mode nor absent.
func ParseSessionMode(input any) (ViewerSessionMode, bool) {
	switch value := input.(type) {
	case string:
		if value == string(SessionModeView) || value == string(SessionModeWrite) {
			return ViewerSessionMode(value), true
		}
	}
	return "", false
}

// ForkViewer is the trusted viewer identity a Relay asserted for one request.
type ForkViewer struct {
	ProviderID string
	TenantID   string
	SubjectID  string
}

// ForkShareState is what the Relay knows about the share a fork request arrived
// through.
type ForkShareState struct {
	ShareID string
	// SessionIDs are the source Sessions this share serves, primary first.
	SessionIDs []string
	// AllowsFork is the owner's switch.
	AllowsFork bool
	// ViewerAdmitted is the Relay's own admission decision.
	ViewerAdmitted bool
	// SessionMode is the tier the owner configured, nil when unknown.
	SessionMode *ViewerSessionMode
	Stopped     bool
	ExpiresAt   *string
	// ViewerPlugins are the plugin endpoints the owner selected for viewers.
	ViewerPlugins []ViewerPluginPolicy
	// ViewerPluginAccess is the global switch over installed-plugin methods.
	ViewerPluginAccess *ViewerPluginAccess
}

// ForkRequest is one fork attempt carried over the Relay channel.
type ForkRequest struct {
	ShareID         string
	SourceSessionID string
	AtSeq           *int64
	RequestKey      string
}

// ForkDecision is the outcome of one fork authorization.
type ForkDecision struct {
	OK         bool
	Boundary   int64
	Ceiling    *ForkCeiling
	RequestKey string
	Code       string
	Message    string
}

// The stable fork refusals.
const (
	ForkRefusalShareNotFound         = "share-not-found"
	ForkRefusalShareStopped          = "share-stopped"
	ForkRefusalShareExpired          = "share-expired"
	ForkRefusalNotPermitted          = "fork-not-permitted"
	ForkRefusalViewerNotAuthorized   = "viewer-not-authorized"
	ForkRefusalSourceSessionMismatch = "source-session-mismatch"
)

// ForkCeiling is the capability set a forked session runs under.
type ForkCeiling struct {
	// ReadOnly marks the session read-only for its own UI and audit.
	ReadOnly bool
	// AllowedTools are the tools the child may use.
	AllowedTools []string
	// DeniedCapabilities are the capabilities the child may never reach.
	DeniedCapabilities []string
}

// readOnlyForkCeiling is the ceiling for a shared Session's view tier.
var readOnlyForkCeiling = ForkCeiling{ReadOnly: true, AllowedTools: SharedToolNames(SharedToolTierView),
	DeniedCapabilities: []string{
		"bash", "pwsh", "cua", "plugin_manager",
		"schedule_create", "schedule_list", "schedule_delete", "schedule_update",
		"write", "edit", "settings-write", "credentials", "plugin-self-modification",
		"subagent", "workspace-write", "share-management",
	}}

// ReadOnlyForkCeiling is the view-tier ceiling (a copy).
func ReadOnlyForkCeiling() ForkCeiling {
	ceiling := readOnlyForkCeiling
	ceiling.AllowedTools = append([]string{}, readOnlyForkCeiling.AllowedTools...)
	ceiling.DeniedCapabilities = append([]string{}, readOnlyForkCeiling.DeniedCapabilities...)
	return ceiling
}

// WriteForkCeiling is the write-mode ceiling: the same read surface plus the two
// file-mutation tools the installation bounds itself.
func WriteForkCeiling() ForkCeiling {
	ceiling := ReadOnlyForkCeiling()
	ceiling.AllowedTools = SharedToolNames(SharedToolTierWrite)
	denied := []string{}
	for _, name := range readOnlyForkCeiling.DeniedCapabilities {
		if name == "write" || name == "edit" {
			continue
		}
		denied = append(denied, name)
	}
	ceiling.DeniedCapabilities = denied
	return ceiling
}

// DecideFork decides one fork request.
func DecideFork(share *ForkShareState, request ForkRequest, now time.Time) ForkDecision {
	if share == nil || share.ShareID != request.ShareID {
		return ForkDecision{Code: ForkRefusalShareNotFound, Message: "share is not registered"}
	}
	if share.Stopped {
		return ForkDecision{Code: ForkRefusalShareStopped, Message: "share is stopped"}
	}
	if IsExpired(share.ExpiresAt, now) {
		return ForkDecision{Code: ForkRefusalShareExpired, Message: "share has expired"}
	}
	if !share.AllowsFork {
		return ForkDecision{Code: ForkRefusalNotPermitted, Message: "the owner has not allowed forking this share"}
	}
	if !share.ViewerAdmitted {
		return ForkDecision{Code: ForkRefusalViewerNotAuthorized, Message: "viewer may not fork this share"}
	}
	allowed := false
	for _, sessionID := range share.SessionIDs {
		if sessionID == request.SourceSessionID {
			allowed = true
			break
		}
	}
	if !allowed {
		return ForkDecision{Code: ForkRefusalSourceSessionMismatch,
			Message: "the requested session is not one this share carries"}
	}
	boundary := int64(0)
	if request.AtSeq != nil {
		boundary = *request.AtSeq
	}
	ceiling := ReadOnlyForkCeiling()
	return ForkDecision{OK: true, Boundary: boundary, Ceiling: &ceiling, RequestKey: request.RequestKey}
}

// IsExpired reports whether one share's deadline has passed.
func IsExpired(expiresAt *string, now time.Time) bool {
	if expiresAt == nil || *expiresAt == "" {
		return false
	}
	parsed, err := ParseISODate(*expiresAt)
	if err != nil {
		return false
	}
	return !parsed.After(now)
}
