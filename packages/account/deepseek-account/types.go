// Port of DSH packages/account/deepseek-account/src/types.ts.
//
// Client-supplied request identity and client-safe account state; credentials
// never cross this projection.

package deepseekaccount

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
)

// AccountClientMetadata is the identity of the requesting UI for one account
// operation; the Host derives Platform request headers from it.
type AccountClientMetadata struct {
	Version string `json:"version"`
	// Locale is the active UI language; only its primary subtag selects the
	// Platform wire locale.
	Locale string `json:"locale"`
	// TimezoneOffsetSeconds is the offset from UTC in seconds, positive east
	// of Greenwich.
	TimezoneOffsetSeconds float64 `json:"timezoneOffsetSeconds"`
}

// UnmarshalJSON is the strict wire codec (`z.strictObject`): every field is
// required and no other field is admitted.
func (m *AccountClientMetadata) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil || fields == nil {
		return fmt.Errorf("client must be an object")
	}
	for key := range fields {
		switch key {
		case "version", "locale", "timezoneOffsetSeconds":
		default:
			return fmt.Errorf("client: unrecognized key %q", key)
		}
	}
	var out AccountClientMetadata
	for key, target := range map[string]any{"version": &out.Version, "locale": &out.Locale, "timezoneOffsetSeconds": &out.TimezoneOffsetSeconds} {
		raw, ok := fields[key]
		if !ok || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return fmt.Errorf("client.%s is required", key)
		}
		if err := json.Unmarshal(raw, target); err != nil {
			return fmt.Errorf("client.%s: %w", key, err)
		}
	}
	*m = out
	return nil
}

// SignInAttemptID is the identity of one local login attempt, unrelated to
// the platform request ID.
type SignInAttemptID = string

// SignInErrorCode is a safe failure code rendered through the caller's locale
// dictionary: `no-response` (fetch returned no Response), `network` (HTTP or
// account-detail retrieval failure), `protocol` (invalid response or
// authorization data), `expired` (authorization expired), `storage` (local
// credential access or commit failed).
type SignInErrorCode = string

// Sign-in error codes.
const (
	ErrorNoResponse SignInErrorCode = "no-response"
	ErrorNetwork    SignInErrorCode = "network"
	ErrorProtocol   SignInErrorCode = "protocol"
	ErrorExpired    SignInErrorCode = "expired"
	ErrorStorage    SignInErrorCode = "storage"
)

// Sign-in attempt phases (SignInAttemptView.phase).
const (
	PhaseInitializing   = "initializing"
	PhaseWaitingBrowser = "waiting-browser"
	PhaseExchanging     = "exchanging"
	PhaseCommitting     = "committing"
	PhaseSucceeded      = "succeeded"
	PhaseCancelled      = "cancelled"
	PhaseExpired        = "expired"
	PhaseFailed         = "failed"
)

// SignInAttemptView is the latest login attempt, including terminal outcomes
// until the next attempt.
type SignInAttemptView struct {
	ID           SignInAttemptID `json:"id"`
	Phase        string          `json:"phase"`
	AuthorizeURL string          `json:"authorizeUrl,omitempty"`
	ExpiresAt    *int64          `json:"expiresAt,omitempty"`
	ErrorCode    SignInErrorCode `json:"errorCode,omitempty"`
}

// AccountLinks are browser destinations derived from the Host's platform
// configuration; they never carry tokens.
type AccountLinks struct {
	UsageURL string `json:"usageUrl"`
	TopUpURL string `json:"topUpUrl"`
}

// Account statuses (AccountView.status).
const (
	StatusSignedOut        = "signed-out"
	StatusCredentialStored = "credential-stored"
)

// AccountView is the client-safe account state. Stored-account presence is
// not a claim that the server has validated its token.
type AccountView struct {
	Status  string             `json:"status"`
	Attempt *SignInAttemptView `json:"attempt"`
	Links   AccountLinks       `json:"links"`
}

// Account update types (AccountUpdate.type).
const (
	UpdateSnapshot           = "snapshot"
	UpdateCredentialsChanged = "credentials-changed"
)

// AccountUpdate is one ordered account stream item; every item carries the
// latest safe state. Initial state and progress use `snapshot`; credential
// writes and removal use `credentials-changed`.
type AccountUpdate struct {
	Type  string      `json:"type"`
	State AccountView `json:"state"`
}

// AccountUserID is the Platform account identifier supplied by the
// current-user endpoint.
type AccountUserID = string

// AccountProfile is the display identity; contacts retain Platform masking.
type AccountProfile struct {
	ID      *AccountUserID `json:"id"`
	Name    *string        `json:"name"`
	Contact *string        `json:"contact"`
	// AvatarURL is the profile image URL supplied by Platform, null when no
	// picture is configured.
	AvatarURL *string `json:"avatarUrl"`
}

// AccountWallet is a Platform recharge or bonus wallet balance; decimal
// strings retain server precision.
type AccountWallet struct {
	Currency string `json:"currency"`
	Balance  string `json:"balance"`
}

// ProfileOutcome is AccountDetails['profile']: `ready` with Value, or
// `failed`.
type ProfileOutcome struct {
	Status string          `json:"status"`
	Value  *AccountProfile `json:"value,omitempty"`
}

// BalanceOutcome is AccountDetails['balance']: `ready` with the recharge and
// bonus wallets, or `failed`.
type BalanceOutcome struct {
	Status       string          `json:"status"`
	Value        []AccountWallet `json:"value,omitempty"`
	BonusWallets []AccountWallet `json:"bonusWallets,omitempty"`
}

// Detail outcome statuses.
const (
	OutcomeReady  = "ready"
	OutcomeFailed = "failed"
)

// MarshalJSON keeps both wallet lists on a ready outcome even when empty.
func (b BalanceOutcome) MarshalJSON() ([]byte, error) {
	if b.Status != OutcomeReady {
		return json.Marshal(struct {
			Status string `json:"status"`
		}{b.Status})
	}
	value, bonus := b.Value, b.BonusWallets
	if value == nil {
		value = []AccountWallet{}
	}
	if bonus == nil {
		bonus = []AccountWallet{}
	}
	return json.Marshal(struct {
		Status       string          `json:"status"`
		Value        []AccountWallet `json:"value"`
		BonusWallets []AccountWallet `json:"bonusWallets"`
	}{b.Status, value, bonus})
}

// AccountNotificationID is the opaque string notification identity; stable
// across devices, sign-ins, and languages.
type AccountNotificationID = string

// AccountNotificationEvent is presentation (`displayed`), any non-dismiss
// action click (`cta_clicked`), or explicit dismissal (`dismissed`).
type AccountNotificationEvent = string

// AccountNotificationTarget is `{type: 'app_route', name: 'account'}` or
// `{type: 'dismiss'}`.
type AccountNotificationTarget struct {
	Type string `json:"type"`
	Name string `json:"name,omitempty"`
}

// AccountNotificationAction is a client action supported by the account
// notification presentation.
type AccountNotificationAction struct {
	Label  string                    `json:"label"`
	Style  string                    `json:"style"`
	Target AccountNotificationTarget `json:"target"`
}

// AccountNotification is one account notification with server-localized
// plain text and actions.
type AccountNotification struct {
	ID        AccountNotificationID `json:"id"`
	CreatedAt string                `json:"createdAt"`
	// DisplayUntil is the display deadline; null means it never expires.
	DisplayUntil *string                     `json:"displayUntil"`
	Title        string                      `json:"title"`
	Body         string                      `json:"body"`
	Actions      []AccountNotificationAction `json:"actions"`
	// Data is optional business data, retained independently of the copy.
	Data json.RawMessage `json:"data,omitempty"`
}

// AccountNotificationBatch is the unconsumed notifications in server order,
// without account-profile data.
type AccountNotificationBatch struct {
	// NextPollAfterSeconds is the positive delay before querying again.
	NextPollAfterSeconds float64               `json:"nextPollAfterSeconds"`
	Notifications        []AccountNotification `json:"notifications"`
}

// Account events (DSH `declare module '@deepseek-ai/cordis' { interface Events }`).
const (
	// EventSessionExpired: server rejection removed the current account
	// credential; not replayed. Mode: emit.
	EventSessionExpired = "deepseek-account/session-expired"
	// EventModelSignInRequired: an account model request requires the user
	// to sign in. Mode: emit.
	EventModelSignInRequired = "deepseek-account/model-sign-in-required"
	// EventSignedOut: local grant removal has completed. After the listeners
	// return, the `revoked` signal of that grant's request credentials
	// aborts. Mode: emit.
	EventSignedOut = "deepseek-account/signed-out"
)

// AccountRequestCredential is the account credential released for one
// request destination, as the request carries it. Host-only.
type AccountRequestCredential struct {
	// Headers are the request headers carrying the account token.
	Headers map[string]string
	// Reject removes the stored token after the destination rejected it,
	// unless a newer sign-in replaced it. It runs on the account service
	// mounted when called; storage failures are contained.
	Reject func()
	// Revoked is done when the account signs out of the sign-in this token
	// belongs to, once `deepseek-account/signed-out` listeners have run.
	Revoked context.Context
}

// PlatformSession is the Host-only credential for an embedded Platform
// document; never exposed through account RPC.
type PlatformSession struct {
	Origin string
	Token  string
	// UserID is the stable issuer account ID from the last successful profile
	// read; nil requires disposable browser storage.
	UserID *AccountUserID
	// EmbeddedPageDist is the optional dist query value ("" = absent).
	EmbeddedPageDist string
	// RequestHeaders are Host-only deployment request headers.
	RequestHeaders map[string]string
}
