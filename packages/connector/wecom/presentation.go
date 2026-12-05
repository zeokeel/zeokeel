// Port of DSH packages/connector/wecom/src/presentation.ts.
//
// The WeCom authorization section the Plugins page shows for each Host view.

package wecom

import (
	uica "github.com/zeokeel/zeokeel/packages/client/ui-connector-account"
	cliaccount "github.com/zeokeel/zeokeel/packages/connector/cli-account"
)

// WECOM_PACKAGE is the npm package whose bundle page carries the
// authorization section.
const WECOM_PACKAGE = PackageName

type text = cliaccount.CliAccountText

// Operations lists the operations the section's buttons start; binding a bot
// reports a notice in the browser that started it.
func Operations(t text) []uica.ConnectorAccountOperation {
	return []uica.ConnectorAccountOperation{
		{Kind: OperationCheck},
		{Kind: OperationConnect, Notice: t("notice.connected", nil)},
	}
}

// Copy writes the section's title and hint, and the prompt after the bundle
// is switched on while unauthorized.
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
	connectCommand = uica.ConnectorAccountCommand{Kind: "start", Operation: OperationConnect}
)

func cancelButton(t text) uica.ConnectorAccountButton {
	return uica.ConnectorAccountButton{Label: t("action.cancel", nil), Command: uica.ConnectorAccountCommand{Kind: "cancel"}, Variant: "ghost"}
}

// connectingButtons are the bound bot's QR-code page and the operation's
// cancel, while an authorization runs.
func connectingButtons(operation *uica.ConnectorOperation, t text) []uica.ConnectorAccountButton {
	buttons := []uica.ConnectorAccountButton{}
	if operation.AuthorizationURL != "" {
		buttons = append(buttons, uica.ConnectorAccountButton{Label: t("action.open", nil), Command: uica.ConnectorAccountCommand{Kind: "open"}, Variant: "primary"})
	}
	if operation.Cancellable {
		buttons = append(buttons, cancelButton(t))
	}
	return buttons
}

// accountOf reads the view's account.
func accountOf(view cliaccount.CliAccountView) WecomAccountState {
	switch account := view.Account.(type) {
	case WecomAccountState:
		return account
	case *WecomAccountState:
		return *account
	}
	return WecomAccountState{}
}

// PresentAccount is the authorization section for one Host view: the phase,
// status, tag, buttons, detail, bound-bot row, and failure guidance.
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
		status := "step.connecting"
		if operation.Phase == PhaseAuthorizing {
			status = "step.authorizing"
		}
		display := uica.ConnectorAccountDisplay{
			Phase: uica.PhaseConnecting, Status: t(status, nil), Badge: t("badge.connecting", nil),
			Buttons: connectingButtons(operation, t), Notes: []uica.ConnectorAccountNote{},
		}
		if operation.AuthorizationURL != "" {
			display.Detail = t("detail.authorizing", nil)
		}
		return display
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
	case "unauthorized":
		connect := connectCommand
		return uica.ConnectorAccountDisplay{
			Phase: uica.PhaseDisconnected, Status: t("status.disconnected", nil), Badge: t("badge.disconnected", nil),
			Buttons: []uica.ConnectorAccountButton{{Label: t("action.connect", nil), Command: connectCommand, Variant: "primary"}}, Connect: &connect,
			Detail: t("detail.disconnected", nil), Notes: []uica.ConnectorAccountNote{}, Failure: failure,
		}
	case "authorized":
		notes := []uica.ConnectorAccountNote{}
		if account.BotID != "" {
			notes = append(notes, uica.ConnectorAccountNote{Text: t("bot.bound", map[string]string{"id": account.BotID})})
		}
		return uica.ConnectorAccountDisplay{
			Phase: uica.PhaseConnected, Status: t("status.connected", nil), Badge: t("badge.connected", nil),
			// Binding again replaces the bot in the CLI's configuration, which the terminal shares, so it asks first.
			Buttons: []uica.ConnectorAccountButton{{
				Label: t("action.rebind", nil), Command: connectCommand,
				Confirm: &uica.ConnectorAccountConfirmation{Title: t("rebind.title", nil), Body: t("rebind.body", nil), Label: t("action.rebind", nil)},
			}},
			Detail: t("detail.connected", nil), Notes: notes, Failure: failure,
		}
	default: // unchecked
		if failed {
			return unavailable(false)
		}
		return uica.ConnectorAccountDisplay{Phase: uica.PhaseChecking, Status: t("status.checking", nil), Buttons: []uica.ConnectorAccountButton{}, Notes: []uica.ConnectorAccountNote{}}
	}
}
