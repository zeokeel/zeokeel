// Service-lifecycle fixtures for the Schedule port.
//
// DSH expresses "the provider appears/disappears at runtime" by loading a
// plugin row whose `apply` calls `ctx.provide('sessionController', …)`, and
// "the Schedule service mounts/unmounts" by disposing the plugin fiber the
// harness returned. Go's service keys are typed and its services are plain
// pointers, so the same two rows are expressed as Cordis plugins:
//
//   - testControllerRow provides the Session activation provider under the
//     production service name (its `ctx.provide` is a sync effect of the row,
//     exactly like DSH's `apply`), and
//   - testScheduleRow activates the real Schedule service on the row's fiber,
//     so disposing the fiber unloads the service and its effects while the
//     rest of the Host keeps running (DSH `ctx.plugin(ScheduleService)`).

package schedule

import (
	"testing"
	stdtime "time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	sessioncontroller "github.com/zeokeel/zeokeel/packages/api/session-controller"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/workspace/workspace"
)

// testControllerKey registers the fixture provider under the production
// service name: the kernel stores services by name, so the Schedule service's
// `GetNamed("sessionController")` sees this value (DSH's fixture calls
// `ctx.provide('sessionController', …)`).
var testControllerKey = cordis.NewServiceKey[sessionController](sessioncontroller.ServiceName)

// testControllerRow is one mounted Session activation provider.
type testControllerRow struct {
	controller sessionController
	// onDispose observes the provider unloading (DSH's fixture records that the
	// borrowed provider was closed).
	onDispose func()
}

// Name implements cordis.Plugin.
func (testControllerRow) Name() string { return "test-session-controller" }

// Activate implements cordis.Plugin.
func (p testControllerRow) Activate(ctx cordis.Context, _ cordis.Value) error {
	if _, err := ctx.Provide(testControllerKey, p.controller); err != nil {
		return err
	}
	if p.onDispose != nil {
		if _, err := ctx.Effect(func() cordis.Effect {
			return cordis.Effect{cordis.CleanupOf(p.onDispose)}
		}); err != nil {
			return err
		}
	}
	return nil
}

// testScheduleRow is one mounted Schedule service.
type testScheduleRow struct {
	options ActivateOptions
}

// Name implements cordis.Plugin.
func (testScheduleRow) Name() string { return "test-schedule" }

// Activate implements cordis.Plugin.
func (p testScheduleRow) Activate(ctx cordis.Context, _ cordis.Value) error {
	return ActivateWith(ctx, p.options)
}

// bootLifecycle mounts the harness with the Schedule service as its own plugin
// fiber (DSH `harness()` then `test.fiber.dispose()`).
func bootLifecycle(t *testing.T, root string, config *Config, seeded []ScheduleTask, withController bool) *scheduleHarness {
	t.Helper()
	h, err := tryBootLifecycle(t, root, config, seeded, withController, nil)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// tryBootLifecycle mounts the service as a fence of its own plugin fiber.
func tryBootLifecycle(t *testing.T, root string, config *Config, seeded []ScheduleTask, withController bool, hooks *gateHooks) (*scheduleHarness, error) {
	t.Helper()
	return tryBootWith(t, bootOptions{
		root: root, config: config, seeded: seeded, withController: withController,
		hooks: hooks, asRow: true,
	})
}

// tryBootExtra mounts the service with a case hook between the standard
// services and Schedule activation (DSH `beforeService`).
func tryBootExtra(t *testing.T, root string, seeded []ScheduleTask, withController bool,
	extra func(*scheduleHarness, cordis.Context) error) (*scheduleHarness, error) {
	t.Helper()
	return tryBootWith(t, bootOptions{
		root: root, seeded: seeded, withController: withController, asRow: true, extra: extra,
	})
}

// disposeService unloads the Schedule service fiber (DSH `test.fiber.dispose()`).
func (h *scheduleHarness) disposeService(t *testing.T) {
	t.Helper()
	fiber := h.fiber
	if fiber == nil {
		t.Fatal("the harness did not mount the service as a row")
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
}

// mountController loads the fixture Session activation provider (DSH
// `ctx.plugin({ apply(ctx) { ctx.provide('sessionController', …) } })`).
func (h *scheduleHarness) mountController(t *testing.T) *cordis.Fiber {
	t.Helper()
	return h.mountControllerWith(t, nil)
}

// mountControllerWith loads the provider row with an unload observer.
func (h *scheduleHarness) mountControllerWith(t *testing.T, onDispose func()) *cordis.Fiber {
	t.Helper()
	fiber, err := h.ctx.Plugin(testControllerRow{controller: h.controller, onDispose: onDispose}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return fiber
}

// remountService loads a fresh Schedule service row after a previous one was
// disposed (DSH `ctx.plugin(ScheduleService)`).
func (h *scheduleHarness) remountService(t *testing.T, config *Config) {
	t.Helper()
	resolved := Config{}
	if config != nil {
		resolved = *config
	}
	fiber, err := h.ctx.Plugin(testScheduleRow{options: ActivateOptions{Clock: h.clock, Config: resolved}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	h.fiber = fiber
	service, ok := cordis.Get(h.ctx, Key)
	if !ok || service == nil {
		t.Fatal("remounted service is not provided")
	}
	h.service = service
}

// hasController reports whether the named provider is currently visible.
func (h *scheduleHarness) hasController() bool {
	_, ok := h.ctx.GetNamed(sessioncontroller.ServiceName)
	return ok
}

// runtimeOf returns the live delivery runtime.
func (h *scheduleHarness) runtimeOf(t *testing.T) *ScheduleRuntime {
	t.Helper()
	runtime := h.service.currentRuntime()
	if runtime == nil {
		t.Fatal("the Schedule runtime did not start")
	}
	return runtime
}

// drain settles the runtime's time source (the Go spelling of DSH's
// `advanceTimersByTimeAsync` tail).
func (h *scheduleHarness) drain(t *testing.T) {
	t.Helper()
	deadline := stdtime.Now().Add(5 * stdtime.Second)
	stableSince := stdtime.Now()
	for stdtime.Now().Before(deadline) {
		if h.runtimeOf(t).time.idleTimer() {
			if stdtime.Since(stableSince) >= 25*stdtime.Millisecond {
				return
			}
		} else {
			stableSince = stdtime.Now()
		}
		stdtime.Sleep(stdtime.Millisecond)
	}
	t.Fatalf("the Schedule runtime did not settle; warnings=%+v", h.warnings())
}

// advance moves the fake clock and settles the runtime.
func (h *scheduleHarness) advance(t *testing.T, milliseconds int64) {
	t.Helper()
	h.clock.Advance(t, milliseconds)
	h.drain(t)
}

// settle lets an in-flight dispatch finish before a negative assertion.
func (h *scheduleHarness) settle() { stdtime.Sleep(40 * stdtime.Millisecond) }

// archiveSession archives one Session with stopActivity, dispatching the real
// `workspace/session-stop` parallel event (DSH
// `ctx.parallel('workspace/session-stop', …)` through the registry).
func (h *scheduleHarness) archiveSession(t *testing.T, id string) error {
	t.Helper()
	registry, ok := cordis.Get(h.ctx, workspace.Key)
	if !ok || registry == nil {
		t.Fatal("workspace registry missing")
	}
	return registry.ArchiveSession(session.SessionID(id), workspace.ArchiveSessionOptions{StopActivity: true})
}
