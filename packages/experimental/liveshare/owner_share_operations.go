// Port of DSH packages/experimental/liveshare/src/host/owner-share-operations.ts.
//
// The owner share-management operations behind the `liveshareShares` Remote.
// Each method owns one operation's business order; the Remote service exposes it
// without a second implementation. Failures are gateway Remote errors with a
// `liveshareShares/` code, which the Gateway carries to the Client unchanged.
//
// The Relay transport, the worker channel, the Relay authority reader, the
// viewer reader, the fork registry, and the source-access layers are the next
// wave's modules; their narrow interfaces live in owner-types.ts.

package liveshare

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/experimental/liveshare-protocol"
)

// MaxShareTTLMinutes is the longest share lifetime an owner may set from the
// dialog; longer links need a fresh decision.
const MaxShareTTLMinutes = 7 * 24 * 60

// defaultContentType is the media type an answer carries when the Relay states
// none, and the unavailable answer's own.
const defaultContentType = "application/json; charset=utf-8"

// WorkspaceRef is the subset of a Workspace the source-placement check reads.
type WorkspaceRef struct {
	ID         string
	SessionIDs []string
}

// OwnerShareOperationDeps is the host state the operations read and change.
type OwnerShareOperationDeps struct {
	// OwnerShares are the shares this host publishes.
	OwnerShares *OrderedMap[OwnerShare]
	// RelayFetch is the Relay transport owned by this share host.
	RelayFetch RelayFetch
	// PendingRemovals are the Relay rows this host stopped but has not deleted.
	PendingRemovals *OrderedMap[PendingRelayRemoval]
	// OwnerStateHeld reports whether another running host owns the owner state
	// directory (also true when the claim file no longer names this host).
	OwnerStateHeld func() bool
	// AllowedSubjectIDs are the subjects this deployment admits to every share.
	AllowedSubjectIDs []string
	// Forks are the children this host created.
	Forks ForkRegistryService
	// ViewerRead is the viewer reader, closed and re-checked by lifecycle
	// changes.
	ViewerRead ViewerReadService
	// OfferedCapabilities is the platform catalog a plugin policy is accepted
	// against.
	OfferedCapabilities func() []ShareCapabilityGroup
	// Workspaces are the workspaces this host holds; nil when the composition
	// mounts no Workspace registry.
	Workspaces func() []WorkspaceRef
	// Relay reads and adopts the Relay's authority over this host's shares.
	Relay RelayAuthority
	// Tunnel is the worker registration, expiry timers, and persistence
	// channels.
	Tunnel TunnelSupervision
	// EffectiveRelay is the current effective Relay address.
	EffectiveRelay func() *string
	// RelayState is the configured and effective addresses the owner UI reads.
	RelayState func() OwnerRelayState
	// SelectRelayAddress sets the owner's Relay override.
	SelectRelayAddress func(override *string)
	// BumpRelayRevision fences operations begun under the previous address.
	BumpRelayRevision func()
	// StoredCredential is the credential this host holds now.
	StoredCredential func() *StoredOwnerCredential
	// PersistOwnerState persists this host's owner state.
	PersistOwnerState func() error
	// ApplySourceAccess installs the access layer one share's source Session
	// needs.
	ApplySourceAccess SourceAccessApplier
	// SourceConfined reports whether one share's source Session carries a
	// usable confined layer.
	SourceConfined func(shareID, sessionID string) bool
	// AccessChanged tells remote access that reader answers may have changed.
	AccessChanged func()
	// CancelShareTurn stops the turn that admitted share-viewer input.
	CancelShareTurn func(shareID string)
	// ReconcileSourceAccess reconciles one Session's sandbox after a share
	// stopped.
	ReconcileSourceAccess func(sessionID string)
	// CancelChildTurns stops child work whose grant is narrowed or removed.
	CancelChildTurns func(shareID string, viewer *liveshareprotocol.ShareRpcActor)
}

// relayRead is one forwarded Relay answer, detached from the response.
type relayRead struct {
	OK          bool
	Status      int
	ContentType string
	Text        string
}

// relayReadThroughShare forwards one audit read to the Relay that carries a
// share, preserving its status and media type.
func relayReadThroughShare(ctx context.Context, share OwnerShare, relayPath string, fetch RelayFetch) relayRead {
	target := share.Relay + "/" + relayPath + "?shareId=" + jsEncodeURIComponent(share.ShareID)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return relayUnavailableRead()
	}
	request.Header.Set("authorization", "Bearer "+share.GatewayToken)
	response, err := fetch(ctx, request)
	if err != nil {
		return relayUnavailableRead()
	}
	defer response.Body.Close()
	body, err := readAll(response.Body)
	if err != nil {
		return relayUnavailableRead()
	}
	contentType := response.Header.Get("content-type")
	if contentType == "" {
		contentType = defaultContentType
	}
	return relayRead{OK: response.StatusCode >= 200 && response.StatusCode <= 299, Status: response.StatusCode,
		ContentType: contentType, Text: string(body)}
}

func relayUnavailableRead() relayRead {
	return relayRead{Status: 502, ContentType: defaultContentType, Text: `{"error":"relay-unavailable"}`}
}

// readShareAudit parses one Relay audit answer into the owner-facing record.
func readShareAudit(body string) *ShareAudit {
	if body == "" {
		return nil
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(body), &parsed); err != nil {
		return nil
	}
	rawEvents, ok := parsed["events"].([]any)
	if !ok {
		return nil
	}
	events := make([]ShareAuditEntryView, 0, len(rawEvents))
	for _, raw := range rawEvents {
		entry, ok := raw.(map[string]any)
		if !ok {
			return nil
		}
		id, idOK := entry["id"].(string)
		action, actionOK := entry["action"].(string)
		createdAt, createdAtOK := entry["createdAt"].(string)
		if !idOK || !actionOK || !createdAtOK {
			return nil
		}
		view := ShareAuditEntryView{ID: id, Action: action, CreatedAt: createdAt}
		if actor, ok := entry["actor"].(string); ok {
			view.Actor = &actor
		}
		if detail, present := entry["detail"]; present {
			view.Detail = detail
		}
		events = append(events, view)
	}
	return &ShareAudit{Events: events}
}

// assertOneWorkspace refuses source Sessions the Host cannot place in the
// share's one workspace.
func assertOneWorkspace(share OwnerShare, additions []string, workspaces []WorkspaceRef, available bool) error {
	if !available {
		return gateway.NewRemoteError(CodeWorkspaceUnavailable,
			"this host cannot resolve workspaces, so it cannot add source Sessions", map[string]any{})
	}
	workspaceOf := func(sessionID string) *string {
		for _, workspace := range workspaces {
			for _, id := range workspace.SessionIDs {
				if id == sessionID {
					workspaceID := workspace.ID
					return &workspaceID
				}
			}
		}
		return nil
	}
	primary := ""
	if len(share.SessionIDs) > 0 {
		primary = share.SessionIDs[0]
	}
	required := workspaceOf(primary)
	if primary == "" || required == nil {
		return gateway.NewRemoteError(CodeSessionWorkspaceUnknown,
			"the share has no workspace to place added Sessions in", map[string]any{"sessionId": primary})
	}
	for _, sessionID := range append(append([]string{}, share.SessionIDs...), additions...) {
		actual := workspaceOf(sessionID)
		if actual == nil {
			return gateway.NewRemoteError(CodeSessionWorkspaceUnknown,
				"session "+sessionID+" is not in a workspace", map[string]any{"sessionId": sessionID})
		}
		if *actual != *required {
			return gateway.NewRemoteError(CodeSessionWorkspaceMismatch,
				"session "+sessionID+" is not in the share's workspace",
				map[string]any{"sessionId": sessionID, "workspaceId": *required})
		}
	}
	return nil
}

// ownerStateUnavailable builds the failure for an owner state file that could
// not be written.
func ownerStateUnavailable(err error) error {
	return gateway.NewRemoteError(CodeOwnerStateUnavailable,
		"the owner state file could not be written: Error: "+err.Error(), map[string]any{})
}

// OwnerShareViewOf projects one stored share onto the owner list's wire record.
func OwnerShareViewOf(share OwnerShare) OwnerShareView {
	view := OwnerShareView{
		ShareID:       share.ShareID,
		SessionID:     PrimarySessionIDOf(share),
		SessionIDs:    share.SessionIDs,
		SessionTitle:  share.SessionTitle,
		Link:          share.Link,
		CreatedAt:     share.CreatedAt,
		AllowsFork:    share.AllowsFork,
		SessionMode:   string(share.SessionMode),
		ViewerPlugins: share.ViewerPlugins,
		Online:        share.Online,
	}
	if view.ViewerPlugins == nil {
		view.ViewerPlugins = []ViewerPluginPolicy{}
	}
	if share.ExpiresAt != nil {
		expires := *share.ExpiresAt
		view.ExpiresAt = &expires
	}
	if share.ViewerPluginAccess != nil {
		access := *share.ViewerPluginAccess
		view.ViewerPluginAccess = &access
	}
	if share.ReconnectStopped {
		stopped := true
		view.ReconnectStopped = &stopped
	}
	if share.Access != nil {
		summary := *share.Access
		summary.Mode = storedAccessMode(summary.Mode)
		view.Access = shareAccessOf(summary)
	}
	return view
}

// shareAccessOf maps one stored ACL summary onto the wire record.
func shareAccessOf(summary ShareAccessSummary) *ShareAccess {
	return &ShareAccess{
		Mode:                          summary.Mode,
		Selected:                      summary.Selected,
		DeploymentAllowedSubjectIDs:   summary.DeploymentAllowedSubjectIDs,
		ShareAllowedSubjectIDs:        summary.ShareAllowedSubjectIDs,
		BroadenedByDeploymentSubjects: summary.BroadenedByDeploymentSubjects,
		IdentityKeyACL:                summary.IdentityKeyACL,
	}
}

// isRelayAddress reports whether one string is a usable Relay base URL.
func isRelayAddress(value string) bool {
	_, err := NormalizeRelayURL(value)
	return err == nil
}

// createOwnerShareOperations builds the owner share-management operations for
// one host.
func createOwnerShareOperations(deps OwnerShareOperationDeps) OwnerShareOperations {
	operations := &ownerShareOperations{deps: deps,
		reconnecting: map[string]bool{}, stopping: map[string]bool{}}
	return operations
}

// ownerShareOperations is the one implementation of OwnerShareOperations.
type ownerShareOperations struct {
	deps OwnerShareOperationDeps

	mu           sync.Mutex
	reconnecting map[string]bool
	stopping     map[string]bool
}

// assertOwnerStateFree refuses a share write while another running host owns the
// state those shares live in.
func (o *ownerShareOperations) assertOwnerStateFree() error {
	if !o.deps.OwnerStateHeld() {
		return nil
	}
	return gateway.NewRemoteError(CodeOwnerStateHeld,
		"another running dsh instance owns the LiveShare share state; stop it or manage the shares there", map[string]any{})
}

func (o *ownerShareOperations) reconnectableShare(shareID string) (OwnerShare, error) {
	if err := o.assertOwnerStateFree(); err != nil {
		return OwnerShare{}, err
	}
	share, ok := o.deps.OwnerShares.Get(shareID)
	if !ok || o.isStopping(shareID) {
		return OwnerShare{}, gateway.NewRemoteError(CodeShareNotFound, "share "+shareID+" is not published",
			map[string]any{"shareId": shareID})
	}
	if isExpiredShare(share.ExpiresAt, time.Now()) {
		return OwnerShare{}, gateway.NewRemoteError(CodeShareExpired, "share "+shareID+" has expired",
			map[string]any{"shareId": shareID})
	}
	return share, nil
}

func (o *ownerShareOperations) isStopping(shareID string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.stopping[shareID]
}

func (o *ownerShareOperations) setStopping(shareID string, value bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if value {
		o.stopping[shareID] = true
		return
	}
	delete(o.stopping, shareID)
}

// Create publishes one Session and stores the share.
func (o *ownerShareOperations) Create(ctx context.Context, request CreateShareRequest) (CreatedShare, error) {
	if err := o.assertOwnerStateFree(); err != nil {
		return CreatedShare{}, err
	}
	if request.SessionID == "" {
		return CreatedShare{}, gateway.NewRemoteError(CodeMissingSessionID, "create requires a sessionId", map[string]any{})
	}
	sessionTitle := request.SessionID
	if request.SessionTitle != nil && *request.SessionTitle != "" {
		sessionTitle = *request.SessionTitle
	}
	accessMode := "open"
	if request.AccessMode != nil {
		accessMode = *request.AccessMode
	}
	relayAddress := o.deps.EffectiveRelay()
	if relayAddress == nil {
		return CreatedShare{}, gateway.NewRemoteError(CodeRelayURLRequired,
			"no Liveshare server address is saved; save one in the Share dialog first", map[string]any{})
	}
	relay, err := NormalizeRelayURL(*relayAddress)
	if err != nil {
		return CreatedShare{}, gateway.NewRemoteError(CodeInvalidRelayURL, "relayUrl is not a usable base URL", map[string]any{})
	}
	credential := o.deps.StoredCredential()
	if o.deps.Tunnel.CredentialForRelay(relay, credential) == nil {
		identity := o.deps.Tunnel.OwnerIdentityStatus(relay, OwnerIdentityOptions{}, credential)
		if identity.State == OwnerIdentityRelayUnsupported {
			return CreatedShare{}, gateway.NewRemoteError(CodeRelayUpgradeRequired, relay+" does not bind owner identity",
				map[string]any{"identity": identity})
		}
		return CreatedShare{}, gateway.NewRemoteError(CodeOwnerLoginRequired,
			"no verified owner credential is stored for "+relay, map[string]any{"identity": identity})
	}
	var expiresAt *string
	if request.TTLMinutes != nil {
		minutes, ok := safeIntegerNumber(*request.TTLMinutes)
		if !ok || minutes <= 0 || minutes > MaxShareTTLMinutes {
			return CreatedShare{}, gateway.NewRemoteError(CodeInvalidTTL, "ttlMinutes is outside the allowed range", map[string]any{})
		}
		expires := isoFromMillis(float64(time.Now().Add(time.Duration(minutes) * time.Minute).UnixMilli()))
		expiresAt = &expires
	}
	requestedSubjects := []string{}
	if request.AllowedSubjectIDs != nil {
		requestedSubjects = *request.AllowedSubjectIDs
	}
	sessionMode := SessionModeView
	if request.SessionMode != nil && *request.SessionMode == string(SessionModeWrite) {
		sessionMode = SessionModeWrite
	}
	allowsFork := request.AllowsFork != nil && *request.AllowsFork
	shareAllowedSubjectIDs := uniqueStrings(append(append([]string{}, o.deps.AllowedSubjectIDs...), requestedSubjects...))
	shareID := base64urlRandom(9)
	gatewayToken := base64urlRandom(32)
	share := OwnerShare{
		ShareID:           shareID,
		SessionIDs:        []string{request.SessionID},
		SessionTitle:      sessionTitle,
		AccessMode:        accessMode,
		Relay:             relay,
		GatewayToken:      gatewayToken,
		AllowedSubjectIDs: shareAllowedSubjectIDs,
		ExpiresAt:         expiresAt,
		AllowsFork:        allowsFork,
		SessionMode:       sessionMode,
	}
	summary := ShareAccessSummary{
		Mode:                          accessMode,
		Selected:                      []ShareAccessSelection{},
		DeploymentAllowedSubjectIDs:   append([]string{}, o.deps.AllowedSubjectIDs...),
		ShareAllowedSubjectIDs:        shareAllowedSubjectIDs,
		BroadenedByDeploymentSubjects: len(o.deps.AllowedSubjectIDs) > 0,
		IdentityKeyACL:                true,
	}
	o.deps.Tunnel.Send(liveshareprotocol.TunnelWorkerCommand{Type: "add-share", Share: o.deps.Tunnel.ShareSpec(share, credential)})
	result := o.deps.Tunnel.WaitForShare(shareID, 15*time.Second)
	if !result.OK {
		o.deps.Tunnel.Send(liveshareprotocol.TunnelWorkerCommand{Type: "remove-share", ShareID: shareID})
		details := map[string]any{"relay": relay}
		message := "relay-unavailable"
		if result.Error != nil {
			details["reason"] = *result.Error
			message = *result.Error
		}
		return CreatedShare{}, gateway.NewRemoteError(CodeRelayUnavailable, message, details)
	}
	// Publication stays on the Relay the worker registered with; an override
	// applies to later shares.
	createdAt := isoFromMillis(float64(time.Now().UnixMilli()))
	share.Link = relay + "/?shareId=" + jsEncodeURIComponent(shareID)
	share.Access = &summary
	share.Revision = 1
	share.CreatedAt = createdAt
	share.Online = true
	o.deps.OwnerShares.Set(shareID, share)
	if err := o.deps.PersistOwnerState(); err != nil {
		o.deps.OwnerShares.Delete(shareID)
		o.deps.Tunnel.ClearShareExpiry(shareID)
		o.deps.Tunnel.Send(liveshareprotocol.TunnelWorkerCommand{Type: "remove-share", ShareID: shareID})
		return CreatedShare{}, ownerStateUnavailable(err)
	}
	o.deps.Tunnel.ScheduleShareExpiry(share)
	if err := o.deps.ApplySourceAccess(ctx, share, request.SessionID, "publish"); err != nil {
		return CreatedShare{}, err
	}
	return CreatedShare{Link: share.Link, ShareID: shareID, SessionID: request.SessionID,
		SessionIDs: []string{request.SessionID}, SessionMode: string(sessionMode), Access: *shareAccessOf(summary)}, nil
}

// AddSessions adds source Sessions to one share this host already publishes.
func (o *ownerShareOperations) AddSessions(ctx context.Context, request AddShareSessionsRequest) (ShareSessions, error) {
	if err := o.assertOwnerStateFree(); err != nil {
		return ShareSessions{}, err
	}
	if request.ShareID == "" {
		return ShareSessions{}, gateway.NewRemoteError(CodeMissingShareID, "addSessions requires a shareId", map[string]any{})
	}
	requested := uniqueStrings(request.SessionIDs)
	if len(requested) == 0 || containsEmpty(requested) {
		return ShareSessions{}, gateway.NewRemoteError(CodeMissingSessionIDs,
			"addSessions requires at least one non-empty sessionId", map[string]any{})
	}
	current, ok := o.deps.OwnerShares.Get(request.ShareID)
	if !ok {
		return ShareSessions{}, gateway.NewRemoteError(CodeShareNotFound, "share "+request.ShareID+" is not published",
			map[string]any{"shareId": request.ShareID})
	}
	additions := []string{}
	for _, sessionID := range requested {
		if !containsString(current.SessionIDs, sessionID) {
			additions = append(additions, sessionID)
		}
	}
	if len(additions) == 0 {
		return ShareSessions{ShareID: current.ShareID, SessionIDs: current.SessionIDs}, nil
	}
	workspaces := o.deps.Workspaces()
	if err := assertOneWorkspace(current, additions, workspaces, workspaces != nil); err != nil {
		return ShareSessions{}, err
	}
	next := current
	next.SessionIDs = append(append([]string{}, current.SessionIDs...), additions...)
	next.Revision = current.Revision + 1
	o.deps.OwnerShares.Set(current.ShareID, next)
	if err := o.deps.PersistOwnerState(); err != nil {
		o.deps.OwnerShares.Set(current.ShareID, current)
		return ShareSessions{}, ownerStateUnavailable(err)
	}
	for _, sessionID := range additions {
		if err := o.deps.ApplySourceAccess(ctx, next, sessionID, "publish"); err != nil {
			return ShareSessions{}, err
		}
	}
	o.deps.AccessChanged()
	return ShareSessions{ShareID: next.ShareID, SessionIDs: next.SessionIDs}, nil
}

// List refreshes titles and Relay authority, then lists this host's shares.
func (o *ownerShareOperations) List(ctx context.Context) (OwnerShareList, error) {
	ownsState := !o.deps.OwnerStateHeld()
	if ownsState {
		if err := o.deps.Tunnel.ReconcileShareTitles(ctx); err != nil {
			return OwnerShareList{}, err
		}
		o.deps.Tunnel.FlushPendingRemovals()
	}
	shares := o.deps.OwnerShares.Values()
	views := make([]OwnerShareView, 0, len(shares))
	changed := false
	for _, share := range shares {
		if ownsState {
			o.deps.Relay.ReadRelayAuthority(ctx, share)
		}
		next, ok := o.deps.OwnerShares.Get(share.ShareID)
		if !ok {
			continue
		}
		if !sameOwnerShare(share, next) {
			changed = true
		}
		views = append(views, OwnerShareViewOf(next))
	}
	if ownsState && changed {
		if err := o.deps.PersistOwnerState(); err != nil {
			return OwnerShareList{}, ownerStateUnavailable(err)
		}
	}
	return OwnerShareList{Shares: views}, nil
}

// Reconnect reconnects an unexpired owner share at its original address.
func (o *ownerShareOperations) Reconnect(ctx context.Context, request ReconnectShareRequest) error {
	share, err := o.reconnectableShare(request.ShareID)
	if err != nil {
		return err
	}
	if share.Online {
		return nil
	}
	if o.markReconnecting(share.ShareID) {
		return nil
	}
	defer o.clearReconnecting(share.ShareID)
	authority := o.deps.Relay.ReadRelayAuthority(ctx, share)
	current, err := o.reconnectableShare(share.ShareID)
	if err != nil {
		return err
	}
	if current.Online {
		return nil
	}
	sessionMode := o.deps.Relay.DrivableModeOf(share.ShareID)
	if !authority.OK {
		if authority.Failure == "missing" {
			return gateway.NewRemoteError(CodeShareNotFound,
				"share "+share.ShareID+" is no longer published on "+current.Relay, map[string]any{"shareId": share.ShareID})
		}
		return gateway.NewRemoteError(CodeRelayUnavailable, "cannot confirm the existing share on the Relay",
			map[string]any{"relay": current.Relay})
	}
	if sessionMode == nil {
		return gateway.NewRemoteError(CodeRelayUnavailable, "cannot confirm the existing share on the Relay",
			map[string]any{"relay": current.Relay})
	}
	withMode := current
	withMode.SessionMode = *sessionMode
	spec := o.deps.Tunnel.ShareSpec(withMode, o.deps.StoredCredential())
	// The Relay's answer narrowed this record to the ACL it still serves.
	spec.AllowedSubjectIDs = append([]string{}, current.AllowedSubjectIDs...)
	o.deps.Tunnel.Send(liveshareprotocol.TunnelWorkerCommand{Type: "add-share", Share: spec})
	result := o.deps.Tunnel.WaitForShare(share.ShareID, 15*time.Second)
	if _, err := o.reconnectableShare(share.ShareID); err != nil {
		return err
	}
	if !result.OK {
		message := "relay-unavailable"
		if result.Error != nil {
			message = *result.Error
		}
		return gateway.NewRemoteError(CodeRelayUnavailable, message, map[string]any{"relay": current.Relay})
	}
	return nil
}

func (o *ownerShareOperations) markReconnecting(shareID string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.reconnecting[shareID] {
		return true
	}
	o.reconnecting[shareID] = true
	return false
}

func (o *ownerShareOperations) clearReconnecting(shareID string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.reconnecting, shareID)
}

// Stop stops one share locally, revokes its forks, and deletes its Relay row when
// reachable.
func (o *ownerShareOperations) Stop(ctx context.Context, request StopShareRequest) (StopShareResult, error) {
	if err := o.assertOwnerStateFree(); err != nil {
		return StopShareResult{}, err
	}
	share, ok := o.deps.OwnerShares.Get(request.ShareID)
	if !ok || o.isStopping(request.ShareID) {
		return StopShareResult{}, gateway.NewRemoteError(CodeShareNotFound, "share "+request.ShareID+" is not published",
			map[string]any{"shareId": request.ShareID})
	}
	shareID := share.ShareID
	// The owner's authority over its own share is local: the worker
	// registration, the reader, the turn it admitted, its forks, and the stored
	// record all go before the Relay is asked.
	o.deps.Tunnel.Send(liveshareprotocol.TunnelWorkerCommand{Type: "remove-share", ShareID: shareID})
	o.deps.ViewerRead.CloseShare(shareID)
	o.deps.CancelShareTurn(shareID)
	o.deps.CancelChildTurns(shareID, nil)
	o.setStopping(shareID, true)
	revokeErr := o.deps.Forks.RevokeShare(ctx, shareID, isoFromMillis(float64(time.Now().UnixMilli())))
	o.setStopping(shareID, false)
	if revokeErr != nil {
		return StopShareResult{}, revokeErr
	}
	o.deps.OwnerShares.Delete(shareID)
	for _, sessionID := range share.SessionIDs {
		o.deps.ReconcileSourceAccess(sessionID)
	}
	o.deps.AccessChanged()
	o.deps.Tunnel.ClearShareExpiry(shareID)
	if err := o.deps.PersistOwnerState(); err != nil {
		return StopShareResult{}, ownerStateUnavailable(err)
	}
	relayRemoved := o.deps.Tunnel.DeleteRelayRow(ctx, share.Relay, shareID, share.GatewayToken)
	if !relayRemoved {
		o.deps.PendingRemovals.Set(shareID, PendingRelayRemoval{Relay: share.Relay, ShareID: shareID, GatewayToken: share.GatewayToken})
		if err := o.deps.PersistOwnerState(); err != nil {
			return StopShareResult{}, ownerStateUnavailable(err)
		}
		o.deps.Tunnel.ArmPendingRemovalRetry()
	}
	result := StopShareResult{OK: true}
	if !relayRemoved {
		unreachable := "unreachable"
		result.Relay = &unreachable
	}
	return result, nil
}

// UpdatePermissions changes one share's tier, fork switch, lifetime, or all.
func (o *ownerShareOperations) UpdatePermissions(ctx context.Context, request UpdateSharePermissionsRequest) (SharePermissions, error) {
	if err := o.assertOwnerStateFree(); err != nil {
		return SharePermissions{}, err
	}
	if request.ShareID == "" {
		return SharePermissions{}, gateway.NewRemoteError(CodeMissingShareID, "updatePermissions requires a shareId", map[string]any{})
	}
	hasTTL := request.TTLPresent || request.TTLMinutes != nil
	if request.SessionMode == nil && request.AllowsFork == nil && !hasTTL {
		return SharePermissions{}, gateway.NewRemoteError(CodeMissingPermission,
			"updatePermissions requires a permission or lifetime change", map[string]any{})
	}
	if hasTTL && request.TTLMinutes != nil {
		minutes, ok := safeIntegerNumber(*request.TTLMinutes)
		if !ok || minutes <= 0 || minutes > MaxShareTTLMinutes {
			return SharePermissions{}, gateway.NewRemoteError(CodeInvalidTTL, "ttlMinutes is outside the allowed range", map[string]any{})
		}
	}
	current, ok := o.deps.OwnerShares.Get(request.ShareID)
	if !ok {
		return SharePermissions{}, gateway.NewRemoteError(CodeShareNotFound, "share "+request.ShareID+" is not published",
			map[string]any{"shareId": request.ShareID})
	}
	shareID := request.ShareID
	nextMode := current.SessionMode
	if request.SessionMode != nil && *request.SessionMode == string(SessionModeWrite) {
		nextMode = SessionModeWrite
	} else if request.SessionMode != nil {
		nextMode = SessionModeView
	}
	nextAllowsFork := current.AllowsFork
	if request.AllowsFork != nil {
		nextAllowsFork = *request.AllowsFork
	}
	nextExpiresAt := current.ExpiresAt
	if hasTTL {
		nextExpiresAt = nil
		if request.TTLMinutes != nil {
			minutes, _ := safeIntegerNumber(*request.TTLMinutes)
			expires := isoFromMillis(float64(time.Now().Add(time.Duration(minutes) * time.Minute).UnixMilli()))
			nextExpiresAt = &expires
		}
	}
	changed := nextMode != current.SessionMode || nextAllowsFork != current.AllowsFork || !sameOptionalString(nextExpiresAt, current.ExpiresAt)
	if !changed {
		// A share that already names this state may still have no usable layer.
		for _, sessionID := range current.SessionIDs {
			if !o.deps.SourceConfined(shareID, sessionID) {
				if err := o.deps.ApplySourceAccess(ctx, current, sessionID, "mode"); err != nil {
					return SharePermissions{}, err
				}
			}
		}
		return SharePermissions{ShareID: shareID, SessionMode: string(current.SessionMode),
			AllowsFork: current.AllowsFork, ExpiresAt: current.ExpiresAt}, nil
	}
	next := current
	next.SessionMode = nextMode
	next.AllowsFork = nextAllowsFork
	next.ExpiresAt = nextExpiresAt
	next.Revision = current.Revision + 1
	o.deps.OwnerShares.Set(shareID, next)
	o.deps.AccessChanged()
	if current.SessionMode == SessionModeWrite && nextMode != SessionModeWrite {
		o.deps.ViewerRead.CancelPendingCalls(shareID)
	}
	if err := o.deps.PersistOwnerState(); err != nil {
		o.deps.OwnerShares.Set(shareID, current)
		return SharePermissions{}, ownerStateUnavailable(err)
	}
	// The Relay is the authority for both values, so the share is re-registered.
	o.deps.Tunnel.Send(liveshareprotocol.TunnelWorkerCommand{Type: "remove-share", ShareID: shareID})
	o.deps.Tunnel.Send(liveshareprotocol.TunnelWorkerCommand{Type: "add-share",
		Share: o.deps.Tunnel.ShareSpec(next, o.deps.StoredCredential())})
	o.deps.Tunnel.ScheduleShareExpiry(next)
	if !nextAllowsFork {
		if err := o.deps.Forks.RevokeShare(ctx, shareID, isoFromMillis(float64(time.Now().UnixMilli()))); err != nil {
			return SharePermissions{}, err
		}
		o.deps.AccessChanged()
	}
	for _, sessionID := range next.SessionIDs {
		if err := o.deps.ApplySourceAccess(ctx, next, sessionID, "mode"); err != nil {
			return SharePermissions{}, err
		}
	}
	return SharePermissions{ShareID: shareID, SessionMode: string(next.SessionMode), AllowsFork: next.AllowsFork,
		ExpiresAt: next.ExpiresAt}, nil
}

// SetCapabilities replaces one share's exposed plugin endpoints.
func (o *ownerShareOperations) SetCapabilities(ctx context.Context, request SetShareCapabilitiesRequest) (ShareCapabilities, error) {
	if err := o.assertOwnerStateFree(); err != nil {
		return ShareCapabilities{}, err
	}
	if request.ShareID == "" {
		return ShareCapabilities{}, gateway.NewRemoteError(CodeMissingShareID, "setCapabilities requires a shareId", map[string]any{})
	}
	current, ok := o.deps.OwnerShares.Get(request.ShareID)
	if !ok {
		return ShareCapabilities{}, gateway.NewRemoteError(CodeShareNotFound, "share "+request.ShareID+" is not published",
			map[string]any{"shareId": request.ShareID})
	}
	selection := current.ViewerPlugins
	if request.ViewerPlugins != nil {
		accepted := ReadViewerPluginPolicies(o.deps.OfferedCapabilities(), *request.ViewerPlugins)
		if !accepted.OK {
			switch accepted.Refusal.Code {
			case "unknown-plugin":
				return ShareCapabilities{}, gateway.NewRemoteError(CodeUnknownPlugin,
					"no installed plugin offers viewer methods under "+accepted.Refusal.Plugin,
					map[string]any{"plugin": accepted.Refusal.Plugin})
			case "endpoint-not-offered":
				return ShareCapabilities{}, gateway.NewRemoteError(CodeEndpointNotOffered,
					accepted.Refusal.Plugin+" does not offer "+accepted.Refusal.Endpoint,
					map[string]any{"plugin": accepted.Refusal.Plugin, "endpoint": accepted.Refusal.Endpoint})
			}
			return ShareCapabilities{}, gateway.NewRemoteError(CodeInvalidCapabilities,
				"viewerPlugins is not a plugin policy list", map[string]any{})
		}
		selection = accepted.Selection
	}
	var access ViewerPluginAccess
	switch {
	case request.ViewerPluginAccess != nil:
		access = *request.ViewerPluginAccess
		if access != ViewerPluginAccessAll && access != ViewerPluginAccessNone && access != ViewerPluginAccessCustom {
			return ShareCapabilities{}, gateway.NewRemoteError(CodeInvalidCapabilities,
				"viewerPluginAccess must be all, none, or custom", map[string]any{})
		}
	case request.ViewerPlugins != nil:
		if len(selection) > 0 {
			access = ViewerPluginAccessCustom
		} else {
			access = ViewerPluginAccessNone
		}
	case current.ViewerPluginAccess != nil:
		access = *current.ViewerPluginAccess
	case len(current.ViewerPlugins) > 0:
		access = ViewerPluginAccessCustom
	default:
		access = ViewerPluginAccessNone
	}
	// Only the custom switch follows per-plugin policies; all/none override and
	// clear them.
	effective := []ViewerPluginPolicy{}
	if access == ViewerPluginAccessCustom {
		effective = selection
	}
	next := current
	next.ViewerPlugins = effective
	next.ViewerPluginAccess = &access
	next.Revision = current.Revision + 1
	o.deps.OwnerShares.Set(request.ShareID, next)
	if err := o.deps.PersistOwnerState(); err != nil {
		o.deps.OwnerShares.Set(request.ShareID, current)
		return ShareCapabilities{}, ownerStateUnavailable(err)
	}
	o.deps.AccessChanged()
	return ShareCapabilities{ShareID: request.ShareID, ViewerPluginAccess: access, ViewerPlugins: next.ViewerPlugins}, nil
}

// Capabilities reads the installed-plugin catalog.
func (o *ownerShareOperations) Capabilities() ShareCapabilityOffers {
	return ShareCapabilityOffers{Capabilities: o.deps.OfferedCapabilities()}
}

// Relay reads the address the owner saved.
func (o *ownerShareOperations) Relay() OwnerRelayState { return o.deps.RelayState() }

// SetRelay chooses the Liveshare server address later shares publish to.
func (o *ownerShareOperations) SetRelay(ctx context.Context, request SetRelayRequest) (OwnerRelayState, error) {
	if err := o.assertOwnerStateFree(); err != nil {
		return OwnerRelayState{}, err
	}
	previous := o.deps.EffectiveRelay()
	if request.RelayURL == nil || strings.TrimSpace(*request.RelayURL) == "" {
		o.deps.SelectRelayAddress(nil)
	} else {
		normalized, err := NormalizeRelayURL(strings.TrimSpace(*request.RelayURL))
		if err != nil {
			return OwnerRelayState{}, gateway.NewRemoteError(CodeInvalidRelayURL, "relayUrl is not a usable base URL", map[string]any{})
		}
		o.deps.SelectRelayAddress(&normalized)
	}
	if !sameOptionalString(o.deps.EffectiveRelay(), previous) {
		o.deps.BumpRelayRevision()
	}
	if err := o.deps.PersistOwnerState(); err != nil {
		return OwnerRelayState{}, ownerStateUnavailable(err)
	}
	return o.deps.RelayState(), nil
}

// Identity reports this host's owner identity for one Relay address.
func (o *ownerShareOperations) Identity(ctx context.Context, request OwnerIdentityRequest) (OwnerIdentityStatus, error) {
	var relay *string
	if request.Relay != nil && *request.Relay != "" {
		relay = request.Relay
	} else {
		relay = o.deps.EffectiveRelay()
	}
	if relay == nil {
		return OwnerIdentityStatus{}, gateway.NewRemoteError(CodeRelayURLRequired,
			"no Liveshare server address is saved; save one in the Share dialog first", map[string]any{})
	}
	if !isRelayAddress(*relay) {
		return OwnerIdentityStatus{}, gateway.NewRemoteError(CodeInvalidRelay,
			*relay+" is not a usable Relay address", map[string]any{"relay": *relay})
	}
	credential := o.deps.StoredCredential()
	status := o.deps.Tunnel.OwnerIdentityStatus(*relay, OwnerIdentityOptions{}, credential)
	// Support is per address, so an address this host has not probed yet is
	// probed now rather than borrowing another address's answer.
	facts := o.deps.Tunnel.FactsFor(*relay)
	if !o.deps.OwnerStateHeld() && (facts.SupportsCredentials == nil || status.State != OwnerIdentityVerified) {
		_ = o.deps.Tunnel.ProbeRelayCredentialSupport(ctx, *relay)
	}
	return o.deps.Tunnel.OwnerIdentityStatus(*relay, OwnerIdentityOptions{}, credential), nil
}

// Audit reads the Relay's durable audit trail for one share.
func (o *ownerShareOperations) Audit(ctx context.Context, request ShareAuditRequest) (ShareAudit, error) {
	if err := o.assertOwnerStateFree(); err != nil {
		return ShareAudit{}, err
	}
	share, ok := o.deps.OwnerShares.Get(request.ShareID)
	if !ok {
		return ShareAudit{}, gateway.NewRemoteError(CodeShareNotFound, "share "+request.ShareID+" is not published",
			map[string]any{"shareId": request.ShareID})
	}
	response := relayReadThroughShare(ctx, share, "__liveshare/audit", o.deps.RelayFetch)
	var audit *ShareAudit
	if response.OK {
		audit = readShareAudit(response.Text)
	}
	if audit != nil {
		return *audit, nil
	}
	details := map[string]any{"relay": share.Relay, "status": response.Status, "contentType": response.ContentType}
	if response.Text != "" {
		details["body"] = response.Text
	}
	return ShareAudit{}, gateway.NewRemoteError(CodeAuditUnavailable, "audit is unavailable for "+share.Relay, details)
}

// TestRelay checks that the effective Relay answers at all.
func (o *ownerShareOperations) TestRelay(ctx context.Context) RelayConnectivityView {
	if err := o.assertOwnerStateFree(); err != nil {
		return RelayConnectivityView{Blocking: true, Error: stringPointer(err.Error())}
	}
	o.deps.Tunnel.FlushPendingRemovals()
	relay := o.deps.EffectiveRelay()
	if relay == nil {
		return RelayConnectivityView{OK: false, HTTPReachable: false, Blocking: true,
			Error: stringPointer("no Liveshare server address is saved")}
	}
	normalized, err := NormalizeRelayURL(*relay)
	if err != nil {
		return RelayConnectivityView{OK: false, HTTPReachable: false, Blocking: true,
			Error: stringPointer("no Liveshare server address is saved")}
	}
	return o.deps.Tunnel.ProbeRelayConnectivity(ctx, normalized)
}

// TestPublish checks the stored registration for this Session and Relay, or
// probes a new registration if none is held.
func (o *ownerShareOperations) TestPublish(ctx context.Context, request TestPublishRequest) (RelayPublishView, error) {
	if err := o.assertOwnerStateFree(); err != nil {
		return RelayPublishView{}, err
	}
	if request.SessionID == "" {
		return RelayPublishView{}, gateway.NewRemoteError(CodeMissingSessionID, "testPublish requires a sessionId", map[string]any{})
	}
	relayAddress := o.deps.EffectiveRelay()
	if relayAddress == nil {
		return RelayPublishView{OK: false, Blocking: true, Error: stringPointer("no Liveshare server address is saved")}, nil
	}
	relay, err := NormalizeRelayURL(*relayAddress)
	if err != nil {
		return RelayPublishView{OK: false, Blocking: true, Error: stringPointer("no Liveshare server address is saved")}, nil
	}
	credential := o.deps.StoredCredential()
	if o.deps.Tunnel.CredentialForRelay(relay, credential) == nil {
		return RelayPublishView{OK: false, Blocking: true,
			Error: stringPointer(relay + ": no verified owner credential is stored for this address")}, nil
	}
	gatewayToken := base64urlRandom(32)
	for _, candidate := range o.deps.OwnerShares.Values() {
		if candidate.Relay == relay && PrimarySessionIDOf(candidate) == request.SessionID {
			gatewayToken = candidate.GatewayToken
			break
		}
	}
	spec := o.deps.Tunnel.ShareSpec(OwnerShare{
		// The check reads the session, access mode, gateway token, and
		// credential; the id is unused.
		ShareID: "", SessionIDs: []string{request.SessionID}, SessionTitle: request.SessionID,
		AccessMode: "open", Relay: relay, GatewayToken: gatewayToken,
		AllowedSubjectIDs: []string{}, AllowsFork: false, SessionMode: SessionModeView,
	}, credential)
	return o.deps.Tunnel.ProbeRelayPublish(ctx, relay, spec), nil
}

// --- helpers ---

// isExpiredShare reports whether one share's deadline passed (host/fork-policy.ts
// `isExpired`).
func isExpiredShare(expiresAt *string, now time.Time) bool {
	if expiresAt == nil {
		return false
	}
	parsed, err := parseDateValue(*expiresAt)
	if err != nil {
		return false
	}
	return !parsed.After(now)
}

// safeIntegerNumber is Number.isSafeInteger for one decoded JSON number.
func safeIntegerNumber(value float64) (int, bool) {
	if math.IsNaN(value) || math.IsInf(value, 0) || value != math.Trunc(value) || math.Abs(value) > 1<<53-1 {
		return 0, false
	}
	return int(value), true
}

func uniqueStrings(values []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, value := range values {
		if seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

func containsEmpty(values []string) bool {
	for _, value := range values {
		if value == "" {
			return true
		}
	}
	return false
}

func containsString(values []string, candidate string) bool {
	for _, value := range values {
		if value == candidate {
			return true
		}
	}
	return false
}

func sameOptionalString(left, right *string) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

func stringPointer(value string) *string { return &value }

// sameOwnerShare reports whether two records carry the same stored values (DSH
// compares object identity; Go compares the values the record holds).
func sameOwnerShare(left, right OwnerShare) bool {
	return reflect.DeepEqual(left, right)
}

// sortStrings sorts one string slice in place.
func sortStrings(values []string) {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}
