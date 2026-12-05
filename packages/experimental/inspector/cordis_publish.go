// Port of DSH packages/experimental/inspector/src/shared/cordis/publisher.ts and
// src/shared/cordis/observer.ts.
//
// Lifecycle-driven Cordis tree publication shared by the Host plugin face: one
// coalesced snapshot per Cordis mutation burst, retained as the source's state
// so a reconnect replays the latest tree.

package inspector

import (
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// CordisTreeTopic is the observation topic carrying the latest complete tree.
const CordisTreeTopic = "cordis/tree"

// PublishCordisTree observes one Cordis runtime and retains its latest source
// snapshot.
func PublishCordisTree(ctx cordis.Context, publisher StatePublisher, limits CordisTreeLimits) func() {
	return ObserveCordisTree(ctx, func(snapshot CordisTreeSnapshot) {
		_ = publisher.SetState(CordisTreeTopic, snapshot.Object(), NowMonotonicMs())
	}, limits)
}

// ObserveCordisTree observes one Cordis realm and publishes immutable tree
// replacements after each coalesced mutation.
//
// DSH schedules the publish on a microtask; Go has no shared event loop, so the
// first mutation of a burst takes the publication path immediately and later
// mutations of the same burst coalesce behind a running publication
// (PARITY 偏差: 交付时机, not tree content).
func ObserveCordisTree(ctx cordis.Context, listener func(CordisTreeSnapshot), limits CordisTreeLimits) func() {
	collector := NewCordisTreeCollector(RootContext(ctx), limits)
	var mutex sync.Mutex
	scheduled := false
	closed := false

	publish := func() {
		mutex.Lock()
		scheduled = false
		done := closed
		mutex.Unlock()
		if done {
			return
		}
		snapshot, err := collector.Snapshot()
		if err != nil {
			return
		}
		listener(snapshot)
	}

	schedule := func() {
		mutex.Lock()
		if scheduled || closed {
			mutex.Unlock()
			return
		}
		scheduled = true
		mutex.Unlock()
		publish()
	}

	pluginDisposer, pluginErr := ctx.OnInternalPlugin(func(*cordis.Fiber) { schedule() })
	statusDisposer, statusErr := ctx.OnInternalStatus(func(*cordis.Fiber, cordis.FiberState) { schedule() })
	schedule()
	return func() {
		mutex.Lock()
		if closed {
			mutex.Unlock()
			return
		}
		closed = true
		mutex.Unlock()
		if pluginErr == nil && pluginDisposer != nil {
			pluginDisposer.Dispose()
		}
		if statusErr == nil && statusDisposer != nil {
			statusDisposer.Dispose()
		}
		collector.Close()
	}
}

// RootContext walks from any context to the root of its tree, which is the Go
// spelling of DSH's `ctx[Context.root]`.
func RootContext(ctx cordis.Context) cordis.Context {
	current := ctx
	for step := 0; step < 1_024; step++ {
		fiber := current.Fiber()
		if fiber == nil {
			return current
		}
		parent, ok := fiber.Parent()
		if !ok {
			return current
		}
		current = parent
	}
	return current
}

// StateSnapshotValue is the snapshot as an Inspector JSON value.
func StateSnapshotValue(snapshot CordisTreeSnapshot) sessionformat.Value {
	return snapshot.Object()
}
