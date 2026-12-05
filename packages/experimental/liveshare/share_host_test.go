// Integration coverage for the assembled share host: one owner operation now
// publishes through a loopback Relay instead of answering the wave-1
// "Relay unavailable" contract.

package liveshare

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"

	"github.com/coder/websocket"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/experimental/liveshare-protocol"
)

// shareRelay is one loopback Relay: it upgrades gateway sockets and answers the
// plain HTTP endpoints the host probes.
type shareRelay struct {
	server   *httptest.Server
	mu       sync.Mutex
	upgrades []string
	status   int
	body     string
}

func newShareRelay(t *testing.T) *shareRelay {
	t.Helper()
	relay := &shareRelay{status: 200, body: `{}`}
	relay.server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("Upgrade") == "websocket" {
			relay.mu.Lock()
			relay.upgrades = append(relay.upgrades, request.URL.RawQuery)
			relay.mu.Unlock()
			conn, err := websocket.Accept(writer, request, &websocket.AcceptOptions{InsecureSkipVerify: true})
			if err != nil {
				return
			}
			// Keep the admitted socket open until the worker closes it.
			ctx := context.Background()
			for {
				if _, _, readErr := conn.Read(ctx); readErr != nil {
					return
				}
			}
		}
		relay.mu.Lock()
		status, body := relay.status, relay.body
		relay.mu.Unlock()
		writer.Header().Set("content-type", "application/json")
		writer.WriteHeader(status)
		_, _ = writer.Write([]byte(body))
	}))
	t.Cleanup(relay.server.Close)
	return relay
}

func (r *shareRelay) URL() string { return r.server.URL }

func (r *shareRelay) Set(status int, body string) {
	r.mu.Lock()
	r.status, r.body = status, body
	r.mu.Unlock()
}

func (r *shareRelay) Upgrades() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string{}, r.upgrades...)
}

// bootShareHost assembles the Relay authority, supervisor, and operations the
// plugin's Activate assembles, over one loopback Relay.
func bootShareHost(t *testing.T, relay *shareRelay) (OwnerShareOperations, *OrderedMap[OwnerShare],
	*TunnelSupervisor, *StoredOwnerCredential) {
	t.Helper()
	shares := NewOrderedMap[OwnerShare]()
	pending := NewOrderedMap[PendingRelayRemoval]()
	forks := NewForkRegistry(t.TempDir() + "/forks.json")
	credential := &StoredOwnerCredential{Relay: normalizeRelayOrSelf(relay.URL()), Credential: "credential-1",
		DisplayName: stringPointer("Owner Name")}
	relayAddress := relay.URL()
	var viewerRead ViewerReadService = &stubViewerRead{}
	authority := NewRelayAuthority(RelayAuthorityDeps{OwnerShares: shares, Disposed: func() bool { return false },
		Forks: forks, ViewerRead: func() ViewerReadService { return viewerRead }, AccessChanged: func() {},
		CancelShareTurn: func(string) {}, CancelChildTurns: func(string, *liveshareprotocol.ShareRpcActor) {},
		ScheduleShareExpiry: func(OwnerShare) {}, ReconcileSourceAccess: func(string) {}})
	fetch := CreateRelayTransport(ProcessRelayEnvironment).Fetch
	supervisor := NewTunnelSupervision(TunnelSupervisionDeps{Ctx: cordis.Root(), RelayFetch: fetch,
		OwnerShares: shares, PendingRemovals: pending, InstanceID: "instance-1",
		AllowedSubjectIDs: []string{"deployment-subject"}, Relay: authority,
		ViewerRead: func() ViewerReadService { return viewerRead }, AccessChanged: func() {},
		CancelShareTurn: func(string) {}, ReconcileSourceAccess: func(string) {},
		CancelChildTurns: func(string, *liveshareprotocol.ShareRpcActor) {}, Disposed: func() bool { return false },
		OwnerCredentialFile: t.TempDir() + "/owner-credential.json",
		StoredCredential:    func() *StoredOwnerCredential { return credential },
		SetStoredCredential: func(value *StoredOwnerCredential) { credential = value },
		PersistOwnerState:   func() error { return nil }, Logger: silentLogger{}})
	t.Cleanup(func() { _ = supervisor.Dispose(nil) })
	operations := createOwnerShareOperations(OwnerShareOperationDeps{OwnerShares: shares, RelayFetch: fetch,
		PendingRemovals: pending, OwnerStateHeld: func() bool { return false },
		AllowedSubjectIDs: []string{"deployment-subject"}, Forks: forks, ViewerRead: viewerRead,
		OfferedCapabilities: func() []ShareCapabilityGroup { return nil },
		Workspaces: func() []WorkspaceRef {
			return []WorkspaceRef{{ID: "workspace-1", SessionIDs: []string{"session-1"}}}
		},
		Relay: authority, Tunnel: supervisor, EffectiveRelay: func() *string { return &relayAddress },
		RelayState:         func() OwnerRelayState { return OwnerRelayState{Override: &relayAddress, Effective: &relayAddress} },
		SelectRelayAddress: func(*string) {}, BumpRelayRevision: func() {},
		StoredCredential:  func() *StoredOwnerCredential { return credential },
		PersistOwnerState: func() error { return nil },
		ApplySourceAccess: func(context.Context, OwnerShare, string, string) error { return nil },
		SourceConfined:    func(string, string) bool { return true }, AccessChanged: func() {},
		CancelShareTurn: func(string) {}, ReconcileSourceAccess: func(string) {},
		CancelChildTurns: func(string, *liveshareprotocol.ShareRpcActor) {}})
	return operations, shares, supervisor, credential
}

func TestCreatePublishesThroughTheLoopbackRelay(t *testing.T) {
	relay := newShareRelay(t)
	operations, shares, _, _ := bootShareHost(t, relay)
	created, err := operations.Create(context.Background(), CreateShareRequest{SessionID: "session-1"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if created.ShareID == "" || created.SessionID != "session-1" || created.SessionMode != string(SessionModeView) {
		t.Fatalf("created = %+v", created)
	}
	// The worker registered the share with the Relay, carrying the share id and
	// the owner's switch.
	upgrades := relay.Upgrades()
	if len(upgrades) != 1 {
		t.Fatalf("upgrades = %v", upgrades)
	}
	query, err := url.ParseQuery(upgrades[0])
	if err != nil {
		t.Fatal(err)
	}
	if query.Get("shareId") != created.ShareID || query.Get("sessionId") != "session-1" ||
		query.Get("accessMode") != "open" || query.Get("sessionMode") != "view" ||
		query.Get("ownerDisplayName") != "Owner Name" {
		t.Fatalf("registration = %v", query)
	}
	// The share is stored, online, and listed back.
	stored, ok := shares.Get(created.ShareID)
	if !ok || !stored.Online || stored.Link != relay.URL()+"/?shareId="+jsEncodeURIComponent(created.ShareID) {
		t.Fatalf("stored = %+v", stored)
	}
	list, err := operations.List(context.Background())
	if err != nil || len(list.Shares) != 1 || list.Shares[0].ShareID != created.ShareID {
		t.Fatalf("list = %+v %v", list, err)
	}
	// testRelay reaches the address instead of answering relay-unavailable.
	view := operations.TestRelay(context.Background())
	if !view.OK || !view.HTTPReachable || view.Blocking {
		t.Fatalf("testRelay = %+v", view)
	}
	// A publish check forwards the Relay's decision.
	relay.Set(200, `{"ok":false,"code":"gateway authentication required"}`)
	publish, err := operations.TestPublish(context.Background(), TestPublishRequest{SessionID: "session-1"})
	if err != nil || publish.OK || !publish.Blocking || publish.Error == nil {
		t.Fatalf("testPublish = %+v %v", publish, err)
	}
	// Stopping the share removes it locally and tells the Relay.
	relay.Set(200, `{}`)
	if _, err := operations.Stop(context.Background(), StopShareRequest{ShareID: created.ShareID}); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if _, ok := shares.Get(created.ShareID); ok {
		t.Fatal("the stopped share is still listed")
	}
}

func TestCreateStillRequiresAVerifiedCredential(t *testing.T) {
	relay := newShareRelay(t)
	operations, _, _, credential := bootShareHost(t, relay)
	expired := "2020-01-01T00:00:00.000Z"
	credential.ExpiresAt = &expired
	_, err := operations.Create(context.Background(), CreateShareRequest{SessionID: "session-1"})
	if err == nil {
		t.Fatal("create accepted an expired credential")
	}
	if len(relay.Upgrades()) != 0 {
		t.Fatal("a refused create still registered a share")
	}
}
