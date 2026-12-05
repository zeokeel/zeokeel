// Port of DSH packages/experimental/liveshare/src/host/viewer-access-policy.ts.
//
// Remote access policy deciding what one share reader may call on this owner
// Host. The Gateway decides every call that speaks for a `share-viewer` Peer,
// and every Session notification it forwards to one, from the bindings this
// policy lists; the Session and Workspace controllers filter list results
// through the same bindings, and every reader page opens with the snapshot
// computed from them.
//
// Every rule reads in-memory share state synchronously. Work that needs an
// await (Relay refresh, activating a cold Session, fork identity and replay)
// stays in the viewer reader before dispatch, which reads the same write rules
// through ReaderWriteRefusal.

package liveshare

import (
	"sort"
	"time"

	"github.com/zeokeel/zeokeel/packages/api/remote-access"
	"github.com/zeokeel/zeokeel/packages/experimental/liveshare-protocol"
	"github.com/zeokeel/zeokeel/packages/typert/protocol"
)

// ReaderWriteAction is the two write actions a reader may take on a Session.
const (
	ReaderWritePrompt = "session/prompt"
	ReaderWriteCancel = "session/cancel"
)

// ViewerAccessFacts is the share state this policy reads, all synchronous and
// held in memory by the share host.
type ViewerAccessFacts struct {
	// Share returns the share state as the owner host holds it.
	Share func(shareID string) *ForkShareState
	// ViewerAdmitted reports whether the Relay authority still admits one
	// reader.
	ViewerAdmitted func(shareID string, actor liveshareprotocol.ShareRpcActor) bool
	// SourceConfined reports whether one source Session of the share carries a
	// usable confined access layer.
	SourceConfined func(shareID, sessionID string) bool
	// Forks are the children this host created.
	Forks ForkRegistryService
	// Workspaces are the Workspaces this host holds.
	Workspaces func() []WorkspaceRef
	// OfferedPlugins are the endpoints plugins currently offer for share
	// viewers.
	OfferedPlugins func() []ShareablePluginCatalog
}

// viewerShareRefusal is why a share no longer serves one reader.
const (
	viewerShareNotFound       = "share-not-found"
	viewerShareStopped        = "share-stopped"
	viewerShareExpired        = "share-expired"
	viewerViewerNotAuthorized = "viewer-not-authorized"
)

// viewerGlobalActions are the global reads every served reader may call.
var viewerGlobalActions = []string{
	"commands/list",
	"llm/listConfigurableProviders",
	"llm/listProviders",
	"session/canOpenWorkspacePath",
	"session/control",
	"session/list",
	"session/modelCatalog",
	"pluginEvents/follow",
	"productAnalytics/enabled",
	"productAnalytics/report",
	"productAnalytics/watchPolicy",
	"speech/cancelPreparation",
	"speech/catalog",
	"speech/follow",
	"speech/prepare",
	"speech/transcribe",
	"workspace/follow",
}

// viewerSessionReadActions are the reads of one Session the reader can see, its
// goal and background jobs, the reference candidates, the Session
// notifications forwarded about it, and attachment upload.
var viewerSessionReadActions = []string{
	"commands/list",
	"fileReferences/list",
	"fileUploads/upload",
	"goals/get",
	"goals/edit",
	"goals/clear",
	"goals/complete",
	"goals/create",
	"goals/pause",
	"goals/resume",
	"job/list",
	"job/follow",
	"session/attachment",
	"session/control",
	"session/events",
	"session/follow",
	"session/list",
	"session/observeEvent",
	"session/observeProjections",
	"session/observeState",
	"session/page",
	"session/projections",
	"session/state",
	"sessionReferenceResolver/candidates",
	"userQuestions/answer",
	"userQuestions/attachWait",
	"session/wait",
	"skills/list",
	"toolResults/watch",
	"workspace/follow",
	"event:api-session/activity",
	"event:api-session/added",
	"event:api-session/error",
	"event:api-session/removed",
	"event:api-session/status",
}

// viewerForkActions carry the owner's `allowsFork` switch.
var viewerForkActions = []string{"session/fork"}

// viewerChildActions prompt, stop, and rename one of the reader's own visible
// forks.
var viewerChildActions = []string{"session/prompt", "session/cancel", "session/rename"}

// viewerWorkspaceActions follow one Workspace that holds a Session the reader
// can see.
var viewerWorkspaceActions = []string{"workspace/follow"}

// viewerPolicyDecidedActions is every action this policy's own roles decide,
// derived from the endpoint classification table.
var viewerPolicyDecidedActions = func() []string {
	actions := ReaderPolicyEndpoints(viewerEndpointClasses)
	actions = append(actions, viewerForwardedEvents...)
	sort.Strings(actions)
	return actions
}()

// viewerRoleActions is the union of the roles this policy binds.
var viewerRoleActions = func() []string {
	all := []string{}
	all = append(all, viewerGlobalActions...)
	all = append(all, viewerSessionReadActions...)
	all = append(all, viewerForkActions...)
	all = append(all, []string{ReaderWritePrompt, ReaderWriteCancel}...)
	all = append(all, viewerChildActions...)
	all = append(all, viewerWorkspaceActions...)
	sort.Strings(all)
	return all
}()

// init asserts the classification table and the policy roles still name
// exactly the same actions, exactly as DSH's load-time assertion does.
func init() {
	if err := AssertSameViewerActions(viewerPolicyDecidedActions, viewerRoleActions, "POLICY_DECIDED_ACTIONS"); err != nil {
		panic(err)
	}
}

// viewerGlobalRole is the global read role.
var viewerGlobalRole = &remoteaccess.RemoteAccessRole{Name: "liveshare:viewer-global", Resource: "global",
	Actions: viewerGlobalActions}

// viewerSessionReadRole binds every Session this share serves the reader.
var viewerSessionReadRole = &remoteaccess.RemoteAccessRole{Name: "liveshare:viewer-session-read",
	Resource: "session", Actions: viewerSessionReadActions}

// viewerForkRole binds forking on the source and on visible children.
var viewerForkRole = &remoteaccess.RemoteAccessRole{Name: "liveshare:viewer-fork", Resource: "session",
	Actions: viewerForkActions}

// viewerSourceWriteRole binds prompting and stopping the shared Session.
var viewerSourceWriteRole = &remoteaccess.RemoteAccessRole{Name: "liveshare:viewer-source-write",
	Resource: "session", Actions: []string{ReaderWritePrompt, ReaderWriteCancel}}

// viewerChildRole binds prompting, stopping, and renaming one visible child.
var viewerChildRole = &remoteaccess.RemoteAccessRole{Name: "liveshare:viewer-child", Resource: "session",
	Actions: viewerChildActions}

// viewerWorkspaceRole follows one Workspace holding a visible Session.
var viewerWorkspaceRole = &remoteaccess.RemoteAccessRole{Name: "liveshare:viewer-workspace",
	Resource: "workspace", Actions: viewerWorkspaceActions}

// allowDecision is the shared allow decision.
var allowDecision = remoteaccess.RemoteAccessDecision{Kind: "allow"}

// viewerAnswer builds an allow or deny decision from one refusal reason.
func viewerAnswer(reason string) remoteaccess.RemoteAccessDecision {
	if reason == "" {
		return allowDecision
	}
	return remoteaccess.RemoteAccessDecision{Kind: "deny", Reason: reason}
}

// exposedEndpoints lists the methods one share may expose.
func exposedEndpoints(offered []ShareablePluginCatalog, access ViewerPluginAccess,
	policies []ViewerPluginPolicy) []string {
	if access == ViewerPluginAccessAll {
		exposed := []string{}
		for _, group := range offered {
			exposed = append(exposed, group.Endpoints...)
		}
		sort.Strings(exposed)
		return exposed
	}
	if access == ViewerPluginAccessNone || access == "" {
		return nil
	}
	offeredByPlugin := map[string][]string{}
	for _, group := range offered {
		offeredByPlugin[group.Plugin] = group.Endpoints
	}
	exposed := map[string]bool{}
	for _, policy := range policies {
		endpoints, ok := offeredByPlugin[policy.Plugin]
		if !ok {
			continue
		}
		named := endpoints
		if policy.Mode != "all" {
			named = nil
			if policy.Endpoints != nil {
				named = *policy.Endpoints
			}
		}
		for _, action := range endpoints {
			for _, candidate := range named {
				if candidate == action {
					exposed[action] = true
				}
			}
		}
	}
	out := make([]string, 0, len(exposed))
	for action := range exposed {
		out = append(out, action)
	}
	sort.Strings(out)
	return out
}

// servingShare reads the share one reader's call is decided against, or its
// refusal.
func servingShare(facts ViewerAccessFacts, shareID string, actor liveshareprotocol.ShareRpcActor) (*ForkShareState, string) {
	share := facts.Share(shareID)
	if share == nil {
		return nil, viewerShareNotFound
	}
	if share.Stopped {
		return nil, viewerShareStopped
	}
	if IsExpired(share.ExpiresAt, nowTime()) {
		return nil, viewerShareExpired
	}
	if !facts.ViewerAdmitted(shareID, actor) {
		return nil, viewerViewerNotAuthorized
	}
	return share, ""
}

// sourceWriteRefusal is why a reader may not prompt or stop the shared Session.
func sourceWriteRefusal(mode *ViewerSessionMode, confined bool) string {
	if mode == nil || !confined {
		return "source-write-unavailable"
	}
	return ""
}

// childWriteRefusal is why a reader may not prompt or stop one of its own
// forks.
func childWriteRefusal(child *ForkRecord, action string, concrete bool,
	allowsPrompt func() ForkPromptDecision) string {
	if child.RevokedAt != nil {
		return ForkPromptRefusalSourceRevoked
	}
	if action != ReaderWritePrompt || !concrete {
		return ""
	}
	decision := allowsPrompt()
	if decision.OK {
		return ""
	}
	return decision.Code
}

// drivableMode is the tier a share may be driven with.
func drivableMode(share *ForkShareState) *ViewerSessionMode { return share.SessionMode }

// ownFork reads the reader's own fork of this share one Session is.
func ownFork(facts ViewerAccessFacts, viewer ShareViewerPrincipal, sessionID string) *ForkRecord {
	child := facts.Forks.Find(sessionID)
	if child == nil || child.ShareID != viewer.ShareID {
		return nil
	}
	creatorKey := liveshareprotocol.IdentityKeyOf(liveshareprotocol.IdentityTriple{ProviderID: child.Creator.ProviderID,
		TenantID: child.Creator.TenantID, SubjectID: child.Creator.SubjectID})
	viewerKey := liveshareprotocol.IdentityKeyOf(liveshareprotocol.IdentityTriple{ProviderID: viewer.Actor.ProviderID,
		TenantID: viewer.Actor.TenantID, SubjectID: viewer.Actor.SubjectID})
	if creatorKey != viewerKey {
		return nil
	}
	return child
}

// foreignWriteRefusal is why a write names a Session that is neither the shared
// one nor one of the reader's own forks.
func foreignWriteRefusal(facts ViewerAccessFacts, viewer ShareViewerPrincipal, sessionID string) string {
	child := facts.Forks.Find(sessionID)
	if child != nil && child.ShareID == viewer.ShareID {
		return ForkPromptRefusalViewerMismatch
	}
	return ForkPromptRefusalUnknownChild
}

// ReaderWriteRefusal is the refusal code of one reader prompt or cancel, by the
// rules the policy's write bindings apply.
func ReaderWriteRefusal(facts ViewerAccessFacts, viewer ShareViewerPrincipal, action, sessionID string,
	concrete bool) string {
	share, refusal := servingShare(facts, viewer.ShareID, actorOf(viewer))
	if refusal != "" {
		return refusal
	}
	mode := drivableMode(share)
	contains := false
	for _, candidate := range share.SessionIDs {
		if candidate == sessionID {
			contains = true
			break
		}
	}
	if contains {
		return sourceWriteRefusal(mode, facts.SourceConfined(viewer.ShareID, sessionID))
	}
	child := ownFork(facts, viewer, sessionID)
	if child == nil {
		return foreignWriteRefusal(facts, viewer, sessionID)
	}
	return childWriteRefusal(child, action, concrete, func() ForkPromptDecision {
		return facts.Forks.AllowsPrompt(sessionID, ForkCreator{ProviderID: viewer.Actor.ProviderID,
			TenantID: viewer.Actor.TenantID, SubjectID: viewer.Actor.SubjectID})
	})
}

// explainReaderRefusal is why no binding allows one reader request.
func explainReaderRefusal(facts ViewerAccessFacts, request remoteaccess.RemoteAccessRequest) string {
	viewer := shareViewerOfPrincipal(request.Principal)
	share, refusal := servingShare(facts, viewer.ShareID, actorOf(viewer))
	if refusal != "" {
		return refusal
	}
	for _, resource := range request.Resources {
		if resource.Kind != "session" {
			continue
		}
		contains := false
		for _, sessionID := range share.SessionIDs {
			if sessionID == resource.ID {
				contains = true
				break
			}
		}
		if contains {
			continue
		}
		if request.Action == "session/fork" {
			return ForkRefusalSourceSessionMismatch
		}
		if request.Action == ReaderWritePrompt || request.Action == ReaderWriteCancel {
			return foreignWriteRefusal(facts, viewer, resource.ID)
		}
	}
	return ViewerReadOnlyCode
}

// shareViewerPolicy is the `share-viewer` policy this host registers.
type shareViewerPolicy struct {
	facts ViewerAccessFacts
}

// CreateViewerAccessPolicy builds the `share-viewer` policy for one host.
func CreateViewerAccessPolicy(facts ViewerAccessFacts) remoteaccess.RemoteAccessPolicy {
	return &shareViewerPolicy{facts: facts}
}

// Bindings lists the reader's bindings for one principal.
func (p *shareViewerPolicy) Bindings(principal remoteaccess.Principal) ([]remoteaccess.RemoteAccessBinding, error) {
	viewer := shareViewerOfPrincipal(principal)
	if viewer.Kind != ShareViewerKind {
		return nil, nil
	}
	facts := p.facts
	share, refusal := servingShare(facts, viewer.ShareID, actorOf(viewer))
	if refusal != "" {
		return nil, nil
	}
	mode := drivableMode(share)
	viewerActor := actorOf(viewer)
	sources := append([]string{}, share.SessionIDs...)
	// Revoked forks stay bound for reading, so the reader's snapshot states
	// them as read-only.
	children := []ForkRecord{}
	for _, child := range facts.Forks.ListForShare(viewer.ShareID) {
		creatorKey := liveshareprotocol.IdentityKeyOf(liveshareprotocol.IdentityTriple{ProviderID: child.Creator.ProviderID,
			TenantID: child.Creator.TenantID, SubjectID: child.Creator.SubjectID})
		viewerKey := liveshareprotocol.IdentityKeyOf(liveshareprotocol.IdentityTriple{ProviderID: viewerActor.ProviderID,
			TenantID: viewerActor.TenantID, SubjectID: viewerActor.SubjectID})
		if creatorKey == viewerKey {
			children = append(children, child)
		}
	}
	visible := map[string]bool{}
	for _, source := range sources {
		visible[source] = true
	}
	for _, child := range children {
		visible[child.ChildSessionID] = true
	}
	forkCondition := func(allowed bool, refused string) remoteaccess.RemoteAccessCondition {
		return func(remoteaccess.ConditionRequest) (remoteaccess.RemoteAccessDecision, error) {
			if allowed {
				return allowDecision, nil
			}
			return remoteaccess.RemoteAccessDecision{Kind: "deny", Reason: refused}, nil
		}
	}
	bindings := []remoteaccess.RemoteAccessBinding{
		{Role: viewerGlobalRole, Resource: remoteaccess.RemoteAccessResource{Kind: "global"}},
	}
	for _, source := range sources {
		source := source
		bindings = append(bindings,
			remoteaccess.RemoteAccessBinding{Role: viewerSessionReadRole,
				Resource: remoteaccess.RemoteAccessResource{Kind: "session", ID: source}},
			remoteaccess.RemoteAccessBinding{Role: viewerForkRole,
				Resource:  remoteaccess.RemoteAccessResource{Kind: "session", ID: source},
				Condition: forkCondition(share.AllowsFork, "fork-not-permitted")},
			remoteaccess.RemoteAccessBinding{Role: viewerSourceWriteRole,
				Resource: remoteaccess.RemoteAccessResource{Kind: "session", ID: source},
				Condition: func(remoteaccess.ConditionRequest) (remoteaccess.RemoteAccessDecision, error) {
					return viewerAnswer(sourceWriteRefusal(mode, facts.SourceConfined(viewer.ShareID, source))), nil
				}},
		)
	}
	for _, child := range children {
		child := child
		childID := child.ChildSessionID
		forkAllowed := child.RevokedAt == nil && share.AllowsFork
		forkRefused := "fork-not-permitted"
		if child.RevokedAt != nil {
			forkRefused = ForkPromptRefusalSourceRevoked
		}
		bindings = append(bindings,
			remoteaccess.RemoteAccessBinding{Role: viewerSessionReadRole,
				Resource: remoteaccess.RemoteAccessResource{Kind: "session", ID: childID}},
			remoteaccess.RemoteAccessBinding{Role: viewerForkRole,
				Resource:  remoteaccess.RemoteAccessResource{Kind: "session", ID: childID},
				Condition: forkCondition(forkAllowed, forkRefused)},
			remoteaccess.RemoteAccessBinding{Role: viewerChildRole,
				Resource: remoteaccess.RemoteAccessResource{Kind: "session", ID: childID},
				Condition: func(request remoteaccess.ConditionRequest) (remoteaccess.RemoteAccessDecision, error) {
					return viewerAnswer(childWriteRefusal(&child, request.Action, request.Args != nil,
						func() ForkPromptDecision {
							return facts.Forks.AllowsPrompt(child.ChildSessionID, ForkCreator{
								ProviderID: viewerActor.ProviderID, TenantID: viewerActor.TenantID,
								SubjectID: viewerActor.SubjectID})
						})), nil
				}},
		)
	}
	memberWorkspaces := []string{}
	if facts.Workspaces != nil {
		for _, workspace := range facts.Workspaces() {
			member := false
			for _, sessionID := range workspace.SessionIDs {
				if visible[sessionID] {
					member = true
					break
				}
			}
			if !member {
				continue
			}
			memberWorkspaces = append(memberWorkspaces, workspace.ID)
			bindings = append(bindings, remoteaccess.RemoteAccessBinding{Role: viewerWorkspaceRole,
				Resource: remoteaccess.RemoteAccessResource{Kind: "workspace", ID: workspace.ID}})
		}
	}
	// Exposed endpoints ride the resources the reader can already see, and they
	// are appended after every binding above, so a share that exposes none keeps
	// its previous binding order.
	var offered []ShareablePluginCatalog
	if facts.OfferedPlugins != nil {
		offered = facts.OfferedPlugins()
	}
	access := ViewerPluginAccessNone
	if share.ViewerPluginAccess != nil {
		access = *share.ViewerPluginAccess
	}
	exposed := exposedEndpoints(offered, access, share.ViewerPlugins)
	if len(exposed) > 0 {
		globalRole := &remoteaccess.RemoteAccessRole{Name: "liveshare:viewer-method-global", Resource: "global",
			Actions: exposed}
		bindings = append(bindings, remoteaccess.RemoteAccessBinding{Role: globalRole,
			Resource: remoteaccess.RemoteAccessResource{Kind: "global"}})
		sessionRole := &remoteaccess.RemoteAccessRole{Name: "liveshare:viewer-method-session", Resource: "session",
			Actions: exposed}
		for _, id := range append(append([]string{}, sources...), childIDs(children)...) {
			bindings = append(bindings, remoteaccess.RemoteAccessBinding{Role: sessionRole,
				Resource: remoteaccess.RemoteAccessResource{Kind: "session", ID: id}})
		}
		workspaceRole := &remoteaccess.RemoteAccessRole{Name: "liveshare:viewer-method-workspace",
			Resource: "workspace", Actions: exposed}
		for _, id := range memberWorkspaces {
			bindings = append(bindings, remoteaccess.RemoteAccessBinding{Role: workspaceRole,
				Resource: remoteaccess.RemoteAccessResource{Kind: "workspace", ID: id}})
		}
	}
	return bindings, nil
}

// Explain is the reason for a request no binding allows.
func (p *shareViewerPolicy) Explain(request remoteaccess.RemoteAccessRequest) (string, error) {
	return explainReaderRefusal(p.facts, request), nil
}

// childIDs lists the recorded children's session identities.
func childIDs(children []ForkRecord) []string {
	out := make([]string, 0, len(children))
	for _, child := range children {
		out = append(out, child.ChildSessionID)
	}
	return out
}

// shareViewerOfPrincipal reads the share reader one Principal names.
func shareViewerOfPrincipal(principal protocol.Principal) ShareViewerPrincipal {
	viewer := ShareViewerPrincipal{Kind: principal.Kind, ShareID: principal.ShareID}
	if principal.ShareActor != nil {
		viewer.Actor = ShareViewerActor{ProviderID: principal.ShareActor.ProviderID,
			TenantID: principal.ShareActor.TenantID, SubjectID: principal.ShareActor.SubjectID,
			DisplayName: principal.ShareActor.DisplayName}
	}
	return viewer
}

// nowTime is the wall clock this policy judges deadlines with.
func nowTime() time.Time { return time.Now() }

// actorOf reads the Relay actor one viewer principal carries.
func actorOf(viewer ShareViewerPrincipal) liveshareprotocol.ShareRpcActor {
	return liveshareprotocol.ShareRpcActor{ProviderID: viewer.Actor.ProviderID, TenantID: viewer.Actor.TenantID,
		SubjectID: viewer.Actor.SubjectID, DisplayName: viewer.Actor.DisplayName}
}
