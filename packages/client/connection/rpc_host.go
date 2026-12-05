// Port of DSH packages/client/connection/src/rpc-host.ts.
//
// Host registry and HTTP adapter for generic Connection RPC channels.

package connection

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/host/webserver"
)

// ServiceName is the Cordis service key of the Host Connection.
const ServiceName = "connection"

// Key resolves the Host Connection service (`ctx.connection`).
var Key = cordis.NewServiceKey[*HostConnectionService](ServiceName)

const invalidRequestRpcID = "invalid-request"

var (
	channelPattern         = regexp.MustCompile(`^/[A-Za-z0-9._~-]+$`)
	endpointSegmentPattern = regexp.MustCompile(`^[A-Za-z0-9_$.-]+$`)
)

type rpcInterceptor struct {
	matches      ConnectionRpcEndpointMatcher
	fetchHandler ConnectionFetchHandler
}

type registeredFetchRoute struct {
	methods     map[string]bool
	requestBody ConnectionRequestBodyMode
	fetch       func(*http.Request) (*Response, error)
}

// HostConnectionService is the Host Connection service whose channel
// registrations belong to the caller's Context.
type HostConnectionService struct {
	owner          cordis.Context
	trustedHosts   []string
	authentication *ConnectionAuthentication
	browserPeer    *Peer
	allowsRemote   bool

	mu           sync.Mutex
	disposed     bool
	interceptors map[string]*rpcInterceptor
	fetchRoutes  map[string]*registeredFetchRoute
}

var _ HostConnectionHandle = (*HostConnectionService)(nil)

// NewHostConnectionService provides the Host half over the active HTTP
// server on ctx (the Connection plugin context, which must already see
// `connection.authentication`) and answers `webserver/authorize`.
func NewHostConnectionService(ctx cordis.Context, trustedHosts []string) (*HostConnectionService, error) {
	authentication, err := ctx.Require(AuthenticationKey)
	if err != nil {
		return nil, err
	}
	browserPeer, err := NewPeer(ctx, PeerOptions{Principal: OwnerPrincipal()})
	if err != nil {
		return nil, err
	}
	service := &HostConnectionService{
		owner:          ctx,
		trustedHosts:   append([]string(nil), trustedHosts...),
		authentication: authentication,
		browserPeer:    browserPeer,
		interceptors:   map[string]*rpcInterceptor{},
		fetchRoutes:    map[string]*registeredFetchRoute{},
	}
	for _, entry := range trustedHosts {
		if IsRemoteAuthority(entry) {
			service.allowsRemote = true
		}
	}
	if _, err := ctx.EffectLabeled("client-connection: Peer scopes", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() {
			service.mu.Lock()
			service.disposed = true
			service.mu.Unlock()
			_ = browserPeer.Dispose()
		})}
	}); err != nil {
		return nil, err
	}
	if _, err := webserver.OnAuthorize(ctx, func(request *webserver.WebAuthRequest, policy webserver.WebAuthPolicy) (*webserver.WebAdmission, error) {
		facts := &ConnectionTrustRequest{Headers: request.Headers, Signal: request.Signal, Socket: request.Socket, Method: request.Method}
		if request.URL != nil {
			facts.URL = request.URL.String()
		}
		var admission webserver.WebAdmission
		switch {
		case !service.isTrustedRequest(facts):
			admission = webserver.Deny(http.StatusForbidden)
		case policy == webserver.AuthAnonymous:
			admission = webserver.Allow(nil)
		default:
			result := service.authentication.Authenticate(facts)
			if result.Peer == nil {
				admission = webserver.Deny(result.Rejection)
			} else {
				admission = webserver.Allow(result.Peer)
			}
		}
		return &admission, nil
	}); err != nil {
		return nil, err
	}
	if _, err := ctx.Provide(Key, service); err != nil {
		return nil, err
	}
	return service, nil
}

// Authentication is the credential verifier sub-service.
func (s *HostConnectionService) Authentication() *ConnectionAuthentication { return s.authentication }

// BrowserPeer is the Connection-owned Peer for trusted in-process callers,
// not network authentication.
func (s *HostConnectionService) BrowserPeer() PeerScope { return s.browserPeer }

// AllowsRemoteAuthorities reports whether this deployment accepts authorities
// beyond loopback.
func (s *HostConnectionService) AllowsRemoteAuthorities() bool { return s.allowsRemote }

func (s *HostConnectionService) isDisposed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.disposed
}

// Admit applies the carrier source policy and accepts the first successful
// provider.
func (s *HostConnectionService) Admit(request *ConnectionTrustRequest) PeerAdmission {
	if !s.isTrustedRequest(request) {
		return PeerAdmission{Rejection: http.StatusForbidden}
	}
	if s.isDisposed() {
		return PeerAdmission{Rejection: http.StatusUnauthorized}
	}
	return s.authentication.Authenticate(request)
}

// CreatePeer creates one in-process Peer owned by owner.
func (s *HostConnectionService) CreatePeer(owner cordis.Context, options PeerOptions) (PeerScope, error) {
	if s.isDisposed() {
		return nil, errors.New("connection: cannot create a Peer after disposal")
	}
	return NewPeer(owner, options)
}

// isTrustedRequest checks the deployment's request-source policy without
// credential verification.
func (s *HostConnectionService) isTrustedRequest(request *ConnectionTrustRequest) bool {
	bindHost, protocol := "", "http:"
	if carrier, ok := s.owner.Get(webserver.Key); ok && carrier != nil {
		bindHost, protocol = carrier.Host(), carrier.Protocol()
	}
	return IsTrustedAPIRequest(request, s.trustedHosts, bindHost, protocol)
}

type sharedFetchHandler struct {
	service *HostConnectionService
	channel string
}

func (h sharedFetchHandler) RequestBodyMode(method string, target *url.URL) ConnectionRequestBodyMode {
	h.service.mu.Lock()
	route := h.service.fetchRoutes[target.EscapedPath()]
	h.service.mu.Unlock()
	if route != nil && route.methods[method] {
		return route.requestBody
	}
	return BodyBuffered
}

func (h sharedFetchHandler) Fetch(request *http.Request, peer PeerScope) (*Response, error) {
	pathname := request.URL.EscapedPath()
	h.service.mu.Lock()
	route := h.service.fetchRoutes[pathname]
	interceptor := h.service.interceptors[h.channel]
	h.service.mu.Unlock()
	if route != nil && route.methods[request.Method] {
		// Exact routes bypass Gateway access checks, so only the owner reaches them.
		if peer.Principal().Kind != PrincipalOwner {
			return textResponse(http.StatusForbidden, "forbidden"), nil
		}
		return route.fetch(request)
	}
	endpoint, ok := endpointFromPath(h.channel, pathname)
	if !ok || interceptor == nil || !interceptor.matches(endpoint) {
		return textResponse(http.StatusNotFound, "not found"), nil
	}
	return interceptor.fetchHandler.Fetch(request, peer)
}

// CreateSharedFetchHandler composes one shared-channel Fetch handler from
// exact routes and its interceptor; unmatched requests answer 404.
func (s *HostConnectionService) CreateSharedFetchHandler(channel string) ConnectionFetchHandler {
	return sharedFetchHandler{service: s, channel: channel}
}

// RegisterFetch registers one exact Fetch route owned by owner.
func (s *HostConnectionService) RegisterFetch(owner cordis.Context, route ConnectionFetchRoute) (func(), error) {
	if err := assertFetchRoute(route); err != nil {
		return nil, err
	}
	registered := &registeredFetchRoute{methods: map[string]bool{}, requestBody: route.RequestBody, fetch: route.Fetch}
	for _, method := range route.Methods {
		registered.methods[method] = true
	}
	return registerEffect(owner, fmt.Sprintf("client-connection: %s Fetch route", route.Path), func() (func(), error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if _, exists := s.fetchRoutes[route.Path]; exists {
			return nil, fmt.Errorf("connection: exact Fetch route %s is already registered", jsonString(route.Path))
		}
		s.fetchRoutes[route.Path] = registered
		return func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.fetchRoutes[route.Path] == registered {
				delete(s.fetchRoutes, route.Path)
			}
		}, nil
	})
}

// HandleRPC registers one authenticated absolute channel prefix on WebServer.
func (s *HostConnectionService) HandleRPC(owner cordis.Context, channel string, handler ConnectionRpcHandler) (func(), error) {
	if err := assertChannel(channel); err != nil {
		return nil, err
	}
	fetchHandler := rpcFetchHandler{channel: channel, handler: handler}
	route := webserver.WebRoute{
		Kind: webserver.RoutePrefix, Path: channel, Auth: webserver.AuthRequired,
		Handler: func(w http.ResponseWriter, r *http.Request, peer webserver.PeerScope) error {
			if peer == nil || r.Context().Err() != nil {
				return nil
			}
			return Bridge(w, r, fetchHandler, peer, 0)
		},
	}
	return registerEffect(owner, fmt.Sprintf("client-connection: %s rpc channel", channel), func() (func(), error) {
		server, ok := owner.Get(webserver.Key)
		if !ok || server == nil {
			return nil, errors.New("connection: RPC channels require a WebServer")
		}
		return server.Register(route)
	})
}

// InterceptRPC intercepts owned endpoints on the shared `/api` channel
// before its fallback.
func (s *HostConnectionService) InterceptRPC(owner cordis.Context, channel string, matches ConnectionRpcEndpointMatcher, handler ConnectionRpcHandler) (func(), error) {
	if channel != APIPath {
		return nil, fmt.Errorf("connection: invalid shared RPC channel %s", jsonString(channel))
	}
	interceptor := &rpcInterceptor{matches: matches, fetchHandler: rpcFetchHandler{channel: channel, handler: handler}}
	return registerEffect(owner, fmt.Sprintf("client-connection: %s rpc interceptor", channel), func() (func(), error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if _, exists := s.interceptors[channel]; exists {
			return nil, fmt.Errorf("connection: shared RPC channel %s already has an interceptor", jsonString(channel))
		}
		s.interceptors[channel] = interceptor
		return func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.interceptors[channel] == interceptor {
				delete(s.interceptors, channel)
			}
		}, nil
	})
}

// registerEffect runs body as an effect of owner (DSH `owner.effect(...)`):
// its cleanup runs when owner unloads or the returned func is called.
func registerEffect(owner cordis.Context, label string, body func() (func(), error)) (func(), error) {
	var bodyErr error
	disposer, err := owner.EffectLabeled(label, func() cordis.Effect {
		cleanup, err := body()
		if err != nil {
			bodyErr = err
			return nil
		}
		return cordis.Effect{cordis.CleanupOf(cleanup)}
	})
	if err == nil {
		err = bodyErr
	}
	if err != nil {
		if disposer != nil {
			disposer.Dispose()
		}
		return nil, err
	}
	return disposer.Dispose, nil
}

type rpcFetchHandler struct {
	channel string
	handler ConnectionRpcHandler
}

func (rpcFetchHandler) RequestBodyMode(string, *url.URL) ConnectionRequestBodyMode {
	return BodyBuffered
}

func (h rpcFetchHandler) Fetch(request *http.Request, peer PeerScope) (*Response, error) {
	endpoint, ok := endpointFromPath(h.channel, request.URL.EscapedPath())
	if request.Method != http.MethodPost || !ok {
		return textResponse(http.StatusNotFound, "not found"), nil
	}
	mediaType := strings.ToLower(strings.TrimSpace(strings.SplitN(request.Header.Get("Content-Type"), ";", 2)[0]))
	if mediaType != "application/json" {
		return textResponse(http.StatusUnsupportedMediaType, "content type must be application/json"), nil
	}
	var body json.RawMessage
	raw, err := readAll(request)
	if err != nil || !json.Valid(raw) {
		return textResponse(http.StatusBadRequest, "body is not JSON"), nil
	}
	body = raw
	message, issues := ParseClientRequest(body)
	if issues != nil {
		return invalidEnvelopeResponse(body, issues)
	}
	if message.Method != endpoint {
		return errorResponse(message.RpcID, ConnectionRpcFailure{
			Code:    "gateway/bad-request",
			Message: fmt.Sprintf("method %s does not match endpoint %s", jsonString(message.Method), jsonString(endpoint)),
			Details: map[string]any{"issues": []any{}},
		})
	}
	result, err := callHandler(h.handler, endpoint, message.Payload, request, peer)
	if err != nil {
		return textResponse(http.StatusInternalServerError, "handler failure: "+jsErrorString(err)), nil
	}
	return fullResponse(message.RpcID, result)
}

func callHandler(handler ConnectionRpcHandler, endpoint string, payload json.RawMessage, request *http.Request, peer PeerScope) (result ConnectionRpcHandlerResult, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("%v", recovered)
		}
	}()
	return handler(endpoint, payload, request.Context(), peer)
}

// jsErrorString is String(error) for an Error: `Error: <message>`.
func jsErrorString(err error) string { return "Error: " + err.Error() }

func readAll(request *http.Request) ([]byte, error) {
	if request.Body == nil {
		return nil, nil
	}
	var buffer bytes.Buffer
	_, err := buffer.ReadFrom(request.Body)
	return buffer.Bytes(), err
}

func invalidEnvelopeResponse(body json.RawMessage, issues []RpcIssue) (*Response, error) {
	rpcID := invalidRequestRpcID
	if fields, ok := decodeObject(body); ok {
		if id, ok := decodeString(fields["rpcId"]); ok {
			rpcID = id
		}
	}
	return errorResponse(rpcID, ConnectionRpcFailure{
		Code: "gateway/bad-request", Message: "invalid client-request message", Details: map[string]any{"issues": issues},
	})
}

func endpointFromPath(channel, pathname string) (string, bool) {
	if !strings.HasPrefix(pathname, channel+"/") {
		return "", false
	}
	endpoint := pathname[len(channel)+1:]
	for _, segment := range strings.Split(endpoint, "/") {
		if segment == "" || segment == "." || segment == ".." || !endpointSegmentPattern.MatchString(segment) {
			return "", false
		}
	}
	return endpoint, true
}

func errorResponse(rpcID RpcID, failure ConnectionRpcFailure) (*Response, error) {
	return fullResponse(rpcID, Failure(failure))
}

// textResponse is `new Response(text, { status })`.
func textResponse(status int, text string) *Response {
	return &Response{
		Status: status,
		Header: http.Header{"Content-Type": {"text/plain;charset=UTF-8"}},
		Body:   strings.NewReader(text),
	}
}

// jsonResponse is `Response.json(body)`.
func jsonResponse(body any) (*Response, error) {
	encoded, err := MarshalJSValue(body)
	if err != nil {
		return nil, err
	}
	return &Response{
		Status: http.StatusOK,
		Header: http.Header{"Content-Type": {"application/json"}},
		Body:   bytes.NewReader(encoded),
	}, nil
}

func fullResponse(rpcID RpcID, result ConnectionRpcHandlerResult) (*Response, error) {
	body := ServerResponse{Type: "server-response", RpcID: rpcID, Result: result.ConnectionRpcResult}
	if !result.OK || len(result.Attachments) == 0 {
		return jsonResponse(body)
	}
	envelope, err := MarshalJSValue(body)
	if err != nil {
		return nil, err
	}
	var parts bytes.Buffer
	writer := multipart.NewWriter(&parts)
	if err := writer.SetBoundary(formDataBoundary()); err != nil {
		return nil, err
	}
	type attachmentMetadata struct {
		Path  []any  `json:"path"`
		Codec string `json:"codec"`
		Part  string `json:"part"`
	}
	metadata := make([]attachmentMetadata, 0, len(result.Attachments))
	for index, attachment := range result.Attachments {
		part := fmt.Sprintf("bytes-%d", index)
		file, err := writer.CreateFormFile(part, "blob")
		if err != nil {
			return nil, err
		}
		if _, err := file.Write(attachment.Bytes); err != nil {
			return nil, err
		}
		path := attachment.Path
		if path == nil {
			path = []any{}
		}
		metadata = append(metadata, attachmentMetadata{Path: path, Codec: "bytes", Part: part})
	}
	table, err := MarshalJSValue(metadata)
	if err != nil {
		return nil, err
	}
	// `{ ...body, attachments }`: the envelope members, then the table.
	combined := append(append(append(envelope[:len(envelope)-1:len(envelope)-1], []byte(`,"attachments":`)...), table...), '}')
	if err := writer.WriteField("metadata", string(combined)); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return &Response{
		Status: http.StatusOK,
		Header: http.Header{"Content-Type": {mime.FormatMediaType("multipart/form-data", map[string]string{"boundary": writer.Boundary()})}},
		Body:   bytes.NewReader(parts.Bytes()),
	}, nil
}

// formDataBoundary mirrors undici's FormData boundary shape.
func formDataBoundary() string {
	n, _ := rand.Int(rand.Reader, big.NewInt(1e11))
	return fmt.Sprintf("----formdata-undici-0%011d", n.Int64())
}

func assertChannel(channel string) error {
	if !channelPattern.MatchString(channel) || channel == APIPath {
		return fmt.Errorf("connection: invalid or reserved RPC channel %s", jsonString(channel))
	}
	return nil
}

func assertFetchRoute(route ConnectionFetchRoute) error {
	if _, ok := endpointFromPath(APIPath, route.Path); !ok {
		return fmt.Errorf("connection: invalid exact Fetch route %s", jsonString(route.Path))
	}
	if len(route.Methods) == 0 {
		return fmt.Errorf("connection: exact Fetch route %s declares no methods", jsonString(route.Path))
	}
	seen := map[string]bool{}
	for _, method := range route.Methods {
		if seen[method] {
			return fmt.Errorf("connection: exact Fetch route %s repeats a method", jsonString(route.Path))
		}
		seen[method] = true
	}
	return nil
}
