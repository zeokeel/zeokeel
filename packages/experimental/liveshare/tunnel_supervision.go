// Port of DSH packages/experimental/liveshare/src/host/tunnel-supervision.ts.
//
// Worker supervision for one owner host: registration replay, heartbeats,
// expiry timers, and rows owed. The gateway worker carries every share this
// host publishes, so this module owns its lifetime: the commands sent over the
// worker channel, the settlements that resolve a pending registration, the
// timers that re-register or remove a share, and the credential state each
// registration presents.

package liveshare

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	sessionstore "github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/experimental/liveshare-protocol"
	sessiontitle "github.com/zeokeel/zeokeel/packages/session/session-title"
)

// maxExpiryTimer is the longest wait one timer may take.
const maxExpiryTimer = time.Duration(1<<31-1) * time.Millisecond

// pendingRemovalRetry is how long one stopped share's Relay deletion waits
// before this host tries it again.
const pendingRemovalRetry = 30 * time.Second

// pendingRemovalMaxWait is the longest wait between two attempts.
const pendingRemovalMaxWait = 30 * time.Minute

// registrationCheckTimeout is the longest wait for the Relay's answer to one
// registration check.
const registrationCheckTimeout = 5 * time.Second

// registrationCheckAnswer is one registration check's verdict.
type registrationCheckAnswer struct {
	kind   string // "accepted", "refused", "failed"
	code   string
	detail string
}

// credentialRefusalCodes are the check's stable codes for a missing or
// unacceptable owner credential.
var credentialRefusalCodes = []string{"owner credential required", "owner credential invalid"}

// gatewayRefusalCode is the check's stable code for a gateway token that does
// not match the share the Relay holds.
const gatewayRefusalCode = "gateway authentication required"

// refusalText is what a refused registration check tells the owner.
func refusalText(code string) string {
	for _, candidate := range credentialRefusalCodes {
		if code == candidate {
			return "this address did not accept this host's owner credential (relay refused registration code=" + code + ")"
		}
	}
	if code == gatewayRefusalCode {
		return "this share's registration token does not match the one the Relay holds (relay refused registration code=" + code + ")"
	}
	return "the Relay refused this registration (relay refused registration code=" + code + ")"
}

// pendingShare is one registration this host is waiting to settle.
type pendingShare struct {
	waiter chan ShareWaitResult
	timer  *time.Timer
}

// TunnelSupervisionDeps is owner state, credential, and worker channels one
// host's registration and timers read.
type TunnelSupervisionDeps struct {
	// Ctx is the host context, read for the optional title services.
	Ctx cordis.Context
	// RelayFetch is the Relay transport owned by this share host.
	RelayFetch RelayFetch
	// OwnerShares are the shares this host publishes.
	OwnerShares *OrderedMap[OwnerShare]
	// PendingRemovals are the Relay rows this host stopped but has not deleted.
	PendingRemovals *OrderedMap[PendingRelayRemoval]
	// InstanceID is this owner instance's id, carried by every registration.
	InstanceID string
	// AllowedSubjectIDs are the subjects this deployment admits to every share.
	AllowedSubjectIDs []string
	// OwnerProviderID and OwnerTenantID are the owner identity fields every
	// registration carries.
	OwnerProviderID *string
	OwnerTenantID   *string
	// OwnerIdentity is this host's own identity, used when a credential carries
	// no name.
	OwnerIdentity *liveshareprotocol.IdentityActor
	// Relay reads and adopts the Relay's authority over one share.
	Relay RelayAuthority
	// ViewerRead is the viewer reader, answered for forwarded requests.
	ViewerRead func() ViewerReadService
	// AccessChanged tells remote access that reader answers may have changed.
	AccessChanged func()
	// CancelShareTurn stops the turn that admitted share-viewer input.
	CancelShareTurn func(shareID string)
	// ReconcileSourceAccess reconciles one Session's sandbox.
	ReconcileSourceAccess func(sessionID string)
	// CancelChildTurns stops child work whose grant is narrowed or removed.
	CancelChildTurns func(shareID string, viewer *liveshareprotocol.ShareRpcActor)
	// Disposed reports whether this host has been disposed.
	Disposed func() bool
	// OwnerCredentialFile is the credential file, written when a Relay reports a
	// horizon.
	OwnerCredentialFile string
	// StoredCredential is the credential this host holds now.
	StoredCredential func() *StoredOwnerCredential
	// SetStoredCredential replaces the credential this host holds.
	SetStoredCredential func(*StoredOwnerCredential)
	// PersistOwnerState persists this host's owner state.
	PersistOwnerState func() error
	// Logger receives diagnostics.
	Logger Logger
}

// TunnelSupervisor is one host's worker supervision.
type TunnelSupervisor struct {
	deps   TunnelSupervisionDeps
	logger Logger
	fetch  RelayFetch

	mu                sync.Mutex
	pending           map[string]*pendingShare
	forwardedRequests map[string]context.CancelFunc
	forwardedTasks    sync.WaitGroup
	expiryTimers      map[string]*time.Timer
	worker            *TunnelWorker
	pendingRemoval    *time.Timer
	pendingRemovalGap time.Duration
	relayFacts        map[string]*RelayFacts
	stopping          bool
}

// NewTunnelSupervision builds the worker supervisor for one owner host.
func NewTunnelSupervision(deps TunnelSupervisionDeps) *TunnelSupervisor {
	fetch := deps.RelayFetch
	if fetch == nil {
		fetch = RelayFetchDefault
	}
	logger := deps.Logger
	if logger == nil {
		logger = slogWorkerLogger{logger: slog.Default()}
	}
	return &TunnelSupervisor{deps: deps, logger: logger, fetch: fetch, pending: map[string]*pendingShare{},
		forwardedRequests: map[string]context.CancelFunc{}, expiryTimers: map[string]*time.Timer{},
		pendingRemovalGap: pendingRemovalRetry, relayFacts: map[string]*RelayFacts{}}
}

// lock serialises the supervisor's mutable state.
func (t *TunnelSupervisor) lock()   { t.mu.Lock() }
func (t *TunnelSupervisor) unlock() { t.mu.Unlock() }

// settle applies one worker event.
func (t *TunnelSupervisor) settle(event liveshareprotocol.TunnelWorkerEvent) {
	switch event.Type {
	case "share-access-state":
		if event.State != nil {
			t.deps.Relay.ApplyRelayAccess(event.ShareID, event.State)
		}
		return
	case "share-rpc-cancel":
		t.lock()
		cancel := t.forwardedRequests[event.Token]
		t.unlock()
		if cancel != nil {
			cancel()
		}
		return
	case "share-rpc-request":
		request, ok := ParseViewerRequest(event.Body)
		if !ok {
			t.Send(liveshareprotocol.TunnelWorkerCommand{Type: "share-rpc-response", Token: event.Token, ID: event.ID,
				ShareID: event.ShareID, Status: 400, Body: map[string]any{"error": "invalid viewer request"}, HasBody: true})
			return
		}
		ctx, cancel := context.WithCancel(context.Background())
		t.lock()
		t.forwardedRequests[event.Token] = cancel
		t.forwardedTasks.Add(1)
		t.unlock()
		go func() {
			defer t.forwardedTasks.Done()
			answer, err := t.deps.ViewerRead().Answer(ctx, event.ShareID, request, event.Actor)
			if ctx.Err() != nil {
				cancel()
				t.lock()
				delete(t.forwardedRequests, event.Token)
				t.unlock()
				return
			}
			if err != nil {
				t.logger.Error("[liveshare] viewer read failed share=" + event.ShareID + ": " + err.Error())
				t.Send(liveshareprotocol.TunnelWorkerCommand{Type: "share-rpc-response", Token: event.Token, ID: event.ID,
					ShareID: event.ShareID, Status: 500, Body: map[string]any{"error": "viewer-read-failed"}, HasBody: true})
			} else {
				t.Send(liveshareprotocol.TunnelWorkerCommand{Type: "share-rpc-response", Token: event.Token, ID: event.ID,
					ShareID: event.ShareID, Status: answer.Status, Body: answer.Body, HasBody: true})
			}
			cancel()
			t.lock()
			delete(t.forwardedRequests, event.Token)
			t.unlock()
		}()
		return
	}
	if event.Type == "share-connected" {
		t.deps.Relay.ForgetRelayAccess(event.ShareID)
		if share, ok := t.deps.OwnerShares.Get(event.ShareID); ok {
			share.Online = true
			share.ReconnectStopped = false
			t.deps.OwnerShares.Set(event.ShareID, share)
		}
		t.FlushPendingRemovals()
	} else if event.Type == "share-error" || event.Type == "share-closed" {
		t.deps.Relay.InvalidateRelayAccess(event.ShareID, nil)
		if share, ok := t.deps.OwnerShares.Get(event.ShareID); ok {
			share.Online = false
			if event.Type == "share-error" && event.ReconnectStopped {
				share.ReconnectStopped = true
			} else {
				share.ReconnectStopped = false
			}
			t.deps.OwnerShares.Set(event.ShareID, share)
		}
		if event.Type == "share-error" {
			t.logger.Warn("[liveshare] share offline share=" + event.ShareID + " reason=" + event.Message)
		}
	}
	if event.Type != "share-connected" && event.Type != "share-error" {
		return
	}
	t.lock()
	entry := t.pending[event.ShareID]
	if entry != nil {
		delete(t.pending, event.ShareID)
		entry.timer.Stop()
	}
	t.unlock()
	if entry == nil {
		return
	}
	result := ShareWaitResult{OK: event.Type == "share-connected"}
	if event.Type != "share-connected" && event.Message != "" {
		message := event.Message
		result.Error = &message
	}
	entry.waiter <- result
}

// ensureWorker returns the running worker, starting it on first use.
func (t *TunnelSupervisor) ensureWorker() *TunnelWorker {
	t.lock()
	defer t.unlock()
	if t.worker != nil {
		return t.worker
	}
	worker := NewTunnelWorker(TunnelWorkerOptions{Command: GatewayWorkerCommand(""), Logger: t.logger})
	worker.OnEvent(t.settle)
	worker.Start()
	t.worker = worker
	return worker
}

// Send queues one command to the worker.
func (t *TunnelSupervisor) Send(command liveshareprotocol.TunnelWorkerCommand) {
	if command.Type == "remove-share" {
		t.deps.Relay.InvalidateRelayAccess(command.ShareID, nil)
	}
	worker := t.ensureWorker()
	worker.Send(command)
	if command.Type == "add-share" && command.Share != nil {
		if share, ok := t.deps.OwnerShares.Get(command.Share.ShareID); ok {
			share.ReconnectStopped = false
			t.deps.OwnerShares.Set(share.ShareID, share)
		}
	}
}

// WaitForShare waits for one registration to settle.
func (t *TunnelSupervisor) WaitForShare(shareID string, timeout time.Duration) ShareWaitResult {
	waiter := make(chan ShareWaitResult, 1)
	entry := &pendingShare{waiter: waiter}
	entry.timer = time.AfterFunc(timeout, func() {
		t.lock()
		current := t.pending[shareID]
		if current == entry {
			delete(t.pending, shareID)
		}
		t.unlock()
		if current == entry {
			errorText := "gateway-timeout"
			waiter <- ShareWaitResult{Error: &errorText}
		}
	})
	t.lock()
	if previous := t.pending[shareID]; previous != nil {
		previous.timer.Stop()
	}
	t.pending[shareID] = entry
	t.unlock()
	return <-waiter
}

// ScheduleShareExpiry arms the cancellation that stops a share's running turn
// the moment the share expires.
func (t *TunnelSupervisor) ScheduleShareExpiry(share OwnerShare) {
	t.lock()
	if armed := t.expiryTimers[share.ShareID]; armed != nil {
		armed.Stop()
	}
	delete(t.expiryTimers, share.ShareID)
	t.unlock()
	if share.ExpiresAt == nil {
		return
	}
	deadline, ok := parseDateMillis(*share.ExpiresAt)
	if !ok {
		return
	}
	t.armShareExpiry(share.ShareID, share.SessionIDs, time.Until(time.UnixMilli(deadline)))
}

// armShareExpiry waits for one deadline, re-armed when the deadline is further
// away than a single timer may wait.
func (t *TunnelSupervisor) armShareExpiry(shareID string, sessionIDs []string, delay time.Duration) {
	wait := delay
	if wait < 0 {
		wait = 0
	}
	if wait > maxExpiryTimer {
		wait = maxExpiryTimer
	}
	timer := time.AfterFunc(wait, func() {
		t.lock()
		delete(t.expiryTimers, shareID)
		t.unlock()
		share, ok := t.deps.OwnerShares.Get(shareID)
		if ok && share.ExpiresAt != nil {
			if deadline, parsed := parseDateMillis(*share.ExpiresAt); parsed && deadline > time.Now().UnixMilli() {
				t.armShareExpiry(shareID, sessionIDs, time.Until(time.UnixMilli(deadline)))
				return
			}
		}
		t.deps.CancelShareTurn(shareID)
		t.deps.CancelChildTurns(shareID, nil)
		t.deps.ViewerRead().CloseShare(shareID)
		sessions := sessionIDs
		if ok {
			sessions = share.SessionIDs
		}
		for _, sessionID := range sessions {
			t.deps.ReconcileSourceAccess(sessionID)
		}
		t.deps.AccessChanged()
	})
	t.lock()
	t.expiryTimers[shareID] = timer
	t.unlock()
}

// ClearShareExpiry disarms the deadline of a share that is no longer published.
func (t *TunnelSupervisor) ClearShareExpiry(shareID string) {
	t.lock()
	armed := t.expiryTimers[shareID]
	delete(t.expiryTimers, shareID)
	t.unlock()
	if armed != nil {
		armed.Stop()
	}
}

// DeleteRelayRow deletes one share's row from the Relay that carries it.
func (t *TunnelSupervisor) DeleteRelayRow(ctx context.Context, relay, shareID, gatewayToken string) bool {
	requestCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodDelete,
		relay+"/__liveshare/share?shareId="+formURLEncode(shareID), nil)
	if err != nil {
		return false
	}
	request.Header.Set("authorization", "Bearer "+gatewayToken)
	response, err := t.fetch(requestCtx, request)
	if err != nil {
		// An unreachable Relay is the ordinary offline case, and the owner's
		// stop already took effect.
		return false
	}
	defer response.Body.Close()
	return response.StatusCode >= 200 && response.StatusCode <= 299 || response.StatusCode == http.StatusNotFound
}

// FlushPendingRemovals deletes the Relay rows this host still owes.
func (t *TunnelSupervisor) FlushPendingRemovals() {
	if t.deps.PendingRemovals.Len() == 0 {
		return
	}
	delivered := false
	for _, entry := range t.deps.PendingRemovals.Values() {
		if t.DeleteRelayRow(context.Background(), entry.Relay, entry.ShareID, entry.GatewayToken) {
			t.deps.PendingRemovals.Delete(entry.ShareID)
			delivered = true
		}
	}
	if delivered {
		t.lock()
		t.pendingRemovalGap = pendingRemovalRetry
		t.unlock()
		if err := t.deps.PersistOwnerState(); err != nil {
			// The rows are gone from this host; the file still names them until
			// its next write succeeds.
			t.logger.Warn("[liveshare] owner state was not rewritten after a Relay row deletion: " + err.Error())
		}
	}
	t.ArmPendingRemovalRetry()
}

// ArmPendingRemovalRetry arms the next attempt for the rows still owed, or
// disarms when none are left.
func (t *TunnelSupervisor) ArmPendingRemovalRetry() {
	t.lock()
	if t.pendingRemoval != nil {
		t.pendingRemoval.Stop()
		t.pendingRemoval = nil
	}
	if t.deps.PendingRemovals.Len() == 0 || t.deps.Disposed() {
		t.unlock()
		return
	}
	wait := t.pendingRemovalGap
	t.pendingRemovalGap = t.pendingRemovalGap * 2
	if t.pendingRemovalGap > pendingRemovalMaxWait {
		t.pendingRemovalGap = pendingRemovalMaxWait
	}
	t.pendingRemoval = time.AfterFunc(wait, func() {
		t.lock()
		t.pendingRemoval = nil
		t.unlock()
		t.FlushPendingRemovals()
	})
	t.unlock()
}

// ReconcileShareTitles refreshes every share's recorded title from the
// Session's own title fold.
func (t *TunnelSupervisor) ReconcileShareTitles(ctx context.Context) error {
	sessions, hasSessions := t.deps.Ctx.Get(sessionstore.Key)
	titles, hasTitles := t.deps.Ctx.Get(sessiontitle.Key)
	if !hasSessions || !hasTitles || sessions == nil || titles == nil {
		return nil
	}
	for _, share := range t.deps.OwnerShares.Values() {
		session, ok := sessions.Get(sessionstore.SessionID(primarySessionID(share)))
		if !ok || session == nil {
			continue
		}
		snapshot := titles.Get(session)
		if snapshot == nil {
			continue
		}
		title, changed := RefreshedShareTitle(share.SessionTitle, snapshot.Title)
		if !changed {
			continue
		}
		share.SessionTitle = title
		share.Revision++
		t.deps.OwnerShares.Set(share.ShareID, share)
		// The worker ignores an add for a share it already carries, so the
		// renamed title only reaches the Relay after the old registration is
		// dropped.
		t.Send(liveshareprotocol.TunnelWorkerCommand{Type: "remove-share", ShareID: share.ShareID})
		t.Send(liveshareprotocol.TunnelWorkerCommand{Type: "add-share", Share: t.ShareSpec(share, t.deps.StoredCredential())})
		if err := t.deps.PersistOwnerState(); err != nil {
			return err
		}
	}
	return nil
}

// RefreshedShareTitle is the title one share should adopt after reading its
// Session.
func RefreshedShareTitle(recorded string, current any) (string, bool) {
	value, ok := current.(string)
	if !ok || value == "" || value == recorded {
		return "", false
	}
	return value, true
}

// OwnerPlatform maps a runtime platform onto the wire enum.
func OwnerPlatform(platform string) (string, bool) {
	switch platform {
	case "darwin":
		return "macos", true
	case "windows":
		return "windows", true
	case "linux":
		return "linux", true
	default:
		return "", false
	}
}

// ShareSpec builds the worker's registration for one owner share.
func (t *TunnelSupervisor) ShareSpec(share OwnerShare, credential *StoredOwnerCredential) *liveshareprotocol.TunnelShareSpec {
	spec := &liveshareprotocol.TunnelShareSpec{
		ShareID: share.ShareID, SessionID: primarySessionID(share), SessionTitle: share.SessionTitle,
		Relay: share.Relay, GatewayToken: share.GatewayToken,
		AllowedSubjectIDs: uniqueStrings(append(append([]string{}, t.deps.AllowedSubjectIDs...), share.AllowedSubjectIDs...)),
	}
	spec.AccessMode = share.AccessMode
	spec.ExpiresAt = share.ExpiresAt
	allowsFork := share.AllowsFork
	mode := string(share.SessionMode)
	spec.AllowsFork = &allowsFork
	spec.SessionMode = &mode
	if ownerCredential := t.registrableCredentialForRelay(share.Relay, credential); ownerCredential != nil {
		spec.OwnerCredential = ownerCredential
	}
	spec.OwnerProviderID = t.deps.OwnerProviderID
	spec.OwnerTenantID = t.deps.OwnerTenantID
	spec.OwnerDisplayName = t.readerFacingOwnerName(share.Relay, credential)
	version := PackageVersion
	spec.DshVersion = &version
	if platform, ok := OwnerPlatform(runtime.GOOS); ok {
		spec.Platform = &platform
	}
	instanceID := t.deps.InstanceID
	if instanceID != "" {
		spec.OwnerInstanceID = &instanceID
	}
	return spec
}

// readerFacingOwnerName is the name a reader sees beside one share.
func (t *TunnelSupervisor) readerFacingOwnerName(relay string, credential *StoredOwnerCredential) string {
	status := t.OwnerIdentityStatus(relay, OwnerIdentityOptions{}, credential)
	if status.DisplayName != nil && *status.DisplayName != "" {
		return *status.DisplayName
	}
	if status.SubjectID != nil && *status.SubjectID != "" {
		return IdentitySubjectLabel(*status.SubjectID)
	}
	parsed, err := url.Parse(normalizeRelayOrSelf(relay))
	if err != nil {
		return ""
	}
	return parsed.Host
}

// RegistrableCredentialForRelay is the credential a registration for one share
// this host already holds presents.
func (t *TunnelSupervisor) RegistrableCredentialForRelay(relay string, credential *StoredOwnerCredential) *string {
	return t.registrableCredentialForRelay(relay, credential)
}

func (t *TunnelSupervisor) registrableCredentialForRelay(relay string, credential *StoredOwnerCredential) *string {
	normalized := normalizeRelayOrSelf(relay)
	if credential == nil || credential.Relay != normalized {
		return nil
	}
	value := credential.Credential
	return &value
}

// CredentialForRelay is the credential currently usable for one Relay address.
func (t *TunnelSupervisor) CredentialForRelay(relay string, credential *StoredOwnerCredential) *string {
	normalized := normalizeRelayOrSelf(relay)
	if OwnerCredentialState(credential, normalized, time.Now()) != OwnerIdentityVerified {
		return nil
	}
	value := credential.Credential
	return &value
}

// ClaimableCredentialForRelay is the credential stored for one Relay address,
// whether or not this host still judges it unexpired.
func (t *TunnelSupervisor) ClaimableCredentialForRelay(relay string) *string {
	normalized := normalizeRelayOrSelf(relay)
	stored := t.deps.StoredCredential()
	if stored == nil || stored.Relay != normalized {
		return nil
	}
	value := stored.Credential
	return &value
}

// ReregisterOfflineShares registers this host's shares for one Relay address
// again when they are not connected.
func (t *TunnelSupervisor) ReregisterOfflineShares(relay string, credential StoredOwnerCredential) {
	for _, share := range t.deps.OwnerShares.Values() {
		if t.deps.Disposed() || share.Relay != relay || share.Online {
			continue
		}
		t.Send(liveshareprotocol.TunnelWorkerCommand{Type: "add-share", Share: t.ShareSpec(share, &credential)})
	}
}

// FactsFor reports the per-Relay facts this host has learned.
func (t *TunnelSupervisor) FactsFor(relay string) RelayFacts {
	normalized := normalizeRelayOrSelf(relay)
	t.lock()
	facts := t.relayFacts[normalized]
	if facts == nil {
		facts = &RelayFacts{}
		t.relayFacts[normalized] = facts
	}
	t.unlock()
	return *facts
}

// setClaim records one claim outcome this host learned for a Relay address.
func (t *TunnelSupervisor) setClaim(relay string, outcome *ClaimOutcome) {
	if outcome == nil {
		return
	}
	t.setFacts(relay, func(facts *RelayFacts) { facts.Claim = outcome })
}

// setFacts replaces one Relay's facts.
func (t *TunnelSupervisor) setFacts(relay string, mutate func(*RelayFacts)) {
	normalized := normalizeRelayOrSelf(relay)
	t.lock()
	facts := t.relayFacts[normalized]
	if facts == nil {
		facts = &RelayFacts{}
		t.relayFacts[normalized] = facts
	}
	mutate(facts)
	t.unlock()
}

// adoptReportedCredentialHorizon adopts the horizon one Relay reported for the
// credential a claim presented.
func (t *TunnelSupervisor) adoptReportedCredentialHorizon(relay, presented string, reported any) {
	expiresAt := ReportedOwnerCredentialExpiry(reported)
	current := t.deps.StoredCredential()
	if expiresAt == nil || current == nil || current.Relay != normalizeRelayOrSelf(relay) || current.Credential != presented {
		return
	}
	if (current.ExpiresAt == nil) != (expiresAt == nil) || (current.ExpiresAt != nil && *current.ExpiresAt != *expiresAt) {
		committed := *current
		committed.ExpiresAt = expiresAt
		if err := SaveOwnerCredential(t.deps.OwnerCredentialFile, committed); err != nil {
			// A record this host cannot rewrite keeps the horizon it already had.
			return
		}
		t.deps.SetStoredCredential(&committed)
	}
}

// ProbeRelayCredentialSupport asks the Relay whether it binds owner identity,
// and what horizon it grants the credential held.
func (t *TunnelSupervisor) ProbeRelayCredentialSupport(ctx context.Context, relay string) error {
	normalized := normalizeRelayOrSelf(relay)
	presented := t.ClaimableCredentialForRelay(normalized)
	requestCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, normalized+"/__liveshare/owner-credential", nil)
	if err != nil {
		return err
	}
	if presented != nil {
		request.Header.Set("x-liveshare-owner-credential", *presented)
	}
	response, err := t.fetch(requestCtx, request)
	if err != nil {
		// Unreachable stays unknown; the creation path still refuses without a
		// credential.
		return nil
	}
	defer response.Body.Close()
	if t.deps.Disposed() {
		return nil
	}
	if response.StatusCode < 200 || response.StatusCode > 299 {
		t.setFacts(normalized, func(facts *RelayFacts) { value := false; facts.SupportsCredentials = &value })
		return nil
	}
	var body map[string]any
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		return nil
	}
	if t.deps.Disposed() {
		return nil
	}
	supported, _ := body["supported"].(bool)
	t.setFacts(normalized, func(facts *RelayFacts) { value := supported; facts.SupportsCredentials = &value })
	if presented != nil {
		t.adoptReportedCredentialHorizon(normalized, *presented, body["ownerCredentialExpiresAt"])
	}
	return nil
}

// ClaimOwnedShares binds this host's existing shares to its verified identity.
func (t *TunnelSupervisor) ClaimOwnedShares(ctx context.Context, relay string, credential *string) (*ClaimOutcome, error) {
	outcome := &ClaimOutcome{}
	if credential == nil || t.deps.Disposed() {
		return outcome, nil
	}
	for _, share := range t.deps.OwnerShares.Values() {
		if t.deps.Disposed() {
			break
		}
		if normalizeRelayOrSelf(share.Relay) != relay {
			continue
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodPost,
			share.Relay+"/__liveshare/share/claim?shareId="+formURLEncode(share.ShareID), nil)
		if err != nil {
			continue
		}
		request.Header.Set("authorization", "Bearer "+share.GatewayToken)
		request.Header.Set("x-liveshare-owner-credential", *credential)
		response, err := t.fetch(ctx, request)
		if err != nil {
			continue
		}
		var body map[string]any
		if response.StatusCode >= 200 && response.StatusCode <= 299 {
			_ = json.NewDecoder(response.Body).Decode(&body)
		}
		response.Body.Close()
		if response.StatusCode < 200 || response.StatusCode > 299 {
			continue
		}
		if body != nil {
			t.adoptReportedCredentialHorizon(relay, *credential, body["ownerCredentialExpiresAt"])
			if claimed, _ := body["claimed"].(bool); claimed {
				outcome.Claimed++
			} else {
				outcome.Skipped++
			}
		}
	}
	return outcome, nil
}

// OwnerIdentityStatus reports one Relay address's owner identity state without
// exposing the credential itself.
func (t *TunnelSupervisor) OwnerIdentityStatus(relay string, options OwnerIdentityOptions, credential *StoredOwnerCredential) OwnerIdentityStatus {
	normalized := normalizeRelayOrSelf(relay)
	facts := t.FactsFor(normalized)
	var state OwnerIdentityState
	if facts.SupportsCredentials != nil && !*facts.SupportsCredentials {
		state = OwnerIdentityRelayUnsupported
	} else {
		state = OwnerCredentialState(credential, normalized, time.Now())
	}
	status := OwnerIdentityStatus{State: state, Relay: normalized}
	if credential != nil && credential.Relay == normalized {
		status.DisplayName = credential.DisplayName
		status.SubjectID = credential.SubjectID
		status.AvatarURL = credential.AvatarURL
		status.ExpiresAt = credential.ExpiresAt
	}
	status.Renewed = options.Renewed
	status.Claim = options.Claim
	if status.Claim == nil {
		status.Claim = facts.Claim
	}
	return status
}

// ProbeRelayConnectivity checks that one Relay answers at all.
func (t *TunnelSupervisor) ProbeRelayConnectivity(ctx context.Context, relay string) RelayConnectivityView {
	requestCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, relay, nil)
	if err != nil {
		message := relay + ": " + err.Error()
		return RelayConnectivityView{OK: false, HTTPReachable: false, Blocking: true, Error: &message}
	}
	response, err := t.fetch(requestCtx, request)
	if err != nil {
		message := relay + ": " + describeTransportFailure(err)
		return RelayConnectivityView{OK: false, HTTPReachable: false, Blocking: true, Error: &message}
	}
	response.Body.Close()
	return RelayConnectivityView{OK: true, HTTPReachable: true, Blocking: false}
}

// registrationCheck asks the Relay whether this host may publish one
// registration, without publishing it.
func (t *TunnelSupervisor) registrationCheck(ctx context.Context, relay string, spec *liveshareprotocol.TunnelShareSpec) registrationCheckAnswer {
	digest := sha256.Sum256([]byte(spec.GatewayToken))
	payload, _ := json.Marshal(map[string]any{"sessionId": spec.SessionID,
		"gatewayTokenDigest": base64.StdEncoding.EncodeToString(digest[:]), "accessMode": spec.AccessMode})
	requestCtx, cancel := context.WithTimeout(ctx, registrationCheckTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodPost, relay+"/__liveshare/owner-registration-check", strings.NewReader(string(payload)))
	if err != nil {
		return registrationCheckAnswer{kind: "failed", detail: err.Error()}
	}
	request.Header.Set("content-type", "application/json")
	if spec.OwnerCredential != nil && *spec.OwnerCredential != "" {
		request.Header.Set("x-liveshare-owner-credential", *spec.OwnerCredential)
	}
	response, err := t.fetch(requestCtx, request)
	if err != nil {
		return registrationCheckAnswer{kind: "failed", detail: describeTransportFailure(err)}
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return registrationCheckAnswer{kind: "failed", detail: "relay answered registration-check status=" + strconv.Itoa(response.StatusCode)}
	}
	var body map[string]any
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		return registrationCheckAnswer{kind: "failed", detail: "unrecognized registration-check response"}
	}
	if ok, _ := body["ok"].(bool); ok {
		return registrationCheckAnswer{kind: "accepted"}
	}
	if ok, present := body["ok"].(bool); present && !ok {
		if code, _ := body["code"].(string); code != "" {
			return registrationCheckAnswer{kind: "refused", code: code}
		}
	}
	return registrationCheckAnswer{kind: "failed", detail: "unrecognized registration-check response"}
}

// ProbeRelayPublish asks the Relay whether this host may publish one share,
// before registering it.
func (t *TunnelSupervisor) ProbeRelayPublish(ctx context.Context, relay string, spec *liveshareprotocol.TunnelShareSpec) RelayPublishView {
	answer := t.registrationCheck(ctx, relay, spec)
	switch answer.kind {
	case "accepted":
		return RelayPublishView{OK: true, Blocking: false}
	case "refused":
		message := relay + ": " + refusalText(answer.code)
		return RelayPublishView{OK: false, Blocking: true, Error: &message}
	default:
		message := relay + ": " + answer.detail
		return RelayPublishView{OK: false, Blocking: false, Error: &message}
	}
}

// Dispose stops the worker and releases every timer and pending registration.
func (t *TunnelSupervisor) Dispose(releaseViewer func()) error {
	t.lock()
	t.stopping = true
	var cancellations []context.CancelFunc
	for _, cancel := range t.forwardedRequests {
		cancellations = append(cancellations, cancel)
	}
	if t.pendingRemoval != nil {
		t.pendingRemoval.Stop()
		t.pendingRemoval = nil
	}
	var expiry []*time.Timer
	for _, timer := range t.expiryTimers {
		expiry = append(expiry, timer)
	}
	t.expiryTimers = map[string]*time.Timer{}
	entries := make([]*pendingShare, 0, len(t.pending))
	for _, entry := range t.pending {
		entries = append(entries, entry)
	}
	t.pending = map[string]*pendingShare{}
	worker := t.worker
	t.worker = nil
	t.unlock()
	for _, cancel := range cancellations {
		cancel()
	}
	if releaseViewer != nil {
		releaseViewer()
	}
	for _, timer := range expiry {
		timer.Stop()
	}
	for _, entry := range entries {
		entry.timer.Stop()
		errorText := "host disposed"
		entry.waiter <- ShareWaitResult{Error: &errorText}
	}
	if worker != nil {
		worker.Stop()
	}
	t.forwardedTasks.Wait()
	t.lock()
	t.forwardedRequests = map[string]context.CancelFunc{}
	t.unlock()
	return nil
}

// describeTransportFailure renders a failed Relay request as the owner-facing
// diagnosis, carrying the transport cause instead of a summary.
func describeTransportFailure(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// normalizeRelayOrSelf normalizes one address, returning the input unchanged
// when it is not a valid Relay URL (the callers only compare addresses).
func normalizeRelayOrSelf(relay string) string {
	if normalized, err := NormalizeRelayURL(relay); err == nil {
		return normalized
	}
	return relay
}

// primarySessionID reads the primary source Session of a share.
func primarySessionID(share OwnerShare) string {
	if len(share.SessionIDs) == 0 {
		return ""
	}
	return share.SessionIDs[0]
}

// parseDateMillis parses one ISO deadline as epoch milliseconds.
func parseDateMillis(value string) (int64, bool) {
	parsed, err := ParseISODate(value)
	if err != nil {
		return 0, false
	}
	return parsed.UnixMilli(), true
}

// ParseISODate parses DSH's ISO-8601 date shapes.
func ParseISODate(value string) (time.Time, error) {
	if parsed, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return parsed, nil
	}
	if parsed, err := time.Parse(time.RFC3339, value); err == nil {
		return parsed, nil
	}
	for _, layout := range []string{"2006-01-02T15:04:05.999999999", "2006-01-02T15:04:05", "2006-01-02"} {
		if parsed, err := time.ParseInLocation(layout, value, time.UTC); err == nil {
			return parsed, nil
		}
	}
	return time.Time{}, errors.New("liveshare: unparseable date " + value)
}

// serviceSessions and serviceSessionTitle are the optional services the title
// reconcile step reads.

// errSupervisorStopped is the answer a disposed supervisor gives.
var errSupervisorStopped = errors.New("liveshare: tunnel supervisor is stopped")

// fmtDiagnostic renders one diagnostic with its stable prefix.
func fmtDiagnostic(format string, args ...any) string {
	return "[liveshare] " + fmt.Sprintf(format, args...)
}
