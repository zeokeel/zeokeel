// Port of DSH packages/experimental/liveshare/tests/owner-share-operations.spec.ts
// (the operation-order and validation halves) plus the Remote descriptor parity
// check against the published lib/typert.remote-client.js.

package liveshare

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/experimental/liveshare-protocol"
	typertregistry "github.com/zeokeel/zeokeel/packages/typert/registry"
)

// stubRelay is the Relay authority reader as the operations read it.
type stubRelay struct {
	read     RelayAuthorityRead
	mode     *ViewerSessionMode
	admitted bool
}

func (r *stubRelay) ReadRelayAuthority(context.Context, OwnerShare) RelayAuthorityRead { return r.read }
func (r *stubRelay) DrivableModeOf(string) *ViewerSessionMode                          { return r.mode }
func (r *stubRelay) ViewerAdmitted(string, liveshareprotocol.ShareRpcActor) bool       { return r.admitted }
func (r *stubRelay) RefreshRelayAccess(context.Context, string) error                  { return nil }
func (r *stubRelay) ForgetRelayAccess(string)                                          {}
func (r *stubRelay) InvalidateRelayAccess(string, *bool)                               {}
func (r *stubRelay) ApplyRelayAccess(string, *liveshareprotocol.ShareAccessStateFrame) {}

// stubViewerRead records the lifecycle calls a share change makes.
type stubViewerRead struct {
	closed        []string
	cancelled     []string
	closeAllCalls int
}

func (r *stubViewerRead) Close()                    { r.closeAllCalls++ }
func (r *stubViewerRead) CloseShare(shareID string) { r.closed = append(r.closed, shareID) }
func (r *stubViewerRead) CancelPendingCalls(shareID string) {
	r.cancelled = append(r.cancelled, shareID)
}
func (r *stubViewerRead) RecheckAdmission(string) {}
func (r *stubViewerRead) CloseViewerStreams(string, liveshareprotocol.ShareRpcActor) int {
	return 0
}
func (r *stubViewerRead) Answer(context.Context, string, ViewerRequest,
	liveshareprotocol.ShareRpcActor) (ViewerAnswer, error) {
	return ViewerAnswer{}, nil
}

// stubForks records each share revocation.
type stubForks struct{ revoked []string }

func (f *stubForks) RevokeShare(_ context.Context, shareID, _ string) error {
	f.revoked = append(f.revoked, shareID)
	return nil
}
func (f *stubForks) Find(string) *ForkRecord                             { return nil }
func (f *stubForks) ListForCreator(ForkCreator) []ForkRecord             { return nil }
func (f *stubForks) ListForShare(string) []ForkRecord                    { return nil }
func (f *stubForks) AllowsPrompt(string, ForkCreator) ForkPromptDecision { return ForkPromptDecision{} }
func (f *stubForks) OperationOf(string) *ForkOperation                   { return nil }
func (f *stubForks) RecordOperation(ForkOperation) error                 { return nil }
func (f *stubForks) ReserveOperation(string, int64) error                { return nil }
func (f *stubForks) Record(ForkRecord) error                             { return nil }
func (f *stubForks) InstallEnforcement(string, ForkCeiling) bool         { return false }
func (f *stubForks) ReleaseEnforcement(string)                           {}
func (f *stubForks) EnforcementInstalled(string) bool                    { return false }
func (f *stubForks) EnforcedCeiling(string) *ForkCeiling                 { return nil }

type operationsHarness struct {
	operations  OwnerShareOperations
	shares      *OrderedMap[OwnerShare]
	pending     *OrderedMap[PendingRelayRemoval]
	tunnel      *stubTunnel
	relay       *stubRelay
	viewerRead  *stubViewerRead
	forks       *stubForks
	relayURL    *string
	credential  *StoredOwnerCredential
	held        bool
	persisted   int
	accessCalls int
	stateFile   string
	mu          sync.Mutex
}

func bootOperations(t *testing.T) *operationsHarness {
	t.Helper()
	dir := t.TempDir()
	relay := "https://relay.example"
	harness := &operationsHarness{
		shares:     NewOrderedMap[OwnerShare](),
		pending:    NewOrderedMap[PendingRelayRemoval](),
		tunnel:     &stubTunnel{},
		relay:      &stubRelay{read: RelayAuthorityRead{OK: true}, admitted: true},
		viewerRead: &stubViewerRead{},
		forks:      &stubForks{},
		relayURL:   &relay,
		credential: &StoredOwnerCredential{Relay: relay, Credential: "credential",
			ExpiresAt: stringPointer("2030-10-03T00:00:00.000Z")},
		stateFile: filepath.Join(dir, "owner-shares.json"),
	}
	view := SessionModeView
	harness.relay.mode = &view
	harness.operations = createOwnerShareOperations(OwnerShareOperationDeps{
		OwnerShares:       harness.shares,
		RelayFetch:        RelayFetchDefault,
		PendingRemovals:   harness.pending,
		OwnerStateHeld:    func() bool { return harness.held },
		AllowedSubjectIDs: []string{"deployment_viewer"},
		Forks:             harness.forks,
		ViewerRead:        harness.viewerRead,
		OfferedCapabilities: func() []ShareCapabilityGroup {
			return []ShareCapabilityGroup{{Plugin: "session", Endpoints: []string{"list", "get"}}}
		},
		Workspaces: func() []WorkspaceRef {
			return []WorkspaceRef{{ID: "workspace-one", SessionIDs: []string{"session-one", "session-two"}},
				{ID: "workspace-two", SessionIDs: []string{"session-other"}}}
		},
		Relay:          harness.relay,
		Tunnel:         harness.tunnel,
		EffectiveRelay: func() *string { return harness.relayURL },
		RelayState: func() OwnerRelayState {
			return OwnerRelayState{Override: harness.relayURL, Effective: harness.relayURL}
		},
		SelectRelayAddress: func(override *string) { harness.relayURL = override },
		BumpRelayRevision:  func() {},
		StoredCredential:   func() *StoredOwnerCredential { return harness.credential },
		PersistOwnerState: func() error {
			harness.persisted++
			return WriteOwnerState(harness.stateFile, harness.relayURL, "instance", harness.shares, harness.pending)
		},
		ApplySourceAccess:     func(context.Context, OwnerShare, string, string) error { return nil },
		SourceConfined:        func(string, string) bool { return true },
		AccessChanged:         func() { harness.accessCalls++ },
		CancelShareTurn:       func(string) {},
		ReconcileSourceAccess: func(string) {},
		CancelChildTurns:      func(string, *liveshareprotocol.ShareRpcActor) {},
	})
	return harness
}

func remoteCode(t *testing.T, err error) string {
	t.Helper()
	failure := gateway.RemoteErrorOf(err)
	if failure == nil {
		t.Fatalf("expected a Remote failure, got %v", err)
	}
	return failure.Code
}

func TestCreateShareOrder(t *testing.T) {
	h := bootOperations(t)
	ctx := context.Background()
	if _, err := h.operations.Create(ctx, CreateShareRequest{}); remoteCode(t, err) != CodeMissingSessionID {
		t.Fatalf("missing session error = %v", err)
	}
	// The address gate runs before the credential gate.
	h.relayURL = nil
	if _, err := h.operations.Create(ctx, CreateShareRequest{SessionID: "session-one"}); remoteCode(t, err) != CodeRelayURLRequired {
		t.Fatalf("missing relay error = %v", err)
	}
	h.relayURL = stringPointer("https://relay.example")
	// Without a registrable credential nothing can be published.
	h.credential = nil
	_, err := h.operations.Create(ctx, CreateShareRequest{SessionID: "session-one"})
	if remoteCode(t, err) != CodeOwnerLoginRequired {
		t.Fatalf("missing credential error = %v", err)
	}
	failure := gateway.RemoteErrorOf(err)
	if identity, ok := failure.Details["identity"].(OwnerIdentityStatus); !ok || identity.State != OwnerIdentityUnverified {
		t.Fatalf("details = %v", failure.Details)
	}
	h.credential = &StoredOwnerCredential{Relay: "https://relay.example", Credential: "credential"}
	minutes := 0.0
	if _, err := h.operations.Create(ctx, CreateShareRequest{SessionID: "session-one", TTLMinutes: &minutes}); remoteCode(t, err) != CodeInvalidTTL {
		t.Fatalf("ttl error = %v", err)
	}
	ten := 10.0
	title := "Review"
	fork := true
	write := string(SessionModeWrite)
	subjects := []string{"named_viewer"}
	created, err := h.operations.Create(ctx, CreateShareRequest{SessionID: "session-one", SessionTitle: &title,
		TTLMinutes: &ten, AllowsFork: &fork, SessionMode: &write, AllowedSubjectIDs: &subjects})
	if err != nil {
		t.Fatal(err)
	}
	if created.ShareID == "" || created.SessionID != "session-one" || created.SessionMode != string(SessionModeWrite) ||
		created.Access.Mode != "open" || !created.Access.BroadenedByDeploymentSubjects || !created.Access.IdentityKeyACL {
		t.Fatalf("created = %+v", created)
	}
	if len(created.Access.ShareAllowedSubjectIDs) != 2 {
		t.Fatalf("subjects = %v", created.Access.ShareAllowedSubjectIDs)
	}
	stored, ok := h.shares.Get(created.ShareID)
	if !ok || !stored.Online || stored.SessionMode != SessionModeWrite || !stored.AllowsFork || stored.ExpiresAt == nil {
		t.Fatalf("stored = %+v", stored)
	}
	if h.persisted != 1 || len(h.tunnel.sent) != 1 || h.tunnel.sent[0].Type != "add-share" ||
		h.tunnel.sent[0].Share == nil || h.tunnel.sent[0].Share.ShareID != created.ShareID {
		t.Fatalf("persisted = %d, sent = %+v", h.persisted, h.tunnel.sent)
	}
	if _, err := os.Stat(h.stateFile); err != nil {
		t.Fatalf("state file: %v", err)
	}
}

func TestCreateShareRemovesTheRegistrationWhenTheRelayRefuses(t *testing.T) {
	h := bootOperations(t)
	reason := "relay refused registration status=401"
	h.tunnel.wait = &ShareWaitResult{OK: false, Error: &reason}
	_, err := h.operations.Create(context.Background(), CreateShareRequest{SessionID: "session-one"})
	if remoteCode(t, err) != CodeRelayUnavailable {
		t.Fatalf("error = %v", err)
	}
	failure := gateway.RemoteErrorOf(err)
	if failure.Message != reason || failure.Details["reason"] != reason {
		t.Fatalf("failure = %+v", failure)
	}
	if len(h.tunnel.sent) != 2 || h.tunnel.sent[1].Type != "remove-share" || h.shares.Len() != 0 {
		t.Fatalf("sent = %+v, shares = %d", h.tunnel.sent, h.shares.Len())
	}
}

func TestOwnerStateGateRefusesEveryWrite(t *testing.T) {
	h := bootOperations(t)
	h.held = true
	ctx := context.Background()
	cases := []error{}
	_, err := h.operations.Create(ctx, CreateShareRequest{SessionID: "session-one"})
	cases = append(cases, err)
	_, err = h.operations.AddSessions(ctx, AddShareSessionsRequest{ShareID: "share", SessionIDs: []string{"s"}})
	cases = append(cases, err)
	_, err = h.operations.Stop(ctx, StopShareRequest{ShareID: "share"})
	cases = append(cases, err)
	_, err = h.operations.UpdatePermissions(ctx, UpdateSharePermissionsRequest{ShareID: "share", AllowsFork: boolPointer(true)})
	cases = append(cases, err)
	_, err = h.operations.SetCapabilities(ctx, SetShareCapabilitiesRequest{ShareID: "share"})
	cases = append(cases, err)
	_, err = h.operations.SetRelay(ctx, SetRelayRequest{})
	cases = append(cases, err)
	_, err = h.operations.Audit(ctx, ShareAuditRequest{ShareID: "share"})
	cases = append(cases, err)
	_, err = h.operations.TestPublish(ctx, TestPublishRequest{SessionID: "session-one"})
	cases = append(cases, err)
	for _, err := range cases {
		if remoteCode(t, err) != CodeOwnerStateHeld {
			t.Fatalf("error = %v", err)
		}
	}
	// Reads stay available so the owner can see what is shared.
	if _, err := h.operations.List(ctx); err != nil {
		t.Fatal(err)
	}
}

func boolPointer(value bool) *bool { return &value }

func seedShare(t *testing.T, h *operationsHarness, shareID string) OwnerShare {
	t.Helper()
	share := OwnerShare{ShareID: shareID, SessionIDs: []string{"session-one"}, SessionTitle: "Title",
		AccessMode: "open", Link: "https://relay.example/?shareId=" + shareID, Relay: "https://relay.example",
		GatewayToken: "token", AllowedSubjectIDs: []string{}, Revision: 1,
		CreatedAt: "2026-10-01T00:00:00.000Z", SessionMode: SessionModeView, Online: true}
	h.shares.Set(shareID, share)
	return share
}

func TestAddSessionsValidations(t *testing.T) {
	h := bootOperations(t)
	ctx := context.Background()
	seedShare(t, h, "share-one")
	if _, err := h.operations.AddSessions(ctx, AddShareSessionsRequest{}); remoteCode(t, err) != CodeMissingShareID {
		t.Fatalf("missing share error = %v", err)
	}
	if _, err := h.operations.AddSessions(ctx, AddShareSessionsRequest{ShareID: "share-one"}); remoteCode(t, err) != CodeMissingSessionIDs {
		t.Fatalf("missing ids error = %v", err)
	}
	if _, err := h.operations.AddSessions(ctx, AddShareSessionsRequest{ShareID: "share-one", SessionIDs: []string{""}}); remoteCode(t, err) != CodeMissingSessionIDs {
		t.Fatalf("empty id error = %v", err)
	}
	if _, err := h.operations.AddSessions(ctx, AddShareSessionsRequest{ShareID: "absent", SessionIDs: []string{"s"}}); remoteCode(t, err) != CodeShareNotFound {
		t.Fatalf("unknown share error = %v", err)
	}
	// A repeated call is idempotent.
	answer, err := h.operations.AddSessions(ctx, AddShareSessionsRequest{ShareID: "share-one", SessionIDs: []string{"session-one"}})
	if err != nil || len(answer.SessionIDs) != 1 {
		t.Fatalf("answer = %+v %v", answer, err)
	}
	// A Session from another workspace would widen the reach beyond one root.
	if _, err := h.operations.AddSessions(ctx, AddShareSessionsRequest{ShareID: "share-one", SessionIDs: []string{"session-other"}}); remoteCode(t, err) != CodeSessionWorkspaceMismatch {
		t.Fatalf("mismatch error = %v", err)
	}
	answer, err = h.operations.AddSessions(ctx, AddShareSessionsRequest{ShareID: "share-one", SessionIDs: []string{"session-two"}})
	if err != nil || len(answer.SessionIDs) != 2 {
		t.Fatalf("answer = %+v %v", answer, err)
	}
	if h.accessCalls != 1 {
		t.Fatalf("access changes = %d", h.accessCalls)
	}
}

func TestStopOrdersTheLocalRevocationBeforeTheRelay(t *testing.T) {
	h := bootOperations(t)
	h.tunnel.deleteOK = true
	seedShare(t, h, "share-one")
	seedShare(t, h, "share-two")
	result, err := h.operations.Stop(context.Background(), StopShareRequest{ShareID: "share-one"})
	if err != nil || !result.OK || result.Relay != nil {
		t.Fatalf("result = %+v %v", result, err)
	}
	if len(h.tunnel.sent) != 1 || h.tunnel.sent[0].Type != "remove-share" {
		t.Fatalf("sent = %+v", h.tunnel.sent)
	}
	if len(h.viewerRead.closed) != 1 || h.viewerRead.closed[0] != "share-one" {
		t.Fatalf("closed = %v", h.viewerRead.closed)
	}
	if len(h.forks.revoked) != 1 || h.forks.revoked[0] != "share-one" {
		t.Fatalf("revoked = %v", h.forks.revoked)
	}
	if h.shares.Has("share-one") || !h.shares.Has("share-two") {
		t.Fatalf("shares = %v", h.shares.Keys())
	}
	// A second stop names no share any more.
	if _, err := h.operations.Stop(context.Background(), StopShareRequest{ShareID: "share-one"}); remoteCode(t, err) != CodeShareNotFound {
		t.Fatalf("second stop error = %v", err)
	}
}

func TestStopKeepsTheRelayRowWhenItCannotBeDeleted(t *testing.T) {
	h := bootOperations(t)
	h.tunnel.deleteOK = false
	seedShare(t, h, "share-one")
	result, err := h.operations.Stop(context.Background(), StopShareRequest{ShareID: "share-one"})
	if err != nil || !result.OK || result.Relay == nil || *result.Relay != "unreachable" {
		t.Fatalf("result = %+v %v", result, err)
	}
	removal, ok := h.pending.Get("share-one")
	if !ok || removal.GatewayToken != "token" {
		t.Fatalf("pending = %+v", removal)
	}
}

func TestUpdatePermissions(t *testing.T) {
	h := bootOperations(t)
	ctx := context.Background()
	seedShare(t, h, "share-one")
	if _, err := h.operations.UpdatePermissions(ctx, UpdateSharePermissionsRequest{ShareID: ""}); remoteCode(t, err) != CodeMissingShareID {
		t.Fatalf("missing share error = %v", err)
	}
	if _, err := h.operations.UpdatePermissions(ctx, UpdateSharePermissionsRequest{ShareID: "share-one"}); remoteCode(t, err) != CodeMissingPermission {
		t.Fatalf("missing permission error = %v", err)
	}
	bad := 0.0
	if _, err := h.operations.UpdatePermissions(ctx, UpdateSharePermissionsRequest{ShareID: "share-one", TTLMinutes: &bad, TTLPresent: true}); remoteCode(t, err) != CodeInvalidTTL {
		t.Fatalf("ttl error = %v", err)
	}
	fork := true
	answer, err := h.operations.UpdatePermissions(ctx, UpdateSharePermissionsRequest{ShareID: "share-one", AllowsFork: &fork})
	if err != nil || !answer.AllowsFork {
		t.Fatalf("answer = %+v %v", answer, err)
	}
	stored, _ := h.shares.Get("share-one")
	if !stored.AllowsFork || stored.Revision != 2 {
		t.Fatalf("stored = %+v", stored)
	}
	// Turning the fork switch back off revokes the children.
	off := false
	if _, err := h.operations.UpdatePermissions(ctx, UpdateSharePermissionsRequest{ShareID: "share-one", AllowsFork: &off}); err != nil {
		t.Fatal(err)
	}
	if len(h.forks.revoked) != 1 {
		t.Fatalf("revoked = %v", h.forks.revoked)
	}
	// null clears the deadline; a number sets one.
	ten := 10.0
	answer, err = h.operations.UpdatePermissions(ctx, UpdateSharePermissionsRequest{ShareID: "share-one", TTLMinutes: &ten, TTLPresent: true})
	if err != nil || answer.ExpiresAt == nil {
		t.Fatalf("answer = %+v %v", answer, err)
	}
	answer, err = h.operations.UpdatePermissions(ctx, UpdateSharePermissionsRequest{ShareID: "share-one", TTLPresent: true})
	if err != nil || answer.ExpiresAt != nil {
		t.Fatalf("answer = %+v %v", answer, err)
	}
}

func TestSetCapabilitiesValidatesAgainstTheLiveCatalog(t *testing.T) {
	h := bootOperations(t)
	ctx := context.Background()
	seedShare(t, h, "share-one")
	unknown := []ViewerPluginPolicy{{Plugin: "nobody", Mode: "all"}}
	if _, err := h.operations.SetCapabilities(ctx, SetShareCapabilitiesRequest{ShareID: "share-one", ViewerPlugins: &unknown}); remoteCode(t, err) != CodeUnknownPlugin {
		t.Fatalf("unknown plugin error = %v", err)
	}
	wrong := []string{"delete"}
	notOffered := []ViewerPluginPolicy{{Plugin: "session", Mode: "selected", Endpoints: &wrong}}
	if _, err := h.operations.SetCapabilities(ctx, SetShareCapabilitiesRequest{ShareID: "share-one", ViewerPlugins: &notOffered}); remoteCode(t, err) != CodeEndpointNotOffered {
		t.Fatalf("endpoint error = %v", err)
	}
	selected := []ViewerPluginPolicy{{Plugin: "session", Mode: "selected", Endpoints: &[]string{"get", "list"}}}
	answer, err := h.operations.SetCapabilities(ctx, SetShareCapabilitiesRequest{ShareID: "share-one", ViewerPlugins: &selected})
	if err != nil || answer.ViewerPluginAccess != ViewerPluginAccessCustom || len(answer.ViewerPlugins) != 1 {
		t.Fatalf("answer = %+v %v", answer, err)
	}
	stored, _ := h.shares.Get("share-one")
	if stored.ViewerPluginAccess == nil || *stored.ViewerPluginAccess != ViewerPluginAccessCustom ||
		stored.ViewerPlugins[0].Endpoints == nil || (*stored.ViewerPlugins[0].Endpoints)[0] != "get" {
		t.Fatalf("stored = %+v", stored)
	}
	// all/none clear the per-plugin policies.
	all := ViewerPluginAccessAll
	answer, err = h.operations.SetCapabilities(ctx, SetShareCapabilitiesRequest{ShareID: "share-one", ViewerPluginAccess: &all})
	if err != nil || answer.ViewerPluginAccess != ViewerPluginAccessAll || len(answer.ViewerPlugins) != 0 {
		t.Fatalf("answer = %+v %v", answer, err)
	}
}

func TestSetRelayNormalizesAndClears(t *testing.T) {
	h := bootOperations(t)
	ctx := context.Background()
	slashes := "https://relay.example/base/?query=1#fragment"
	answer, err := h.operations.SetRelay(ctx, SetRelayRequest{RelayURL: &slashes})
	if err != nil || answer.Effective == nil || *answer.Effective != "https://relay.example/base" {
		t.Fatalf("answer = %+v %v", answer, err)
	}
	invalid := "ftp://relay.example"
	if _, err := h.operations.SetRelay(ctx, SetRelayRequest{RelayURL: &invalid}); remoteCode(t, err) != CodeInvalidRelayURL {
		t.Fatalf("invalid relay error = %v", err)
	}
	answer, err = h.operations.SetRelay(ctx, SetRelayRequest{RelayURL: nil})
	if err != nil || answer.Effective != nil || answer.Override != nil {
		t.Fatalf("answer = %+v %v", answer, err)
	}
}

func TestIdentityAndConnectivityGates(t *testing.T) {
	h := bootOperations(t)
	ctx := context.Background()
	relay := h.relayURL
	h.relayURL = nil
	if _, err := h.operations.Identity(ctx, OwnerIdentityRequest{}); remoteCode(t, err) != CodeRelayURLRequired {
		t.Fatalf("identity error = %v", err)
	}
	if view := h.operations.TestRelay(ctx); !view.Blocking || view.Error == nil ||
		*view.Error != "no Liveshare server address is saved" {
		t.Fatalf("testRelay = %+v", view)
	}
	bad := "not-a-relay"
	if _, err := h.operations.Identity(ctx, OwnerIdentityRequest{Relay: &bad}); remoteCode(t, err) != CodeInvalidRelay {
		t.Fatalf("invalid relay error = %v", err)
	}
	h.relayURL = relay
	status, err := h.operations.Identity(ctx, OwnerIdentityRequest{})
	if err != nil || status.State != OwnerIdentityVerified || status.Relay != *relay {
		t.Fatalf("identity = %+v %v", status, err)
	}
	if view := h.operations.TestRelay(ctx); !view.OK {
		t.Fatalf("testRelay = %+v", view)
	}
	if _, err := h.operations.TestPublish(ctx, TestPublishRequest{}); remoteCode(t, err) != CodeMissingSessionID {
		t.Fatalf("testPublish error = %v", err)
	}
	publish, err := h.operations.TestPublish(ctx, TestPublishRequest{SessionID: "session-one"})
	if err != nil || !publish.OK {
		t.Fatalf("publish = %+v %v", publish, err)
	}
	if offers := h.operations.Capabilities(); len(offers.Capabilities) != 1 {
		t.Fatalf("capabilities = %+v", offers)
	}
}

func TestLiveshareSharesRemoteSurface(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if fiber, err := root.Plugin(typertregistry.Plugin{}, nil); err != nil || fiber.State() != cordis.Active {
		t.Fatalf("typert registry: %v", err)
	}
	// The surface is static (gateway.Declare); registering it here is what a
	// mounted entry does, and the assertions below still read the descriptors
	// the registry committed.
	if _, err := gateway.Register(root, liveshareSharesMethods...); err != nil {
		t.Fatal(err)
	}
	typert, ok := cordis.Get(root, typertregistry.Key)
	if !ok {
		t.Fatal("typert registry is not provided")
	}
	local := typert.Local()
	want := map[string]struct {
		params       int
		cancellation bool
	}{
		"liveshareShares/create":            {1, false},
		"liveshareShares/addSessions":       {1, false},
		"liveshareShares/list":              {0, false},
		"liveshareShares/reconnect":         {1, false},
		"liveshareShares/stop":              {1, false},
		"liveshareShares/updatePermissions": {1, false},
		"liveshareShares/setCapabilities":   {1, false},
		"liveshareShares/capabilities":      {0, false},
		"liveshareShares/relay":             {0, false},
		"liveshareShares/setRelay":          {1, false},
		"liveshareShares/identity":          {1, false},
		"liveshareShares/audit":             {1, false},
		"liveshareShares/testRelay":         {0, false},
		"liveshareShares/testPublish":       {1, false},
	}
	for endpoint, expected := range want {
		descriptor := local.Get(endpoint)
		if descriptor == nil {
			t.Fatalf("%s is not registered", endpoint)
		}
		if descriptor.Service != ServiceName || descriptor.Namespace != ServiceName || descriptor.Mode != "" {
			t.Fatalf("%s descriptor = %+v", endpoint, descriptor)
		}
		if len(descriptor.Parameters) != expected.params {
			t.Fatalf("%s parameters = %+v", endpoint, descriptor.Parameters)
		}
		if expected.params == 1 && descriptor.Parameters[0].Wire != "request" {
			t.Fatalf("%s parameter wire = %q", endpoint, descriptor.Parameters[0].Wire)
		}
		if (descriptor.Cancellation != nil) != expected.cancellation {
			t.Fatalf("%s cancellation = %+v", endpoint, descriptor.Cancellation)
		}
	}
	// The published descriptor file names exactly these endpoints.
	published := publishedRemoteEndpoints(t)
	for endpoint := range want {
		if !published[endpoint] {
			t.Fatalf("%s is missing from the published descriptor", endpoint)
		}
	}
	if len(published) != len(want) {
		t.Fatalf("published endpoints = %d, ported = %d", len(published), len(want))
	}
}

// publishedRemoteEndpoints reads the endpoint names out of the published
// lib/typert.remote-client.js.
func publishedRemoteEndpoints(t *testing.T) map[string]bool {
	t.Helper()
	path := filepath.Join("..", "..", "..", "frontend", "node_modules", "@deepseek-ai",
		"dsh-experimental-liveshare", "lib", "typert.remote-client.js")
	content, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("the published liveshare package is not installed: %v", err)
	}
	endpoints := map[string]bool{}
	text := string(content)
	for _, line := range strings.Split(text, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "'liveshareShares/") {
			continue
		}
		trimmed := strings.TrimSpace(line)
		if index := strings.Index(trimmed, "':"); index > 0 {
			endpoints[trimmed[1:index]] = true
		}
	}
	if len(endpoints) == 0 {
		t.Fatalf("no endpoints parsed from %s", path)
	}
	return endpoints
}
