// Port of DSH packages/api/gateway/src/index.ts.
//
// Live Typert Remote dispatch over Remote methods registered with Register.
// Unary transport and response envelopes belong to Connection; live Remote
// streams use the Gateway-owned WebSocket mux.

package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"gopkg.in/yaml.v3"

	"github.com/zeokeel/zeokeel/packages/boot/cmdline"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
	"github.com/zeokeel/zeokeel/packages/typert/protocol"
	"github.com/zeokeel/zeokeel/third_party/loader"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the stable Cordis plugin name.
const Name = "api-gateway"

// ServiceName is the Cordis service key of the Gateway.
const ServiceName = "typertGateway"

// Key resolves the Gateway service.
var Key = cordis.NewServiceKey[*TypertGatewayService](ServiceName)

// Gateway transport defaults.
const (
	DefaultWebsocketHeartbeatIntervalMs = 2000
	DefaultStreamInboxBytes             = 262144
	DefaultStreamOutboxBytes            = 1048576
	maxTimerDelayMs                     = 2147483647
)

// Config is the Gateway transport configuration.
type Config struct {
	// WebsocketHeartbeatIntervalMs is the Ping interval (1..2147483647).
	WebsocketHeartbeatIntervalMs int `yaml:"websocketHeartbeatIntervalMs"`
	// StreamInboxBytes is the buffered uplink frame bytes one logical stream
	// may hold before it fails with `gateway/uplink-overflow`.
	StreamInboxBytes int `yaml:"streamInboxBytes"`
	// StreamOutboxBytes is the queued, unwritten downlink bytes one
	// connection may hold before its streams pause reading their sources.
	StreamOutboxBytes int `yaml:"streamOutboxBytes"`
	// WebsocketCompression is "deflate" (default) or "none".
	WebsocketCompression string `yaml:"websocketCompression"`
}

// ConfigSchema is DSH `TypertGatewayService.Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("websocketHeartbeatIntervalMs", schemastery.Natural().Min(1).Max(maxTimerDelayMs).Default(DefaultWebsocketHeartbeatIntervalMs)),
	schemastery.Field("streamInboxBytes", schemastery.Natural().Min(1).Default(DefaultStreamInboxBytes)),
	schemastery.Field("streamOutboxBytes", schemastery.Natural().Min(1).Default(DefaultStreamOutboxBytes)),
	schemastery.Field("websocketCompression", schemastery.Union(schemastery.Const("none"), schemastery.Const("deflate")).Default("deflate")),
)

// ParseConfig validates the configuration and applies its defaults.
func ParseConfig(value cordis.Value) (Config, error) {
	var config Config
	switch v := value.(type) {
	case nil:
	case Config:
		config = v
	case *Config:
		if v != nil {
			config = *v
		}
	default:
		var raw struct {
			Heartbeat   *float64 `yaml:"websocketHeartbeatIntervalMs"`
			Inbox       *float64 `yaml:"streamInboxBytes"`
			Outbox      *float64 `yaml:"streamOutboxBytes"`
			Compression *string  `yaml:"websocketCompression"`
		}
		encoded, err := yaml.Marshal(value)
		if err == nil {
			err = yaml.Unmarshal(encoded, &raw)
		}
		if err != nil {
			return Config{}, err
		}
		integer := func(name string, v *float64, max float64) (int, error) {
			if v == nil {
				return 0, nil
			}
			if *v != math.Trunc(*v) || *v < 1 || *v > max {
				return 0, fmt.Errorf("api-gateway: invalid %s", name)
			}
			return int(*v), nil
		}
		if config.WebsocketHeartbeatIntervalMs, err = integer("websocketHeartbeatIntervalMs", raw.Heartbeat, maxTimerDelayMs); err != nil {
			return Config{}, err
		}
		if config.StreamInboxBytes, err = integer("streamInboxBytes", raw.Inbox, math.MaxInt32*1024.0); err != nil {
			return Config{}, err
		}
		if config.StreamOutboxBytes, err = integer("streamOutboxBytes", raw.Outbox, math.MaxInt32*1024.0); err != nil {
			return Config{}, err
		}
		if raw.Compression != nil {
			config.WebsocketCompression = *raw.Compression
		}
	}
	if config.WebsocketHeartbeatIntervalMs == 0 {
		config.WebsocketHeartbeatIntervalMs = DefaultWebsocketHeartbeatIntervalMs
	}
	if config.StreamInboxBytes == 0 {
		config.StreamInboxBytes = DefaultStreamInboxBytes
	}
	if config.StreamOutboxBytes == 0 {
		config.StreamOutboxBytes = DefaultStreamOutboxBytes
	}
	if config.WebsocketCompression == "" {
		config.WebsocketCompression = "deflate"
	}
	if config.WebsocketCompression != "none" && config.WebsocketCompression != "deflate" {
		return Config{}, errors.New("api-gateway: invalid websocketCompression")
	}
	if config.WebsocketHeartbeatIntervalMs < 1 || config.WebsocketHeartbeatIntervalMs > maxTimerDelayMs ||
		config.StreamInboxBytes < 1 || config.StreamOutboxBytes < 1 {
		return Config{}, errors.New("api-gateway: invalid transport configuration")
	}
	return config, nil
}

// --- remote access seam ---

// AccessRequest is one non-owner access decision request
// (RemoteAccessRequest).
type AccessRequest struct {
	Principal Principal
	// Action is `<namespace>/<method>` or `event:<name>`.
	Action    string
	Resources []RemoteAccessResource
	// Args are the validated named arguments of a call (nil for events).
	Args map[string]any
}

// AccessDecision is allow (Kind "allow") or deny with a reason.
type AccessDecision struct {
	Kind   string
	Reason string
}

// RemoteAccess is the `remoteAccess` service the Gateway consults for every
// non-owner call and broadcast (@deepseek-ai/dsh-api-remote-access, not
// ported here).
type RemoteAccess interface {
	Decide(request AccessRequest) AccessDecision
}

// RemoteAccessServiceName is the service key of the access policy.
const RemoteAccessServiceName = "remoteAccess"

// RemoteAccessKey resolves the access policy service.
var RemoteAccessKey = cordis.NewServiceKey[RemoteAccess](RemoteAccessServiceName)

// --- error ---

// NewTypertGatewayError builds a dispatch failure produced outside the
// invoked business method: `typert gateway: <endpoint>: <message>` with
// details `{endpoint, field?}`.
func NewTypertGatewayError(code, endpoint, message string, cause error, field string) *RemoteError {
	details := map[string]any{"endpoint": endpoint}
	if field != "" {
		details["field"] = field
	}
	return &RemoteError{Code: code, Message: fmt.Sprintf("typert gateway: %s: %s", endpoint, message), Details: details, Cause: cause}
}

func newGatewayError(code, endpoint, message string, cause error, field string) *RemoteError {
	return NewTypertGatewayError(code, endpoint, message, cause, field)
}

// --- service ---

type registeredRemoteEventSource struct {
	cancel context.CancelCauseFunc
	signal context.Context
	done   chan struct{}
	host   RemoteEventHostInfo
}

type remoteEventClient struct {
	peer       PeerScope
	id         string
	queue      *remoteEventQueue
	signal     context.Context
	deliveries map[string]*pendingRemoteEvent
	principal  Principal
	answers    bool
}

type pendingRemoteEvent struct {
	id             string
	source         *TypertRemoteEventInvocation
	frame          RemoteEventInvocationFrame
	deliveries     map[*remoteEventClient]bool
	releaseContext func()
	releaseSignal  func()
}

// TypertGatewayService resolves registered Remote methods against current
// Cordis services and providers.
type TypertGatewayService struct {
	ctx    cordis.Context
	config Config
	table  *remoteTable

	mu                  sync.Mutex
	remoteEvents        *registeredRemoteEventSource
	remoteEventClients  map[string]*remoteEventClient
	clientOrder         []string
	pendingRemoteEvents map[string]*pendingRemoteEvent
	pendingOrder        []string

	// rowsMu guards the cached Loader handle used to scope a declared surface
	// to the rows this root actually mounted (static.go).
	rowsMu sync.Mutex
	rows   *loader.Loader
}

// NewTypertGatewayService builds the Gateway on ctx, intercepts the shared
// `/api` channel when Connection is present and mounts the Remote stream mux
// when WebServer is present too.
func NewTypertGatewayService(ctx cordis.Context, config Config) (*TypertGatewayService, error) {
	s := &TypertGatewayService{
		ctx: ctx, config: config, table: tableFor(ctx),
		remoteEventClients:  map[string]*remoteEventClient{},
		pendingRemoteEvents: map[string]*pendingRemoteEvent{},
	}
	if _, err := ctx.Inject([]string{connection.ServiceName}, func(connectionCtx cordis.Context) error {
		service, err := connectionCtx.Require(connection.Key)
		if err != nil {
			return err
		}
		_, err = service.InterceptRPC(connectionCtx, connection.APIPath, s.claimsEndpoint, s.dispatchRPC)
		return err
	}); err != nil {
		return nil, err
	}
	if _, err := ctx.Inject([]string{connection.ServiceName, webserver.ServiceName}, func(webCtx cordis.Context) error {
		listen := func() error {
			mux := newRemoteStreamMuxServer(
				func(endpoint string, payload json.RawMessage, uplink UplinkSource, peer PeerScope, signal context.Context, abort context.CancelCauseFunc, window RemoteUplinkWindow) (RemoteStream, error) {
					return s.openWireStream(endpoint, payload, uplink, peer, signal, abort, &window)
				},
				s.failure,
				muxOptions{
					heartbeatIntervalMs: config.WebsocketHeartbeatIntervalMs,
					streamInboxBytes:    config.StreamInboxBytes,
					streamOutboxBytes:   config.StreamOutboxBytes,
					compression:         config.WebsocketCompression == "deflate",
				},
			)
			_, err := effect(webCtx, "api-gateway: "+RemoteStreamMuxPath+" WebSocket", func() (func(), error) {
				server, err := webCtx.Require(webserver.Key)
				if err != nil {
					mux.close()
					return nil, err
				}
				unregister, err := server.RegisterUpgrade(webserver.WebUpgradeRoute{
					Path: RemoteStreamMuxPath, Auth: webserver.AuthRequired,
					Handler: func(r *http.Request, socket *webserver.UpgradeSocket, peer webserver.PeerScope) error {
						return mux.handleUpgrade(r, socket, peer)
					},
				})
				if err != nil {
					mux.close()
					return nil, err
				}
				return func() {
					unregister()
					mux.close()
				}, nil
			})
			return err
		}
		// Existing pages reconnect before the new Host prints its URL. No stream
		// may enter until the launcher has activated and audited its controllers,
		// so under a launcher the mux route is registered only once `appReady`
		// commits (DSH api-gateway `application readiness`).
		ready, ok := webCtx.Get(cmdline.AppReadyKey)
		if !ok || ready == nil {
			return listen()
		}
		_, err := effect(webCtx, "api-gateway: application readiness", func() (func(), error) {
			var mu sync.Mutex
			withdrawn := false
			cancel := ready.OnReady(func() {
				mu.Lock()
				gone := withdrawn
				mu.Unlock()
				if gone {
					return
				}
				// A launcher commit can still hold a copy of this listener after
				// the Gateway unloaded; registering then is refused (no mux route
				// may appear on a withdrawn fiber).
				if err := listen(); err != nil {
					webCtx.Logger().Error("api-gateway: "+err.Error(), nil)
				}
			})
			return func() {
				mu.Lock()
				withdrawn = true
				mu.Unlock()
				cancel()
			}, nil
		})
		return err
	}); err != nil {
		return nil, err
	}
	return s, nil
}

// WireStream is the carrier adapter shared by the WebSocket mux and local
// Host transports.
func (s *TypertGatewayService) WireStream() TypertGatewayWireStream { return wireStream{s} }

type wireStream struct{ s *TypertGatewayService }

func (w wireStream) Open(endpoint string, payload json.RawMessage, uplink UplinkSource, peer PeerScope, signal context.Context) (RemoteStream, error) {
	if signal == nil {
		signal = context.Background()
	}
	control, abort := context.WithCancelCause(signal)
	return w.s.openWireStream(endpoint, payload, uplink, peer, control, abort, nil)
}

func (w wireStream) Failure(err error) connection.ConnectionRpcFailure { return w.s.failure(err) }

func (s *TypertGatewayService) failure(err error) connection.ConnectionRpcFailure {
	return rpcError(err)
}

// HasLiveClient reports whether an owner Client event stream is open and not
// cancelled.
func (s *TypertGatewayService) HasLiveClient() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, client := range s.remoteEventClients {
		if client.answers && client.signal.Err() == nil {
			return true
		}
	}
	return false
}

// GetPendingRemoteEvents returns detached metadata for every unsettled
// forwarded event in arrival order.
func (s *TypertGatewayService) GetPendingRemoteEvents() []PendingRemoteEventInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []PendingRemoteEventInfo{}
	for _, id := range s.pendingOrder {
		if pending := s.pendingRemoteEvents[id]; pending != nil {
			out = append(out, PendingRemoteEventInfo{Event: pending.frame.Event, AgentID: pending.frame.AgentID})
		}
	}
	return out
}

// RegisterRemoteEvents registers the sole application-selected
// forwarded-event source. The returned func removes it, cancels its active
// streams and waits for its consumer.
func (s *TypertGatewayService) RegisterRemoteEvents(source TypertRemoteEventSource, host RemoteEventHostInfo) (func(), error) {
	s.mu.Lock()
	if s.remoteEvents != nil {
		s.mu.Unlock()
		return nil, errors.New("typert gateway: forwarded Remote event source is already registered")
	}
	signal, cancel := context.WithCancelCause(context.Background())
	registration := &registeredRemoteEventSource{cancel: cancel, signal: signal, done: make(chan struct{}), host: RemoteEventHostInfo{Home: host.Home}}
	s.remoteEvents = registration
	s.mu.Unlock()
	stream := source(signal)
	go func() {
		defer close(registration.done)
		if err := s.consumeRemoteEvents(stream, signal); err != nil {
			s.mu.Lock()
			current := s.remoteEvents == registration && signal.Err() == nil
			if current {
				s.remoteEvents = nil
			}
			s.mu.Unlock()
			if !current {
				return
			}
			s.closeRemoteEvents(err)
			cancel(err)
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			current := s.remoteEvents == registration
			if current {
				s.remoteEvents = nil
			}
			s.mu.Unlock()
			if current {
				err := errors.New("typert gateway: forwarded Remote event source was removed")
				cancel(err)
				s.closeRemoteEvents(err)
			}
		})
		<-registration.done
	}, nil
}

// claimsEndpoint reports whether the Gateway owns one shared `/api`
// endpoint: `$events/result`, a live method, or a withdrawn one.
func (s *TypertGatewayService) claimsEndpoint(endpoint string) bool {
	if endpoint == RemoteEventResultEndpoint {
		return true
	}
	segments := strings.Split(endpoint, "/")
	if len(segments) != 2 || segments[0] == "" || segments[1] == "" {
		return false
	}
	method, seen := s.method(endpoint)
	return method != nil || seen
}

// method resolves one endpoint: a live descriptor first, then a statically
// declared surface whose package has a mounted row in this root.
func (s *TypertGatewayService) method(endpoint string) (*Method, bool) {
	if method, seen := s.table.method(endpoint); method != nil || seen {
		return method, seen
	}
	method, pkg, ok := declaredMethod(endpoint)
	if !ok || !s.mounted(pkg) {
		return nil, false
	}
	return method, true
}

// mounted reports whether the Loader mounted a row for pkg in this root — the
// Go equivalent of DSH's "the package is in this host's module graph". A row
// that is still Pending counts: its descriptors entered `typert.local` at mount
// (`packages/typert/loader`), which is what makes a pending controller's
// endpoints known. A composition without a Loader has no rows at all, so a
// declared-but-not-live endpoint stays unclaimed, as in DSH.
func (s *TypertGatewayService) mounted(pkg string) bool {
	l, ok := s.loaderRows()
	if !ok {
		return false
	}
	for _, entry := range l.Entries() {
		if entry.Name() == pkg && entry.Fiber() != nil && !entry.Disabled() {
			return true
		}
	}
	return false
}

// loaderRows resolves the Loader service once per Gateway instance. It is an
// optional lookup, not an inject: the Gateway answers `/api` before rows mount
// and must not gate on the Loader's presence.
func (s *TypertGatewayService) loaderRows() (*loader.Loader, bool) {
	s.rowsMu.Lock()
	defer s.rowsMu.Unlock()
	if s.rows != nil {
		return s.rows, true
	}
	found, ok := cordis.Get(s.ctx, loader.ServiceKey)
	if !ok || found == nil {
		return nil, false
	}
	s.rows = found
	return found, true
}

// Invoke invokes one live unary Remote method and returns the business
// result without output encoding.
func (s *TypertGatewayService) Invoke(request InvokeRemoteRequest) (any, error) {
	signal := request.Signal
	if signal == nil {
		signal = context.Background()
	}
	control, abort := context.WithCancelCause(signal)
	defer abort(nil)
	prepared, err := s.prepareInvocation(request, control, abort)
	if err != nil {
		return nil, err
	}
	return s.invokePrepared(prepared)
}

type preparedInvocation struct {
	endpoint   string
	method     *Method
	args       []any
	invocation *Invocation
	cancel     context.CancelCauseFunc
}

func (s *TypertGatewayService) invokePrepared(prepared *preparedInvocation) (result any, err error) {
	if prepared.method.Mode != ModeUnary {
		prepared.invocation.close()
		return nil, newGatewayError(CodeSignatureInvalid, prepared.endpoint, "stream Remote methods must be opened through the stream carrier", nil, "")
	}
	// A unary call's uplink is readable only while the method runs.
	defer prepared.invocation.close()
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("%v", recovered)
			result = nil
		}
		if err != nil && prepared.invocation.Signal.Err() != nil {
			err = remoteCancelled(prepared.endpoint, err)
		}
	}()
	return prepared.method.Call(prepared.invocation, prepared.args)
}

// Stream opens one live stream Remote method without assuming a physical
// carrier.
func (s *TypertGatewayService) Stream(request InvokeRemoteRequest) (RemoteStream, error) {
	signal := request.Signal
	if signal == nil {
		signal = context.Background()
	}
	control, abort := context.WithCancelCause(signal)
	return s.openStream(request, control, abort)
}

func (s *TypertGatewayService) openStream(request InvokeRemoteRequest, control context.Context, abort context.CancelCauseFunc) (RemoteStream, error) {
	prepared, err := s.prepareInvocation(request, control, abort)
	if err != nil {
		return nil, err
	}
	if prepared.method.Mode != ModeStream {
		prepared.invocation.close()
		prepared.cancel(nil)
		return nil, newGatewayError(CodeSignatureInvalid, prepared.endpoint, "unary Remote methods cannot be opened through the stream carrier", nil, "")
	}
	return startMethodStream(prepared.method, prepared.invocation, prepared.args, prepared.cancel), nil
}

// dispatchRPC is the shared `/api` interceptor handler.
func (s *TypertGatewayService) dispatchRPC(endpoint string, payload json.RawMessage, signal context.Context, peer connection.PeerScope) (connection.ConnectionRpcHandlerResult, error) {
	if endpoint == RemoteEventResultEndpoint {
		if err := s.answerRemoteEvent(endpoint, payload, peer); err != nil {
			return rpcFailure(err), nil
		}
		return connection.Success(nil), nil
	}
	return s.invokeRPC(endpoint, payload, signal, peer), nil
}

func (s *TypertGatewayService) answerRemoteEvent(endpoint string, payload json.RawMessage, peer PeerScope) error {
	if err := assertPeerLive(peer, endpoint); err != nil {
		return err
	}
	if err := requireInteractions(peer, endpoint); err != nil {
		return err
	}
	if peer.Principal().Kind != webserver.PrincipalOwner {
		return newGatewayError(CodeInvocationUnavailable, endpoint, "only owner Peers answer forwarded Remote events", nil, "")
	}
	fields, ok := jsonObject(payload)
	args, has := fields["args"]
	if !ok || len(fields) != 1 || !has {
		return errors.New("typert gateway: Remote event result requires exactly one plain-object args field")
	}
	result, err := ParseRemoteEventResult(args)
	if err != nil {
		return err
	}
	s.mu.Lock()
	client := s.remoteEventClients[result.ClientID]
	s.mu.Unlock()
	if client == nil {
		return errors.New("typert gateway: Remote event result identifies no active event stream")
	}
	if client.peer != peer {
		return newGatewayError(CodeInteractionsForbidden, endpoint, "Remote event result belongs to another Peer", nil, "")
	}
	s.receiveRemoteEventResult(client, result)
	return nil
}

func (s *TypertGatewayService) openWireStream(endpoint string, payload json.RawMessage, uplink UplinkSource, peer PeerScope, control context.Context, abort context.CancelCauseFunc, window *RemoteUplinkWindow) (RemoteStream, error) {
	if endpoint == RemoteEventStreamEndpoint {
		// A Gateway-owned stream reads no uplink.
		releaseUplink(uplink)
		if err := assertPeerLive(peer, endpoint); err != nil {
			return nil, err
		}
		if err := requireInteractions(peer, endpoint); err != nil {
			return nil, err
		}
		return s.openRemoteEvents(payload, control, peer)
	}
	request, err := remoteRequest(endpoint, payload, control, peer)
	if err != nil {
		return nil, err
	}
	request.Uplink = uplink
	request.UplinkWindow = window
	return s.openStream(request, control, abort)
}

func (s *TypertGatewayService) invokeRPC(endpoint string, payload json.RawMessage, signal context.Context, peer PeerScope) connection.ConnectionRpcHandlerResult {
	request, err := remoteRequest(endpoint, payload, signal, peer)
	if err != nil {
		return rpcFailure(err)
	}
	control, abort := context.WithCancelCause(orBackground(signal))
	defer abort(nil)
	prepared, err := s.prepareInvocation(request, control, abort)
	if err != nil {
		return rpcFailure(err)
	}
	value, err := s.invokePrepared(prepared)
	if err != nil {
		return rpcFailure(err)
	}
	// A void or absent business result carries no `value` field.
	result, err := encodeRpcResult(value)
	if err != nil {
		return rpcFailure(err)
	}
	return result
}

// prepareInvocation resolves the method, checks the exact arguments and
// access, resolves the receiver Context and lookups, and builds the
// Invocation. control/abort fail the logical stream when an uplink item is
// rejected.
func (s *TypertGatewayService) prepareInvocation(request InvokeRemoteRequest, control context.Context, abort context.CancelCauseFunc) (*preparedInvocation, error) {
	endpoint := request.Namespace + "/" + request.Method
	if err := assertPeerLive(request.Peer, endpoint); err != nil {
		return nil, err
	}
	method, err := s.resolveMethod(endpoint)
	if err != nil {
		return nil, err
	}
	if err := assertExactArguments(request, method, endpoint); err != nil {
		return nil, err
	}
	validated, err := validateArguments(method, request.Args, endpoint)
	if err != nil {
		return nil, err
	}
	// Access precedes lookup resolution, so a refused call activates nothing.
	if request.Peer.Principal().Kind != webserver.PrincipalOwner {
		resources := callResources(s.table, method, validated, orBackground(request.Signal))
		decision := AccessDecision{Kind: "deny", Reason: "resource-invalid"}
		if resources != nil {
			decision = s.decide(AccessRequest{Principal: request.Peer.Principal(), Action: endpoint, Resources: resources, Args: validated})
		}
		if decision.Kind == "deny" {
			return nil, NewRemoteError(CodeAccessDenied, fmt.Sprintf("remote access: %s: access denied (%s)", endpoint, decision.Reason), map[string]any{
				"action": endpoint, "reason": decision.Reason,
			})
		}
	}
	receiverCtx, err := s.resolveReceiverContext(method, validated, endpoint)
	if err != nil {
		return nil, err
	}
	if method.Service != "" {
		if _, ok := receiverCtx.GetNamed(method.Service); !ok {
			return nil, newGatewayError(CodeServiceUnavailable, endpoint, fmt.Sprintf("active Service %s is unavailable", jsonQuote(method.Service)), nil, "")
		}
	}
	args := make([]any, 0, len(method.Params))
	for _, param := range method.Params {
		value, err := s.resolveParameter(param, validated, endpoint)
		if err != nil {
			return nil, err
		}
		args = append(args, value)
	}
	signal, cancel := methodSignal(request, control, abort, method.Mode == ModeStream)
	invocation := &Invocation{
		Request:  InvocationRequest{Namespace: request.Namespace, Method: request.Method, Args: request.Args},
		Service:  method.Service,
		Peer:     request.Peer,
		Signal:   signal,
		Ctx:      receiverCtx,
		endpoint: endpoint,
		uplink: uplinkSource{
			window: request.UplinkWindow,
			source: request.Uplink,
			codec:  method.Uplink,
			abort:  func(reason error) { abort(reason) },
		},
	}
	return &preparedInvocation{endpoint: endpoint, method: method, args: args, invocation: invocation, cancel: cancel}, nil
}

func (s *TypertGatewayService) decide(request AccessRequest) (decision AccessDecision) {
	policy, ok := s.ctx.Get(RemoteAccessKey)
	if !ok || policy == nil {
		return AccessDecision{Kind: "deny", Reason: "no-allow"}
	}
	defer func() {
		if recover() != nil {
			decision = AccessDecision{Kind: "deny", Reason: "policy-failed"}
		}
	}()
	return policy.Decide(request)
}

func (s *TypertGatewayService) resolveMethod(endpoint string) (*Method, error) {
	method, seen := s.method(endpoint)
	if method != nil {
		return method, nil
	}
	if seen {
		return nil, newGatewayError(CodeDefinitionUnavailable, endpoint, "its strict definition was withdrawn and SRC fallback is forbidden", nil, "")
	}
	return nil, newGatewayError(CodeInvocationUnavailable, endpoint, "no active Remote method exports this endpoint", nil, "")
}

func (s *TypertGatewayService) resolveReceiverContext(method *Method, args map[string]any, endpoint string) (cordis.Context, error) {
	if method.Scope == "" {
		return s.ctx, nil
	}
	provider := s.table.context(method.Scope)
	if provider == nil {
		return cordis.Context{}, newGatewayError(CodeContextUnavailable, endpoint, fmt.Sprintf("Context provider %s is unavailable", jsonQuote(method.Scope)), nil, "")
	}
	wire := method.contextWire()
	identity, err := decodeWire(nil, rawOf(args[wire]), endpoint, wire)
	if err != nil {
		return cordis.Context{}, err
	}
	scoped, ok, err := callContextProvider(provider, identity)
	if err != nil {
		if RemoteErrorOf(err) != nil {
			return cordis.Context{}, err
		}
		return cordis.Context{}, newGatewayError(CodeContextFailed, endpoint, fmt.Sprintf("Context provider %s failed", jsonQuote(method.Scope)), err, wire)
	}
	if !ok {
		return cordis.Context{}, newGatewayError(CodeContextNotFound, endpoint, fmt.Sprintf("Context provider %s did not resolve the requested identity", jsonQuote(method.Scope)), nil, wire)
	}
	return scoped, nil
}

func callContextProvider(provider *protocol.HostContextAdapter, identity any) (scoped cordis.Context, ok bool, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("%v", recovered)
		}
	}()
	return provider.Resolve(context.Background(), identity)
}

func (s *TypertGatewayService) resolveParameter(param Param, args map[string]any, endpoint string) (any, error) {
	// Lookup ids are never omissible, so an absent field belongs to a json
	// parameter that takes undefined.
	value, present := args[param.Wire]
	if !present {
		return nil, nil
	}
	if param.Lookup == "" {
		return value, nil
	}
	identity, err := decodeWire(nil, rawOf(value), endpoint, param.Wire)
	if err != nil {
		return nil, err
	}
	provider := s.table.lookup(param.Lookup)
	if provider == nil {
		return nil, newGatewayError(CodeLookupUnavailable, endpoint, fmt.Sprintf("lookup provider %s is unavailable", jsonQuote(param.Lookup)), nil, param.Wire)
	}
	resolved, err := callLookupProvider(provider, identity)
	if err != nil {
		if RemoteErrorOf(err) != nil {
			return nil, err
		}
		return nil, newGatewayError(CodeLookupFailed, endpoint, fmt.Sprintf("lookup provider %s failed", jsonQuote(param.Lookup)), err, param.Wire)
	}
	if resolved == nil {
		return nil, newGatewayError(CodeLookupNotFound, endpoint, fmt.Sprintf("lookup provider %s did not resolve the requested identity", jsonQuote(param.Lookup)), nil, param.Wire)
	}
	return resolved, nil
}

func callLookupProvider(provider *protocol.LookupProvider, identity any) (resolved any, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("%v", recovered)
		}
	}()
	return provider.Resolve(context.Background(), identity)
}

// --- remote events ---

func (s *TypertGatewayService) openRemoteEvents(payload json.RawMessage, signal context.Context, peer PeerScope) (RemoteStream, error) {
	fields, ok := jsonObject(payload)
	args, has := fields["args"]
	argFields, argsOK := jsonObject(args)
	if !ok || len(fields) != 1 || !has || !argsOK || len(argFields) != 0 {
		return nil, newGatewayError(CodeArgumentsInvalid, RemoteEventStreamEndpoint, "forwarded Remote event stream requires an empty args object", nil, "")
	}
	s.mu.Lock()
	registration := s.remoteEvents
	if registration == nil {
		s.mu.Unlock()
		return nil, newGatewayError(CodeServiceUnavailable, RemoteEventStreamEndpoint, "forwarded Remote event source is unavailable", nil, "")
	}
	lifetime, cancel := context.WithCancelCause(orBackground(signal))
	stopRegistration := context.AfterFunc(registration.signal, func() { cancel(context.Cause(registration.signal)) })
	stopPeer := context.AfterFunc(peer.Signal(), func() { cancel(context.Cause(peer.Signal())) })
	clientID := connection.RandomUUID()
	for s.remoteEventClients[clientID] != nil {
		clientID = connection.RandomUUID()
	}
	client := &remoteEventClient{
		peer: peer, id: clientID, queue: newRemoteEventQueue(), signal: lifetime,
		deliveries: map[string]*pendingRemoteEvent{}, principal: peer.Principal(),
		answers: peer.Principal().Kind == webserver.PrincipalOwner,
	}
	s.remoteEventClients[clientID] = client
	s.clientOrder = append(s.clientOrder, clientID)
	if client.answers {
		for _, id := range s.pendingOrder {
			if pending := s.pendingRemoteEvents[id]; pending != nil {
				s.deliverRemoteEventLocked(pending, client)
			}
		}
	}
	s.mu.Unlock()
	ready := RemoteEventReadyFrame{Type: "ready", ClientID: clientID, Host: registration.host}
	return &remoteEventStream{
		ready: &ready, client: client,
		close: func() {
			stopRegistration()
			stopPeer()
			cancel(errStreamClosed)
			s.removeRemoteEventClient(client)
		},
	}, nil
}

// remoteEventStream yields the ready frame and then the client's queue until
// it ends or its lifetime aborts.
type remoteEventStream struct {
	ready  *RemoteEventReadyFrame
	client *remoteEventClient
	close  func()
	once   sync.Once
}

func (r *remoteEventStream) Next(ctx context.Context) (any, bool, error) {
	if r.ready != nil {
		ready := *r.ready
		r.ready = nil
		return ready, true, nil
	}
	frame, ok := r.client.queue.next(ctx, r.client.signal)
	if !ok {
		r.Close()
		return nil, false, nil
	}
	return frame, true, nil
}

func (r *remoteEventStream) Close() { r.once.Do(r.close) }

func (s *TypertGatewayService) consumeRemoteEvents(source <-chan TypertRemoteEventDispatch, signal context.Context) error {
	for dispatch := range source {
		if signal.Err() != nil {
			if invocation, ok := dispatch.(*TypertRemoteEventInvocation); ok {
				invocation.Reject(context.Cause(signal))
			}
			return nil
		}
		switch d := dispatch.(type) {
		case *TypertRemoteEventInvocation:
			s.startRemoteEvent(d)
		case *TypertRemoteEventFrame:
			if err := s.broadcastRemoteEvent(d); err != nil {
				return err
			}
		}
	}
	if signal.Err() == nil {
		return errors.New("typert gateway: forwarded Remote event source ended unexpectedly")
	}
	return nil
}

func (s *TypertGatewayService) broadcastRemoteEvent(frame *TypertRemoteEventFrame) error {
	if err := assertRemoteEventName(frame.Event); err != nil {
		return err
	}
	if frame.Args == nil || !IsRemoteJSONGoValue(frame.Args) {
		return &TypeError{fmt.Sprintf("typert gateway: Remote event %s arguments are not lossless JSON data", jsonQuote(frame.Event))}
	}
	wire := RemoteEventEmitFrame{Type: "emit", Event: frame.Event, Args: frame.Args}
	resolved := false
	var resources []RemoteAccessResource
	s.mu.Lock()
	clients := s.orderedClientsLocked()
	s.mu.Unlock()
	for _, client := range clients {
		if !client.answers {
			// A non-owner receives the whole notification or nothing.
			if !resolved {
				resources = eventResources(frame.Resources, frame.Args)
				resolved = true
			}
			if resources == nil {
				continue
			}
			if s.decide(AccessRequest{Principal: client.principal, Action: "event:" + frame.Event, Resources: resources}).Kind == "deny" {
				continue
			}
		}
		client.queue.push(wire)
	}
	return nil
}

func (s *TypertGatewayService) orderedClientsLocked() []*remoteEventClient {
	clients := make([]*remoteEventClient, 0, len(s.remoteEventClients))
	kept := s.clientOrder[:0]
	for _, id := range s.clientOrder {
		if client := s.remoteEventClients[id]; client != nil {
			clients = append(clients, client)
			kept = append(kept, id)
		}
	}
	s.clientOrder = kept
	return clients
}

func (s *TypertGatewayService) startRemoteEvent(source *TypertRemoteEventInvocation) {
	fail := func(err error) { source.Reject(err) }
	if err := assertRemoteEventName(source.Event); err != nil {
		fail(err)
		return
	}
	if source.Context.AgentID == "" {
		fail(&TypeError{"typert gateway: scoped Remote events require a non-empty Agent identity"})
		return
	}
	projected, err := ProjectRemoteEventRequest(source.Request, source.Context.Subject)
	if err != nil {
		fail(err)
		return
	}
	s.mu.Lock()
	id := connection.RandomUUID()
	for s.pendingRemoteEvents[id] != nil {
		id = connection.RandomUUID()
	}
	s.mu.Unlock()
	pending := &pendingRemoteEvent{
		id: id, source: source,
		frame: RemoteEventInvocationFrame{
			Type: "waterfall", Event: source.Event, EventID: id,
			AgentID: source.Context.AgentID, Request: projected.Request,
		},
		deliveries:    map[*remoteEventClient]bool{},
		releaseSignal: func() {},
	}
	disposer, err := source.Context.Value.EffectLabeled("api-gateway: Remote event "+jsonQuote(source.Event), func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() {
			s.cancelRemoteEvent(pending, errors.New("typert gateway: Remote event Agent Context was released"))
		})}
	})
	if err != nil {
		source.Resolve(TypertRemoteEventOutcome{Kind: "next"})
		return
	}
	pending.releaseContext = func() { go disposer.Dispose() }
	s.mu.Lock()
	s.pendingRemoteEvents[id] = pending
	s.pendingOrder = append(s.pendingOrder, id)
	s.mu.Unlock()
	if projected.Signal != nil {
		abort := func() {
			s.cancelRemoteEvent(pending, cancellationReason(projected.Signal))
		}
		if projected.Signal.Err() != nil {
			abort()
			return
		}
		stop := context.AfterFunc(projected.Signal, abort)
		pending.releaseSignal = func() { stop() }
	}
	s.mu.Lock()
	if s.pendingRemoteEvents[id] == pending {
		for _, client := range s.orderedClientsLocked() {
			if client.answers {
				s.deliverRemoteEventLocked(pending, client)
			}
		}
	}
	s.mu.Unlock()
}

func cancellationReason(signal context.Context) error {
	cause := context.Cause(signal)
	if cause != nil && cause != context.Canceled {
		return cause
	}
	return fmt.Errorf("typert gateway: Remote event was cancelled: %w", cause)
}

func (s *TypertGatewayService) deliverRemoteEventLocked(pending *pendingRemoteEvent, client *remoteEventClient) {
	pending.deliveries[client] = true
	client.deliveries[pending.id] = pending
	client.queue.push(pending.frame)
}

func (s *TypertGatewayService) receiveRemoteEventResult(client *remoteEventClient, result RemoteEventResult) {
	s.mu.Lock()
	pending := s.pendingRemoteEvents[result.EventID]
	// Results from a completed event or a superseded delivery are no-ops.
	if pending == nil || !pending.deliveries[client] {
		s.mu.Unlock()
		return
	}
	s.removeRemoteEventDeliveryLocked(pending, client)
	remaining := len(pending.deliveries)
	s.mu.Unlock()
	switch result.Outcome.Kind {
	case "result":
		s.settleRemoteEvent(pending, TypertRemoteEventOutcome{Kind: "result", Value: result.Outcome.Value})
	case "rejected":
		s.cancelRemoteEvent(pending, RestoreRemoteEventRejection(result.Outcome.Error))
	default:
		if remaining == 0 {
			s.settleRemoteEvent(pending, TypertRemoteEventOutcome{Kind: "next"})
		}
	}
}

func (s *TypertGatewayService) removeRemoteEventDeliveryLocked(pending *pendingRemoteEvent, client *remoteEventClient) {
	delete(pending.deliveries, client)
	delete(client.deliveries, pending.id)
}

func (s *TypertGatewayService) removeRemoteEventClient(client *remoteEventClient) {
	s.mu.Lock()
	if s.remoteEventClients[client.id] == client {
		delete(s.remoteEventClients, client.id)
	}
	for _, pending := range client.deliveries {
		s.removeRemoteEventDeliveryLocked(pending, client)
	}
	s.mu.Unlock()
	client.queue.end()
}

func (s *TypertGatewayService) settleRemoteEvent(pending *pendingRemoteEvent, outcome TypertRemoteEventOutcome) {
	if !s.finishRemoteEvent(pending) {
		return
	}
	pending.source.Resolve(outcome)
}

func (s *TypertGatewayService) cancelRemoteEvent(pending *pendingRemoteEvent, reason error) {
	if !s.finishRemoteEvent(pending) {
		return
	}
	pending.source.Reject(reason)
}

// finishRemoteEvent removes one pending event and cancels its deliveries;
// false when it already finished.
func (s *TypertGatewayService) finishRemoteEvent(pending *pendingRemoteEvent) bool {
	s.mu.Lock()
	if s.pendingRemoteEvents[pending.id] != pending {
		s.mu.Unlock()
		return false
	}
	delete(s.pendingRemoteEvents, pending.id)
	for i, id := range s.pendingOrder {
		if id == pending.id {
			s.pendingOrder = append(s.pendingOrder[:i:i], s.pendingOrder[i+1:]...)
			break
		}
	}
	clients := make([]*remoteEventClient, 0, len(pending.deliveries))
	for client := range pending.deliveries {
		clients = append(clients, client)
	}
	for _, client := range clients {
		s.removeRemoteEventDeliveryLocked(pending, client)
	}
	s.mu.Unlock()
	pending.releaseSignal()
	if pending.releaseContext != nil {
		pending.releaseContext()
	}
	for _, client := range clients {
		client.queue.push(RemoteEventCancellationFrame{Type: "cancel", EventID: pending.id})
	}
	return true
}

func (s *TypertGatewayService) closeRemoteEvents(reason error) {
	s.mu.Lock()
	pendings := make([]*pendingRemoteEvent, 0, len(s.pendingOrder))
	for _, id := range s.pendingOrder {
		if pending := s.pendingRemoteEvents[id]; pending != nil {
			pendings = append(pendings, pending)
		}
	}
	clients := s.orderedClientsLocked()
	s.mu.Unlock()
	for _, pending := range pendings {
		s.cancelRemoteEvent(pending, reason)
	}
	for _, client := range clients {
		client.queue.end()
	}
}

// remoteEventQueue is the pull-driven queue owned by one connected Client
// event generation.
type remoteEventQueue struct {
	mu     sync.Mutex
	frames []any
	closed bool
	wake   chan struct{}
}

func newRemoteEventQueue() *remoteEventQueue {
	return &remoteEventQueue{wake: make(chan struct{}, 1)}
}

func (q *remoteEventQueue) push(frame any) {
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return
	}
	q.frames = append(q.frames, frame)
	q.mu.Unlock()
	q.signal()
}

func (q *remoteEventQueue) end() {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	q.signal()
}

func (q *remoteEventQueue) signal() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// next yields buffered and later frames until the queue ends or lifetime
// aborts; an abort discards the frames still buffered.
func (q *remoteEventQueue) next(ctx context.Context, lifetime context.Context) (any, bool) {
	var carrier <-chan struct{}
	if ctx != nil {
		carrier = ctx.Done()
	}
	for {
		if lifetime.Err() != nil {
			return nil, false
		}
		q.mu.Lock()
		if len(q.frames) > 0 {
			frame := q.frames[0]
			q.frames[0] = nil
			q.frames = q.frames[1:]
			q.mu.Unlock()
			return frame, true
		}
		closed := q.closed
		q.mu.Unlock()
		if closed {
			return nil, false
		}
		select {
		case <-q.wake:
		case <-lifetime.Done():
		case <-carrier:
			return nil, false
		}
	}
}

// --- helpers ---

func assertRemoteEventName(event string) error {
	if event == "" {
		return &TypeError{"typert gateway: Remote event name must be a nonempty string"}
	}
	return nil
}

func requireInteractions(peer PeerScope, endpoint string) error {
	if peer.Interactions() != connection.InteractionsAnswer {
		return newGatewayError(CodeInteractionsForbidden, endpoint, "forwarded Remote events require interactions=answer", nil, "")
	}
	return nil
}

// assertPeerLive refuses a call whose Peer has been disposed.
func assertPeerLive(peer PeerScope, endpoint string) error {
	if peer == nil || (peer.Signal() != nil && peer.Signal().Err() != nil) {
		return newGatewayError(CodePeerDisposed, endpoint, "the calling Peer has been disposed", nil, "")
	}
	return nil
}

// remoteRequest decodes one wire payload `{args: {...}}` for endpoint.
func remoteRequest(endpoint string, payload json.RawMessage, signal context.Context, peer PeerScope) (InvokeRemoteRequest, error) {
	// A disposed Peer is refused whatever it sent.
	if err := assertPeerLive(peer, endpoint); err != nil {
		return InvokeRemoteRequest{}, err
	}
	segments := strings.Split(endpoint, "/")
	if len(segments) != 2 || segments[0] == "" || segments[1] == "" {
		return InvokeRemoteRequest{}, fmt.Errorf("invalid Remote endpoint %s", jsonQuote(endpoint))
	}
	fields, ok := jsonObject(payload)
	raw, has := fields["args"]
	args, argsOK := jsonObject(raw)
	if !ok || len(fields) != 1 || !has || !argsOK {
		return InvokeRemoteRequest{}, errors.New("Remote payload must contain exactly one plain-object args field")
	}
	return InvokeRemoteRequest{Namespace: segments[0], Method: segments[1], Args: args, argOrder: objectKeyOrder(raw), Signal: signal, Peer: peer}, nil
}

// objectKeyOrder lists the member names of a JSON object in wire order.
func objectKeyOrder(raw json.RawMessage) []string {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil
	}
	var keys []string
	seen := map[string]bool{}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return keys
		}
		key, _ := token.(string)
		if !seen[key] {
			seen[key] = true
			keys = append(keys, key)
		}
		var skip json.RawMessage
		if decoder.Decode(&skip) != nil {
			return keys
		}
	}
	return keys
}

// methodSignal is the signal a method observes. With an uplink or for a
// stream it joins control with the carrier signal; a stream also ends with
// its Peer. Every other invocation keeps the carrier signal.
func methodSignal(request InvokeRemoteRequest, control context.Context, abort context.CancelCauseFunc, stream bool) (context.Context, context.CancelCauseFunc) {
	if request.Uplink == nil && !stream {
		return orBackground(request.Signal), func(error) {}
	}
	signal, cancel := context.WithCancelCause(control)
	if stream {
		stop := context.AfterFunc(request.Peer.Signal(), func() { cancel(context.Cause(request.Peer.Signal())) })
		return signal, func(cause error) {
			stop()
			cancel(cause)
		}
	}
	return signal, cancel
}

func orBackground(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func rawOf(value any) json.RawMessage {
	if raw, ok := value.(json.RawMessage); ok {
		return raw
	}
	encoded, _ := connection.MarshalJSValue(value)
	return encoded
}

func assertExactArguments(request InvokeRemoteRequest, method *Method, endpoint string) error {
	if request.Args == nil {
		return newGatewayError(CodeArgumentsInvalid, endpoint, "args must be a plain object", nil, "")
	}
	expected := make([]string, 0, len(method.Params)+1)
	expectedSet := map[string]bool{}
	acceptsMissing := map[string]bool{}
	for _, param := range method.Params {
		expected = append(expected, param.Wire)
		expectedSet[param.Wire] = true
		if param.Lookup == "" && param.Optional {
			acceptsMissing[param.Wire] = true
		}
	}
	if wire := method.contextWire(); wire != "" {
		expected = append(expected, wire)
		expectedSet[wire] = true
	}
	order := request.argOrder
	if order == nil {
		order = make([]string, 0, len(request.Args))
		for key := range request.Args {
			order = append(order, key)
		}
		sort.Strings(order)
	}
	var extra, missing []string
	for _, key := range order {
		if !expectedSet[key] {
			extra = append(extra, key)
		}
	}
	for _, key := range expected {
		if _, present := request.Args[key]; !present && !acceptsMissing[key] {
			missing = append(missing, key)
		}
	}
	if len(extra) == 0 && len(missing) == 0 {
		return nil
	}
	quote := func(keys []string) string {
		quoted := make([]string, len(keys))
		for i, key := range keys {
			quoted[i] = jsonQuote(key)
		}
		return strings.Join(quoted, ", ")
	}
	var clauses []string
	if len(missing) > 0 {
		clauses = append(clauses, "missing "+quote(missing))
	}
	if len(extra) > 0 {
		clauses = append(clauses, "unexpected "+quote(extra))
	}
	return newGatewayError(CodeArgumentsInvalid, endpoint, "args fields do not match the descriptor: "+strings.Join(clauses, "; "), nil, "")
}

// validateArguments decodes every present JSON argument once through its
// parameter codec. Lookup and Context identities keep their wire values.
func validateArguments(method *Method, args map[string]json.RawMessage, endpoint string) (map[string]any, error) {
	validated := map[string]any{}
	if wire := method.contextWire(); wire != "" {
		validated[wire] = args[wire]
	}
	for _, param := range method.Params {
		raw, present := args[param.Wire]
		if !present {
			continue
		}
		if param.Lookup != "" {
			validated[param.Wire] = raw
			continue
		}
		value, err := decodeWire(param.Decode, raw, endpoint, param.Wire)
		if err != nil {
			return nil, err
		}
		validated[param.Wire] = value
	}
	return validated, nil
}

// decodeWire runs one strict codec (nil = JSON safety only, keeping raw).
func decodeWire(codec Decoder, raw json.RawMessage, endpoint, field string) (value any, err error) {
	fail := func(cause error) error {
		return newGatewayError(CodeInputInvalid, endpoint, fmt.Sprintf("wire field %s failed boundary validation", jsonQuote(field)), cause, field)
	}
	if raw == nil || !finiteJSON(raw) {
		return nil, fail(errors.New("value is not JSON-safe"))
	}
	if codec == nil {
		return raw, nil
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			value, err = nil, fail(fmt.Errorf("%v", recovered))
		}
	}()
	decoded, err := codec(raw)
	if err != nil {
		return nil, fail(err)
	}
	return decoded, nil
}

// finiteJSON reports whether every number in raw is finite (DSH
// assertJsonValue on a parsed wire value).
func finiteJSON(raw json.RawMessage) bool {
	if !json.Valid(raw) {
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	for {
		token, err := decoder.Token()
		if err != nil {
			return errors.Is(err, io.EOF)
		}
		if number, ok := token.(json.Number); ok {
			if _, err := number.Float64(); err != nil {
				return false
			}
		}
	}
}

func rpcFailure(err error) connection.ConnectionRpcHandlerResult {
	return connection.Failure(rpcError(err))
}

func rpcError(err error) connection.ConnectionRpcFailure {
	if remote := RemoteErrorOf(err); remote != nil {
		details := remote.Details
		if details == nil {
			details = map[string]any{}
		}
		return connection.ConnectionRpcFailure{Code: remote.Code, Message: remote.Message, Details: details}
	}
	message := "<nil>"
	if err != nil {
		message = err.Error()
	}
	return connection.ConnectionRpcFailure{Code: CodeInternal, Message: message, Details: map[string]any{}}
}
