// Port of DSH packages/experimental/liveshare/src/host/relay-authority.ts.
//
// The Relay's statement of one share's access, and the reads that adopt it. A
// share's ACL, tier, and expiry belong to the Relay once it states them, so this
// module holds the last state frame it reported, fences each read against the
// generation of the share it was for, and decides whether a viewer still holds
// the admission a frame describes.

package liveshare

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/packages/experimental/liveshare-protocol"
)

// RelayAuthorityRead is what one authoritative Relay read of a share produced.
type RelayAuthorityRead struct {
	OK bool
	// Failure is "missing", "refused", "superseded", or "unavailable" when OK
	// is false; "" when OK.
	Failure string
	// State is the committed access state when OK is true.
	State *liveshareprotocol.ShareAccessStateFrame
}

// RequesterStillAdmitted reports whether one requester still holds access to
// one share this host publishes.
func RequesterStillAdmitted(accessMode string, allowedSubjectIDs []string, requester liveshareprotocol.ShareRpcActor) bool {
	if len(allowedSubjectIDs) == 0 {
		return accessMode == liveshareprotocol.AccessModeOpen
	}
	key := liveshareprotocol.IdentityKeyOf(liveshareprotocol.IdentityTriple{ProviderID: requester.ProviderID,
		TenantID: requester.TenantID, SubjectID: requester.SubjectID})
	for _, subject := range allowedSubjectIDs {
		if subject == requester.SubjectID || subject == key {
			return true
		}
	}
	return false
}

// AdmissionNarrowed reports whether one adopted frame can have ended access some
// viewer held under the previous one.
func AdmissionNarrowed(previous, next *liveshareprotocol.ShareAccessStateFrame) bool {
	wasOpen := len(previous.AllowedSubjectIDs) == 0 && previous.AccessMode == liveshareprotocol.AccessModeOpen
	isOpen := len(next.AllowedSubjectIDs) == 0 && next.AccessMode == liveshareprotocol.AccessModeOpen
	if wasOpen && !isOpen {
		return true
	}
	for _, subject := range previous.AllowedSubjectIDs {
		found := false
		for _, candidate := range next.AllowedSubjectIDs {
			if candidate == subject {
				found = true
				break
			}
		}
		if !found {
			return true
		}
	}
	return false
}

// RelayAuthorityDeps is host state one Relay authority read and the frames it
// adopts read.
type RelayAuthorityDeps struct {
	// OwnerShares are the shares this host publishes.
	OwnerShares *OrderedMap[OwnerShare]
	// RelayFetch is the Relay transport owned by this share host.
	RelayFetch RelayFetch
	// Disposed reports whether the host has been disposed.
	Disposed func() bool
	// Forks are the children this host created.
	Forks ForkRegistryService
	// OwnerIdentity is this host's own identity.
	OwnerIdentity *liveshareprotocol.IdentityActor
	// AllowedSubjectIDs are the subjects this deployment admits to every share.
	AllowedSubjectIDs []string
	// ViewerRead is the viewer reader.
	ViewerRead func() ViewerReadService
	// AccessChanged tells remote access that reader answers may have changed.
	AccessChanged func()
	// CancelShareTurn stops the running turn one share may no longer drive.
	CancelShareTurn func(shareID string)
	// CancelChildTurns stops child work whose grant is narrowed or removed.
	CancelChildTurns func(shareID string, viewer *liveshareprotocol.ShareRpcActor)
	// ScheduleShareExpiry arms or re-arms one share's expiry cancellation.
	ScheduleShareExpiry func(OwnerShare)
	// ReconcileSourceAccess reconciles one Session's sandbox.
	ReconcileSourceAccess func(sessionID string)
	// Logger receives diagnostics.
	Logger Logger
}

// relayAuthority is the Relay's authority over this host's shares.
type relayAuthority struct {
	deps   RelayAuthorityDeps
	fetch  RelayFetch
	logger Logger

	mu          sync.Mutex
	access      map[string]*liveshareprotocol.ShareAccessStateFrame
	generations map[string]int64
}

// NewRelayAuthority builds the reader of the Relay's authority over this host's
// shares.
func NewRelayAuthority(deps RelayAuthorityDeps) RelayAuthority {
	fetch := deps.RelayFetch
	if fetch == nil {
		fetch = RelayFetchDefault
	}
	logger := deps.Logger
	if logger == nil {
		logger = slogWorkerLogger{logger: slog.Default()}
	}
	return &relayAuthority{deps: deps, fetch: fetch, logger: logger,
		access: map[string]*liveshareprotocol.ShareAccessStateFrame{}, generations: map[string]int64{}}
}

func (r *relayAuthority) generationOf(shareID string) int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.generations[shareID]
}

// ViewerAdmitted reports whether one Relay admission still stands for one
// viewer.
func (r *relayAuthority) ViewerAdmitted(shareID string, viewer liveshareprotocol.ShareRpcActor) bool {
	if r.deps.Disposed != nil && r.deps.Disposed() {
		return false
	}
	r.mu.Lock()
	state := r.access[shareID]
	r.mu.Unlock()
	if state == nil || IsExpired(state.ExpiresAt, time.Now()) {
		return false
	}
	return RequesterStillAdmitted(state.AccessMode, state.AllowedSubjectIDs, viewer)
}

// ForgetRelayAccess forgets one share's held authority after the worker
// reconnected it.
func (r *relayAuthority) ForgetRelayAccess(shareID string) {
	r.mu.Lock()
	delete(r.access, shareID)
	r.mu.Unlock()
	r.accessChanged()
}

// InvalidateRelayAccess fences off one share's held authority and releases the
// work admitted against it. stopTurn nil means "stop the turn".
func (r *relayAuthority) InvalidateRelayAccess(shareID string, stopTurn *bool) {
	r.mu.Lock()
	r.generations[shareID]++
	_, held := r.access[shareID]
	delete(r.access, shareID)
	r.mu.Unlock()
	share, online := r.deps.OwnerShares.Get(shareID)
	stop := stopTurn == nil || *stopTurn
	if stop && (held || (online && share.Online)) {
		r.deps.CancelShareTurn(shareID)
		r.deps.CancelChildTurns(shareID, nil)
	}
	r.deps.ViewerRead().CloseShare(shareID)
	r.accessChanged()
}

// ApplyRelayAccess adopts one Relay's statement of a share's access.
func (r *relayAuthority) ApplyRelayAccess(shareID string, state *liveshareprotocol.ShareAccessStateFrame) {
	if state == nil || (r.deps.Disposed != nil && r.deps.Disposed()) {
		return
	}
	r.mu.Lock()
	previous := r.access[shareID]
	if previous != nil && previous.Version >= state.Version {
		r.mu.Unlock()
		return
	}
	copied := *state
	r.access[shareID] = &copied
	r.mu.Unlock()
	share, ok := r.deps.OwnerShares.Get(shareID)
	if !ok {
		return
	}
	next := share
	next.ExpiresAt = state.ExpiresAt
	next.AccessMode = state.AccessMode
	next.AllowedSubjectIDs = append([]string{}, state.AllowedSubjectIDs...)
	// The Relay's stated fork switch replaces the owner's decision; one it
	// never stated leaves it intact.
	next.AllowsFork = share.AllowsFork
	if state.AllowsFork != nil {
		next.AllowsFork = *state.AllowsFork
	}
	next.Access = accessSummaryForACL(share, state.AllowedSubjectIDs, r.deps.AllowedSubjectIDs, r.deps.OwnerIdentity)
	next.Revision = share.Revision + 1
	r.deps.OwnerShares.Set(shareID, next)
	r.deps.ScheduleShareExpiry(next)
	if previous != nil && (previous.SessionMode != state.SessionMode ||
		(previous.AllowsFork != nil && *previous.AllowsFork) != next.AllowsFork ||
		previous.AccessMode != state.AccessMode || !sameStringSet(previous.AllowedSubjectIDs, state.AllowedSubjectIDs) ||
		!sameOptionalString(previous.ExpiresAt, state.ExpiresAt)) {
		// End requests admitted against the superseded snapshot before any
		// later operation runs.
		if previous.SessionMode == liveshareprotocol.SessionModeWrite && state.SessionMode != liveshareprotocol.SessionModeWrite {
			r.deps.ViewerRead().CancelPendingCalls(shareID)
		}
		r.deps.ViewerRead().RecheckAdmission(shareID)
		for _, child := range r.deps.Forks.ListForShare(shareID) {
			// A fork outlives a tier narrowing: the child runs under its own
			// read-only ceiling. It ends with the viewer's admission, or with
			// the switch that created it.
			creator := child.Creator
			if !r.ViewerAdmitted(shareID, liveshareprotocol.ShareRpcActor{ProviderID: creator.ProviderID,
				TenantID: creator.TenantID, SubjectID: creator.SubjectID}) || !next.AllowsFork {
				actor := liveshareprotocol.ShareRpcActor{ProviderID: creator.ProviderID,
					TenantID: creator.TenantID, SubjectID: creator.SubjectID}
				r.deps.CancelChildTurns(shareID, &actor)
				r.deps.ViewerRead().CloseViewerStreams(shareID, actor)
			}
		}
		// An admission that narrowed can have ended a viewer's grant.
		if AdmissionNarrowed(previous, state) {
			r.deps.CancelShareTurn(shareID)
		}
		// The Session's sandbox follows its shares.
		for _, sessionID := range share.SessionIDs {
			r.deps.ReconcileSourceAccess(sessionID)
		}
	}
	r.accessChanged()
}

func (r *relayAuthority) accessChanged() {
	if r.deps.AccessChanged != nil {
		r.deps.AccessChanged()
	}
}

// relayRequests performs one authority request, turning a transport failure or
// its deadline into the unavailable answer.
func (r *relayAuthority) relayRequests(ctx context.Context, defaultRelay string, share OwnerShare) (*http.Response, error) {
	requestCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet,
		defaultRelay+"/__liveshare/requests?shareId="+formURLEncode(share.ShareID), nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("authorization", "Bearer "+share.GatewayToken)
	return r.fetch(requestCtx, request)
}

// relayAuthorityRead reads one HTTP answer from a Relay.
func (r *relayAuthority) relayAuthorityRead(ctx context.Context, defaultRelay string, share OwnerShare) RelayAuthorityRead {
	response, err := r.relayRequests(ctx, defaultRelay, share)
	if err != nil {
		return RelayAuthorityRead{Failure: "unavailable"}
	}
	defer response.Body.Close()
	// Only "this Relay has no such share" states that the grant ended.
	if response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusGone {
		return RelayAuthorityRead{Failure: "missing"}
	}
	// The Relay decides a credential or a share it will not serve this host, so
	// the share serves no further viewer input.
	if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
		return RelayAuthorityRead{Failure: "refused"}
	}
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return RelayAuthorityRead{Failure: "unavailable"}
	}
	var body any
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		return RelayAuthorityRead{Failure: "unavailable"}
	}
	record, ok := body.(map[string]any)
	if !ok {
		return RelayAuthorityRead{Failure: "unavailable"}
	}
	record["type"] = "share-access-state"
	state, ok := liveshareprotocol.ParseShareAccessState(record)
	if !ok {
		return RelayAuthorityRead{Failure: "unavailable"}
	}
	return RelayAuthorityRead{OK: true, State: state}
}

// ReadRelayAuthority reads one share's authority from its Relay and adopts what
// it states.
func (r *relayAuthority) ReadRelayAuthority(ctx context.Context, share OwnerShare) RelayAuthorityRead {
	if ctx != nil && ctx.Err() != nil {
		return RelayAuthorityRead{Failure: "unavailable"}
	}
	generation := r.generationOf(share.ShareID)
	answer := r.relayAuthorityRead(ctx, share.Relay, share)
	if ctx != nil && ctx.Err() != nil {
		return RelayAuthorityRead{Failure: "unavailable"}
	}
	current, exists := r.deps.OwnerShares.Get(share.ShareID)
	if (r.deps.Disposed != nil && r.deps.Disposed()) || generation != r.generationOf(share.ShareID) ||
		!exists || current.GatewayToken != share.GatewayToken || current.Relay != share.Relay {
		return RelayAuthorityRead{Failure: "superseded"}
	}
	switch answer.Failure {
	case "missing":
		r.InvalidateRelayAccess(share.ShareID, nil)
		return RelayAuthorityRead{Failure: "missing"}
	case "refused":
		// A refusal ends admission while the owner's turn keeps running.
		stop := false
		r.InvalidateRelayAccess(share.ShareID, &stop)
		for _, child := range r.deps.Forks.ListForShare(share.ShareID) {
			creator := child.Creator
			r.deps.ViewerRead().CloseViewerStreams(share.ShareID, liveshareprotocol.ShareRpcActor{
				ProviderID: creator.ProviderID, TenantID: creator.TenantID, SubjectID: creator.SubjectID})
		}
		return RelayAuthorityRead{Failure: "refused"}
	case "unavailable":
		// An unavailable Relay read ends nothing here.
		return RelayAuthorityRead{Failure: "unavailable"}
	}
	r.ApplyRelayAccess(share.ShareID, answer.State)
	return answer
}

// RefreshRelayAccess refreshes one share's authority at request ingress.
func (r *relayAuthority) RefreshRelayAccess(ctx context.Context, shareID string) error {
	share, ok := r.deps.OwnerShares.Get(shareID)
	if (r.deps.Disposed != nil && r.deps.Disposed()) || !ok {
		return errors.New("share-not-found")
	}
	if !r.ReadRelayAuthority(ctx, share).OK {
		return errors.New("Relay access state is unavailable")
	}
	return nil
}

// DrivableModeOf is the tier this host may still drive one share with, nil when
// it may not.
func (r *relayAuthority) DrivableModeOf(shareID string) *ViewerSessionMode {
	if r.deps.Disposed != nil && r.deps.Disposed() {
		return nil
	}
	share, ok := r.deps.OwnerShares.Get(shareID)
	if !ok || IsExpired(share.ExpiresAt, time.Now()) {
		return nil
	}
	r.mu.Lock()
	state := r.access[shareID]
	r.mu.Unlock()
	if state == nil {
		return nil
	}
	mode := ViewerSessionMode(SessionModeView)
	if state.SessionMode == liveshareprotocol.SessionModeWrite && share.SessionMode == SessionModeWrite {
		mode = SessionModeWrite
	}
	return &mode
}

// accessSummaryForACL builds the ACL summary a share carries for one stated set
// of subjects.
func accessSummaryForACL(share OwnerShare, acl, deploymentAllowedSubjectIDs []string,
	ownerIdentity *liveshareprotocol.IdentityActor) *ShareAccessSummary {
	selected := map[string]ShareAccessSelection{}
	order := []string{}
	add := func(key string, value ShareAccessSelection) {
		if _, exists := selected[key]; !exists {
			order = append(order, key)
		}
		selected[key] = value
	}
	if share.Access != nil {
		for _, person := range share.Access.Selected {
			for _, subject := range acl {
				if subject == person.IdentityKey {
					add(person.IdentityKey, person)
					break
				}
			}
		}
	}
	for _, key := range acl {
		if identity, ok := liveshareprotocol.IdentityFromKey(key); ok {
			add(key, ShareAccessSelection{ProviderID: identity.ProviderID, TenantID: identity.TenantID,
				SubjectID: identity.SubjectID, IdentityKey: key})
			continue
		}
		deployment := false
		for _, subject := range deploymentAllowedSubjectIDs {
			if subject == key {
				deployment = true
				break
			}
		}
		if deployment {
			continue
		}
		if fallback, ok := identityForGrantedSubject(key, ownerIdentity); ok {
			fallbackKey := liveshareprotocol.IdentityKeyOf(fallback)
			add(fallbackKey, ShareAccessSelection{ProviderID: fallback.ProviderID, TenantID: fallback.TenantID,
				SubjectID: fallback.SubjectID, IdentityKey: fallbackKey})
		}
	}
	summary := &ShareAccessSummary{Mode: share.AccessMode, Selected: []ShareAccessSelection{},
		DeploymentAllowedSubjectIDs: append([]string{}, deploymentAllowedSubjectIDs...),
		ShareAllowedSubjectIDs:      acl, IdentityKeyACL: true}
	for _, key := range order {
		summary.Selected = append(summary.Selected, selected[key])
	}
	for _, subject := range deploymentAllowedSubjectIDs {
		for _, candidate := range acl {
			if candidate == subject {
				summary.BroadenedByDeploymentSubjects = true
			}
		}
	}
	return summary
}

// IdentityForGrantedSubject reads one granted subject as an identity.
func IdentityForGrantedSubject(subjectID string, ownerIdentity *liveshareprotocol.IdentityActor) (liveshareprotocol.IdentityTriple, bool) {
	if parsed, ok := liveshareprotocol.IdentityFromKey(subjectID); ok {
		return parsed, true
	}
	if ownerIdentity == nil {
		return liveshareprotocol.IdentityTriple{}, false
	}
	return liveshareprotocol.IdentityTriple{ProviderID: ownerIdentity.ProviderID, TenantID: ownerIdentity.TenantID,
		SubjectID: subjectID}, true
}

// identityForGrantedSubject is IdentityForGrantedSubject under the internal
// spelling the ACL summary reads.
func identityForGrantedSubject(subjectID string, ownerIdentity *liveshareprotocol.IdentityActor) (liveshareprotocol.IdentityTriple, bool) {
	return IdentityForGrantedSubject(subjectID, ownerIdentity)
}

func sameStringSet(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	values := map[string]bool{}
	for _, value := range left {
		values[value] = true
	}
	for _, value := range right {
		if !values[value] {
			return false
		}
	}
	return true
}
