// Test fixtures. RecordCredentials ports DSH
// packages/host/authentication-token/tests/browser-credentials.ts. The
// Connection fixture stands in for DSH packages/client/connection (not ported
// yet): it reproduces the parts the token provider and the Web composition
// rely on — Peer scopes (src/peer.ts), the ordered verifier registry
// (src/authentication.ts), the `webserver/authorize` admission listener
// (src/rpc-host.ts), and the Host/Origin/Fetch-Metadata source fence
// (src/api-request-trust.ts, src/loopback-hostname.ts) for loopback, the bind
// address, and trustedHosts.

package authenticationtoken

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"net/url"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
)

// RecordCredentials holds one mutable credential record.
type RecordCredentials struct {
	mu            sync.Mutex
	record        *CredentialRecord
	discardWrites bool
	modifies      int
}

func (c *RecordCredentials) ModifyRecord(_ credentials.CredentialKey, mutate credentials.RecordMutation) (*CredentialRecord, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.modifies++
	next, err := mutate(c.record)
	if err != nil {
		return nil, err
	}
	if c.discardWrites {
		return nil, nil
	}
	if next != nil {
		c.record = next
	}
	return c.record, nil
}

func (c *RecordCredentials) deleteRecord() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.record = nil
}

// credentialsPlugin provides `credentials`.
type credentialsPlugin struct{ store *RecordCredentials }

func (credentialsPlugin) Name() string { return "credentials-fixture" }
func (p credentialsPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(CredentialsKey, CredentialProvider(p.store))
	return err
}

// fixturePeer is one Peer scope: a child fiber of its owner, disposed with it.
type fixturePeer struct {
	id           webserver.PeerID
	ctx          cordis.Context
	fiber        *cordis.Fiber
	principal    webserver.Principal
	interactions string
	signal       context.Context
	cancel       context.CancelFunc
}

type peerScopePlugin struct{ peer *fixturePeer }

func (peerScopePlugin) Name() string { return "peer-scope" }
func (p peerScopePlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	p.peer.ctx = ctx
	_, err := ctx.Effect(func() cordis.Effect { return cordis.Effect{cordis.CleanupOf(p.peer.cancel)} })
	return err
}

func newFixturePeer(owner cordis.Context, options PeerOptions) (*fixturePeer, error) {
	raw := make([]byte, 16)
	_, _ = rand.Read(raw)
	signal, cancel := context.WithCancel(context.Background())
	interactions := options.Interactions
	if interactions == "" {
		interactions = "answer"
	}
	peer := &fixturePeer{id: webserver.PeerID(hex.EncodeToString(raw)), principal: options.Principal, interactions: interactions, signal: signal, cancel: cancel}
	fiber, err := owner.Plugin(peerScopePlugin{peer: peer}, nil)
	if err != nil {
		cancel()
		return nil, err
	}
	peer.fiber = fiber
	return peer, nil
}

func (p *fixturePeer) ID() webserver.PeerID           { return p.id }
func (p *fixturePeer) Ctx() cordis.Context            { return p.ctx }
func (p *fixturePeer) Principal() webserver.Principal { return p.principal }
func (p *fixturePeer) Signal() context.Context        { return p.signal }
func (p *fixturePeer) Interactions() string           { return p.interactions }
func (p *fixturePeer) Dispose() error {
	p.cancel()
	return p.fiber.Dispose()
}

type providerEntry struct{ provider AuthenticationProvider }

// fixtureConnection provides `connection` and `connection.authentication`
// and answers `webserver/authorize`.
type fixtureConnection struct {
	trustedHosts []string
	owner        cordis.Context
	mu           sync.Mutex
	providers    []*providerEntry
	createdPeers []PeerOptions
}

func (c *fixtureConnection) Name() string { return "client-connection-fixture" }

func (c *fixtureConnection) Activate(ctx cordis.Context, _ cordis.Value) error {
	c.owner = ctx
	if _, err := ctx.Provide(ConnectionAuthenticationKey, ConnectionAuthentication(c)); err != nil {
		return err
	}
	if _, err := ctx.Provide(ConnectionKey, Connection(c)); err != nil {
		return err
	}
	_, err := webserver.OnAuthorize(ctx, func(request *webserver.WebAuthRequest, policy webserver.WebAuthPolicy) (*webserver.WebAdmission, error) {
		facts := &ConnectionTrustRequest{Headers: request.Headers, Signal: request.Signal, Socket: request.Socket, Method: request.Method, URL: request.URL.String()}
		if !c.isTrustedRequest(facts) {
			admission := webserver.Deny(http.StatusForbidden)
			return &admission, nil
		}
		if policy == webserver.AuthAnonymous {
			admission := webserver.Allow(nil)
			return &admission, nil
		}
		peer, rejection := c.authenticate(facts)
		if peer == nil {
			admission := webserver.Deny(rejection)
			return &admission, nil
		}
		admission := webserver.Allow(peer)
		return &admission, nil
	})
	return err
}

func (c *fixtureConnection) CreatePeer(owner cordis.Context, options PeerOptions) (webserver.PeerScope, error) {
	c.mu.Lock()
	c.createdPeers = append(c.createdPeers, options)
	c.mu.Unlock()
	return newFixturePeer(owner, options)
}

func (c *fixtureConnection) Register(owner cordis.Context, provider AuthenticationProvider) (func(), error) {
	entry := &providerEntry{provider: provider}
	c.mu.Lock()
	c.providers = append(c.providers, entry)
	c.mu.Unlock()
	remove := func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		for i, candidate := range c.providers {
			if candidate == entry {
				c.providers = append(c.providers[:i:i], c.providers[i+1:]...)
				return
			}
		}
	}
	if _, err := owner.Effect(func() cordis.Effect { return cordis.Effect{cordis.CleanupOf(remove)} }); err != nil {
		remove()
		return nil, err
	}
	return remove, nil
}

func (c *fixtureConnection) providerCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.providers)
}

// authenticate is ConnectionAuthentication.authenticate: the first live Peer,
// 401 if no provider accepts, or 503 when verification failed without success.
func (c *fixtureConnection) authenticate(request *ConnectionTrustRequest) (webserver.PeerScope, int) {
	c.mu.Lock()
	providers := append([]*providerEntry(nil), c.providers...)
	c.mu.Unlock()
	failed := false
	for _, entry := range providers {
		peer, panicked := func() (peer webserver.PeerScope, panicked bool) {
			defer func() {
				if recover() != nil {
					panicked = true
				}
			}()
			return entry.provider.Authenticate(request), false
		}()
		if panicked {
			failed = true
			continue
		}
		if peer != nil && peer.Signal().Err() == nil {
			return peer, 0
		}
	}
	if failed {
		return nil, http.StatusServiceUnavailable
	}
	return nil, http.StatusUnauthorized
}

func isLoopbackHostname(hostname string) bool {
	if hostname == "localhost" || hostname == "[::1]" {
		return true
	}
	parts := strings.Split(hostname, ".")
	if len(parts) != 4 || parts[0] != "127" {
		return false
	}
	for _, part := range parts {
		if len(part) == 0 || len(part) > 3 || strings.Trim(part, "0123456789") != "" {
			return false
		}
	}
	return true
}

func (c *fixtureConnection) isTrustedRequest(request *ConnectionTrustRequest) bool {
	server, _ := c.owner.Get(webserver.Key)
	scheme, bind := "http", ""
	if server != nil {
		bind = server.Host()
		if server.Protocol() == "https:" {
			scheme = "https"
		}
	}
	host, ok := header(request.Headers, "host")
	if !ok {
		return false
	}
	authority, ok := normalizeAuthority(host, scheme)
	if !ok {
		return false
	}
	hostname := authority
	if at := strings.LastIndex(authority, ":"); at != -1 && !strings.HasSuffix(authority, "]") {
		hostname = authority[:at]
	}
	trusted := isLoopbackHostname(hostname)
	if !trusted && bind != "" {
		if bindAuthority, ok := normalizeAuthority(bindURLAuthority(strings.SplitN(bind, "%", 2)[0]), scheme); ok {
			trusted = bindAuthority == hostname
		}
	}
	for _, entry := range c.trustedHosts {
		if entry == authority || entry == hostname {
			trusted = true
		}
	}
	if !trusted {
		return false
	}
	if site, _ := header(request.Headers, "sec-fetch-site"); site == "cross-site" {
		return false
	}
	origin, ok := header(request.Headers, "origin")
	if !ok {
		return true
	}
	parsed, err := url.Parse(origin)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return false
	}
	originAuthority, ok := normalizeAuthority(parsed.Host, parsed.Scheme)
	hostAuthority, ok2 := normalizeAuthority(host, parsed.Scheme)
	return ok && ok2 && originAuthority == hostAuthority
}

func bindURLAuthority(bind string) string {
	if strings.Contains(bind, ":") {
		return "[" + bind + "]"
	}
	return bind
}
