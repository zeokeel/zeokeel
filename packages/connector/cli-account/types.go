// Port of DSH packages/connector/cli-account/src/types.ts.
//
// What an app plugin registers with `cliAccounts` and gets back: the
// registration, the control its operations receive, the handle, and the
// credential-free account view. The Plugins page display types come from
// packages/client/ui-connector-account. DSH's type parameters (Account, Kind,
// Phase, Command, Key) are `any` / string here.

package cliaccount

import (
	"context"

	uica "github.com/zeokeel/zeokeel/packages/client/ui-connector-account"
)

// LocalizedText is DSH `LocalizedText`: a string or language → text.
type LocalizedText = uica.LocalizedText

// CliCommandFailure is the last command a failed operation ran and its exit
// code.
type CliCommandFailure struct {
	// Command is the plugin's identifier for the command, not its native arguments.
	Command string `json:"command"`
	// ExitCode is the observed exit code; nil when running the command
	// yielded none: executable lookup or spawn failed, the deadline elapsed,
	// the process ended by a signal, its stdout exceeded 1 MiB, or the
	// plugin's OnLine observer failed.
	ExitCode *int `json:"exitCode"`
}

// CliAccountView is the complete account view of a CLI app plugin; observers
// reread it after each change. An operation's phase is one of the plugin's,
// or the Service's own `checking` and `cancelling`; a failed operation that
// ran a command reports that command and its exit code (Result.Failure is a
// CliCommandFailure).
type CliAccountView = uica.ConnectorAccountView

// CliAccountDictionaries are a plugin's Plugins page dictionaries by
// language; English (`en`) is required, as LocalizedText falls back to it.
type CliAccountDictionaries = map[string]map[string]string

// CliAccountText writes one key of the plugin's dictionaries as text in every
// language they hold; each `{name}` placeholder is replaced by params[name]
// and a placeholder without a value stays as written.
type CliAccountText = func(key string, params map[string]string) LocalizedText

// CliOperationControl is what a plugin's operation may do while it runs.
type CliOperationControl interface {
	// Stage enters a phase (the plugin's, or `checking` for a check that
	// follows another step) and withdraws the current link. It returns the
	// cancellation reason after the operation was cancelled.
	Stage(phase string) error
	// Offer offers an authorization link to the page: an HTTPS URL on one of
	// the plugin's authorization hosts or their subdomains, without
	// credentials. An untrusted, malformed, or late link is ignored. It
	// reports whether the page now shows the link.
	Offer(url string) bool
	// Run runs one command of the plugin's CLI and records it, with its exit
	// code, as the operation's failure if the operation then fails. It
	// returns the command's exit code and output whatever the exit code; it
	// fails with the subprocess runtime's error when executable lookup fails
	// or the process cannot spawn, with what OnLine returns, with the cause
	// of signal after it is cancelled, and otherwise with a message naming
	// the command when the deadline elapses, the process ends by a signal,
	// or stdout exceeds 1 MiB.
	Run(command string, args []string, signal context.Context, options *CliRunOptions) (CliCommandResult, error)
	// Publish replaces the account the view reports and notifies subscribers.
	Publish(account any)
}

// CliAccountPreparation is what a plugin puts in place before its account can
// be checked, such as a download of the CLI or of its skills. While Ready
// returns false, the CLI path stays out of runtime context, and each check
// operation enters Phase and awaits Run before the registration's Perform;
// the other operations start Perform at once.
type CliAccountPreparation struct {
	// Phase is the plugin phase the operation is in while Run runs; listed in
	// Cancellable when the page may cancel Run.
	Phase string
	// Unprepared is the account the view reports after Run failed or was
	// cancelled, until a check starts its Perform with nothing missing: that
	// check first replaces it with the registration's Account.
	Unprepared any
	// Ready tells whether everything Run puts in place is there; called
	// before each check and each time required runtime context is assembled.
	Ready func() bool
	// Run puts in place what is missing. A failure fails the operation,
	// unless the operation was cancelled; it is neither logged nor shown.
	// signal is cancelled on cancellation and when the plugin unloads.
	Run func(signal context.Context) error
}

// CliAccountRegistration is one app plugin's CLI, account operations, and
// Plugins page text.
type CliAccountRegistration struct {
	// Name is the plugin's short name, such as `wecom`: the prefix of its
	// errors and log records, and the stem of its runtime-context name
	// `<name>:cli`, which must be unique across plugins.
	Name string
	// PackageName is the plugin's npm package name: its account key on the
	// Plugins page, shown on that package's page.
	PackageName string
	// Cli is the CLI the model runs by its absolute path and the operations
	// run commands of.
	Cli CliPathContext
	// Prepare is what the plugin puts in place before a check; nil when the
	// CLI and what it needs are there from load.
	Prepare *CliAccountPreparation
	// Account is the account before the first check.
	Account any
	// Check is the operation each new Plugins page subscriber starts when none runs.
	Check string
	// Cancellable are the plugin phases in which the page can cancel an
	// operation; `checking` and `cancelling` are never cancellable.
	Cancellable []string
	// AuthorizationHosts are hosts whose HTTPS links, and their subdomains'
	// links, may reach the page, in lowercase ASCII (punycode for IDNs).
	AuthorizationHosts []string
	// Perform carries out one operation. A failure fails it, unless the
	// operation was cancelled; the error is neither logged nor shown, because
	// errors and native output may contain credentials.
	Perform func(kind string, control CliOperationControl, signal context.Context) error
	// Dictionaries are what Operations, Copy, and Present write their text from.
	Dictionaries CliAccountDictionaries
	// Operations lists the operations a page button may start, each with the
	// notice shown after it succeeds. Called once, during registration.
	Operations func(text CliAccountText) []uica.ConnectorAccountOperation
	// Copy writes the fixed text of the account section. Called once, during registration.
	Copy func(text CliAccountText) uica.ConnectorAccountCopy
	// Present maps the current view to what the section shows. For a failed
	// operation that ran a command, write only the failure's Text; the
	// Service sets its Details to that command and exit code.
	Present func(view CliAccountView, text CliAccountText) uica.ConnectorAccountDisplay
}
