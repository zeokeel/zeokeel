// Port of DSH packages/client/remote-connection/src/host-route.ts.
//
// Anonymous one-use credential exchange; application RPC remains
// authenticated.

package remoteconnection

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/zeokeel/zeokeel/packages/client/connection"
)

// CredentialTokenPattern is the exact shape of one invitation credential.
var CredentialTokenPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

// maxCredentialBytes bounds the redemption body (43 base64url characters).
const maxCredentialBytes = 43

// loginHeaders are the security headers every exchange response carries.
func loginHeaders(extra ...string) http.Header {
	headers := http.Header{
		"Cache-Control":          {"no-store"},
		"Referrer-Policy":        {"no-referrer"},
		"X-Content-Type-Options": {"nosniff"},
		"Content-Security-Policy": {"default-src 'none'; script-src 'unsafe-inline'; " +
			"style-src 'unsafe-inline'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"},
	}
	for i := 0; i+1 < len(extra); i += 2 {
		headers.Set(extra[i], extra[i+1])
	}
	return headers
}

// LoginRoute is the owning service's current availability and credential
// consumer.
type LoginRoute struct {
	// Root is the advertised application URL.
	Root string
	// Available reports whether Remote login is currently offered.
	Available bool
	// Consume redeems one credential; true only for its sole exchange.
	Consume func(token string) bool
	// IssueCookie signs the browser credential for this request; false
	// refuses issuance.
	IssueCookie func(request *connection.ConnectionTrustRequest) (string, bool)
	// Signal is cancelled when the owning plugin unloads.
	Signal context.Context
}

// IsQrLogin identifies the explicit QR mode without accepting mixed Token
// credentials: exactly one login parameter selects QR exchange and no token
// parameter accompanies it.
func IsQrLogin(target *url.URL) bool {
	if target == nil {
		return false
	}
	query := target.Query()
	modes := query["login"]
	return len(modes) == 1 && modes[0] == "qr" && !query.Has("token")
}

// writeLoginResponse writes the headers and status without a body.
func writeLoginResponse(w http.ResponseWriter, status int, headers http.Header, closeConnection bool) {
	for name, values := range headers {
		w.Header()[name] = values
	}
	if closeConnection {
		w.Header().Set("Connection", "close")
	}
	w.WriteHeader(status)
}

// HandleLogin redeems a raw base64url credential after anonymous source
// admission. The POST is bound to the advertised authority; only a successful
// one-use exchange receives a Remote browser cookie.
func HandleLogin(route LoginRoute, w http.ResponseWriter, r *http.Request) {
	root, err := url.Parse(route.Root)
	if err != nil {
		writeLoginResponse(w, http.StatusForbidden, loginHeaders(), false)
		return
	}
	secure := root.Scheme == "https"
	rootOrigin, rootOK := audienceFor(root.Host, secure)
	requestOrigin, ok := audienceFor(r.Host, secure)
	if !rootOK || !ok || requestOrigin != rootOrigin {
		writeLoginResponse(w, http.StatusForbidden, loginHeaders(), false)
		return
	}
	if !route.Available {
		writeLoginResponse(w, http.StatusForbidden, loginHeaders(), false)
		return
	}
	if contentMediaType(r.Header.Get("Content-Type")) != "text/plain" {
		writeLoginResponse(w, http.StatusBadRequest, loginHeaders(), false)
		return
	}
	if r.ContentLength > maxCredentialBytes {
		writeLoginResponse(w, http.StatusRequestEntityTooLarge, loginHeaders(), true)
		discardBody(r)
		return
	}
	body, outcome := readCredentialBody(route.Signal, r)
	switch outcome {
	case bodyTooLarge:
		writeLoginResponse(w, http.StatusRequestEntityTooLarge, loginHeaders(), true)
		discardBody(r)
		return
	case bodyFailed:
		// A failed body read cannot consume an invitation or issue a browser
		// credential.
		if r.Context().Err() == nil && (route.Signal == nil || route.Signal.Err() == nil) {
			writeLoginResponse(w, http.StatusGone, loginHeaders(), false)
		}
		return
	}
	if route.Signal != nil && route.Signal.Err() != nil || r.Context().Err() != nil {
		return
	}
	token := string(body)
	if !CredentialTokenPattern.MatchString(token) {
		writeLoginResponse(w, http.StatusBadRequest, loginHeaders(), false)
		return
	}
	if !route.Consume(token) {
		headers := loginHeaders()
		headers.Set("Content-Type", "application/json; charset=utf-8")
		writeLoginResponse(w, http.StatusGone, headers, false)
		_, _ = io.WriteString(w, `{"code":"invalid-or-expired"}`)
		return
	}
	cookie, ok := route.IssueCookie(trustRequestOf(r))
	if !ok {
		writeLoginResponse(w, http.StatusForbidden, loginHeaders(), false)
		return
	}
	// An HTTPS public URL may terminate TLS at a proxy before the HTTP listener.
	if root.Scheme == "https" && !strings.Contains(cookie, "; Secure") {
		cookie += "; Secure"
	}
	headers := loginHeaders()
	headers.Set("Set-Cookie", cookie)
	writeLoginResponse(w, http.StatusNoContent, headers, false)
}

// bodyOutcome is how a credential body read ended.
type bodyOutcome int

const (
	bodyComplete bodyOutcome = iota
	bodyTooLarge
	bodyFailed
)

// readCredentialBody reads at most one credential worth of bytes. A body over
// the limit and a transport failure both stop the read; only a complete body
// reaches credential redemption.
func readCredentialBody(signal context.Context, r *http.Request) ([]byte, bodyOutcome) {
	body := make([]byte, 0, maxCredentialBytes)
	chunk := make([]byte, maxCredentialBytes)
	for {
		if signal != nil && signal.Err() != nil {
			return nil, bodyFailed
		}
		n, err := r.Body.Read(chunk)
		if n > 0 {
			body = append(body, chunk[:n]...)
			if len(body) > maxCredentialBytes {
				return nil, bodyTooLarge
			}
		}
		if err == io.EOF {
			return body, bodyComplete
		}
		if err != nil {
			return nil, bodyFailed
		}
	}
}

// discardBody closes an over-sized request body without consuming it, which
// ends the connection once the response is written (DSH `request.destroy()`).
// The close runs off the response goroutine: discarding an unfinished chunked
// body may block, and the answer must not wait for it.
func discardBody(r *http.Request) {
	r.Close = true
	if r.Body == nil {
		return
	}
	go func() { _ = r.Body.Close() }()
}

// contentMediaType is the lowercased media type of a Content-Type header.
func contentMediaType(value string) string {
	media, _, _ := strings.Cut(value, ";")
	return strings.ToLower(strings.TrimSpace(media))
}

// trustRequestOf is the ConnectionTrustRequest view of an HTTP request.
func trustRequestOf(r *http.Request) *connection.ConnectionTrustRequest {
	target := r.RequestURI
	if target == "" && r.URL != nil {
		target = r.URL.RequestURI()
	}
	headers := r.Header.Clone()
	if headers == nil {
		headers = http.Header{}
	}
	if r.Host != "" {
		headers.Set("Host", r.Host)
	}
	return &connection.ConnectionTrustRequest{Headers: headers, Signal: r.Context(), Method: r.Method, URL: target}
}
