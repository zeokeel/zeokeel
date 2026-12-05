// Port of DSH packages/connector/tencent-meeting/src/presentation.ts.
//
// The Tencent Meeting account section the Plugins page shows for each Host view.

package tencentmeeting

import (
	uica "github.com/zeokeel/zeokeel/packages/client/ui-connector-account"
	cliaccount "github.com/zeokeel/zeokeel/packages/connector/cli-account"
)

// TENCENT_MEETING_PACKAGE is the npm package whose bundle page carries the
// account section.
const TENCENT_MEETING_PACKAGE = PackageName

type text = cliaccount.CliAccountText

// Operations lists the operations the section's buttons start; signing in
// and out report a notice in the browser that started them.
func Operations(t text) []uica.ConnectorAccountOperation {
	return []uica.ConnectorAccountOperation{
		{Kind: OperationCheck},
		{Kind: OperationSignIn, Notice: t("notice.connected", nil)},
		{Kind: OperationSignOut, Notice: t("notice.signed-out", nil)},
	}
}

// Copy writes the section's title and hint, and the prompt after the bundle
// is switched on while signed out.
func Copy(t text) uica.ConnectorAccountCopy {
	return uica.ConnectorAccountCopy{
		Title: t("section.title", nil),
		Hint:  t("hint", nil),
		Activation: uica.ConnectorAccountActivation{
			Title: t("activation.title", nil), Body: t("activation.body", nil), Connect: t("action.connect", nil),
		},
	}
}

var (
	checkCommand   = uica.ConnectorAccountCommand{Kind: "start", Operation: OperationCheck}
	signInCommand  = uica.ConnectorAccountCommand{Kind: "start", Operation: OperationSignIn}
	signOutCommand = uica.ConnectorAccountCommand{Kind: "start", Operation: OperationSignOut}
)

func cancelButton(t text) uica.ConnectorAccountButton {
	return uica.ConnectorAccountButton{Label: t("action.cancel", nil), Command: uica.ConnectorAccountCommand{Kind: "cancel"}, Variant: "ghost"}
}

func step(operation *uica.ConnectorOperation) string {
	if operation.Kind == OperationSignOut {
		return "step.signing-out"
	}
	if operation.Phase == PhaseAuthorizing {
		return "step.authorizing"
	}
	return "step.connecting"
}

// presentOperation is the section while a sign-in or sign-out runs: its step,
// the authorization page while waiting there, and cancel.
func presentOperation(operation *uica.ConnectorOperation, t text) uica.ConnectorAccountDisplay {
	authorizing := step(operation) == "step.authorizing" && operation.AuthorizationURL != ""
	buttons := []uica.ConnectorAccountButton{}
	if authorizing {
		buttons = append(buttons, uica.ConnectorAccountButton{Label: t("action.open", nil), Command: uica.ConnectorAccountCommand{Kind: "open"}, Variant: "primary"})
	}
	if operation.Cancellable {
		buttons = append(buttons, cancelButton(t))
	}
	display := uica.ConnectorAccountDisplay{
		Phase: uica.PhaseConnecting, Status: t(step(operation), nil), Badge: t("badge.connecting", nil), Buttons: buttons, Notes: []uica.ConnectorAccountNote{},
	}
	if authorizing {
		display.Detail = t("detail.authorizing", nil)
	}
	return display
}

func accountOf(view cliaccount.CliAccountView) TencentMeetingAccountState {
	switch account := view.Account.(type) {
	case TencentMeetingAccountState:
		return account
	case *TencentMeetingAccountState:
		return *account
	}
	return TencentMeetingAccountState{}
}

// PresentAccount is the account section for one Host view: the phase,
// status, tag, buttons, detail, and failure guidance.
func PresentAccount(view cliaccount.CliAccountView, t text) uica.ConnectorAccountDisplay {
	operation := view.Operation
	if operation != nil && operation.Kind == OperationCheck {
		status := "status.checking"
		if operation.Phase == PhaseDownloading {
			status = "step.downloading"
		}
		buttons := []uica.ConnectorAccountButton{}
		if operation.Cancellable {
			buttons = append(buttons, cancelButton(t))
		}
		return uica.ConnectorAccountDisplay{Phase: uica.PhaseChecking, Status: t(status, nil), Buttons: buttons, Notes: []uica.ConnectorAccountNote{}}
	}
	if operation != nil {
		return presentOperation(operation, t)
	}
	failed := view.Result != nil && view.Result.Outcome == "failed"
	// The Service adds the failed command and its exit code.
	var failure *uica.ConnectorAccountFailure
	if failed {
		failure = &uica.ConnectorAccountFailure{Text: t("failed", nil)}
	}
	unavailable := func(missing bool) uica.ConnectorAccountDisplay {
		detail := "detail.unavailable"
		if missing {
			detail = "detail.missing"
		}
		return uica.ConnectorAccountDisplay{
			Phase: uica.PhaseUnavailable, Status: t("status.unavailable", nil), Badge: t("badge.unavailable", nil),
			Buttons: []uica.ConnectorAccountButton{{Label: t("action.retry", nil), Command: checkCommand}},
			Detail:  t(detail, nil), Notes: []uica.ConnectorAccountNote{}, Failure: failure,
		}
	}
	account := accountOf(view)
	switch account.State {
	case "not-installed":
		return unavailable(true)
	case "unverified":
		return unavailable(false)
	case "signed-out":
		connect := signInCommand
		return uica.ConnectorAccountDisplay{
			Phase: uica.PhaseDisconnected, Status: t("status.disconnected", nil), Badge: t("badge.disconnected", nil),
			Buttons: []uica.ConnectorAccountButton{{Label: t("action.connect", nil), Command: signInCommand, Variant: "primary"}}, Connect: &connect,
			Detail: t("detail.disconnected", nil), Notes: []uica.ConnectorAccountNote{}, Failure: failure,
		}
	case "connected":
		return uica.ConnectorAccountDisplay{
			Phase: uica.PhaseConnected, Status: t("status.connected", nil), Badge: t("badge.connected", nil),
			Buttons: []uica.ConnectorAccountButton{{
				Label: t("action.signOut", nil), Command: signOutCommand,
				Confirm: &uica.ConnectorAccountConfirmation{Title: t("signOut.title", nil), Body: t("signOut.body", nil), Label: t("action.signOut", nil)},
			}},
			Detail: t("detail.connected", map[string]string{"name": account.UserName}), Notes: []uica.ConnectorAccountNote{}, Failure: failure,
		}
	default: // unchecked
		if failed {
			return unavailable(false)
		}
		return uica.ConnectorAccountDisplay{Phase: uica.PhaseChecking, Status: t("status.checking", nil), Buttons: []uica.ConnectorAccountButton{}, Notes: []uica.ConnectorAccountNote{}}
	}
}
