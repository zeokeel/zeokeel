// Port of DSH packages/mcp/mcp-account/src/account.ts.
//
// One connector's MCP server account as the Plugins page shows it: the
// manager's view of the server, with its running authorization as the
// operation, and the page's operations run through the manager.

package mcpaccount

import (
	"errors"
	"fmt"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	ca "github.com/zeokeel/zeokeel/packages/client/ui-connector-account"
	"github.com/zeokeel/zeokeel/packages/util/crypto"
)

// Page operation kinds (DSH McpAccountKind).
const (
	KindConnect = "connect"
	KindSignOut = "sign-out"
	KindRetry   = "retry"
)

func isRunning(phase string) bool {
	return phase != PhaseAuthorized && phase != PhaseCancelled && phase != PhaseFailed
}

// ServerAccount reads one server's account from the MCP manager and runs the
// page's operations through it.
type ServerAccount struct {
	ctx    cordis.Context
	server string

	mu        sync.Mutex
	finished  *ca.ConnectorOperationResult
	listeners map[*func()]bool
}

// NewServerAccount follows server through the manager on ctx.
func NewServerAccount(ctx cordis.Context, server string) *ServerAccount {
	return &ServerAccount{ctx: ctx, server: server, listeners: map[*func()]bool{}}
}

func (a *ServerAccount) manager() (McpManager, error) {
	manager, ok := cordis.Get(a.ctx, McpManagerKey)
	if !ok {
		return nil, errors.New("mcp-account: the mcpManager service is not available")
	}
	return manager, nil
}

// Snapshot returns the server's view, with a running authorization as the
// operation and the latest finished operation. Account is a
// *McpManagedServerView, or nil until the manager lists the server.
func (a *ServerAccount) Snapshot() ca.ConnectorAccountView {
	a.mu.Lock()
	finished := a.finished
	a.mu.Unlock()
	var account *McpManagedServerView
	if manager, err := a.manager(); err == nil {
		for _, view := range manager.List() {
			if view.Name == a.server {
				view := view
				account = &view
				break
			}
		}
	}
	if account == nil {
		return ca.ConnectorAccountView{Result: finished}
	}
	attempt := account.Authorization
	if attempt == nil {
		return ca.ConnectorAccountView{Account: account, Result: finished}
	}
	id := ca.ConnectorOperationID(attempt.ID)
	if isRunning(attempt.Phase) {
		return ca.ConnectorAccountView{Account: account, Operation: &ca.ConnectorOperation{
			ID: id, Kind: KindConnect, Phase: attempt.Phase, Cancellable: true, AuthorizationURL: attempt.AuthorizationURL,
		}}
	}
	if finished == nil {
		outcome := attempt.Phase
		if outcome == PhaseAuthorized {
			outcome = "succeeded"
		}
		finished = &ca.ConnectorOperationResult{ID: id, Kind: KindConnect, Outcome: outcome}
	}
	return ca.ConnectorAccountView{Account: account, Result: finished}
}

// Observe calls listener after each change of the server's status or
// authorization, and after the page's sign-out or restart.
func (a *ServerAccount) Observe(listener func()) func() {
	handle := &listener
	a.mu.Lock()
	a.listeners[handle] = true
	a.mu.Unlock()
	// DSH subscribes with `this.ctx.on('mcp-manager/status', …)`, whose failures
	// `ctx.parallel` aggregates. The kernel can neither enumerate nor aggregate
	// bus listeners, so the subscription goes through the manager's OnStatus,
	// which is the surface the manager's dispatch collects failures from: a
	// panicking page callback is then reported with the dispatch's other
	// failures instead of being contained silently.
	var stop *cordis.Disposer
	if manager, err := a.manager(); err == nil {
		stop, _ = manager.OnStatus(a.ctx, func(name string, _ McpManagedServerStatus) error {
			if name == a.server {
				listener()
			}
			return nil
		})
	}
	return func() {
		a.mu.Lock()
		delete(a.listeners, handle)
		a.mu.Unlock()
		if stop != nil {
			stop.Dispose()
		}
	}
}

// Refresh does nothing: the manager publishes every change of the server.
func (*ServerAccount) Refresh() {}

// Start runs one page operation and returns the authorization attempt's
// identity, or a new identity once a sign-out or restart has finished.
func (a *ServerAccount) Start(kind string) (ca.ConnectorOperationID, error) {
	manager, err := a.manager()
	if err != nil {
		return "", err
	}
	switch kind {
	case KindConnect:
		a.mu.Lock()
		a.finished = nil
		a.mu.Unlock()
		attempt, err := manager.StartAuthorization(a.server)
		if err != nil {
			return "", err
		}
		return ca.ConnectorOperationID(attempt.ID), nil
	case KindSignOut:
		if err := manager.SignOut(a.server); err != nil {
			return "", err
		}
		return a.finish(kind), nil
	case KindRetry:
		if err := manager.Restart(a.server); err != nil {
			return "", err
		}
		return a.finish(kind), nil
	}
	panic(fmt.Sprintf("unreachable McpAccountKind %q", kind))
}

// Cancel cancels the authorization id; the manager ignores other identities.
func (a *ServerAccount) Cancel(id ca.ConnectorOperationID) error {
	manager, err := a.manager()
	if err != nil {
		return err
	}
	return manager.CancelAuthorization(a.server, McpOAuthAttemptID(id))
}

func (a *ServerAccount) finish(kind string) ca.ConnectorOperationID {
	id := ca.ConnectorOperationID(crypto.RandomUUID())
	a.mu.Lock()
	a.finished = &ca.ConnectorOperationResult{ID: id, Kind: kind, Outcome: "succeeded"}
	listeners := make([]func(), 0, len(a.listeners))
	for listener := range a.listeners {
		listeners = append(listeners, *listener)
	}
	a.mu.Unlock()
	for _, listener := range listeners {
		listener()
	}
	return id
}

var (
	connectCommand = ca.ConnectorAccountCommand{Kind: "start", Operation: KindConnect}
	cancelButton   = func() ca.ConnectorAccountButton {
		return ca.ConnectorAccountButton{Label: text("action.cancel"), Command: ca.ConnectorAccountCommand{Kind: "cancel"}, Variant: "ghost"}
	}
)

func connecting(status McpAccountKey, detail LocalizedText, buttons []ca.ConnectorAccountButton) ca.ConnectorAccountDisplay {
	return ca.ConnectorAccountDisplay{Phase: ca.PhaseConnecting, Status: text(status), Badge: text("badge.connecting"), Detail: detail,
		Buttons: buttons, Notes: []ca.ConnectorAccountNote{}}
}

func unavailable(retryable bool, failure *ca.ConnectorAccountFailure) ca.ConnectorAccountDisplay {
	buttons := []ca.ConnectorAccountButton{}
	if retryable {
		buttons = append(buttons, ca.ConnectorAccountButton{Label: text("action.retry"), Command: ca.ConnectorAccountCommand{Kind: "start", Operation: KindRetry}})
	}
	return ca.ConnectorAccountDisplay{Phase: ca.PhaseUnavailable, Status: text("status.unavailable"), Badge: text("badge.unavailable"),
		Detail: text("detail.unavailable"), Buttons: buttons, Notes: []ca.ConnectorAccountNote{}, Failure: failure}
}

func reconnectDetail(reason string, copy McpAccountCopy) LocalizedText {
	switch reason {
	case "rejected":
		return copy.Detail.Rejected
	case "scope":
		return copy.Detail.Scope
	case "expired":
		return text("detail.reconnect.expired")
	case "binding":
		return text("detail.reconnect.binding")
	}
	panic(fmt.Sprintf("unreachable McpAuthorizationReason %q", reason))
}

// Present is what the section shows for one server: the manager's status and
// the latest authorization, in the shared copy and the connector's text.
func Present(view ca.ConnectorAccountView, copy McpAccountCopy) ca.ConnectorAccountDisplay {
	server, _ := view.Account.(*McpManagedServerView)
	if server == nil {
		return ca.ConnectorAccountDisplay{Phase: ca.PhaseChecking, Status: text("status.checking"), Buttons: []ca.ConnectorAccountButton{}, Notes: []ca.ConnectorAccountNote{}}
	}
	attempt := server.Authorization
	phase := ""
	if attempt != nil {
		phase = attempt.Phase
	}
	switch phase {
	case PhaseWaitingBrowser:
		return connecting("status.waiting-browser", copy.Detail.WaitingBrowser, []ca.ConnectorAccountButton{
			{Label: text("action.open"), Command: ca.ConnectorAccountCommand{Kind: "open"}, Variant: "primary"}, cancelButton(),
		})
	case PhaseStarting, PhaseExchanging, PhaseCommitting:
		return connecting("status.authorizing", copy.Detail.Authorizing, []ca.ConnectorAccountButton{cancelButton()})
	}
	var failure *ca.ConnectorAccountFailure
	if phase == PhaseFailed {
		failure = &ca.ConnectorAccountFailure{Text: text("failed")}
	}
	status := server.Status
	switch status.State {
	case "connected":
		signOut := text("action.signOut")
		return ca.ConnectorAccountDisplay{Phase: ca.PhaseConnected, Status: text("status.connected"), Badge: text("badge.connected"),
			Detail: copy.Detail.Connected, Notes: []ca.ConnectorAccountNote{},
			Buttons: []ca.ConnectorAccountButton{
				// Authorizing again changes the account or workspace; the manager
				// keeps the saved grant until the new one is saved.
				{Label: text("action.reauthorize"), Command: connectCommand},
				{Label: signOut, Command: ca.ConnectorAccountCommand{Kind: "start", Operation: KindSignOut},
					Confirm: &ca.ConnectorAccountConfirmation{Title: copy.SignOut.Title, Body: copy.SignOut.Body, Label: signOut}},
			}}
	case "connecting", "reconnecting":
		return connecting("status.connecting", copy.Detail.Connecting, []ca.ConnectorAccountButton{})
	case "waiting-authorization":
		connect := connectCommand
		if status.Reason == "missing" {
			return ca.ConnectorAccountDisplay{Phase: ca.PhaseDisconnected, Status: text("status.disconnected"), Badge: text("badge.disconnected"),
				Detail: copy.Detail.Disconnected, Buttons: []ca.ConnectorAccountButton{{Label: copy.Connect, Command: connectCommand, Variant: "primary"}},
				Connect: &connect, Notes: []ca.ConnectorAccountNote{}, Failure: failure}
		}
		return ca.ConnectorAccountDisplay{Phase: ca.PhaseDisconnected, Status: text("status.reconnect"), Badge: text("badge.reconnect"),
			Detail: reconnectDetail(status.Reason, copy), Buttons: []ca.ConnectorAccountButton{{Label: text("action.reconnect"), Command: connectCommand, Variant: "primary"}},
			Connect: &connect, Notes: []ca.ConnectorAccountNote{}, Failure: failure}
	// A restart recovers a closed server; a credential update or re-enabling
	// the entry recovers the next two.
	case "closed":
		return unavailable(true, failure)
	case "waiting-credentials", "disabled":
		return unavailable(false, failure)
	// Only a Host restart recovers incomplete cleanup.
	case "failed":
		return unavailable(status.Reason != "cleanup" && status.Reason != "unclosed-generation", failure)
	}
	panic(fmt.Sprintf("unreachable McpManagedServerStatus state %q", status.State))
}

// SectionCopy is the section's fixed text: the connector's title and
// activation prompt, under the shared line on where authorization completes.
func SectionCopy(copy McpAccountCopy) ca.ConnectorAccountCopy {
	return ca.ConnectorAccountCopy{Title: copy.Title, Hint: text("hostBrowser"),
		Activation: ca.ConnectorAccountActivation{Title: copy.Activation.Title, Body: copy.Activation.Body, Connect: copy.Connect}}
}
