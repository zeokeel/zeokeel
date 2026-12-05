// Port of DSH packages/connector/dingtalk/src/types.ts.
//
// Credential-free DingTalk account and operation views the Plugins page
// presenter reads.

package dingtalk

// DingtalkAccountState is the current dws account as the latest check
// observed it: State is `unchecked` | `not-installed` | `signed-out` |
// `unverified` | `connected` (with the optional UserName and CorpName).
// `not-installed` means the managed dws was missing and the download that
// check started did not finish; `unverified` covers the sign-ins dws itself
// cannot judge.
type DingtalkAccountState struct {
	State string `json:"state"`
	// UserName is the signed-in user's name, when `auth status` reports it.
	UserName string `json:"userName,omitempty"`
	// CorpName is the signed-in user's organization, when `auth status` reports it.
	CorpName string `json:"corpName,omitempty"`
}

// The account operations the Plugins page starts (DingtalkOperationKind).
const (
	OperationCheck   = "check"
	OperationSignIn  = "sign-in"
	OperationSignOut = "sign-out"
)

// DingTalk steps of an operation, besides the Service's `checking` and
// `cancelling` (DingtalkPhase).
const (
	PhaseDownloading = "downloading"
	PhaseAuthorizing = "authorizing"
	PhaseSigningOut  = "signing-out"
)

// The dws commands an operation runs (DingtalkCommand).
const (
	CommandAuthStatus = "auth-status"
	CommandAuthLogin  = "auth-login"
	CommandAuthLogout = "auth-logout"
)
