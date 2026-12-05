// Port of DSH packages/mcp/mcp-client/src/status.ts: connection status and
// cleanup results keyed by the owning Cordis Fiber, plus the tool registrar the
// supervisor publishes through.

package mcpclient

import (
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/tools"
)

// McpConnectionStatusHandle is a read-and-observe handle over one instance's
// status and the tools it registered.
type McpConnectionStatusHandle interface {
	// Current is the latest published status.
	Current() McpConnectionStatus
	// Closure is the latest generation's cleanup result.
	Closure() McpCloseResult
	// OnChange observes status transitions; the returned func removes the
	// observer.
	OnChange(callback func(McpConnectionStatus)) func()
	// Registers reports whether definition is one of this instance's live
	// registrations.
	Registers(definition *tools.ToolDefinition) bool
}

// McpToolRegistrar registers tool definitions on behalf of one instance and
// records them while they stay registered.
type McpToolRegistrar interface {
	// Register registers one definition through a context's tool registry and
	// returns the disposer that unregisters it.
	Register(owner cordis.Context, definition *tools.ToolDefinition) (func(), error)
}

// McpStatusCell is the writable status cell retained across supervisors on the
// same Fiber.
type McpStatusCell struct {
	mu         sync.Mutex
	value      McpConnectionStatus
	close      McpCloseResult
	listeners  map[*func(McpConnectionStatus)]bool
	warn       func(message string, err error)
	registered map[*tools.ToolDefinition]int
}

// NewMcpStatusCell builds a cell whose initial status is `connecting` with no
// attempt, as DSH's field initializer does.
func NewMcpStatusCell(warn func(message string, err error)) *McpStatusCell {
	return &McpStatusCell{
		value:      McpConnectionStatus{State: StateConnecting, Attempt: 0},
		close:      McpCloseResult{CloseConfirmed: true},
		listeners:  map[*func(McpConnectionStatus)]bool{},
		warn:       warn,
		registered: map[*tools.ToolDefinition]int{},
	}
}

// Registers implements McpConnectionStatusHandle.
func (c *McpStatusCell) Registers(definition *tools.ToolDefinition) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.registered[definition] > 0
}

// Register registers one definition through the context's tool registry and
// records it while it stays registered. The record shares the registration's
// effect, so disposing the context's fiber also ends it.
func (c *McpStatusCell) Register(owner cordis.Context, definition *tools.ToolDefinition) (func(), error) {
	service, ok := cordis.Get(owner, tools.Key)
	if !ok {
		return nil, NewMcpLocalError("mcp-client: the tools service is not available", CodeToolRegistrationFailed, nil)
	}
	disposer, err := service.Register(owner, definition)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.registered[definition]++
	c.mu.Unlock()
	return func() {
		c.mu.Lock()
		if c.registered[definition] <= 1 {
			delete(c.registered, definition)
		} else {
			c.registered[definition]--
		}
		c.mu.Unlock()
		if disposer != nil {
			disposer.Dispose()
		}
	}, nil
}

// Closure implements McpConnectionStatusHandle.
func (c *McpStatusCell) Closure() McpCloseResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.close
}

// Opened marks the next generation's closure as unconfirmed.
func (c *McpStatusCell) Opened() {
	c.mu.Lock()
	c.close = McpCloseResult{CloseConfirmed: false}
	c.mu.Unlock()
}

// RecordClosure records cleanup without publishing a status transition.
func (c *McpStatusCell) RecordClosure(result McpCloseResult) {
	c.mu.Lock()
	c.close = result
	c.mu.Unlock()
}

// Detach removes existing observers without discarding the readable status or
// cleanup result.
func (c *McpStatusCell) Detach() {
	c.mu.Lock()
	c.listeners = map[*func(McpConnectionStatus)]bool{}
	c.mu.Unlock()
}

// SetWarningSink associates observer diagnostics with the fiber's current
// supervisor.
func (c *McpStatusCell) SetWarningSink(warn func(message string, err error)) {
	c.mu.Lock()
	c.warn = warn
	c.mu.Unlock()
}

// Current implements McpConnectionStatusHandle.
func (c *McpStatusCell) Current() McpConnectionStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.value
}

// OnChange observes status transitions; callbacks run synchronously in publish
// order and a panicking callback is contained and logged.
func (c *McpStatusCell) OnChange(callback func(McpConnectionStatus)) func() {
	handle := &callback
	c.mu.Lock()
	c.listeners[handle] = true
	c.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			c.mu.Lock()
			delete(c.listeners, handle)
			c.mu.Unlock()
		})
	}
}

// Update publishes the next status and notifies observers.
func (c *McpStatusCell) Update(next McpConnectionStatus) {
	c.mu.Lock()
	c.value = next
	listeners := make([]*func(McpConnectionStatus), 0, len(c.listeners))
	for listener := range c.listeners {
		listeners = append(listeners, listener)
	}
	warn := c.warn
	c.mu.Unlock()
	for _, listener := range listeners {
		callback := *listener
		if err := runContained(func() { callback(next) }); err != nil && warn != nil {
			warn("an onChange status observer failed", err)
		}
	}
}

// runContained runs callback and turns a panic into an error.
func runContained(callback func()) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = NewMcpLocalError("contained observer failure", CodeRequestFailed, nil)
		}
	}()
	callback()
	return nil
}

// FiberKey identifies one Fiber inside one kernel tree: kernel fiber ids are
// per-registry, so the owning registry pointer is part of the key.
type FiberKey struct {
	Registry *cordis.Registry
	ID       uint64
}

// KeyOfContext names the Fiber owning ctx.
func KeyOfContext(ctx cordis.Context) FiberKey {
	registry := ctx.Registry()
	var id uint64
	if registry != nil {
		id = ctx.FiberID()
	}
	return FiberKey{Registry: registry, ID: id}
}

// cellsByFiber holds one cell per owning Fiber; the cell survives reloads and
// stays readable after final disposal.
var cellsByFiber sync.Map // map[FiberKey]*McpStatusCell

// RegisterStatusCell creates or reuses a Fiber's status cell without
// discarding prior cleanup results.
func RegisterStatusCell(ctx cordis.Context, warn func(message string, err error)) *McpStatusCell {
	key := KeyOfContext(ctx)
	if existing, ok := cellsByFiber.Load(key); ok {
		cell := existing.(*McpStatusCell)
		cell.SetWarningSink(warn)
		return cell
	}
	cell := NewMcpStatusCell(warn)
	actual, _ := cellsByFiber.LoadOrStore(key, cell)
	return actual.(*McpStatusCell)
}

// ConnectionStatusIn looks up the cell one Fiber's context registered.
func ConnectionStatusIn(ctx cordis.Context) (McpConnectionStatusHandle, bool) {
	if existing, ok := cellsByFiber.Load(KeyOfContext(ctx)); ok {
		return existing.(*McpStatusCell), true
	}
	return nil, false
}
