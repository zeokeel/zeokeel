// Port of DSH packages/boot/cmdline/src/index.ts.

package cmdline

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// CmdlineArgs is the `cmdlineArgs` service: the invocation's inner arguments,
// everything after the launcher's own flags, verbatim and in argv order.
type CmdlineArgs struct{ args []string }

// NewCmdlineArgs snapshots args.
func NewCmdlineArgs(args []string) *CmdlineArgs {
	return &CmdlineArgs{args: append([]string{}, args...)}
}

// Get returns a copy of the arguments in argv order (DSH returns the frozen
// snapshot; a copy keeps it immutable in Go).
func (c *CmdlineArgs) Get() []string { return append([]string{}, c.args...) }

// AppExit requests bounded process exit once the tree has been disposed.
type AppExit func(code int)

// AppReady is the launcher's successful-startup signal.
type AppReady interface {
	// OnReady runs listener once successful startup is committed; a failed or
	// externally terminated startup never calls it. The returned func cancels
	// a pending listener.
	OnReady(listener func()) (cancel func())
}

// Service names and keys (DSH `ctx.cmdlineArgs`, `ctx.appExit`,
// `ctx.appReady`).
const (
	CmdlineArgsName = "cmdlineArgs"
	AppExitName     = "appExit"
	AppReadyName    = "appReady"
)

var (
	CmdlineArgsKey = cordis.NewServiceKey[*CmdlineArgs](CmdlineArgsName)
	AppExitKey     = cordis.NewServiceKey[AppExit](AppExitName)
	AppReadyKey    = cordis.NewServiceKey[AppReady](AppReadyName)
)

// CmdlineHost is the launcher facts an app needs.
type CmdlineHost struct {
	// Args are the invocation's inner arguments, in argv order.
	Args []string
	// Exit is the bounded process-exit request.
	Exit AppExit
	// Ready is the optional successful-startup signal.
	Ready AppReady
}

// ProvideCmdline provides the launcher facts on a host Context before any
// tree entry mounts.
func ProvideCmdline(ctx cordis.Context, host CmdlineHost) error {
	if _, err := ctx.Provide(CmdlineArgsKey, NewCmdlineArgs(host.Args)); err != nil {
		return err
	}
	if _, err := ctx.Provide(AppExitKey, host.Exit); err != nil {
		return err
	}
	if host.Ready != nil {
		if _, err := ctx.Provide(AppReadyKey, host.Ready); err != nil {
			return err
		}
	}
	return nil
}

// AppStdin is the stdin operations used to bind a stdio application's
// lifetime.
type AppStdin interface {
	// ReadableEnded reports whether EOF arrived before the application bound
	// its listener.
	ReadableEnded() bool
	// OnceEnd subscribes once to stdin EOF; the returned func unsubscribes.
	OnceEnd(listener func()) (off func())
}

// Streams are the process streams app command lines and stdio binding use;
// tests substitute them (DSH `internals`).
type Streams struct {
	Stdin  AppStdin
	Stdout io.Writer
	Stderr io.Writer
}

var (
	internalsMu sync.RWMutex
	internals   = Streams{Stdout: os.Stdout, Stderr: os.Stderr}
)

// Internals returns the current process streams.
func Internals() Streams {
	internalsMu.RLock()
	defer internalsMu.RUnlock()
	return internals
}

// SetInternals replaces the process streams and returns a func restoring the
// previous ones.
func SetInternals(streams Streams) (restore func()) {
	internalsMu.Lock()
	previous := internals
	internals = streams
	internalsMu.Unlock()
	return func() {
		internalsMu.Lock()
		internals = previous
		internalsMu.Unlock()
	}
}

// ExitOnStdinEnd makes stdin EOF request the launcher's bounded successful
// shutdown after AppReady commits. Disposal removes the EOF and readiness
// listeners.
func ExitOnStdinEnd(ctx cordis.Context, label string) error {
	exit, okExit := ctx.Get(AppExitKey)
	ready, okReady := ctx.Get(AppReadyKey)
	if !okExit || exit == nil || !okReady || ready == nil {
		return errors.New("stdio app: the launcher must provide ctx.appExit and ctx.appReady before the tree mounts")
	}
	stdin := Internals().Stdin
	if stdin == nil {
		return errors.New("stdio app: no stdin is available")
	}
	var mu sync.Mutex
	active, ended := true, false
	cancelReady := func() {}
	onEnd := func() {
		mu.Lock()
		if !active || ended {
			mu.Unlock()
			return
		}
		ended = true
		mu.Unlock()
		cancel := ready.OnReady(func() { exit(0) })
		mu.Lock()
		cancelReady = cancel
		mu.Unlock()
	}
	var off func()
	_, err := ctx.EffectLabeled(label, func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() {
			mu.Lock()
			active = false
			cancel := cancelReady
			unsubscribe := off
			mu.Unlock()
			cancel()
			if unsubscribe != nil {
				unsubscribe()
			}
		})}
	})
	if err != nil {
		return err
	}
	unsubscribe := stdin.OnceEnd(onEnd)
	mu.Lock()
	off = unsubscribe
	mu.Unlock()
	if stdin.ReadableEnded() {
		go onEnd() // DSH queueMicrotask
	}
	return nil
}

// CommanderError is a command-line parser's control-flow outcome — help,
// version, a parse error, or an action's own rejection — whose text the
// parser has already written (DSH commander's `CommanderError`).
type CommanderError struct {
	// Code starts with `commander.` (e.g. `commander.helpDisplayed`).
	Code string
	// ExitCode is the process exit code the launcher is asked for.
	ExitCode int
	Message  string
}

func (e *CommanderError) Error() string { return e.Message }

// Program is an app's command-line program (DSH commander `Command`): it
// declares its flags, help and actions; Parse runs the invoked command's
// action on a successful parse.
type Program interface {
	// Name is the program name used in diagnostics.
	Name() string
	// HasAction reports whether the program or any subcommand declares an
	// action.
	HasAction() bool
	// Parse parses args (user arguments, not argv), writes help and errors to
	// stdout/stderr, and runs the action. Help, version and rejections return
	// a *CommanderError.
	Parse(args []string, stdout, stderr io.Writer) error
}

// ParseCmdline parses the launcher's immutable argument snapshot with an
// app's program. Help, version and rejected arguments are terminal: the
// program wrote the text and the launcher's exit is requested with the
// error's exit code. Any other failure is returned.
func ParseCmdline(ctx cordis.Context, program Program) error {
	args, okArgs := ctx.Get(CmdlineArgsKey)
	exit, okExit := ctx.Get(AppExitKey)
	if !okArgs || args == nil || !okExit || exit == nil {
		return fmt.Errorf("%s: the launcher must provide ctx.cmdlineArgs and ctx.appExit before the tree mounts", program.Name())
	}
	if !program.HasAction() {
		return fmt.Errorf("%s: no command in the program declares an action; parseCmdline runs the invoked command's action on a successful parse, and app code there publishes its service", program.Name())
	}
	streams := Internals()
	err := program.Parse(args.Get(), streams.Stdout, streams.Stderr)
	if err == nil {
		return nil
	}
	var commander *CommanderError
	if !errors.As(err, &commander) || !strings.HasPrefix(commander.Code, "commander.") {
		return err
	}
	exit(commander.ExitCode)
	return nil
}
