// Go glue for DSH packages/core/session/src/index.ts: the `sessions` service
// plugin, its lifecycle event names and typed listener helpers, and the
// `session` typert lookup.

package session

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/scope"
)

// ServiceName is the Cordis service name of the store (`ctx.sessions`).
const ServiceName = "sessions"

// Key is the `sessions` service.
var Key = cordis.NewServiceKey[*SessionStore](ServiceName)

// Lifecycle events (DSH `declare module '@deepseek-ai/cordis' { interface
// Events }`). Every dispatch carries the store's scope carrier as its first
// argument (dsh-scope); use the On* helpers, which filter by scope and strip
// it.
const (
	// EventSessionCreated is the read-only creation announcement (bail
	// dispatch: a listener returning an error vetoes creation). Args after
	// the carrier: [*Session].
	EventSessionCreated = "session/created"
	// EventSessionDisposed is emitted once when an announced session leaves
	// the store. Args: [*Session].
	EventSessionDisposed = "session/disposed"
	// EventSessionEvent is the post-commit append feed. Args: [*Session, SessionEvent].
	EventSessionEvent = "session/event"
	// EventSessionFlush is the awaited parallel durability checkpoint,
	// dispatched only by SessionStore.Flush. Args: [*Session, *FlushCall].
	EventSessionFlush = "session/flush"
)

// OnCreated registers a `session/created` listener owned by ctx's fiber. A
// returned error vetoes creation synchronously (DSH: a synchronous throw).
func OnCreated(ctx cordis.Context, listener func(session *Session) error) (*cordis.Disposer, error) {
	return scope.On(ctx, EventSessionCreated, func(args []cordis.Value) cordis.EventResult {
		session, ok := argSession(args, 0)
		if !ok {
			return cordis.Continue()
		}
		if err := listener(session); err != nil {
			return cordis.Bail(err)
		}
		return cordis.Continue()
	})
}

// OnDisposed registers a `session/disposed` listener; failures are contained.
func OnDisposed(ctx cordis.Context, listener func(session *Session)) (*cordis.Disposer, error) {
	return scope.On(ctx, EventSessionDisposed, func(args []cordis.Value) cordis.EventResult {
		if session, ok := argSession(args, 0); ok {
			listener(session)
		}
		return cordis.Continue()
	})
}

// OnEvent registers a `session/event` listener: the post-commit,
// fire-and-forget append feed. Session.CurrentBatchPublication identifies the
// member being delivered during a batch.
func OnEvent(ctx cordis.Context, listener func(session *Session, event SessionEvent)) (*cordis.Disposer, error) {
	return scope.On(ctx, EventSessionEvent, func(args []cordis.Value) cordis.EventResult {
		session, ok := argSession(args, 0)
		if !ok || len(args) < 2 {
			return cordis.Continue()
		}
		if event, ok := args[1].(SessionEvent); ok {
			listener(session, event)
		}
		return cordis.Continue()
	})
}

// OnFlush registers a `session/flush` durability listener. Participating
// listeners run in parallel; SessionStore.Flush waits for all of them.
func OnFlush(ctx cordis.Context, listener func(c context.Context, session *Session) error) (*cordis.Disposer, error) {
	order := flushOrder.Add(1)
	return scope.On(ctx, EventSessionFlush, func(args []cordis.Value) cordis.EventResult {
		session, ok := argSession(args, 0)
		if !ok || len(args) < 2 {
			return cordis.Continue()
		}
		if call, ok := args[1].(*FlushCall); ok {
			call.participate(order, func(c context.Context) error { return listener(c, session) })
		}
		return cordis.Continue()
	})
}

func argSession(args []cordis.Value, index int) (*Session, bool) {
	if len(args) <= index {
		return nil, false
	}
	session, ok := args[index].(*Session)
	return session, ok && session != nil
}

var flushOrder atomic.Uint64

// FlushCall collects the participants of one `session/flush` dispatch.
type FlushCall struct {
	mu           sync.Mutex
	participants []flushParticipant
}

type flushParticipant struct {
	order uint64
	run   func(context.Context) error
}

func (f *FlushCall) participate(order uint64, run func(context.Context) error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.participants = append(f.participants, flushParticipant{order: order, run: run})
}

// run executes every participant in parallel and returns the first
// registered failure after all settle.
func (f *FlushCall) run(c context.Context) (bool, error) {
	f.mu.Lock()
	participants := slices.Clone(f.participants)
	f.mu.Unlock()
	if c == nil {
		c = context.Background()
	}
	slices.SortStableFunc(participants, func(a, b flushParticipant) int {
		switch {
		case a.order < b.order:
			return -1
		case a.order > b.order:
			return 1
		}
		return 0
	})
	errs := make([]error, len(participants))
	var wg sync.WaitGroup
	for i, participant := range participants {
		wg.Go(func() {
			defer func() {
				if r := recover(); r != nil {
					errs[i] = fmt.Errorf("%v", r)
				}
			}()
			errs[i] = participant.run(c)
		})
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return len(participants) > 0, err
		}
	}
	return len(participants) > 0, nil
}

// SessionLookup is the `session` typert lookup: a Session addressed on the
// wire by `sessionId` (DSH TypertLookupMap `session`).
var SessionLookup = gateway.LookupDefinition{
	Key:            "session",
	Parameter:      "session",
	Wire:           "sessionId",
	HostTypeSymbol: "@deepseek-ai/dsh-session#Session",
	WireTypeSymbol: "@deepseek-ai/dsh-session/types#SessionId",
}

func init() {
	if err := gateway.DeclareLookup(SessionLookup); err != nil {
		panic(err)
	}
}

// Plugin is the `sessions` service plugin (DSH default-exports SessionStore).
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return ServiceName }

// Activate implements cordis.Plugin.
func (Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	store := NewSessionStore(ctx)
	if _, err := ctx.Provide(Key, store); err != nil {
		return err
	}
	_, err := ctx.Inject([]string{"typert"}, func(typeCtx cordis.Context) error {
		_, err := gateway.RegisterLookup(typeCtx, gateway.LookupProvider{
			Key:      SessionLookup.Key,
			Resource: "session",
			Resolve: func(_ context.Context, identity any) (any, error) {
				id, ok := wireString(identity)
				if !ok {
					return nil, nil
				}
				session, ok := store.Get(SessionID(id))
				if !ok {
					return nil, nil
				}
				return session, nil
			},
		})
		return err
	})
	return err
}

// goroutineID returns the calling goroutine's id (reentrancy detection only;
// see the kernel's runtime_goid.go for the rationale).
func goroutineID() uint64 {
	var buf [64]byte
	n := runtime.Stack(buf[:], false)
	fields := bytes.Fields(buf[:n])
	if len(fields) < 2 {
		return 0
	}
	id, err := strconv.ParseUint(string(fields[1]), 10, 64)
	if err != nil {
		return 0
	}
	return id
}

// wireString reads a lookup identity: a string, or its raw JSON form.
func wireString(identity any) (string, bool) {
	switch v := identity.(type) {
	case string:
		return v, true
	case SessionID:
		return string(v), true
	case json.RawMessage:
		var id string
		if json.Unmarshal(v, &id) == nil {
			return id, true
		}
	}
	return "", false
}
