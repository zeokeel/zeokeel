// Port of DSH packages/sdk/server/src/index.ts.
//
// SDK-facing JSON-RPC plugin over stdio.

package sdkserver

import (
	"encoding/json"
	"io"
	"os"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"github.com/zeokeel/zeokeel/third_party/schemastery"

	"github.com/zeokeel/zeokeel/packages/sdk/protocol"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

// SDKAppStartupService is the stable Cordis service the SDK app startup row
// publishes; the JSON-RPC server row waits for it before claiming stdio.
const SDKAppStartupService = "sdkAppStartup"

// ActivationService is the readiness marker this plugin publishes after the
// transport attaches (`sdkSessionActivation`). Like the app startup marker it
// carries readiness, not another control API.
const ActivationService = "sdkSessionActivation"

// Activation is the readiness value published as ActivationService.
type Activation struct {
	Ready bool
}

// ActivationKey is the service key of the readiness marker.
var ActivationKey = cordis.NewServiceKey[*Activation](ActivationService)

// Config is the JSON-RPC deployment config (DSH JsonRpcConfig minus the
// runtime-only test hooks, which are Go-only Hooks fields).
type Config struct {
	// MaxTokensAsSuccess reports max-token turn/subagent termination as a
	// successful SDK result.
	MaxTokensAsSuccess bool
	// StartupWaitMs is the longest `initialize` wait, in milliseconds, for
	// startup work that finishes after Loader settlement; 0 skips it.
	StartupWaitMs int
}

// ConfigSchema is DSH `Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("maxTokensAsSuccess", schemastery.Boolean().Default(false)),
	schemastery.Field("startupWaitMs", schemastery.Natural().Max(timeout.MaxTimerDelayMs).Default(0)),
)

// Hooks are the runtime wiring DSH takes from its config: the process streams
// and the exit function. Tests substitute them. A nil hook field uses the
// production value (stdin, stdout, os.Exit).
type Hooks struct {
	// Input is the transport input; nil uses os.Stdin.
	Input io.Reader
	// Output is the transport output; nil uses os.Stdout.
	Output io.Writer
	// Exit requests process exit; nil uses os.Exit.
	Exit func(code int)
	// ProcessEvents is the runtime observation source; nil observes the
	// plugin fiber's state and the input stream's end.
	ProcessEvents func(ctx cordis.Context, input io.Reader) (RuntimeObservation, error)
}

// observedInput prefers the reader an observation wrapped, so the stream the
// transport consumes is the one that reports its end.
func observedInput(observation RuntimeObservation, fallback io.Reader) io.Reader {
	if observation == nil {
		return fallback
	}
	if sourced, ok := observation.(interface{ Input() io.Reader }); ok {
		if reader := sourced.Input(); reader != nil {
			return reader
		}
	}
	return fallback
}

// Plugin is the `@deepseek-ai/dsh-sdk-jsonrpc-server` Loader row.
type Plugin struct {
	// Hooks are the optional runtime wiring overrides.
	Hooks *Hooks
}

// Name implements cordis.Plugin (DSH `export const name`).
func (*Plugin) Name() string { return "sdk-jsonrpc-server" }

// Inject is DSH `static inject = ['agents', 'workingDirectory']`.
func (*Plugin) Inject() []string { return []string{"agents", "workingDirectory"} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate serves SDK requests over the configured streams. Effect disposal
// shuts down SDK-created agents and closes the transport. A `shutdown` response
// is flushed before the root runtime is disposed and the process exits 0; the
// app bin owns root-context disposal for EOF and signals.
func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	hooks := Hooks{}
	if p.Hooks != nil {
		hooks = *p.Hooks
	}
	// Protocol shutdown owns the complete runtime process, so it must await the
	// root lifecycle (including persistence) before exiting.
	input := hooks.Input
	if input == nil {
		input = os.Stdin
	}
	output := hooks.Output
	if output == nil {
		output = os.Stdout
	}
	exit := hooks.Exit
	if exit == nil {
		exit = os.Exit
	}
	observe := hooks.ProcessEvents
	if observe == nil {
		ownFiber := ctx.Fiber()
		observe = func(ctx cordis.Context, input io.Reader) (RuntimeObservation, error) {
			return ObserveRuntime(ctx, func() bool {
				state := ownFiber.State()
				return state == cordis.Unloading || state == cordis.Disposed
			}, input)
		}
	}
	runtime, err := observe(ctx, input)
	if err != nil {
		return err
	}
	// The observer records the end of protocol input, so the transport must read
	// the stream the observer wrapped (DSH observes the same stream the transport
	// consumes).
	input = observedInput(runtime, input)

	transport := protocol.NewLineTransport(input, output)
	server, err := NewServer(ctx, transport, Options{
		MaxTokensAsSuccess: config.MaxTokensAsSuccess,
		StartupWaitMs:      config.StartupWaitMs,
		Runtime:            runtime,
	})
	if err != nil {
		return err
	}
	if _, err := ctx.Provide(ActivationKey, &Activation{Ready: true}); err != nil {
		return err
	}

	// Share one exit task so racing shutdown requests cannot dispose the root
	// or exit the process more than once.
	var exitOnce sync.Once
	disposeAndExit := func() {
		exitOnce.Do(func() {
			_ = transport.Flush()
			_ = ctx.DisposeAll()
			exit(0)
		})
	}

	// `initialize` is the SDK's readiness boundary. This plugin can activate
	// before async sibling Loader entries, so do not advertise a ready runtime
	// until the complete current tree has settled. The Go Loader mounts entries
	// synchronously (activation is a synchronous Plugin.Activate), so there is
	// no post-settlement work to join here (see PARITY deviation 3).
	transport.OnRequest(func(method string, params json.RawMessage) (any, error) {
		result, err := server.HandleRequest(method, params)
		if method == protocol.MethodShutdown && err == nil {
			// Run after the handler result is written; the task then flushes,
			// disposes, and exits.
			go disposeAndExit()
		}
		return result, err
	})

	if _, err := ctx.EffectLabeled("jsonrpc.serve", func() cordis.Effect {
		transport.Start()
		return cordis.Effect{func() {
			_ = server.Shutdown()
			transport.Close()
		}}
	}); err != nil {
		return err
	}
	return nil
}
