// Port of DSH packages/experimental/liveshare/src/host/owner-http-routes.ts.
//
// The owner sign-in HTTP surface: the same-origin routes the browser still posts
// to. Share management is the `liveshareShares` Remote, so these routes only
// begin and report the owner's Relay authorization and store the credential it
// returns; every share-management side effect reaches the Gateway through the
// Remote instead.

package liveshare

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/client/connection"
)

// OwnerOperation is one owner operation's captured Relay, revision, and host
// instance.
type OwnerOperation struct {
	// Relay is the address in force when the operation was captured; nil while
	// the owner has saved none.
	Relay         *string
	RelayRevision int
	InstanceKey   string
}

// OwnerHTTPRouteDeps is the host state the owner sign-in routes read.
type OwnerHTTPRouteDeps struct {
	// Context is the owner of the routes (DSH registers through this ctx).
	Context cordis.Context
	// Connection is the Host Connection service the routes register on.
	Connection *connection.HostConnectionService
	// RelayFetch is the Relay transport owned by this share host.
	RelayFetch RelayFetch
	// Tunnel is the worker registration, credential state, and Relay probes.
	Tunnel TunnelSupervision
	// CaptureOwnerOperation captures the Relay, revision, and instance an
	// operation began under.
	CaptureOwnerOperation func() OwnerOperation
	// OwnerOperationCurrent reports whether one captured operation still
	// describes this host's Relay and instance.
	OwnerOperationCurrent func(operation OwnerOperation) bool
	// OwnerAuthorizations are the transactions this host began.
	OwnerAuthorizations *OwnerAuthorizations
	// OwnerCredentialFile is where the Relay-issued credential is written.
	OwnerCredentialFile string
	// StoredCredential is the credential this host holds now.
	StoredCredential func() *StoredOwnerCredential
	// SetStoredCredential replaces the credential this host holds.
	SetStoredCredential func(credential *StoredOwnerCredential)
	// OwnerStateHeld reports whether another running host owns the owner state.
	OwnerStateHeld func() bool
	// Disposed reports whether this host has been disposed.
	Disposed func() bool
}

// shellPageOrigin is the origin recorded for a page whose shell forwards none.
const shellPageOrigin = "dsh-app://app"

// loginStatusAnswer is the status-route answer for one transaction.
func loginStatusAnswer(view OwnerLoginView) any {
	if !view.Known {
		return map[string]any{"status": "failed", "error": "owner-login-expired"}
	}
	if view.Status != LoginViewSettled {
		return map[string]any{"status": "pending"}
	}
	settlement := view.Settlement
	if settlement != nil && settlement.OK && settlement.Identity != nil {
		return map[string]any{"status": "verified", "identity": settlement.Identity}
	}
	code := "owner-login-failed"
	if settlement != nil {
		code = settlement.Error
	}
	return map[string]any{"status": "failed", "error": code}
}

// ownerLoginFailureCode is the owner-facing code for one refused completion.
func ownerLoginFailureCode(refusal OwnerAuthorizationRefusal) string {
	if refusal == RefusalRelayChanged || refusal == RefusalInstanceChanged {
		return "owner-login-mismatch"
	}
	return "owner-login-expired"
}

// RegisterOwnerHTTPRoutes registers the owner sign-in routes on this host's
// Connection.
func RegisterOwnerHTTPRoutes(deps OwnerHTTPRouteDeps) (func(), error) {
	register := func(path string, fetch func(*http.Request) (*connection.Response, error)) (func(), error) {
		return deps.Connection.RegisterFetch(deps.Context, connection.ConnectionFetchRoute{
			Path: path, Methods: []connection.ConnectionFetchMethod{http.MethodPost},
			RequestBody: connection.BodyBuffered, Fetch: fetch,
		})
	}
	disposers := []func(){}
	cleanup := func() {
		for i := len(disposers) - 1; i >= 0; i-- {
			disposers[i]()
		}
	}
	registerRoute := func(path string, fetch func(*http.Request) (*connection.Response, error)) error {
		dispose, err := register(path, fetch)
		if err != nil {
			return err
		}
		disposers = append(disposers, dispose)
		return nil
	}
	storeOwnerCredential := func(ctx context.Context, operation OwnerOperation, credential string) (OwnerIdentityStatus, string) {
		// A credential posted with no address in force belongs to a
		// configuration this host no longer has.
		if !deps.OwnerOperationCurrent(operation) || operation.Relay == nil {
			return OwnerIdentityStatus{}, "owner-login-mismatch"
		}
		relay := *operation.Relay
		held := deps.StoredCredential()
		var previous *string
		if held != nil && held.Relay == relay {
			previous = held.ExpiresAt
		}
		committed := &StoredOwnerCredential{Relay: relay, Credential: credential}
		if decoded := DecodeOwnerCredential(credential); decoded != nil {
			committed.ExpiresAt = decoded.ExpiresAt
			committed.DisplayName = decoded.DisplayName
			committed.SubjectID = decoded.SubjectID
			committed.AvatarURL = decoded.AvatarURL
		}
		if err := SaveOwnerCredential(deps.OwnerCredentialFile, *committed); err != nil {
			return OwnerIdentityStatus{}, "owner-credential-unavailable"
		}
		deps.SetStoredCredential(committed)
		deps.Tunnel.FactsFor(relay)
		ownsState := !deps.OwnerStateHeld()
		if ownsState {
			_ = deps.Tunnel.ProbeRelayCredentialSupport(ctx, relay)
		}
		var claim *ClaimOutcome
		if ownsState {
			claim, _ = deps.Tunnel.ClaimOwnedShares(ctx, relay, deps.Tunnel.CredentialForRelay(relay, committed))
			deps.Tunnel.ReregisterOfflineShares(relay, *committed)
		}
		var renewed *bool
		if previous == nil || (committed.ExpiresAt != nil && *committed.ExpiresAt > *previous) {
			value := true
			renewed = &value
		}
		status := deps.Tunnel.OwnerIdentityStatus(relay, OwnerIdentityOptions{Renewed: renewed, Claim: claim}, committed)
		return status, ""
	}
	if err := registerRoute("/api/liveshare.ownerCredential", func(request *http.Request) (*connection.Response, error) {
		operation := deps.CaptureOwnerOperation()
		input, ok := ReadJSONBody(request)
		record, isRecord := input.(map[string]any)
		if !ok || !isRecord || record == nil {
			return JSON(map[string]any{"error": "invalid-credential"}, 400), nil
		}
		credential, _ := record["credential"].(string)
		if credential == "" {
			return JSON(map[string]any{"error": "invalid-credential"}, 400), nil
		}
		status, failure := storeOwnerCredential(request.Context(), operation, credential)
		if failure == "" {
			return JSON(status, 200), nil
		}
		code := 500
		if failure == "owner-login-mismatch" {
			code = 403
		}
		return JSON(map[string]any{"error": failure}, code), nil
	}); err != nil {
		return nil, err
	}
	registerOwnerJSONRoute := func(path string, handle func(input map[string]any, request *http.Request) (*connection.Response, error)) error {
		return registerRoute(path, func(request *http.Request) (*connection.Response, error) {
			input, ok := ReadJSONBody(request)
			record, isRecord := input.(map[string]any)
			if !ok || !isRecord || record == nil {
				return JSON(map[string]any{"error": "invalid-json"}, 400), nil
			}
			return handle(record, request)
		})
	}
	if err := registerOwnerJSONRoute("/api/liveshare.ownerLoginStart", func(_ map[string]any, request *http.Request) (*connection.Response, error) {
		operation := deps.CaptureOwnerOperation()
		if operation.Relay == nil {
			return JSON(map[string]any{"error": "owner-login-unavailable", "reason": "relay-required"}, 409), nil
		}
		transaction := deps.OwnerAuthorizations.Begin(*operation.Relay, operation.InstanceKey, shellOriginOf(request))
		authorizeURL, err := OwnerAuthorizeURL(transaction.Relay, transaction.State, transaction.Challenge,
			transaction.InstanceKey, transaction.Origin)
		if err != nil {
			return JSON(map[string]any{"error": "owner-login-unavailable", "reason": "invalid-relay"}, 409), nil
		}
		return JSON(map[string]any{
			"state":        transaction.State,
			"expiresAt":    transaction.ExpiresAt.UTC().Format("2006-01-02T15:04:05.000Z"),
			"authorizeUrl": authorizeURL,
		}, 200), nil
	}); err != nil {
		return nil, err
	}
	exchangeCode := func(ctx context.Context, operation OwnerOperation, completed CompletedOwnerAuthorization, code string) OwnerLoginSettlement {
		body, _ := json.Marshal(map[string]any{"code": code, "code_verifier": completed.Verifier, "instanceKey": completed.InstanceKey})
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, completed.Relay+"/__liveshare/owner-credential", bytes.NewReader(body))
		if err != nil {
			return RefusedOwnerLogin("owner-login-failed")
		}
		request.Header.Set("content-type", "application/json")
		response, err := deps.RelayFetch(ctx, request)
		if err != nil {
			return RefusedOwnerLogin("owner-login-failed")
		}
		defer response.Body.Close()
		raw, err := readAll(response.Body)
		if err != nil {
			return RefusedOwnerLogin("owner-login-failed")
		}
		var answer map[string]any
		if err := json.Unmarshal(raw, &answer); err != nil {
			return RefusedOwnerLogin("owner-login-failed")
		}
		// The transaction and Relay code are spent; a changed configuration
		// requires a fresh authorization.
		if !deps.OwnerOperationCurrent(operation) {
			return RefusedOwnerLogin("owner-login-mismatch")
		}
		credential, _ := answer["credential"].(string)
		if credential == "" {
			if answer["error"] == "code-replayed" {
				return RefusedOwnerLogin("owner-login-replayed")
			}
			return RefusedOwnerLogin("owner-login-failed")
		}
		status, failure := storeOwnerCredential(ctx, operation, credential)
		if failure != "" {
			return RefusedOwnerLogin(failure)
		}
		return VerifiedOwnerLogin(status)
	}
	collectionsMu := sync.Mutex{}
	collecting := map[string]bool{}
	collectCode := func(ctx context.Context, transaction OwnerAuthorizationTransaction) {
		collectionsMu.Lock()
		if collecting[transaction.State] {
			collectionsMu.Unlock()
			return
		}
		collecting[transaction.State] = true
		collectionsMu.Unlock()
		defer func() {
			collectionsMu.Lock()
			delete(collecting, transaction.State)
			collectionsMu.Unlock()
		}()
		operation := deps.CaptureOwnerOperation()
		body, _ := json.Marshal(map[string]any{"state": transaction.State, "instanceKey": transaction.InstanceKey})
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, transaction.Relay+"/__liveshare/owner-login-poll", bytes.NewReader(body))
		if err != nil {
			return
		}
		request.Header.Set("content-type", "application/json")
		response, err := deps.RelayFetch(ctx, request)
		if err != nil {
			return
		}
		defer response.Body.Close()
		if response.StatusCode >= 500 {
			return
		}
		if response.StatusCode < 200 || response.StatusCode > 299 {
			deps.OwnerAuthorizations.Settle(transaction.State, RefusedOwnerLogin("owner-login-failed"))
			return
		}
		raw, err := readAll(response.Body)
		if err != nil {
			return
		}
		var polled map[string]any
		if err := json.Unmarshal(raw, &polled); err != nil {
			return
		}
		// The Relay also answers `expired` before the browser first opens the
		// link; only the Host's own deadline expires a live attempt.
		if polled["status"] == "pending" || polled["status"] == "expired" {
			return
		}
		code, _ := polled["code"].(string)
		if polled["status"] != "issued" || code == "" {
			deps.OwnerAuthorizations.Settle(transaction.State, RefusedOwnerLogin("owner-login-failed"))
			return
		}
		outcome := OwnerAuthorizationOutcome{Code: RefusalRelayChanged}
		if operation.Relay != nil {
			outcome = deps.OwnerAuthorizations.Complete(transaction.State, *operation.Relay, operation.InstanceKey)
		}
		if !outcome.OK {
			deps.OwnerAuthorizations.Settle(transaction.State, RefusedOwnerLogin(ownerLoginFailureCode(outcome.Code)))
			return
		}
		deps.OwnerAuthorizations.Settle(transaction.State, exchangeCode(ctx, operation, outcome.Completed, code))
	}
	if err := registerOwnerJSONRoute("/api/liveshare.ownerLoginStatus", func(input map[string]any, request *http.Request) (*connection.Response, error) {
		state, _ := input["state"].(string)
		if state == "" {
			return JSON(map[string]any{"error": "invalid-status"}, 400), nil
		}
		origin := shellOriginOf(request)
		view := deps.OwnerAuthorizations.Read(state, origin)
		if view.Status == LoginViewAwaitingCode && view.Transaction != nil {
			collectCode(request.Context(), *view.Transaction)
		}
		return JSON(loginStatusAnswer(deps.OwnerAuthorizations.Read(state, origin)), 200), nil
	}); err != nil {
		return nil, err
	}
	if err := registerOwnerJSONRoute("/api/liveshare.ownerLoginCancel", func(input map[string]any, _ *http.Request) (*connection.Response, error) {
		state, _ := input["state"].(string)
		if state == "" {
			return JSON(map[string]any{"error": "invalid-cancel"}, 400), nil
		}
		// Best effort by design: an attempt this host no longer holds is
		// already unredeemable.
		return JSON(map[string]any{"cancelled": deps.OwnerAuthorizations.Cancel(state)}, 200), nil
	}); err != nil {
		return nil, err
	}
	return cleanup, nil
}

// shellOriginOf is the origin a page's request is bound to.
func shellOriginOf(request *http.Request) string {
	if origin := request.Header.Get("origin"); origin != "" {
		return origin
	}
	return shellPageOrigin
}
