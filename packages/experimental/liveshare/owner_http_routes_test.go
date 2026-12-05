// Port of DSH packages/experimental/liveshare/tests/owner-http-routes-unit.spec.ts
// and the wire half of tests/owner-login-wire.spec.ts.
//
// The routes run through the real Host Connection service; the Relay is an
// httptest server, so no test touches the network.

package liveshare

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/experimental/liveshare-protocol"
)

// stubTunnel is the worker channel's contract as the sign-in routes read it.
type stubTunnel struct {
	mu       sync.Mutex
	probes   int
	claims   int
	reissued int
	sent     []liveshareprotocol.TunnelWorkerCommand
	deleteOK bool
	wait     *ShareWaitResult
}

func (t *stubTunnel) Send(command liveshareprotocol.TunnelWorkerCommand) {
	t.mu.Lock()
	t.sent = append(t.sent, command)
	t.mu.Unlock()
}
func (t *stubTunnel) ScheduleShareExpiry(OwnerShare)             {}
func (t *stubTunnel) ClearShareExpiry(string)                    {}
func (t *stubTunnel) ReconcileShareTitles(context.Context) error { return nil }
func (t *stubTunnel) FlushPendingRemovals()                      {}
func (t *stubTunnel) ArmPendingRemovalRetry()                    {}
func (t *stubTunnel) DeleteRelayRow(context.Context, string, string, string) bool {
	return t.deleteOK
}
func (t *stubTunnel) RegistrationToken() string { return "" }
func (t *stubTunnel) WaitForShare(string, time.Duration) ShareWaitResult {
	if t.wait != nil {
		return *t.wait
	}
	return ShareWaitResult{OK: true}
}
func (t *stubTunnel) ProbeRelayCredentialSupport(context.Context, string) error {
	t.mu.Lock()
	t.probes++
	t.mu.Unlock()
	return nil
}
func (t *stubTunnel) ClaimOwnedShares(context.Context, string, *string) (*ClaimOutcome, error) {
	t.mu.Lock()
	t.claims++
	t.mu.Unlock()
	return &ClaimOutcome{Claimed: 2, Skipped: 0}, nil
}
func (t *stubTunnel) ReregisterOfflineShares(string, StoredOwnerCredential) {
	t.mu.Lock()
	t.reissued++
	t.mu.Unlock()
}
func (t *stubTunnel) ProbeRelayConnectivity(context.Context, string) RelayConnectivityView {
	return RelayConnectivityView{OK: true, HTTPReachable: true}
}
func (t *stubTunnel) ProbeRelayPublish(context.Context, string, *liveshareprotocol.TunnelShareSpec) RelayPublishView {
	return RelayPublishView{OK: true}
}
func (t *stubTunnel) Dispose(func()) error { return nil }
func (t *stubTunnel) CredentialForRelay(relay string, credential *StoredOwnerCredential) *string {
	if credential == nil || credential.Relay != relay {
		return nil
	}
	value := credential.Credential
	return &value
}
func (t *stubTunnel) FactsFor(string) RelayFacts { return RelayFacts{} }
func (t *stubTunnel) OwnerIdentityStatus(relay string, options OwnerIdentityOptions, credential *StoredOwnerCredential) OwnerIdentityStatus {
	status := OwnerIdentityStatus{State: OwnerCredentialState(credential, relay, time.Now()), Relay: relay}
	if credential != nil && credential.Relay == relay {
		status.DisplayName = credential.DisplayName
		status.SubjectID = credential.SubjectID
		status.ExpiresAt = credential.ExpiresAt
	}
	status.Renewed = options.Renewed
	status.Claim = options.Claim
	return status
}
func (t *stubTunnel) ShareSpec(share OwnerShare, credential *StoredOwnerCredential) *liveshareprotocol.TunnelShareSpec {
	return &liveshareprotocol.TunnelShareSpec{ShareID: share.ShareID, SessionID: PrimarySessionIDOf(share)}
}

// fakeRelay answers the two owner-authorization endpoints.
func fakeRelay(t *testing.T, credential string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		switch r.URL.Path {
		case "/__liveshare/owner-login-poll":
			if strings.Contains(r.Header.Get("origin"), "hop") {
				_, _ = w.Write([]byte(`{"status":"pending"}`))
				return
			}
			_, _ = w.Write([]byte(`{"status":"issued","code":"the-code"}`))
		case "/__liveshare/owner-credential":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["code"] != "the-code" || body["code_verifier"] == "" {
				_, _ = w.Write([]byte(`{"error":"invalid-code"}`))
				return
			}
			encoded, _ := json.Marshal(map[string]any{"credential": credential})
			_, _ = w.Write(encoded)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not-found"}`))
		}
	}))
	t.Cleanup(server.Close)
	return server
}

type routesHarness struct {
	root       cordis.Context
	connection *connection.HostConnectionService
	relay      *httptest.Server
	relayURL   string
	tunnel     *stubTunnel
	auths      *OwnerAuthorizations
	credential string
	stateFile  string
	held       bool
	disposed   bool
	mu         sync.Mutex
	stored     *StoredOwnerCredential
	dispose    func()
}

func bootRoutes(t *testing.T) *routesHarness {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if fiber, err := root.Plugin(connection.Plugin{}, nil); err != nil || fiber.State() != cordis.Active {
		t.Fatalf("connection: %v", err)
	}
	conn, ok := cordis.Get(root, connection.Key)
	if !ok {
		t.Fatal("connection is not provided")
	}
	credential := signedCredential(t, map[string]any{"expiresAt": float64(1900000000000), "displayName": "Owner",
		"subjectId": "example:tenant-a:owner"})
	relay := fakeRelay(t, credential)
	harness := &routesHarness{root: root, connection: conn, relay: relay, relayURL: relay.URL,
		tunnel: &stubTunnel{}, auths: NewOwnerAuthorizations(), credential: credential,
		stateFile: filepath.Join(t.TempDir(), "owner-credential.json")}
	cleanup, err := RegisterOwnerHTTPRoutes(OwnerHTTPRouteDeps{
		Context:    root,
		Connection: conn,
		RelayFetch: RelayFetchDefault,
		Tunnel:     harness.tunnel,
		CaptureOwnerOperation: func() OwnerOperation {
			if harness.relayURL == "" {
				return OwnerOperation{InstanceKey: "instance"}
			}
			relay := harness.relayURL
			return OwnerOperation{Relay: &relay, InstanceKey: "instance"}
		},
		OwnerOperationCurrent: func(operation OwnerOperation) bool {
			if operation.Relay == nil || harness.relayURL == "" {
				return operation.Relay == nil && harness.relayURL == ""
			}
			return *operation.Relay == harness.relayURL
		},
		OwnerAuthorizations: harness.auths,
		OwnerCredentialFile: harness.stateFile,
		StoredCredential: func() *StoredOwnerCredential {
			harness.mu.Lock()
			defer harness.mu.Unlock()
			return harness.stored
		},
		SetStoredCredential: func(credential *StoredOwnerCredential) {
			harness.mu.Lock()
			harness.stored = credential
			harness.mu.Unlock()
		},
		OwnerStateHeld: func() bool { return harness.held },
		Disposed:       func() bool { return harness.disposed },
	})
	if err != nil {
		t.Fatal(err)
	}
	harness.dispose = cleanup
	t.Cleanup(cleanup)
	return harness
}

func (h *routesHarness) post(t *testing.T, path, origin string, body any) (int, map[string]any) {
	t.Helper()
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1"+path, bytes.NewReader(encoded))
	request.Header.Set("content-type", "application/json")
	if origin != "" {
		request.Header.Set("origin", origin)
	}
	response, err := h.connection.CreateSharedFetchHandler(connection.APIPath).Fetch(request, h.connection.BrowserPeer())
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	raw, err := readAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	var record map[string]any
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &record); err != nil {
			t.Fatalf("body %q: %v", raw, err)
		}
	}
	return response.Status, record
}

func TestOwnerLoginRoutesRunOneTransaction(t *testing.T) {
	h := bootRoutes(t)
	status, started := h.post(t, "/api/liveshare.ownerLoginStart", "https://page.example", map[string]any{})
	if status != 200 {
		t.Fatalf("start = %d %v", status, started)
	}
	state, _ := started["state"].(string)
	authorizeURL, _ := started["authorizeUrl"].(string)
	if state == "" || !strings.HasPrefix(authorizeURL, h.relayURL+"/__liveshare/owner-authorize?") {
		t.Fatalf("start = %v", started)
	}
	if _, present := started["expiresAt"]; !present {
		t.Fatalf("start = %v", started)
	}
	// The status route collects the Relay's issued code and redeems it.
	status, answer := h.post(t, "/api/liveshare.ownerLoginStatus", "https://page.example", map[string]any{"state": state})
	if status != 200 || answer["status"] != "verified" {
		t.Fatalf("status = %d %v", status, answer)
	}
	identity, _ := answer["identity"].(map[string]any)
	if identity["state"] != "verified" || identity["relay"] != h.relayURL || identity["displayName"] != "Owner" {
		t.Fatalf("identity = %v", identity)
	}
	if claim, _ := identity["claim"].(map[string]any); claim["claimed"] != 2.0 {
		t.Fatalf("claim = %v", identity["claim"])
	}
	// The credential is written with owner-only permissions and is never in the answer.
	if _, present := answer["credential"]; present {
		t.Fatal("the answer carries the credential")
	}
	content, err := os.ReadFile(h.stateFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), h.credential) {
		t.Fatalf("credential file = %s", content)
	}
	if h.tunnel.probes != 1 || h.tunnel.claims != 1 || h.tunnel.reissued != 1 {
		t.Fatalf("tunnel = %+v", h.tunnel)
	}
	// The settled answer is stable for a second ask.
	status, answer = h.post(t, "/api/liveshare.ownerLoginStatus", "https://page.example", map[string]any{"state": state})
	if status != 200 || answer["status"] != "verified" {
		t.Fatalf("status = %d %v", status, answer)
	}
	// Another origin cannot read the transaction.
	status, answer = h.post(t, "/api/liveshare.ownerLoginStatus", "https://other.example", map[string]any{"state": state})
	if status != 200 || answer["status"] != "failed" || answer["error"] != "owner-login-expired" {
		t.Fatalf("foreign origin = %d %v", status, answer)
	}
}

func TestOwnerLoginRoutesRefuseMalformedRequests(t *testing.T) {
	h := bootRoutes(t)
	if status, answer := h.post(t, "/api/liveshare.ownerLoginStart", "", map[string]any{}); status != 200 {
		t.Fatalf("start = %d %v", status, answer)
	}
	if status, _ := h.post(t, "/api/liveshare.ownerCredential", "", map[string]any{"credential": ""}); status != 400 {
		t.Fatalf("empty credential status = %d", status)
	}
	// A body that is not a JSON object is refused by every owner route.
	request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/liveshare.ownerLoginStatus", strings.NewReader("null"))
	response, err := h.connection.CreateSharedFetchHandler(connection.APIPath).Fetch(request, h.connection.BrowserPeer())
	if err != nil {
		t.Fatal(err)
	}
	if response.Status != 400 {
		t.Fatalf("status = %d", response.Status)
	}
	// An empty state names no transaction.
	if status, answer := h.post(t, "/api/liveshare.ownerLoginStatus", "", map[string]any{}); status != 400 ||
		answer["error"] != "invalid-status" {
		t.Fatalf("status = %d %v", status, answer)
	}
	if status, answer := h.post(t, "/api/liveshare.ownerLoginCancel", "", map[string]any{}); status != 400 ||
		answer["error"] != "invalid-cancel" {
		t.Fatalf("cancel = %d %v", status, answer)
	}
	// A credential post with no address in force is refused as a mismatch.
	h.relayURL = ""
	if status, answer := h.post(t, "/api/liveshare.ownerCredential", "", map[string]any{"credential": "token"}); status != 403 ||
		answer["error"] != "owner-login-mismatch" {
		t.Fatalf("credential = %d %v", status, answer)
	}
	if status, answer := h.post(t, "/api/liveshare.ownerLoginStart", "", map[string]any{}); status != 409 ||
		answer["reason"] != "relay-required" {
		t.Fatalf("start without relay = %d %v", status, answer)
	}
}

func TestOwnerCredentialRouteStoresAPostedCredential(t *testing.T) {
	h := bootRoutes(t)
	status, answer := h.post(t, "/api/liveshare.ownerCredential", "", map[string]any{"credential": h.credential})
	if status != 200 || answer["state"] != "verified" || answer["relay"] != h.relayURL {
		t.Fatalf("credential = %d %v", status, answer)
	}
	h.mu.Lock()
	stored := h.stored
	h.mu.Unlock()
	if stored == nil || stored.Credential != h.credential || stored.DisplayName == nil || *stored.DisplayName != "Owner" {
		t.Fatalf("stored = %+v", stored)
	}
	// A host that does not own the state still stores the credential but runs no
	// claim pass.
	h2 := bootRoutes(t)
	h2.held = true
	status, answer = h2.post(t, "/api/liveshare.ownerCredential", "", map[string]any{"credential": h2.credential})
	if status != 200 || answer["state"] != "verified" {
		t.Fatalf("held credential = %d %v", status, answer)
	}
	if h2.tunnel.claims != 0 || h2.tunnel.reissued != 0 {
		t.Fatalf("held host claimed: %+v", h2.tunnel)
	}
	// The route refuses an empty credential and a non-object body.
	if status, _ := h2.post(t, "/api/liveshare.ownerCredential", "", map[string]any{"credential": ""}); status != 400 {
		t.Fatalf("empty credential status = %d", status)
	}
}

func TestOwnerLoginStartSurvivesAnUnreachableRelay(t *testing.T) {
	h := bootRoutes(t)
	h.relay.Close()
	status, started := h.post(t, "/api/liveshare.ownerLoginStart", "https://page.example", map[string]any{})
	if status != 200 {
		t.Fatalf("start = %d %v", status, started)
	}
	state, _ := started["state"].(string)
	// The collection cannot reach the Relay, so the attempt stays pending.
	status, answer := h.post(t, "/api/liveshare.ownerLoginStatus", "https://page.example", map[string]any{"state": state})
	if status != 200 || answer["status"] != "pending" {
		t.Fatalf("status = %d %v", status, answer)
	}
	if status, answer := h.post(t, "/api/liveshare.ownerLoginCancel", "", map[string]any{"state": state}); status != 200 ||
		answer["cancelled"] != true {
		t.Fatalf("cancel = %d %v", status, answer)
	}
}
