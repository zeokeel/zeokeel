// Port of DSH's owner-gateway worker and host/tunnel-worker supervision tests
// over a loopback Relay: no external network is touched.

package liveshare

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/experimental/liveshare-protocol"
)

// loopbackRelay is one Relay accepting a gateway WebSocket upgrade.
type loopbackRelay struct {
	server  *httptest.Server
	mu      sync.Mutex
	query   map[string][]string
	headers http.Header
	path    string
	status  int
	conns   chan *websocket.Conn
	conn    *websocket.Conn
}

func newLoopbackRelay(t *testing.T) *loopbackRelay {
	t.Helper()
	relay := &loopbackRelay{conns: make(chan *websocket.Conn, 4)}
	relay.server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		relay.mu.Lock()
		relay.query = request.URL.Query()
		relay.headers = request.Header.Clone()
		relay.path = request.URL.Path
		status := relay.status
		relay.mu.Unlock()
		if status != 0 && status != http.StatusSwitchingProtocols {
			writer.WriteHeader(status)
			return
		}
		conn, err := websocket.Accept(writer, request, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		relay.mu.Lock()
		relay.conn = conn
		relay.mu.Unlock()
		relay.conns <- conn
	}))
	t.Cleanup(relay.server.Close)
	return relay
}

func (r *loopbackRelay) URL() string { return r.server.URL }

func (r *loopbackRelay) SetStatus(status int) {
	r.mu.Lock()
	r.status = status
	r.mu.Unlock()
}

func (r *loopbackRelay) LastHandshake() (map[string][]string, http.Header, string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.query, r.headers.Clone(), r.path
}

func (r *loopbackRelay) AwaitConn(t *testing.T) *websocket.Conn {
	t.Helper()
	select {
	case conn := <-r.conns:
		return conn
	case <-time.After(5 * time.Second):
		t.Fatal("the worker never reached the Relay")
		return nil
	}
}

func (r *loopbackRelay) Send(t *testing.T, conn *websocket.Conn, text string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := conn.Write(ctx, websocket.MessageText, []byte(text)); err != nil {
		t.Fatalf("write: %v", err)
	}
}

func (r *loopbackRelay) ReadFrame(t *testing.T, conn *websocket.Conn) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	return string(data)
}

// eventSink collects worker events.
type eventSink struct {
	mu     sync.Mutex
	events []liveshareprotocol.TunnelWorkerEvent
	wake   chan struct{}
}

func newEventSink() *eventSink { return &eventSink{wake: make(chan struct{}, 64)} }

func (s *eventSink) add(event liveshareprotocol.TunnelWorkerEvent) {
	s.mu.Lock()
	s.events = append(s.events, event)
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *eventSink) await(t *testing.T, kind string) liveshareprotocol.TunnelWorkerEvent {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		s.mu.Lock()
		for _, event := range s.events {
			if event.Type == kind {
				s.mu.Unlock()
				return event
			}
		}
		s.mu.Unlock()
		select {
		case <-s.wake:
		case <-deadline:
			s.mu.Lock()
			seen := append([]liveshareprotocol.TunnelWorkerEvent{}, s.events...)
			s.mu.Unlock()
			t.Fatalf("event %s not received; saw %+v", kind, seen)
		}
	}
}

func (s *eventSink) list() []liveshareprotocol.TunnelWorkerEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]liveshareprotocol.TunnelWorkerEvent{}, s.events...)
}

func gatewaySpec(relay string) *liveshareprotocol.TunnelShareSpec {
	mode := string(SessionModeView)
	allowsFork := true
	credential := "credential-1"
	spec := &liveshareprotocol.TunnelShareSpec{ShareID: "share-1", SessionID: "session-1",
		SessionTitle: "Shared", Relay: relay, GatewayToken: "gateway-token", OwnerDisplayName: "Owner",
		OwnerCredential: &credential, AllowedSubjectIDs: []string{"subject-a"}, AllowsFork: &allowsFork,
		SessionMode: &mode}
	spec.AccessMode = liveshareprotocol.AccessModeOpen
	return spec
}

func TestGatewayWorkerRegistersAndAnswersOneRead(t *testing.T) {
	relay := newLoopbackRelay(t)
	sink := newEventSink()
	worker := NewTunnelWorker(TunnelWorkerOptions{Command: GatewayWorkerCommand(""), Logger: silentLogger{}})
	worker.OnEvent(sink.add)
	worker.Start()
	defer worker.Stop()
	worker.Send(liveshareprotocol.TunnelWorkerCommand{Type: "add-share", Share: gatewaySpec(relay.URL())})
	sink.await(t, "share-connected")
	query, headers, path := relay.LastHandshake()
	if path != "/__tunnel_gateway__" {
		t.Fatalf("path = %s", path)
	}
	value := func(name string) string {
		if entries := query[name]; len(entries) > 0 {
			return entries[0]
		}
		return ""
	}
	if value("shareId") != "share-1" || value("sessionId") != "session-1" ||
		value("accessMode") != "open" || value("sessionMode") != "view" || value("allowsFork") != "1" ||
		value("protocolVersion") != "1" || value("capabilities") != strings.Join(liveshareprotocol.Capabilities, ",") {
		t.Fatalf("handshake query = %v", query)
	}
	if headers.Get("authorization") != "Bearer gateway-token" ||
		headers.Get("x-liveshare-owner-credential") != "credential-1" {
		t.Fatalf("handshake headers = %v", headers)
	}
	conn := relay.AwaitConn(t)
	// One forwarded read reaches the host with the Relay-asserted identity.
	request := `{"type":"share-rpc","id":1,"actor":{"providerId":"p","tenantId":"t","subjectId":"subject-a"},` +
		`"body":{"op":"call","path":"/api/session/list","body":{"sessionId":"session-1"}}}`
	relay.Send(t, conn, request)
	event := sink.await(t, "share-rpc-request")
	if event.ShareID != "share-1" || event.ID != 1 || event.Token == "" ||
		event.Actor.SubjectID != "subject-a" || event.Body == nil {
		t.Fatalf("rpc request = %+v", event)
	}
	// The host's answer is written back on the same socket, correlated by id.
	worker.Send(liveshareprotocol.TunnelWorkerCommand{Type: "share-rpc-response", Token: event.Token, ID: 1,
		ShareID: "share-1", Status: 200, Body: map[string]any{"ok": true}, HasBody: true})
	frame, ok := liveshareprotocol.ParseGatewayFrame(relay.ReadFrame(t, conn))
	if !ok || frame.FrameType() != "share-rpc-res" {
		t.Fatalf("answer frame = %T %v", frame, frame)
	}
	answer := frame.(*liveshareprotocol.ShareRpcResFrame)
	if answer.ID != 1 || answer.Status != 200 || answer.Body == nil {
		t.Fatalf("answer = %+v", answer)
	}
	// A cancellation for that read reaches the host, which aborts it.
	relay.Send(t, conn, `{"type":"share-rpc","id":2,"actor":{"providerId":"p","tenantId":"t","subjectId":"s"},`+
		`"body":{"op":"stream-next","id":4}}`)
	second := sink.awaitID(t, 2)
	relay.Send(t, conn, `{"type":"share-rpc-cancel","id":2}`)
	cancelled := sink.awaitFor(t, "share-rpc-cancel", second.Token)
	if cancelled.ID != 2 {
		t.Fatalf("cancel event = %+v", cancelled)
	}
}

// awaitID waits for one forwarded read with a Relay id.
func (s *eventSink) awaitID(t *testing.T, id int64) liveshareprotocol.TunnelWorkerEvent {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		s.mu.Lock()
		for _, event := range s.events {
			if event.Type == "share-rpc-request" && event.ID == id {
				s.mu.Unlock()
				return event
			}
		}
		s.mu.Unlock()
		select {
		case <-s.wake:
		case <-deadline:
			t.Fatalf("read %d not received", id)
		}
	}
}

// awaitStopped waits for the share error that reports a stopped reconnect.
func (s *eventSink) awaitStopped(t *testing.T) liveshareprotocol.TunnelWorkerEvent {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		s.mu.Lock()
		for _, event := range s.events {
			if event.Type == "share-error" && event.ReconnectStopped {
				s.mu.Unlock()
				return event
			}
		}
		s.mu.Unlock()
		select {
		case <-s.wake:
		case <-deadline:
			t.Fatalf("stopped share error not received: %+v", s.list())
		}
	}
}

// awaitFor waits for one event of a kind carrying a token.
func (s *eventSink) awaitFor(t *testing.T, kind, token string) liveshareprotocol.TunnelWorkerEvent {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		s.mu.Lock()
		for _, event := range s.events {
			if event.Type == kind && event.Token == token {
				s.mu.Unlock()
				return event
			}
		}
		s.mu.Unlock()
		select {
		case <-s.wake:
		case <-deadline:
			t.Fatalf("event %s token %s not received", kind, token)
		}
	}
}

func TestGatewayWorkerAdoptsAccessStateAndRefusesUnknownFrames(t *testing.T) {
	relay := newLoopbackRelay(t)
	sink := newEventSink()
	worker := NewTunnelWorker(TunnelWorkerOptions{Command: GatewayWorkerCommand(""), Logger: silentLogger{}})
	worker.OnEvent(sink.add)
	worker.Start()
	defer worker.Stop()
	worker.Send(liveshareprotocol.TunnelWorkerCommand{Type: "add-share", Share: gatewaySpec(relay.URL())})
	sink.await(t, "share-connected")
	conn := relay.AwaitConn(t)
	relay.Send(t, conn, accessStateBody(3, "selected", "write", []string{"subject-a"}, true))
	state := sink.await(t, "share-access-state")
	if state.State == nil || state.State.Version != 3 || state.ShareID != "share-1" {
		t.Fatalf("access state = %+v", state)
	}
	// A frame this build cannot serve is answered instead of dropped.
	relay.Send(t, conn, `{"type":"future-frame","id":9}`)
	refusal, ok := liveshareprotocol.ParseGatewayFrame(relay.ReadFrame(t, conn))
	if !ok {
		t.Fatal("no refusal frame")
	}
	if response := refusal.(*liveshareprotocol.ShareRpcResFrame); response.ID != 9 || response.Status < 400 {
		t.Fatalf("refusal = %+v", response)
	}
}

func TestGatewayWorkerStopsOnARefusedHandshake(t *testing.T) {
	relay := newLoopbackRelay(t)
	relay.SetStatus(http.StatusForbidden)
	sink := newEventSink()
	worker := NewTunnelWorker(TunnelWorkerOptions{Command: GatewayWorkerCommand(""), Logger: silentLogger{}})
	worker.OnEvent(sink.add)
	worker.Start()
	defer worker.Stop()
	worker.Send(liveshareprotocol.TunnelWorkerCommand{Type: "add-share", Share: gatewaySpec(relay.URL())})
	event := sink.awaitStopped(t)
	if event.Message != "relay refused registration status=403" {
		t.Fatalf("refusal = %+v", event)
	}
}

func TestTunnelSupervisorProbesPublishAndClaims(t *testing.T) {
	relay := newRecordedRelay(t, 200, `{"supported":true,"ownerCredentialExpiresAt":"2027-01-01T00:00:00.000Z"}`)
	shares := NewOrderedMap[OwnerShare]()
	shares.Set("share-1", OwnerShare{ShareID: "share-1", SessionIDs: []string{"session-1"}, Relay: relay.URL(),
		GatewayToken: "gateway-token", AccessMode: "open", SessionMode: SessionModeView})
	pending := NewOrderedMap[PendingRelayRemoval]()
	stored := &StoredOwnerCredential{Relay: normalizeRelayOrSelf(relay.URL()), Credential: "credential-1"}
	persisted := 0
	supervisor := NewTunnelSupervision(TunnelSupervisionDeps{Ctx: cordis.Root(), OwnerShares: shares,
		PendingRemovals: pending, AllowedSubjectIDs: []string{"subject-a"}, Relay: NewRelayAuthority(RelayAuthorityDeps{
			OwnerShares: shares, Disposed: func() bool { return false }, Forks: NewForkRegistry(t.TempDir() + "/forks.json"),
			ViewerRead: func() ViewerReadService { return &stubViewerRead{} }, AccessChanged: func() {},
			CancelShareTurn: func(string) {}, CancelChildTurns: func(string, *liveshareprotocol.ShareRpcActor) {},
			ScheduleShareExpiry: func(OwnerShare) {}, ReconcileSourceAccess: func(string) {}}),
		ViewerRead: func() ViewerReadService { return &stubViewerRead{} }, AccessChanged: func() {},
		CancelShareTurn: func(string) {}, ReconcileSourceAccess: func(string) {},
		CancelChildTurns: func(string, *liveshareprotocol.ShareRpcActor) {}, Disposed: func() bool { return false },
		OwnerCredentialFile: t.TempDir() + "/owner-credential.json",
		StoredCredential:    func() *StoredOwnerCredential { return stored },
		SetStoredCredential: func(credential *StoredOwnerCredential) { stored = credential },
		PersistOwnerState:   func() error { persisted++; return nil }, Logger: silentLogger{}})
	// Connectivity reads the address itself.
	view := supervisor.ProbeRelayConnectivity(context.Background(), relay.URL())
	if !view.OK || !view.HTTPReachable || view.Blocking {
		t.Fatalf("connectivity = %+v", view)
	}
	// The credential probe adopts the Relay's horizon.
	if err := supervisor.ProbeRelayCredentialSupport(context.Background(), relay.URL()); err != nil {
		t.Fatal(err)
	}
	_, path, headers := relay.LastRequest()
	if path != "/__liveshare/owner-credential" || headers.Get("x-liveshare-owner-credential") != "credential-1" {
		t.Fatalf("credential probe = %s %v", path, headers)
	}
	if stored.ExpiresAt == nil || *stored.ExpiresAt != "2027-01-01T00:00:00.000Z" {
		t.Fatalf("adopted horizon = %+v", stored.ExpiresAt)
	}
	if facts := supervisor.FactsFor(relay.URL()); facts.SupportsCredentials == nil || !*facts.SupportsCredentials {
		t.Fatalf("facts = %+v", facts)
	}
	// A registration check that accepts the share.
	relay.Set(200, `{"ok":true}`)
	spec := supervisor.ShareSpec(shares.Values()[0], stored)
	publish := supervisor.ProbeRelayPublish(context.Background(), relay.URL(), spec)
	if !publish.OK || publish.Blocking {
		t.Fatalf("publish = %+v", publish)
	}
	_, path, _ = relay.LastRequest()
	if path != "/__liveshare/owner-registration-check" {
		t.Fatalf("registration check path = %s", path)
	}
	// A refusal is blocking and names the credential.
	relay.Set(200, `{"ok":false,"code":"owner credential invalid"}`)
	publish = supervisor.ProbeRelayPublish(context.Background(), relay.URL(), spec)
	if publish.OK || !publish.Blocking || publish.Error == nil ||
		!strings.Contains(*publish.Error, "did not accept this host's owner credential") {
		t.Fatalf("refused publish = %+v", publish)
	}
	// The claim binds each share with its own token and the credential.
	relay.Set(200, `{"claimed":true,"ownerCredentialExpiresAt":"2027-06-01T00:00:00.000Z"}`)
	credential := "credential-1"
	outcome, err := supervisor.ClaimOwnedShares(context.Background(), normalizeRelayOrSelf(relay.URL()), &credential)
	if err != nil || outcome.Claimed != 1 || outcome.Skipped != 0 {
		t.Fatalf("claim = %+v %v", outcome, err)
	}
	method, path, headers := relay.LastRequest()
	if method != http.MethodPost || path != "/__liveshare/share/claim" ||
		headers.Get("authorization") != "Bearer gateway-token" ||
		headers.Get("x-liveshare-owner-credential") != "credential-1" {
		t.Fatalf("claim request = %s %s %v", method, path, headers)
	}
	// A row the owner stopped is deleted, and a 404 counts as carried none.
	relay.Set(200, ``)
	if !supervisor.DeleteRelayRow(context.Background(), relay.URL(), "share-1", "gateway-token") {
		t.Fatal("delete did not report success")
	}
	method, path, headers = relay.LastRequest()
	if method != http.MethodDelete || path != "/__liveshare/share" ||
		headers.Get("authorization") != "Bearer gateway-token" {
		t.Fatalf("delete request = %s %s %v", method, path, headers)
	}
	relay.Set(404, ``)
	if !supervisor.DeleteRelayRow(context.Background(), relay.URL(), "share-1", "gateway-token") {
		t.Fatal("404 was not treated as already removed")
	}
	// Owed rows flush once the Relay answers, and the state is rewritten.
	pending.Set("share-1", PendingRelayRemoval{Relay: relay.URL(), ShareID: "share-1", GatewayToken: "gateway-token"})
	relay.Set(200, ``)
	supervisor.FlushPendingRemovals()
	if pending.Len() != 0 {
		t.Fatalf("pending = %+v", pending.Values())
	}
	if persisted == 0 {
		t.Fatal("the owner state was not rewritten")
	}
	supervisor.ArmPendingRemovalRetry()
	if supervisor.pendingRemoval != nil {
		t.Fatal("an empty removal list armed a retry")
	}
}

func TestTunnelSupervisorRefusesUnpublishedShares(t *testing.T) {
	relay := newRecordedRelay(t, 200, `{"ok":true}`)
	shares := NewOrderedMap[OwnerShare]()
	supervisor := NewTunnelSupervision(TunnelSupervisionDeps{Ctx: cordis.Root(), OwnerShares: shares,
		PendingRemovals: NewOrderedMap[PendingRelayRemoval](), Relay: NewRelayAuthority(RelayAuthorityDeps{
			OwnerShares: shares, Disposed: func() bool { return false }, Forks: NewForkRegistry(t.TempDir() + "/forks.json"),
			ViewerRead: func() ViewerReadService { return &stubViewerRead{} }, AccessChanged: func() {},
			CancelShareTurn: func(string) {}, CancelChildTurns: func(string, *liveshareprotocol.ShareRpcActor) {},
			ScheduleShareExpiry: func(OwnerShare) {}, ReconcileSourceAccess: func(string) {}}),
		ViewerRead: func() ViewerReadService { return &stubViewerRead{} }, AccessChanged: func() {},
		CancelShareTurn: func(string) {}, ReconcileSourceAccess: func(string) {},
		CancelChildTurns: func(string, *liveshareprotocol.ShareRpcActor) {}, Disposed: func() bool { return false },
		OwnerCredentialFile: t.TempDir() + "/owner-credential.json",
		StoredCredential: func() *StoredOwnerCredential {
			return &StoredOwnerCredential{Relay: normalizeRelayOrSelf(relay.URL()), Credential: "credential-1"}
		},
		SetStoredCredential: func(*StoredOwnerCredential) {}, PersistOwnerState: func() error { return nil },
		Logger: silentLogger{}})
	// A registration check that answers a status the Relay did not decide is a
	// failed check, not a refusal.
	relay.Set(503, ``)
	view := supervisor.ProbeRelayPublish(context.Background(), relay.URL(), &liveshareprotocol.TunnelShareSpec{
		ShareID: "s", SessionID: "x", Relay: relay.URL(), AccessMode: "open"})
	if view.OK || view.Blocking || view.Error == nil || !strings.Contains(*view.Error, "status=503") {
		t.Fatalf("failed check = %+v", view)
	}
	// An unreachable address blocks connectivity with the transport cause.
	connectivity := supervisor.ProbeRelayConnectivity(context.Background(), "http://127.0.0.1:1")
	if connectivity.OK || !connectivity.Blocking || connectivity.Error == nil {
		t.Fatalf("unreachable = %+v", connectivity)
	}
	// No credential for the address means no claim pass.
	if outcome, err := supervisor.ClaimOwnedShares(context.Background(), normalizeRelayOrSelf(relay.URL()), nil); err != nil || outcome.Claimed != 0 {
		t.Fatalf("claim without credential = %+v %v", outcome, err)
	}
}

// silentLogger discards diagnostics.
type silentLogger struct{}

func (silentLogger) Warn(string, ...any)  {}
func (silentLogger) Info(string, ...any)  {}
func (silentLogger) Error(string, ...any) {}

var _ = json.Marshal
