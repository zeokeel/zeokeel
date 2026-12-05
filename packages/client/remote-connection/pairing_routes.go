// Port of DSH packages/client/remote-connection/src/pairing-routes.ts.
//
// Anonymous pairing routes admitted by the WebServer's source policy.

package remoteconnection

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
)

// maxPairingBodyBytes bounds one anonymous pairing request body.
const maxPairingBodyBytes = 1024

// PairingOperations are the three anonymous endpoints.
var PairingOperations = []string{"request", "status", "cancel"}

var (
	pairingUUIDPattern   = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	pairingSecretPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
)

// pairingTicketInput is DSH's strict `{ id: uuid, secret: base64url(43) }`.
type pairingTicketInput struct {
	ID     PairingRequestID
	Secret string
}

// parseTicketInput applies the strict object shape: exactly these two keys.
func parseTicketInput(text string) (pairingTicketInput, bool) {
	decoder := json.NewDecoder(strings.NewReader(text))
	var value any
	if err := decoder.Decode(&value); err != nil {
		return pairingTicketInput{}, false
	}
	fields, ok := value.(map[string]any)
	if !ok || len(fields) != 2 {
		return pairingTicketInput{}, false
	}
	id, idOK := fields["id"].(string)
	secret, secretOK := fields["secret"].(string)
	if !idOK || !secretOK || !pairingUUIDPattern.MatchString(id) || !pairingSecretPattern.MatchString(secret) {
		return pairingTicketInput{}, false
	}
	return pairingTicketInput{ID: id, Secret: secret}, true
}

// requestInbox tracks the request bodies this activation still owns, so
// disposal joins every in-flight exchange before withdrawing the routes.
type requestInbox struct {
	mu     sync.Mutex
	cond   *sync.Cond
	active map[*http.Request]struct{}
	closed bool
}

func newRequestInbox() *requestInbox {
	inbox := &requestInbox{active: map[*http.Request]struct{}{}}
	inbox.cond = sync.NewCond(&inbox.mu)
	return inbox
}

// adopt registers one in-flight exchange; false once disposal began.
func (b *requestInbox) adopt(r *http.Request) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return false
	}
	b.active[r] = struct{}{}
	return true
}

func (b *requestInbox) release(r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.active, r)
	if len(b.active) == 0 {
		b.cond.Broadcast()
	}
}

// destroy closes every owned request so pending body reads fail promptly. The
// closes run concurrently: a server-side body close may itself block reading
// an unfinished chunked body, which the handler's own cancellation does not
// depend on.
func (b *requestInbox) destroy() {
	b.mu.Lock()
	b.closed = true
	requests := make([]*http.Request, 0, len(b.active))
	for r := range b.active {
		requests = append(requests, r)
	}
	b.mu.Unlock()
	for _, r := range requests {
		closeBodyAsync(r)
	}
}

// closeBodyAsync closes one request body off the calling goroutine: a
// server-side close may block discarding an unfinished chunked body, which
// neither disposal nor a response may wait for.
func closeBodyAsync(r *http.Request) {
	if r.Body == nil {
		return
	}
	go func() { _ = r.Body.Close() }()
}

// join waits for every adopted exchange to finish.
func (b *requestInbox) join() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for len(b.active) > 0 {
		b.cond.Wait()
	}
}

// PairingRoutes are one activation's anonymous pairing endpoints.
type PairingRoutes struct {
	ctx         cordis.Context
	requests    *PairingRequests
	lifetime    context.Context
	abort       func()
	issueCookie func(request *connection.ConnectionTrustRequest) (string, bool)
	inbox       *requestInbox
	disposers   []func()
	closeOnce   sync.Once
}

// RegisterPairingRoutes registers the public POST routes and returns the
// routes whose disposer stops and drains in-flight bodies before withdrawing
// them. Bodies above 1 KiB receive 413 and close the connection without
// waiting for the remaining bytes.
func RegisterPairingRoutes(
	ctx cordis.Context, requests *PairingRequests, lifetime context.Context, abort func(),
	issueCookie func(request *connection.ConnectionTrustRequest) (string, bool),
) (*PairingRoutes, error) {
	server, err := ctx.Require(webserver.Key)
	if err != nil {
		return nil, err
	}
	routes := &PairingRoutes{
		ctx: ctx, requests: requests, lifetime: lifetime, abort: abort,
		issueCookie: issueCookie, inbox: newRequestInbox(),
	}
	for _, operation := range PairingOperations {
		operation := operation
		dispose, registerErr := server.Register(webserver.WebRoute{
			Kind: webserver.RouteExact, Path: "/pairing/" + operation, Auth: webserver.AuthAnonymous,
			Handler: func(w http.ResponseWriter, r *http.Request, _ webserver.PeerScope) error {
				if !routes.inbox.adopt(r) {
					servePairingJSON(w, http.StatusServiceUnavailable, pairingStatusBody{Status: "unavailable"})
					return nil
				}
				defer routes.inbox.release(r)
				routes.handle(operation, w, r)
				return nil
			},
		})
		if registerErr != nil {
			routes.Dispose()
			return nil, registerErr
		}
		routes.disposers = append(routes.disposers, dispose)
	}
	if err := addEffect(ctx, routes.Dispose); err != nil {
		routes.Dispose()
		return nil, err
	}
	return routes, nil
}

// Dispose stops and drains this activation's pairing exchanges.
func (p *PairingRoutes) Dispose() {
	p.closeOnce.Do(func() {
		// Cancellation comes first: a retained exchange stops reading and
		// answers 503 before the routes drain.
		if p.abort != nil {
			p.abort()
		}
		for _, dispose := range p.disposers {
			dispose()
		}
		p.inbox.destroy()
		p.requests.Clear()
		p.inbox.join()
	})
}

// pairingStatusBody is `{ status }` for one poll outcome.
type pairingStatusBody struct {
	Status string `json:"status"`
}

// servePairingJSON writes one JSON response with the shared headers.
func servePairingJSON(w http.ResponseWriter, status int, body any, extra ...string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	for i := 0; i+1 < len(extra); i += 2 {
		w.Header().Set(extra[i], extra[i+1])
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(status)
	_, _ = w.Write(encoded)
}

// handle answers one pairing operation.
func (p *PairingRoutes) handle(operation string, w http.ResponseWriter, r *http.Request) {
	if p.lifetime.Err() != nil {
		servePairingJSON(w, http.StatusServiceUnavailable, pairingStatusBody{Status: "unavailable"})
		return
	}
	if r.Method != http.MethodPost {
		servePairingJSON(w, http.StatusMethodNotAllowed, pairingStatusBody{Status: "invalid"}, "Allow", "POST")
		return
	}
	server, err := p.ctx.Require(webserver.Key)
	if err != nil {
		servePairingJSON(w, http.StatusServiceUnavailable, pairingStatusBody{Status: "unavailable"})
		return
	}
	// WebServer admission validated the Host; forwarded headers do not select
	// the scheme.
	authority, ok := audienceFor(r.Host, server.Protocol() == "https:")
	if !ok {
		servePairingJSON(w, http.StatusBadRequest, pairingStatusBody{Status: "invalid"})
		return
	}
	if contentMediaType(r.Header.Get("Content-Type")) != "application/json" {
		servePairingJSON(w, http.StatusBadRequest, pairingStatusBody{Status: "invalid"})
		return
	}
	// The connection IP is captured before the body is awaited.
	sourceIP := r.RemoteAddr
	body, outcome := p.readBody(r)
	switch outcome {
	case pairingBodyUnavailable:
		servePairingJSON(w, http.StatusServiceUnavailable, pairingStatusBody{Status: "unavailable"})
		return
	case pairingBodyTooLarge:
		servePairingJSON(w, http.StatusRequestEntityTooLarge, pairingStatusBody{Status: "invalid"}, "Connection", "close")
		r.Close = true
		closeBodyAsync(r)
		return
	case pairingBodyInvalid:
		servePairingJSON(w, http.StatusBadRequest, pairingStatusBody{Status: "invalid"})
		return
	}
	input, ok := parseTicketInput(body)
	if !ok {
		servePairingJSON(w, http.StatusBadRequest, pairingStatusBody{Status: "invalid"})
		return
	}
	var source *string
	if sourceIP != "" {
		normalized := normalizeRemoteAddress(sourceIP)
		source = &normalized
	}
	if operation == "request" {
		ticket, created := p.requests.Create(authority, source, PairingCredential{ID: input.ID, Secret: input.Secret})
		if !created {
			servePairingJSON(w, http.StatusTooManyRequests, pairingStatusBody{Status: "busy"})
			return
		}
		servePairingJSON(w, http.StatusOK, ticket)
		return
	}
	result := p.requests.Poll(input.ID, input.Secret, authority, operation == "cancel", func() (string, bool) {
		cookie, issued := p.issueCookie(trustRequestOf(r))
		if !issued {
			return "", false
		}
		// An HTTPS public URL may terminate TLS at a proxy before the listener.
		if app, err := p.ctx.Require(WebAppKey); err == nil {
			if advertised, err := app.GetAdvertisedURL(); err == nil {
				if base, err := url.Parse(advertised); err == nil && base.Scheme == "https" && !strings.Contains(cookie, "; Secure") {
					cookie += "; Secure"
				}
			}
		}
		return cookie, true
	})
	if result.Status == "completed" {
		servePairingJSON(w, http.StatusOK, pairingStatusBody{Status: "completed"}, "Set-Cookie", result.Cookie)
		return
	}
	status := http.StatusOK
	switch result.Status {
	case "slow-down":
		status = http.StatusTooManyRequests
	case "unavailable":
		status = http.StatusServiceUnavailable
	}
	servePairingJSON(w, status, pairingStatusBody{Status: result.Status})
}

// pairingBodyOutcome is how a pairing body read ended.
type pairingBodyOutcome int

const (
	pairingBodyComplete pairingBodyOutcome = iota
	pairingBodyInvalid
	pairingBodyTooLarge
	pairingBodyUnavailable
)

// readBody reads at most one request body, joining disposal and client
// disconnection without waiting for the rest of an over-sized body.
func (p *PairingRoutes) readBody(r *http.Request) (string, pairingBodyOutcome) {
	if r.ContentLength > maxPairingBodyBytes {
		return "", pairingBodyTooLarge
	}
	type chunk struct {
		data []byte
		err  error
	}
	stop := make(chan struct{})
	defer close(stop)
	chunks := make(chan chunk, 2)
	go func() {
		buffer := make([]byte, 512)
		for {
			n, err := r.Body.Read(buffer)
			if n > 0 {
				data := make([]byte, n)
				copy(data, buffer[:n])
				select {
				case chunks <- chunk{data: data}:
				case <-stop:
					return
				}
			}
			if err != nil {
				select {
				case chunks <- chunk{err: err}:
				case <-stop:
				}
				return
			}
		}
	}()
	var body []byte
	for {
		select {
		case <-p.lifetime.Done():
			return "", pairingBodyUnavailable
		case <-r.Context().Done():
			return "", pairingBodyUnavailable
		case next := <-chunks:
			if len(next.data) > 0 {
				body = append(body, next.data...)
				if len(body) > maxPairingBodyBytes {
					closeBodyAsync(r)
					return "", pairingBodyTooLarge
				}
			}
			if next.err != nil {
				if errors.Is(next.err, io.EOF) {
					return string(body), pairingBodyComplete
				}
				return "", pairingBodyInvalid
			}
		}
	}
}
