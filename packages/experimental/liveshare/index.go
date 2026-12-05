// Port of DSH packages/experimental/liveshare/src/index.ts and the assembly in
// src/host/share-host.ts.
//
// The owner-side Liveshare Web bundle plugin: owner sign-in routes, the
// share-management Remote, and the gateway lifetime. The plugin's DSH `name` is
// `liveshare-share-host`, its one injected service is `connection`, and its
// config is the plain object the bundle patch builds from `process.env.*` (DSH
// declares no Schemastery schema for it, so neither does this port).

package liveshare

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/api/remote-access"
	"github.com/zeokeel/zeokeel/packages/boot/plugin-manager"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/experimental/liveshare-protocol"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/packages/typert/registry"
	"github.com/zeokeel/zeokeel/packages/util/home-paths"
	"github.com/zeokeel/zeokeel/packages/workspace/workspace"
)

// PluginName is the Cordis plugin name DSH exports as `name`.
const PluginName = "liveshare-share-host"

// ownerCredentialFilename is the default credential file name, stored beside the
// owner state file.
const ownerCredentialFilename = "owner-credential.json"

// forkRegistryFilename is the default fork registry file name, beside the owner
// state file.
const forkRegistryFilename = "forks.json"

// Config is the host plugin configuration: the owner identity shares are created
// under and the owner-local files that retain shares and the credential across
// restarts. The public Relay address is not configuration: the owner saves it in
// the Share dialog.
type Config struct {
	// AllowedSubjectIDs are the provider subject ids allowed to view every share
	// created by this host.
	AllowedSubjectIDs        []string
	OwnerIdentityProvider    *string
	OwnerIdentityTenant      *string
	OwnerIdentitySubject     *string
	OwnerIdentityDisplayName *string
	// OwnerStateFile is the owner-local JSON file retaining share metadata and
	// gateway tokens across host restarts.
	OwnerStateFile *string
	// OwnerCredentialFile holds the Relay-issued credential, which is why it is
	// written with owner-only permissions and never reported.
	OwnerCredentialFile *string
}

// Plugin is the `liveshare-share-host` plugin.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return PluginName }

// Inject is DSH `inject = ['connection']`.
func (*Plugin) Inject() []string { return []string{connection.ServiceName} }

// PublishedShareState is the share state one viewer request is decided against.
func PublishedShareState(share OwnerShare) ForkShareState {
	mode := share.SessionMode
	state := ForkShareState{ShareID: share.ShareID, SessionIDs: append([]string{}, share.SessionIDs...),
		AllowsFork: share.AllowsFork, ViewerAdmitted: true, Stopped: false, SessionMode: &mode,
		ExpiresAt: share.ExpiresAt, ViewerPlugins: share.ViewerPlugins, ViewerPluginAccess: share.ViewerPluginAccess}
	return state
}

// Activate implements cordis.Plugin.
func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := parseConfig(value)
	if err != nil {
		return err
	}
	conn, err := ctx.Require(connection.Key)
	if err != nil {
		return err
	}
	ownerIdentity, err := ownerIdentityFromConfig(config)
	if err != nil {
		return err
	}
	allowedSubjectIDs := append([]string{}, config.AllowedSubjectIDs...)
	for _, subject := range allowedSubjectIDs {
		if subject == "" {
			return errors.New("liveshare-share-host: allowedSubjectIds must not contain an empty subject")
		}
	}
	ownerStateFile := firstNonEmpty(orEmpty(config.OwnerStateFile), orEmpty(envValue("LIVESHARE_OWNER_STATE_FILE")), defaultOwnerStateFile())
	if ownerStateFile == "" {
		return errors.New("liveshare-share-host: ownerStateFile must not be empty")
	}
	state, err := LoadOwnerState(ownerStateFile)
	if err != nil {
		return err
	}
	// One host owns this state at a time: a second host that restored the same
	// shares reads the records and publishes nothing.
	var claim *OwnerHostClaim
	ownerHostClaim, claimErr := ClaimOwnerHost(filepath.Dir(ownerStateFile), OwnerHostClaimOptions{})
	var held *OwnerHostClaimHeldError
	switch {
	case claimErr == nil:
		claim = ownerHostClaim
	case errors.As(claimErr, &held):
		ctx.Logger().Warn("[liveshare] the owner state is held by dsh pid "+itoa(held.HolderPid)+
			"; this instance reads the shares without registering them", nil)
	default:
		return claimErr
	}
	claimReleasedByTeardown := false
	if claim != nil {
		held := claim
		if _, err := ctx.EffectLabeled("liveshare-share-host: owner state claim", func() cordis.Effect {
			return cordis.Effect{cordis.CleanupOf(func() {
				if !claimReleasedByTeardown {
					held.Release()
				}
			})}
		}); err != nil {
			return err
		}
	}
	ownsOwnerState := func() bool { return claim != nil && claim.Holds() }
	ownerCredentialFile := firstNonEmpty(orEmpty(config.OwnerCredentialFile), orEmpty(envValue("LIVESHARE_OWNER_CREDENTIAL_FILE")),
		filepath.Join(filepath.Dir(ownerStateFile), ownerCredentialFilename))
	// Children of this host's shares, kept beside the owner state so a restart
	// still knows whose they are and whether their share has stopped allowing
	// forking.
	forks := NewForkRegistry(filepath.Join(filepath.Dir(ownerStateFile), forkRegistryFilename))
	stored := LoadOwnerCredential(ownerCredentialFile)
	// The owner's saved address is the only address in force.
	relayOverride := state.RelayURL
	effectiveRelay := relayOverride
	relayRevision := 0
	currentRelay := func() *string {
		if effectiveRelay == nil {
			return nil
		}
		normalized, err := NormalizeRelayURL(*effectiveRelay)
		if err != nil {
			return nil
		}
		return &normalized
	}
	captureOwnerOperation := func() OwnerOperation {
		return OwnerOperation{Relay: currentRelay(), RelayRevision: relayRevision, InstanceKey: state.InstanceID}
	}
	disposed := false
	ownerOperationCurrent := func(operation OwnerOperation) bool {
		relay := currentRelay()
		if disposed || operation.RelayRevision != relayRevision || operation.InstanceKey != state.InstanceID {
			return false
		}
		if operation.Relay == nil || relay == nil {
			return operation.Relay == nil && relay == nil
		}
		return *operation.Relay == *relay
	}
	persistOwnerState := func() error {
		return WriteOwnerState(ownerStateFile, relayOverride, state.InstanceID, state.Shares, state.PendingRemovals)
	}
	relayState := func() OwnerRelayState {
		if relayOverride == nil {
			return OwnerRelayState{}
		}
		override := *relayOverride
		return OwnerRelayState{Override: &override, Effective: &override}
	}
	selectRelayAddress := func(override *string) {
		relayOverride = override
		effectiveRelay = override
	}
	// One Relay transport owned by this host (DSH createRelayTransport).
	relayTransport := CreateRelayTransport(ProcessRelayEnvironment)
	relayFetch := relayTransport.Fetch

	var ownerProviderID, ownerTenantID *string
	if ownerIdentity != nil {
		providerID := ownerIdentity.ProviderID
		tenantID := ownerIdentity.TenantID
		ownerProviderID = &providerID
		ownerTenantID = &tenantID
	}
	accessChanged := func() {
		if service, ok := cordis.Get(ctx, remoteaccess.Key); ok && service != nil {
			service.Invalidate(nil)
		}
	}

	// The reader, the source-access layers, the Relay authority, and the worker
	// supervisor reference each other only while answering a request, so the
	// declarations below break the construction cycle exactly as DSH's closure
	// order does.
	var sourceAccess SourceAccess
	var viewerRead ViewerReadService
	var relay RelayAuthority
	var tunnel *TunnelSupervisor

	cancelShareTurn := func(shareID string) {
		if sourceAccess != nil {
			sourceAccess.CancelShareTurn(shareID)
		}
	}
	cancelChildTurns := func(shareID string, viewer *liveshareprotocol.ShareRpcActor) {
		if sourceAccess != nil {
			sourceAccess.CancelChildTurns(shareID, viewer)
		}
	}
	reconcileSourceAccess := func(sessionID string) {
		if sourceAccess != nil {
			sourceAccess.ReconcileSessionAccess(sessionID)
		}
	}
	scheduleShareExpiry := func(share OwnerShare) {
		if tunnel != nil {
			tunnel.ScheduleShareExpiry(share)
		}
	}

	relay = NewRelayAuthority(RelayAuthorityDeps{OwnerShares: state.Shares, RelayFetch: relayFetch,
		Disposed: func() bool { return disposed }, Forks: forks, OwnerIdentity: ownerIdentity,
		AllowedSubjectIDs: allowedSubjectIDs,
		ViewerRead:        func() ViewerReadService { return viewerRead },
		AccessChanged:     accessChanged, CancelShareTurn: cancelShareTurn, CancelChildTurns: cancelChildTurns,
		ScheduleShareExpiry: scheduleShareExpiry, ReconcileSourceAccess: reconcileSourceAccess,
		Logger: cordisLogger{logger: ctx.Logger()}})

	// The turn each Session is running and whether a share viewer started it.
	viewerTurns := map[string]viewerTurnRecord{}
	var viewerTurnsMu sync.Mutex
	noteViewerTurn := func(sessionID string, turn int, viewerStarted bool) {
		viewerTurnsMu.Lock()
		defer viewerTurnsMu.Unlock()
		current, ok := viewerTurns[sessionID]
		if !ok || current.turn != turn {
			viewerTurns[sessionID] = viewerTurnRecord{turn: turn, confined: viewerStarted}
			return
		}
		if !current.confined && viewerStarted {
			current.confined = true
			viewerTurns[sessionID] = current
		}
	}
	turnIsViewerDriven := func(sessionID string) bool {
		viewerTurnsMu.Lock()
		defer viewerTurnsMu.Unlock()
		record, ok := viewerTurns[sessionID]
		return !ok || record.confined
	}
	confinedExecution := func(execution ForkToolExecution) bool {
		live, ok := execution.Agent.(agent.Agent)
		if !ok || live == nil {
			return true
		}
		viewerTurnsMu.Lock()
		defer viewerTurnsMu.Unlock()
		record, ok := viewerTurns[string(live.ID())]
		return !ok || record.confined
	}

	tunnel = NewTunnelSupervision(TunnelSupervisionDeps{Ctx: ctx, RelayFetch: relayFetch, OwnerShares: state.Shares,
		PendingRemovals: state.PendingRemovals, InstanceID: state.InstanceID, AllowedSubjectIDs: allowedSubjectIDs,
		OwnerProviderID: ownerProviderID, OwnerTenantID: ownerTenantID, OwnerIdentity: ownerIdentity,
		Relay: relay, ViewerRead: func() ViewerReadService { return viewerRead }, AccessChanged: accessChanged,
		CancelShareTurn: cancelShareTurn, ReconcileSourceAccess: reconcileSourceAccess,
		CancelChildTurns: cancelChildTurns, Disposed: func() bool { return disposed },
		OwnerCredentialFile: ownerCredentialFile, StoredCredential: func() *StoredOwnerCredential { return stored },
		SetStoredCredential: func(credential *StoredOwnerCredential) { stored = credential },
		PersistOwnerState:   persistOwnerState, Logger: cordisLogger{logger: ctx.Logger()}})

	sourceAccess = NewSourceAccess(SourceAccessDeps{Ctx: ctx, OwnerShares: state.Shares, Forks: forks, Relay: relay,
		Disposed: func() bool { return disposed }, AccessChanged: accessChanged,
		ConfinedExecution: confinedExecution, TurnIsViewerDriven: turnIsViewerDriven,
		Logger: cordisLogger{logger: ctx.Logger()}})

	shareFactsOf := func(shareID string) *ForkShareState {
		share, ok := state.Shares.Get(shareID)
		if !ok {
			return nil
		}
		facts := PublishedShareState(share)
		if mode := relay.DrivableModeOf(shareID); mode != nil {
			facts.SessionMode = mode
		}
		facts.AllowsFork = share.AllowsFork
		return &facts
	}
	sourceConfined := func(shareID, sessionID string) bool { return sourceAccess.Confined(shareID, sessionID) }

	// Bundle titles preferred over a component package's own title; filled once
	// the plugin manager answers.
	var bundleTitlesMu sync.RWMutex
	bundleTitles := map[string]BundleTitleEntry{}
	if manager, ok := cordis.Get(ctx, pluginmanager.Key); ok && manager != nil {
		go func() {
			titles := BundleTitlesOf(pluginManagerTitleSource{manager: manager})
			bundleTitlesMu.Lock()
			bundleTitles = titles
			bundleTitlesMu.Unlock()
		}()
	}
	offeredCapabilities := func() []ShareCapabilityGroup {
		var local = typertLocal(ctx)
		return ShareableViewerCatalog(local, func(packageName string) PluginMetadata {
			bundleTitlesMu.RLock()
			entry, ok := bundleTitles[packageName]
			bundleTitlesMu.RUnlock()
			if !ok {
				return ReadPluginMetadata(packageName)
			}
			metadata := PluginMetadata{Package: &packageName, Titles: entry.Titles, Bundle: entry.Name, Core: entry.Core}
			return metadata
		})
	}

	accessFacts := ViewerAccessFacts{Share: shareFactsOf,
		ViewerAdmitted: func(shareID string, actor liveshareprotocol.ShareRpcActor) bool {
			if _, ok := state.Shares.Get(shareID); !ok {
				return false
			}
			return relay.ViewerAdmitted(shareID, actor)
		},
		SourceConfined: sourceConfined, Forks: forks,
		Workspaces: func() []WorkspaceRef {
			if registry, ok := cordis.Get(ctx, workspace.Key); ok && registry != nil {
				entries, err := registry.List()
				if err != nil {
					return nil
				}
				refs := make([]WorkspaceRef, 0, len(entries))
				for _, entry := range entries {
					members := entry.SessionIDs()
					sessionIDs := make([]string, 0, len(members))
					for _, id := range members {
						sessionIDs = append(sessionIDs, string(id))
					}
					refs = append(refs, WorkspaceRef{ID: string(entry.ID()), SessionIDs: sessionIDs})
				}
				return refs
			}
			return nil
		},
		OfferedPlugins: offeredCapabilities,
	}
	if _, err := ctx.Inject([]string{remoteaccess.ServiceName}, func(scope cordis.Context) error {
		service, ok := cordis.Get(scope, remoteaccess.Key)
		if !ok || service == nil {
			return nil
		}
		_, err := service.RegisterPolicy(scope, ShareViewerKind, CreateViewerAccessPolicy(accessFacts))
		return err
	}); err != nil {
		return err
	}

	viewerRead = CreateViewerReadService(ViewerReadDeps{Context: ctx, Connection: conn,
		Gateway: gatewayWireStream(ctx),
		SharedSessionIDs: func(shareID string) []string {
			share, ok := state.Shares.Get(shareID)
			if !ok {
				return nil
			}
			return share.SessionIDs
		},
		Forks:       forks,
		ForkStateOf: shareFactsOf,
		ViewerStillAdmitted: func(shareID string, viewer liveshareprotocol.ShareRpcActor) bool {
			if _, ok := state.Shares.Get(shareID); !ok {
				return false
			}
			return relay.ViewerAdmitted(shareID, viewer)
		},
		RefreshAdmission: func(shareID string, signal context.Context) error {
			if signal != nil {
				return relay.RefreshRelayAccess(signal, shareID)
			}
			return relay.RefreshRelayAccess(context.Background(), shareID)
		},
		WriteRefusal: func(viewer ShareViewerPrincipal, action, sessionID string, concrete bool) string {
			return ReaderWriteRefusal(accessFacts, viewer, action, sessionID, concrete)
		},
		AccessChanged:  accessChanged,
		SourceConfined: sourceConfined,
		SourceRefusal: func(shareID, sessionID string) string {
			return sourceAccess.RefusalOf(shareID, sessionID)
		},
		PrepareSource: func(_ context.Context, sessionID string) error {
			return sourceAccess.PrepareSourceSession(context.Background(), sessionID, WriteAccessTriggerPrompt)
		},
		PrepareSourceForReader: func(shareID string) { sourceAccess.PrepareSourceForReader(shareID) },
		EnforceChild: func(_ context.Context, childSessionID string, write bool) (func(), error) {
			return InstallHostForkEnforcement(ctx, childSessionID, ForkEnforcementHost{Forks: forks,
				Describe: sourceAccess.ForkToolPaths, Write: write,
				Authorized: func(tool string) bool { return sourceAccess.ChildToolAuthorized(childSessionID, tool) },
				RefreshAuthorized: func(c context.Context) error {
					child := forks.Find(childSessionID)
					if child == nil {
						return errors.New("fork-unknown-child")
					}
					return relay.RefreshRelayAccess(c, child.ShareID)
				}}, nil)
		},
		PrepareChild: func(_ context.Context, childSessionID string) error {
			if err := PreflightForkChild(ctx, childSessionID); err != nil {
				return err
			}
			return ActivateSession(ctx, childSessionID)
		},
		Debug: envFlag("LIVESHARE_VIEWER_DEBUG"),
		ReadAsset: func(path string, peer connection.PeerScope) (ViewerAnswer, error) {
			return ReadViewerAsset(ctx, path, peer)
		}})

	// A child created in an earlier process is not enforced by anything yet: its
	// guard died with that process. Every entered agent is announced on
	// `agent/created` before creation resolves, and a child this host recorded
	// gets its limit installed there.
	if _, err := agent.OnCreated(ctx, func(c context.Context, payload agent.CreatedPayload) error {
		if payload.Agent == nil {
			return nil
		}
		childSessionID := string(payload.Agent.ID())
		// A shared Session is the other case this listener covers: it must carry
		// the layer that confines an externally driven turn before it is
		// published.
		var published *OwnerShare
		for _, candidate := range state.Shares.Values() {
			for _, id := range candidate.SessionIDs {
				if id == childSessionID {
					copied := candidate
					published = &copied
					break
				}
			}
			if published != nil {
				break
			}
		}
		if published != nil {
			sourceAccess.Apply(c, *published, childSessionID, &SessionReady{Context: payload.Agent.Ctx(),
				Session: payload.Agent.Session()}, WriteAccessTriggerPublish)
		}
		record := forks.Find(childSessionID)
		if record == nil {
			return nil
		}
		if record.RevokedAt != nil {
			return errors.New("fork " + childSessionID + " came from a share that is no longer active")
		}
		share, ok := state.Shares.Get(record.ShareID)
		write := false
		if ok {
			if mode := relay.DrivableModeOf(share.ShareID); mode != nil && *mode == SessionModeWrite {
				write = true
			}
		}
		dispose, err := InstallHostForkEnforcement(ctx, childSessionID, ForkEnforcementHost{Forks: forks,
			Describe: sourceAccess.ForkToolPaths, Write: write,
			Authorized: func(tool string) bool { return sourceAccess.ChildToolAuthorized(childSessionID, tool) },
			RefreshAuthorized: func(c context.Context) error {
				return relay.RefreshRelayAccess(c, record.ShareID)
			}}, nil)
		if err != nil || dispose == nil {
			return errors.New("fork " + childSessionID + " could not be given read-only limits")
		}
		// The limit lives exactly as long as the agent that carries it.
		if _, effectErr := payload.Agent.Ctx().Effect(func() cordis.Effect {
			return cordis.Effect{cordis.CleanupOf(dispose)}
		}); effectErr != nil {
			dispose()
			return effectErr
		}
		return nil
	}); err != nil {
		return err
	}

	// Admission belongs to this share's source or this actor's recorded fork.
	externalTargetAllowed := func(sessionID string, origin viewerOrigin) bool {
		share, ok := state.Shares.Get(origin.shareID)
		if !ok || !relay.ViewerAdmitted(origin.shareID, origin.actor) {
			return false
		}
		for _, id := range share.SessionIDs {
			if id == sessionID {
				return relay.DrivableModeOf(origin.shareID) != nil
			}
		}
		child := forks.Find(sessionID)
		return child != nil && child.ShareID == origin.shareID &&
			actorIdentityKey(childCreator(*child)) == actorIdentityKey(origin.actor) &&
			sourceAccess.ChildToolAuthorized(sessionID, "read")
	}
	// A reader's input is re-checked here rather than before it entered the
	// queue: the step about to run reads the viewer from each entering message's
	// own source.
	if _, err := agent.OnPreStep(ctx, func(c context.Context, payload agent.PreStepPayload,
		next func() (agent.PreStepDecision, error)) (agent.PreStepDecision, error) {
		decision, err := next()
		if err != nil || decision.Kind != agent.DecisionEnter {
			return decision, err
		}
		sessionID := ""
		if payload.Agent != nil {
			sessionID = string(payload.Agent.ID())
		}
		child := forks.Find(sessionID)
		requests := []viewerOrigin{}
		for _, message := range decision.Messages {
			if message.Source.Kind != "user" {
				continue
			}
			if origin, ok := shareViewerFromSource(message.Source); ok {
				requests = append(requests, origin)
			}
		}
		shareIDs := map[string]bool{}
		for _, origin := range requests {
			shareIDs[origin.shareID] = true
		}
		if child != nil {
			shareIDs[child.ShareID] = true
		}
		for shareID := range shareIDs {
			if err := relay.RefreshRelayAccess(c, shareID); err != nil {
				// Missing authoritative admission refuses queued input without
				// entering a model step.
				return agent.PreStepDecision{Kind: agent.DecisionReject}, nil
			}
		}
		if child != nil && !sourceAccess.ChildToolAuthorized(child.ChildSessionID, "read") {
			return agent.PreStepDecision{Kind: agent.DecisionReject}, nil
		}
		for _, origin := range requests {
			if !externalTargetAllowed(sessionID, origin) {
				return agent.PreStepDecision{Kind: agent.DecisionReject}, nil
			}
		}
		noteViewerTurn(sessionID, payload.Turn, len(requests) > 0)
		return decision, nil
	}); err != nil {
		return err
	}

	// A restored share keeps its own deadline. Only the holder arms it.
	if ownsOwnerState() {
		for _, share := range state.Shares.Values() {
			tunnel.ScheduleShareExpiry(share)
		}
	}
	// A host that starts with write-mode shares installs their access layers
	// before serving any request for them.
	for _, share := range state.Shares.Values() {
		for _, sessionID := range share.SessionIDs {
			sourceAccess.Apply(context.Background(), share, sessionID, nil, WriteAccessTriggerRestore)
		}
	}
	// Reconnecting a share, refreshing its title, and probing or claiming at the
	// Relay all need an address the owner saved.
	if effectiveRelay != nil && ownsOwnerState() {
		for _, share := range state.Shares.Values() {
			tunnel.Send(liveshareprotocol.TunnelWorkerCommand{Type: "add-share", Share: tunnel.ShareSpec(share, stored)})
		}
		go func() { _ = tunnel.ReconcileShareTitles(context.Background()) }()
		startupRelay, err := NormalizeRelayURL(*effectiveRelay)
		if err == nil {
			startupCredential := stored
			go func() {
				outcome, claimErr := tunnel.ClaimOwnedShares(context.Background(), startupRelay,
					tunnel.ClaimableCredentialForRelay(startupRelay))
				if claimErr == nil && !disposed && outcome != nil {
					if stored == startupCredential {
						tunnel.setClaim(startupRelay, outcome)
					}
				}
			}()
			go func() { _ = tunnel.ProbeRelayCredentialSupport(context.Background(), startupRelay) }()
		}
	}

	operations := createOwnerShareOperations(OwnerShareOperationDeps{
		OwnerShares:         state.Shares,
		RelayFetch:          relayFetch,
		PendingRemovals:     state.PendingRemovals,
		OwnerStateHeld:      func() bool { return !ownsOwnerState() },
		AllowedSubjectIDs:   allowedSubjectIDs,
		Forks:               forks,
		ViewerRead:          viewerRead,
		OfferedCapabilities: offeredCapabilities,
		Workspaces: func() []WorkspaceRef {
			return accessFacts.Workspaces()
		},
		Relay:              relay,
		Tunnel:             tunnel,
		EffectiveRelay:     func() *string { return effectiveRelay },
		RelayState:         relayState,
		SelectRelayAddress: selectRelayAddress,
		BumpRelayRevision:  func() { relayRevision++ },
		StoredCredential:   func() *StoredOwnerCredential { return stored },
		PersistOwnerState:  persistOwnerState,
		ApplySourceAccess: func(_ context.Context, share OwnerShare, sessionID string, trigger string) error {
			accessTrigger := WriteAccessTrigger(trigger)
			if accessTrigger == "" {
				accessTrigger = WriteAccessTriggerPrompt
			}
			sourceAccess.Apply(context.Background(), share, sessionID, nil, accessTrigger)
			return nil
		},
		SourceConfined:        sourceConfined,
		AccessChanged:         accessChanged,
		CancelShareTurn:       cancelShareTurn,
		ReconcileSourceAccess: reconcileSourceAccess,
		CancelChildTurns:      cancelChildTurns,
	})
	shares := NewLiveshareShares(ctx, operations)
	if _, err := gateway.Register(ctx, liveshareSharesMethods...); err != nil {
		return err
	}
	authorizations := NewOwnerAuthorizations()
	cleanupRoutes, err := RegisterOwnerHTTPRoutes(OwnerHTTPRouteDeps{
		Context:               ctx,
		Connection:            conn,
		RelayFetch:            relayFetch,
		Tunnel:                tunnel,
		CaptureOwnerOperation: captureOwnerOperation,
		OwnerOperationCurrent: ownerOperationCurrent,
		OwnerAuthorizations:   authorizations,
		OwnerCredentialFile:   ownerCredentialFile,
		StoredCredential:      func() *StoredOwnerCredential { return stored },
		SetStoredCredential:   func(credential *StoredOwnerCredential) { stored = credential },
		OwnerStateHeld:        func() bool { return !ownsOwnerState() },
		Disposed:              func() bool { return disposed },
	})
	if err != nil {
		return err
	}
	if _, err := ctx.EffectLabeled("liveshare-share-host: owner sign-in routes", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(cleanupRoutes)}
	}); err != nil {
		return err
	}
	if _, err := ctx.EffectLabeled("liveshare-share-host: disposal", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() {
			for _, shareID := range state.Shares.Keys() {
				sourceAccess.CancelShareTurn(shareID)
				sourceAccess.CancelChildTurns(shareID, nil)
			}
			disposed = true
			_ = tunnel.Dispose(func() {
				if viewerRead != nil {
					viewerRead.Close()
				}
			})
			relayTransport.Close()
			claimReleasedByTeardown = true
			if claim != nil {
				claim.Release()
			}
		})}
	}); err != nil {
		return err
	}
	// One attempt at startup: a host that restarted with rows still owed
	// delivers them as soon as it can.
	if ownsOwnerState() {
		tunnel.FlushPendingRemovals()
	}
	_, err = ctx.Provide(Key, shares)
	return err
}

// viewerTurnRecord is one Session's running turn and its origin.
type viewerTurnRecord struct {
	turn     int
	confined bool
}

// viewerOrigin is the share and reader one entering message names.
type viewerOrigin struct {
	shareID string
	actor   liveshareprotocol.ShareRpcActor
}

// shareViewerFromSource reads the share reader one message source names.
func shareViewerFromSource(source llm.MessageSource) (viewerOrigin, bool) {
	if len(source.Raw) == 0 {
		return viewerOrigin{}, false
	}
	var record map[string]any
	if json.Unmarshal(source.Raw, &record) != nil {
		return viewerOrigin{}, false
	}
	principal, ok := asRecordValue(record["principal"])
	if !ok {
		return viewerOrigin{}, false
	}
	if kind, _ := principal["kind"].(string); kind != ShareViewerKind {
		return viewerOrigin{}, false
	}
	shareID, _ := principal["shareId"].(string)
	actorRecord, _ := asRecordValue(principal["actor"])
	actor := liveshareprotocol.ShareRpcActor{}
	actor.ProviderID, _ = actorRecord["providerId"].(string)
	actor.TenantID, _ = actorRecord["tenantId"].(string)
	actor.SubjectID, _ = actorRecord["subjectId"].(string)
	if displayName, ok := actorRecord["displayName"].(string); ok && displayName != "" {
		actor.DisplayName = &displayName
	}
	if shareID == "" || actor.ProviderID == "" || actor.SubjectID == "" {
		return viewerOrigin{}, false
	}
	return viewerOrigin{shareID: shareID, actor: actor}, true
}

// childCreator reads one recorded child's creator identity.
func childCreator(record ForkRecord) liveshareprotocol.ShareRpcActor {
	return liveshareprotocol.ShareRpcActor{ProviderID: record.Creator.ProviderID, TenantID: record.Creator.TenantID,
		SubjectID: record.Creator.SubjectID}
}

// cordisLogger adapts the Cordis logger to the diagnostic interfaces this
// package uses; the log text is already rendered by the call sites.
type cordisLogger struct{ logger *cordis.Logger }

// Warn implements Logger and WorkerLogger.
func (l cordisLogger) Warn(msg string, _ ...any) {
	if l.logger != nil {
		l.logger.Warn(msg, nil)
	}
}

// Info implements Logger and WorkerLogger.
func (l cordisLogger) Info(msg string, _ ...any) {
	if l.logger != nil {
		l.logger.Info(msg, nil)
	}
}

// Error implements Logger.
func (l cordisLogger) Error(msg string, _ ...any) {
	if l.logger != nil {
		l.logger.Error(msg, nil)
	}
}

// pluginManagerTitleSource adapts the plugin manager's bundle listing to the
// title reader.
type pluginManagerTitleSource struct {
	manager interface {
		ListBundles() ([]pluginmanager.BundleInfo, error)
	}
}

// ListBundles converts one bundle listing to the titles this module reads.
func (s pluginManagerTitleSource) ListBundles() ([]BundleTitleBundle, error) {
	if s.manager == nil {
		return nil, nil
	}
	bundles, err := s.manager.ListBundles()
	if err != nil {
		return nil, err
	}
	out := make([]BundleTitleBundle, 0, len(bundles))
	for _, bundle := range bundles {
		entry := BundleTitleBundle{Name: bundle.Name}
		if bundle.Meta != nil {
			title := bundle.Meta.TitleText()
			var value any
			if title.IsPlain() {
				value = title.Text
			} else {
				locales := map[string]string{}
				for _, locale := range title.Locales {
					locales[locale.Language] = locale.Text
				}
				value = locales
			}
			entry.Meta = &BundleTitleMeta{Title: value}
		}
		for _, row := range bundle.Rows {
			entry.Rows = append(entry.Rows, BundleTitleRow{ModuleName: row.ModuleName})
		}
		out = append(out, entry)
	}
	return out, nil
}

// typertLocal reads the local Typert registry of ctx's kernel root.
func typertLocal(ctx cordis.Context) *registry.LocalRegistry {
	return registry.Of(ctx).Local()
}

// gatewayWireStream reads the gateway's carrier-facing stream opener.
func gatewayWireStream(ctx cordis.Context) gateway.TypertGatewayWireStream {
	if service, ok := cordis.Get(ctx, gateway.Key); ok && service != nil {
		return service.WireStream()
	}
	return nil
}

// parseConfig reads the config object the bundle patch builds.
func parseConfig(value cordis.Value) (Config, error) {
	config := Config{}
	// A patch read from a YAML/JSON file builds an ordered session-format
	// object (D12); its members read exactly like a plain Go map's.
	record, ok := sf.Members(value)
	if !ok {
		return config, nil
	}
	if list, ok := record["allowedSubjectIds"].([]any); ok {
		for _, entry := range list {
			subject, ok := entry.(string)
			if !ok {
				return config, errors.New("liveshare-share-host: allowedSubjectIds must be string subjects")
			}
			config.AllowedSubjectIDs = append(config.AllowedSubjectIDs, subject)
		}
	}
	config.OwnerIdentityProvider = optionalString(record["ownerIdentityProvider"])
	config.OwnerIdentityTenant = optionalString(record["ownerIdentityTenant"])
	config.OwnerIdentitySubject = optionalString(record["ownerIdentitySubject"])
	config.OwnerIdentityDisplayName = optionalString(record["ownerIdentityDisplayName"])
	config.OwnerStateFile = optionalString(record["ownerStateFile"])
	config.OwnerCredentialFile = optionalString(record["ownerCredentialFile"])
	return config, nil
}

// ownerIdentityFromConfig resolves the owner identity this host registers with.
func ownerIdentityFromConfig(config Config) (*liveshareprotocol.IdentityActor, error) {
	providerID := nonEmptyString(config.OwnerIdentityProvider)
	tenantID := nonEmptyString(config.OwnerIdentityTenant)
	subjectID := nonEmptyString(config.OwnerIdentitySubject)
	if providerID == nil && tenantID == nil && subjectID == nil {
		return nil, nil
	}
	if providerID == nil || tenantID == nil || subjectID == nil {
		return nil, errors.New("liveshare-share-host: ownerIdentity fields require provider, tenant, and subject")
	}
	displayName := subjectID
	if configured := nonEmptyString(config.OwnerIdentityDisplayName); configured != nil {
		displayName = configured
	}
	return &liveshareprotocol.IdentityActor{
		IdentityTriple: liveshareprotocol.IdentityTriple{ProviderID: *providerID, TenantID: *tenantID, SubjectID: *subjectID},
		DisplayName:    *displayName,
	}, nil
}

// defaultOwnerStateFile is `join(dshHome, 'liveshare', 'owner-shares.json')`.
func defaultOwnerStateFile() string {
	return filepath.Join(homepaths.ResolveDshHome("", nil), "liveshare", "owner-shares.json")
}

func envValue(name string) *string {
	value, ok := os.LookupEnv(name)
	if !ok || value == "" {
		return nil
	}
	return &value
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// orEmpty reads one optional string as "" (DSH `nonEmpty(...) ?? fallback`).
func orEmpty(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func nonEmptyString(value *string) *string {
	if value == nil || *value == "" {
		return nil
	}
	return value
}

// itoa writes one small integer (log text only).
func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	digits := []byte{}
	negative := value < 0
	if negative {
		value = -value
	}
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	if negative {
		return "-" + string(digits)
	}
	return string(digits)
}
