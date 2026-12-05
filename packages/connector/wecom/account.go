// Port of DSH packages/connector/wecom/src/account.ts.
//
// Check and QR-code binding of the wecom-cli bot that the user's terminal
// shares, as the operations `cliAccounts` runs; binding again replaces it.

package wecom

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	cliaccount "github.com/zeokeel/zeokeel/packages/connector/cli-account"
)

var authorizationLink = regexp.MustCompile(`^\s*(https://\S+)\s*$`)

// `auth show` prints `Status: authorized` or `Status: unauthorized`, then
// `Bot ID: <id>` when a bound bot gives the authorization.
var (
	statusLine = regexp.MustCompile(`(?m)^Status:[ \t]*(authorized|unauthorized)[ \t]*$`)
	botLine    = regexp.MustCompile(`(?m)^Bot ID:[ \t]*(\S+)[ \t]*$`)
)

// Perform carries out one account operation with wecom-cli and publishes the
// authorization each check observes. It fails when a command fails, prints an
// unknown status, or leaves no authorization after a binding.
func Perform(kind string, control cliaccount.CliOperationControl, signal context.Context) error {
	switch kind {
	case OperationCheck:
		_, err := check(control, signal)
		return err
	case OperationConnect:
		return connect(control, signal)
	default:
		return fmt.Errorf("wecom: unknown operation %s", kind)
	}
}

func exitText(code *int) string {
	if code == nil {
		return "null"
	}
	return fmt.Sprint(*code)
}

func exited(code *int) bool { return code == nil || *code != 0 }

// connect binds a bot through the CLI's QR-code page, then confirms the CLI
// reports it authorized.
func connect(control cliaccount.CliOperationControl, signal context.Context) error {
	if err := control.Stage(PhaseAuthorizing); err != nil {
		return err
	}
	init, err := control.Run(CommandAuthInit, []string{"auth", "init", "--noninteractive", "--no-browser"}, signal, &cliaccount.CliRunOptions{
		AwaitsUser: true,
		OnLine: func(stream, line string) error {
			if stream == "stdout" {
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
	if exited(init.ExitCode) {
		return fmt.Errorf("wecom: auth init exited with %s", exitText(init.ExitCode))
	}
	if err := control.Stage("checking"); err != nil {
		return err
	}
	account, err := check(control, signal)
	if err != nil {
		return err
	}
	if account.State != "authorized" {
		return errors.New("wecom: auth init left no authorization")
	}
	return nil
}

// check reads the authorization state, publishes it, and returns it.
func check(control cliaccount.CliOperationControl, signal context.Context) (WecomAccountState, error) {
	result, err := control.Run(CommandAuthStatus, []string{"auth", "show"}, signal, nil)
	if err != nil {
		return WecomAccountState{}, err
	}
	match := statusLine.FindStringSubmatch(result.Stdout)
	if exited(result.ExitCode) || match == nil {
		return WecomAccountState{}, fmt.Errorf("wecom: auth show exited with %s or printed an unknown status", exitText(result.ExitCode))
	}
	account := WecomAccountState{State: match[1]}
	if account.State == "authorized" {
		if bot := botLine.FindStringSubmatch(result.Stdout); bot != nil {
			account.BotID = bot[1]
		}
	}
	control.Publish(account)
	return account, nil
}
