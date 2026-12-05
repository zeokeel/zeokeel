// Port of DSH packages/connector/cli-account/src/index.ts.
//
// Host Service of CLI app plugins: a plugin registers its third-party CLI,
// which owns the user's account, once. The Service tells the model the CLI's
// absolute path in runtime context, runs the plugin's account operations one
// at a time, and shows the account on the Plugins page. Each plugin keeps its
// own commands, parsing, and states.

package cliaccount

import (
	"context"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	uica "github.com/zeokeel/zeokeel/packages/client/ui-connector-account"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the Cordis service name (`ctx.cliAccounts`).
const ServiceName = "cliAccounts"

// Key resolves `ctx.cliAccounts`.
var Key = cordis.NewServiceKey[*CliAccounts](ServiceName)

// Name is the plugin name (DSH: the CliAccounts Service class).
const Name = "CliAccounts"

// Inject lists the required services (DSH `static inject`).
var Inject = []string{subprocess.ServiceName, systemprompt.ServiceName}

// Config is the settings that apply to every registered CLI.
var Config = schemastery.Object(
	schemastery.Field("commandTimeoutMs", schemastery.Number().Min(1).Max(timeout.MaxTimerDelayMs).Default(30_000)),
)

// Options is the decoded Config.
type Options struct {
	// CommandTimeoutMs is the deadline in milliseconds for a command that
	// does not wait for the user, including executable lookup.
	CommandTimeoutMs float64 `json:"commandTimeoutMs"`
}

// ParseOptions validates config against Config and applies its defaults.
func ParseOptions(value cordis.Value) (Options, error) {
	return schemastery.Parse[Options](Config, value)
}

// Plugin is the Loader row `@deepseek-ai/dsh-cli-account`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return Name }

// Inject implements cordis.Plugin.
func (Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate provides `cliAccounts`.
func (Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	options, err := ParseOptions(value)
	if err != nil {
		return err
	}
	_, err = ctx.Provide(Key, &CliAccounts{config: options})
	return err
}

// CliAccounts holds what CLI app plugins register: for each plugin, the CLI
// path the model reads in runtime context, the account operations that run
// one at a time, and the account the Plugins page shows.
type CliAccounts struct {
	config Options
}

// CliAccountHandle is a registered account, for the plugin's own reads and
// updates outside an operation.
type CliAccountHandle struct {
	runtime  *CliAccountRuntime
	withdraw *cordis.AsyncDisposer
	once     sync.Once
	err      error
}

// Snapshot reads the account, the active operation, and the last result.
func (h *CliAccountHandle) Snapshot() CliAccountView { return h.runtime.Snapshot() }

// Publish replaces the account the view reports and notifies subscribers.
func (h *CliAccountHandle) Publish(account any) { h.runtime.Publish(account) }

// Refresh starts a check unless an operation already runs or the account is withdrawn.
func (h *CliAccountHandle) Refresh() { h.runtime.Refresh() }

// Dispose withdraws the account before the plugin unloads: removes it from
// the Plugins page, cancels the active operation, waits for it and for the
// CLI processes it started, then removes the CLI path context. Unloading the
// plugin does the same. Every call returns the first call's result.
func (h *CliAccountHandle) Dispose() error {
	h.once.Do(func() { h.err = h.withdraw.DisposeBlocking(context.Background()) })
	return h.err
}

// Register registers the calling plugin's CLI and account: it adds the CLI's
// absolute path to required runtime context, runs the plugin's account
// operations one at a time, and shows the account on the Plugins page while
// `connectorAccounts` is loaded. With a Prepare step, the path stays out of
// runtime context while the step reports that something is missing, and each
// check first runs the step; a check that starts with nothing missing
// replaces an account the step left Unprepared with the registration's first
// account. The registration belongs to caller (DSH: the calling plugin's
// `this.ctx`): unloading it withdraws the registration, after the active
// operation and the CLI processes it started have stopped. It fails when the
// runtime-context name `<name>:cli` is already registered.
func (s *CliAccounts) Register(caller cordis.Context, registration CliAccountRegistration) (*CliAccountHandle, error) {
	runner, err := cordis.Require(caller, subprocess.Key)
	if err != nil {
		return nil, err
	}
	prompt, err := cordis.Require(caller, systemprompt.Key)
	if err != nil {
		return nil, err
	}
	name, packageName, cli, prepare := registration.Name, registration.PackageName, registration.Cli, registration.Prepare
	text := AccountText(registration.Dictionaries)
	var runtime *CliAccountRuntime
	runtime = NewCliAccountRuntime(CliAccountRuntimeOptions{
		Name:               name,
		Account:            registration.Account,
		Check:              registration.Check,
		Cancellable:        registration.Cancellable,
		AuthorizationHosts: registration.AuthorizationHosts,
		Perform: func(kind string, control CliOperationControl, signal context.Context) error {
			if kind == registration.Check && prepare != nil {
				if !prepare.Ready() {
					if err := control.Stage(prepare.Phase); err != nil {
						return err
					}
					if err := prepare.Run(signal); err != nil {
						control.Publish(prepare.Unprepared)
						return err
					}
					if err := control.Stage("checking"); err != nil {
						return err
					}
				}
				// Nothing is missing here, so `unprepared` from an earlier
				// step must not outlast a check that publishes nothing.
				if sameAccount(runtime.Snapshot().Account, prepare.Unprepared) {
					control.Publish(registration.Account)
				}
			}
			return registration.Perform(kind, control, signal)
		},
		Executor: NewCliCommandExecutor(runner, CliCommandExecutorOptions{
			Program: cli.Program, Executable: cli.Executable, CommandTimeoutMs: s.config.CommandTimeoutMs,
		}),
		Logger: caller.Logger(),
	})
	var operations []uica.ConnectorAccountOperation
	if registration.Operations != nil {
		operations = registration.Operations(text)
	}
	var copy uica.ConnectorAccountCopy
	if registration.Copy != nil {
		copy = registration.Copy(text)
	}
	present := func(view uica.ConnectorAccountView) uica.ConnectorAccountDisplay {
		display := registration.Present(view, text)
		if display.Failure == nil || view.Result == nil || view.Result.Failure == nil {
			return display
		}
		failure, ok := view.Result.Failure.(CliCommandFailure)
		if !ok {
			return display
		}
		withDetails := *display.Failure
		withDetails.Details = FailureDetails(failure)
		display.Failure = &withDetails
		return display
	}
	var ready func() bool
	if prepare != nil {
		ready = func() bool { return prepare.Ready() }
	}
	// One effect orders the teardown: the page account goes first, then the
	// operation and its processes stop, and the path context goes last.
	var failure error
	withdraw, err := caller.EffectAsyncLabeled("cliAccounts.register("+name+")", func() cordis.AsyncEffect {
		pathContext, err := RegisterCliPathContext(caller, prompt, name+":cli", cli, ready)
		if err != nil {
			failure = err
			runtime.Dispose()
			return nil
		}
		effect := cordis.AsyncEffect{
			func(context.Context) error { pathContext.Dispose(); return nil },
			func(context.Context) error { runtime.Dispose(); return nil },
		}
		page, err := caller.Inject([]string{uica.ServiceName}, func(scope cordis.Context) error {
			accounts, err := cordis.Require(scope, uica.Key)
			if err != nil {
				return err
			}
			var registerFailure error
			if _, err := scope.EffectLabeled(name+": Plugins page account", func() cordis.Effect {
				dispose, err := accounts.Register(uica.ConnectorAccountRegistration{
					Key: packageName, PackageName: packageName, Source: runtime, Operations: operations, Copy: copy, Present: present,
				})
				if err != nil {
					registerFailure = err
					return nil
				}
				return cordis.Effect{dispose}
			}); err != nil {
				return err
			}
			return registerFailure
		})
		if err != nil {
			failure = err
		}
		if page != nil {
			effect = append(effect, func(context.Context) error { return page.Dispose() })
		}
		return effect
	})
	if err != nil {
		runtime.Dispose()
		return nil, err
	}
	if failure != nil {
		_ = withdraw.DisposeBlocking(context.Background())
		return nil, failure
	}
	return &CliAccountHandle{runtime: runtime, withdraw: withdraw}, nil
}

// sameAccount is DSH's `===` on the account object: identity for pointers
// and maps, equality for comparable values.
func sameAccount(a, b any) (same bool) {
	defer func() {
		if recover() != nil {
			same = false
		}
	}()
	return a == b
}
