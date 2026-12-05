// Port of DSH packages/experimental/environment/tests/daemon.spec.ts.
//
// The daemon connection: the `auth` handshake and its refusals, the definition
// table keyed by hash, `run` dispatch, and the `exec` process management.

package environment

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestServeConnectionRequiresAuth(t *testing.T) {
	clientToDaemon := newPipe()
	daemonToClient := newPipe()
	done := make(chan error, 1)
	go func() {
		done <- ServeConnection(ConnectionOptions{
			Input: clientToDaemon, Output: daemonToClient,
			Mechanisms: []string{"transport"}, AuthTimeoutMs: 5000,
		})
	}()
	peer := NewRpcPeer(daemonToClient, clientToDaemon, HandshakeLimits, nil)
	defer peer.Close(errors.New("done"))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := peer.Request(ctx, "run", NewObject("run", float64(1), "hash", strings.Repeat("0", 64), "args", nil))
	if err == nil || !strings.Contains(err.Error(), "is not authenticated") {
		t.Fatalf("error %v", err)
	}
}

func TestServeConnectionRefusesWrongProtocol(t *testing.T) {
	peer, stop := startTestDaemon(t, nil)
	defer stop()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := peer.Request(ctx, "auth", NewObject("protocol", float64(2), "mechanisms", []Value{"transport"}, "limits", testAuthLimits()))
	var remote *RemoteRequestError
	if !errors.As(err, &remote) {
		t.Fatalf("error %v", err)
	}
	if want := "Execution environment daemon speaks protocol 3; the host speaks 2"; remote.Failure.Message != want {
		t.Fatalf("message %q", remote.Failure.Message)
	}
}

func TestServeConnectionRefusesUnknownMechanism(t *testing.T) {
	peer, stop := startTestDaemon(t, nil)
	defer stop()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := peer.Request(ctx, "auth", NewObject("protocol", float64(ProtocolVersion), "mechanisms", []Value{"password"}, "limits", testAuthLimits()))
	var remote *RemoteRequestError
	if !errors.As(err, &remote) {
		t.Fatalf("error %v", err)
	}
	if want := "Execution environment daemon accepts transport; the host offered password"; remote.Failure.Message != want {
		t.Fatalf("message %q", remote.Failure.Message)
	}
}

func TestServeConnectionRefusesSecondAuth(t *testing.T) {
	peer, stop := startTestDaemon(t, nil)
	defer stop()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := peer.Request(ctx, "auth", validAuth()); err != nil {
		t.Fatalf("auth: %v", err)
	}
	_, err := peer.Request(ctx, "auth", validAuth())
	var remote *RemoteRequestError
	if !errors.As(err, &remote) || remote.Failure.Message != "Execution environment connection is already authenticated" {
		t.Fatalf("error %v", err)
	}
}

func TestServeConnectionAuthAnswersTransport(t *testing.T) {
	peer, stop := startTestDaemon(t, nil)
	defer stop()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	value, err := peer.Request(ctx, "auth", validAuth())
	if err != nil {
		t.Fatalf("auth: %v", err)
	}
	object, ok := AsObject(value)
	if !ok || object.At("mechanism") != "transport" || object.Len() != 1 {
		t.Fatalf("answer %v", value)
	}
}

func TestServeConnectionRunsDefinitions(t *testing.T) {
	resolver := &testResolver{}
	peer, stop := startTestDaemon(t, resolver)
	defer stop()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := peer.Request(ctx, "auth", validAuth()); err != nil {
		t.Fatalf("auth: %v", err)
	}
	source := "test:double"
	fn := FunctionFunc{Name: source, Fn: func(args Value, env *RunContext) (Value, error) {
		number, _ := args.(float64)
		return number * 2, nil
	}}
	resolver.add(source, fn)
	hash := DefinitionHash(RunDefinition{Source: source, Methods: []string{}})
	value, err := peer.Request(ctx, "run", NewObject(
		"run", float64(1), "hash", hash,
		"definition", NewObject("source", source, "methods", []Value{}),
		"args", float64(21),
	))
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if value != float64(42) {
		t.Fatalf("value %v", value)
	}
	// The connection keeps the definition: a second run omits it.
	value, err = peer.Request(ctx, "run", NewObject("run", float64(2), "hash", hash, "args", float64(2)))
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	if value != float64(4) {
		t.Fatalf("value %v", value)
	}
}

func TestServeConnectionRefusesUnknownDefinition(t *testing.T) {
	peer, stop := startTestDaemon(t, &testResolver{})
	defer stop()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := peer.Request(ctx, "auth", validAuth()); err != nil {
		t.Fatalf("auth: %v", err)
	}
	hash := strings.Repeat("a", 64)
	_, err := peer.Request(ctx, "run", NewObject("run", float64(1), "hash", hash, "args", nil))
	var remote *RemoteRequestError
	if !errors.As(err, &remote) {
		t.Fatalf("error %v", err)
	}
	if want := "Execution environment connection holds no definition with hash " + hash; remote.Failure.Message != want {
		t.Fatalf("message %q", remote.Failure.Message)
	}
}

func TestServeConnectionRefusesDefinitionHashMismatch(t *testing.T) {
	peer, stop := startTestDaemon(t, &testResolver{})
	defer stop()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := peer.Request(ctx, "auth", validAuth()); err != nil {
		t.Fatalf("auth: %v", err)
	}
	hash := strings.Repeat("b", 64)
	_, err := peer.Request(ctx, "run", NewObject(
		"run", float64(1), "hash", hash,
		"definition", NewObject("source", "other", "methods", []Value{}),
		"args", nil,
	))
	var remote *RemoteRequestError
	if !errors.As(err, &remote) || !strings.Contains(remote.Failure.Message, "does not match its hash") {
		t.Fatalf("error %v", err)
	}
}

func TestServeConnectionRefusesUnknownMethod(t *testing.T) {
	peer, stop := startTestDaemon(t, &testResolver{})
	defer stop()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := peer.Request(ctx, "auth", validAuth()); err != nil {
		t.Fatalf("auth: %v", err)
	}
	_, err := peer.Request(ctx, "teleport", nil)
	var remote *RemoteRequestError
	if !errors.As(err, &remote) {
		t.Fatalf("error %v", err)
	}
	if want := "Unknown execution environment method: teleport"; remote.Failure.Message != want {
		t.Fatalf("message %q", remote.Failure.Message)
	}
}

func TestServeConnectionExecReportsExitFacts(t *testing.T) {
	resolver := &testResolver{}
	peer, stop := startTestDaemon(t, resolver)
	defer stop()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := peer.Request(ctx, "auth", validAuth()); err != nil {
		t.Fatalf("auth: %v", err)
	}
	source := "test:exec"
	resolver.add(source, FunctionFunc{Name: source, Fn: func(args Value, env *RunContext) (Value, error) {
		result, err := env.Exec([]string{"sh", "-c", "printf out; printf err >&2; exit 3"}, nil)
		if err != nil {
			return nil, err
		}
		var exitCode Value
		if result.ExitCode != nil {
			exitCode = float64(*result.ExitCode)
		}
		var signal Value
		if result.Signal != nil {
			signal = *result.Signal
		}
		return NewObject("exitCode", exitCode, "signal", signal, "stdout", result.Stdout, "stderr", result.Stderr), nil
	}})
	hash := DefinitionHash(RunDefinition{Source: source, Methods: []string{}})
	value, err := peer.Request(ctx, "run", NewObject(
		"run", float64(1), "hash", hash,
		"definition", NewObject("source", source, "methods", []Value{}),
		"args", nil,
	))
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	object, ok := AsObject(value)
	if !ok {
		t.Fatalf("value %T", value)
	}
	if object.At("stdout") != "out" || object.At("stderr") != "err" {
		t.Fatalf("output %v", value)
	}
	if code, ok := object.At("exitCode").(float64); !ok || code != 3 {
		t.Fatalf("exit code %v", object.At("exitCode"))
	}
	if object.At("signal") != nil {
		t.Fatalf("signal %v", object.At("signal"))
	}
}

func TestServeConnectionExecRequiresCommand(t *testing.T) {
	resolver := &testResolver{}
	peer, stop := startTestDaemon(t, resolver)
	defer stop()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := peer.Request(ctx, "auth", validAuth()); err != nil {
		t.Fatalf("auth: %v", err)
	}
	source := "test:no-command"
	resolver.add(source, FunctionFunc{Name: source, Fn: func(args Value, env *RunContext) (Value, error) {
		return env.Exec(nil, nil)
	}})
	hash := DefinitionHash(RunDefinition{Source: source, Methods: []string{}})
	_, err := peer.Request(ctx, "run", NewObject(
		"run", float64(1), "hash", hash,
		"definition", NewObject("source", source, "methods", []Value{}),
		"args", nil,
	))
	var remote *RemoteRequestError
	if !errors.As(err, &remote) || remote.Failure.Message != "exec requires a command" {
		t.Fatalf("error %v", err)
	}
	if remote.Failure.Name != "TypeError" {
		t.Fatalf("name %q", remote.Failure.Name)
	}
}

func TestServeConnectionOriginCallsHost(t *testing.T) {
	resolver := &testResolver{}
	// The host side of this pair answers `call` itself.
	hostToDaemon := newPipe()
	daemonToHost := newPipe()
	done := make(chan error, 1)
	go func() {
		done <- ServeConnection(ConnectionOptions{
			Input: hostToDaemon, Output: daemonToHost,
			Mechanisms: []string{"transport"}, AuthTimeoutMs: 5000, Functions: resolver.resolve,
		})
	}()
	originCalls := make(chan string, 1)
	peer := NewRpcPeer(daemonToHost, hostToDaemon, HandshakeLimits, func(ctx context.Context, method string, params Value) (Value, error) {
		call, _ := AsObject(params)
		text, _ := call.At("params").(string)
		originCalls <- text
		return "host-value", nil
	})
	defer peer.Close(errors.New("done"))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := peer.Request(ctx, "auth", validAuth()); err != nil {
		t.Fatalf("auth: %v", err)
	}
	source := "test:origin"
	resolver.add(source, FunctionFunc{Name: source, Fn: func(args Value, env *RunContext) (Value, error) {
		return env.Origin["fetch"]("question")
	}})
	hash := DefinitionHash(RunDefinition{Source: source, Methods: []string{"fetch"}})
	value, err := peer.Request(ctx, "run", NewObject(
		"run", float64(7), "hash", hash,
		"definition", NewObject("source", source, "methods", []Value{"fetch"}),
		"args", nil,
	))
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if value != "host-value" {
		t.Fatalf("value %v", value)
	}
	if call := <-originCalls; call != "question" {
		t.Fatalf("origin call %q", call)
	}
}

func TestDaemonEntryParsesArguments(t *testing.T) {
	var stderr strings.Builder
	code := RunDaemonEntry(context.Background(), []string{"serve"}, strings.NewReader(""), &strings.Builder{}, &stderr)
	if code != 1 {
		t.Fatalf("code %d", code)
	}
	if !strings.Contains(stderr.String(), DaemonEntryUsage) {
		t.Fatalf("stderr %q", stderr.String())
	}
	stderr.Reset()
	code = RunDaemonEntry(context.Background(), []string{"serve", "--stdio", "--auth-timeout-ms", "0"}, strings.NewReader(""), &strings.Builder{}, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "requires a positive integer --auth-timeout-ms") {
		t.Fatalf("code %d stderr %q", code, stderr.String())
	}
}

// testResolver resolves definitions registered by a test.
type testResolver struct {
	entries map[string]Function
}

func (r *testResolver) add(source string, fn Function) {
	if r.entries == nil {
		r.entries = map[string]Function{}
	}
	r.entries[source] = fn
}

func (r *testResolver) resolve(source string) (Function, error) {
	if fn, ok := r.entries[source]; ok {
		return fn, nil
	}
	return DefaultFunctionResolver(source)
}

// FunctionFunc adapts a function to Function.
type FunctionFunc struct {
	Name string
	Fn   func(args Value, env *RunContext) (Value, error)
}

// Source implements Function.
func (f FunctionFunc) Source() string { return f.Name }

// Run implements Function.
func (f FunctionFunc) Run(args Value, env *RunContext) (Value, error) { return f.Fn(args, env) }

// testAuthLimits is the `limits` member of a valid auth request.
func testAuthLimits() Value {
	return NewObject(
		"maxFrameBytes", float64(64*1024), "maxMessageBytes", float64(1024*1024),
		"maxPending", float64(8), "cancelGraceMs", float64(2000), "killGraceMs", float64(200),
	)
}

// validAuth is a well-formed auth request.
func validAuth() Value {
	return NewObject("protocol", float64(ProtocolVersion), "mechanisms", []Value{"transport"}, "limits", testAuthLimits())
}

// startTestDaemon runs a daemon over an in-memory pair and returns the host
// peer plus a stop function.
func startTestDaemon(t *testing.T, resolver *testResolver) (*RpcPeer, func()) {
	t.Helper()
	hostToDaemon := newPipe()
	daemonToHost := newPipe()
	done := make(chan error, 1)
	options := ConnectionOptions{
		Input: hostToDaemon, Output: daemonToHost,
		Mechanisms: []string{"transport"}, AuthTimeoutMs: 5000,
	}
	if resolver != nil {
		options.Functions = resolver.resolve
	}
	go func() { done <- ServeConnection(options) }()
	peer := NewRpcPeer(daemonToHost, hostToDaemon, HandshakeLimits, nil)
	return peer, func() {
		peer.Close(errors.New("test finished"))
		hostToDaemon.close()
		daemonToHost.close()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Errorf("daemon did not stop")
		}
	}
}
