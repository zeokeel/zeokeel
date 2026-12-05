// Port of DSH packages/mcp/mcp-client/src/generation.ts: one transport
// lifetime, including pending work and confirmed closure.

package mcpclient

import (
	"context"
	"errors"
	"sync"
	"time"
)

// McpGeneration tracks actual work separately from its interruptible callers.
type McpGeneration struct {
	// Client is the generation's MCP client.
	Client *Client
	// Ctx is the cancellation shared by the transport and all owned work.
	Ctx    context.Context
	cancel context.CancelFunc

	closeTimeoutMs float64
	diagnostic     func(error) string

	mu        sync.Mutex
	transport Transport
	started   bool
	observed  bool
	closedCh  chan struct{}
	closing   bool
	closeOnce sync.Once
	result    *McpCloseResult
	done      chan struct{}

	// pendingMu/pendingCond count the work this generation owns. A sync.WaitGroup
	// cannot be used: Close waits for the count from another goroutine while the
	// connect path may still register work (Add after Wait started, or after the
	// counter reached zero), which is a documented misuse and a data race.
	// Close therefore waits for "the counter reached zero" under its own lock,
	// which tolerates work registered concurrently with the wait.
	pendingMu   sync.Mutex
	pendingCond *sync.Cond
	pending     int
}

// NewMcpGeneration builds one generation with its own cancellation.
func NewMcpGeneration(client *Client, parent context.Context, closeTimeoutMs float64, diagnostic func(error) string) *McpGeneration {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	if diagnostic == nil {
		diagnostic = DescribeError
	}
	generation := &McpGeneration{Client: client, Ctx: ctx, cancel: cancel, closeTimeoutMs: closeTimeoutMs,
		diagnostic: diagnostic, closedCh: make(chan struct{}), done: make(chan struct{})}
	generation.pendingCond = sync.NewCond(&generation.pendingMu)
	return generation
}

// Connect performs the transport connection within the caller's remaining
// startup budget.
func (g *McpGeneration) Connect(config Config, timeoutMs *float64) error {
	if err := g.Ctx.Err(); err != nil {
		return err
	}
	transport, err := createTransport(config, g.fetchFor(config))
	if err != nil {
		return err
	}
	g.mu.Lock()
	g.transport = transport
	g.started = true
	g.mu.Unlock()
	client := g.Client
	client.PrependOnClose(func() {
		g.mu.Lock()
		g.observed = true
		g.mu.Unlock()
		g.closeOnce.Do(func() { close(g.closedCh) })
	})
	connectCtx := g.Ctx
	var cancel context.CancelFunc
	if timeoutMs != nil {
		connectCtx, cancel = context.WithTimeout(g.Ctx, durationFromMs(*timeoutMs))
		defer cancel()
	}
	err = g.runErr(connectCtx, func(ctx context.Context) error {
		return client.Connect(ctx, transport)
	})
	if err != nil {
		if g.Ctx.Err() != nil {
			return g.Ctx.Err()
		}
		return err
	}
	return g.AssertOpen()
}

// fetchFor binds the generation lifetime (and, for OAuth, the grant) into the
// HTTP transport's requests.
//
// The combined cancellation lives until the response body is closed, not until
// defaultFetch returns: a response body is streamed and is read by the caller
// after this function returns, and releasing the request context would abort
// that read ("context canceled" instead of the answer).
func (g *McpGeneration) fetchFor(config Config) FetchFunc {
	return func(ctx context.Context, request *httpRequest) (*httpResponse, error) {
		combined, cancel := combineContexts(g.Ctx, ctx)
		response, err := defaultFetch(combined, request)
		if err != nil {
			cancel()
			return nil, err
		}
		if response == nil || response.Body == nil {
			cancel()
			return response, nil
		}
		response.Body = &cancelOnClose{ReadCloser: response.Body, cancel: cancel}
		return response, nil
	}
}

// combineContexts cancels when either parent cancels.
func combineContexts(left, right context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(right)
	go func() {
		select {
		case <-left.Done():
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}

// AssertOpen rejects when this generation was cancelled or its transport
// reported closure.
func (g *McpGeneration) AssertOpen() error {
	if err := g.Ctx.Err(); err != nil {
		return err
	}
	g.mu.Lock()
	observed := g.observed
	g.mu.Unlock()
	if observed {
		return NewMcpLocalError("MCP transport closed", CodeConnectionClosed, nil)
	}
	return nil
}

// Run tracks work through settlement, even when its caller times out or is
// cancelled.
func (g *McpGeneration) Run(operation func(ctx context.Context) error, timeoutMs *float64) error {
	return g.runErr(g.Ctx, operation, timeoutMs)
}

func (g *McpGeneration) runErr(ctx context.Context, operation func(ctx context.Context) error, timeoutMs ...*float64) error {
	runCtx := ctx
	var cancel context.CancelFunc
	if len(timeoutMs) > 0 && timeoutMs[0] != nil {
		runCtx, cancel = context.WithTimeout(ctx, durationFromMs(*timeoutMs[0]))
		defer cancel()
	}
	g.trackPending(1)
	done := make(chan error, 1)
	go func() {
		defer g.trackPending(-1)
		done <- operation(runCtx)
	}()
	select {
	case err := <-done:
		if err != nil && errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			return &RequestTimeoutError{Message: "MCP operation timed out"}
		}
		return err
	case <-ctx.Done():
		// Wait for the work to settle so close() can account for it.
		go func() { <-done }()
		if g.Ctx.Err() != nil {
			return g.Ctx.Err()
		}
		return ctx.Err()
	}
}

// RunValue is Run with a result.
func RunValue[T any](g *McpGeneration, operation func(ctx context.Context) (T, error), timeoutMs *float64) (T, error) {
	var out T
	err := g.Run(func(ctx context.Context) error {
		value, err := operation(ctx)
		if err == nil {
			out = value
		}
		return err
	}, timeoutMs)
	return out, err
}

// trackPending registers (positive) or settles (negative) one unit of owned
// work and wakes a waiter on the last delivery.
func (g *McpGeneration) trackPending(delta int) {
	g.pendingMu.Lock()
	g.pending += delta
	if g.pending == 0 {
		g.pendingCond.Broadcast()
	}
	g.pendingMu.Unlock()
}

// waitPending blocks until every unit of work registered so far has settled.
// Work registered while waiting keeps the wait going, which is what accounting
// for the generation's own work means.
func (g *McpGeneration) waitPending() {
	g.pendingMu.Lock()
	for g.pending > 0 {
		g.pendingCond.Wait()
	}
	g.pendingMu.Unlock()
}

// Close cancels callers, closes the transport, and awaits owned work within
// the cleanup budget.
func (g *McpGeneration) Close(reason error) McpCloseResult {
	g.mu.Lock()
	if g.result != nil {
		result := *g.result
		g.mu.Unlock()
		return result
	}
	if g.closing {
		done := g.done
		g.mu.Unlock()
		<-done
		g.mu.Lock()
		result := *g.result
		g.mu.Unlock()
		return result
	}
	g.closing = true
	transport := g.transport
	started := g.started
	g.mu.Unlock()

	if reason == nil {
		reason = NewMcpLocalError("MCP connection closed", CodeConnectionClosed, nil)
	}
	g.cancel()
	var cleanupError string
	closeConfirmed := true
	work := func() {
		if transport != nil {
			if err := transport.Close(); err != nil {
				cleanupError = g.diagnostic(err)
				closeConfirmed = false
			}
		}
		g.waitPending()
	}
	_ = started
	result := McpCloseResult{CloseConfirmed: closeConfirmed}
	finished := make(chan struct{})
	go func() {
		work()
		close(finished)
	}()
	select {
	case <-finished:
		if cleanupError != "" {
			result.CleanupError = cleanupError
		}
	case <-time.After(durationFromMs(g.closeTimeoutMs)):
		result.CloseConfirmed = false
		if cleanupError != "" {
			result.CleanupError = cleanupError
		} else {
			result.CleanupError = g.diagnostic(NewMcpLocalError("MCP cleanup did not settle", CodeTimeout, nil))
		}
	}
	g.mu.Lock()
	g.result = &result
	g.mu.Unlock()
	close(g.done)
	return result
}

// Transport returns the generation's transport, or nil.
func (g *McpGeneration) Transport() Transport {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.transport
}
