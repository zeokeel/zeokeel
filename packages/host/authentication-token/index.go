// Port of DSH packages/host/authentication-token/src/index.ts.
//
// Default token authentication, HTTP exchanges, and entry URL contribution.

package authenticationtoken

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"sync/atomic"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"gopkg.in/yaml.v3"

	"github.com/zeokeel/zeokeel/packages/host/webserver"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the stable plugin name.
const Name = "host-authentication-token"

// Inject lists the services owning request admission and the persistent
// signing key.
var Inject = []string{"connection", "connection.authentication", "credentials"}

// Config is the default browser and API cookie lifetime.
type Config struct {
	// CookieMaxAgeDays is the absolute cookie lifetime in days; default 30.
	CookieMaxAgeDays int64 `yaml:"cookieMaxAgeDays" json:"cookieMaxAgeDays"`
}

// ConfigSchema is DSH `Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("cookieMaxAgeDays", schemastery.Natural().Min(1).Default(30)),
)

// ParseConfig validates the cookie lifetime and applies its default.
func ParseConfig(value cordis.Value) (Config, error) {
	switch v := value.(type) {
	case nil:
		return Config{CookieMaxAgeDays: 30}, nil
	case Config:
		if v.CookieMaxAgeDays == 0 {
			v.CookieMaxAgeDays = 30
		}
		return v, validate(v)
	case *Config:
		if v == nil {
			return ParseConfig(nil)
		}
		return ParseConfig(*v)
	}
	var raw struct {
		CookieMaxAgeDays *float64 `yaml:"cookieMaxAgeDays"`
	}
	encoded, err := yaml.Marshal(value)
	if err == nil {
		err = yaml.Unmarshal(encoded, &raw)
	}
	if err != nil {
		return Config{}, fmt.Errorf("host-authentication-token: invalid config: %w", err)
	}
	config := Config{CookieMaxAgeDays: 30}
	if raw.CookieMaxAgeDays != nil {
		days := *raw.CookieMaxAgeDays
		if days != float64(int64(days)) {
			return Config{}, errors.New("host-authentication-token: cookieMaxAgeDays must be a natural number")
		}
		config.CookieMaxAgeDays = int64(days)
	}
	return config, validate(config)
}

func validate(config Config) error {
	if config.CookieMaxAgeDays < 1 {
		return errors.New("host-authentication-token: cookieMaxAgeDays must be at least 1")
	}
	return nil
}

// Plugin is the function plugin (DSH exports name, inject, Config, apply).
type Plugin struct{}

// Name is the plugin display name.
func (Plugin) Name() string { return Name }

// Inject declares the gating services.
func (Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate parses config and applies the plugin.
func (Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := ParseConfig(value)
	if err != nil {
		return err
	}
	return Apply(ctx, config)
}

// peerMap is the API Peer table keyed by id.
type peerMap struct {
	mu    sync.Mutex
	peers map[webserver.PeerID]webserver.PeerScope
}

func (m *peerMap) get(id webserver.PeerID) webserver.PeerScope {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.peers[id]
}

func (m *peerMap) set(id webserver.PeerID, peer webserver.PeerScope) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.peers[id] = peer
}

func (m *peerMap) delete(id webserver.PeerID) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.peers, id)
}

func (m *peerMap) clear() {
	m.mu.Lock()
	defer m.mu.Unlock()
	clear(m.peers)
}

// trustRequest is the ConnectionTrustRequest view of a carrier request.
func trustRequest(r *http.Request) *ConnectionTrustRequest {
	target := r.RequestURI
	if target == "" && r.URL != nil {
		target = r.URL.RequestURI()
	}
	return &ConnectionTrustRequest{
		Headers: webserver.RequestHeaders(r), Signal: r.Context(), Method: r.Method, URL: target,
	}
}

func isSecure(server *webserver.WebServer) bool {
	return server != nil && server.Protocol() == "https:"
}

func addEffect(ctx cordis.Context, cleanup func()) error {
	_, err := ctx.Effect(func() cordis.Effect { return cordis.Effect{cordis.CleanupOf(cleanup)} })
	return err
}

// Apply registers the token provider and its optional Web transport
// integration on ctx, the plugin scope owning the shared Peer and
// registrations.
func Apply(ctx cordis.Context, config Config) error {
	credentials, err := ctx.Require(CredentialsKey)
	if err != nil {
		return err
	}
	// The kernel registry is shared by the whole Context tree, so it is the
	// root application's identity (DSH: ctx[Context.root]).
	auth, err := CreateBrowserAuth(ctx.Registry(), credentials, config.CookieMaxAgeDays)
	if err != nil {
		return err
	}
	connection, err := ctx.Require(ConnectionKey)
	if err != nil {
		return err
	}
	peer, err := connection.CreatePeer(ctx, PeerOptions{Principal: webserver.OwnerPrincipal()})
	if err != nil {
		return err
	}
	apiPeers := &peerMap{peers: map[webserver.PeerID]webserver.PeerScope{}}
	authentication, err := ctx.Require(ConnectionAuthenticationKey)
	if err != nil {
		return err
	}
	if _, err := authentication.Register(ctx, AuthenticationProviderFunc(func(request *ConnectionTrustRequest) webserver.PeerScope {
		server, _ := ctx.Get(webserver.Key)
		secure := isSecure(server)
		if auth.IsAuthenticated(request, secure) {
			return peer
		}
		if id, ok := auth.AuthenticateAPI(request, secure); ok {
			return apiPeers.get(id)
		}
		return nil
	})); err != nil {
		return err
	}
	if _, err := ctx.Inject([]string{webserver.ServiceName}, func(webCtx cordis.Context) error {
		return applyWeb(webCtx, auth, connection, apiPeers)
	}); err != nil {
		return err
	}
	_, err = webserver.OnEntryURL(ctx, func(baseURL string, entries *[]webserver.WebEntryURL) {
		if signed, err := auth.AuthenticatedURL(baseURL); err == nil {
			*entries = append(*entries, webserver.WebEntryURL{Label: "dsh web", URL: signed, Open: true})
		}
	})
	return err
}

func applyWeb(webCtx cordis.Context, auth *BrowserAuth, connection Connection, apiPeers *peerMap) error {
	server, err := webCtx.Require(webserver.Key)
	if err != nil {
		return err
	}
	var active atomic.Bool
	active.Store(true)
	var socketsMu sync.Mutex
	sockets := map[webserver.PeerScope]func(){}
	if err := addEffect(webCtx, func() {
		active.Store(false)
		apiPeers.clear()
		socketsMu.Lock()
		releases := make([]func(), 0, len(sockets))
		for _, release := range sockets {
			releases = append(releases, release)
		}
		socketsMu.Unlock()
		for _, release := range releases {
			release()
		}
	}); err != nil {
		return err
	}
	if _, err := webserver.OnRequest(webCtx, func(w http.ResponseWriter, r *http.Request, next func() error) error {
		if r.Context().Err() != nil {
			return nil
		}
		if !active.Load() {
			return next()
		}
		facts := trustRequest(r)
		target, err := parseRequestTarget(facts.URL)
		if err != nil || target.Path != "/" || len(searchParamsGetAll(target.RawQuery, tokenQuery)) == 0 {
			return next()
		}
		auth.AuthorizeIndex(facts, w, isSecure(server))
		return nil
	}); err != nil {
		return err
	}
	dispose, err := server.Register(webserver.WebRoute{
		Kind: webserver.RouteExact, Path: ConnectPath, Auth: webserver.AuthAnonymous,
		Handler: func(w http.ResponseWriter, r *http.Request, _ webserver.PeerScope) error {
			if r.Context().Err() != nil {
				return nil
			}
			if !active.Load() {
				w.Header()["Content-Type"] = nil
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = io.WriteString(w, "unauthorized")
				return nil
			}
			return auth.AuthorizeConnect(trustRequest(r), w, isSecure(server), func(interactions ConnectionInteractions) (webserver.PeerID, error) {
				apiPeer, err := connection.CreatePeer(webCtx, PeerOptions{Principal: webserver.OwnerPrincipal(), Interactions: interactions})
				if err != nil {
					return "", err
				}
				id := apiPeer.ID()
				apiPeers.set(id, apiPeer)
				_ = addEffect(apiPeer.Ctx(), func() { apiPeers.delete(id) })
				return id, nil
			})
		},
	})
	if err != nil {
		return err
	}
	if err := addEffect(webCtx, dispose); err != nil {
		dispose()
		return err
	}
	_, err = webserver.OnUpgrade(webCtx, func(r *http.Request, socket *webserver.UpgradeSocket, admitted webserver.PeerScope, next func() error) error {
		if admitted == nil {
			return next()
		}
		if r.URL == nil || r.URL.Path != RemoteMuxPath {
			return next()
		}
		if apiPeers.get(admitted.ID()) != admitted {
			if id, ok := auth.AuthenticateAPI(trustRequest(r), isSecure(server)); ok && id == admitted.ID() {
				socket.Destroy()
				return nil
			}
			return next()
		}
		if !active.Load() || admitted.Signal().Err() != nil {
			socket.Destroy()
			return nil
		}
		socketsMu.Lock()
		if _, attached := sockets[admitted]; attached {
			socketsMu.Unlock()
			socket.End("HTTP/1.1 409 Conflict\r\nConnection: close\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Length: 8\r\n\r\nconflict")
			return nil
		}
		var once sync.Once
		release := func() {
			once.Do(func() {
				// Revocation precedes Peer and stream cleanup.
				apiPeers.delete(admitted.ID())
				socket.Destroy()
				if err := admitted.Dispose(); err != nil {
					webCtx.Logger().Error(fmt.Sprintf("[host-authentication-token] Peer release failed: %v", err), nil)
				}
				socketsMu.Lock()
				delete(sockets, admitted)
				socketsMu.Unlock()
			})
		}
		sockets[admitted] = release
		socketsMu.Unlock()
		_ = addEffect(admitted.Ctx(), func() {
			apiPeers.delete(admitted.ID())
			socket.Destroy()
		})
		if socket.Destroyed() {
			release()
			return nil
		}
		// The protocol handler owns the socket until it returns; its return
		// is the socket's close, which revokes the API credential.
		err := next()
		release()
		return err
	})
	return err
}
