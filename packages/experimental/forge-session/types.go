// Port of DSH packages/experimental/forge-session/src/types.ts.
//
// Session binding vocabulary, the binding plugin record, and the host-only
// projection state.

package forgesession

import (
	"github.com/zeokeel/zeokeel/packages/core/session"
	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// BindingOrigin is how a change request became bound to a Session.
type BindingOrigin string

// Binding origins.
const (
	// OriginCreated: the result of a command a registered rule names as a
	// creation printed its URL.
	OriginCreated BindingOrigin = "created"
	// OriginReferenced: a reference command named it, its result printed its
	// own URL, or a lookup for it found that URL.
	OriginReferenced BindingOrigin = "referenced"
	// OriginDiscovered: a lookup found it for a branch the Session pushed or
	// works on.
	OriginDiscovered BindingOrigin = "discovered"
	// OriginTracked: a caller bound it by URL.
	OriginTracked BindingOrigin = "tracked"
)

// ForgeCommandGroup is subcommands of one kind and the options they accept.
type ForgeCommandGroup struct {
	// Subcommands are subcommand word sequences, such as ["pr","view"].
	Subcommands [][]string
	// ValueOptions take a value: the next word, the text after `=`, or for a
	// one-letter option such as `-R`, the rest of the word.
	ValueOptions []string
	// FlagOptions take no value; a command with any other option names
	// nothing.
	FlagOptions []string
}

// CommandKind is which group of a rule the subcommand belongs to.
type CommandKind string

// Command kinds.
const (
	KindReference  CommandKind = "reference"
	KindAPIRequest CommandKind = "api-request"
)

// ForgeCommandArguments is the parsed words of one reference or API request
// command after its executable.
type ForgeCommandArguments struct {
	Kind CommandKind `json:"kind"`
	// Subcommand is the subcommand words, such as ["pr","view"].
	Subcommand []string `json:"subcommand"`
	// Operands are words after the subcommand that are neither options nor
	// option values.
	Operands []string `json:"operands"`
	// Values are each value option as written, with its value, in command
	// order.
	Values [][2]string `json:"values"`
}

// ForgeCommandSelection is the change request one command names: its URL, or a
// read-only command, starting with the executable, that prints exactly that
// URL.
type ForgeCommandSelection struct {
	// URL is set when the command names the host itself.
	URL *string
	// Lookup is the command line of a lookup that prints the URL.
	Lookup []string
}

// SelectURL builds a selection by URL.
func SelectURL(url string) *ForgeCommandSelection { return &ForgeCommandSelection{URL: &url} }

// SelectLookup builds a selection by lookup command line.
func SelectLookup(words []string) *ForgeCommandSelection {
	return &ForgeCommandSelection{Lookup: words}
}

// ForgeCommandRule is the shell commands of one forge family's CLI that bind
// change requests to the Session that ran them.
type ForgeCommandRule struct {
	// ID is the stable name of the rule, such as `gh`; unique among rules.
	ID string
	// Version is a positive integer the registrant raises whenever the rule
	// classifies something differently.
	Version int
	// Executable is the executable word the rule classifies, such as `gh`.
	Executable string
	// Creates are subcommand word sequences that create a change request and
	// print its URL, such as ["pr","create"].
	Creates [][]string
	// References are subcommands that act on one change request.
	References ForgeCommandGroup
	// APIRequests are subcommands that send a raw API request.
	APIRequests ForgeCommandGroup
	// ChangeRequestPath is a regular expression source matching a change
	// request page path after the repository path, such as `\/pull\/\d+`.
	ChangeRequestPath string
	// URLMembers are JSON member names whose value is the URL of the change
	// request a reference command prints, such as `url`.
	URLMembers []string
	// Select finds the change request one literal reference or API request
	// command names.
	Select func(command ForgeCommandArguments, environment map[string]string) *ForgeCommandSelection
}

// CommandEvidence is binding evidence that a shell command and its result can
// carry.
type CommandEvidence struct {
	// URLs is the origin of the change request URLs the result prints: a nil
	// value means the command prints none of its own.
	URLs *BindingOrigin
	// Pushes says whether the result can report pushed refs.
	Pushes bool
	// Named are change request URLs explicitly selected by URL or by number,
	// repository, and host.
	Named []string
	// Rules are ids of the rules whose commands the command runs.
	Rules []string
}

// BindingRecordAction is the action of one `plugin:forge-session/binding`
// record.
type BindingRecordAction string

// Binding record actions.
const (
	ActionTrack     BindingRecordAction = "track"
	ActionDismiss   BindingRecordAction = "dismiss"
	ActionDiscover  BindingRecordAction = "discover"
	ActionReference BindingRecordAction = "reference"
)

// BindingRecord is the payload of the `plugin:forge-session/binding` record.
type BindingRecord struct {
	// Action is `track`, `dismiss`, `discover`, or `reference`.
	Action BindingRecordAction `json:"action"`
	// URL is the web URL of the change request.
	URL string `json:"url"`
}

// BINDING_RECORD is the plugin record type of binding actions.
const BINDING_RECORD = "plugin:forge-session/binding"

// PendingCommand is one shell call whose result the projection still awaits.
type PendingCommand struct {
	// CallID pairs the call with its result.
	CallID string `json:"callId"`
	// URLs is `created` or `referenced`, nil when the command prints none.
	URLs   *string  `json:"urls"`
	Pushes bool     `json:"pushes"`
	Named  []string `json:"named"`
	Rules  []string `json:"rules"`
}

// BindingState is one change request remembered by the projection, including
// hidden ones.
type BindingState struct {
	// URL is the web URL as first recorded.
	URL string `json:"url"`
	// Origin is how the change request became bound.
	Origin BindingOrigin `json:"origin"`
	// Dismissed says whether a dismissal hides the binding.
	Dismissed bool `json:"dismissed"`
}

// PushedBranch is one branch that a `git push` result reported as updated.
type PushedBranch struct {
	// Remote is the remote as `git push` printed it after `To`.
	Remote string `json:"remote"`
	// Branch is the branch name on the remote.
	Branch string `json:"branch"`
	// Seq is the sequence number of the latest event that reported this
	// branch.
	Seq session.SessionSeq `json:"seq"`
}

// ForgeChangeRequestsState is the host-only projection state.
type ForgeChangeRequestsState struct {
	// Pending are shell calls awaiting their result, in call order.
	Pending []PendingCommand `json:"pending"`
	// Bindings are bound change requests in first-recorded order.
	Bindings []BindingState `json:"bindings"`
	// Pushes are pushed branches, one entry per remote and branch, ordered by
	// latest push.
	Pushes []PushedBranch `json:"pushes"`
}

// SessionChangeRequest is one change request bound to a Session and not
// dismissed, with its latest polling result.
type SessionChangeRequest struct {
	// URL is the web URL as first recorded.
	URL string `json:"url"`
	// Origin is how the change request became bound.
	Origin BindingOrigin `json:"origin"`
	// Ref is the parsed reference, nil when no provider serves the URL.
	Ref *forge.ChangeRequestRef `json:"ref"`
	// Update is the latest polling result, nil before the first poll.
	Update *forge.ChangeRequestUpdate `json:"update"`
}

// SessionChangeRequestsListener receives the complete visible list after a
// binding or provider change, or a polling result.
type SessionChangeRequestsListener func(changeRequests []SessionChangeRequest)

// Config is the deployment settings of `forgeSession`.
type Config struct {
	// DiscoveryTimeoutMs is the deadline for one change request lookup after a
	// push, in milliseconds.
	DiscoveryTimeoutMs float64 `json:"discoveryTimeoutMs"`
}
