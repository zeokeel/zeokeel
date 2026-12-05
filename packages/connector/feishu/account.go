// Port of DSH packages/connector/feishu/src/account.ts.
//
// Check, connection, and sign-out of the CLI's default Feishu account, as
// the operations `cliAccounts` runs. The zod schemas are checked by decoding
// into structs whose required fields are pointers.

package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	cliaccount "github.com/zeokeel/zeokeel/packages/connector/cli-account"
)

var configLink = regexp.MustCompile(`^\s*(https://\S+)\s*$`)

var signedOutStatuses = map[string]bool{"missing": true, "not_configured": true, "needs_refresh": true}

// decode is zod's safeParse over unvalidated JSON: it re-encodes value and
// decodes it into target, failing on a type mismatch.
func decode(value any, target any) bool {
	data, err := json.Marshal(value)
	if err != nil {
		return false
	}
	return json.Unmarshal(data, target) == nil
}

// notConfigured is `{ ok: false, error: { subtype: 'not_configured' } }`.
func notConfigured(value any) bool {
	var v struct {
		OK    *bool `json:"ok"`
		Error *struct {
			Subtype *string `json:"subtype"`
		} `json:"error"`
	}
	return decode(value, &v) && v.OK != nil && !*v.OK && v.Error != nil && v.Error.Subtype != nil && *v.Error.Subtype == "not_configured"
}

type user struct {
	Status    *string `json:"status"`
	Available *bool   `json:"available"`
	Verified  *bool   `json:"verified"`
	UserName  *string `json:"userName"`
	OpenID    *string `json:"openId"`
}

type statusOutput struct {
	AppID      *string `json:"appId"`
	Identities *struct {
		User *user `json:"user"`
	} `json:"identities"`
}

// parseStatus is `Status.parse`.
func parseStatus(value any) (statusOutput, error) {
	var s statusOutput
	if !decode(value, &s) || s.AppID == nil || *s.AppID == "" || s.Identities == nil || s.Identities.User == nil ||
		s.Identities.User.Status == nil || s.Identities.User.Available == nil {
		return s, errors.New("feishu: auth status printed an unexpected account")
	}
	return s, nil
}

type loginLink struct {
	Event                   *string `json:"event"`
	VerificationURIComplete *string `json:"verification_uri_complete"`
}

type loginComplete struct {
	Event      *string   `json:"event"`
	UserOpenID *string   `json:"user_open_id"`
	Missing    *[]string `json:"missing"`
}

type checked struct {
	account FeishuAccountState
	openID  string
}

// Perform carries out one account operation with lark-cli and publishes the
// account each check observes. It fails when a command fails, its output is
// not the expected JSON, or the account it leaves is not the one the
// operation set out to reach.
func Perform(kind string, control cliaccount.CliOperationControl, signal context.Context) error {
	switch kind {
	case OperationCheck:
		_, err := check(control, signal)
		return err
	case OperationLinkApp:
		return linkApp(control, signal)
	case OperationSignIn:
		return signIn(control, signal)
	case OperationSignOut:
		if err := control.Stage(PhaseSigningOut); err != nil {
			return err
		}
		result, err := control.Run(CommandAuthLogout, []string{"auth", "logout", "--json"}, signal, nil)
		if err != nil {
			return err
		}
		if !succeeded(result.ExitCode) {
			return errors.New("feishu: auth logout failed")
		}
		_, err = check(control, signal)
		return err
	default:
		return fmt.Errorf("feishu: unknown operation %s", kind)
	}
}

func succeeded(code *int) bool { return code != nil && *code == 0 }

// linkApp links an app through the CLI's setup page; sign-in is a separate
// operation. An existing configuration, including its sign-ins and any other
// app, is replaced by the app the user creates or chooses.
func linkApp(control cliaccount.CliOperationControl, signal context.Context) error {
	if err := control.Stage(PhaseConfiguring); err != nil {
		return err
	}
	offered := false
	setup, err := control.Run(CommandConfigInit, []string{"config", "init", "--new"}, signal, &cliaccount.CliRunOptions{
		AwaitsUser: true,
		OnLine: func(stream, line string) error {
			if stream == "stderr" && !offered {
				if link := configLink.FindStringSubmatch(line); link != nil {
					offered = control.Offer(link[1])
				}
			}
			return nil
		},
	})
	if err != nil {
		return err
	}
	if !succeeded(setup.ExitCode) {
		return errors.New("feishu: config init failed")
	}
	if err := control.Stage("checking"); err != nil {
		return err
	}
	found, err := check(control, signal)
	if err != nil {
		return err
	}
	if found.account.State == "unconfigured" {
		return errors.New("feishu: config init left no app")
	}
	return nil
}

// signIn signs the configured app's user in, then confirms the CLI's
// default account is that user.
func signIn(control cliaccount.CliOperationControl, signal context.Context) error {
	if err := control.Stage(PhaseAuthorizing); err != nil {
		return err
	}
	var complete *loginComplete
	login, err := control.Run(CommandAuthLogin, []string{"auth", "login", "--json"}, signal, &cliaccount.CliRunOptions{
		AwaitsUser: true,
		OnLine: func(stream, line string) error {
			if stream != "stdout" || !strings.HasPrefix(line, "{") {
				return nil
			}
			var event any
			if err := json.Unmarshal([]byte(line), &event); err != nil {
				return err
			}
			var link loginLink
			if decode(event, &link) && link.Event != nil && *link.Event == "device_authorization" && link.VerificationURIComplete != nil {
				control.Offer(*link.VerificationURIComplete)
			}
			var done loginComplete
			if decode(event, &done) && done.Event != nil && *done.Event == "authorization_complete" &&
				done.UserOpenID != nil && *done.UserOpenID != "" && done.Missing != nil {
				complete = &done
			}
			return nil
		},
	})
	if err != nil {
		return err
	}
	// Exit code 3 reports a sign-in that completed without every requested permission.
	partial := login.ExitCode != nil && *login.ExitCode == 3 && complete != nil && len(*complete.Missing) > 0
	if complete == nil || (!succeeded(login.ExitCode) && !partial) {
		return errors.New("feishu: auth login did not complete")
	}
	if err := control.Stage(PhaseVerifying); err != nil {
		return err
	}
	found, err := check(control, signal)
	if err != nil {
		return err
	}
	if found.account.State != "connected" || found.openID != *complete.UserOpenID {
		return errors.New("feishu: sign-in did not verify")
	}
	return nil
}

// check reads the default account, publishes what it shows, and returns it
// with the signed-in user's id.
func check(control cliaccount.CliOperationControl, signal context.Context) (checked, error) {
	args := []string{"auth", "status", "--verify", "--json"}
	result, err := control.Run(CommandAuthStatus, args, signal, nil)
	if err != nil {
		return checked{}, err
	}
	if !succeeded(result.ExitCode) {
		value, err := ParseJSON(args, result.Stderr)
		if err != nil {
			return checked{}, err
		}
		if !notConfigured(value) {
			return checked{}, errors.New("feishu: auth status failed")
		}
		return record(control, FeishuAccountState{State: "unconfigured"}, ""), nil
	}
	value, err := ParseJSON(args, result.Stdout)
	if err != nil {
		return checked{}, err
	}
	status, err := parseStatus(value)
	if err != nil {
		return checked{}, err
	}
	appID := FeishuAppID(*status.AppID)
	u := status.Identities.User
	var account FeishuAccountState
	if *u.Available && u.Verified != nil && *u.Verified {
		account = FeishuAccountState{State: "connected", AppID: appID}
		if u.UserName != nil {
			account.UserName = *u.UserName
		}
	} else if signedOutStatuses[*u.Status] {
		account = FeishuAccountState{State: "signed-out", AppID: appID}
	} else {
		account = FeishuAccountState{State: "unverified", AppID: appID}
	}
	openID := ""
	if u.OpenID != nil {
		openID = *u.OpenID
	}
	return record(control, account, openID), nil
}

func record(control cliaccount.CliOperationControl, account FeishuAccountState, openID string) checked {
	control.Publish(account)
	return checked{account: account, openID: openID}
}
