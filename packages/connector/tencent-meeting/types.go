// Port of DSH packages/connector/tencent-meeting/src/types.ts.
//
// Credential-free Tencent Meeting account and operation views the Plugins
// page presenter reads.

package tencentmeeting

// TencentMeetingAccountState is the default tmeet account as the latest
// `auth status` observed it: State is `unchecked` | `not-installed` |
// `signed-out` | `unverified` | `connected` (with UserName). `not-installed`
// means the upstream guide was missing and the download that check waited for
// did not finish.
type TencentMeetingAccountState struct {
	State    string `json:"state"`
	UserName string `json:"userName,omitempty"`
}

// The account operations the Plugins page starts (TencentMeetingOperationKind).
const (
	OperationCheck   = "check"
	OperationSignIn  = "sign-in"
	OperationSignOut = "sign-out"
)

// Tencent Meeting steps of an operation, besides the Service's `checking`
// and `cancelling` (TencentMeetingPhase).
const (
	PhaseDownloading = "downloading"
	PhaseAuthorizing = "authorizing"
	PhaseSigningOut  = "signing-out"
)

// The tmeet commands an operation runs (TencentMeetingCommand).
const (
	CommandAuthStatus = "auth-status"
	CommandAuthLogin  = "auth-login"
	CommandAuthLogout = "auth-logout"
)
