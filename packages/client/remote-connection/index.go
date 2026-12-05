// Port of DSH packages/client/remote-connection/src/index.ts (Host entry).
//
// Remote-owned QR authentication and an independent shortcut to Token login.
// This port carries the `remoteConnection` service, its Remote methods,
// invitation and pairing state, deployment availability, and the anonymous
// browser surface: the durable Remote Cookie, QR redemption, the anonymous
// authentication page, the pairing endpoints and their script, and the `/`
// route.

package remoteconnection

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/client/remote-connection/anonymous"
	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
	"github.com/zeokeel/zeokeel/packages/typert/protocol"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the Cordis service key (`ctx.remoteConnection`) and Remote
// namespace.
const ServiceName = "remoteConnection"

// Key resolves the service.
var Key = cordis.NewServiceKey[*RemoteConnection](ServiceName)

// AdvertisedURL is the slice of `webApp` (packages/bundle/web-app) this
// package reads.
type AdvertisedURL interface {
	GetAdvertisedURL() (string, error)
}

// WebAppKey resolves `webApp` through the slice this package reads.
var WebAppKey = cordis.NewServiceKey[AdvertisedURL]("webApp")

// Inject is DSH `static inject`.
var Inject = []string{"connection", "connection.authentication", "credentials", "webServer", "webApp"}

const maxTimer = 2_147_483_647

// Config is the DSH `RemoteConnection.Config` schema.
var Config = schemastery.Object(
	schemastery.Field("cookieMaxAgeDays", schemastery.Natural().Min(1).Default(30)),
	schemastery.Field("ticketLifetimeMs", schemastery.Natural().Min(1).Max(maxTimer).Default(120_000)),
	schemastery.Field("pollIntervalMs", schemastery.Natural().Min(100).Max(maxTimer).Default(1000)),
	schemastery.Field("pairing", schemastery.Object(
		schemastery.Field("requestTtlMs", schemastery.Natural().Min(1).Max(maxTimer).Default(300_000)),
		schemastery.Field("maxRequests", schemastery.Natural().Min(1).Default(32)),
		schemastery.Field("requestIntervalMs", schemastery.Natural().Min(1).Default(1_000)),
		schemastery.Field("pollIntervalMs", schemastery.Natural().Min(1).Max(maxTimer).Default(2_000)),
		schemastery.Field("requestTimeoutMs", schemastery.Natural().Min(1).Max(maxTimer).Default(10_000)),
		schemastery.Field("maxRetries", schemastery.Natural().Default(3)),
		schemastery.Field("retryMaxDelayMs", schemastery.Natural().Min(1).Max(maxTimer).Default(10_000)),
	)),
)

// PairingConfig is the decoded `pairing` block.
type PairingConfig struct {
	RequestTTLMs      int64 `json:"requestTtlMs"`
	MaxRequests       int   `json:"maxRequests"`
	RequestIntervalMs int64 `json:"requestIntervalMs"`
	PollIntervalMs    int64 `json:"pollIntervalMs"`
	RequestTimeoutMs  int64 `json:"requestTimeoutMs"`
	MaxRetries        int   `json:"maxRetries"`
	RetryMaxDelayMs   int64 `json:"retryMaxDelayMs"`
}

// Options is the decoded Config.
type Options struct {
	CookieMaxAgeDays int64         `json:"cookieMaxAgeDays"`
	TicketLifetimeMs int64         `json:"ticketLifetimeMs"`
	PollIntervalMs   int64         `json:"pollIntervalMs"`
	Pairing          PairingConfig `json:"pairing"`
}

// Plugin mounts the `remoteConnection` service.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "remote-connection" }

// Inject implements cordis.Plugin.
func (*Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate implements cordis.Plugin.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var options Options
	if err := schemastery.Decode(value, &options); err != nil {
		return err
	}
	service, err := New(ctx, options)
	if err != nil {
		return err
	}
	if _, err := ctx.Provide(Key, service); err != nil {
		return err
	}
	if err := service.Start(); err != nil {
		return err
	}
	_, err = gateway.Register(ctx, remoteConnectionMethods...)
	return err
}

// RemoteConnection is owner-authorized browser login through QR codes,
// private links, or pairing requests.
type RemoteConnection struct {
	ctx     cordis.Context
	config  Options
	tickets *LoginTickets
	pairing *PairingRequests

	auth     *RemoteBrowserAuth
	peer     webserver.PeerScope
	routes   *PairingRoutes
	lifetime context.Context
	abort    context.CancelFunc
	requests *requestInbox
	reads    *requestInbox

	mu       sync.Mutex
	disposed bool
	started  bool
}

// New validates the pairing limits and builds the service owned by ctx.
func New(ctx cordis.Context, config Options) (*RemoteConnection, error) {
	if config.Pairing.RequestTTLMs <= config.Pairing.PollIntervalMs {
		return nil, dsherror.New("remote-connection: pairing.requestTtlMs must exceed pairing.pollIntervalMs", "REMOTE_PAIRING_INVALID_CONFIG", nil)
	}
	if config.Pairing.RetryMaxDelayMs < config.Pairing.PollIntervalMs {
		return nil, dsherror.New("remote-connection: pairing.retryMaxDelayMs must be at least pairing.pollIntervalMs", "REMOTE_PAIRING_INVALID_CONFIG", nil)
	}
	lifetime, abort := context.WithCancel(context.Background())
	s := &RemoteConnection{
		ctx: ctx, config: config, tickets: newLoginTickets(),
		pairing: NewPairingRequests(PairingLimits{
			RequestTTLMs: config.Pairing.RequestTTLMs, MaxRequests: config.Pairing.MaxRequests,
			RequestIntervalMs: config.Pairing.RequestIntervalMs, PollIntervalMs: config.Pairing.PollIntervalMs,
		}),
		lifetime: lifetime, abort: abort, requests: newRequestInbox(), reads: newRequestInbox(),
	}
	return s, nil
}

// Start prepares the durable Remote credentials and publishes the anonymous
// surface (DSH `[Service.init]`): the authentication provider, the QR
// exchange, the pairing endpoints and script, and the `/` route.
func (s *RemoteConnection) Start() error {
	ctx := s.ctx
	provider, err := ctx.Require(credentials.Key)
	if err != nil {
		return err
	}
	auth, err := CreateRemoteBrowserAuth(provider, s.config.CookieMaxAgeDays)
	if err != nil {
		return err
	}
	connectionService, err := ctx.Require(connection.Key)
	if err != nil {
		return err
	}
	peer, err := connectionService.CreatePeer(ctx, connection.PeerOptions{Principal: webserver.OwnerPrincipal()})
	if err != nil {
		return err
	}
	authentication, err := ctx.Require(connection.AuthenticationKey)
	if err != nil {
		return err
	}
	server, err := ctx.Require(webserver.Key)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if s.disposed {
		s.mu.Unlock()
		return dsherror.New("remote-connection: disposed during initialization", CodeDisposed, nil)
	}
	s.auth, s.peer, s.started = auth, peer, true
	s.mu.Unlock()

	if _, err := authentication.Register(ctx, connection.AuthenticationProviderFunc(func(request *connection.ConnectionTrustRequest) webserver.PeerScope {
		if s.stopped() {
			return nil
		}
		if auth.IsAuthenticated(request, server.Protocol() == "https:") {
			return peer
		}
		return nil
	})); err != nil {
		return err
	}
	if _, err := webserver.OnRequest(ctx, s.loginExchange); err != nil {
		return err
	}
	if err := RegisterAnonymousPairing(ctx, s.recovery()); err != nil {
		return err
	}
	routes, err := RegisterPairingRoutes(ctx, s.pairing, s.lifetime, s.abort, func(request *connection.ConnectionTrustRequest) (string, bool) {
		return auth.CreateSessionCookie(request, server.Protocol() == "https:")
	})
	if err != nil {
		return err
	}
	s.routes = routes
	disposeRoot, err := server.Register(webserver.WebRoute{
		Kind: webserver.RouteExact, Path: "/", Auth: webserver.AuthAnonymous,
		Resource: func(r *http.Request, admitted webserver.PeerScope) (*webserver.Response, error) {
			if !s.reads.adopt(r) {
				return &webserver.Response{Status: http.StatusUnauthorized, Header: http.Header{}}, nil
			}
			defer s.reads.release(r)
			return s.readRoot(r, admitted)
		},
	})
	if err != nil {
		return err
	}
	if err := addEffect(ctx, disposeRoot); err != nil {
		disposeRoot()
		return err
	}
	// Disposal aborts the lifetime first so retained exchanges stop, then
	// joins every in-flight read before the routes are withdrawn.
	if _, err := ctx.EffectLabeled("remote-connection: active requests", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() {
			s.mu.Lock()
			s.disposed = true
			s.mu.Unlock()
			s.abort()
			s.tickets.Dispose()
			s.requests.destroy()
			s.reads.destroy()
			s.requests.join()
			s.reads.join()
		})}
	}); err != nil {
		return err
	}
	return nil
}

// recovery is the public anonymous recovery policy embedded in the script.
func (s *RemoteConnection) recovery() anonymous.Recovery {
	return anonymous.Recovery{
		RequestTTLMs:      s.config.Pairing.RequestTTLMs,
		MaxRequests:       s.config.Pairing.MaxRequests,
		RequestIntervalMs: s.config.Pairing.RequestIntervalMs,
		PollIntervalMs:    s.config.Pairing.PollIntervalMs,
		RequestTimeoutMs:  s.config.Pairing.RequestTimeoutMs,
		MaxRetries:        s.config.Pairing.MaxRetries,
		RetryMaxDelayMs:   s.config.Pairing.RetryMaxDelayMs,
	}
}

// loginExchange owns POST `/?login=qr`: the anonymous one-use credential
// exchange. Every other request is delegated to the next middleware.
func (s *RemoteConnection) loginExchange(w http.ResponseWriter, r *http.Request, next func() error) error {
	if r.Context().Err() != nil {
		return nil
	}
	if r.Method != http.MethodPost || r.URL == nil || r.URL.Path != "/" || !IsQrLogin(r.URL) || s.stopped() {
		return next()
	}
	admission, err := s.authorizeAnonymous(&webserver.WebAuthRequest{
		Headers: webserver.RequestHeaders(r), Method: r.Method, URL: r.URL, Transport: "http",
		Signal: r.Context(), Socket: requestSocket{r},
	})
	if err != nil {
		return err
	}
	if r.Context().Err() != nil {
		return nil
	}
	if admission == nil || !admission.Allow {
		status := http.StatusServiceUnavailable
		if admission != nil && admission.Status != 0 {
			status = admission.Status
		}
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		return nil
	}
	if !s.requests.adopt(r) {
		return nil
	}
	defer s.requests.release(r)
	root, err := s.advertisedURL()
	if err != nil {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusServiceUnavailable)
		return nil
	}
	deployment, err := s.deployment()
	available := err == nil && deployment.Availability == Available
	HandleLogin(LoginRoute{
		Root: root, Available: available,
		Consume: func(token string) bool { return !s.stopped() && s.tickets.Consume(token) },
		IssueCookie: func(request *connection.ConnectionTrustRequest) (string, bool) {
			return s.auth.CreateSessionCookie(request, s.serverSecure())
		},
		Signal: s.lifetime,
	}, w, r)
	return nil
}

// requestSocket reports whether the carrier socket is gone (DSH
// `socket.destroyed`).
type requestSocket struct{ r *http.Request }

func (s requestSocket) Destroyed() bool { return s.r.Context().Err() != nil }

func (s *RemoteConnection) serverSecure() bool {
	server, err := s.ctx.Require(webserver.Key)
	if err != nil {
		return false
	}
	return server.Protocol() == "https:"
}

// authorizeAnonymous asks the synchronous source policy to admit this
// request; nil means no provider answered.
func (s *RemoteConnection) authorizeAnonymous(request *webserver.WebAuthRequest) (*webserver.WebAdmission, error) {
	value, decided := s.ctx.Bail(webserver.EventAuthorize, request, webserver.AuthAnonymous)
	if !decided {
		return nil, nil
	}
	switch admission := value.(type) {
	case webserver.WebAdmission:
		return &admission, nil
	case *webserver.WebAdmission:
		return admission, nil
	case error:
		return nil, admission
	default:
		return nil, nil
	}
}

// readRoot answers the anonymous `/` route: the authentication page for a
// rejected admission or an explicit QR mode, the application index through
// the admitted Peer otherwise.
func (s *RemoteConnection) readRoot(r *http.Request, admitted webserver.PeerScope) (*webserver.Response, error) {
	if err := s.lifetime.Err(); err != nil {
		return nil, err
	}
	var rejection int
	peer := admitted
	if peer == nil {
		authentication, err := s.ctx.Require(connection.AuthenticationKey)
		if err != nil {
			return nil, err
		}
		result := authentication.Authenticate(trustRequestOf(r))
		if result.Peer == nil {
			rejection = result.Rejection
		}
		peer = result.Peer
	}
	qrLogin := IsQrLogin(r.URL)
	if rejection != 0 || qrLogin {
		headers := http.Header{
			"Content-Type":           {"text/html; charset=utf-8"},
			"Cache-Control":          {"no-store"},
			"Referrer-Policy":        {"no-referrer"},
			"X-Content-Type-Options": {"nosniff"},
			"Content-Security-Policy": {"default-src 'none'; script-src 'self' 'unsafe-inline'; " +
				"style-src 'unsafe-inline'; connect-src 'self'; form-action 'self'; base-uri 'self'; frame-ancestors 'none'"},
		}
		if rejection != 0 && rejection != http.StatusUnauthorized {
			return &webserver.Response{Status: rejection, Header: headers, Body: strings.NewReader("authentication unavailable")}, nil
		}
		advertised, err := s.advertisedURL()
		tokenLogin := false
		if err == nil {
			_, tokenLogin = s.tokenLoginURL(advertised)
		}
		html := RenderAuthenticationPage(AuthenticationPageOptions{TokenLoginEnabled: tokenLogin, PairingEnabled: true})
		status := http.StatusOK
		if !qrLogin {
			status = http.StatusUnauthorized
		}
		response := &webserver.Response{Status: status, Header: headers}
		if r.Method != http.MethodHead {
			response.Body = strings.NewReader(html)
		}
		return response, nil
	}
	// The Web application owns index.html; the explicit Peer avoids a second
	// authentication pass.
	readCtx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(s.lifetime, cancel)
	defer stop()
	indexRequest, err := indexRequestFor(readCtx, r)
	if err != nil {
		return nil, err
	}
	server, err := s.ctx.Require(webserver.Key)
	if err != nil {
		return nil, err
	}
	return server.ReadResource(indexRequest, peer)
}

// indexRequestFor builds the application index read for this request.
func indexRequestFor(readCtx context.Context, r *http.Request) (*http.Request, error) {
	base := &url.URL{Path: "/"}
	if r.URL != nil {
		base = &url.URL{Path: r.URL.Path, RawPath: r.URL.RawPath, RawQuery: r.URL.RawQuery}
	}
	reference, err := url.Parse("index.html")
	if err != nil {
		return nil, err
	}
	target := base.ResolveReference(reference)
	request, err := http.NewRequestWithContext(readCtx, r.Method, target.String(), nil)
	if err != nil {
		return nil, err
	}
	request.Header = r.Header.Clone()
	request.Host = r.Host
	return request, nil
}

func (s *RemoteConnection) stopped() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.disposed
}

type statusArgs struct {
	ID *string `remote:"id"`
}

type idArgs struct {
	ID string `remote:"id"`
}

type decideArgs struct {
	ID       string `remote:"id"`
	Decision string `remote:"decision"`
}

// Status reads prerequisites and the state of one invitation (nil: only
// deployment prerequisites) without disclosing its credential.
func (s *RemoteConnection) Status(inv *gateway.Invocation, id *RemoteLoginID) (RemoteConnectionStatus, error) {
	if err := s.requireOwner(inv); err != nil {
		return RemoteConnectionStatus{}, err
	}
	status, err := s.deployment()
	if err != nil {
		return RemoteConnectionStatus{}, err
	}
	status.Ticket = s.tickets.State(id)
	status.PollIntervalMs = s.config.PollIntervalMs
	return status, nil
}

// Create authorizes a new browser by generating a one-use login invitation;
// replaces any older invitation.
func (s *RemoteConnection) Create(inv *gateway.Invocation) (RemoteLoginTicket, error) {
	if err := s.requireOwner(inv); err != nil {
		return RemoteLoginTicket{}, err
	}
	root, err := s.loginBaseURL("qr")
	if err != nil {
		return RemoteLoginTicket{}, err
	}
	return s.tickets.Create(root, s.config.TicketLifetimeMs)
}

// LoginURL reads the advertised URL carrying the process launch token;
// owner-only, reusable until the Host process restarts; never persist or log it.
func (s *RemoteConnection) LoginURL(inv *gateway.Invocation) (string, error) {
	if err := s.requireOwner(inv); err != nil {
		return "", err
	}
	base, err := s.loginBaseURL("token")
	if err != nil {
		return "", err
	}
	login, ok := s.tokenLoginURL(base)
	if !ok {
		return "", gateway.NewRemoteError(CodeTokenUnavailable, "Token login is not enabled for this Host.", map[string]any{})
	}
	return login, nil
}

// Cancel cancels an unused invitation and returns its final state.
func (s *RemoteConnection) Cancel(inv *gateway.Invocation, id RemoteLoginID) (string, error) {
	if err := s.requireOwner(inv); err != nil {
		return "", err
	}
	s.tickets.Cancel(id)
	return s.tickets.State(&id), nil
}

// PairingRequests reads pending requests without their credentials.
func (s *RemoteConnection) PairingRequests(inv *gateway.Invocation) (PairingRequestsValue, error) {
	if err := signalErr(inv); err != nil {
		return PairingRequestsValue{}, err
	}
	if err := s.requireOwner(inv); err != nil {
		return PairingRequestsValue{}, err
	}
	return PairingRequestsValue{Requests: s.pairing.List(), PollIntervalMs: s.config.Pairing.PollIntervalMs}, nil
}

// DecidePairing approves or denies one displayed code; the first decision is
// retained across retries.
func (s *RemoteConnection) DecidePairing(inv *gateway.Invocation, id PairingRequestID, decision PairingDecision) (PairingDecisionResult, error) {
	if err := signalErr(inv); err != nil {
		return "", err
	}
	if err := s.requireOwner(inv); err != nil {
		return "", err
	}
	if decision != "allow" && decision != "deny" {
		return "", errors.New(`decision must be "allow" or "deny"`)
	}
	return s.pairing.Decide(id, decision), nil
}

// Pairing exposes the request pool to the (pending) anonymous pairing routes.
func (s *RemoteConnection) Pairing() *PairingRequests { return s.pairing }

// Tickets exposes the invitation store to the (pending) QR redemption route.
func (s *RemoteConnection) Tickets() *LoginTickets { return s.tickets }

func signalErr(inv *gateway.Invocation) error {
	if inv != nil && inv.Signal != nil && inv.Signal.Err() != nil {
		return inv.Signal.Err()
	}
	return nil
}

func (s *RemoteConnection) requireOwner(inv *gateway.Invocation) error {
	if inv == nil || inv.Peer == nil || inv.Peer.Principal().Kind != protocol.PrincipalOwner {
		return gateway.NewRemoteError(CodeOwnerRequired, "Only an authenticated owner can authorize browser access.", map[string]any{})
	}
	if s.stopped() {
		return gateway.NewRemoteError(CodeDisposed, "Remote login is no longer available.", map[string]any{})
	}
	return nil
}

func (s *RemoteConnection) loginBaseURL(method string) (string, error) {
	deployment, err := s.deployment()
	if err != nil {
		return "", err
	}
	if deployment.Availability != Available && (method == "qr" || !deployment.LoginURLAllowed) {
		return "", gateway.NewRemoteError(CodeUnavailable, "Configure a reachable, trusted URL before signing in remotely.", map[string]any{
			"reason": deployment.Availability,
		})
	}
	return deployment.URL, nil
}

func (s *RemoteConnection) advertisedURL() (string, error) {
	app, err := s.ctx.Require(WebAppKey)
	if err != nil {
		return "", err
	}
	return app.GetAdvertisedURL()
}

// deployment reads the advertised URL's reachability and trust.
func (s *RemoteConnection) deployment() (RemoteConnectionStatus, error) {
	advertised, err := s.advertisedURL()
	if err != nil {
		return RemoteConnectionStatus{}, err
	}
	root, err := url.Parse(advertised)
	if err != nil {
		return RemoteConnectionStatus{}, err
	}
	hostname := root.Hostname()
	if strings.HasSuffix(hostname, ".localhost") || hostname == "::" || hostname == "0.0.0.0" {
		return RemoteConnectionStatus{URL: advertised, Availability: UnreachableHost, LoginURLAllowed: false}, nil
	}
	origin := root.Scheme + "://" + root.Host
	value, decided := s.ctx.Bail(webserver.EventAuthorize, &webserver.WebAuthRequest{
		Headers: http.Header{"Host": {root.Host}, "Origin": {origin}}, Method: http.MethodGet, URL: root, Transport: "http",
	}, webserver.AuthAnonymous)
	loginURLAllowed := false
	if decided {
		switch admission := value.(type) {
		case webserver.WebAdmission:
			loginURLAllowed = admission.Allow
		case *webserver.WebAdmission:
			loginURLAllowed = admission != nil && admission.Allow
		}
	}
	if hostname == "localhost" || hostname == "::1" || (strings.HasPrefix(hostname, "127.") && isIPv4(hostname)) {
		return RemoteConnectionStatus{URL: advertised, Availability: UnreachableHost, LoginURLAllowed: loginURLAllowed}, nil
	}
	availability := UntrustedHost
	if loginURLAllowed {
		availability = Available
	}
	return RemoteConnectionStatus{URL: advertised, Availability: availability, LoginURLAllowed: loginURLAllowed}, nil
}

// tokenLoginURL finds the entry URL the Token provider contributes for
// baseURL: same origin and pathname, exactly one nonempty `token` parameter.
func (s *RemoteConnection) tokenLoginURL(baseURL string) (string, bool) {
	server, err := s.ctx.Require(webserver.Key)
	if err != nil {
		return "", false
	}
	root, err := url.Parse(baseURL)
	if err != nil {
		return "", false
	}
	for _, entry := range server.CollectEntryURLs(baseURL) {
		candidate, err := url.Parse(entry.URL)
		if err != nil {
			continue
		}
		tokens := candidate.Query()["token"]
		if candidate.Scheme == root.Scheme && candidate.Host == root.Host && pathname(candidate) == pathname(root) &&
			len(tokens) == 1 && tokens[0] != "" {
			return entry.URL, true
		}
	}
	return "", false
}

// pathname is the WHATWG pathname of a special URL ("/" when empty).
func pathname(u *url.URL) string {
	if u.Path == "" {
		return "/"
	}
	return u.EscapedPath()
}

func isIPv4(host string) bool {
	ip := net.ParseIP(host)
	return ip != nil && ip.To4() != nil && !strings.Contains(host, ":")
}

// remoteConnectionOf resolves the service owning one invocation of this package.
// The Gateway already refused the call when the service is absent.
func remoteConnectionOf(inv *gateway.Invocation) *RemoteConnection {
	return gateway.MustReceiver[*RemoteConnection](inv)
}

// remoteConnectionService is the option every method here carries: the Cordis
// key checked (and resolved) at call time.
var remoteConnectionService = gateway.WithService(ServiceName)

// remoteConnectionMethods is this package's static Remote surface, declared at
// package load (see packages/api/gateway/static.go).
var remoteConnectionMethods = []gateway.Method{
	gateway.Unary(ServiceName, "status", func(inv *gateway.Invocation, a statusArgs) (RemoteConnectionStatus, error) {
		return remoteConnectionOf(inv).Status(inv, a.ID)
	}, remoteConnectionService),
	gateway.Unary(ServiceName, "create", func(inv *gateway.Invocation, _ struct{}) (RemoteLoginTicket, error) {
		return remoteConnectionOf(inv).Create(inv)
	}, remoteConnectionService),
	gateway.Unary(ServiceName, "loginUrl", func(inv *gateway.Invocation, _ struct{}) (string, error) {
		return remoteConnectionOf(inv).LoginURL(inv)
	}, remoteConnectionService),
	gateway.Unary(ServiceName, "cancel", func(inv *gateway.Invocation, a idArgs) (string, error) {
		return remoteConnectionOf(inv).Cancel(inv, a.ID)
	}, remoteConnectionService),
	gateway.Unary(ServiceName, "pairingRequests", func(inv *gateway.Invocation, _ struct{}) (PairingRequestsValue, error) {
		return remoteConnectionOf(inv).PairingRequests(inv)
	}, remoteConnectionService, gateway.WithCancellation()),
	gateway.Unary(ServiceName, "decidePairing", func(inv *gateway.Invocation, a decideArgs) (string, error) {
		return remoteConnectionOf(inv).DecidePairing(inv, a.ID, a.Decision)
	}, remoteConnectionService, gateway.WithCancellation()),
}

func init() { gateway.Declare(PackageName, remoteConnectionMethods...) }
