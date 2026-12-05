// Port of DSH packages/connector/tencent-meeting/src/account.ts.
//
// Check, sign-in, and sign-out of the default tmeet account that the user's
// terminal shares, as the operations `cliAccounts` runs.

package tencentmeeting

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	cliaccount "github.com/zeokeel/zeokeel/packages/connector/cli-account"
)

var (
	loginLink    = regexp.MustCompile(`^authorize url: (https://\S+)[ \t]*$`)
	signedOut    = regexp.MustCompile(`(?m)^[ \t]*(?:Not logged in|Session has expired)\.`)
	loggedIn     = regexp.MustCompile(`(?m)^Logged in$`)
	refreshGone  = regexp.MustCompile(`(?m)^[ \t]*RefreshToken:[ \t]+expired\b`)
	userNameLine = regexp.MustCompile(`(?m)^[ \t]*UserName:[ \t]+(\S.*?)[ \t]*$`)
)

// readStatus reads the text `auth status` prints; tmeet 1.0.18 has no
// machine-readable status and exits 0 whether or not a user is signed in.
// `Logged in` alone does not show that the server accepts the sign-in: the
// CLI prints the user name only after its user-info request succeeds,
// refreshing the token first when needed. ok is false for output this version
// does not print.
func readStatus(stdout string) (account TencentMeetingAccountState, ok bool) {
	if signedOut.MatchString(stdout) {
		return TencentMeetingAccountState{State: "signed-out"}, true
	}
	if !loggedIn.MatchString(stdout) {
		return TencentMeetingAccountState{}, false
	}
	if refreshGone.MatchString(stdout) {
		return TencentMeetingAccountState{State: "signed-out"}, true
	}
	if name := userNameLine.FindStringSubmatch(stdout); name != nil {
		return TencentMeetingAccountState{State: "connected", UserName: name[1]}, true
	}
	return TencentMeetingAccountState{State: "unverified"}, true
}

// Perform carries out one account operation with tmeet and publishes the
// account each check observes. It fails when a command fails, prints an
// unknown status, or leaves no verified sign-in after a sign-in.
func Perform(kind string, control cliaccount.CliOperationControl, signal context.Context) error {
	switch kind {
	case OperationCheck:
		_, err := check(control, signal)
		return err
	case OperationSignIn:
		return signIn(control, signal)
	case OperationSignOut:
		return signOut(control, signal)
	default:
		return fmt.Errorf("tencent-meeting: unknown operation %s", kind)
	}
}

func exitText(code *int) string {
	if code == nil {
		return "null"
	}
	return fmt.Sprint(*code)
}

func failed(code *int) bool { return code == nil || *code != 0 }

// signIn signs in through the CLI's authorization page, then confirms that
// the server accepts the new sign-in.
func signIn(control cliaccount.CliOperationControl, signal context.Context) error {
	if err := control.Stage(PhaseAuthorizing); err != nil {
		return err
	}
	login, err := control.Run(CommandAuthLogin, []string{"auth", "login", "--no-browser"}, signal, &cliaccount.CliRunOptions{
		AwaitsUser: true,
		OnLine: func(stream, line string) error {
			if stream == "stdout" {
				if link := loginLink.FindStringSubmatch(line); link != nil {
					control.Offer(link[1])
				}
			}
			return nil
		},
	})
	if err != nil {
		return err
	}
	if failed(login.ExitCode) {
		return fmt.Errorf("tencent-meeting: auth login exited with %s", exitText(login.ExitCode))
	}
	if err := control.Stage("checking"); err != nil {
		return err
	}
	account, err := check(control, signal)
	if err != nil {
		return err
	}
	if account.State != "connected" {
		return errors.New("tencent-meeting: auth login left no verified sign-in")
	}
	return nil
}

// signOut clears the default sign-in, which also signs out the user's own
// terminal, then checks again.
func signOut(control cliaccount.CliOperationControl, signal context.Context) error {
	if err := control.Stage(PhaseSigningOut); err != nil {
		return err
	}
	logout, err := control.Run(CommandAuthLogout, []string{"auth", "logout"}, signal, nil)
	if err != nil {
		return err
	}
	if failed(logout.ExitCode) {
		return fmt.Errorf("tencent-meeting: auth logout exited with %s", exitText(logout.ExitCode))
	}
	_, err = check(control, signal)
	return err
}

// check reads the default account, publishes it, and returns it.
func check(control cliaccount.CliOperationControl, signal context.Context) (TencentMeetingAccountState, error) {
	result, err := control.Run(CommandAuthStatus, []string{"auth", "status"}, signal, nil)
	if err != nil {
		return TencentMeetingAccountState{}, err
	}
	var account TencentMeetingAccountState
	ok := false
	if !failed(result.ExitCode) {
		account, ok = readStatus(result.Stdout)
	}
	if !ok {
		return TencentMeetingAccountState{}, fmt.Errorf("tencent-meeting: auth status exited with %s or printed an unknown status", exitText(result.ExitCode))
	}
	control.Publish(account)
	return account, nil
}
