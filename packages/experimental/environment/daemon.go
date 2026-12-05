// Port of DSH packages/experimental/environment/src/daemon.ts.
//
// Execution environment daemon connection: authenticates one host connection,
// then serves its `run` requests over a byte stream pair. Each run evaluates
// its definition in the daemon process and its `exec` processes and origin
// calls run alongside it. The connection keeps the definitions it receives,
// function sources with their origin method names, by hash until it closes;
// nothing survives the connection.
//
// Go mapping (PARITY.md): a run occupies a goroutine instead of a worker thread
// of a pool, so "worker exited with code N" and worker termination cannot
// happen; `exec` uses this process's process groups.

package environment

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// ConnectionOptions are the streams of one host connection and the
// authentication its execution endpoint accepts.
type ConnectionOptions struct {
	// Input carries frames from the host.
	Input io.Reader
	// Output carries frames to the host.
	Output io.Writer
	// Mechanisms are the mechanisms the endpoint accepts, in preference order;
	// a channel that does not authenticate never lists `transport`.
	Mechanisms []string
	// AuthTimeoutMs is the time the host has to complete `auth` before the
	// connection closes.
	AuthTimeoutMs int
	// Signal closes the connection and aborts its runs when cancelled.
	Signal context.Context
	// Functions resolves a definition's source to its implementation; nil uses
	// DefaultFunctionResolver.
	Functions FunctionResolver
}

// session holds the limits the host set with `auth`.
type session struct {
	maxMessageBytes int
	killGraceMs     int
	cancelGraceMs   int
}

// serveState is one connection's mutable state.
type serveState struct {
	options     ConnectionOptions
	resolver    FunctionResolver
	mu          sync.Mutex
	peer        *RpcPeer
	session     *session
	definitions map[string]RunDefinition
	closed      bool
	// processes counts the `exec` calls still running, so shutdown waits for
	// process cleanup.
	processes sync.WaitGroup
}

// ServeConnection serves one host connection until it closes and returns the
// close reason, after the connection's runs and `exec` process groups have
// ended. Every request before a successful `auth` other than `auth` is
// refused.
func ServeConnection(options ConnectionOptions) error {
	if options.AuthTimeoutMs <= 0 {
		options.AuthTimeoutMs = 10_000
	}
	state := &serveState{options: options, resolver: options.Functions, definitions: map[string]RunDefinition{}}
	if state.resolver == nil {
		state.resolver = DefaultFunctionResolver
	}
	authDeadline := time.AfterFunc(time.Duration(options.AuthTimeoutMs)*time.Millisecond, func() {
		state.closeWith(fmt.Errorf("Execution environment host did not authenticate within %d ms", options.AuthTimeoutMs))
	})
	peer := NewRpcPeer(options.Input, options.Output, HandshakeLimits, state.handle)
	state.mu.Lock()
	state.peer = peer
	state.mu.Unlock()
	if options.Signal != nil {
		stop := context.AfterFunc(options.Signal, func() {
			peer.Close(context.Cause(options.Signal))
		})
		defer stop()
	}
	<-peer.Closed()
	authDeadline.Stop()
	state.mu.Lock()
	state.closed = true
	state.mu.Unlock()
	state.processes.Wait()
	return peer.Failure()
}

// closeWith closes the connection with one reason.
func (s *serveState) closeWith(err error) {
	s.mu.Lock()
	peer := s.peer
	s.mu.Unlock()
	if peer != nil {
		peer.Close(err)
	}
}

// handle serves one request from the host.
func (s *serveState) handle(ctx context.Context, method string, params Value) (Value, error) {
	if method == "auth" {
		return s.authenticate(params)
	}
	s.mu.Lock()
	current := s.session
	s.mu.Unlock()
	if current == nil {
		return nil, errors.New("Execution environment connection is not authenticated")
	}
	switch method {
	case "run":
		run, hash, shipped, args, err := parseRunRequest(params)
		if err != nil {
			return nil, err
		}
		admitted, err := s.admit(hash, shipped)
		if err != nil {
			return nil, err
		}
		return s.execute(ctx, current, run, admitted, args)
	default:
		return nil, fmt.Errorf("Unknown execution environment method: %s", method)
	}
}

// RawDefinition is the definition a `run` request may carry until the
// connection holds it.
type RawDefinition struct {
	Source  string
	Methods []string
}

// parseRunRequest validates the `run` request shape and returns the run
// number, its definition hash, the shipped definition (nil when the connection
// already holds it) and the arguments.
func parseRunRequest(params Value) (uint64, string, *RawDefinition, Value, error) {
	invalid := errors.New("Execution environment host sent an invalid run")
	object, ok := AsObject(params)
	if !ok {
		return 0, "", nil, nil, invalid
	}
	run, ok := asPositiveInteger(object.At("run"))
	if !ok {
		return 0, "", nil, nil, invalid
	}
	hash, ok := object.At("hash").(string)
	if !ok || !validDefinitionHash(hash) {
		return 0, "", nil, nil, invalid
	}
	if !object.Has("args") {
		return 0, "", nil, nil, invalid
	}
	var shipped *RawDefinition
	if raw, present := object.Get("definition"); present {
		defObject, ok := AsObject(raw)
		if !ok || defObject.Len() != 2 {
			return 0, "", nil, nil, errors.New("Execution environment host sent an invalid definition")
		}
		source, sourceOK := defObject.At("source").(string)
		methodsValue, methodsOK := defObject.At("methods").([]Value)
		if !sourceOK || !methodsOK {
			return 0, "", nil, nil, errors.New("Execution environment host sent an invalid definition")
		}
		methods := make([]string, len(methodsValue))
		for index, method := range methodsValue {
			text, ok := method.(string)
			if !ok {
				return 0, "", nil, nil, errors.New("Execution environment host sent an invalid definition")
			}
			methods[index] = text
		}
		shipped = &RawDefinition{Source: source, Methods: methods}
	}
	return run, hash, shipped, object.At("args"), nil
}

// validDefinitionHash reports DSH's `/^[0-9a-f]{64}$/`.
func validDefinitionHash(value string) bool {
	if len(value) != 64 {
		return false
	}
	for index := 0; index < len(value); index++ {
		char := value[index]
		if (char < '0' || char > '9') && (char < 'a' || char > 'f') {
			return false
		}
	}
	return true
}

// admit returns the definition a run names; a shipped definition is verified
// and kept for later runs of this connection.
func (s *serveState) admit(hash string, shipped *RawDefinition) (RunDefinition, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if shipped == nil {
		known, ok := s.definitions[hash]
		if !ok {
			return RunDefinition{}, fmt.Errorf("Execution environment connection holds no definition with hash %s", hash)
		}
		return known, nil
	}
	definition := RunDefinition{Source: shipped.Source, Methods: shipped.Methods}
	if DefinitionHash(definition) != hash {
		return RunDefinition{}, fmt.Errorf("Execution environment definition does not match its hash %s", hash)
	}
	s.definitions[hash] = definition
	return definition, nil
}

// authenticate handles the `auth` request.
func (s *serveState) authenticate(params Value) (Value, error) {
	s.mu.Lock()
	already := s.session != nil
	peer := s.peer
	s.mu.Unlock()
	if already {
		return nil, errors.New("Execution environment connection is already authenticated")
	}
	object, ok := AsObject(params)
	if !ok {
		return nil, errors.New("Execution environment host sent an invalid auth request")
	}
	protocol, ok := sf.AsNumber(object.At("protocol"))
	if !ok {
		return nil, errors.New("Execution environment host sent an invalid auth request")
	}
	limitable, ok := AsObject(object.At("limits"))
	if !ok {
		return nil, errors.New("Execution environment host sent an invalid auth request")
	}
	maxFrameBytes, frameOK := asPositiveInteger(limitable.At("maxFrameBytes"))
	maxMessageBytes, messageOK := asPositiveInteger(limitable.At("maxMessageBytes"))
	maxPending, pendingOK := asPositiveInteger(limitable.At("maxPending"))
	cancelGraceMs, cancelOK := asPositiveInteger(limitable.At("cancelGraceMs"))
	killGraceMs, killOK := asPositiveInteger(limitable.At("killGraceMs"))
	if !frameOK || !messageOK || !pendingOK || !cancelOK || !killOK {
		return nil, errors.New("Execution environment host sent invalid auth limits")
	}
	if maxFrameBytes < MinLimitBytes || maxMessageBytes < MinLimitBytes {
		return nil, fmt.Errorf("Execution environment host sent auth limits below the %d byte minimum", MinLimitBytes)
	}
	if maxFrameBytes > maxMessageBytes {
		return nil, errors.New("maxFrameBytes must not exceed maxMessageBytes")
	}
	if int(protocol) != ProtocolVersion {
		return nil, fmt.Errorf("Execution environment daemon speaks protocol %d; the host speaks %d", ProtocolVersion, int(protocol))
	}
	offered, ok := object.At("mechanisms").([]Value)
	if !ok {
		return nil, errors.New("Execution environment host sent invalid auth mechanisms")
	}
	mechanism := ""
	for _, accepted := range s.options.Mechanisms {
		for _, candidate := range offered {
			if text, ok := candidate.(string); ok && text == accepted {
				mechanism = accepted
				break
			}
		}
		if mechanism != "" {
			break
		}
	}
	if mechanism == "" {
		return nil, fmt.Errorf("Execution environment daemon accepts %s; the host offered %s",
			strings.Join(s.options.Mechanisms, ", "), strings.Join(stringsOf(offered), ", "))
	}
	peer.SetLimits(RpcLimits{
		MaxFrameBytes: int(maxFrameBytes), MaxMessageBytes: int(maxMessageBytes),
		MaxPending: int(maxPending), CancelGraceMs: int(cancelGraceMs),
	})
	s.mu.Lock()
	s.session = &session{maxMessageBytes: int(maxMessageBytes), killGraceMs: int(killGraceMs), cancelGraceMs: int(cancelGraceMs)}
	s.mu.Unlock()
	return NewObject("mechanism", mechanism), nil
}

func stringsOf(values []Value) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		if text, ok := value.(string); ok {
			out = append(out, text)
		}
	}
	return out
}

// execute runs one definition and returns its value.
func (s *serveState) execute(ctx context.Context, current *session, run uint64, definition RunDefinition, args Value) (Value, error) {
	fn, err := s.resolver(definition.Source)
	if err != nil {
		return nil, err
	}
	finished, cancelFinished := context.WithCancelCause(context.Background())
	defer cancelFinished(errors.New("Execution environment run finished"))
	runSignal, cancelRun := mergedContext(ctx, finished)
	defer cancelRun()

	origin := make(map[string]func(Value) (Value, error), len(definition.Methods))
	for _, method := range definition.Methods {
		name := method
		origin[name] = func(params Value) (Value, error) {
			// A cancelled or finished run starts no request; code that outlives
			// its run cannot act for a later one.
			if cause := context.Cause(runSignal); cause != nil {
				return nil, cause
			}
			return s.callHost(runSignal, run, name, params)
		}
	}
	cwd, _ := os.Getwd()
	environment := runContext(runSignal, cwd, Limits{MaxMessageBytes: current.maxMessageBytes}, origin, func(argv []string, options *ExecOptions) (ExecResult, error) {
		if cause := context.Cause(runSignal); cause != nil {
			return ExecResult{}, cause
		}
		return s.exec(argv, options, current, runSignal)
	})

	result := make(chan struct{})
	var (
		value  Value
		runErr error
	)
	go func() {
		defer close(result)
		value, runErr = fn.Run(args, environment)
	}()
	// Half of the host's grace leaves the answer time to arrive before the host
	// closes the connection.
	stopMs := current.cancelGraceMs / 2
	cancelTimer := time.AfterFunc(time.Duration(math.MaxInt32)*time.Millisecond, func() {})
	cancelTimer.Stop()
	stop := context.AfterFunc(runSignal, func() {
		cancelTimer.Reset(time.Duration(stopMs) * time.Millisecond)
	})
	defer stop()
	select {
	case <-result:
		cancelTimer.Stop()
		return value, runErr
	case <-cancelTimer.C:
		return nil, fmt.Errorf("Execution environment run did not stop within %d ms of its cancellation; its worker was terminated", stopMs)
	}
}

// callHost forwards one origin call to the host.
func (s *serveState) callHost(signal context.Context, run uint64, method string, params Value) (Value, error) {
	s.mu.Lock()
	peer := s.peer
	s.mu.Unlock()
	return peer.Request(signal, "call", NewObject("run", float64(run), "method", method, "params", params))
}

// exec runs one program on the daemon machine without a shell.
func (s *serveState) exec(argv []string, options *ExecOptions, current *session, signal context.Context) (ExecResult, error) {
	if len(argv) == 0 {
		return ExecResult{}, &jsTypeError{message: "exec requires a command"}
	}
	if cause := context.Cause(signal); cause != nil {
		return ExecResult{}, cause
	}
	command := exec.Command(argv[0], argv[1:]...)
	if options != nil && options.Cwd != "" {
		command.Dir = options.Cwd
	}
	stdout, err := command.StdoutPipe()
	if err != nil {
		return ExecResult{}, err
	}
	stderr, err := command.StderrPipe()
	if err != nil {
		return ExecResult{}, err
	}
	stdin, err := command.StdinPipe()
	if err != nil {
		return ExecResult{}, err
	}
	configureProcessGroup(command)
	s.processes.Add(1)
	defer s.processes.Done()
	if err := command.Start(); err != nil {
		return ExecResult{}, err
	}
	output := &boundedOutput{max: current.maxMessageBytes}
	overflow := make(chan struct{})
	var overflowOnce sync.Once
	killOnOverflow := func() {
		overflowOnce.Do(func() {
			close(overflow)
			signalTree(command, "SIGKILL")
		})
	}
	var readers sync.WaitGroup
	readers.Add(2)
	go func() {
		defer readers.Done()
		output.readStdout(stdout, killOnOverflow)
	}()
	go func() {
		defer readers.Done()
		output.readStderr(stderr, killOnOverflow)
	}()
	go func() {
		if options != nil && options.Input != "" {
			_, _ = io.WriteString(stdin, options.Input)
		}
		_ = stdin.Close()
	}()
	escalation := make(chan struct{})
	var escalationOnce sync.Once
	stop := context.AfterFunc(signal, func() {
		signalTree(command, "SIGTERM")
		// The group may outlive its direct child; shutdown waits until
		// escalation reaches it.
		go func() {
			timer := time.NewTimer(time.Duration(current.killGraceMs) * time.Millisecond)
			defer timer.Stop()
			select {
			case <-timer.C:
				signalTree(command, "SIGKILL")
			case <-escalation:
			}
		}()
	})
	// Drain both pipes to EOF *before* Wait: os/exec closes the pipes in Wait,
	// so a pipe still holding the child's last write is lost if Wait runs first
	// (the exit facts would then report truncated stdout/stderr).
	readers.Wait()
	waitErr := command.Wait()
	stop()
	escalationOnce.Do(func() { close(escalation) })
	select {
	case <-overflow:
		return ExecResult{}, fmt.Errorf("exec output exceeds %d bytes", current.maxMessageBytes)
	default:
	}
	if cause := context.Cause(signal); cause != nil {
		return ExecResult{}, cause
	}
	result := ExecResult{Stdout: output.stdoutText(), Stderr: output.stderrText()}
	result.ExitCode, result.Signal = exitFacts(command, waitErr)
	return result, nil
}

// boundedOutput collects one process's output up to a byte budget shared by
// both streams.
type boundedOutput struct {
	mu     sync.Mutex
	max    int
	bytes  int
	stdout []byte
	stderr []byte
	over   bool
}

func (o *boundedOutput) add(stream *[]byte, chunk []byte) (overflow bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.over {
		return true
	}
	o.bytes += len(chunk)
	if o.bytes > o.max {
		o.over = true
		return true
	}
	*stream = append(*stream, chunk...)
	return false
}

func (o *boundedOutput) readStdout(reader io.Reader, overflow func()) {
	buffer := make([]byte, 32*1024)
	for {
		count, err := reader.Read(buffer)
		if count > 0 {
			if o.add(&o.stdout, buffer[:count]) {
				overflow()
				return
			}
		}
		if err != nil {
			return
		}
	}
}

func (o *boundedOutput) readStderr(reader io.Reader, overflow func()) {
	buffer := make([]byte, 32*1024)
	for {
		count, err := reader.Read(buffer)
		if count > 0 {
			if o.add(&o.stderr, buffer[:count]) {
				overflow()
				return
			}
		}
		if err != nil {
			return
		}
	}
}

func (o *boundedOutput) stdoutText() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return string(o.stdout)
}

func (o *boundedOutput) stderrText() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return string(o.stderr)
}

// jsTypeError is a TypeError-equivalent failure (DSH `new TypeError(...)`).
type jsTypeError struct{ message string }

func (e *jsTypeError) Error() string     { return e.message }
func (e *jsTypeError) ErrorName() string { return "TypeError" }
