// Port of DSH packages/host/webserver/src/index.ts.
//
// @deepseek-ai/dsh-host-webserver — net/http route registration — TLS when
// `tls` names a certificate and key — with optional gzip, index injection for
// the Peer a page speaks for, and one fallback seat. It serves no files; the
// composing application owns dist serving, and this package never prints the
// URL. Route handlers retain direct response ownership; a route or the
// fallback may instead give a resource, which maps a request to a Response and
// also answers in-process reads. WebServer events are emitted from the
// WebServer's own Context, so ordinary listeners follow its isolation while
// explicitly global listeners receive every instance.

package webserver

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"gopkg.in/yaml.v3"

	"github.com/zeokeel/zeokeel/third_party/schemastery"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// Event names (DSH `Events` declarations; argument layouts in the On* helpers).
const (
	// EventEntryURL collects complete entry URLs for an advertised server
	// address. Args: [baseURL string, entries *[]WebEntryURL]. Mode: emit.
	EventEntryURL = "webserver/entry-url"
	// EventAuthorize admits a matched request synchronously; the first
	// decision wins. Args: [*WebAuthRequest, WebAuthPolicy]. Mode: bail with
	// a WebAdmission (or an error, which fails the request).
	EventAuthorize = "webserver/authorize"
	// EventRequest handles an HTTP request before named-route and fallback
	// dispatch. Args: [*http.Request, http.ResponseWriter]. Mode: waterfall;
	// values are errors.
	EventRequest = "webserver/request"
	// EventUpgrade handles an admitted upgrade before its registered protocol
	// handler. Args: [*http.Request, *UpgradeSocket, PeerScope]. Mode:
	// waterfall; values are errors.
	EventUpgrade = "webserver/upgrade"
	// EventIndexInject collects the structured index injection table for the
	// page `peer` speaks for. Args: [*IndexInjectionTable, PeerScope]. Mode: emit.
	EventIndexInject = "webserver/index-inject"
)

// ServiceName is the Cordis service name (`ctx.webServer`).
const ServiceName = "webServer"

// Key is the typed handle of the `webServer` service.
var Key = cordis.NewServiceKey[*WebServer](ServiceName)

// WebEntryURL is one application entry URL contributed for startup printing
// or browser handoff.
type WebEntryURL struct {
	// Label is the output prefix, such as `dsh web`.
	Label string `json:"label"`
	// URL is the complete entry URL, including any credentials required by
	// its provider.
	URL string `json:"url"`
	// Open reports whether this entry is eligible for the application's
	// automatic browser handoff.
	Open bool `json:"open"`
}

// WebAuthPolicy: a route permits anonymous access, requires a live Peer, or
// refuses all access.
type WebAuthPolicy string

// Policies. The zero value means AuthRequired.
const (
	AuthAnonymous WebAuthPolicy = "anonymous"
	AuthRequired  WebAuthPolicy = "required"
	AuthDeny      WebAuthPolicy = "deny"
)

// SocketState is the disconnection state of a carrier (DSH `socket.destroyed`).
type SocketState interface {
	Destroyed() bool
}

// WebAuthRequest carries the authentication inputs shared by socket-backed
// and synthetic requests.
type WebAuthRequest struct {
	// Headers carry the client headers; the request authority is under "Host".
	Headers http.Header
	Method  string
	// URL is the request target resolved against a placeholder origin.
	URL *url.URL
	// Transport is "http" or "upgrade".
	Transport string
	// Signal is cancelled when the client goes away.
	Signal context.Context
	Socket SocketState
}

// WebAuthSelector is a synchronous policy selector over request facts. An
// error fails the request (400 over HTTP; the socket is destroyed for an
// upgrade), as a throwing DSH selector does.
type WebAuthSelector func(request *WebAuthRequest) (WebAuthPolicy, error)

// WebAdmission is the first authorization decision; authenticated access
// requires a live Peer.
type WebAdmission struct {
	// Allow admits the request; otherwise Status (401, 403, or 503) refuses it.
	Allow  bool
	Peer   PeerScope
	Status int
}

// Allow is `{ kind: 'allow', peer }`; peer may be nil.
func Allow(peer PeerScope) WebAdmission { return WebAdmission{Allow: true, Peer: peer} }

// Deny is `{ kind: 'deny', status }`.
func Deny(status int) WebAdmission { return WebAdmission{Status: status} }

// WebRouteKind: "exact" matches the pathname verbatim; "prefix" p matches p
// and p/<anything>.
type WebRouteKind string

// Route kinds.
const (
	RouteExact  WebRouteKind = "exact"
	RoutePrefix WebRouteKind = "prefix"
)

// WebHandler owns the full response lifecycle (it may hold the response open,
// e.g. SSE). An error answers 400, or aborts the connection once headers are
// out.
type WebHandler func(w http.ResponseWriter, r *http.Request, peer PeerScope) error

// Response is a resource's answer (DSH's Fetch Response). A nil Body is a
// null body.
type Response struct {
	Status int
	Header http.Header
	Body   io.Reader
}

// WebResource answers one GET or HEAD request with its admitted Peer.
// Anonymous HTTP admission may pass a nil Peer; an in-process ReadResource
// passes the Peer its caller admitted. The request's URL is the target
// resolved against a placeholder origin; the client authority is in Host.
type WebResource func(r *http.Request, peer PeerScope) (*Response, error)

// WebRoute is one named route registration: exactly one of Handler and
// Resource (DSH's WebRoute | WebResourceRoute).
type WebRoute struct {
	Kind WebRouteKind
	// Path is an absolute pathname, no trailing slash.
	Path     string
	Handler  WebHandler
	Resource WebResource
	// Auth defaults to required. AuthSelector, when set, takes precedence.
	Auth         WebAuthPolicy
	AuthSelector WebAuthSelector
}

// WebFallback is the unmatched-request responder; omitted auth requires
// authentication.
type WebFallback struct {
	Handler      WebHandler
	Resource     WebResource
	Auth         WebAuthPolicy
	AuthSelector WebAuthSelector
}

// UpgradeHandler owns protocol negotiation and the upgraded connection. The
// socket is an http.ResponseWriter and http.Hijacker (so
// github.com/coder/websocket.Accept works on it); the handler owns the
// connection until it returns, after which WebServer closes it.
type UpgradeHandler func(r *http.Request, socket *UpgradeSocket, peer PeerScope) error

// WebUpgradeRoute is one exact-path HTTP upgrade registration.
type WebUpgradeRoute struct {
	// Path is an absolute pathname, no trailing slash.
	Path         string
	Handler      UpgradeHandler
	Auth         WebAuthPolicy
	AuthSelector WebAuthSelector
}

// TlsConfig is the TLS material for the HTTPS listener: one certificate chain
// file and the private key file it pairs with, both PEM, both resolved
// against the process working directory.
type TlsConfig struct {
	CertFile string `yaml:"certFile" json:"certFile"`
	KeyFile  string `yaml:"keyFile" json:"keyFile"`
}

// Config is the web server listen, TLS, and response-compression config.
type Config struct {
	// Host is one concrete IPv4 or IPv6 literal of a local interface; the
	// unspecified address is rejected.
	Host string `yaml:"host" json:"host"`
	// Port is the listen port; zero requests an OS-assigned port.
	Port int `yaml:"port" json:"port"`
	// TLS serves HTTPS with this certificate and key; nil listens over HTTP.
	TLS *TlsConfig `yaml:"tls" json:"tls,omitempty"`
	// Compression is "none" (default) or "gzip".
	Compression string `yaml:"compression" json:"compression"`
	// CompressionLevel is the gzip level 0 through 9. Default 1.
	CompressionLevel int `yaml:"compressionLevel" json:"compressionLevel"`
	// CompressionThresholdBytes is the minimum known response length eligible
	// for gzip. Default 1024.
	CompressionThresholdBytes int `yaml:"compressionThresholdBytes" json:"compressionThresholdBytes"`
}

const (
	defaultCompression               = "none"
	defaultCompressionLevel          = 1
	defaultCompressionThresholdBytes = 1024
	resourceMethods                  = "GET, HEAD"
	placeholderOrigin                = "x"
)

// ConfigSchema is DSH `WebServer.Config`.
//
// DSH's `host` member is a validation-only `z.transform` (it returns the value
// and throws on a non-literal or wildcard address). The transform node is
// declared here so the projection carries DSH's `transform` marker and its
// limitation; the callback itself is a pass-through because this kernel
// replaces a schema rejection with the bare "invalid config" (HANDOFF §5,
// kernel item), which would lose DSH's message. Validation stays in
// ParseConfig, where the same checks run with DSH's text.
var ConfigSchema = schemastery.Object(
	schemastery.Field("host", schemastery.Transform(schemastery.String(), func(value any, _ *schemastery.Options) (any, error) {
		return value, nil
	}).Required()),
	schemastery.Field("port", schemastery.Natural().Max(65535).Required()),
	schemastery.Field("tls", schemastery.Object(
		schemastery.Field("certFile", schemastery.String().Required()),
		schemastery.Field("keyFile", schemastery.String().Required()),
	).DefaultUndefined()),
	schemastery.Field("compression", schemastery.Union(schemastery.Const("none"), schemastery.Const("gzip")).Default(defaultCompression)),
	schemastery.Field("compressionLevel", schemastery.Natural().Max(9).Default(defaultCompressionLevel)),
	schemastery.Field("compressionThresholdBytes", schemastery.Natural().Default(defaultCompressionThresholdBytes)),
)

type rawConfig struct {
	Host                      *string  `yaml:"host"`
	Port                      *int     `yaml:"port"`
	TLS                       *rawTLS  `yaml:"tls"`
	Compression               *string  `yaml:"compression"`
	CompressionLevel          *float64 `yaml:"compressionLevel"`
	CompressionThresholdBytes *int     `yaml:"compressionThresholdBytes"`
}

type rawTLS struct {
	CertFile *string `yaml:"certFile"`
	KeyFile  *string `yaml:"keyFile"`
}

// ParseConfig validates a Loader config value (a YAML-shaped map, a Config,
// or a *Config) and applies DSH's schema defaults. It is DSH's
// `WebServer.Config(...)`.
func ParseConfig(value cordis.Value) (Config, error) {
	var raw rawConfig
	switch v := value.(type) {
	case Config:
		return validateConfig(v, true)
	case *Config:
		if v == nil {
			return Config{}, errors.New("webserver: config is required")
		}
		return validateConfig(*v, true)
	case nil:
		return Config{}, errors.New("webserver: config is required")
	default:
		// A config object may be an ordered session-format object (D12); the
		// decoder reads the same members.
		if members, ok := sf.Members(v); ok {
			v = members
		}
		encoded, err := yaml.Marshal(v)
		if err != nil {
			return Config{}, fmt.Errorf("webserver: invalid config: %w", err)
		}
		if err := yaml.Unmarshal(encoded, &raw); err != nil {
			return Config{}, fmt.Errorf("webserver: invalid config: %w", err)
		}
	}
	if raw.Host == nil {
		return Config{}, errors.New("webserver: config.host is required")
	}
	if raw.Port == nil {
		return Config{}, errors.New("webserver: config.port is required")
	}
	config := Config{
		Host:                      *raw.Host,
		Port:                      *raw.Port,
		Compression:               defaultCompression,
		CompressionLevel:          defaultCompressionLevel,
		CompressionThresholdBytes: defaultCompressionThresholdBytes,
	}
	if raw.TLS != nil {
		if raw.TLS.CertFile == nil {
			return Config{}, errors.New("webserver: config.tls.certFile is required")
		}
		if raw.TLS.KeyFile == nil {
			return Config{}, errors.New("webserver: config.tls.keyFile is required")
		}
		config.TLS = &TlsConfig{CertFile: *raw.TLS.CertFile, KeyFile: *raw.TLS.KeyFile}
	}
	if raw.Compression != nil {
		config.Compression = *raw.Compression
	}
	if raw.CompressionLevel != nil {
		level := *raw.CompressionLevel
		if level != float64(int(level)) {
			return Config{}, errors.New("webserver: config.compressionLevel must be an integer")
		}
		config.CompressionLevel = int(level)
	}
	if raw.CompressionThresholdBytes != nil {
		config.CompressionThresholdBytes = *raw.CompressionThresholdBytes
	}
	return validateConfig(config, false)
}

// DefaultConfig is the schema-default config for one bind address and port.
func DefaultConfig(host string, port int) Config {
	return Config{
		Host: host, Port: port, Compression: defaultCompression,
		CompressionLevel: defaultCompressionLevel, CompressionThresholdBytes: defaultCompressionThresholdBytes,
	}
}

func validateConfig(config Config, fromStruct bool) (Config, error) {
	parsed, ok := parseIPLiteral(config.Host)
	if !ok {
		return Config{}, notLiteralError(config.Host)
	}
	if isWildcardAddress(parsed) {
		return Config{}, fmt.Errorf("webserver: host %s is an unspecified (wildcard) address, which is not supported: binding every interface would expose remote code execution to the network; bind one concrete IPv4 or IPv6 address of a local interface instead", jsonString(config.Host))
	}
	if config.Port < 0 || config.Port > 65535 {
		return Config{}, errors.New("webserver: config.port must be a natural number not above 65535")
	}
	if fromStruct && config.Compression == "" {
		config.Compression = defaultCompression
	}
	if config.Compression != "none" && config.Compression != "gzip" {
		return Config{}, errors.New(`webserver: config.compression must be "none" or "gzip"`)
	}
	if config.CompressionLevel < 0 || config.CompressionLevel > 9 {
		return Config{}, errors.New("webserver: config.compressionLevel must be between 0 and 9")
	}
	if config.CompressionThresholdBytes < 0 {
		return Config{}, errors.New("webserver: config.compressionThresholdBytes must be a natural number")
	}
	return config, nil
}

func jsonString(value string) string { return strconv.Quote(value) }

// parseIPLiteral parses a concrete IP literal, normalizing IPv4-mapped IPv6
// to IPv4. A trailing %zone comes off before classification. netip reads a
// dotted-quad IPv6 tail as the address's own low 32 bits, exactly as listen
// does, so `::0.0.0.1` is `::1`.
func parseIPLiteral(host string) (netip.Addr, bool) {
	if strings.ContainsAny(host, "[]/ ") {
		return netip.Addr{}, false
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}
	addr = addr.WithZone("")
	if addr.Is4In6() {
		addr = addr.Unmap()
	}
	return addr, true
}

func notLiteralError(value string) error {
	return fmt.Errorf("webserver: host %s is not a concrete IPv4 or IPv6 address literal", jsonString(value))
}

// isWildcardAddress: only the all-zero address binds every interface.
func isWildcardAddress(addr netip.Addr) bool { return addr.IsUnspecified() }

// IsWildcardHost reports whether a bind address requests every interface at
// once: IPv4 any, IPv6 any, and an IPv4-mapped form of IPv4 any.
func IsWildcardHost(host string) bool {
	addr, ok := parseIPLiteral(host)
	return ok && isWildcardAddress(addr)
}

// IsLoopbackHost reports whether a bind address names the local loopback
// authority: any address in 127/8, `::1`, and their IPv4-mapped forms.
func IsLoopbackHost(host string) bool {
	addr, ok := parseIPLiteral(host)
	return ok && addr.IsLoopback()
}

// NormalizeBindAddress returns the canonical text of the address a bind
// literal names: IPv4 and IPv4-mapped literals read as dotted quad, every
// other literal as its compressed IPv6 value; a %zone never appears.
func NormalizeBindAddress(host string) (string, error) {
	addr, ok := parseIPLiteral(host)
	if !ok {
		return "", notLiteralError(host)
	}
	return addr.String(), nil
}

// BindURLHost returns the URL host form of a bind address, or "" (DSH
// `undefined`) when a non-loopback interface zone id makes the address
// inexpressible in a URL. Loopback addresses use their canonical text and
// IPv6 text is bracketed.
func BindURLHost(host string) string {
	bare := host
	zoneAt := strings.IndexByte(host, '%')
	if zoneAt != -1 {
		bare = host[:zoneAt]
	}
	loopback := IsLoopbackHost(bare)
	if !loopback && zoneAt != -1 {
		return ""
	}
	text := host
	if loopback {
		text, _ = NormalizeBindAddress(bare)
	}
	if addr, err := netip.ParseAddr(text); err == nil && addr.Is6() {
		return "[" + text + "]"
	}
	return text
}

// readTLSFile reads one TLS material file for activation. Empty content is
// rejected here because it would bind a listener that never completes a
// handshake.
func readTLSFile(field, path string) ([]byte, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		message := err.Error()
		var pathErr *os.PathError
		if errors.As(err, &pathErr) {
			message = pathErr.Err.Error()
		}
		return nil, fmt.Errorf("webserver: cannot read tls.%s %s: %s", field, path, message)
	}
	if strings.TrimSpace(string(content)) == "" {
		return nil, fmt.Errorf("webserver: tls.%s %s is empty", field, path)
	}
	return content, nil
}

// responder is a named route or the fallback.
type responder struct {
	path     string
	handler  WebHandler
	resource WebResource
	auth     WebAuthPolicy
	selector WebAuthSelector
}

// WebServer is the browser HTTP carrier service. Activation loads any
// configured TLS material, then listens immediately; a material or listen
// failure rejects activation. Route registration order does not affect
// requests because configured named routes must be distinct, and a request no
// named route matches is answered 404 until the fallback owner registers.
// HTTP and upgrade admission refusals carry `Cache-Control: no-store`.
type WebServer struct {
	ctx    cordis.Context
	config Config

	mu        sync.RWMutex
	exact     map[string]*responder
	prefixes  map[string]*responder
	upgrades  map[string]*WebUpgradeRoute
	fallback  *responder
	indexTaps []*indexTap

	sockMu          sync.Mutex
	upgradedSockets map[*UpgradeSocket]struct{}

	server       *http.Server
	listener     net.Listener
	listenedPort int
	listened     bool
	served       chan struct{}
	tlsConfig    *TlsConfig
}

type indexTap struct{ transform func(string) string }

// NewWebServer constructs the service without listening (DSH's constructor);
// Activate listens and provides it.
func NewWebServer(ctx cordis.Context, config Config) *WebServer {
	return &WebServer{
		ctx:             ctx,
		config:          config,
		exact:           map[string]*responder{},
		prefixes:        map[string]*responder{},
		upgrades:        map[string]*WebUpgradeRoute{},
		upgradedSockets: map[*UpgradeSocket]struct{}{},
		tlsConfig:       config.TLS,
	}
}

// Port is the listening port (the OS-assigned value when config.port is 0),
// or 0, false before the listener binds.
func (s *WebServer) Port() (int, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.listenedPort, s.listened
}

// Host is the configured bind address.
func (s *WebServer) Host() string { return s.config.Host }

// Protocol is "http:" or "https:", following configuration, never a socket
// or a request header.
func (s *WebServer) Protocol() string {
	if s.tlsConfig == nil {
		return "http:"
	}
	return "https:"
}

// Addr is the bound listener address (host:port), or "" before binding.
func (s *WebServer) Addr() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.listener == nil {
		return ""
	}
	return s.listener.Addr().String()
}

// GetOrigin is the root URL local clients use to reach the bound listener,
// for example `http://127.0.0.1:3080`.
func (s *WebServer) GetOrigin() (string, error) {
	host := BindURLHost(s.config.Host)
	if host == "" {
		return "", fmt.Errorf("webserver: bind address %s carries an interface zone id, which no URL can express", jsonString(s.config.Host))
	}
	port, ok := s.Port()
	if !ok {
		return "", errors.New("webserver: origin read before the listener bound a port")
	}
	return s.Protocol() + "//" + host + ":" + strconv.Itoa(port), nil
}

// Register adds a named route. A duplicate (kind, path) is an error — route
// patterns are a composition-level contract, so a collision is a
// misconfiguration. The returned func removes the route.
func (s *WebServer) Register(route WebRoute) (func(), error) {
	if (route.Handler == nil) == (route.Resource == nil) {
		return nil, fmt.Errorf("webserver: route %q must give exactly one of handler and resource", route.Path)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	table := s.prefixes
	if route.Kind == RouteExact {
		table = s.exact
	} else if route.Kind != RoutePrefix {
		return nil, fmt.Errorf("webserver: unknown route kind %q", route.Kind)
	}
	if _, exists := table[route.Path]; exists {
		return nil, fmt.Errorf("webserver: duplicate %s route %q", route.Kind, route.Path)
	}
	entry := &responder{path: route.Path, handler: route.Handler, resource: route.Resource, auth: route.Auth, selector: route.AuthSelector}
	table[route.Path] = entry
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if table[route.Path] == entry {
			delete(table, route.Path)
		}
	}, nil
}

// RegisterUpgrade adds an exact-path HTTP upgrade route. Duplicate paths are
// an error because one socket can have only one protocol owner.
func (s *WebServer) RegisterUpgrade(route WebUpgradeRoute) (func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.upgrades[route.Path]; exists {
		return nil, fmt.Errorf("webserver: duplicate upgrade route %q", route.Path)
	}
	entry := &route
	s.upgrades[route.Path] = entry
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.upgrades[route.Path] == entry {
			delete(s.upgrades, route.Path)
		}
	}, nil
}

// RegisterFallback claims the fallback seat: the handler or resource answering
// every request no named route matches. One owner only — a second
// registration is an error. The returned func releases the seat.
func (s *WebServer) RegisterFallback(fallback WebFallback) (func(), error) {
	if (fallback.Handler == nil) == (fallback.Resource == nil) {
		return nil, errors.New("webserver: fallback must give exactly one of handler and resource")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fallback != nil {
		return nil, errors.New("webserver: fallback already registered")
	}
	entry := &responder{handler: fallback.Handler, resource: fallback.Resource, auth: fallback.Auth, selector: fallback.AuthSelector}
	s.fallback = entry
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.fallback == entry {
			s.fallback = nil
		}
	}, nil
}

// RegisterFallbackHandler is DSH's bare-handler `registerFallback(handler)`;
// the seat then requires authentication.
func (s *WebServer) RegisterFallbackHandler(handler WebHandler) (func(), error) {
	return s.RegisterFallback(WebFallback{Handler: handler})
}

// ReadResource reads the response an HTTP request for the same URL would
// receive, as the resource computes it for peer, without an HTTP exchange.
// The request path picks the responder by the HTTP match order — exact,
// longest prefix, then the fallback — and only a resource answers. This
// checks no cookie, Host, or Origin: the caller admits the reader before
// reading. A resolved deny policy returns 403 even for an explicitly admitted
// Peer. Non-GET/HEAD reads return 405 with `Allow: GET, HEAD`; a handler
// route or an unclaimed fallback returns 404; HEAD reads return no body.
func (s *WebServer) ReadResource(r *http.Request, peer PeerScope) (*Response, error) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return &Response{Status: http.StatusMethodNotAllowed, Header: http.Header{"Allow": {resourceMethods}}}, nil
	}
	target := requestTarget(r.URL)
	found := s.responderFor(target.EscapedPath())
	if found == nil || found.resource == nil {
		return &Response{Status: http.StatusNotFound, Header: http.Header{}}, nil
	}
	headers := r.Header.Clone()
	if headers == nil {
		headers = http.Header{}
	}
	policy, err := found.policy(&WebAuthRequest{Headers: headers, Method: r.Method, URL: target, Transport: "http", Signal: r.Context()})
	if err != nil {
		return nil, err
	}
	if policy == AuthDeny {
		return &Response{Status: http.StatusForbidden, Header: http.Header{}}, nil
	}
	response, err := found.resource(r, peer)
	if err != nil {
		return nil, err
	}
	if r.Method == http.MethodGet {
		return response, nil
	}
	closeBody(response.Body)
	return &Response{Status: response.Status, Header: response.Header}, nil
}

// TapIndex registers a raw-HTML index transform, the escape hatch for markup
// no IndexInjection row expresses: RenderIndex applies taps in registration
// order after rendering the structured rows. The returned func removes it.
func (s *WebServer) TapIndex(transform func(html string) string) func() {
	tap := &indexTap{transform: transform}
	s.mu.Lock()
	s.indexTaps = append(s.indexTaps, tap)
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		for i, candidate := range s.indexTaps {
			if candidate == tap {
				s.indexTaps = append(s.indexTaps[:i:i], s.indexTaps[i+1:]...)
				return
			}
		}
	}
}

// ApplyIndexTaps runs an index.html body through the registered taps in
// registration order.
func (s *WebServer) ApplyIndexTaps(html string) string {
	s.mu.RLock()
	taps := append([]*indexTap(nil), s.indexTaps...)
	s.mu.RUnlock()
	out := html
	for _, tap := range taps {
		out = tap.transform(out)
	}
	return out
}

// IndexInjectionTable is the mutable row table `webserver/index-inject`
// listeners append to (DSH passes the array itself).
type IndexInjectionTable struct {
	Rows []IndexInjection
}

// Push appends rows in listener order.
func (t *IndexInjectionTable) Push(rows ...IndexInjection) { t.Rows = append(t.Rows, rows...) }

// CollectIndexInjections gathers the structured injection table for one
// Peer: one `webserver/index-inject` emit, every subscriber pushes its current
// rows. Fresh per call, so subscribers read live state at emit time.
//
// Rows carrying an Order are stably moved behind every row with a lower Order
// (see IndexInjection.Order); rows of one Order keep the listener order, which
// is DSH's own rule for the whole table.
func (s *WebServer) CollectIndexInjections(peer PeerScope) []IndexInjection {
	table := &IndexInjectionTable{}
	s.ctx.Emit(EventIndexInject, table, peer)
	return orderInjections(table.Rows)
}

// orderInjections applies IndexInjection.Order: a stable ascending sort, so the
// default (0) keeps every row where its listener pushed it.
func orderInjections(rows []IndexInjection) []IndexInjection {
	ordered := true
	for index := 1; index < len(rows); index++ {
		if rows[index].Order < rows[index-1].Order {
			ordered = false
			break
		}
	}
	if ordered {
		return rows
	}
	slices.SortStableFunc(rows, func(a, b IndexInjection) int { return a.Order - b.Order })
	return rows
}

// RenderIndex renders one index.html body for one Peer: the structured
// injection table first, then the raw TapIndex transforms over the result.
func (s *WebServer) RenderIndex(html string, peer PeerScope) (string, error) {
	rendered, err := RenderIndexInjections(html, s.CollectIndexInjections(peer))
	if err != nil {
		return "", err
	}
	return s.ApplyIndexTaps(rendered), nil
}

// CollectEntryURLs emits `webserver/entry-url` for one advertised base URL
// with this WebServer's Context and returns the entries listeners appended.
// (DSH's WebApp performs this emit after readiness.)
func (s *WebServer) CollectEntryURLs(baseURL string) []WebEntryURL {
	entries := &[]WebEntryURL{}
	s.ctx.Emit(EventEntryURL, baseURL, entries)
	return *entries
}

// Handler is the WebServer's request dispatcher (what the listener serves).
func (s *WebServer) Handler() http.Handler { return http.HandlerFunc(s.serveHTTP) }

// listen loads TLS material, binds, and starts serving. Disposal of the
// returned cleanup closes the listener, every connection, and every upgraded
// socket.
func (s *WebServer) listen() (func(), error) {
	var tlsConfig *tls.Config
	if s.tlsConfig != nil {
		certFile, _ := filepath.Abs(s.tlsConfig.CertFile)
		keyFile, _ := filepath.Abs(s.tlsConfig.KeyFile)
		cert, err := readTLSFile("certFile", certFile)
		if err != nil {
			return nil, err
		}
		key, err := readTLSFile("keyFile", keyFile)
		if err != nil {
			return nil, err
		}
		pair, err := tls.X509KeyPair(cert, key)
		if err != nil {
			return nil, fmt.Errorf("webserver: tls.certFile %s and tls.keyFile %s are not a usable certificate and key pair: %s", certFile, keyFile, err.Error())
		}
		tlsConfig = &tls.Config{Certificates: []tls.Certificate{pair}}
	}
	listener, err := net.Listen("tcp", net.JoinHostPort(s.config.Host, strconv.Itoa(s.config.Port)))
	if err != nil {
		return nil, err
	}
	port := 0
	if tcp, ok := listener.Addr().(*net.TCPAddr); ok {
		port = tcp.Port
	}
	if tlsConfig != nil {
		listener = tls.NewListener(listener, tlsConfig)
	}
	server := &http.Server{Handler: s.Handler(), ErrorLog: log.New(io.Discard, "", 0)}
	served := make(chan struct{})
	s.mu.Lock()
	s.server, s.listener, s.listenedPort, s.listened, s.served = server, listener, port, true, served
	s.mu.Unlock()
	go func() {
		defer close(served)
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.ctx.Logger().Error(err.Error(), nil)
		}
	}()
	return func() {
		_ = server.Close()
		s.sockMu.Lock()
		sockets := make([]*UpgradeSocket, 0, len(s.upgradedSockets))
		for socket := range s.upgradedSockets {
			sockets = append(sockets, socket)
		}
		s.sockMu.Unlock()
		for _, socket := range sockets {
			socket.Destroy()
		}
		<-served
	}, nil
}

// responderFor is the responder for one request path, shared by HTTP
// requests and ReadResource: the matched named route, otherwise the fallback.
func (s *WebServer) responderFor(pathname string) *responder {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if found := s.match(pathname); found != nil {
		return found
	}
	return s.fallback
}

// match is longest-prefix-wins over the prefix table after an exact-table miss.
func (s *WebServer) match(pathname string) *responder {
	if exact, ok := s.exact[pathname]; ok {
		return exact
	}
	var best *responder
	for prefix, route := range s.prefixes {
		if pathname != prefix && !strings.HasPrefix(pathname, prefix+"/") {
			continue
		}
		if best == nil || len(prefix) > len(best.path) {
			best = route
		}
	}
	return best
}

func (r *responder) policy(request *WebAuthRequest) (WebAuthPolicy, error) {
	return resolvePolicy(r.auth, r.selector, request)
}

func resolvePolicy(auth WebAuthPolicy, selector WebAuthSelector, request *WebAuthRequest) (WebAuthPolicy, error) {
	if selector != nil {
		return selector(request)
	}
	if auth == "" {
		return AuthRequired, nil
	}
	return auth, nil
}

func (s *WebServer) authorize(request *WebAuthRequest, auth WebAuthPolicy, selector WebAuthSelector) (WebAdmission, error) {
	policy, err := resolvePolicy(auth, selector, request)
	if err != nil {
		return WebAdmission{}, err
	}
	if policy == AuthDeny {
		return Deny(http.StatusForbidden), nil
	}
	var admission WebAdmission
	value, decided := s.ctx.Bail(EventAuthorize, request, policy)
	if decided {
		switch v := value.(type) {
		case WebAdmission:
			admission = v
		case *WebAdmission:
			admission = *v
		case error:
			return WebAdmission{}, v
		default:
			return WebAdmission{}, fmt.Errorf("webserver: %s listener returned %T", EventAuthorize, value)
		}
	} else if policy == AuthAnonymous {
		admission = Allow(nil)
	} else {
		admission = Deny(http.StatusServiceUnavailable)
	}
	if admission.Allow {
		if policy == AuthRequired && admission.Peer == nil {
			return Deny(http.StatusServiceUnavailable), nil
		}
		if peerAborted(admission.Peer) {
			return Deny(http.StatusUnauthorized), nil
		}
	}
	return admission, nil
}

// requestTarget resolves a request target against the placeholder origin
// `http://x`, removing dot segments the way the WHATWG URL parser does.
func requestTarget(u *url.URL) *url.URL {
	escaped := removeDotSegments(u.EscapedPath())
	target := &url.URL{Scheme: "http", Host: placeholderOrigin, RawQuery: u.RawQuery}
	if unescaped, err := url.PathUnescape(escaped); err == nil {
		target.Path = unescaped
		target.RawPath = escaped
	} else {
		target.Path = escaped
	}
	return target
}

func isDotSegment(segment string) bool {
	return segment == "." || strings.EqualFold(segment, "%2e")
}

func isDoubleDotSegment(segment string) bool {
	switch strings.ToLower(segment) {
	case "..", ".%2e", "%2e.", "%2e%2e":
		return true
	}
	return false
}

func removeDotSegments(path string) string {
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	segments := strings.Split(path[1:], "/")
	out := make([]string, 0, len(segments))
	for i, segment := range segments {
		last := i == len(segments)-1
		switch {
		case isDoubleDotSegment(segment):
			if len(out) > 0 {
				out = out[:len(out)-1]
			}
			if last {
				out = append(out, "")
			}
		case isDotSegment(segment):
			if last {
				out = append(out, "")
			}
		default:
			out = append(out, segment)
		}
	}
	return "/" + strings.Join(out, "/")
}

// RequestHeaders clones the request headers and records the request authority
// under "Host" (Go keeps it in r.Host; DSH reads it from the headers).
func RequestHeaders(r *http.Request) http.Header {
	headers := r.Header.Clone()
	if headers == nil {
		headers = http.Header{}
	}
	if r.Host != "" {
		headers.Set("Host", r.Host)
	}
	return headers
}

// suppressContentType keeps net/http from sniffing a Content-Type for a body
// DSH sends without one.
func suppressContentType(w http.ResponseWriter) {
	if _, set := w.Header()["Content-Type"]; !set {
		w.Header()["Content-Type"] = nil
	}
}

func isUpgradeRequest(r *http.Request) bool {
	if r.Header.Get("Upgrade") == "" {
		return false
	}
	for _, value := range r.Header.Values("Connection") {
		for _, token := range strings.Split(value, ",") {
			if strings.EqualFold(strings.TrimSpace(token), "upgrade") {
				return true
			}
		}
	}
	return false
}

// serveHTTP is the listener entry. Per-request failures log and answer 400 —
// never a process exit.
func (s *WebServer) serveHTTP(rw http.ResponseWriter, r *http.Request) {
	if isUpgradeRequest(r) {
		s.serveUpgrade(rw, r)
		return
	}
	tracked := &trackingWriter{ResponseWriter: rw}
	var w http.ResponseWriter = tracked
	if s.config.Compression == "gzip" {
		gz := newGzipWriter(tracked, r, s.config)
		defer gz.Close()
		w = gz
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			if recovered == http.ErrAbortHandler {
				panic(recovered)
			}
			s.fail(tracked, w, fmt.Errorf("%v", recovered))
		}
	}()
	result := s.ctx.Waterfall(EventRequest, []cordis.Value{r, w}, func([]cordis.Value) cordis.Value {
		return errorValue(s.handle(w, r))
	})
	if err, ok := result.(error); ok && err != nil {
		s.fail(tracked, w, err)
	}
}

func errorValue(err error) cordis.Value {
	if err == nil {
		return nil
	}
	return err
}

func (s *WebServer) fail(tracked *trackingWriter, w http.ResponseWriter, err error) {
	s.ctx.Logger().Warn(err.Error(), nil)
	if tracked.wroteHeader {
		panic(http.ErrAbortHandler)
	}
	suppressContentType(w)
	w.WriteHeader(http.StatusBadRequest)
}

func (s *WebServer) handle(w http.ResponseWriter, r *http.Request) error {
	target := requestTarget(r.URL)
	found := s.responderFor(target.EscapedPath())
	if found == nil {
		suppressContentType(w)
		w.WriteHeader(http.StatusNotFound)
		return nil
	}
	request := &WebAuthRequest{
		Headers: RequestHeaders(r), Method: r.Method, URL: target, Transport: "http", Signal: r.Context(),
	}
	admission, err := s.authorize(request, found.auth, found.selector)
	if err != nil {
		return err
	}
	if r.Context().Err() != nil {
		return nil
	}
	if !admission.Allow {
		w.Header().Set("Cache-Control", "no-store")
		suppressContentType(w)
		w.WriteHeader(admission.Status)
		body := "forbidden"
		switch admission.Status {
		case http.StatusUnauthorized:
			body = "unauthorized"
		case http.StatusServiceUnavailable:
			body = "authentication unavailable"
		}
		_, _ = io.WriteString(w, body)
		return nil
	}
	if found.resource != nil {
		return s.serveResource(w, r, target, found.resource, admission.Peer)
	}
	return found.handler(w, r, admission.Peer)
}

// serveResource answers one HTTP exchange from a resource. Only GET and HEAD
// reach it; any other method receives 405 and its body is never read.
func (s *WebServer) serveResource(w http.ResponseWriter, r *http.Request, target *url.URL, resource WebResource, peer PeerScope) error {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", resourceMethods)
		suppressContentType(w)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return nil
	}
	request, err := http.NewRequestWithContext(r.Context(), r.Method, target.String(), nil)
	if err != nil {
		return err
	}
	request.Header = RequestHeaders(r)
	request.Host = r.Host
	response, err := resource(request, peer)
	if err != nil {
		return err
	}
	return writeResponse(w, response, r.Method == http.MethodHead, r.Context())
}

func closeBody(body io.Reader) {
	if closer, ok := body.(io.Closer); ok {
		_ = closer.Close()
	}
}

// writeResponse writes a Response's status, headers, and body. A HEAD
// request and a nil body write no body bytes; the request context, cancelled
// when the client closes the connection, closes the body.
func writeResponse(w http.ResponseWriter, response *Response, head bool, signal context.Context) error {
	for name, values := range response.Header {
		w.Header()[name] = append([]string(nil), values...)
	}
	suppressContentType(w)
	status := response.Status
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	if response.Body == nil || head {
		closeBody(response.Body)
		return nil
	}
	_ = http.NewResponseController(w).Flush()
	stop := context.AfterFunc(signal, func() { closeBody(response.Body) })
	defer stop()
	defer closeBody(response.Body)
	buffer := make([]byte, 32*1024)
	for {
		n, readErr := response.Body.Read(buffer)
		if n > 0 {
			if _, err := w.Write(buffer[:n]); err != nil {
				return nil
			}
			_ = http.NewResponseController(w).Flush()
		}
		if readErr == io.EOF || signal.Err() != nil {
			return nil
		}
		if readErr != nil {
			return readErr
		}
	}
}

// trackingWriter records whether headers went out.
type trackingWriter struct {
	http.ResponseWriter
	wroteHeader bool
}

func (t *trackingWriter) WriteHeader(status int) {
	if status >= 200 {
		t.wroteHeader = true
	}
	t.ResponseWriter.WriteHeader(status)
}

func (t *trackingWriter) Write(p []byte) (int, error) {
	t.wroteHeader = true
	return t.ResponseWriter.Write(p)
}

func (t *trackingWriter) Unwrap() http.ResponseWriter { return t.ResponseWriter }

// UpgradeSocket is one upgrade request's transport: an http.ResponseWriter
// and http.Hijacker for protocol handlers, plus DSH's socket operations
// (Destroy, Destroyed, End). WebServer tracks hijacked connections and closes
// them on disposal.
type UpgradeSocket struct {
	w      http.ResponseWriter
	server *WebServer
	cancel context.CancelFunc

	mu        sync.Mutex
	conn      net.Conn
	destroyed bool
	wrote     bool
	closed    chan struct{}
}

func newUpgradeSocket(w http.ResponseWriter, server *WebServer, cancel context.CancelFunc) *UpgradeSocket {
	return &UpgradeSocket{w: w, server: server, cancel: cancel, closed: make(chan struct{})}
}

// Header implements http.ResponseWriter.
func (u *UpgradeSocket) Header() http.Header { return u.w.Header() }

// Write implements http.ResponseWriter.
func (u *UpgradeSocket) Write(p []byte) (int, error) {
	u.mu.Lock()
	u.wrote = true
	u.mu.Unlock()
	return u.w.Write(p)
}

// WriteHeader implements http.ResponseWriter.
func (u *UpgradeSocket) WriteHeader(status int) {
	u.mu.Lock()
	u.wrote = true
	u.mu.Unlock()
	u.w.WriteHeader(status)
}

// Hijack implements http.Hijacker; the connection is tracked until closed.
func (u *UpgradeSocket) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.destroyed {
		return nil, nil, net.ErrClosed
	}
	if u.conn != nil {
		return nil, nil, http.ErrHijacked
	}
	hijacker, ok := u.w.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("webserver: upgrade transport cannot be hijacked")
	}
	conn, rw, err := hijacker.Hijack()
	if err != nil {
		return nil, nil, err
	}
	u.conn = &trackedConn{Conn: conn, socket: u}
	u.wrote = true
	u.server.sockMu.Lock()
	u.server.upgradedSockets[u] = struct{}{}
	u.server.sockMu.Unlock()
	return u.conn, rw, nil
}

type trackedConn struct {
	net.Conn
	socket *UpgradeSocket
	once   sync.Once
}

func (c *trackedConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(c.socket.markDestroyed)
	return err
}

func (u *UpgradeSocket) markDestroyed() {
	u.mu.Lock()
	already := u.destroyed
	u.destroyed = true
	u.mu.Unlock()
	if already {
		return
	}
	u.server.sockMu.Lock()
	delete(u.server.upgradedSockets, u)
	u.server.sockMu.Unlock()
	if u.cancel != nil {
		u.cancel()
	}
	close(u.closed)
}

// Destroyed reports whether the socket is closed.
func (u *UpgradeSocket) Destroyed() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.destroyed
}

// Closed is closed once the socket is destroyed.
func (u *UpgradeSocket) Closed() <-chan struct{} { return u.closed }

// Destroy closes the connection without a response.
func (u *UpgradeSocket) Destroy() {
	u.mu.Lock()
	conn, destroyed := u.conn, u.destroyed
	u.mu.Unlock()
	if destroyed {
		return
	}
	if conn == nil {
		var err error
		if conn, _, err = u.Hijack(); err != nil {
			u.markDestroyed()
			return
		}
	}
	_ = conn.Close()
}

// End writes raw bytes (a complete HTTP response) and closes the connection.
func (u *UpgradeSocket) End(raw string) {
	u.mu.Lock()
	conn, destroyed := u.conn, u.destroyed
	u.mu.Unlock()
	if destroyed {
		return
	}
	if conn == nil {
		var err error
		if conn, _, err = u.Hijack(); err != nil {
			u.markDestroyed()
			return
		}
	}
	_, _ = io.WriteString(conn, raw)
	_ = conn.Close()
}

// finish closes the socket after its handler returned, unless the handler
// answered through the ResponseWriter.
func (u *UpgradeSocket) finish() {
	u.mu.Lock()
	conn, wrote := u.conn, u.wrote
	u.mu.Unlock()
	if conn != nil || !wrote {
		u.Destroy()
		return
	}
	u.markDestroyed()
}

var upgradeReasons = map[int]string{401: "Unauthorized", 403: "Forbidden", 503: "Service Unavailable"}

func (s *WebServer) serveUpgrade(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	r = r.WithContext(ctx)
	socket := newUpgradeSocket(w, s, cancel)
	defer socket.finish()
	contain := func(err error) {
		s.ctx.Logger().Warn(err.Error(), nil)
		socket.Destroy()
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			contain(fmt.Errorf("%v", recovered))
		}
	}()
	target := requestTarget(r.URL)
	s.mu.RLock()
	route := s.upgrades[target.EscapedPath()]
	s.mu.RUnlock()
	if route == nil {
		socket.Destroy()
		return
	}
	admission, err := s.authorize(&WebAuthRequest{
		Headers: RequestHeaders(r), Method: r.Method, URL: target, Transport: "upgrade", Signal: ctx, Socket: socket,
	}, route.Auth, route.AuthSelector)
	if err != nil {
		contain(err)
		return
	}
	if ctx.Err() != nil || socket.Destroyed() {
		return
	}
	if !admission.Allow {
		reason := upgradeReasons[admission.Status]
		body := strings.ToLower(reason)
		socket.End(fmt.Sprintf("HTTP/1.1 %d %s\r\nConnection: close\r\nCache-Control: no-store\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Length: %d\r\n\r\n%s", admission.Status, reason, len(body), body))
		return
	}
	result := s.ctx.Waterfall(EventUpgrade, []cordis.Value{r, socket, admission.Peer}, func([]cordis.Value) cordis.Value {
		if socket.Destroyed() {
			return nil
		}
		return errorValue(route.Handler(r, socket, admission.Peer))
	})
	if err, ok := result.(error); ok && err != nil {
		contain(err)
	}
}

// Plugin is the Cordis plugin activating one WebServer (DSH's default
// export, a Service class).
type Plugin struct{}

// Name is the plugin display name.
func (Plugin) Name() string { return "webserver" }

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate validates config, loads TLS material, listens, and provides the
// `webServer` service. A material or listen failure rejects activation.
func (Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := ParseConfig(value)
	if err != nil {
		return err
	}
	server := NewWebServer(ctx, config)
	stop, err := server.listen()
	if err != nil {
		return err
	}
	if _, err := ctx.Effect(func() cordis.Effect { return cordis.Effect{cordis.CleanupOf(stop)} }); err != nil {
		stop()
		return err
	}
	_, err = ctx.Provide(Key, server)
	return err
}
