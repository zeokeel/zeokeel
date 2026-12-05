// Port of DSH packages/web/web-fetch-http/tests/network-error.spec.ts. DSH
// mocks undici's fetch to reject with each shape; here the provider's
// transport rejects with the Go equivalent (a *url.Error around the cause, as
// net/http's Client.Do returns), plus Go's own typed network errors.

package webfetchhttp

import (
	"context"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"syscall"
	"testing"

	"github.com/zeokeel/zeokeel/packages/web/web"
)

// systemError is a Node-style system error carrying `code`.
type systemError struct {
	message string
	code    string
	cause   error
}

func (e *systemError) Error() string     { return e.message }
func (e *systemError) ErrorCode() string { return e.code }
func (e *systemError) Unwrap() error     { return e.cause }

// plainError is an Error with an optional cause and no code.
type plainError struct {
	message string
	cause   error
}

func (e *plainError) Error() string { return e.message }
func (e *plainError) Unwrap() error { return e.cause }

// aggregateError is a JS AggregateError.
type aggregateError struct {
	message string
	errors  []error
}

func (e *aggregateError) Error() string   { return e.message }
func (e *aggregateError) Unwrap() []error { return e.errors }

// failingTransport rejects every request with failure.
type failingTransport struct{ failure error }

func (f failingTransport) RoundTrip(*http.Request) (*http.Response, error) { return nil, f.failure }

// fetchFailed is undici's generic rejection around a cause (net/http's
// *url.Error).
func fetchFailed(cause error) error {
	return &url.Error{Op: "Get", URL: "http://origin.test/", Err: cause}
}

func rejectionFor(t *testing.T, failure error) (string, string) {
	t.Helper()
	p := NewHttpFetchProvider(HttpFetchLimits{MaxResponseBytes: 1000, MaxBodyChars: 1000, TimeoutMs: 5000, MaxRedirects: 0, UserAgent: "test-agent/1.0"})
	// Client.Do wraps a transport failure in *url.Error itself.
	var wrapped *url.Error
	if errors.As(failure, &wrapped) && wrapped == failure {
		failure = wrapped.Err
	}
	p.client.Transport = failingTransport{failure}
	_, err := p.Fetch(context.Background(), web.WebFetchRequest{URL: "http://origin.test/"})
	var webErr *web.WebError
	if !errors.As(err, &webErr) {
		t.Fatalf("rejection %v", err)
	}
	return webErr.Code, webErr.Message
}

func TestTransportFailureClasses(t *testing.T) {
	cases := []struct{ detail, systemCode, code, summary string }{
		{"getaddrinfo ENOTFOUND origin.test", "ENOTFOUND", "WEB_FETCH_DNS_FAILED", "could not resolve the host name"},
		{"getaddrinfo EAI_AGAIN origin.test", "EAI_AGAIN", "WEB_FETCH_DNS_FAILED", "could not resolve the host name"},
		{"connect ECONNREFUSED 127.0.0.1:8080", "ECONNREFUSED", "WEB_FETCH_CONNECTION_REFUSED", "the server refused the connection"},
		{"Connect Timeout Error", "UND_ERR_CONNECT_TIMEOUT", "WEB_FETCH_CONNECTION_TIMEOUT", "the connection timed out"},
		{"read ETIMEDOUT", "ETIMEDOUT", "WEB_FETCH_CONNECTION_TIMEOUT", "the connection timed out"},
		{"Hostname mismatch", "HOSTNAME_MISMATCH", "WEB_FETCH_CERTIFICATE_INVALID", "the server certificate could not be verified"},
		{"self-signed certificate", "DEPTH_ZERO_SELF_SIGNED_CERT", "WEB_FETCH_CERTIFICATE_INVALID", "the server certificate could not be verified"},
		{"certificate has expired", "CERT_HAS_EXPIRED", "WEB_FETCH_CERTIFICATE_INVALID", "the server certificate could not be verified"},
		{"Hostname/IP does not match certificate's altnames", "ERR_TLS_CERT_ALTNAME_INVALID", "WEB_FETCH_CERTIFICATE_INVALID", "the server certificate could not be verified"},
		{"read ECONNRESET", "ECONNRESET", "WEB_FETCH_CONNECTION_INTERRUPTED", "the connection was interrupted"},
		{"other side closed", "UND_ERR_SOCKET", "WEB_FETCH_CONNECTION_INTERRUPTED", "the connection was interrupted"},
		{"connect ENETUNREACH 10.0.0.1:443", "ENETUNREACH", "WEB_FETCH_NETWORK_UNREACHABLE", "the network or host is unreachable"},
		{"connect EHOSTUNREACH 10.0.0.1:443", "EHOSTUNREACH", "WEB_FETCH_NETWORK_UNREACHABLE", "the network or host is unreachable"},
	}
	for _, c := range cases {
		code, message := rejectionFor(t, fetchFailed(&systemError{message: c.detail, code: c.systemCode}))
		if want := "web fetch failed: " + c.summary + " (" + c.systemCode + "): " + c.detail; code != c.code || message != want {
			t.Fatalf("%s: %s %q", c.systemCode, code, message)
		}
	}
	expect := func(failure error, code, message string) {
		t.Helper()
		gotCode, gotMessage := rejectionFor(t, failure)
		if gotCode != code || gotMessage != message {
			t.Fatalf("got %s %q, want %s %q", gotCode, gotMessage, code, message)
		}
	}
	expect(fetchFailed(&systemError{message: "write EPROTO", code: "EPROTO"}), "WEB_FETCH_NETWORK_ERROR",
		"web fetch failed: the network request failed (EPROTO): write EPROTO")
	expect(fetchFailed(&plainError{message: "bad port"}), "WEB_FETCH_NETWORK_ERROR",
		"web fetch failed: the network request failed: bad port")
}

func TestMultiAddressTransportFailures(t *testing.T) {
	expect := func(failure error, code, message string) {
		t.Helper()
		gotCode, gotMessage := rejectionFor(t, failure)
		if (code != "" && gotCode != code) || gotMessage != message {
			t.Fatalf("got %s %q, want %s %q", gotCode, gotMessage, code, message)
		}
	}
	sys := func(message, code string) error { return &systemError{message: message, code: code} }
	expect(fetchFailed(&aggregateError{errors: []error{sys("connect ECONNREFUSED ::1:8080", "ECONNREFUSED"), sys("connect ECONNREFUSED 127.0.0.1:8080", "ECONNREFUSED")}}),
		"WEB_FETCH_CONNECTION_REFUSED",
		"web fetch failed: the server refused the connection (ECONNREFUSED): connect ECONNREFUSED ::1:8080; connect ECONNREFUSED 127.0.0.1:8080")
	expect(fetchFailed(&aggregateError{errors: []error{sys("connect ENETUNREACH 2001:db8::1:443", "ENETUNREACH"), sys("connect ECONNREFUSED 192.0.2.1:443", "ECONNREFUSED")}}),
		"WEB_FETCH_CONNECTION_REFUSED",
		"web fetch failed: the server refused the connection: connect ENETUNREACH 2001:db8::1:443; connect ECONNREFUSED 192.0.2.1:443")
	expect(fetchFailed(&aggregateError{errors: []error{sys("connect ETIMEDOUT 2001:db8::1:443", "ETIMEDOUT"), sys("connect ECONNREFUSED 192.0.2.1:443", "ECONNREFUSED")}}),
		"WEB_FETCH_NETWORK_ERROR",
		"web fetch failed: the network request failed: connect ETIMEDOUT 2001:db8::1:443; connect ECONNREFUSED 192.0.2.1:443")
	attempts := func(n int) error {
		var list []error
		for i := 1; i <= n; i++ {
			list = append(list, &plainError{message: "attempt " + string(rune('0'+i))})
		}
		return fetchFailed(&aggregateError{errors: list})
	}
	expect(attempts(4), "", "web fetch failed: the network request failed: attempt 1; attempt 2; attempt 3; attempt 4")
	expect(attempts(5), "", "web fetch failed: the network request failed: attempt 1; attempt 2; attempt 3; attempt 4; 1 more")
	// A nested aggregate is not expanded (DSH passes the outer aggregate as
	// the rejection itself; classification runs on the same chain).
	inner := &aggregateError{message: "inner attempts", errors: []error{&plainError{message: "deep"}}}
	if failure := ClassifyTransportFailure(&aggregateError{errors: []error{inner}}); failure.Message != "the network request failed: inner attempts" {
		t.Fatal(failure)
	}
}

func TestTransportFailureDetail(t *testing.T) {
	// A chain of hop 5 → … → hop 0 follows four hops.
	var chain error = &plainError{message: "hop 0"}
	for hop := 1; hop <= 5; hop++ {
		chain = &plainError{message: "hop " + string(rune('0'+hop)), cause: chain}
	}
	if failure := ClassifyTransportFailure(chain); failure.Message != "the network request failed: hop 1" {
		t.Fatal(failure)
	}
	// An empty innermost message falls back to the rejection's text.
	if code, message := rejectionFor(t, fetchFailed(&aggregateError{})); code != "WEB_FETCH_NETWORK_ERROR" ||
		message != `web fetch failed: the network request failed: Get "http://origin.test/": ` {
		t.Fatal(code, message)
	}
	long := func(n int) error {
		return fetchFailed(&systemError{message: strings.Repeat("x", n), code: "ERR_TLS_CERT_ALTNAME_INVALID"})
	}
	prefix := "web fetch failed: the server certificate could not be verified (ERR_TLS_CERT_ALTNAME_INVALID): "
	if _, message := rejectionFor(t, long(500)); message != prefix+strings.Repeat("x", 500) {
		t.Fatal(message)
	}
	if _, message := rejectionFor(t, long(501)); message != prefix+strings.Repeat("x", 500)+"…" {
		t.Fatal(message)
	}
}

// TestGoNetworkErrorCodes checks the Go typed-error → Node system code map.
func TestGoNetworkErrorCodes(t *testing.T) {
	cases := []struct {
		err  error
		code string
	}{
		{&net.DNSError{Err: "no such host", Name: "origin.test", IsNotFound: true}, "WEB_FETCH_DNS_FAILED"},
		{&net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}, "WEB_FETCH_CONNECTION_REFUSED"},
		{&net.OpError{Op: "read", Net: "tcp", Err: os.NewSyscallError("read", syscall.ECONNRESET)}, "WEB_FETCH_CONNECTION_INTERRUPTED"},
		{&net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ENETUNREACH)}, "WEB_FETCH_NETWORK_UNREACHABLE"},
		{&net.OpError{Op: "dial", Net: "tcp", Err: os.ErrDeadlineExceeded}, "WEB_FETCH_CONNECTION_TIMEOUT"},
		{x509.HostnameError{Host: "origin.test", Certificate: &x509.Certificate{}}, "WEB_FETCH_CERTIFICATE_INVALID"},
		{x509.CertificateInvalidError{Reason: x509.Expired, Cert: &x509.Certificate{}}, "WEB_FETCH_CERTIFICATE_INVALID"},
	}
	for _, c := range cases {
		if failure := ClassifyTransportFailure(fetchFailed(c.err)); failure.Code != c.code {
			t.Fatalf("%v: %v", c.err, failure)
		}
	}
	if failure := ClassifyTransportFailure(fetchFailed(&net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)})); failure.Message != "the server refused the connection (ECONNREFUSED): dial tcp: connect: connection refused" {
		t.Fatal(failure.Message)
	}
}
