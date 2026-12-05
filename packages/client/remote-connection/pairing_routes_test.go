// Port of DSH packages/client/remote-connection/tests/pairing-service.host.spec.ts:
// anonymous HTTP requests, owner-only approval, and independent Remote
// browser authentication, over real HTTP.

package remoteconnection

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
	"github.com/zeokeel/zeokeel/packages/typert/protocol"
)

// pairingCodePattern is the display-code alphabet the browser checks.
var pairingCodePattern = regexp.MustCompile(`^[23456789ABCDEFGHJKLMNPQRSTUVWXYZ]{8}$`)

// pairingCredential is one browser-generated identity.
type pairingCredential struct {
	ID     string `json:"id"`
	Secret string `json:"secret"`
}

func newPairingCredential(t *testing.T) pairingCredential {
	t.Helper()
	return pairingCredential{ID: randomUUID(), Secret: strings.Repeat("s", 43)}
}

// postPairing sends one anonymous pairing operation.
func (h *host) postPairing(operation string, body any, headers http.Header) reply {
	h.t.Helper()
	encoded := ""
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			h.t.Fatal(err)
		}
		encoded = string(data)
	}
	merged := http.Header{"Content-Type": {"application/json"}, "Origin": {strings.TrimSuffix(h.publicURL, "/")}}
	for name, values := range headers {
		merged[name] = values
	}
	return h.send(http.MethodPost, "/pairing/"+operation, merged, encoded)
}

// createPairing allocates one request through the anonymous endpoint.
func (h *host) createPairing() PairingTicket {
	h.t.Helper()
	response := h.postPairing("request", newPairingCredential(h.t), nil)
	if response.status != http.StatusOK {
		h.t.Fatalf("create: %d %s", response.status, response.body)
	}
	var ticket PairingTicket
	if err := json.Unmarshal([]byte(response.body), &ticket); err != nil {
		h.t.Fatal(err)
	}
	return ticket
}

func (h *host) decide(id PairingRequestID, decision string) PairingDecisionResult {
	h.t.Helper()
	result, err := h.remote.DecidePairing(h.ownerInvocation(), id, decision)
	if err != nil {
		h.t.Fatal(err)
	}
	return result
}

func (h *host) pollPairing(operation string, ticket PairingTicket) reply {
	h.t.Helper()
	return h.postPairing(operation, pairingCredential{ID: ticket.ID, Secret: ticket.Secret}, nil)
}

// advance moves the request pool's clock.
func (h *host) advance(duration time.Duration) {
	current := h.remote.pairing.now()
	h.remote.pairing.now = func() time.Time { return current.Add(duration) }
}

func TestPairingDeliversTheCookieOnlyToTheApprovedApplicant(t *testing.T) {
	h := mountHost(t, mountOptions{})
	ticket := h.createPairing()
	if !pairingUUIDPattern.MatchString(ticket.ID) || len(ticket.Secret) != 43 ||
		!pairingCodePattern.MatchString(ticket.Code) ||
		ticket.ExpiresInMs <= 0 || ticket.ExpiresInMs > h.config.Pairing.RequestTTLMs {
		t.Fatalf("ticket: %+v", ticket)
	}
	if ticket.Authority != strings.TrimSuffix(h.publicURL, "/") {
		t.Fatalf("authority: %s", ticket.Authority)
	}
	if ticket.SourceIP == nil || *ticket.SourceIP != "127.0.0.1" {
		t.Fatalf("source ip: %v", ticket.SourceIP)
	}
	// The owner sees the pending row without its credential.
	pending, err := h.remote.PairingRequests(h.ownerInvocation())
	if err != nil {
		t.Fatal(err)
	}
	if len(pending.Requests) != 1 || pending.Requests[0].ID != ticket.ID || pending.Requests[0].Code != ticket.Code {
		t.Fatalf("pending: %+v", pending)
	}
	if pending.PollIntervalMs != h.config.Pairing.PollIntervalMs {
		t.Fatalf("poll interval: %d", pending.PollIntervalMs)
	}
	// A stolen identity cannot collect an approval.
	if stolen := h.postPairing("status", pairingCredential{ID: ticket.ID, Secret: strings.Repeat("A", 43)}, nil); stolen.status != http.StatusOK || stolen.body != `{"status":"expired"}` {
		t.Fatalf("stolen: %d %s", stolen.status, stolen.body)
	}
	// Before approval the applicant only learns it is pending.
	h.advance(time.Duration(h.config.Pairing.PollIntervalMs) * time.Millisecond)
	if pendingPoll := h.pollPairing("status", ticket); pendingPoll.status != http.StatusOK || pendingPoll.body != `{"status":"pending"}` || pendingPoll.header.Get("Set-Cookie") != "" {
		t.Fatalf("pending poll: %d %s", pendingPoll.status, pendingPoll.body)
	}
	if result := h.decide(ticket.ID, "allow"); result != "approved" {
		t.Fatalf("decide: %s", result)
	}
	if len(h.remote.Pairing().List()) != 0 {
		t.Fatal("approved request still listed as pending")
	}
	h.advance(time.Duration(h.config.Pairing.PollIntervalMs) * time.Millisecond)
	completed := h.pollPairing("status", ticket)
	if completed.status != http.StatusOK || completed.body != `{"status":"completed"}` {
		t.Fatalf("completed: %d %s", completed.status, completed.body)
	}
	cookie := completed.header.Get("Set-Cookie")
	if !strings.Contains(cookie, "HttpOnly") || strings.Contains(cookie, "; Secure") {
		t.Fatalf("cookie: %s", cookie)
	}
	if completed.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("cache: %v", completed.header)
	}
	peer, rejection := h.admission(completed.cookie())
	if peer == nil || peer.Principal().Kind != protocol.PrincipalOwner {
		t.Fatalf("pairing cookie rejected: %d", rejection)
	}
	// A lost response can be retried with the same secret: the same Cookie is
	// delivered without extending it.
	h.advance(time.Duration(h.config.Pairing.PollIntervalMs) * time.Millisecond)
	retry := h.pollPairing("status", ticket)
	if retry.header.Get("Set-Cookie") != cookie || retry.body != `{"status":"completed"}` {
		t.Fatalf("retry: %s %s", retry.header.Get("Set-Cookie"), retry.body)
	}
}

func TestPairingKeepsPollsPendingAndValidatesTheirAuthority(t *testing.T) {
	h := mountHost(t, mountOptions{})
	ticket := h.createPairing()
	// The first poll inside the interval is rate limited.
	if slow := h.pollPairing("status", ticket); slow.status != http.StatusTooManyRequests || slow.body != `{"status":"slow-down"}` {
		t.Fatalf("slow-down: %d %s", slow.status, slow.body)
	}
	h.advance(time.Duration(h.config.Pairing.PollIntervalMs) * time.Millisecond)
	if pending := h.pollPairing("status", ticket); pending.body != `{"status":"pending"}` {
		t.Fatalf("pending: %s", pending.body)
	}
	// Another authority cannot read this request.
	wrong := h.postPairing("status", pairingCredential{ID: ticket.ID, Secret: ticket.Secret}, http.Header{
		"Host": {"other.example"}, "Origin": {"http://other.example"},
	})
	if wrong.status == http.StatusOK {
		t.Fatalf("wrong host reached the pool: %d %s", wrong.status, wrong.body)
	}
	if result := h.decide(ticket.ID, "deny"); result != "denied" {
		t.Fatalf("decide: %s", result)
	}
	h.advance(time.Duration(h.config.Pairing.PollIntervalMs) * time.Millisecond)
	denied := h.pollPairing("status", ticket)
	if denied.body != `{"status":"denied"}` || denied.header.Get("Set-Cookie") != "" {
		t.Fatalf("denied: %s", denied.body)
	}
}

func TestPairingSharesRemoteAuthenticationBehindAnHTTPSProxy(t *testing.T) {
	h := mountHost(t, mountOptions{publicURL: "https://pub.example/"})
	ticket := h.createPairing()
	if ticket.Authority != "http://pub.example" {
		t.Fatalf("listener authority: %s", ticket.Authority)
	}
	h.decide(ticket.ID, "allow")
	h.advance(time.Duration(h.config.Pairing.PollIntervalMs) * time.Millisecond)
	completed := h.pollPairing("status", ticket)
	if completed.body != `{"status":"completed"}` {
		t.Fatalf("completed: %s", completed.body)
	}
	if !strings.Contains(completed.header.Get("Set-Cookie"), "; Secure") {
		t.Fatalf("proxy cookie not Secure: %s", completed.header.Get("Set-Cookie"))
	}
	peer, rejection := h.admission(completed.cookie())
	if peer == nil {
		t.Fatalf("proxy cookie rejected at the listener authority: %d", rejection)
	}
	// A QR exchange issues a credential for the same Peer.
	qr := h.redeem()
	if qr.status != http.StatusNoContent {
		t.Fatalf("qr exchange: %d", qr.status)
	}
	paired, _ := h.admission(qr.cookie())
	if paired != peer {
		t.Fatalf("QR and pairing use different Peers")
	}
}

func TestPairingKeepsTheFirstOwnerDecision(t *testing.T) {
	h := mountHost(t, mountOptions{})
	ticket := h.createPairing()
	if result := h.decide(ticket.ID, "allow"); result != "approved" {
		t.Fatalf("first decision: %s", result)
	}
	if result := h.decide(ticket.ID, "deny"); result != "approved" {
		t.Fatalf("retried decision replaced the first: %s", result)
	}
	if len(h.remote.Pairing().List()) != 0 {
		t.Fatal("decided request still listed")
	}
	h.advance(time.Duration(h.config.Pairing.PollIntervalMs) * time.Millisecond)
	if completed := h.pollPairing("status", ticket); completed.header.Get("Set-Cookie") == "" {
		t.Fatal("approved request did not deliver a Cookie")
	}
}

func TestPairingCancelsBeforeCollection(t *testing.T) {
	h := mountHost(t, mountOptions{})
	ticket := h.createPairing()
	if result := h.decide(ticket.ID, "allow"); result != "approved" {
		t.Fatalf("decide: %s", result)
	}
	cancelled := h.pollPairing("cancel", ticket)
	if cancelled.body != `{"status":"cancelled"}` || cancelled.header.Get("Set-Cookie") != "" {
		t.Fatalf("cancel: %s", cancelled.body)
	}
	if result := h.decide(ticket.ID, "allow"); result != "unavailable" {
		t.Fatalf("decide after cancel: %s", result)
	}
	if len(h.remote.Pairing().List()) != 0 {
		t.Fatal("cancelled request still listed")
	}
	h.advance(time.Duration(h.config.Pairing.PollIntervalMs) * time.Millisecond)
	if after := h.pollPairing("status", ticket); after.body != `{"status":"cancelled"}` || after.header.Get("Set-Cookie") != "" {
		t.Fatalf("status after cancel: %s", after.body)
	}
}

func TestPairingKeepsAnIssuedCookieValidAfterCancellationAndDeadline(t *testing.T) {
	h := mountHost(t, mountOptions{})
	ticket := h.createPairing()
	h.decide(ticket.ID, "allow")
	h.advance(time.Duration(h.config.Pairing.PollIntervalMs) * time.Millisecond)
	delivered := h.pollPairing("status", ticket)
	cookie := delivered.header.Get("Set-Cookie")
	if delivered.body != `{"status":"completed"}` || cookie == "" {
		t.Fatalf("delivered: %s %s", delivered.body, cookie)
	}
	after := h.pollPairing("cancel", ticket)
	if after.body != `{"status":"completed"}` || after.header.Get("Set-Cookie") != cookie {
		t.Fatalf("cancel after delivery: %s", after.body)
	}
	if result := h.decide(ticket.ID, "deny"); result != "unavailable" {
		t.Fatalf("decide after delivery: %s", result)
	}
	h.advance(time.Duration(h.config.Pairing.RequestTTLMs) * time.Millisecond)
	if expired := h.pollPairing("status", ticket); expired.body != `{"status":"expired"}` || expired.header.Get("Set-Cookie") != "" {
		t.Fatalf("expired: %s", expired.body)
	}
	if peer, _ := h.admission(strings.SplitN(cookie, ";", 2)[0]); peer == nil {
		t.Fatal("issued Cookie stopped working")
	}
}

func TestPairingForgetsApprovalsButKeepsIssuedCookiesAcrossReload(t *testing.T) {
	h := mountHost(t, mountOptions{})
	ticket := h.createPairing()
	h.decide(ticket.ID, "allow")
	h.advance(time.Duration(h.config.Pairing.PollIntervalMs) * time.Millisecond)
	cookie := h.pollPairing("status", ticket).cookie()
	if cookie == "" {
		t.Fatal("no cookie delivered")
	}
	uncollected := h.createPairing()
	if result := h.decide(uncollected.ID, "allow"); result != "approved" {
		t.Fatalf("decide: %s", result)
	}
	if err := h.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	mountPlugin(t, h.root, &Plugin{}, configValue(h.config))
	reloaded, err := h.root.Require(Key)
	if err != nil {
		t.Fatal(err)
	}
	h.remote = reloaded
	if len(reloaded.Pairing().List()) != 0 {
		t.Fatal("reload retained an approved request")
	}
	for _, previous := range []PairingTicket{ticket, uncollected} {
		if result := h.decide(previous.ID, "allow"); result != "unavailable" {
			t.Fatalf("decide after reload: %s", result)
		}
		response := h.pollPairing("status", previous)
		if response.body != `{"status":"expired"}` || response.header.Get("Set-Cookie") != "" {
			t.Fatalf("status after reload: %s", response.body)
		}
	}
	if peer, _ := h.admission(cookie); peer == nil {
		t.Fatal("issued Cookie did not survive the reload")
	}
}

func TestPairingNormalizesTheAcceptedHost(t *testing.T) {
	h := mountHost(t, mountOptions{})
	cases := []struct {
		host      string
		origin    string
		authority string
	}{
		{"PUB.example:80", "http://pub.example", "http://pub.example"},
	}
	for _, testCase := range cases {
		h.advance(time.Duration(h.config.Pairing.RequestIntervalMs) * time.Millisecond)
		response := h.postPairing("request", newPairingCredential(t), http.Header{
			"Host": {testCase.host}, "Origin": {testCase.origin},
		})
		if response.status != http.StatusOK {
			t.Fatalf("%s: %d %s", testCase.host, response.status, response.body)
		}
		var ticket PairingTicket
		if err := json.Unmarshal([]byte(response.body), &ticket); err != nil {
			t.Fatal(err)
		}
		if ticket.Authority != testCase.authority {
			t.Fatalf("%s: authority %s", testCase.host, ticket.Authority)
		}
	}
}

func TestPairingRecordsTheSocketIP(t *testing.T) {
	for _, testCase := range []struct {
		remote   string
		sourceIP *string
	}{
		{"192.0.2.24:5000", pointerTo("192.0.2.24")},
		{"[::ffff:192.0.2.24]:5000", pointerTo("192.0.2.24")},
		{"[2001:db8:abcd:1234::24]:5000", pointerTo("2001:db8:abcd:1234::24")},
		{"", nil},
	} {
		h := mountHost(t, mountOptions{})
		routes := h.remote.routes
		request := pairingHTTPRequest(t, h, `{"id":"`+randomUUID()+`","secret":"`+strings.Repeat("s", 43)+`"}`, testCase.remote)
		recorder := httptest.NewRecorder()
		routes.handle("request", recorder, request)
		if recorder.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", testCase.remote, recorder.Code, recorder.Body.String())
		}
		var ticket PairingTicket
		if err := json.Unmarshal(recorder.Body.Bytes(), &ticket); err != nil {
			t.Fatal(err)
		}
		if testCase.sourceIP == nil {
			if ticket.SourceIP != nil {
				t.Fatalf("%q: source %v", testCase.remote, *ticket.SourceIP)
			}
			continue
		}
		if ticket.SourceIP == nil || *ticket.SourceIP != *testCase.sourceIP {
			t.Fatalf("%q: source %v", testCase.remote, ticket.SourceIP)
		}
	}
}

func TestPairingRefusesUntrustedSourcesAndMethods(t *testing.T) {
	h := mountHost(t, mountOptions{})
	for _, operation := range PairingOperations {
		for _, headers := range []http.Header{
			{"Host": {"untrusted.test"}},
			{"Origin": {"http://foreign.test"}},
			{"Sec-Fetch-Site": {"cross-site"}},
		} {
			rejected := h.postPairing(operation, newPairingCredential(t), headers)
			if rejected.status != http.StatusForbidden || rejected.body != "forbidden" {
				t.Fatalf("%s %v: %d %q", operation, headers, rejected.status, rejected.body)
			}
		}
	}
	if len(h.remote.Pairing().List()) != 0 {
		t.Fatal("a refused source allocated a request")
	}
	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPut} {
		response := h.send(method, "/pairing/request", http.Header{"Origin": {strings.TrimSuffix(h.publicURL, "/")}}, "")
		if response.status != http.StatusMethodNotAllowed || response.header.Get("Allow") != "POST" {
			t.Fatalf("%s: %d %v", method, response.status, response.header)
		}
	}
}

func TestPairingRefusesMalformedBodies(t *testing.T) {
	h := mountHost(t, mountOptions{})
	ticket := h.createPairing()
	valid := pairingCredential{ID: ticket.ID, Secret: ticket.Secret}
	cases := []struct {
		name    string
		body    string
		headers http.Header
		status  int
	}{
		{"plain type", mustJSON(t, valid), http.Header{"Content-Type": {"text/plain"}}, http.StatusBadRequest},
		{"jsonp type", mustJSON(t, valid), http.Header{"Content-Type": {"application/jsonp"}}, http.StatusBadRequest},
		{"secret is the code", `{"id":"` + valid.ID + `","secret":"` + ticket.Code + `"}`, nil, http.StatusBadRequest},
		{"extra field", `{"id":"` + valid.ID + `","secret":"` + valid.Secret + `","approved":true}`, nil, http.StatusBadRequest},
		{"id is not a uuid", `{"id":"not-a-uuid","secret":"` + valid.Secret + `"}`, nil, http.StatusBadRequest},
		{"short secret", `{"id":"` + valid.ID + `","secret":"short"}`, nil, http.StatusBadRequest},
		{"empty object", `{}`, nil, http.StatusBadRequest},
		{"broken json", `{`, nil, http.StatusBadRequest},
		{"not an object", `[]`, nil, http.StatusBadRequest},
	}
	for _, testCase := range cases {
		headers := mergeHeader(http.Header{"Origin": {strings.TrimSuffix(h.publicURL, "/")}, "Content-Type": {"application/json"}}, testCase.headers)
		response := h.send(http.MethodPost, "/pairing/status", headers, testCase.body)
		if response.status != testCase.status {
			t.Fatalf("%s: %d %s", testCase.name, response.status, response.body)
		}
	}
	if len(h.remote.Pairing().List()) != 1 {
		t.Fatal("malformed bodies changed the request pool")
	}
}

func TestPairingBoundsAndExpiresRequests(t *testing.T) {
	h := mountHost(t, mountOptions{})
	ticket := h.createPairing()
	// A second creation inside the creation interval is rate limited.
	if busy := h.postPairing("request", newPairingCredential(t), nil); busy.status != http.StatusTooManyRequests || busy.body != `{"status":"busy"}` {
		t.Fatalf("busy: %d %s", busy.status, busy.body)
	}
	cancelled := h.pollPairing("cancel", ticket)
	if cancelled.body != `{"status":"cancelled"}` || cancelled.header.Get("Set-Cookie") != "" {
		t.Fatalf("cancel: %s", cancelled.body)
	}
	if result := h.decide(ticket.ID, "allow"); result != "unavailable" {
		t.Fatalf("decide: %s", result)
	}
	h.advance(time.Duration(h.config.Pairing.RequestTTLMs) * time.Millisecond)
	if expired := h.pollPairing("status", ticket); expired.body != `{"status":"expired"}` {
		t.Fatalf("expired: %s", expired.body)
	}
}

func TestPairingClosesAnOversizedBody(t *testing.T) {
	h := mountHost(t, mountOptions{})
	response := h.send(http.MethodPost, "/pairing/request", http.Header{
		"Origin": {strings.TrimSuffix(h.publicURL, "/")}, "Content-Type": {"application/json"},
	}, `{"id":"`+randomUUID()+`","secret":"`+strings.Repeat("s", 43)+`","pad":"`+strings.Repeat("x", 1100)+`"}`)
	if response.status != http.StatusRequestEntityTooLarge || !strings.Contains(response.body, `"invalid"`) {
		t.Fatalf("oversized: %d %s", response.status, response.body)
	}
	if len(h.remote.Pairing().List()) != 0 {
		t.Fatal("an oversized body allocated a request")
	}
}

func TestPairingRequiresAnOwner(t *testing.T) {
	h := mountHost(t, mountOptions{})
	ticket := h.createPairing()
	service, err := h.root.Require(connection.Key)
	if err != nil {
		t.Fatal(err)
	}
	guest, err := service.CreatePeer(h.root, connection.PeerOptions{Principal: webserver.Principal{Kind: "pairing-test-guest"}})
	if err != nil {
		t.Fatal(err)
	}
	invocation := &gateway.Invocation{Peer: guest}
	if _, err := h.remote.PairingRequests(invocation); err == nil {
		t.Fatal("a guest listed pairing requests")
	}
	if _, err := h.remote.DecidePairing(invocation, ticket.ID, "allow"); err == nil {
		t.Fatal("a guest approved a request")
	}
	if result := h.decide(ticket.ID, "allow"); result != "approved" {
		t.Fatalf("owner decision: %s", result)
	}
}

func TestPairingServesItsPublicScript(t *testing.T) {
	h := mountHost(t, mountOptions{})
	asset := h.send(http.MethodGet, "/pairing/client.js", nil, "")
	if asset.status != http.StatusOK || asset.header.Get("Content-Type") != "text/javascript; charset=utf-8" ||
		asset.header.Get("Cache-Control") != "no-store" || asset.header.Get("X-Content-Type-Options") != "nosniff" ||
		asset.header.Get("Set-Cookie") != "" {
		t.Fatalf("asset: %d %v", asset.status, asset.header)
	}
	script, err := scriptFor(h.config)
	if err != nil {
		t.Fatal(err)
	}
	if asset.body != script {
		t.Fatalf("script bytes differ:\n%s", asset.body)
	}
	if head := h.send(http.MethodHead, "/pairing/client.js", nil, ""); head.status != http.StatusOK || head.body != "" {
		t.Fatalf("HEAD: %d %q", head.status, head.body)
	}
	if post := h.send(http.MethodPost, "/pairing/client.js", nil, ""); post.status != http.StatusMethodNotAllowed ||
		post.header.Get("Allow") != "GET, HEAD" {
		t.Fatalf("POST: %d %v", post.status, post.header)
	}
}

func TestPairingRejectsALifetimeTooShortToPoll(t *testing.T) {
	options := testConfig()
	options.Pairing.RequestTTLMs = options.Pairing.PollIntervalMs
	if _, err := New(validationContext(t), options); err == nil ||
		!strings.Contains(err.Error(), "pairing.requestTtlMs must exceed pairing.pollIntervalMs") {
		t.Fatalf("lifetime: %v", err)
	}
	options = testConfig()
	options.Pairing.RetryMaxDelayMs = 1
	if _, err := New(validationContext(t), options); err == nil ||
		!strings.Contains(err.Error(), "pairing.retryMaxDelayMs must be at least pairing.pollIntervalMs") {
		t.Fatalf("retry cap: %v", err)
	}
}

func TestPairingKeepsADelayedOldRequestSeparateFromItsReplacement(t *testing.T) {
	h := mountHost(t, mountOptions{})
	first := h.createPairing()
	if cancelled := h.pollPairing("cancel", first); cancelled.body != `{"status":"cancelled"}` {
		t.Fatalf("cancel: %s", cancelled.body)
	}
	h.advance(time.Duration(h.config.Pairing.RequestIntervalMs) * time.Millisecond)
	replacement := h.createPairing()
	if replacement.ID == first.ID {
		t.Fatal("replacement reused the old identity")
	}
	if rows := h.remote.Pairing().List(); len(rows) != 1 || rows[0].ID != replacement.ID {
		t.Fatalf("pending rows: %+v", rows)
	}
	if result := h.decide(first.ID, "allow"); result != "unavailable" {
		t.Fatalf("stale decision: %s", result)
	}
	h.advance(time.Duration(h.config.Pairing.PollIntervalMs) * time.Millisecond)
	if old := h.pollPairing("status", first); old.body != `{"status":"cancelled"}` || old.header.Get("Set-Cookie") != "" {
		t.Fatalf("old status: %s", old.body)
	}
	if fresh := h.pollPairing("status", replacement); fresh.body != `{"status":"pending"}` {
		t.Fatalf("fresh status: %s", fresh.body)
	}
}
func TestPairingJoinsAnUnfinishedBodyOnUnload(t *testing.T) {
	h := mountHost(t, mountOptions{})
	reader, writer := io.Pipe()
	request, err := http.NewRequest(http.MethodPost, h.origin+"/pairing/request", reader)
	if err != nil {
		t.Fatal(err)
	}
	request.Host = h.authority
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", strings.TrimSuffix(h.publicURL, "/"))
	outcome := make(chan reply, 1)
	go func() {
		response, err := h.client().Do(request)
		if err != nil {
			outcome <- reply{status: -1, body: err.Error()}
			return
		}
		defer response.Body.Close()
		data, _ := io.ReadAll(response.Body)
		outcome <- reply{status: response.StatusCode, body: string(data)}
	}()
	if _, err := writer.Write([]byte(`{"id":"` + randomUUID())); err != nil {
		t.Fatal(err)
	}
	// Let the handler reach its body read before disposal begins.
	time.Sleep(50 * time.Millisecond)
	disposed := make(chan error, 1)
	go func() { disposed <- h.fiber.Dispose() }()
	select {
	case err := <-disposed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("disposal waited for the applicant's body")
	}
	_ = writer.Close()
	select {
	case result := <-outcome:
		if result.status != http.StatusServiceUnavailable || result.body != `{"status":"unavailable"}` {
			t.Fatalf("unfinished body: %d %q", result.status, result.body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the exchange never finished")
	}
	if len(h.remote.Pairing().List()) != 0 {
		t.Fatal("an unfinished body allocated a request")
	}
}
