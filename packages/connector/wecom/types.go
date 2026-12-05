// Port of DSH packages/connector/wecom/src/types.ts.
//
// Credential-free WeCom authorization and operation views the Plugins page
// presenter reads.

package wecom

// WecomAccountState is the CLI's authorization as the latest `auth show`
// reported it: State is `unchecked` | `not-installed` | `unauthorized` |
// `authorized`. `not-installed` means the upstream guides were missing and the
// download that check waited for did not finish.
type WecomAccountState struct {
	State string `json:"state"`
	// BotID is the bound bot's id, when the CLI reports one with an authorized state.
	BotID string `json:"botId,omitempty"`
}

// The operations the Plugins page starts (WecomOperationKind).
const (
	OperationCheck   = "check"
	OperationConnect = "connect"
)

// WeCom steps of an operation, besides the Service's `checking` and
// `cancelling` (WecomPhase).
const (
	PhaseDownloading = "downloading"
	PhaseAuthorizing = "authorizing"
)

// The wecom-cli commands an operation runs (WecomCommand); a failed operation
// reports its last one with that command's exit code.
const (
	CommandAuthInit   = "auth-init"
	CommandAuthStatus = "auth-status"
)
