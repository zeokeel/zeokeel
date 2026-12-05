// Port of DSH packages/experimental/liveshare/src/host/source-access.ts.
//
// The confined access layer one share's source Session carries, and the turn
// control around it. The layer is registered into the Session's own scope and
// confines the turns a share viewer starts while any share over the Session is
// active; the owner's own turns keep the deployment's tools. It belongs to the
// Session rather than to one share, so several shares over it share one
// installation, and the host releases it once no share is left.

package liveshare

import (
	"context"
	"os"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	sessionstore "github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/experimental/liveshare-protocol"
	"github.com/zeokeel/zeokeel/packages/fs/fs"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	"github.com/zeokeel/zeokeel/packages/typert/registry"
)

// WriteAccessTrigger names where one source-access attempt came from.
type WriteAccessTrigger string

// The triggers.
const (
	WriteAccessTriggerPublish WriteAccessTrigger = "publish"
	WriteAccessTriggerRestore WriteAccessTrigger = "restore"
	WriteAccessTriggerMode    WriteAccessTrigger = "mode"
	WriteAccessTriggerReader  WriteAccessTrigger = "reader"
	WriteAccessTriggerPrompt  WriteAccessTrigger = "prompt"
)

// WriteAccessOutcome is what one source-access attempt did.
type WriteAccessOutcome struct {
	// Kind is "installed", "kept", or "refused".
	Kind         string
	Installation *SourceSessionAccessInstallation
	// Reason is the refusal code when Kind is "refused".
	Reason string
}

// SessionReady is the announced agent's own scope and session, when the caller
// already has them.
type SessionReady struct {
	Context cordis.Context
	Session *sessionstore.Session
	Scope   scope.ScopeKey
}

// SourceAccessDeps is the host state the source Session's access layer reads.
type SourceAccessDeps struct {
	// Ctx is the host context carrying the optional Agent, filesystem, tool,
	// and sandbox services.
	Ctx cordis.Context
	// OwnerShares are the shares this host publishes.
	OwnerShares *OrderedMap[OwnerShare]
	// Forks are the children this host created.
	Forks ForkRegistryService
	// Relay reads of the Relay's authority over one share.
	Relay RelayAuthority
	// Disposed reports whether this host has been disposed.
	Disposed func() bool
	// AccessChanged tells remote access that reader answers may have changed.
	AccessChanged func()
	// ConfinedExecution reports whether one tool execution belongs to a turn a
	// share viewer started.
	ConfinedExecution func(execution ForkToolExecution) bool
	// TurnIsViewerDriven reports whether the turn one Session is running was
	// started by a share viewer.
	TurnIsViewerDriven func(sessionID string) bool
	// Logger receives diagnostics.
	Logger Logger
}

// Logger is the diagnostic sink this package writes to.
type Logger interface {
	Warn(msg string, args ...any)
	Info(msg string, args ...any)
	Error(msg string, args ...any)
}

// SourceAccess is the confined access layer and turn control one host's source
// Sessions carry.
type SourceAccess interface {
	Apply(ctx context.Context, share OwnerShare, sessionID string, ready *SessionReady, trigger WriteAccessTrigger) WriteAccessOutcome
	Confined(shareID, sessionID string) bool
	ConfinementRefusal(shareID, sessionID string) string
	RefusalOf(shareID, sessionID string) string
	CancelChildTurns(shareID string, viewer *liveshareprotocol.ShareRpcActor)
	ChildToolAuthorized(childSessionID, tool string) bool
	CancelShareTurn(shareID string)
	ReconcileSessionAccess(sessionID string)
	PrepareSourceSession(ctx context.Context, sessionID string, trigger WriteAccessTrigger) error
	PrepareSourceForReader(shareID string)
	ForkToolPaths(execution ForkToolExecution) SharedToolPaths
}

// sourceAccess is the SourceAccess implementation.
type sourceAccess struct {
	deps SourceAccessDeps

	mu        sync.Mutex
	installed map[string]*SourceSessionAccessInstallation
	preparing map[string]bool
}

// NewSourceAccess builds the confined access layer for this host's source
// Sessions.
func NewSourceAccess(deps SourceAccessDeps) SourceAccess {
	return &sourceAccess{deps: deps, installed: map[string]*SourceSessionAccessInstallation{},
		preparing: map[string]bool{}}
}

// ActivateSession brings one Session's Agent up through the composition's own
// activation path and waits for it.
func ActivateSession(ctx cordis.Context, sessionID string) error {
	typertRegistry := registry.Of(ctx)
	provider, ok := typertRegistry.Lookups().Get("agent")
	if !ok || provider.Resolve == nil {
		return errNoAgentLookup(sessionID)
	}
	if _, err := provider.Resolve(context.Background(), sessionID); err != nil {
		return err
	}
	return nil
}

// errNoAgentLookup reports a deployment that installs no agent lookup.
type errNoAgentLookup string

func (e errNoAgentLookup) Error() string {
	return "this host cannot activate session " + string(e) + ": no agent lookup is registered"
}

// activeSharesOf lists the published, unexpired shares over one Session.
func (s *sourceAccess) activeSharesOf(sessionID string) []OwnerShare {
	out := []OwnerShare{}
	for _, share := range s.deps.OwnerShares.Values() {
		for _, candidate := range share.SessionIDs {
			if candidate != sessionID {
				continue
			}
			if IsExpired(share.ExpiresAt, nowTime()) {
				continue
			}
			out = append(out, share)
			break
		}
	}
	return out
}

// sessionNeedsWrite reports whether any active share over one Session may write
// it.
func (s *sourceAccess) sessionNeedsWrite(sessionID string) bool {
	for _, share := range s.activeSharesOf(sessionID) {
		if share.SessionMode == SessionModeWrite {
			return true
		}
	}
	return false
}

// sessionWritable reports whether one of the Session's active shares still
// drives it at the write tier.
func (s *sourceAccess) sessionWritable(sessionID string) bool {
	if !s.sessionNeedsWrite(sessionID) {
		return false
	}
	for _, share := range s.activeSharesOf(sessionID) {
		if mode := s.deps.Relay.DrivableModeOf(share.ShareID); mode != nil && *mode == SessionModeWrite {
			return true
		}
	}
	return false
}

// sourceAccessUsable reports whether one Session's recorded layer already
// matches the tier its shares need.
func (s *sourceAccess) sourceAccessUsable(sessionID string, mode ViewerSessionMode) bool {
	s.mu.Lock()
	installed := s.installed[sessionID]
	s.mu.Unlock()
	if installed == nil || !installed.ReadConfined {
		return false
	}
	if mode == SessionModeWrite {
		return installed.WriteConfined
	}
	return !installed.WriteConfined
}

// refusedSourceAccess reports one attempt that installed nothing.
func (s *sourceAccess) refusedSourceAccess(share OwnerShare, trigger WriteAccessTrigger, reason string) WriteAccessOutcome {
	if s.deps.Logger != nil && envFlag("LIVESHARE_VIEWER_DEBUG") {
		s.deps.Logger.Warn("[liveshare] source access not installed trigger=" + string(trigger) + " share=" +
			share.ShareID + " session=" + primarySessionID(share) + " reason=" + reason)
	}
	return WriteAccessOutcome{Kind: "refused", Reason: reason}
}

// Apply installs the access layer one share's source Session needs.
func (s *sourceAccess) Apply(ctx context.Context, share OwnerShare, sessionID string, ready *SessionReady,
	trigger WriteAccessTrigger) WriteAccessOutcome {
	if trigger == "" {
		trigger = WriteAccessTriggerPrompt
	}
	wanted := ViewerSessionMode(SessionModeView)
	if s.sessionNeedsWrite(sessionID) {
		wanted = SessionModeWrite
	}
	active := s.activeSharesOf(sessionID)
	s.mu.Lock()
	recorded := s.installed[sessionID]
	s.mu.Unlock()
	// A layer that already meets the widest tier this Session needs is kept.
	if len(active) > 0 && s.sourceAccessUsable(sessionID, wanted) && recorded != nil {
		return WriteAccessOutcome{Kind: "kept", Installation: recorded}
	}
	if recorded != nil {
		recorded.Dispose()
	}
	s.mu.Lock()
	delete(s.installed, sessionID)
	s.mu.Unlock()

	var liveAgent agent.Agent
	if ready == nil {
		if agents, ok := cordis.Get(s.deps.Ctx, agent.Key); ok && agents != nil {
			liveAgent, _ = agents.Get(sessionstore.SessionID(sessionID))
		}
	}
	var session *sessionstore.Session
	var liveContext cordis.Context
	var hasLiveContext bool
	if ready != nil {
		session = ready.Session
		liveContext = ready.Context
		hasLiveContext = liveContext.Fiber() != nil
	} else if liveAgent != nil {
		session = liveAgent.Session()
		liveContext = liveAgent.Ctx()
		hasLiveContext = liveContext.Fiber() != nil
	}
	fsService, hasFs := cordis.Get(s.deps.Ctx, fs.Key)
	toolsService, hasTools := cordis.Get(s.deps.Ctx, tools.Key)
	sandboxPolicyService, hasPolicy := cordis.Get(s.deps.Ctx, sandboxpolicy.Key)
	var root string
	if session != nil && hasPolicy && sandboxPolicyService != nil {
		if policy, err := sandboxPolicyService.Resolve(sandboxpolicy.SandboxPolicyRequest{Session: session}); err == nil {
			root = policy.WorkspaceRoot
		}
	}
	var cwd string
	if session != nil {
		cwd = session.Header().Cwd
	}
	var scopeKey scope.ScopeKey
	if hasLiveContext {
		scopeKey = scope.ScopeOf(liveContext)
	}
	if session == nil {
		return s.refusedSourceAccess(share, trigger, sourceAccessRefusalNoLiveSession)
	}
	if !hasLiveContext {
		return s.refusedSourceAccess(share, trigger, sourceAccessRefusalNoLiveContext)
	}
	if scopeKey == nil {
		return s.refusedSourceAccess(share, trigger, sourceAccessRefusalNoSessionScope)
	}
	if !hasFs || fsService == nil {
		return s.refusedSourceAccess(share, trigger, sourceAccessRefusalNoFilesystem)
	}
	if !hasTools || toolsService == nil {
		return s.refusedSourceAccess(share, trigger, sourceAccessRefusalNoToolRegistry)
	}
	if !hasPolicy || sandboxPolicyService == nil {
		return s.refusedSourceAccess(share, trigger, sourceAccessRefusalNoSandboxPolicy)
	}
	if root == "" {
		return s.refusedSourceAccess(share, trigger, sourceAccessRefusalNoWorkspaceRoot)
	}
	if cwd == "" {
		return s.refusedSourceAccess(share, trigger, sourceAccessRefusalNoSessionCwd)
	}
	granted, err := fsService.Resolve(ctx, root, fs.ResolveOptions{})
	if err != nil {
		return s.refusedSourceAccess(share, trigger, sourceAccessRefusalWorkspaceResolved)
	}
	// Awaited, and confirmed against the share it was requested for.
	current, ok := s.deps.OwnerShares.Get(share.ShareID)
	if !ok {
		return s.refusedSourceAccess(share, trigger, sourceAccessRefusalShareGone)
	}
	reassigned := true
	for _, candidate := range current.SessionIDs {
		if candidate == sessionID {
			reassigned = false
			break
		}
	}
	if reassigned {
		return s.refusedSourceAccess(share, trigger, sourceAccessRefusalShareReassigned)
	}
	needsWrite := s.sessionNeedsWrite(sessionID)
	if needsWrite != (wanted == SessionModeWrite) {
		return s.refusedSourceAccess(share, trigger, sourceAccessRefusalShareModeChanged)
	}
	if len(s.activeSharesOf(sessionID)) == 0 {
		return s.refusedSourceAccess(share, trigger, sourceAccessRefusalShareInactive)
	}
	s.mu.Lock()
	concurrent := s.installed[sessionID]
	s.mu.Unlock()
	if s.sourceAccessUsable(sessionID, wanted) && concurrent != nil {
		return WriteAccessOutcome{Kind: "kept", Installation: concurrent}
	}
	if concurrent != nil {
		concurrent.Dispose()
	}
	s.mu.Lock()
	delete(s.installed, sessionID)
	s.mu.Unlock()
	target := SourceSessionAccess{SessionID: sessionID, Context: liveContext, GrantedRoot: granted, Cwd: cwd,
		Fs: fsService, Tools: toolsService, Describe: s.ForkToolPaths,
		ConfinedExecution: s.deps.ConfinedExecution,
		ResolvePolicy: func() (sandbox.SandboxExecutionPolicy, error) {
			policy, err := sandboxPolicyService.Resolve(sandboxpolicy.SandboxPolicyRequest{Session: session})
			return policy, err
		}}
	if needsWrite {
		target.Write = &SourceWriteGate{MayWrite: func() bool { return s.sessionWritable(sessionID) }}
	}
	target.RefreshAuthorization = func(ctx context.Context) error {
		for _, current := range s.activeSharesOf(sessionID) {
			if err := s.deps.Relay.RefreshRelayAccess(ctx, current.ShareID); err != nil {
				return err
			}
		}
		return nil
	}
	installation := InstallSourceSessionAccess(target)
	// Recorded whether or not it is usable: the guard it installed still has to
	// be released, and the reader asks this record whether the source Session
	// is confined before it drives any prompt.
	s.mu.Lock()
	s.installed[sessionID] = installation
	s.mu.Unlock()
	if s.deps.AccessChanged != nil {
		s.deps.AccessChanged()
	}
	if _, err := liveContext.EffectLabeled("liveshare: source enforcement lifetime", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() {
			installation.Dispose()
			s.mu.Lock()
			if s.installed[sessionID] == installation {
				delete(s.installed, sessionID)
			}
			s.mu.Unlock()
			if s.deps.AccessChanged != nil {
				s.deps.AccessChanged()
			}
		})}
	}); err != nil {
		installation.Dispose()
	}
	if !installation.ReadConfined {
		if s.deps.Logger != nil {
			message := "[liveshare] source session not confined share=" + share.ShareID + " refusal=" + installation.Refusal
			if installation.RegistrationFailure != nil {
				message += " error=" + installation.RegistrationFailure.Error.Error()
			}
			s.deps.Logger.Warn(message)
		}
	} else if installation.RegistrationFailure != nil && s.deps.Logger != nil {
		s.deps.Logger.Warn("[liveshare] source session " + installation.RegistrationFailure.Tool +
			" not confined share=" + share.ShareID + " error=" + installation.RegistrationFailure.Error.Error())
	} else if s.deps.Logger != nil && envFlag("LIVESHARE_VIEWER_DEBUG") {
		s.deps.Logger.Warn("[liveshare] source access installed trigger=" + string(trigger) + " share=" +
			share.ShareID + " session=" + sessionID + " tier=" + string(wanted))
	}
	return WriteAccessOutcome{Kind: "installed", Installation: installation}
}

// Confined reports whether one share's source Session carries a usable confined
// access layer right now.
func (s *sourceAccess) Confined(shareID, sessionID string) bool {
	return s.ConfinementRefusal(shareID, sessionID) == ""
}

// ConfinementRefusal is why one share's source Session is not confined for
// driving, "" while it is.
func (s *sourceAccess) ConfinementRefusal(shareID, sessionID string) string {
	if _, ok := s.deps.OwnerShares.Get(shareID); !ok {
		return "share-unknown"
	}
	// The share's own answer is part of it: a share whose deadline passed is not
	// confined for driving, whatever layer its Session still carries.
	mode := s.deps.Relay.DrivableModeOf(shareID)
	if mode == nil {
		return "share-mode-unknown"
	}
	s.mu.Lock()
	access := s.installed[sessionID]
	s.mu.Unlock()
	if access == nil {
		return "layer-absent"
	}
	if !access.ReadConfined {
		return "layer-read-unconfined"
	}
	if *mode == SessionModeWrite && !access.WriteConfined {
		return "layer-write-unconfined"
	}
	return ""
}

// RefusalOf is the recorded installation's own refusal code for one source
// Session.
func (s *sourceAccess) RefusalOf(shareID, sessionID string) string {
	if _, ok := s.deps.OwnerShares.Get(shareID); !ok {
		return ""
	}
	s.mu.Lock()
	access := s.installed[sessionID]
	s.mu.Unlock()
	if access == nil {
		return ""
	}
	return access.Refusal
}

// CancelChildTurns stops child work whose grant is being narrowed or removed.
func (s *sourceAccess) CancelChildTurns(shareID string, viewer *liveshareprotocol.ShareRpcActor) {
	agents, ok := cordis.Get(s.deps.Ctx, agent.Key)
	for _, child := range s.deps.Forks.ListForShare(shareID) {
		if viewer != nil && actorIdentityKey(*viewer) != liveshareprotocol.IdentityKeyOf(liveshareprotocol.IdentityTriple{
			ProviderID: child.Creator.ProviderID, TenantID: child.Creator.TenantID, SubjectID: child.Creator.SubjectID}) {
			continue
		}
		if ok && agents != nil {
			if live, found := agents.Get(sessionstore.SessionID(child.ChildSessionID)); found && live != nil {
				_ = live.Cancel(sessionstore.AgentCancelCause{Kind: "user"}, nil)
			}
		}
	}
}

// ChildToolAuthorized reports whether the recorded child may use only tools its
// share currently permits.
func (s *sourceAccess) ChildToolAuthorized(childSessionID, tool string) bool {
	child := s.deps.Forks.Find(childSessionID)
	if (s.deps.Disposed != nil && s.deps.Disposed()) || child == nil || child.RevokedAt != nil {
		return false
	}
	share, ok := s.deps.OwnerShares.Get(child.ShareID)
	mode := s.deps.Relay.DrivableModeOf(child.ShareID)
	if !ok || IsExpired(share.ExpiresAt, nowTime()) || !s.deps.Relay.ViewerAdmitted(child.ShareID,
		liveshareprotocol.ShareRpcActor{ProviderID: child.Creator.ProviderID, TenantID: child.Creator.TenantID,
			SubjectID: child.Creator.SubjectID}) || mode == nil {
		return false
	}
	// A child runs under its own view ceiling; the write tier is what lets its
	// turn reach the bounded write and edit this host installs for it.
	profile := SharedToolProfileOf(tool)
	return profile != nil && (profile.Tier == SharedToolTierView || *mode == SessionModeWrite)
}

// CancelShareTurn stops whatever turn one share's source Sessions are running,
// when those turns belong to the share.
func (s *sourceAccess) CancelShareTurn(shareID string) {
	share, ok := s.deps.OwnerShares.Get(shareID)
	if !ok {
		return
	}
	agents, hasAgents := cordis.Get(s.deps.Ctx, agent.Key)
	for _, sessionID := range share.SessionIDs {
		if !hasAgents || agents == nil {
			continue
		}
		live, found := agents.Get(sessionstore.SessionID(sessionID))
		if !found || live == nil || string(live.Status()) != "running" {
			continue
		}
		if s.deps.TurnIsViewerDriven != nil && !s.deps.TurnIsViewerDriven(sessionID) {
			continue
		}
		if s.deps.Logger != nil {
			s.deps.Logger.Warn("[liveshare] cancelling source turn share=" + shareID + " session=" + sessionID)
		}
		_ = live.Cancel(sessionstore.AgentCancelCause{Kind: "user"}, &agent.CancelOptions{KeepInbox: true})
	}
}

// ReconcileSessionAccess makes one Session's layer match the shares it still
// has.
func (s *sourceAccess) ReconcileSessionAccess(sessionID string) {
	shares := s.activeSharesOf(sessionID)
	if len(shares) == 0 {
		s.mu.Lock()
		installed := s.installed[sessionID]
		delete(s.installed, sessionID)
		s.mu.Unlock()
		if installed == nil {
			return
		}
		installed.Dispose()
		if s.deps.AccessChanged != nil {
			s.deps.AccessChanged()
		}
		return
	}
	wanted := ViewerSessionMode(SessionModeView)
	for _, share := range shares {
		if share.SessionMode == SessionModeWrite {
			wanted = SessionModeWrite
		}
	}
	if s.sourceAccessUsable(sessionID, wanted) {
		return
	}
	// Any share over the Session installs what the whole Session needs.
	target := shares[0]
	s.Apply(context.Background(), target, sessionID, nil, WriteAccessTriggerMode)
}

// PrepareSourceSession prepares one share's source Session for driving, waiting
// only for the activation it needs.
func (s *sourceAccess) PrepareSourceSession(ctx context.Context, sessionID string, trigger WriteAccessTrigger) error {
	if err := ActivateSession(s.deps.Ctx, sessionID); err != nil {
		return err
	}
	// The share's own record says whether a layer is needed.
	for _, candidate := range s.deps.OwnerShares.Values() {
		namesSession := false
		for _, id := range candidate.SessionIDs {
			if id == sessionID {
				namesSession = true
				break
			}
		}
		if !namesSession {
			continue
		}
		if s.sourceAccessUsable(sessionID, candidate.SessionMode) {
			return nil
		}
		s.Apply(ctx, candidate, sessionID, nil, trigger)
		return nil
	}
	return nil
}

// PrepareSourceForReader starts preparing one share's source Session, at most
// once at a time, without waiting for it.
func (s *sourceAccess) PrepareSourceForReader(shareID string) {
	if s.deps.Disposed != nil && s.deps.Disposed() {
		return
	}
	share, ok := s.deps.OwnerShares.Get(shareID)
	if !ok {
		return
	}
	primary := primarySessionID(share)
	confinement := s.ConfinementRefusal(shareID, primary)
	if confinement == "" {
		return
	}
	if confinement != "layer-absent" && confinement != "layer-read-unconfined" &&
		confinement != "layer-write-unconfined" && confinement != "share-mode-unknown" {
		if s.deps.Logger != nil && envFlag("LIVESHARE_VIEWER_DEBUG") {
			s.deps.Logger.Warn("[liveshare] source not prepared trigger=reader share=" + shareID +
				" session=" + primary + " reason=" + confinement)
		}
		return
	}
	s.mu.Lock()
	if s.preparing[primary] {
		s.mu.Unlock()
		return
	}
	s.preparing[primary] = true
	s.mu.Unlock()
	go func() {
		if err := s.PrepareSourceSession(context.Background(), primary, WriteAccessTriggerReader); err != nil {
			if s.deps.Logger != nil {
				s.deps.Logger.Warn("[liveshare] preparing the source failed share=" + shareID + ": " + err.Error())
			}
		}
		s.mu.Lock()
		delete(s.preparing, primary)
		s.mu.Unlock()
	}()
}

// ForkToolPaths reads the paths one tool call names.
func (s *sourceAccess) ForkToolPaths(execution ForkToolExecution) SharedToolPaths {
	return DescribeSharedTool(execution.Name, execution.Arguments)
}

// envFlag reads one boolean environment flag.
func envFlag(name string) bool {
	value, ok := os.LookupEnv(name)
	return ok && value == "1"
}
