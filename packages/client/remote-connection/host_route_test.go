// Port of DSH packages/client/remote-connection/tests/login.host.spec.ts
// (the exchange half): QR login credentials and the anonymous one-use
// exchange over real HTTP.

package remoteconnection

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/zeokeel/zeokeel/packages/client/connection"
)

// loginHarness is one anonymous exchange endpoint.
type loginHarness struct {
	server    *httptest.Server
	mu        sync.Mutex
	issued    map[string]bool
	consumed  map[string]bool
	available bool
	root      string
	issue     func(*connection.ConnectionTrustRequest) (string, bool)
	signal    context.Context
}

func newLoginHarness(t *testing.T, root string, available bool) *loginHarness {
	t.Helper()
	h := &loginHarness{
		issued: map[string]bool{}, consumed: map[string]bool{}, available: available, root: root,
		issue: func(*connection.ConnectionTrustRequest) (string, bool) {
			return "dsh-remote-fixture=v1.body.signature; Max-Age=60; Path=/; HttpOnly; SameSite=Strict", true
		},
	}
	h.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		HandleLogin(LoginRoute{
			Root:      h.root,
			Available: h.available,
			Consume: func(token string) bool {
				h.mu.Lock()
				defer h.mu.Unlock()
				if !h.issued[token] || h.consumed[token] {
					return false
				}
				h.consumed[token] = true
				return true
			},
			IssueCookie: h.issue,
			Signal:      h.signal,
		}, w, r)
	}))
	t.Cleanup(h.server.Close)
	return h
}

// issueTicket makes one token redeemable, as create() would.
func (h *loginHarness) issueTicket(token string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.issued[token] = true
}

// post exchanges one credential.
func (h *loginHarness) post(t *testing.T, token string, headers http.Header) *http.Response {
	t.Helper()
	return h.postBody(t, strings.NewReader(token), headers)
}

func (h *loginHarness) postBody(t *testing.T, body io.Reader, headers http.Header) *http.Response {
	t.Helper()
	request, err := http.NewRequest(http.MethodPost, h.server.URL+"/?login=qr", body)
	if err != nil {
		t.Fatal(err)
	}
	request.Host = "login.example"
	request.Header.Set("Content-Type", "text/plain")
	request.Header.Set("Origin", "https://login.example")
	for name, values := range headers {
		switch {
		case strings.EqualFold(name, "Host"):
			request.Host = values[0]
		case strings.EqualFold(name, "Content-Length"):
			var declared int64
			if _, err := fmt.Sscan(values[0], &declared); err == nil {
				request.ContentLength = declared
			}
		default:
			request.Header[name] = values
		}
	}
	response, err := (&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(request)
	if err != nil {
		t.Fatal(err)
	}
	return response
}

func (h *loginHarness) exchange(t *testing.T, token string, headers http.Header) (int, http.Header) {
	t.Helper()
	response := h.post(t, token, headers)
	defer response.Body.Close()
	_, _ = io.ReadAll(response.Body)
	return response.StatusCode, response.Header
}

func TestIsQrLogin(t *testing.T) {
	accepted := []string{"/?login=qr", "/?login=qr&x=1", "/?x=1&login=qr"}
	for _, target := range accepted {
		parsed, err := parseURL(target)
		if err != nil {
			t.Fatal(err)
		}
		if !IsQrLogin(parsed) {
			t.Fatalf("%s should select QR mode", target)
		}
	}
	refused := []string{
		"/", "/?login=other", "/?login=qr&login=qr", "/?login=qr&login=other",
		"/?login=qr&token=invalid", "/?token=abc", "/?login=",
	}
	for _, target := range refused {
		parsed, err := parseURL(target)
		if err != nil {
			t.Fatal(err)
		}
		if IsQrLogin(parsed) {
			t.Fatalf("%s should not select QR mode", target)
		}
	}
	if IsQrLogin(nil) {
		t.Fatal("nil URL selected QR mode")
	}
}

func TestHandleLoginExchangesOneCredential(t *testing.T) {
	h := newLoginHarness(t, "https://login.example/ui/", true)
	token := strings.Repeat("a", 43)
	h.issueTicket(token)
	status, headers := h.exchange(t, token, nil)
	if status != http.StatusNoContent {
		t.Fatalf("status %d", status)
	}
	cookie := headers.Get("Set-Cookie")
	if !strings.Contains(cookie, "; Secure") || !strings.Contains(cookie, "HttpOnly") {
		t.Fatalf("cookie: %s", cookie)
	}
	for name, want := range map[string]string{
		"Cache-Control": "no-store", "Referrer-Policy": "no-referrer", "X-Content-Type-Options": "nosniff",
	} {
		if headers.Get(name) != want {
			t.Fatalf("%s: %q", name, headers.Get(name))
		}
	}
	if !strings.Contains(headers.Get("Content-Security-Policy"), "form-action 'none'") {
		t.Fatalf("csp: %s", headers.Get("Content-Security-Policy"))
	}
	// One use only.
	if replay, _ := h.exchange(t, token, nil); replay != http.StatusGone {
		t.Fatalf("replay: %d", replay)
	}
	// A 43-character token this Host never issued is gone too.
	if other, _ := h.exchange(t, strings.Repeat("b", 43), nil); other != http.StatusGone {
		t.Fatalf("unknown token: %d", other)
	}
}

func TestHandleLoginRefusesWrongHosts(t *testing.T) {
	h := newLoginHarness(t, "https://login.example/ui/", true)
	token := strings.Repeat("a", 43)
	h.issueTicket(token)
	for _, host := range []string{"evil.example", "other.example", "login.example:8443"} {
		status, headers := h.exchange(t, token, http.Header{"Host": {host}})
		if status != http.StatusForbidden || headers.Get("Set-Cookie") != "" {
			t.Fatalf("%s: %d %v", host, status, headers)
		}
	}
	// The scheme-default port and superdomains of the advertised authority
	// still name the same Host.
	if status, _ := h.exchange(t, token, http.Header{"Host": {"LOGIN.EXAMPLE:443"}}); status != http.StatusNoContent {
		t.Fatalf("normalized host: %d", status)
	}
}

func TestHandleLoginRefusesUnavailableAndNonPlainBodies(t *testing.T) {
	unavailable := newLoginHarness(t, "https://login.example/ui/", false)
	if status, headers := unavailable.exchange(t, strings.Repeat("a", 43), nil); status != http.StatusForbidden || headers.Get("Set-Cookie") != "" {
		t.Fatalf("unavailable: %d", status)
	}
	h := newLoginHarness(t, "https://login.example/ui/", true)
	for _, contentType := range []string{"application/json", "text/plainx", ""} {
		status, headers := h.exchange(t, strings.Repeat("a", 43), http.Header{"Content-Type": {contentType}})
		if status != http.StatusBadRequest || headers.Get("Set-Cookie") != "" {
			t.Fatalf("%q: %d", contentType, status)
		}
	}
	// A charset parameter is still text/plain.
	h.issueTicket(strings.Repeat("a", 43))
	if status, _ := h.exchange(t, strings.Repeat("a", 43), http.Header{"Content-Type": {"text/plain; charset=utf-8"}}); status != http.StatusNoContent {
		t.Fatalf("charset: %d", status)
	}
}

func TestHandleLoginRejectsMalformedCredentials(t *testing.T) {
	h := newLoginHarness(t, "https://login.example/ui/", true)
	for _, token := range []string{"", "short", strings.Repeat("é", 20), strings.Repeat("a", 42), strings.Repeat("a", 41) + "!", "x" + strings.Repeat("=", 42)} {
		status, headers := h.exchange(t, token, nil)
		if status != http.StatusBadRequest || headers.Get("Set-Cookie") != "" {
			t.Fatalf("%q: %d", token, status)
		}
	}
}

func TestHandleLoginBoundsDeclaredAndStreamedBodies(t *testing.T) {
	h := newLoginHarness(t, "https://login.example/ui/", true)
	h.issueTicket(strings.Repeat("a", 44))
	if status, headers := h.exchange(t, strings.Repeat("a", 44), http.Header{"Content-Length": {"44"}}); status != http.StatusRequestEntityTooLarge {
		t.Fatalf("declared: %d %v", status, headers)
	}
	// An unknown-length body streams past the bound.
	streamed := h.postBody(t, io.MultiReader(strings.NewReader(strings.Repeat("a", 44))), nil)
	defer streamed.Body.Close()
	if streamed.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("streamed: %d", streamed.StatusCode)
	}
	h.mu.Lock()
	count := len(h.consumed)
	h.mu.Unlock()
	if count != 0 {
		t.Fatalf("an over-sized body consumed %d credentials", count)
	}
}

func TestHandleLoginRefusesIssuanceWithoutACookie(t *testing.T) {
	h := newLoginHarness(t, "https://login.example/ui/", true)
	h.issue = func(*connection.ConnectionTrustRequest) (string, bool) { return "", false }
	h.issueTicket(strings.Repeat("a", 43))
	status, headers := h.exchange(t, strings.Repeat("a", 43), nil)
	if status != http.StatusForbidden || headers.Get("Set-Cookie") != "" {
		t.Fatalf("refused issuance: %d %v", status, headers)
	}
	// The invitation was consumed by the successful (if unissued) exchange.
	if replay, _ := h.exchange(t, strings.Repeat("a", 43), nil); replay != http.StatusGone {
		t.Fatalf("replay: %d", replay)
	}
}

func TestHandleLoginAllowsExactlyOneOfTwoOverlappingExchanges(t *testing.T) {
	h := newLoginHarness(t, "https://login.example/ui/", true)
	token := strings.Repeat("a", 43)
	h.issueTicket(token)
	var wg sync.WaitGroup
	statuses := make([]int, 4)
	for i := range statuses {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			status, _ := h.exchange(t, token, nil)
			statuses[index] = status
		}(i)
	}
	wg.Wait()
	issued, gone := 0, 0
	for _, status := range statuses {
		switch status {
		case http.StatusNoContent:
			issued++
		case http.StatusGone:
			gone++
		default:
			t.Fatalf("unexpected status %d", status)
		}
	}
	if issued != 1 || gone != 3 {
		t.Fatalf("issued %d gone %d", issued, gone)
	}
}

func TestHandleLoginKeepsHTTPCookiesUnsecured(t *testing.T) {
	h := newLoginHarness(t, "http://login.example/ui/", true)
	h.issueTicket(strings.Repeat("a", 43))
	status, headers := h.exchange(t, strings.Repeat("a", 43), http.Header{"Host": {"login.example:80"}})
	if status != http.StatusNoContent {
		t.Fatalf("status %d", status)
	}
	if strings.Contains(headers.Get("Set-Cookie"), "; Secure") {
		t.Fatalf("cookie: %s", headers.Get("Set-Cookie"))
	}
}

func TestHandleLoginStopsAtThePluginLifetime(t *testing.T) {
	h := newLoginHarness(t, "https://login.example/ui/", true)
	lifetime, abort := context.WithCancel(context.Background())
	h.signal = lifetime
	h.issueTicket(strings.Repeat("a", 43))
	abort()
	status, headers := h.exchange(t, strings.Repeat("a", 43), nil)
	if status != 0 && status != http.StatusOK {
		t.Fatalf("status after abort: %d", status)
	}
	if headers.Get("Set-Cookie") != "" {
		t.Fatalf("cookie after abort: %s", headers.Get("Set-Cookie"))
	}
	h.mu.Lock()
	consumed := len(h.consumed)
	h.mu.Unlock()
	if consumed != 0 {
		t.Fatalf("aborted exchange consumed %d credentials", consumed)
	}
}
