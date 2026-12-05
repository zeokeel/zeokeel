// Port of DSH packages/experimental/environment/src/worker-loop.ts.
//
// Daemon-side half of a run: the environment a definition's function sees, and
// the registry that maps a definition's source to its Go implementation.
//
// DSH evaluates the function source in a fresh `node:vm` context on a worker
// thread: `fs`, `path`, timers, `exec` and `origin` are its only access to the
// daemon machine and the host. Go has no JavaScript engine (PARITY.md), so a
// definition's Source is an identity label and the function itself is a Go
// value registered in this process under that label. Everything the function
// can observe — cwd, platform, signal, limits, exec, origin — matches DSH's
// `EnvironmentContext`.

package environment

import (
	"context"
	"fmt"
	"runtime"
	"sync"
)

// FunctionResolver returns the Go implementation of one definition source.
// The daemon calls it once per definition it admits.
type FunctionResolver func(source string) (Function, error)

// functions holds the Go implementations of definitions defined in this
// process, keyed by their source label.
var functions sync.Map

// RegisterFunction records the Go implementation of one definition source in
// this process.
//
// Go-only addition (PARITY.md): DSH ships the function source itself, so its
// daemon needs no registration; here the source is an identity label, and a
// daemon process (such as the one the SSH transport starts) must know the
// implementations it serves. `Define` registers the functions of a host
// process automatically.
func RegisterFunction(source string, fn Function) {
	if fn == nil {
		functions.Delete(source)
		return
	}
	functions.Store(source, fn)
}

// registerFunction records one definition's implementation.
func registerFunction(source string, fn Function) { RegisterFunction(source, fn) }

// DefaultFunctionResolver resolves a definition in this process; a source with
// no registered implementation fails the run with DSH's "connection holds no
// definition" class of failure (see daemon.go's admit).
func DefaultFunctionResolver(source string) (Function, error) {
	if value, ok := functions.Load(source); ok {
		if fn, ok := value.(Function); ok && fn != nil {
			return fn, nil
		}
	}
	return nil, fmt.Errorf("Execution environment has no implementation for definition source %q", source)
}

// processPlatform renders the daemon's platform as Node's `process.platform`
// spelling, so a function that branches on it sees DSH's values.
func processPlatform() string {
	switch runtime.GOOS {
	case "windows":
		return "win32"
	case "darwin":
		return "darwin"
	case "linux":
		return "linux"
	case "freebsd":
		return "freebsd"
	case "openbsd":
		return "openbsd"
	case "netbsd":
		return "netbsd"
	case "solaris":
		return "sunos"
	case "aix":
		return "aix"
	default:
		return runtime.GOOS
	}
}

// runContext builds the environment one run's function sees. `exec` and
// `origin` are bound to the run's cancellation, so code that outlives its run
// cannot act for a later one.
func runContext(signal context.Context, cwd string, limits Limits, origin map[string]func(Value) (Value, error), exec func([]string, *ExecOptions) (ExecResult, error)) *RunContext {
	return &RunContext{
		Cwd:      cwd,
		Platform: processPlatform(),
		Signal:   signal,
		Limits:   limits,
		Exec:     exec,
		Origin:   origin,
	}
}
