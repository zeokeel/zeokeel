// Port of DSH packages/connector/dingtalk/src/account.ts.
//
// Check, sign-in, and sign-out of the dws account that the user's terminal
// shares, as the operations `cliAccounts` runs.

package dingtalk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sync"

	cliaccount "github.com/zeokeel/zeokeel/packages/connector/cli-account"
)

// authorizationLink: `auth login --no-browser` prints the authorization link
// alone on an indented stderr line.
var authorizationLink = regexp.MustCompile(`^\s*(https://\S+)\s*$`)

// inconclusive are the `auth status` reasons that dws reports as
// inconclusive rather than signed out.
var inconclusive = map[string]bool{
	"local_state_requires_repair": true, "local_state_unreadable": true, "ciphertext_key_mismatch": true,
	"dek_missing": true, "keychain_unavailable": true,
}

type status struct {
	Authenticated *bool   `json:"authenticated"`
	Reason        *string `json:"reason"`
	UserName      *string `json:"user_name"`
	CorpName      *string `json:"corp_name"`
	CorpID        *string `json:"corp_id"`
	UserID        *string `json:"user_id"`
}

func parseStatus(stdout string) *status {
	var s status
	if json.Unmarshal([]byte(stdout), &s) != nil || s.Authenticated == nil {
		return nil
	}
	return &s
}

func readAccount(s *status) DingtalkAccountState {
	if !*s.Authenticated {
		if s.Reason != nil && inconclusive[*s.Reason] {
			return DingtalkAccountState{State: "unverified"}
		}
		return DingtalkAccountState{State: "signed-out"}
	}
	account := DingtalkAccountState{State: "connected"}
	if s.UserName != nil {
		account.UserName = *s.UserName
	}
	if s.CorpName != nil {
		account.CorpName = *s.CorpName
	}
	return account
}

// readProfile is the `--profile` selector of the signed-in account; both ids
// are required so sign-out never selects a whole organization.
func readProfile(s *status) string {
	if !*s.Authenticated || s.CorpID == nil || s.UserID == nil {
		return ""
	}
	return *s.CorpID + ":" + *s.UserID
}

func exitText(code *int) string {
	if code == nil {
		return "null"
	}
	return fmt.Sprint(*code)
}

func failed(code *int) bool { return code == nil || *code != 0 }

// CreatePerform creates the DingTalk account operations of one plugin
// instance, which share the signed-in account a check found. The returned
// function carries out one operation with dws and publishes the account each
// check observes; it fails when a command fails, `auth status` prints an
// unknown status, a sign-in leaves no signed-in account, or a sign-out finds
// none to sign out.
func CreatePerform() func(kind string, control cliaccount.CliOperationControl, signal context.Context) error {
	// profile is the account the latest check found signed in, kept on the
	// Host because the view carries no account ids.
	var mu sync.Mutex
	profile := ""

	check := func(control cliaccount.CliOperationControl, signal context.Context) (DingtalkAccountState, error) {
		result, err := control.Run(CommandAuthStatus, []string{"auth", "status", "--format", "json"}, signal, nil)
		if err != nil {
			return DingtalkAccountState{}, err
		}
		var s *status
		if !failed(result.ExitCode) {
			s = parseStatus(result.Stdout)
		}
		if s == nil {
			return DingtalkAccountState{}, fmt.Errorf("dingtalk: auth status exited with %s or printed an unknown status", exitText(result.ExitCode))
		}
		account := readAccount(s)
		mu.Lock()
		profile = readProfile(s)
		mu.Unlock()
		control.Publish(account)
		return account, nil
	}

	signIn := func(control cliaccount.CliOperationControl, signal context.Context) error {
		if err := control.Stage(PhaseAuthorizing); err != nil {
			return err
		}
		login, err := control.Run(CommandAuthLogin, []string{"auth", "login", "--no-browser", "--format", "json"}, signal, &cliaccount.CliRunOptions{
			AwaitsUser: true,
			OnLine: func(stream, line string) error {
				if stream == "stderr" {
					if link := authorizationLink.FindStringSubmatch(line); link != nil {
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
			return fmt.Errorf("dingtalk: auth login exited with %s", exitText(login.ExitCode))
		}
		if err := control.Stage("checking"); err != nil {
			return err
		}
		account, err := check(control, signal)
		if err != nil {
			return err
		}
		if account.State != "connected" {
			return errors.New("dingtalk: auth login left no signed-in account")
		}
		return nil
	}

	signOut := func(control cliaccount.CliOperationControl, signal context.Context) error {
		mu.Lock()
		selected := profile
		mu.Unlock()
		if selected == "" {
			return errors.New("dingtalk: no signed-in account to sign out")
		}
		if err := control.Stage(PhaseSigningOut); err != nil {
			return err
		}
		logout, err := control.Run(CommandAuthLogout, []string{"auth", "logout", "--profile", selected}, signal, nil)
		if err != nil {
			return err
		}
		if failed(logout.ExitCode) {
			return fmt.Errorf("dingtalk: auth logout exited with %s", exitText(logout.ExitCode))
		}
		_, err = check(control, signal)
		return err
	}

	return func(kind string, control cliaccount.CliOperationControl, signal context.Context) error {
		switch kind {
		case OperationCheck:
			_, err := check(control, signal)
			return err
		case OperationSignIn:
			return signIn(control, signal)
		case OperationSignOut:
			return signOut(control, signal)
		default:
			return fmt.Errorf("dingtalk: unknown operation %s", kind)
		}
	}
}
