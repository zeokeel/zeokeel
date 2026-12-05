// Port of DSH packages/client/ui-connector-account/src/types.ts.
//
// Credential-free account views of connector plugins, and what the Plugins
// page receives about them. JSON tags are the wire fields; optional fields are
// omitted when absent.

package uiconnectoraccount

// LocalizedText is DSH `LocalizedText` (@deepseek-ai/dsh-package-manifest): a
// plain string or an object of language → text with at least `en`.
type LocalizedText = any

// ConnectorOperationID identifies one Host-owned account operation across the
// browsers that show the account.
type ConnectorOperationID string

// ConnectorOperation is the account operation in progress; Phase names the
// registrant's own steps.
type ConnectorOperation struct {
	ID    ConnectorOperationID `json:"id"`
	Kind  string               `json:"kind"`
	Phase string               `json:"phase"`
	// Cancellable is whether the source cancels the operation in its current phase.
	Cancellable bool `json:"cancellable"`
	// AuthorizationURL is the page the user authorizes in, while the operation waits for one.
	AuthorizationURL string `json:"authorizationUrl,omitempty"`
}

// ConnectorOperationResult is the most recent finished operation, kept until
// another one starts.
type ConnectorOperationResult struct {
	ID ConnectorOperationID `json:"id"`
	// Kind is the operation kind.
	Kind string `json:"kind"`
	// Outcome is 'succeeded' | 'cancelled' | 'failed'.
	Outcome string `json:"outcome"`
	// Failure is the registrant's classified failure, for its own presentation.
	Failure any `json:"failure,omitempty"`
}

// ConnectorAccountView is the complete account view; observers reread it
// after each change.
type ConnectorAccountView struct {
	// Account is the account as the source last published it.
	Account   any                       `json:"account"`
	Operation *ConnectorOperation       `json:"operation,omitempty"`
	Result    *ConnectorOperationResult `json:"result,omitempty"`
}

// Account phases (DSH ConnectorAccountPhase).
const (
	PhaseChecking     = "checking"
	PhaseConnecting   = "connecting"
	PhaseConnected    = "connected"
	PhaseDisconnected = "disconnected"
	PhaseUnavailable  = "unavailable"
)

// ConnectorAccountCommand is what a section button does: kind 'start' (with
// Operation), 'cancel' or 'open'.
//
// Operation has no `omitempty`: the description's `start` branch declares it
// required (`{kind: 'start', operation: string}`), so the key is always on the
// wire; a 'cancel' or 'open' command sends the empty string, which the other
// two branches ignore.
type ConnectorAccountCommand struct {
	Kind      string `json:"kind"`
	Operation string `json:"operation"`
}

// ConnectorAccountConfirmation is the question a button asks before it runs.
type ConnectorAccountConfirmation struct {
	Title LocalizedText `json:"title"`
	Body  LocalizedText `json:"body"`
	// Label is the confirm button's label.
	Label LocalizedText `json:"label"`
}

// ConnectorAccountButton is one button in the section.
type ConnectorAccountButton struct {
	Label   LocalizedText           `json:"label"`
	Command ConnectorAccountCommand `json:"command"`
	// Variant is 'primary' | 'ghost'; empty defaults to an outline button.
	Variant string                        `json:"variant,omitempty"`
	Confirm *ConnectorAccountConfirmation `json:"confirm,omitempty"`
}

// ConnectorAccountNote is one extra row under the status line.
type ConnectorAccountNote struct {
	Text   LocalizedText           `json:"text"`
	Button *ConnectorAccountButton `json:"button,omitempty"`
}

// ConnectorAccountFailure is a failed operation as the section reports it.
type ConnectorAccountFailure struct {
	// Text is the registrant's recovery guidance.
	Text LocalizedText `json:"text"`
	// Details are untranslated diagnostic items shown after the guidance.
	Details []string `json:"details,omitempty"`
}

// ConnectorAccountDisplay is what the section shows for the current view.
type ConnectorAccountDisplay struct {
	Phase  string        `json:"phase"`
	Status LocalizedText `json:"status"`
	// Badge is the tag beside the bundle title; absent while nothing is settled.
	Badge   LocalizedText            `json:"badge,omitempty"`
	Buttons []ConnectorAccountButton `json:"buttons"`
	// Connect is what Connect in the activation prompt starts (kind 'start').
	Connect *ConnectorAccountCommand `json:"connect,omitempty"`
	Detail  LocalizedText            `json:"detail,omitempty"`
	Notes   []ConnectorAccountNote   `json:"notes"`
	Failure *ConnectorAccountFailure `json:"failure,omitempty"`
}

// ConnectorAccountActivation is the prompt after the bundle is switched on
// while the account is disconnected.
type ConnectorAccountActivation struct {
	Title   LocalizedText `json:"title"`
	Body    LocalizedText `json:"body"`
	Connect LocalizedText `json:"connect"`
}

// ConnectorAccountCopy is the section's fixed text.
type ConnectorAccountCopy struct {
	Title LocalizedText `json:"title"`
	// Hint is the line under the section.
	Hint       LocalizedText              `json:"hint"`
	Activation ConnectorAccountActivation `json:"activation"`
}

// EntryOperation is the operation in progress, which a browser follows when
// it started it.
type EntryOperation struct {
	ID               ConnectorOperationID `json:"id"`
	AuthorizationURL string               `json:"authorizationUrl,omitempty"`
}

// EntryResult is the most recent finished operation, with the registrant's
// text when it succeeded.
type EntryResult struct {
	ID     ConnectorOperationID `json:"id"`
	Notice LocalizedText        `json:"notice,omitempty"`
}

// ConnectorAccountEntry is one registered account as the Plugins page
// receives it.
type ConnectorAccountEntry struct {
	Key         string                  `json:"key"`
	PackageName string                  `json:"packageName,omitempty"`
	Copy        ConnectorAccountCopy    `json:"copy"`
	Display     ConnectorAccountDisplay `json:"display"`
	Operation   *EntryOperation         `json:"operation,omitempty"`
	Result      *EntryResult            `json:"result,omitempty"`
}

// ConnectorAccountsView is every registered account, as each change
// publishes it.
type ConnectorAccountsView struct {
	Accounts []ConnectorAccountEntry `json:"accounts"`
}

// ConnectorAccountSource is the account a registration exposes to the page.
type ConnectorAccountSource interface {
	Snapshot() ConnectorAccountView
	// Observe returns a disposer; the listener runs after each change without
	// starting a check.
	Observe(listener func()) func()
	// Refresh starts a check unless an operation runs.
	Refresh()
	// Start returns the started operation's identity, at once or after the
	// source has started the operation.
	Start(kind string) (ConnectorOperationID, error)
	// Cancel returns after the named operation settles, or at once when it is
	// not cancellable.
	Cancel(id ConnectorOperationID) error
}

// ConnectorAccountOperation is one operation a page button may start, with
// the text its success reports in the browser that started it.
type ConnectorAccountOperation struct {
	Kind   string
	Notice LocalizedText
}

// ConnectorAccountRegistration is one connector account, registered with the
// Host's `connectorAccounts`.
type ConnectorAccountRegistration struct {
	// Key is stable and unique among registered accounts.
	Key string
	// PackageName is the npm package whose bundle page carries the section;
	// empty for an account no bundle owns. At most one account per package.
	PackageName string
	Source      ConnectorAccountSource
	// Operations are the operations a page button may start.
	Operations []ConnectorAccountOperation
	Copy       ConnectorAccountCopy
	// Present maps the current view to what the section shows.
	Present func(view ConnectorAccountView) ConnectorAccountDisplay
}
