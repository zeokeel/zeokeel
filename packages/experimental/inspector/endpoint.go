// Port of DSH packages/experimental/inspector/src/worker/bridge/endpoint.ts.
//
// Worker-owned HTTP discovery endpoint, the DevTools CDP WebSocket, and the
// Client ingest WebSocket. Ingest frames are routed to the query peer first and
// then to the source registry, exactly as DSH does.

package inspector

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/coder/websocket"

	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// EndpointInfo is the bound endpoint information returned to the Host
// controller.
type EndpointInfo struct {
	// Host is the bound loopback address.
	Host string
	// Port is the bound port.
	Port int
	// TargetID is the synthetic page-target identity.
	TargetID string
}

// Endpoint is the Worker-owned network endpoint.
type Endpoint struct {
	mutex       sync.Mutex
	config      WorkerConfig
	sources     *SourceRegistry
	network     *NetworkDomain
	realms      *InspectorRealmRegistry
	cordisDom   *CordisDomBackend
	cordisTrees CordisRuntimeTreeReader
	queries     *InspectorQueryRouter
	listener    net.Listener
	server      *http.Server
	sessions    map[*CdpSession]struct{}
	connections map[*websocket.Conn]struct{}
	ingest      map[*websocket.Conn]*SourceConnection
	closed      bool
}

// NewEndpoint creates the endpoint over the Worker's source registry and
// domains.
func NewEndpoint(
	config WorkerConfig,
	sources *SourceRegistry,
	network *NetworkDomain,
	realms *InspectorRealmRegistry,
	cordisDom *CordisDomBackend,
	cordisTrees CordisRuntimeTreeReader,
	queries *InspectorQueryRouter,
) *Endpoint {
	return &Endpoint{
		config: config, sources: sources, network: network, realms: realms,
		cordisDom: cordisDom, cordisTrees: cordisTrees, queries: queries,
		sessions: map[*CdpSession]struct{}{}, connections: map[*websocket.Conn]struct{}{},
		ingest: map[*websocket.Conn]*SourceConnection{},
	}
}

// Start binds the loopback endpoint, advancing past occupied ports.
func (e *Endpoint) Start() (EndpointInfo, error) {
	candidate := int(e.config.StartPort)
	for {
		listener, err := net.Listen("tcp", net.JoinHostPort(e.config.Host, fmt.Sprintf("%d", candidate)))
		if err == nil {
			e.mutex.Lock()
			e.listener = listener
			e.server = &http.Server{Handler: http.HandlerFunc(e.handleHTTP), ReadHeaderTimeout: 10 * time.Second}
			server := e.server
			e.mutex.Unlock()
			go func() { _ = server.Serve(listener) }()
			return EndpointInfo{Host: e.config.Host, Port: listener.Addr().(*net.TCPAddr).Port, TargetID: e.config.TargetID}, nil
		}
		if !isAddressInUse(err) || candidate == 0 {
			return EndpointInfo{}, err
		}
		if candidate == 65_535 {
			return EndpointInfo{}, fmt.Errorf("inspector: no available port from %d through 65535", e.config.StartPort)
		}
		candidate++
	}
}

// Close stops admission, disposes CDP sessions, terminates sockets, and waits
// for the server to stop.
func (e *Endpoint) Close() error {
	e.mutex.Lock()
	if e.closed {
		e.mutex.Unlock()
		return nil
	}
	e.closed = true
	sessions := make([]*CdpSession, 0, len(e.sessions))
	for session := range e.sessions {
		sessions = append(sessions, session)
	}
	connections := make([]*websocket.Conn, 0, len(e.connections))
	for connection := range e.connections {
		connections = append(connections, connection)
	}
	ingest := make([]*SourceConnection, 0, len(e.ingest))
	for _, connection := range e.ingest {
		ingest = append(ingest, connection)
	}
	server := e.server
	e.sessions = map[*CdpSession]struct{}{}
	e.connections = map[*websocket.Conn]struct{}{}
	e.ingest = map[*websocket.Conn]*SourceConnection{}
	e.mutex.Unlock()
	for _, connection := range ingest {
		e.sources.Disconnect(connection, "Client ingest endpoint stopped")
	}
	for _, session := range sessions {
		session.Close()
	}
	for _, connection := range connections {
		_ = connection.CloseNow()
	}
	if server == nil {
		return nil
	}
	return server.Close()
}

func (e *Endpoint) handleHTTP(writer http.ResponseWriter, request *http.Request) {
	pathname := request.URL.Path
	switch pathname {
	case "/json", "/json/list":
		e.writeJSON(writer, []sessionformat.Value{e.target()})
	case "/json/version":
		e.writeJSON(writer, sessionformat.NewObject(
			"Browser", "dsh-experimental-inspector/0",
			"Protocol-Version", "1.3",
			"webSocketDebuggerUrl", e.cdpURL(),
		))
	case "/devtools/page/" + e.config.TargetID:
		e.acceptCdp(writer, request)
	case "/ingest":
		e.acceptIngest(writer, request)
	default:
		writer.Header().Set("content-type", "text/plain; charset=utf-8")
		writer.WriteHeader(http.StatusNotFound)
		_, _ = writer.Write([]byte("not found"))
	}
}

func (e *Endpoint) acceptCdp(writer http.ResponseWriter, request *http.Request) {
	target, err := url.Parse(request.RequestURI)
	if err != nil {
		target = request.URL
	}
	clientSourceID, hasClient, err := ReadInspectorClientSelection(target)
	if err != nil {
		// Invalid selectors must not open an unfiltered connection.
		writer.WriteHeader(http.StatusBadRequest)
		return
	}
	connection, err := websocket.Accept(writer, request, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
		CompressionMode:    websocket.CompressionDisabled,
	})
	if err != nil {
		return
	}
	connection.SetReadLimit(int64(e.config.MaxSourceFrameBytes))
	sendLock := make(chan struct{}, 1)
	sendLock <- struct{}{}
	transport := CdpTransport{
		Send: func(payload *sessionformat.Object) {
			<-sendLock
			defer func() { sendLock <- struct{}{} }()
			_ = connection.Write(context.Background(), websocket.MessageText, []byte(sessionformat.Stringify(payload)))
		},
		Close: func() { _ = connection.Close(websocket.StatusPolicyViolation, "invalid CDP request") },
	}
	session, err := NewCdpSession(transport, CdpTargetDescriptor{
		TargetID: e.config.TargetID, Title: "DeepSeek Harness Host",
	}, e.sources, e.network, e.realms, e.cordisDom, e.cordisTrees, clientSourceID, hasClient)
	if err != nil {
		_ = connection.CloseNow()
		return
	}
	e.mutex.Lock()
	if e.closed {
		e.mutex.Unlock()
		_ = connection.CloseNow()
		return
	}
	e.sessions[session] = struct{}{}
	e.connections[connection] = struct{}{}
	e.mutex.Unlock()
	defer func() {
		e.mutex.Lock()
		delete(e.sessions, session)
		delete(e.connections, connection)
		e.mutex.Unlock()
		session.Close()
		_ = connection.CloseNow()
	}()
	for {
		_, data, err := connection.Read(context.Background())
		if err != nil {
			return
		}
		value, ok := decodeJSON(data)
		if !ok {
			_ = connection.Close(websocket.StatusPolicyViolation, "CDP frame must be JSON")
			return
		}
		session.Receive(value)
	}
}

func (e *Endpoint) acceptIngest(writer http.ResponseWriter, request *http.Request) {
	if !e.authorizedClient(request) {
		writer.WriteHeader(http.StatusForbidden)
		return
	}
	connection, err := websocket.Accept(writer, request, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
		Subprotocols:       []string{e.config.ClientToken},
		CompressionMode:    websocket.CompressionDisabled,
	})
	if err != nil {
		return
	}
	connection.SetReadLimit(int64(e.config.MaxSourceFrameBytes))
	e.mutex.Lock()
	if e.closed {
		e.mutex.Unlock()
		_ = connection.CloseNow()
		return
	}
	e.connections[connection] = struct{}{}
	e.mutex.Unlock()
	sendLock := make(chan struct{}, 1)
	sendLock <- struct{}{}
	send := func(frame *sessionformat.Object) bool {
		if frame == nil {
			return false
		}
		<-sendLock
		defer func() { sendLock <- struct{}{} }()
		if err := connection.Write(context.Background(), websocket.MessageText,
			[]byte(sessionformat.Stringify(frame))); err != nil {
			return false
		}
		return true
	}
	queryPeer := e.queries.Open(InspectorQueryPeerTransport{
		Send: func(frame QueryResponseFrame) { send(frame.Object()) },
		Close: func(code int, reason string) {
			_ = connection.Close(websocket.StatusCode(code), reason)
		},
	})
	carrier := &SourceConnection{
		Kind: SourceKindClient,
		Send: func(frame WorkerToSourceFrame) {
			if !send(frame.Object()) {
				return
			}
			if frame.Accepted != nil {
				queryPeer.Accept(frame.Accepted.SourceID, frame.Accepted.Generation)
			}
		},
		Close: func(code int, reason string) {
			if len(reason) > 123 {
				reason = reason[:123]
			}
			_ = connection.Close(websocket.StatusCode(code), reason)
		},
	}
	e.mutex.Lock()
	e.ingest[connection] = carrier
	e.mutex.Unlock()
	defer func() {
		e.mutex.Lock()
		delete(e.ingest, connection)
		delete(e.connections, connection)
		e.mutex.Unlock()
		queryPeer.Close()
		e.sources.Disconnect(carrier, "Client source disconnected")
		_ = connection.CloseNow()
	}()
	for {
		_, data, err := connection.Read(context.Background())
		if err != nil {
			return
		}
		value, ok := decodeJSON(data)
		if !ok {
			carrier.Close(1008, "source frame must be JSON")
			return
		}
		if !queryPeer.Receive(value) {
			e.sources.Receive(carrier, value)
		}
	}
}

func (e *Endpoint) authorizedClient(request *http.Request) bool {
	header := request.Header.Get("Sec-WebSocket-Protocol")
	authorized := false
	for _, protocol := range strings.Split(header, ",") {
		if strings.TrimSpace(protocol) == e.config.ClientToken {
			authorized = true
			break
		}
	}
	if !authorized {
		return false
	}
	origin := request.Header.Get("Origin")
	if origin == "" {
		return true
	}
	for _, allowed := range e.config.ClientOrigins {
		if allowed == origin {
			return true
		}
	}
	parsed, err := url.Parse(origin)
	if err != nil {
		return false
	}
	hostname := parsed.Hostname()
	return hostname == "localhost" || hostname == "127.0.0.1" || hostname == "::1"
}

func (e *Endpoint) target() *sessionformat.Object {
	return sessionformat.NewObject(
		"id", e.config.TargetID,
		"type", "page",
		"title", "DeepSeek Harness Host",
		"description", "Experimental cross-realm Inspector target",
		"url", "dsh://host",
		"webSocketDebuggerUrl", e.cdpURL(),
		"devtoolsFrontendUrl", fmt.Sprintf(
			"devtools://devtools/bundled/devtools_app.html?ws=%s/devtools/page/%s&panel=elements&noJavaScriptCompletion=true",
			e.authority(), e.config.TargetID),
	)
}

func (e *Endpoint) cdpURL() string {
	return fmt.Sprintf("ws://%s/devtools/page/%s", e.authority(), e.config.TargetID)
}

func (e *Endpoint) authority() string {
	e.mutex.Lock()
	defer e.mutex.Unlock()
	if e.listener == nil {
		return fmt.Sprintf("%s:0", e.config.Host)
	}
	return fmt.Sprintf("%s:%d", e.config.Host, e.listener.Addr().(*net.TCPAddr).Port)
}

func (e *Endpoint) writeJSON(writer http.ResponseWriter, value sessionformat.Value) {
	writer.Header().Set("content-type", "application/json; charset=utf-8")
	writer.WriteHeader(http.StatusOK)
	_, _ = writer.Write([]byte(sessionformat.Stringify(value)))
}

func isAddressInUse(err error) bool {
	return errors.Is(err, syscall.EADDRINUSE) || errors.Is(err, os.ErrExist) &&
		strings.Contains(err.Error(), "address already in use")
}

// decodeJSON parses a double-quoted JSON frame with JSON.parse semantics.
func decodeJSON(data []byte) (sessionformat.Value, bool) {
	value, err := sessionformat.ParseJSON(data)
	if err != nil {
		return nil, false
	}
	return value, true
}
