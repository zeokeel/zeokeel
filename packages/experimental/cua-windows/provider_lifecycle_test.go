// Port of DSH packages/experimental/cua-windows/tests/provider-lifecycle.spec.ts:
// provider preparation must finish before installation and join
// cancellation on unload. DSH replaces the host, preparation, runtime and
// installCua modules with `vi.mock`; Go replaces the same seams (index.go).

package cuawindows

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/experimental/cua"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// fakeNativeRuntime records the runtime the provider constructs.
type fakeNativeRuntime struct {
	mu       sync.Mutex
	connects []WindowsClientConfig
	channel  cua.NativeChannel
	disposes int
}

func (r *fakeNativeRuntime) ConnectWindows(config WindowsClientConfig) (cua.NativeChannel, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.connects = append(r.connects, config)
	return r.channel, nil
}

func (r *fakeNativeRuntime) Dispose() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.disposes++
	return nil
}

// constructed is one newRuntime call.
type constructed struct {
	owner          Spawner
	pollIntervalMs float64
	launchWaitMs   float64
	transport      WindowsTransport
}

// lifecycleMocks is DSH's hoisted `native` mock set.
type lifecycleMocks struct {
	mu           sync.Mutex
	host         WindowsHost
	prepare      func(NativeBuildSpec) (string, error)
	prepares     []NativeBuildSpec
	wsl          func(WSLPreparation) (WSLResult, error)
	wsls         int
	retain       func(string, string, context.Context) (string, error)
	architecture int
	installs     []cua.CuaBackend
	construct    []constructed
	runtime      *fakeNativeRuntime
}

func (m *lifecycleMocks) prepared() []NativeBuildSpec {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]NativeBuildSpec(nil), m.prepares...)
}

func (m *lifecycleMocks) installed() []cua.CuaBackend {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]cua.CuaBackend(nil), m.installs...)
}

// mockLifecycle installs the mocks for one test (DSH beforeEach).
func mockLifecycle(t *testing.T) *lifecycleMocks {
	t.Helper()
	m := &lifecycleMocks{host: HostWindows, runtime: &fakeNativeRuntime{}}
	preparedHelper, _ := filepath.Abs("prepared-helper")
	m.prepare = func(NativeBuildSpec) (string, error) { return preparedHelper, nil }
	saved := []any{resolveHost, prepareWSL, retainWSLHelper, prepareNative, hostArchitecture, packageRoot, newRuntime, installCua}
	t.Cleanup(func() {
		resolveHost = saved[0].(func() (WindowsHost, error))
		prepareWSL = saved[1].(func(WSLPreparation) (WSLResult, error))
		retainWSLHelper = saved[2].(func(string, string, context.Context) (string, error))
		prepareNative = saved[3].(func(NativeBuildSpec) (string, error))
		hostArchitecture = saved[4].(func() (NativeArchitecture, error))
		packageRoot = saved[5].(func() (string, error))
		newRuntime = saved[6].(func(Spawner, float64, float64, WindowsTransport) nativeRuntime)
		installCua = saved[7].(func(cordis.Context, cua.CuaConfig, cua.CuaBackend) error)
	})
	resolveHost = func() (WindowsHost, error) {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.host, nil
	}
	prepareWSL = func(spec WSLPreparation) (WSLResult, error) {
		m.mu.Lock()
		m.wsls++
		wsl := m.wsl
		m.mu.Unlock()
		return wsl(spec)
	}
	retainWSLHelper = func(path, cache string, signal context.Context) (string, error) { return m.retain(path, cache, signal) }
	prepareNative = func(spec NativeBuildSpec) (string, error) {
		m.mu.Lock()
		m.prepares = append(m.prepares, spec)
		prepare := m.prepare
		m.mu.Unlock()
		return prepare(spec)
	}
	hostArchitecture = func() (NativeArchitecture, error) {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.architecture++
		return ArchX64, nil
	}
	packageRoot = func() (string, error) { return filepath.Abs("package-root") }
	newRuntime = func(owner Spawner, poll, wait float64, transport WindowsTransport) nativeRuntime {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.construct = append(m.construct, constructed{owner, poll, wait, transport})
		return m.runtime
	}
	installCua = func(_ cordis.Context, _ cua.CuaConfig, backend cua.CuaBackend) error {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.installs = append(m.installs, backend)
		return nil
	}
	return m
}

// ownerPlugin hands its context to the test (DSH `new Context()`).
type ownerPlugin struct{ ctx chan cordis.Context }

func (ownerPlugin) Name() string { return "cua-windows-test-owner" }

func (p ownerPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	p.ctx <- ctx
	return nil
}

// owner is a disposable provider context with a subprocess service.
type owner struct {
	ctx     cordis.Context
	fiber   *cordis.Fiber
	service subprocess.Runtime
}

func newOwner(t *testing.T) *owner {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	service := &fakeRuntime{spawn: func(subprocess.SpawnSpec) (subprocess.Handle, error) {
		return nil, errors.New("unexpected spawn")
	}}
	if _, err := cordis.Provide[subprocess.Runtime](root, subprocess.Key, service); err != nil {
		t.Fatal(err)
	}
	plugin := ownerPlugin{ctx: make(chan cordis.Context, 1)}
	fiber, err := root.Plugin(plugin, nil)
	if err != nil {
		t.Fatal(err)
	}
	return &owner{ctx: <-plugin.ctx, fiber: fiber, service: service}
}

// activate runs the provider's Activate in the owner context.
func (o *owner) activate(config map[string]any) error {
	return (&Plugin{}).Activate(o.ctx, config)
}

func TestRejectsRelativeOverridesBeforeInstallingANativeProvider(t *testing.T) {
	m := mockLifecycle(t)
	err := newOwner(t).activate(map[string]any{"helperPath": "relative.exe"})
	if err == nil || !strings.Contains(err.Error(), "must be absolute") {
		t.Fatalf("err = %v", err)
	}
	if len(m.installed()) != 0 {
		t.Fatal("installCua was called")
	}
}

func TestProvidesTheHostRuntimeCleanupToCUAWhenUsingAnAbsoluteHelperOverride(t *testing.T) {
	m := mockLifecycle(t)
	o := newOwner(t)
	helperPath, _ := filepath.Abs("fixture.exe")
	if err := o.activate(map[string]any{"helperPath": helperPath, "pollIntervalMs": 13.0, "maxDiffNotifications": 7.0}); err != nil {
		t.Fatal(err)
	}
	if len(m.prepared()) != 0 {
		t.Fatal("the helper was prepared")
	}
	if !reflect.DeepEqual(m.construct, []constructed{{o.service, 13, 60000, TransportPipe}}) {
		t.Fatalf("runtime = %+v", m.construct)
	}
	backend := m.installed()[0]
	if backend.HelperPath != helperPath || m.architecture != 0 {
		t.Fatalf("helper = %q, architecture calls %d", backend.HelperPath, m.architecture)
	}
	if backend.GetGuidance("raw") != GUIDANCE || backend.GetGuidance("standalone") != GUIDANCE {
		t.Fatal("guidance differs")
	}
	if got := backend.PermissionParameters("requestPermission", "accessibility", "en"); !reflect.DeepEqual(got, map[string]any{"permission": "accessibility"}) {
		t.Fatalf("permission parameters = %v", got)
	}
	capabilities := backend.Capabilities
	if capabilities.Platform != "windows" || capabilities.AppLevelAccessibility || !slices.Equal(capabilities.Keyboard, []string{"window"}) {
		t.Fatalf("capabilities = %+v", capabilities)
	}
	for _, method := range []string{"getActionSchema", "sendKeyEvent", "toggleMouse", "findApps", "launchApp"} {
		if !slices.Contains(capabilities.Methods, method) {
			t.Fatalf("methods lack %s", method)
		}
	}
	if !backend.HeldInputState {
		t.Fatal("held input state is off")
	}
	if !strings.Contains(GUIDANCE, "Key and mouse holds use desktop input.") {
		t.Fatal("guidance lacks the hold note")
	}
	channel := &fakeChannel{}
	m.runtime.channel = channel
	defaults, err := ParseConfig(map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	options := cua.NativeClientConfig{HelperPath: backend.HelperPath, Cwd: "/", TimeoutMs: defaults.TimeoutMs,
		ConnectTimeoutMs: defaults.ConnectTimeoutMs, GraceMs: defaults.GraceMs}
	got, err := backend.CreateChannel(o.ctx, options)
	if err != nil || got != channel {
		t.Fatalf("channel = %v, %v", got, err)
	}
	if len(m.runtime.connects) != 1 || m.runtime.connects[0].NativeClientConfig != options ||
		m.runtime.connects[0].MaxDiffNotifications == nil || *m.runtime.connects[0].MaxDiffNotifications != 7 {
		t.Fatalf("connect = %+v", m.runtime.connects)
	}
	if err := backend.DisposeNative(); err != nil || m.runtime.disposes != 1 {
		t.Fatalf("dispose = %v (%d)", err, m.runtime.disposes)
	}
}

func TestPreparesBeforeInstallationAndAbortsTheCompletedPreparationScopeOnUnload(t *testing.T) {
	m := mockLifecycle(t)
	o := newOwner(t)
	release := make(chan string)
	m.prepare = func(NativeBuildSpec) (string, error) { return <-release, nil }
	pending := async(func() error { return o.activate(map[string]any{"buildTimeoutMs": 90000.0, "graceMs": 250.0}) })
	eventually(t, "preparation", func() bool { return len(m.prepared()) == 1 })
	spec := m.prepared()[0]
	if spec.Subprocess != o.service || spec.TimeoutMs != 90000 || spec.GraceMs != 250 {
		t.Fatalf("spec = %+v", spec)
	}
	if len(m.installed()) != 0 {
		t.Fatal("installed before preparation")
	}
	compiled, _ := filepath.Abs("compiled.exe")
	release <- compiled
	if err := await(t, "activation", pending); err != nil {
		t.Fatal(err)
	}
	if m.installed()[0].HelperPath != compiled {
		t.Fatalf("helper = %q", m.installed()[0].HelperPath)
	}
	if spec.Signal.Err() != nil {
		t.Fatal("the preparation scope was aborted before unload")
	}
	if err := o.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if spec.Signal.Err() == nil {
		t.Fatal("the preparation scope survived unload")
	}
}

func TestReportsAMissingHelperWithoutInstallingToolRegistrations(t *testing.T) {
	m := mockLifecycle(t)
	m.prepare = func(NativeBuildSpec) (string, error) { return "", errors.New("helper unavailable") }
	o := newOwner(t)
	if err := o.activate(map[string]any{}); err == nil || !strings.Contains(err.Error(), "helper unavailable") {
		t.Fatalf("err = %v", err)
	}
	_ = o.fiber.Dispose()
	if len(m.installed()) != 0 {
		t.Fatal("installCua was called")
	}
}

func TestJoinsCanceledPreparationAndRejectsItsLateSuccess(t *testing.T) {
	m := mockLifecycle(t)
	o := newOwner(t)
	release := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	late, _ := filepath.Abs("late.exe")
	m.prepare = func(NativeBuildSpec) (string, error) {
		<-release
		return late, nil
	}
	starting := async(func() error { return o.activate(map[string]any{}) })
	eventually(t, "preparation", func() bool { return len(m.prepared()) == 1 })
	signal := m.prepared()[0].Signal
	closing := async(o.fiber.Dispose)
	select {
	case <-signal.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("preparation was not aborted")
	}
	select {
	case <-closing:
		t.Fatal("unload did not join preparation")
	case <-time.After(20 * time.Millisecond):
	}
	once.Do(func() { close(release) })
	if err := await(t, "activation", starting); err == nil {
		t.Fatal("the late preparation was accepted")
	}
	await(t, "unload", closing)
	if len(m.installed()) != 0 {
		t.Fatal("installCua was called")
	}
}

func TestPreparesTheWindowsArchitectureAndStdioTransportForWSL(t *testing.T) {
	m := mockLifecycle(t)
	m.host = HostWSL
	m.wsl = func(WSLPreparation) (WSLResult, error) {
		return WSLResult{Architecture: ArchArm64, CacheDirectory: "/mnt/c/cache"}, nil
	}
	m.retain = func(string, string, context.Context) (string, error) { return "/mnt/c/cache/helper.exe", nil }
	o := newOwner(t)
	if err := o.activate(map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if m.prepared()[0].Architecture != ArchArm64 || m.architecture != 0 {
		t.Fatalf("architecture = %v (%d host calls)", m.prepared()[0].Architecture, m.architecture)
	}
	if !reflect.DeepEqual(m.construct, []constructed{{o.service, 25, 60000, TransportStdio}}) {
		t.Fatalf("runtime = %+v", m.construct)
	}
	if m.installed()[0].HelperPath != "/mnt/c/cache/helper.exe" {
		t.Fatalf("helper = %q", m.installed()[0].HelperPath)
	}
}

func TestDoesNotCompileOrRegisterCUAWhenWSLInteroperationFails(t *testing.T) {
	m := mockLifecycle(t)
	m.host = HostWSL
	m.wsl = func(WSLPreparation) (WSLResult, error) {
		return WSLResult{}, errors.New("Windows interoperation unavailable")
	}
	if err := newOwner(t).activate(map[string]any{}); err == nil || !strings.Contains(err.Error(), "interoperation unavailable") {
		t.Fatalf("err = %v", err)
	}
	if len(m.prepared()) != 0 || len(m.installed()) != 0 {
		t.Fatal("prepared or installed after a WSL failure")
	}
}
