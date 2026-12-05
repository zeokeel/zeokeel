// Port of DSH packages/connector/feishu/src/presentation.ts.
//
// The Feishu account section the Plugins page shows for each Host view.

package feishu

import (
	uica "github.com/zeokeel/zeokeel/packages/client/ui-connector-account"
	cliaccount "github.com/zeokeel/zeokeel/packages/connector/cli-account"
)

// FEISHU_PACKAGE is the npm package whose bundle page carries the account section.
const FEISHU_PACKAGE = PackageName

type text = cliaccount.CliAccountText

// Operations lists the operations the section's buttons start; each but a
// check reports a notice in the browser that started it.
func Operations(t text) []uica.ConnectorAccountOperation {
	return []uica.ConnectorAccountOperation{
		{Kind: OperationCheck},
		{Kind: OperationLinkApp, Notice: t("notice.app-linked", nil)},
		{Kind: OperationSignIn, Notice: t("notice.connected", nil)},
		{Kind: OperationSignOut, Notice: t("notice.signed-out", nil)},
	}
}

// Copy writes the section's title and hint, and the prompt after the bundle
// is switched on while disconnected.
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
	linkAppCommand = uica.ConnectorAccountCommand{Kind: "start", Operation: OperationLinkApp}
	signInCommand  = uica.ConnectorAccountCommand{Kind: "start", Operation: OperationSignIn}
	signOutCommand = uica.ConnectorAccountCommand{Kind: "start", Operation: OperationSignOut}
)

func step(operation *uica.ConnectorOperation) string {
	if operation.Kind == OperationSignOut {
		return "step.signing-out"
	}
	switch operation.Phase {
	case PhaseDownloading:
		return "step.downloading"
	case PhaseConfiguring:
		return "step.configuring"
	case PhaseAuthorizing:
		return "step.authorizing"
	case PhaseSigningOut:
		return "step.signing-out"
	default: // checking, verifying, cancelling
		return "step.connecting"
	}
}

func cancelButton(t text) uica.ConnectorAccountButton {
	return uica.ConnectorAccountButton{Label: t("action.cancel", nil), Command: uica.ConnectorAccountCommand{Kind: "cancel"}, Variant: "ghost"}
}

// presentOperation is the section while an operation runs: its step, the
// Feishu page and its guidance while waiting there, and cancel.
func presentOperation(operation *uica.ConnectorOperation, t text) uica.ConnectorAccountDisplay {
	current := step(operation)
	buttons := []uica.ConnectorAccountButton{}
	if operation.AuthorizationURL != "" {
		buttons = append(buttons, uica.ConnectorAccountButton{Label: t("action.open", nil), Command: uica.ConnectorAccountCommand{Kind: "open"}, Variant: "primary"})
	}
	if operation.Cancellable {
		buttons = append(buttons, cancelButton(t))
	}
	display := uica.ConnectorAccountDisplay{
		Phase: uica.PhaseConnecting, Status: t(current, nil), Badge: t("badge.connecting", nil), Buttons: buttons, Notes: []uica.ConnectorAccountNote{},
	}
	if operation.AuthorizationURL != "" {
		switch current {
		case "step.configuring":
			display.Detail = t("detail.configuring", nil)
		case "step.authorizing":
			display.Detail = t("detail.authorizing", nil)
		}
	}
	return display
}

// appNotes is the row that names the linked app and replaces it after a
// confirmation.
func appNotes(appID FeishuAppID, t text) []uica.ConnectorAccountNote {
	return []uica.ConnectorAccountNote{{
		Text: t("app.linked", map[string]string{"id": string(appID)}),
		Button: &uica.ConnectorAccountButton{
			Label: t("action.replaceApp", nil), Command: linkAppCommand, Variant: "ghost",
			Confirm: &uica.ConnectorAccountConfirmation{Title: t("replaceApp.title", nil), Body: t("replaceApp.body", nil), Label: t("action.replaceApp", nil)},
		},
	}}
}

// failureOf is the last failed operation's guidance; the Service adds the
// command and exit code.
func failureOf(result *uica.ConnectorOperationResult, t text) *uica.ConnectorAccountFailure {
	if result == nil || result.Outcome != "failed" {
		return nil
	}
	if result.Kind == OperationLinkApp {
		return &uica.ConnectorAccountFailure{Text: t("failed.linkApp", nil)}
	}
	return &uica.ConnectorAccountFailure{Text: t("failed", nil)}
}

func accountOf(view cliaccount.CliAccountView) FeishuAccountState {
	switch account := view.Account.(type) {
	case FeishuAccountState:
		return account
	case *FeishuAccountState:
		return *account
	}
	return FeishuAccountState{}
}

// PresentAccount is the account section for one Host view: the phase,
// status, tag, buttons, detail, linked-app row, and failure guidance.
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
	failure := failureOf(view.Result, t)
	unavailable := func(detail string, notes []uica.ConnectorAccountNote) uica.ConnectorAccountDisplay {
		return uica.ConnectorAccountDisplay{
			Phase: uica.PhaseUnavailable, Status: t("status.unavailable", nil), Badge: t("badge.unavailable", nil),
			Buttons: []uica.ConnectorAccountButton{{Label: t("action.retry", nil), Command: checkCommand}},
			Detail:  t(detail, nil), Notes: notes, Failure: failure,
		}
	}
	account := accountOf(view)
	switch account.State {
	case "not-installed":
		return unavailable("detail.missing", []uica.ConnectorAccountNote{})
	case "unconfigured":
		connect := linkAppCommand
		return uica.ConnectorAccountDisplay{
			Phase: uica.PhaseDisconnected, Status: t("status.disconnected", nil), Badge: t("badge.disconnected", nil),
			Buttons: []uica.ConnectorAccountButton{{Label: t("action.linkApp", nil), Command: linkAppCommand, Variant: "primary"}}, Connect: &connect,
			Detail: t("detail.no-app", nil), Notes: []uica.ConnectorAccountNote{}, Failure: failure,
		}
	case "signed-out":
		connect := signInCommand
		return uica.ConnectorAccountDisplay{
			Phase: uica.PhaseDisconnected, Status: t("status.disconnected", nil), Badge: t("badge.disconnected", nil),
			Buttons: []uica.ConnectorAccountButton{{Label: t("action.signIn", nil), Command: signInCommand, Variant: "primary"}}, Connect: &connect,
			Detail: t("detail.signed-out", nil), Notes: appNotes(account.AppID, t), Failure: failure,
		}
	case "unverified":
		return unavailable("detail.unavailable", appNotes(account.AppID, t))
	case "connected":
		detail := t("detail.connected", nil)
		if account.UserName != "" {
			detail = t("detail.connectedAs", map[string]string{"name": account.UserName})
		}
		return uica.ConnectorAccountDisplay{
			Phase: uica.PhaseConnected, Status: t("status.connected", nil), Badge: t("badge.connected", nil),
			Buttons: []uica.ConnectorAccountButton{{
				Label: t("action.signOut", nil), Command: signOutCommand,
				Confirm: &uica.ConnectorAccountConfirmation{Title: t("signOut.title", nil), Body: t("signOut.body", nil), Label: t("action.signOut", nil)},
			}},
			Detail: detail, Notes: appNotes(account.AppID, t), Failure: failure,
		}
	default: // unchecked
		if view.Result != nil && view.Result.Outcome == "failed" {
			return unavailable("detail.unavailable", []uica.ConnectorAccountNote{})
		}
		return uica.ConnectorAccountDisplay{Phase: uica.PhaseChecking, Status: t("status.checking", nil), Buttons: []uica.ConnectorAccountButton{}, Notes: []uica.ConnectorAccountNote{}}
	}
}
