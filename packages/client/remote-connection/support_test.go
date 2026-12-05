// Go test fixtures: a memory credential provider (DSH's MemoryCredentials), a
// Web application stand-in for the advertised URL, and one composition that
// mounts the real Host transport — webserver, client-connection,
// frontend-static and this package — so the anonymous browser surface is
// exercised over real HTTP.

package remoteconnection

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/client/remote-connection/anonymous"
	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	frontendstatic "github.com/zeokeel/zeokeel/packages/host/frontend-static"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// memoryStore is DSH's MemoryCredentials: an in-memory record store whose
// mutations are serialized and counted.
type memoryStore struct {
	mu       sync.Mutex
	records  map[credentials.CredentialKey]*credentials.CredentialRecord
	writes   int
	modifies int
	keys     []credentials.CredentialKey
	// fail makes every ModifyRecord call fail with this error.
	fail error
	// discard makes ModifyRecord report no stored record.
	discard bool
	// hook runs inside ModifyRecord before the mutation (test interleaving).
	hook func()
	// forceReturn is the record ModifyRecord reports (DSH's committing
	// competitor).
	forceReturn *credentials.CredentialRecord
}

func newMemoryStore(seed ...*credentials.CredentialRecord) *memoryStore {
	store := &memoryStore{records: map[credentials.CredentialKey]*credentials.CredentialRecord{}}
	if len(seed) > 0 && seed[0] != nil {
		store.records[remoteAuthRecordKey] = seed[0]
	}
	return store
}

var errOutsideFixture = fmt.Errorf("reference resolution is outside this fixture")

func (m *memoryStore) Resolve(credentials.CredentialRef) (*credentials.ResolvedCredential, error) {
	return nil, errOutsideFixture
}

func (m *memoryStore) Describe(credentials.CredentialRef) (credentials.CredentialInfo, error) {
	return credentials.CredentialInfo{}, errOutsideFixture
}

func (m *memoryStore) Set(credentials.CredentialRef, string) error { return errOutsideFixture }

func (m *memoryStore) Unset(credentials.CredentialRef) error { return errOutsideFixture }

func (m *memoryStore) ReadRecord(key credentials.CredentialKey) (*credentials.CredentialRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.records[key], nil
}

func (m *memoryStore) DescribeRecord(credentials.CredentialKey) (credentials.CredentialRecordInfo, error) {
	return credentials.CredentialRecordInfo{}, errOutsideFixture
}

func (m *memoryStore) ListRecords() ([]credentials.CredentialRecordEntry, error) {
	return nil, errOutsideFixture
}

func (m *memoryStore) ModifyRecord(key credentials.CredentialKey, mutate credentials.RecordMutation) (*credentials.CredentialRecord, error) {
	m.mu.Lock()
	m.modifies++
	m.keys = append(m.keys, key)
	if m.fail != nil {
		err := m.fail
		m.mu.Unlock()
		return nil, err
	}
	current := m.records[key]
	hook := m.hook
	m.mu.Unlock()
	if hook != nil {
		hook()
	}
	next, err := mutate(current)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	// A durable store commits atomically against every other writer, including
	// ones outside this process: when the record changed under `current`, that
	// record is the committed one and this mutation adopts it instead of
	// overwriting it.
	if committed := m.records[key]; committed != current {
		if m.discard {
			return nil, nil
		}
		if m.forceReturn != nil {
			return m.forceReturn, nil
		}
		return committed, nil
	}
	if next != nil {
		m.records[key] = next
		m.writes++
		current = next
	}
	if m.discard {
		return nil, nil
	}
	if m.forceReturn != nil {
		return m.forceReturn, nil
	}
	return current, nil
}

func (m *memoryStore) DeleteRecord(key credentials.CredentialKey) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.records, key)
	return nil
}

func (m *memoryStore) record() *credentials.CredentialRecord {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.records[remoteAuthRecordKey]
}

func (m *memoryStore) writeCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.writes
}

func (m *memoryStore) modifyCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.modifies
}

func (m *memoryStore) touchedKeys() []credentials.CredentialKey {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]credentials.CredentialKey(nil), m.keys...)
}

type credentialsPlugin struct{ store *memoryStore }

func (credentialsPlugin) Name() string { return "memory-credentials" }

func (p credentialsPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(credentials.Key, credentials.CredentialProvider(p.store))
	return err
}

// advertisedApp is a `webApp` stand-in that reports one fixed URL.
type advertisedURLApp struct{ url string }

func (a advertisedURLApp) GetAdvertisedURL() (string, error) { return a.url, nil }

type advertisedAppPlugin struct{ url string }

func (advertisedAppPlugin) Name() string { return "web-app-fixture" }

func (p advertisedAppPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(WebAppKey, AdvertisedURL(advertisedURLApp{url: p.url}))
	return err
}

// host is one composed Host whose anonymous surface is driven over real HTTP.
type host struct {
	t         *testing.T
	root      cordis.Context
	store     *memoryStore
	server    *webserver.WebServer
	origin    string
	publicURL string
	authority string
	remote    *RemoteConnection
	fiber     *cordis.Fiber
	config    Options

	mu         sync.Mutex
	peers      []webserver.PeerScope
	injections int
}

// mountOptions shape one composition.
type mountOptions struct {
	// publicURL is the advertised application URL; its authority is trusted.
	publicURL string
	// tokenEntry publishes a Token entry URL for publicURL.
	tokenEntry bool
	// index is the dist index body.
	index string
	// config overrides the plugin configuration.
	config *Options
}

// testConfig is DSH's pairing-service test configuration.
func testConfig() Options {
	return Options{
		CookieMaxAgeDays: 30, TicketLifetimeMs: 120_000, PollIntervalMs: 1000,
		Pairing: PairingConfig{
			RequestTTLMs: 10_000, MaxRequests: 2, RequestIntervalMs: 100, PollIntervalMs: 200,
			RequestTimeoutMs: 1000, MaxRetries: 3, RetryMaxDelayMs: 1000,
		},
	}
}

// configValue renders one Options as the Loader's configuration value.
func configValue(config Options) map[string]any {
	return map[string]any{
		"cookieMaxAgeDays": config.CookieMaxAgeDays,
		"ticketLifetimeMs": config.TicketLifetimeMs,
		"pollIntervalMs":   config.PollIntervalMs,
		"pairing": map[string]any{
			"requestTtlMs":      config.Pairing.RequestTTLMs,
			"maxRequests":       config.Pairing.MaxRequests,
			"requestIntervalMs": config.Pairing.RequestIntervalMs,
			"pollIntervalMs":    config.Pairing.PollIntervalMs,
			"requestTimeoutMs":  config.Pairing.RequestTimeoutMs,
			"maxRetries":        config.Pairing.MaxRetries,
			"retryMaxDelayMs":   config.Pairing.RetryMaxDelayMs,
		},
	}
}

func mountHost(t *testing.T, options mountOptions) *host {
	t.Helper()
	if options.publicURL == "" {
		options.publicURL = "http://pub.example/"
	}
	if options.index == "" {
		options.index = "<!doctype html><html><head></head><body>PRIVATE_APPLICATION</body></html>"
	}
	if options.config == nil {
		config := testConfig()
		options.config = &config
	}
	public, err := url.Parse(options.publicURL)
	if err != nil {
		t.Fatal(err)
	}
	h := &host{
		t: t, root: cordis.Root(), store: newMemoryStore(), publicURL: options.publicURL,
		authority: public.Host, config: *options.config,
	}
	t.Cleanup(func() { _ = h.root.DisposeAll() })
	if _, err := webserver.OnIndexInject(h.root, func(table *webserver.IndexInjectionTable, peer webserver.PeerScope) {
		h.mu.Lock()
		h.peers = append(h.peers, peer)
		h.injections++
		h.mu.Unlock()
		table.Push(webserver.ScriptRow(webserver.PlacementHead, "window.PRIVATE_BOOT_DATA = true"))
	}); err != nil {
		t.Fatal(err)
	}
	mountPlugin(t, h.root, credentialsPlugin{store: h.store}, nil)
	mountPlugin(t, h.root, webserver.Plugin{}, map[string]any{"host": "127.0.0.1", "port": 0})
	server, err := h.root.Require(webserver.Key)
	if err != nil {
		t.Fatal(err)
	}
	h.server = server
	origin, err := server.GetOrigin()
	if err != nil {
		t.Fatal(err)
	}
	h.origin = origin
	if options.tokenEntry {
		if _, err := webserver.OnEntryURL(h.root, func(baseURL string, entries *[]webserver.WebEntryURL) {
			if baseURL != options.publicURL {
				return
			}
			*entries = append(*entries, webserver.WebEntryURL{
				Label: "dsh web", URL: options.publicURL + "?token=" + strings.Repeat("t", 43), Open: true,
			})
		}); err != nil {
			t.Fatal(err)
		}
	}
	mountPlugin(t, h.root, advertisedAppPlugin{url: options.publicURL}, nil)
	mountPlugin(t, h.root, connection.Plugin{}, map[string]any{"trustedHosts": []any{h.authority}})
	shell := fstest.MapFS{"dist/web/index.html": {Data: []byte(options.index)}}
	mountPlugin(t, h.root, &frontendstatic.Plugin{FS: shell}, map[string]any{"distIndex": "dist/web/index.html"})
	h.fiber = mountPlugin(t, h.root, &Plugin{}, configValue(*options.config))
	remote, err := h.root.Require(Key)
	if err != nil {
		t.Fatal(err)
	}
	h.remote = remote
	return h
}

func mountPlugin(t *testing.T, root cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := root.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
		if err == nil {
			err = fmt.Errorf("fiber is %v, not active", fiber.State())
		}
	}
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	return fiber
}

// reply is one HTTP response as the tests assert on it.
type reply struct {
	status int
	header http.Header
	body   string
}

func (r reply) cookie() string {
	value := r.header.Get("Set-Cookie")
	if value == "" {
		return ""
	}
	return strings.SplitN(value, ";", 2)[0]
}

// client is a non-redirecting client with the composition's Host override.
func (h *host) client() *http.Client {
	return &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// send performs one request against the composed Host with an explicit Host
// header (the advertised authority) and returns the response.
func (h *host) send(method, path string, headers http.Header, body string) reply {
	h.t.Helper()
	request, err := http.NewRequestWithContext(context.Background(), method, h.origin+path, strings.NewReader(body))
	if err != nil {
		h.t.Fatal(err)
	}
	request.Host = h.authority
	for name, values := range headers {
		if strings.EqualFold(name, "Host") {
			request.Host = values[0]
			continue
		}
		request.Header[name] = values
	}
	response, err := h.client().Do(request)
	if err != nil {
		h.t.Fatal(err)
	}
	defer response.Body.Close()
	data, _ := io.ReadAll(response.Body)
	return reply{status: response.StatusCode, header: response.Header, body: string(data)}
}

// ownerInvocation is one owner Remote invocation.
func (h *host) ownerInvocation() *gateway.Invocation {
	h.t.Helper()
	service, err := h.root.Require(connection.Key)
	if err != nil {
		h.t.Fatal(err)
	}
	peer, err := service.CreatePeer(h.root, connection.PeerOptions{Principal: webserver.OwnerPrincipal()})
	if err != nil {
		h.t.Fatal(err)
	}
	return &gateway.Invocation{Peer: peer}
}

// createTicket creates one invitation through the Remote method.
func (h *host) createTicket() RemoteLoginTicket {
	h.t.Helper()
	ticket, err := h.remote.Create(h.ownerInvocation())
	if err != nil {
		h.t.Fatal(err)
	}
	return ticket
}

// exchangeHeaders are the headers one QR redemption sends.
func (h *host) exchangeHeaders() http.Header {
	return http.Header{"Content-Type": {"text/plain"}, "Origin": {strings.TrimSuffix(h.publicURL, "/")}}
}

// redeem exchanges one fresh QR invitation.
func (h *host) redeem() reply {
	h.t.Helper()
	return h.send(http.MethodPost, "/?login=qr", h.exchangeHeaders(), credentialOf(h.createTicket()))
}

// credentialOf is the invitation secret carried in the URL fragment.
func credentialOf(ticket RemoteLoginTicket) string {
	at := strings.Index(ticket.URL, "#")
	if at < 0 {
		return ""
	}
	return ticket.URL[at+1:]
}

// admission reports Connection's verdict for one Cookie.
func (h *host) admission(cookie string) (webserver.PeerScope, int) {
	h.t.Helper()
	service, err := h.root.Require(connection.Key)
	if err != nil {
		h.t.Fatal(err)
	}
	result := service.Admit(&connection.ConnectionTrustRequest{Headers: http.Header{"Host": {h.authority}, "Cookie": {cookie}}})
	return result.Peer, result.Rejection
}

func (h *host) renderedPeers() []webserver.PeerScope {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]webserver.PeerScope(nil), h.peers...)
}

func (h *host) injectionCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.injections
}

// parseURL is the test-side url.Parse.
func parseURL(value string) (*url.URL, error) { return url.Parse(value) }

// errorCode reads the HarnessError code of err.
func errorCode(err error) (string, bool) { return dsherror.CodeOf(err) }

// errorsUnwrap exposes the chained cause.
func errorsUnwrap(err error) error { return errors.Unwrap(err) }

// httpTimeAt formats one absolute millisecond timestamp as JavaScript's
// `Date.prototype.toUTCString()` and HTTP's preferred date format.
func httpTimeAt(milliseconds int64) string {
	return time.UnixMilli(milliseconds).UTC().Format(httpTimeFormat)
}

// pointerTo returns a pointer to a copy of value.
func pointerTo(value string) *string { return &value }

// mustJSON encodes one value as JSON.
func mustJSON(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

// mergeHeader overrides base's values with extra's.
func mergeHeader(base, extra http.Header) http.Header {
	merged := http.Header{}
	for name, values := range base {
		merged[name] = values
	}
	for name, values := range extra {
		merged[name] = values
	}
	return merged
}

// scriptFor renders the anonymous script the composition serves.
func scriptFor(config Options) (string, error) {
	return anonymous.RenderPairingScript(anonymous.Recovery{
		RequestTTLMs:      config.Pairing.RequestTTLMs,
		MaxRequests:       config.Pairing.MaxRequests,
		RequestIntervalMs: config.Pairing.RequestIntervalMs,
		PollIntervalMs:    config.Pairing.PollIntervalMs,
		RequestTimeoutMs:  config.Pairing.RequestTimeoutMs,
		MaxRetries:        config.Pairing.MaxRetries,
		RetryMaxDelayMs:   config.Pairing.RetryMaxDelayMs,
	})
}

// pairingHTTPRequest builds one pairing request for the handler directly, so
// a test can present a synthetic connection address.
func pairingHTTPRequest(t *testing.T, h *host, body, remoteAddr string) *http.Request {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/pairing/request", strings.NewReader(body))
	request.Host = h.authority
	request.RemoteAddr = remoteAddr
	request.Header.Set("Content-Type", "application/json")
	return request
}

// validationContext is a bare Context for constructor validation.
func validationContext(t *testing.T) cordis.Context {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	return root
}
