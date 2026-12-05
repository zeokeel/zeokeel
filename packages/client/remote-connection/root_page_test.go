// Port of DSH packages/client/remote-connection/tests/root-page.host.spec.ts
// (over real HTTP admission): Remote's public root page and independent
// credentials.

package remoteconnection

import (
	"net/http"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
)

func TestRootPageAnonymousPageAndRemotePeer(t *testing.T) {
	h := mountHost(t, mountOptions{})
	anonymous := h.send(http.MethodGet, "/", nil, "")
	if anonymous.status != http.StatusUnauthorized {
		t.Fatalf("anonymous root: %d %s", anonymous.status, anonymous.body)
	}
	if !strings.Contains(anonymous.header.Get("Content-Type"), "text/html") ||
		anonymous.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("headers: %v", anonymous.header)
	}
	if !strings.Contains(anonymous.body, "<html") ||
		strings.Contains(anonymous.body, `name="token"`) ||
		strings.Contains(anonymous.body, "PRIVATE_APPLICATION") ||
		strings.Contains(anonymous.body, "PRIVATE_BOOT_DATA") {
		t.Fatalf("anonymous page: %s", anonymous.body)
	}
	if len(h.renderedPeers()) != 0 {
		t.Fatal("index rendered for an anonymous request")
	}
	if head := h.send(http.MethodHead, "/", nil, ""); head.status != http.StatusUnauthorized || head.body != "" {
		t.Fatalf("HEAD root: %d %q", head.status, head.body)
	}
	if index := h.send(http.MethodGet, "/index.html", nil, ""); index.status != http.StatusUnauthorized {
		t.Fatalf("index.html: %d", index.status)
	}

	exchanged := h.redeem()
	if exchanged.status != http.StatusNoContent {
		t.Fatalf("exchange: %d %s", exchanged.status, exchanged.body)
	}
	if !strings.Contains(exchanged.header.Get("Set-Cookie"), "HttpOnly; SameSite=Strict") {
		t.Fatalf("cookie: %v", exchanged.header)
	}
	cookie := exchanged.cookie()
	peer, rejection := h.admission(cookie)
	if peer == nil {
		t.Fatalf("Remote cookie rejected: %d", rejection)
	}
	other := h.send(http.MethodGet, "/", http.Header{"Cookie": {cookie}}, "")
	if other.status != http.StatusOK || !strings.Contains(other.body, "PRIVATE_APPLICATION") ||
		!strings.Contains(other.body, "PRIVATE_BOOT_DATA") {
		t.Fatalf("authenticated root: %d %s", other.status, other.body)
	}
	rendered := h.renderedPeers()
	if len(rendered) != 1 || rendered[0] != peer {
		t.Fatalf("rendered peers: %v", rendered)
	}
	head := h.send(http.MethodHead, "/", http.Header{"Cookie": {cookie}}, "")
	if head.status != http.StatusOK || head.body != "" {
		t.Fatalf("authenticated HEAD: %d %q", head.status, head.body)
	}
}

func TestRootPageServesQRModeToAnAuthenticatedBrowser(t *testing.T) {
	h := mountHost(t, mountOptions{tokenEntry: true})
	ticket := h.createTicket()
	entry, err := parseURL(ticket.URL)
	if err != nil {
		t.Fatal(err)
	}
	if entry.Path != "/" || entry.RawQuery != "login=qr" || entry.Fragment == "" {
		t.Fatalf("ticket url: %s", ticket.URL)
	}
	authenticated := h.send(http.MethodPost, "/?login=qr", h.exchangeHeaders(), credentialOf(ticket)).cookie()
	if authenticated == "" {
		t.Fatal("no cookie from the QR exchange")
	}
	for _, headers := range []http.Header{nil, {"Cookie": {authenticated}}} {
		page := h.send(http.MethodGet, "/?login=qr", headers, "")
		if page.status != http.StatusOK || !strings.Contains(page.header.Get("Content-Type"), "text/html") {
			t.Fatalf("qr page: %d %v", page.status, page.header)
		}
		for _, want := range []string{
			"<dsh-device-pairing>", "./pairing/client.js", `<h1 id="title">Connect to this Host</h1>`,
			`id="token-form"`, `id="qr-notice"`, `id="status"`,
		} {
			if !strings.Contains(page.body, want) {
				t.Fatalf("qr page missing %q", want)
			}
		}
		if page.header.Get("Referrer-Policy") != "no-referrer" ||
			!strings.Contains(page.header.Get("Content-Security-Policy"), "frame-ancestors 'none'") ||
			page.header.Get("Set-Cookie") != "" {
			t.Fatalf("qr page headers: %v", page.header)
		}
		if strings.Contains(page.body, "PRIVATE_APPLICATION") || strings.Contains(page.body, "PRIVATE_BOOT_DATA") {
			t.Fatal("qr page leaked the application")
		}
		head := h.send(http.MethodHead, "/?login=qr", headers, "")
		if head.status != http.StatusOK || head.body != "" {
			t.Fatalf("qr HEAD: %d %q", head.status, head.body)
		}
	}
	// The page never consumes the invitation, and the redemption that does
	// carries the same invitation's credential.
	if state := h.remote.Tickets().State(&ticket.ID); state != StateUsed {
		t.Fatalf("ticket after exchange: %s", state)
	}
}

func TestRootPageKeepsSourceRefusalsOutsidePageAndExchange(t *testing.T) {
	h := mountHost(t, mountOptions{})
	ticket := h.createTicket()
	secret := credentialOf(ticket)
	for _, headers := range []http.Header{
		{"Host": {"untrusted.example"}},
		{"Origin": {"http://untrusted.example"}},
		{"Sec-Fetch-Site": {"cross-site"}},
	} {
		page := h.send(http.MethodGet, "/", headers, "")
		if page.status != http.StatusForbidden || strings.Contains(page.body, "<html") {
			t.Fatalf("%v page: %d %q", headers, page.status, page.body)
		}
		qrPage := h.send(http.MethodGet, "/?login=qr", headers, "")
		if qrPage.status != http.StatusForbidden || strings.Contains(qrPage.body, "<html") {
			t.Fatalf("%v qr page: %d %q", headers, qrPage.status, qrPage.body)
		}
		exchange := h.send(http.MethodPost, "/?login=qr", withHeaders(h.exchangeHeaders(), headers), secret)
		if exchange.status != http.StatusForbidden {
			t.Fatalf("%v exchange: %d", headers, exchange.status)
		}
	}
	if state := h.remote.Tickets().State(&ticket.ID); state != StatePending {
		t.Fatalf("ticket after refusals: %s", state)
	}
	if len(h.renderedPeers()) != 0 {
		t.Fatal("index rendered despite source refusals")
	}
	exchanged := h.send(http.MethodPost, "/?login=qr", h.exchangeHeaders(), secret)
	if exchanged.status != http.StatusNoContent {
		t.Fatalf("exchange after refusals: %d", exchanged.status)
	}
}

func TestRootPageRemoteCookieIsIndependentOfTokenAndReload(t *testing.T) {
	h := mountHost(t, mountOptions{tokenEntry: true})
	exchanged := h.redeem()
	cookie := exchanged.cookie()
	peer, rejection := h.admission(cookie)
	if peer == nil {
		t.Fatalf("Remote cookie rejected: %d", rejection)
	}
	// A reload keeps the durable credential.
	if err := h.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if restored, _ := h.admission(cookie); restored != nil {
		t.Fatal("Remote cookie survived provider unload (the Peer must be disposed)")
	}
	mountPlugin(t, h.root, &Plugin{}, configValue(h.config))
	reloaded, rejection := h.admission(cookie)
	if reloaded == nil {
		t.Fatalf("Remote cookie did not survive reload: %d", rejection)
	}
	if page := h.send(http.MethodGet, "/", http.Header{"Cookie": {cookie}}, ""); page.status != http.StatusOK {
		t.Fatalf("root after reload: %d", page.status)
	}
}

func TestRootPageTrustsAnExplicitlyAdmittedPeer(t *testing.T) {
	h := mountHost(t, mountOptions{})
	service, err := h.root.Require(connection.Key)
	if err != nil {
		t.Fatal(err)
	}
	peer, err := service.CreatePeer(h.root, connection.PeerOptions{Principal: webserver.OwnerPrincipal()})
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequest(http.MethodGet, h.origin+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := h.server.ReadResource(request, peer)
	if err != nil {
		t.Fatal(err)
	}
	if response.Status != http.StatusOK {
		t.Fatalf("read: %d", response.Status)
	}
	rendered := h.renderedPeers()
	if len(rendered) != 1 || rendered[0] != peer {
		t.Fatalf("rendered peers: %v", rendered)
	}
}

func TestRootPageReportsProviderFaultsAsUnavailable(t *testing.T) {
	h := mountHost(t, mountOptions{})
	service, err := h.root.Require(connection.Key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Authentication().Register(h.root, panicProvider{}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/", "/?login=qr"} {
		page := h.send(http.MethodGet, path, nil, "")
		if page.status != http.StatusServiceUnavailable {
			t.Fatalf("%s: %d %q", path, page.status, page.body)
		}
		for _, unwanted := range []string{"<html", "PRIVATE_APPLICATION", "PRIVATE_BOOT_DATA"} {
			if strings.Contains(page.body, unwanted) {
				t.Fatalf("%s leaked %q", path, unwanted)
			}
		}
	}
	if len(h.renderedPeers()) != 0 {
		t.Fatal("index rendered despite a provider fault")
	}
}

// panicProvider is a verifier that always fails; Connection reports a fault
// as 503 without trying later providers' successes.
type panicProvider struct{}

func (panicProvider) Authenticate(*connection.ConnectionTrustRequest) webserver.PeerScope {
	panic("unavailable fixture provider")
}

func TestRootPageRemovesItsSurfaceOnUnload(t *testing.T) {
	h := mountHost(t, mountOptions{})
	ticket := h.createTicket()
	cookie := h.redeem().cookie()
	if err := h.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	// The pairing endpoints and the generated script are gone; `/` now falls
	// through to the Web application's authenticated fallback, which never
	// renders Remote's anonymous page.
	for _, path := range []string{"/pairing/client.js", "/pairing/request", "/pairing/status"} {
		if response := h.send(http.MethodGet, path, nil, ""); response.status != http.StatusNotFound {
			t.Fatalf("GET %s after unload: %d", path, response.status)
		}
	}
	if response := h.send(http.MethodPost, "/pairing/request", http.Header{"Content-Type": {"application/json"}}, `{"id":"x","secret":"y"}`); strings.Contains(response.body, `"status"`) {
		t.Fatalf("pairing POST after unload answered: %d %q", response.status, response.body)
	}
	for _, path := range []string{"/", "/?login=qr"} {
		response := h.send(http.MethodGet, path, nil, "")
		if response.status == http.StatusOK || strings.Contains(response.body, "dsh-device-pairing") {
			t.Fatalf("%s after unload: %d %q", path, response.status, response.body)
		}
	}
	if peer, _ := h.admission(cookie); peer != nil {
		t.Fatal("cookie still admitted after unload")
	}
	if _, err := h.remote.Create(h.ownerInvocation()); err == nil {
		t.Fatal("create worked after unload")
	} else if remote := gateway.RemoteErrorOf(err); remote == nil || remote.Code != CodeDisposed {
		t.Fatalf("create after unload: %v", err)
	}
	_ = ticket
}

func withHeaders(base, extra http.Header) http.Header {
	merged := http.Header{}
	for name, values := range base {
		merged[name] = values
	}
	for name, values := range extra {
		merged[name] = values
	}
	return merged
}

// keep the cordis import used by the composition fixtures reachable here.
var _ = cordis.Active
var _ = gateway.RemoteErrorOf
