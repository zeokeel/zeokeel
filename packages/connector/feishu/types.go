// Port of DSH packages/connector/feishu/src/types.ts.
//
// Credential-free Feishu account and operation views the Plugins page
// presenter reads.

package feishu

// FeishuAppID is the Feishu app the CLI's default configuration uses, as
// `auth status` reports it (DSH Branded<'FeishuAppId'>).
type FeishuAppID string

// FeishuAccountState is the CLI's default account as the latest check
// observed it: State is `unchecked` | `not-installed` | `unconfigured` (no
// AppID), `signed-out` | `unverified` (with AppID), or `connected` (with
// AppID and an optional UserName). `not-installed` means lark-cli was missing
// and the download that check started did not finish.
type FeishuAccountState struct {
	State    string      `json:"state"`
	AppID    FeishuAppID `json:"appId,omitempty"`
	UserName string      `json:"userName,omitempty"`
}

// The account operations the Plugins page starts (FeishuOperationKind).
const (
	OperationCheck   = "check"
	OperationLinkApp = "link-app"
	OperationSignIn  = "sign-in"
	OperationSignOut = "sign-out"
)

// Feishu steps of an operation, besides the Service's `checking` and
// `cancelling` (FeishuPhase).
const (
	PhaseDownloading = "downloading"
	PhaseConfiguring = "configuring"
	PhaseAuthorizing = "authorizing"
	PhaseVerifying   = "verifying"
	PhaseSigningOut  = "signing-out"
)

// The lark-cli commands an operation runs (FeishuCommand).
const (
	CommandConfigInit = "config-init"
	CommandAuthStatus = "auth-status"
	CommandAuthLogin  = "auth-login"
	CommandAuthLogout = "auth-logout"
)
