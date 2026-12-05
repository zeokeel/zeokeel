// Port of DSH packages/experimental/environment-local/src/index.ts.
//
// Local provider: contributes a local execution process to the shared
// registry.

package environmentlocal

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	environment "github.com/zeokeel/zeokeel/packages/experimental/environment"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name.
const Name = "environment-local"

// Inject declares the services owning environment registrations and child
// processes.
func Inject() []string { return []string{environment.ServiceName, subprocess.ServiceName} }

// Plugin is the Loader row `@deepseek-ai/dsh-environment-local`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements cordis.PluginInject.
func (*Plugin) Inject() []string { return Inject() }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate registers the local environment.
func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	return Apply(ctx, config)
}

// Config is one local execution environment (DSH `Config`).
type Config struct {
	// Handle is the stable provider-owned registry key.
	Handle string `json:"handle"`
	// DisplayName is the name shown to users.
	DisplayName string `json:"displayName"`
	// Cwd is the absolute working directory of the execution process.
	Cwd string `json:"cwd"`
	// Node is the Node executable DSH would start; unused here (PARITY.md).
	Node string `json:"node"`
	// Daemon is the daemon entry DSH would run; unused here (PARITY.md).
	Daemon *string `json:"daemon"`
	// KillGraceMs is the additional daemon termination grace after allowing
	// its exec process groups their negotiated grace.
	KillGraceMs float64 `json:"killGraceMs"`
	// MaxStderrBytes is the retained bytes of daemon standard error; unused
	// here (PARITY.md).
	MaxStderrBytes float64 `json:"maxStderrBytes"`
}

// ConfigSchema is the Loader schema, identical to DSH's.
var ConfigSchema = schemastery.Object(
	schemastery.Field("handle", schemastery.String().Default("local")),
	schemastery.Field("displayName", schemastery.String().Default("Local")),
	schemastery.Field("cwd", schemastery.String().Required()),
	schemastery.Field("node", schemastery.String().Default(executablePath())),
	schemastery.Field("daemon", schemastery.String()),
	schemastery.Field("killGraceMs", schemastery.Natural().Min(1).Default(2000)),
	schemastery.Field("maxStderrBytes", schemastery.Natural().Min(1).Default(65536)),
)

// executablePath is DSH's `process.execPath` default: this binary.
func executablePath() string {
	path, err := os.Executable()
	if err != nil {
		return ""
	}
	return path
}

// Apply contributes a local environment; its execution process starts on first
// use.
func Apply(ctx cordis.Context, config Config) error {
	resolved, err := resolveConfig(config)
	if err != nil {
		return err
	}
	registries, ok := cordis.Get(ctx, environment.Key)
	if !ok || registries == nil {
		return errors.New("environment-local: the environments service is unavailable")
	}
	handle, err := registries.Handle(resolved.Handle)
	if err != nil {
		return err
	}
	transport := environment.TransportFunc(func(open environment.OpenContext) (*environment.Channel, error) {
		return openLocal(resolved, open)
	})
	dispose, err := registries.Register(environment.Info{Handle: handle, DisplayName: resolved.DisplayName}, transport)
	if err != nil {
		return err
	}
	// DSH: `ctx.effect(() => ctx.environments.register(...), 'environment-local.registration')`.
	_, err = ctx.EffectLabeled("environment-local.registration", func() cordis.Effect {
		return cordis.Effect{dispose}
	})
	return err
}

// resolveConfig is DSH's zod parse of the resolved configuration.
func resolveConfig(config Config) (Config, error) {
	if config.Handle == "" {
		return Config{}, errors.New("handle: Too small: expected string to have >=1 characters")
	}
	if config.DisplayName == "" {
		return Config{}, errors.New("displayName: Too small: expected string to have >=1 characters")
	}
	if !filepath.IsAbs(config.Cwd) {
		return Config{}, errors.New("cwd must be absolute")
	}
	if config.Node == "" {
		return Config{}, errors.New("node: Too small: expected string to have >=1 characters")
	}
	if config.Daemon != nil && !filepath.IsAbs(*config.Daemon) {
		return Config{}, errors.New("daemon must be absolute")
	}
	if config.KillGraceMs < 1 {
		return Config{}, errors.New("killGraceMs: Too small: expected number to be >0")
	}
	if config.MaxStderrBytes < 1 {
		return Config{}, errors.New("maxStderrBytes: Too small: expected number to be >0")
	}
	return config, nil
}

// openLocal serves the execution protocol in this process.
//
// DSH spawns `node <daemon.js> serve --stdio` with the configured cwd and
// reports its exit status through `ended`; with no child process here, the
// daemon goroutine's end reason takes that place (PARITY.md).
func openLocal(config Config, open environment.OpenContext) (*environment.Channel, error) {
	if cause := context.Cause(open.Signal); cause != nil {
		return nil, cause
	}
	hostToDaemon := newStream()
	daemonToHost := newStream()
	ended := environment.NewEndReason()
	go func() {
		// The daemon ends when the channel is closed, not when the open
		// context completes: DSH's child process is not tied to it either.
		err := environment.ServeConnection(environment.ConnectionOptions{
			Input: hostToDaemon, Output: daemonToHost,
			Mechanisms:    []string{"transport"},
			AuthTimeoutMs: 10_000,
		})
		ended.Resolve(localEndError(err))
	}()
	return &environment.Channel{
		Input: daemonToHost, Output: hostToDaemon,
		Security: environment.ChannelSecurity{Kind: environment.ChannelSecurityKind},
		Ended:    ended.Ended,
		Close: func() {
			hostToDaemon.Close()
			daemonToHost.Close()
		},
	}, nil
}

// localEndError renders the end of the local execution process as DSH's
// `ended` promise does.
func localEndError(err error) error {
	if err == nil {
		return errors.New("Local environment exited with code 0: ")
	}
	return fmt.Errorf("Local environment failed: %s: ", err)
}

// stream is one direction of an in-memory byte stream, used for the in-process
// daemon connection.
type stream struct {
	mu     sync.Mutex
	cond   *sync.Cond
	buffer []byte
	closed bool
}

func newStream() *stream {
	out := &stream{}
	out.cond = sync.NewCond(&out.mu)
	return out
}

// Read returns buffered bytes, blocking until some arrive or the stream closes.
func (s *stream) Read(data []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for len(s.buffer) == 0 && !s.closed {
		s.cond.Wait()
	}
	if len(s.buffer) == 0 {
		return 0, io.EOF
	}
	count := copy(data, s.buffer)
	s.buffer = s.buffer[count:]
	return count, nil
}

// Write appends bytes to the stream.
func (s *stream) Write(data []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0, io.ErrClosedPipe
	}
	s.buffer = append(s.buffer, data...)
	s.cond.Broadcast()
	return len(data), nil
}

// Close ends this direction of the stream.
func (s *stream) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	s.cond.Broadcast()
	return nil
}
