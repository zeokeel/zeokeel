// Port of DSH packages/experimental/liveshare/src/host/relay-fetch.ts.
//
// Relay HTTP calls over a connection owned by one share host.
//
// DSH builds an undici dispatcher per transport so Relay traffic never shares
// the process-wide transport and keeps HTTP/2. Go's net/http keeps a per-client
// Transport with the same properties (connection pooling owned by the caller,
// HTTP/2 enabled for HTTPS by default), and a deployment's proxy variables are
// read from the process environment exactly as `createRouteDispatcher` does,
// so the Relay transport below is one `http.Client` per host.

package liveshare

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"sync"

	"golang.org/x/net/http/httpproxy"
)

// RelayFetch performs one Relay request (DSH `RelayFetch`). The caller owns
// the request's cancellation through ctx, which is DSH's AbortSignal.
type RelayFetch func(ctx context.Context, request *http.Request) (*http.Response, error)

// RelayEnvironment resolves one proxy setting by name (DSH `RelayEnvironment`).
type RelayEnvironment func(name string) (string, bool)

// RelayTransport is one host-owned Relay transport and the connection pool it
// must close.
type RelayTransport struct {
	mu     sync.Mutex
	client *http.Client
	closed bool
}

// ProcessRelayEnvironment resolves one proxy setting from the process
// environment.
func ProcessRelayEnvironment(name string) (string, bool) {
	value, ok := os.LookupEnv(name)
	if !ok || value == "" {
		return "", false
	}
	return value, true
}

// relayProxyConfig reads the proxy policy the process environment states,
// honouring the upper- and lower-case spellings a deployment may carry.
func relayProxyConfig(environment RelayEnvironment) *httpproxy.Config {
	if environment == nil {
		environment = ProcessRelayEnvironment
	}
	read := func(upper, lower string) string {
		if value, ok := environment(upper); ok && value != "" {
			return value
		}
		value, _ := environment(lower)
		return value
	}
	return &httpproxy.Config{
		HTTPProxy:  read("HTTP_PROXY", "http_proxy"),
		HTTPSProxy: read("HTTPS_PROXY", "https_proxy"),
		NoProxy:    read("NO_PROXY", "no_proxy"),
	}
}

// CreateRelayTransport builds one Relay transport with a pool owned by the
// caller.
func CreateRelayTransport(environment RelayEnvironment) *RelayTransport {
	proxyFor := relayProxyConfig(environment).ProxyFunc()
	transport := &http.Transport{ForceAttemptHTTP2: true, Proxy: func(request *http.Request) (*url.URL, error) {
		return proxyFor(request.URL)
	}}
	return &RelayTransport{client: &http.Client{Transport: transport}}
}

// Fetch sends one Relay request over this transport.
func (t *RelayTransport) Fetch(ctx context.Context, request *http.Request) (*http.Response, error) {
	t.mu.Lock()
	client := t.client
	closed := t.closed
	t.mu.Unlock()
	if client == nil || closed {
		return nil, errRelayTransportClosed
	}
	if ctx != nil {
		request = request.WithContext(ctx)
	}
	return client.Do(request)
}

// Close releases this transport's pool.
func (t *RelayTransport) Close() {
	t.mu.Lock()
	client := t.client
	t.client = nil
	t.closed = true
	t.mu.Unlock()
	if client == nil {
		return
	}
	if transport, ok := client.Transport.(*http.Transport); ok {
		transport.CloseIdleConnections()
	}
}

// errRelayTransportClosed is the answer a request gets after Close.
var errRelayTransportClosed = closedTransportError{}

type closedTransportError struct{}

func (closedTransportError) Error() string { return "liveshare: relay transport is closed" }

// The module-level transport used by callers that have not moved to an owned
// one (DSH `defaultTransport`).
var (
	defaultTransportMu    sync.Mutex
	defaultEnvironment    RelayEnvironment = ProcessRelayEnvironment
	defaultRelayTransport                  = CreateRelayTransport(defaultEnvironment)
)

// ConfigureRelayFetchEnvironment resolves the module-level transport through
// another environment lookup, usually a launcher snapshot.
func ConfigureRelayFetchEnvironment(lookup RelayEnvironment) {
	defaultTransportMu.Lock()
	defer defaultTransportMu.Unlock()
	defaultEnvironment = lookup
	defaultRelayTransport = CreateRelayTransport(lookup)
}

// RelayFetchDefault sends one Relay request over the module-level transport.
func RelayFetchDefault(ctx context.Context, request *http.Request) (*http.Response, error) {
	defaultTransportMu.Lock()
	transport := defaultRelayTransport
	defaultTransportMu.Unlock()
	return transport.Fetch(ctx, request)
}

// CloseRelayFetch closes the module-level transport and replaces it.
func CloseRelayFetch() {
	defaultTransportMu.Lock()
	transport := defaultRelayTransport
	defaultRelayTransport = CreateRelayTransport(defaultEnvironment)
	defaultTransportMu.Unlock()
	transport.Close()
}
