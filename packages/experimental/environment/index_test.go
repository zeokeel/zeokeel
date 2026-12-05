// Port of DSH packages/experimental/environment/tests/loader-composition.spec.ts
// and the registry half of daemon.spec.ts: registration, the `environments/change`
// event, define/call over a transport, the failure classes and disposal.

package environment

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

func testConfig() Config {
	return Config{
		MaxFrameBytes: 64 * 1024, MaxMessageBytes: 1024 * 1024, MaxPending: 8,
		CancelGraceMs: 2000, KillGraceMs: 200, ConnectTimeoutMs: 5000,
	}
}

// newTestRegistry builds a registry over a root context.
func newTestRegistry(t *testing.T) *Registry {
	t.Helper()
	registry, err := NewRegistry(cordis.Root(), testConfig())
	if err != nil {
		t.Fatalf("new registry: %v", err)
	}
	t.Cleanup(func() { _ = registry.Dispose() })
	return registry
}

// inProcessTransport serves the protocol in this process over pipes.
func inProcessTransport(t *testing.T, resolver *testResolver) Transport {
	t.Helper()
	return TransportFunc(func(ctx OpenContext) (*Channel, error) {
		hostToDaemon := newPipe()
		daemonToHost := newPipe()
		end := NewEndReason()
		go func() {
			err := ServeConnection(ConnectionOptions{
				Input: hostToDaemon, Output: daemonToHost,
				Mechanisms: []string{"transport"}, AuthTimeoutMs: 5000, Functions: resolver.resolve,
			})
			end.Resolve(err)
		}()
		return &Channel{
			Input: daemonToHost, Output: hostToDaemon,
			Security: ChannelSecurity{Kind: ChannelSecurityKind},
			Ended:    end.Ended,
			Close: func() {
				hostToDaemon.close()
				daemonToHost.close()
			},
		}, nil
	})
}

func TestRegistryListAndGet(t *testing.T) {
	registry := newTestRegistry(t)
	handle, err := registry.Handle("local")
	if err != nil {
		t.Fatalf("handle: %v", err)
	}
	if _, err := registry.Register(Info{Handle: handle, DisplayName: "Local"}, inProcessTransport(t, &testResolver{})); err != nil {
		t.Fatalf("register: %v", err)
	}
	list := registry.List()
	if len(list) != 1 || list[0].Handle != handle || list[0].DisplayName != "Local" {
		t.Fatalf("list %#v", list)
	}
	info, err := registry.Get(handle)
	if err != nil || info.DisplayName != "Local" {
		t.Fatalf("get %v %v", info, err)
	}
}

func TestRegistryRejectsDuplicateHandles(t *testing.T) {
	registry := newTestRegistry(t)
	handle, _ := registry.Handle("local")
	info := Info{Handle: handle, DisplayName: "Local"}
	if _, err := registry.Register(info, inProcessTransport(t, &testResolver{})); err != nil {
		t.Fatalf("register: %v", err)
	}
	_, err := registry.Register(info, inProcessTransport(t, &testResolver{}))
	if err == nil || err.Error() != `Environment "local" is already registered` {
		t.Fatalf("error %v", err)
	}
}

func TestRegistryReportsMissingEnvironment(t *testing.T) {
	registry := newTestRegistry(t)
	_, err := registry.Get("nope")
	if err == nil {
		t.Fatal("expected an error")
	}
	want := `Environment "nope" is not registered; registered: none`
	if err.Error() != want {
		t.Fatalf("message %q", err.Error())
	}
	code, ok := dsherrorCode(err)
	if !ok || code != CodeUnreachable {
		t.Fatalf("code %q", code)
	}
}

func TestRegistryEmitsChangeOnRegistrationAndRemoval(t *testing.T) {
	registry := newTestRegistry(t)
	var mu sync.Mutex
	changes := 0
	if _, err := registry.ctx.On(EventChange, func(args []cordis.Value) cordis.EventResult {
		mu.Lock()
		changes++
		mu.Unlock()
		return cordis.EventResult{}
	}); err != nil {
		t.Fatalf("on: %v", err)
	}
	handle, _ := registry.Handle("local")
	dispose, err := registry.Register(Info{Handle: handle, DisplayName: "Local"}, inProcessTransport(t, &testResolver{}))
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	mu.Lock()
	if changes != 1 {
		t.Fatalf("changes after register: %d", changes)
	}
	mu.Unlock()
	dispose()
	dispose() // idempotent
	mu.Lock()
	if changes != 2 {
		t.Fatalf("changes after removal: %d", changes)
	}
	mu.Unlock()
	if len(registry.List()) != 0 {
		t.Fatalf("list after removal: %#v", registry.List())
	}
	_, err = registry.Get(handle)
	if err == nil || !strings.Contains(err.Error(), "is not registered") {
		t.Fatalf("error %v", err)
	}
}

func TestRegistryRunsDefinitions(t *testing.T) {
	registry := newTestRegistry(t)
	resolver := &testResolver{}
	handle, _ := registry.Handle("local")
	if _, err := registry.Register(Info{Handle: handle, DisplayName: "Local"}, inProcessTransport(t, resolver)); err != nil {
		t.Fatalf("register: %v", err)
	}
	source := "test:greet"
	resolver.add(source, FunctionFunc{Name: source, Fn: func(args Value, env *RunContext) (Value, error) {
		return "hello " + args.(string), nil
	}})
	runner := registry.Define(resolver.entries[source], DefineOptions{})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	value, err := runner.Call(ctx, handle, "world", CallOptions{})
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if value != "hello world" {
		t.Fatalf("value %v", value)
	}
	// A second run reuses the connection.
	value, err = runner.Call(ctx, handle, "again", CallOptions{})
	if err != nil || value != "hello again" {
		t.Fatalf("second call %v %v", value, err)
	}
}

func TestRegistryOriginHandlers(t *testing.T) {
	registry := newTestRegistry(t)
	resolver := &testResolver{}
	handle, _ := registry.Handle("local")
	if _, err := registry.Register(Info{Handle: handle, DisplayName: "Local"}, inProcessTransport(t, resolver)); err != nil {
		t.Fatalf("register: %v", err)
	}
	source := "test:origin"
	fn := FunctionFunc{Name: source, Fn: func(args Value, env *RunContext) (Value, error) {
		return env.Origin["lookup"](args)
	}}
	resolver.add(source, fn)
	runner := registry.Define(fn, DefineOptions{Handlers: map[string]HostHandler{
		"lookup": func(ctx context.Context, params Value) (Value, error) {
			return strings.ToUpper(params.(string)), nil
		},
	}})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	value, err := runner.Call(ctx, handle, "abc", CallOptions{})
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if value != "ABC" {
		t.Fatalf("value %v", value)
	}
}

func TestRegistryRejectsInvalidResults(t *testing.T) {
	registry := newTestRegistry(t)
	resolver := &testResolver{}
	handle, _ := registry.Handle("local")
	if _, err := registry.Register(Info{Handle: handle, DisplayName: "Local"}, inProcessTransport(t, resolver)); err != nil {
		t.Fatalf("register: %v", err)
	}
	source := "test:bad-result"
	fn := FunctionFunc{Name: source, Fn: func(args Value, env *RunContext) (Value, error) { return "text", nil }}
	resolver.add(source, fn)
	runner := registry.Define(fn, DefineOptions{Result: func(value Value) (Value, error) {
		return nil, errors.New("Expected number, received string")
	}})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := runner.Call(ctx, handle, nil, CallOptions{})
	var environmentError *EnvironmentError
	if !errors.As(err, &environmentError) {
		t.Fatalf("error %v", err)
	}
	if environmentError.Code != CodeInvalidResult {
		t.Fatalf("code %q", environmentError.Code)
	}
	want := "Execution environment result failed validation: Expected number, received string"
	if environmentError.Error() != want {
		t.Fatalf("message %q", environmentError.Error())
	}
}

func TestRegistryReportsRemoteFailures(t *testing.T) {
	registry := newTestRegistry(t)
	resolver := &testResolver{}
	handle, _ := registry.Handle("local")
	if _, err := registry.Register(Info{Handle: handle, DisplayName: "Local"}, inProcessTransport(t, resolver)); err != nil {
		t.Fatalf("register: %v", err)
	}
	source := "test:throws"
	fn := FunctionFunc{Name: source, Fn: func(args Value, env *RunContext) (Value, error) {
		return nil, &jsTypeError{message: "remote failure"}
	}}
	resolver.add(source, fn)
	runner := registry.Define(fn, DefineOptions{})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := runner.Call(ctx, handle, nil, CallOptions{})
	var environmentError *EnvironmentError
	if !errors.As(err, &environmentError) || environmentError.Code != CodeRunFailed {
		t.Fatalf("error %v", err)
	}
	if environmentError.Remote == nil || environmentError.Remote.Name != "TypeError" || environmentError.Remote.Message != "remote failure" {
		t.Fatalf("remote %#v", environmentError.Remote)
	}
}

func TestRegistryReportsUnreachableTransports(t *testing.T) {
	registry := newTestRegistry(t)
	handle, _ := registry.Handle("broken")
	if _, err := registry.Register(Info{Handle: handle, DisplayName: "Broken"}, TransportFunc(func(ctx OpenContext) (*Channel, error) {
		return nil, errors.New("cannot start the daemon")
	})); err != nil {
		t.Fatalf("register: %v", err)
	}
	runner := registry.Define(FunctionFunc{Name: "test:any", Fn: func(args Value, env *RunContext) (Value, error) {
		return nil, nil
	}}, DefineOptions{})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := runner.Call(ctx, handle, nil, CallOptions{})
	var environmentError *EnvironmentError
	if !errors.As(err, &environmentError) || environmentError.Code != CodeUnreachable {
		t.Fatalf("error %v", err)
	}
	if environmentError.Error() != "cannot start the daemon" {
		t.Fatalf("message %q", environmentError.Error())
	}
}

func TestRegistryReportsDisposal(t *testing.T) {
	registry := newTestRegistry(t)
	handle, _ := registry.Handle("local")
	if _, err := registry.Register(Info{Handle: handle, DisplayName: "Local"}, inProcessTransport(t, &testResolver{})); err != nil {
		t.Fatalf("register: %v", err)
	}
	runner := registry.Define(FunctionFunc{Name: "test:any", Fn: func(args Value, env *RunContext) (Value, error) {
		return nil, nil
	}}, DefineOptions{})
	if err := registry.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	_, err := runner.Call(context.Background(), handle, nil, CallOptions{})
	var environmentError *EnvironmentError
	if !errors.As(err, &environmentError) || environmentError.Code != CodeDisposed {
		t.Fatalf("error %v", err)
	}
	if environmentError.Error() != "Execution environment is disposed" {
		t.Fatalf("message %q", environmentError.Error())
	}
}

func TestRegistryRefusesUncloneableArguments(t *testing.T) {
	registry := newTestRegistry(t)
	resolver := &testResolver{}
	handle, _ := registry.Handle("local")
	if _, err := registry.Register(Info{Handle: handle, DisplayName: "Local"}, inProcessTransport(t, resolver)); err != nil {
		t.Fatalf("register: %v", err)
	}
	source := "test:echo"
	fn := FunctionFunc{Name: source, Fn: func(args Value, env *RunContext) (Value, error) { return args, nil }}
	resolver.add(source, fn)
	runner := registry.Define(fn, DefineOptions{})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := runner.Call(ctx, handle, func() {}, CallOptions{})
	var environmentError *EnvironmentError
	if !errors.As(err, &environmentError) || environmentError.Code != CodeRequestRefused {
		t.Fatalf("error %v", err)
	}
	if !strings.Contains(environmentError.Error(), "cannot send a value that structured clone does not support") {
		t.Fatalf("message %q", environmentError.Error())
	}
}

func TestConfigSchemaValidates(t *testing.T) {
	if _, err := ConfigSchema.Validate(map[string]any{}); err != nil {
		t.Fatalf("defaults: %v", err)
	}
	if _, err := ConfigSchema.Validate(map[string]any{"maxFrameBytes": 2048, "maxMessageBytes": 1024}); err == nil {
		t.Fatal("expected maxFrameBytes > maxMessageBytes to fail")
	}
	if _, err := ConfigSchema.Validate(map[string]any{"maxFrameBytes": 8}); err == nil {
		t.Fatal("expected a frame limit below the minimum to fail")
	}
}

// dsherrorCode reads a harness error code.
func dsherrorCode(err error) (string, bool) {
	var coded interface{ ErrorCode() string }
	if errors.As(err, &coded) {
		return coded.ErrorCode(), true
	}
	return "", false
}
