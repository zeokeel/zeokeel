// Go-only: the Chrome DevTools Protocol client the built-in browser MCP
// server drives Chromium with. It replaces the Node side of the pinned
// `chrome-devtools-mcp` / `@playwright/mcp` servers (see PARITY.md): the same
// CDP domains over a WebSocket, one flat session per page.

package browsermcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// DefaultCallTimeout bounds one CDP command.
const DefaultCallTimeout = 30 * time.Second

// CDPError is a protocol-level failure (a `{code, message}` answer).
type CDPError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Method  string `json:"-"`
}

func (e *CDPError) Error() string {
	if e.Method != "" {
		return fmt.Sprintf("CDP %s failed (%d): %s", e.Method, e.Code, e.Message)
	}
	return fmt.Sprintf("CDP failed (%d): %s", e.Code, e.Message)
}

// Conn is one browser-level CDP connection shared by every page session.
type Conn struct {
	ws *websocket.Conn

	mu      sync.Mutex
	nextID  int64
	pending map[int64]chan cdpAnswer
	closed  error

	writeMu sync.Mutex

	eventMu  sync.Mutex
	handlers []func(method string, params json.RawMessage, sessionID string)
}

// cdpAnswer is one settled command.
type cdpAnswer struct {
	result json.RawMessage
	err    error
}

// Dial connects to a browser debugging endpoint: a `ws://`/`wss://` browser
// WebSocket or an `http(s)://host:port` endpoint whose `/json/version`
// advertises one.
func Dial(ctx context.Context, endpoint string) (*Conn, error) {
	wsURL, err := websocketURL(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	options := &websocket.DialOptions{HTTPHeader: http.Header{}}
	conn, response, err := websocket.Dial(ctx, wsURL, options)
	if err != nil {
		if response != nil {
			return nil, fmt.Errorf("browser debugging endpoint %s refused the connection: %s", endpoint, err)
		}
		return nil, fmt.Errorf("browser debugging endpoint %s refused the connection: %s", endpoint, err)
	}
	client := &Conn{ws: conn, pending: map[int64]chan cdpAnswer{}}
	go client.read()
	return client, nil
}

// websocketURL resolves one endpoint to its browser WebSocket URL.
func websocketURL(ctx context.Context, endpoint string) (string, error) {
	lower := strings.ToLower(endpoint)
	if strings.HasPrefix(lower, "ws://") || strings.HasPrefix(lower, "wss://") {
		return endpoint, nil
	}
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		return "", fmt.Errorf("browser endpoint must be a valid HTTP(S) or WS(S) URL without whitespace: %s", endpoint)
	}
	base := strings.TrimSuffix(endpoint, "/")
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/json/version", nil)
	if err != nil {
		return "", err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return "", fmt.Errorf("browser debugging endpoint %s is not reachable: %s", endpoint, err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return "", fmt.Errorf("browser debugging endpoint %s answered %d", endpoint, response.StatusCode)
	}
	var version struct {
		WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
	}
	if err := json.Unmarshal(body, &version); err != nil || version.WebSocketDebuggerURL == "" {
		// A plain HTTP endpoint may still advertise pages only; fall back to the
		// conventional browser WebSocket path.
		parsed, parseErr := url.Parse(base)
		if parseErr != nil {
			return "", parseErr
		}
		host := parsed.Host
		if host == "" {
			host = parsed.Path
		}
		if host == "" {
			return "", fmt.Errorf("browser debugging endpoint %s does not advertise a WebSocket URL", endpoint)
		}
		return "ws://" + host + "/devtools/browser", nil
	}
	return version.WebSocketDebuggerURL, nil
}

// read dispatches answers and events until the connection closes.
func (c *Conn) read() {
	for {
		_, data, err := c.ws.Read(context.Background())
		if err != nil {
			c.failAll(err)
			return
		}
		var frame struct {
			ID        *int64          `json:"id"`
			Method    string          `json:"method"`
			Params    json.RawMessage `json:"params"`
			Result    json.RawMessage `json:"result"`
			Error     *CDPError       `json:"error"`
			SessionID string          `json:"sessionId"`
		}
		if err := json.Unmarshal(data, &frame); err != nil {
			continue
		}
		if frame.ID != nil {
			c.mu.Lock()
			waiter := c.pending[*frame.ID]
			delete(c.pending, *frame.ID)
			c.mu.Unlock()
			if waiter == nil {
				continue
			}
			if frame.Error != nil {
				waiter <- cdpAnswer{err: frame.Error}
			} else {
				waiter <- cdpAnswer{result: frame.Result}
			}
			continue
		}
		if frame.Method == "" {
			continue
		}
		c.eventMu.Lock()
		handlers := append([]func(string, json.RawMessage, string){}, c.handlers...)
		c.eventMu.Unlock()
		for _, handler := range handlers {
			handler(frame.Method, frame.Params, frame.SessionID)
		}
	}
}

// failAll settles every pending command and future ones with err.
func (c *Conn) failAll(err error) {
	c.mu.Lock()
	if c.closed == nil {
		c.closed = err
	}
	pending := c.pending
	c.pending = map[int64]chan cdpAnswer{}
	c.mu.Unlock()
	for _, waiter := range pending {
		waiter <- cdpAnswer{err: fmt.Errorf("browser connection closed: %w", err)}
	}
}

// OnEvent observes protocol events.
func (c *Conn) OnEvent(handler func(method string, params json.RawMessage, sessionID string)) {
	c.eventMu.Lock()
	defer c.eventMu.Unlock()
	c.handlers = append(c.handlers, handler)
}

// Call runs one browser-level command.
func (c *Conn) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	return c.call(ctx, "", method, params)
}

// CallSession runs one command in a page session.
func (c *Conn) CallSession(ctx context.Context, sessionID, method string, params any) (json.RawMessage, error) {
	return c.call(ctx, sessionID, method, params)
}

// call sends one command and waits for its answer.
func (c *Conn) call(ctx context.Context, sessionID, method string, params any) (json.RawMessage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	c.mu.Lock()
	if c.closed != nil {
		err := c.closed
		c.mu.Unlock()
		return nil, fmt.Errorf("browser connection closed: %w", err)
	}
	c.nextID++
	id := c.nextID
	waiter := make(chan cdpAnswer, 1)
	c.pending[id] = waiter
	c.mu.Unlock()

	message := map[string]any{"id": id, "method": method}
	if params != nil {
		message["params"] = params
	}
	if sessionID != "" {
		message["sessionId"] = sessionID
	}
	encoded, err := json.Marshal(message)
	if err != nil {
		c.dropPending(id)
		return nil, err
	}
	c.writeMu.Lock()
	writeErr := c.ws.Write(ctx, websocket.MessageText, encoded)
	c.writeMu.Unlock()
	if writeErr != nil {
		c.dropPending(id)
		return nil, fmt.Errorf("browser connection write failed: %w", writeErr)
	}
	timer := time.NewTimer(DefaultCallTimeout)
	defer timer.Stop()
	select {
	case answer := <-waiter:
		if answer.err != nil {
			if cdp, ok := answer.err.(*CDPError); ok {
				cdp.Method = method
				return nil, cdp
			}
			return nil, answer.err
		}
		return answer.result, nil
	case <-ctx.Done():
		c.dropPending(id)
		return nil, context.Cause(ctx)
	case <-timer.C:
		c.dropPending(id)
		return nil, fmt.Errorf("CDP %s timed out after %s", method, DefaultCallTimeout)
	}
}

// dropPending forgets one unanswered command.
func (c *Conn) dropPending(id int64) {
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
}

// Close closes the connection.
func (c *Conn) Close() error {
	c.failAll(errors.New("closed"))
	return c.ws.Close(websocket.StatusNormalClosure, "closed")
}
