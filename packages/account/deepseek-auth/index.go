// Port of DSH packages/account/deepseek-auth/src/index.ts.
//
// DeepSeek request authentication (`ctx.deepseekAuth`). Model route plugins
// connect the deployment their settings name; without a connection the API
// key is `DEEPSEEK_API_KEY` at the official API and the account sign-in goes
// to the deployment `DEEPSEEK_BASE_URL` names.

package deepseekauth

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	deepseekaccount "github.com/zeokeel/zeokeel/packages/account/deepseek-account"
	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
	launchenvironment "github.com/zeokeel/zeokeel/packages/util/launch-environment"
)

// ServiceName is the Cordis service key (`ctx.deepseekAuth`).
const ServiceName = "deepseekAuth"

// Key resolves the authentication service.
var Key = cordis.NewServiceKey[*DeepSeekAuth](ServiceName)

// AccountCredentials is the member of `ctx.deepseekAccount` this service
// reads: the account credential released for one request destination.
// *deepseekaccount.DeepSeekAccount implements it.
type AccountCredentials interface {
	ResolveRequestCredential(target string) (*deepseekaccount.AccountRequestCredential, error)
}

// accountKey reads `ctx.deepseekAccount` through the member this service
// needs, so a stand-in can be provided under the same service name.
var accountKey = cordis.NewServiceKey[AccountCredentials](deepseekaccount.ServiceName)

var _ AccountCredentials = (*deepseekaccount.DeepSeekAccount)(nil)

// officialBaseURL is the official DeepSeek API, where `DEEPSEEK_API_KEY` is
// sent without a connected API-key route.
const officialBaseURL = "https://api.deepseek.com"

// deepseekAPIKey is the credential reference of the official DeepSeek API key.
const deepseekAPIKey credentials.CredentialRef = "DEEPSEEK_API_KEY"

// deepseekBaseURLEnv names the DeepSeek deployment the model routes default
// to; without a connected account route its origin receives the sign-in.
const deepseekBaseURLEnv = "DEEPSEEK_BASE_URL"

// Failure codes of DeepSeekAuthError.
const (
	// CodeDuplicateConnection: a second connection of one kind.
	CodeDuplicateConnection = "DUPLICATE_CONNECTION"
	// CodeInvalidCredential: the configured API key is blank or cannot travel
	// in an HTTP header.
	CodeInvalidCredential = "INVALID_CREDENTIAL"
	// CodeUnresolvedConnection: the connection of the kind an operation
	// reached does not resolve.
	CodeUnresolvedConnection = "UNRESOLVED_CONNECTION"
)

// DeepSeekAuthError is a DeepSeek authentication failure; its message never
// contains a credential.
type DeepSeekAuthError struct{ *dsherror.HarnessError }

// NewDeepSeekAuthError builds a DeepSeekAuthError.
func NewDeepSeekAuthError(message, code string, cause error) *DeepSeekAuthError {
	return &DeepSeekAuthError{dsherror.Named("DeepSeekAuthError", message, code, cause)}
}

// unusableKey is the diagnostic for a configured API key that cannot be
// sent; reference names where to fix it.
func unusableKey(reason credentials.ApiKeyRejection, owner string, reference credentials.CredentialRef) string {
	defect := map[credentials.ApiKeyRejection]string{
		credentials.ApiKeyEmpty: fmt.Sprintf("is blank; set %s to the raw key (the web Models page writes it) or export it in the launching", reference) +
			" environment",
		credentials.ApiKeyIllegalCharacters: fmt.Sprintf("contains characters no HTTP header can carry; set %s to the raw key alone (the web Models", reference) +
			" page writes it)",
	}
	return fmt.Sprintf("%s: the API key resolved from %s %s", owner, reference, defect[reason])
}

// deploymentError marks a failure of the launch-environment deployment,
// apart from a failure of a connected route's settings.
type deploymentError struct{ cause error }

func (e *deploymentError) Error() string { return "unresolved deployment" }
func (e *deploymentError) Unwrap() error { return e.cause }

type connected struct {
	kind       DeepSeekAuthKind
	route      string
	connection func() (DeepSeekAuthConnection, error)
}

// DeepSeekAuth is `ctx.deepseekAuth`: the two DeepSeek credential kinds
// behind one request-authorization operation.
type DeepSeekAuth struct {
	ctx cordis.Context

	mu          sync.Mutex
	connections []connected
}

// New builds the service owned by ctx; the credentials service and the
// account service are read when mounted.
func New(ctx cordis.Context) *DeepSeekAuth { return &DeepSeekAuth{ctx: ctx} }

// Plugin mounts `ctx.deepseekAuth` (DSH default export DeepSeekAuth).
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return PackageName }

// Activate implements cordis.Plugin.
func (Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(Key, New(ctx))
	return err
}

// Connect connects the deployment a model route plugin's settings name for
// one kind, owned by owner (DSH: called from within `ctx.effect()`): the
// connection is removed with owner or through the returned disposer.
// connection reads the plugin's current settings; an error marks the kind
// unresolved for that operation. A second connection of a kind fails with
// DUPLICATE_CONNECTION.
func (s *DeepSeekAuth) Connect(owner cordis.Context, kind DeepSeekAuthKind, route string, connection func() (DeepSeekAuthConnection, error)) (func(), error) {
	entry := &connected{kind: kind, route: route, connection: connection}
	var failure error
	disposer, err := owner.EffectLabeled("deepseekAuth.connect()", func() cordis.Effect {
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, existing := range s.connections {
			if existing.kind == kind {
				failure = NewDeepSeekAuthError(fmt.Sprintf("deepseek-auth: the %s deployment is already connected", kind), CodeDuplicateConnection, nil)
				return nil
			}
		}
		s.connections = append(s.connections, *entry)
		return cordis.Effect{cordis.CleanupOf(func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			for i, existing := range s.connections {
				if existing.kind == kind && existing.route == route {
					s.connections = append(s.connections[:i:i], s.connections[i+1:]...)
					return
				}
			}
		})}
	})
	if err != nil {
		return nil, err
	}
	if failure != nil {
		disposer.Dispose()
		return nil, failure
	}
	return func() { disposer.Dispose() }, nil
}

// RouteKind is the kind that bills a conversation on one model route: the
// kind connected under that route, or "" for a route no plugin connected.
func (s *DeepSeekAuth) RouteKind(route string) DeepSeekAuthKind {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, entry := range s.connections {
		if entry.route == route {
			return entry.kind
		}
	}
	return ""
}

func (s *DeepSeekAuth) connectionOf(kind DeepSeekAuthKind) (func() (DeepSeekAuthConnection, error), bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, entry := range s.connections {
		if entry.kind == kind {
			return entry.connection, true
		}
	}
	return nil, false
}

// Candidates are the kinds one request can authenticate with, in the order
// its billing tries them, each bound to its destination, first preferred.
// Nothing is read from a credential store. Empty when the destination
// accepts no kind the billing allows or no allowed kind serves an absolute
// destination.
func (s *DeepSeekAuth) Candidates(request DeepSeekAuthRequest) []DeepSeekAuthCandidate {
	out := []DeepSeekAuthCandidate{}
	for _, kind := range s.order(request) {
		accepted := false
		for _, accepts := range request.Accepts {
			accepted = accepted || accepts == kind
		}
		if accepted {
			out = append(out, s.candidate(kind, request)...)
		}
	}
	return out
}

// Authorize releases the credential of the first candidate that has one. A
// later candidate is not read once an earlier one has a credential, fails to
// read, or does not resolve. Nil when no candidate has a credential.
func (s *DeepSeekAuth) Authorize(ctx context.Context, request DeepSeekAuthRequest) (*DeepSeekAuthorization, error) {
	for _, candidate := range s.Candidates(request) {
		if candidate.Unresolved != "" {
			return nil, NewDeepSeekAuthError(
				fmt.Sprintf("deepseek-auth: the %s %s does not resolve: %s", candidate.Kind, candidate.Unresolved, jsString(candidate.Error)),
				CodeUnresolvedConnection, candidate.Error)
		}
		authorization, err := candidate.Resolve(ctx)
		if err != nil || authorization != nil {
			return authorization, err
		}
	}
	return nil, nil
}

// jsString is JS `String(error)`: `Name: message` (`Error: …` by default).
func jsString(err error) string {
	if err == nil {
		return "undefined"
	}
	var named interface{ ErrorName() string }
	if errors.As(err, &named) && named.ErrorName() != "" {
		return named.ErrorName() + ": " + err.Error()
	}
	return "Error: " + err.Error()
}

// order is the kinds the billing tries, in order, before the destination's
// accepted kinds narrow them.
func (s *DeepSeekAuth) order(request DeepSeekAuthRequest) []DeepSeekAuthKind {
	billing := request.Billing
	if billing == "" {
		billing = BillingAuto
	}
	if billing != BillingAuto {
		return []DeepSeekAuthKind{billing}
	}
	switch s.RouteKind(request.Route) {
	case KindAccount:
		// A conversation on the account route falls back to the API key.
		return []DeepSeekAuthKind{KindAccount, KindAPIKey}
	case KindAPIKey:
		return []DeepSeekAuthKind{KindAPIKey}
	default:
		// Every route no plugin connected, whatever its id, and an operation
		// outside a conversation.
		return []DeepSeekAuthKind{KindAPIKey, KindAccount}
	}
}

// parseURL is `new URL(value)` for http(s) and other absolute URLs.
func parseURL(value string) (*url.URL, error) {
	u, err := url.Parse(value)
	if err != nil {
		return nil, err
	}
	if u.Scheme == "" || ((u.Scheme == "http" || u.Scheme == "https") && u.Host == "") {
		return nil, errors.New("Invalid URL")
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	return u, nil
}

// origin is WHATWG `url.origin` ("null" for non-special schemes).
func origin(u *url.URL) string {
	if u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "ws" && u.Scheme != "wss" && u.Scheme != "ftp" {
		return "null"
	}
	host := u.Hostname()
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	defaults := map[string]string{"http": "80", "https": "443", "ws": "80", "wss": "443", "ftp": "21"}
	if port := u.Port(); port != "" && port != defaults[u.Scheme] {
		host += ":" + port
	}
	return u.Scheme + "://" + host
}

func hasCredentials(u *url.URL) bool {
	if u.User == nil {
		return false
	}
	password, _ := u.User.Password()
	return u.User.Username() != "" || password != ""
}

// candidate binds one kind to the request's destination; empty when the
// kind does not serve an absolute destination.
func (s *DeepSeekAuth) candidate(kind DeepSeekAuthKind, request DeepSeekAuthRequest) []DeepSeekAuthCandidate {
	connection, err := s.connectionFor(kind, request)
	if err != nil {
		var deployment *deploymentError
		if errors.As(err, &deployment) {
			return []DeepSeekAuthCandidate{{Kind: kind, Unresolved: UnresolvedDeployment, Error: deployment.cause}}
		}
		return []DeepSeekAuthCandidate{{Kind: kind, Unresolved: UnresolvedConnection, Error: err}}
	}
	deployment, err := parseURL(connection.BaseURL)
	if err != nil {
		return []DeepSeekAuthCandidate{{Kind: kind, Unresolved: UnresolvedConnection, Error: fmt.Errorf("Invalid URL")}}
	}
	var endpoint string
	if request.Destination.URL == "" {
		endpoint = origin(deployment) + request.Destination.Path
	} else {
		destination, err := parseURL(request.Destination.URL)
		if err != nil {
			return []DeepSeekAuthCandidate{{Kind: kind, Unresolved: UnresolvedConnection, Error: fmt.Errorf("Invalid URL")}}
		}
		if origin(destination) != origin(deployment) || hasCredentials(destination) {
			return nil
		}
		endpoint = request.Destination.URL
	}
	if kind == KindAPIKey {
		return []DeepSeekAuthCandidate{s.apiKey(connection, endpoint, request)}
	}
	return []DeepSeekAuthCandidate{s.account(endpoint)}
}

func (s *DeepSeekAuth) connectionFor(kind DeepSeekAuthKind, request DeepSeekAuthRequest) (DeepSeekAuthConnection, error) {
	if own, ok := request.Connections[kind]; ok {
		return own, nil
	}
	if connect, ok := s.connectionOf(kind); ok {
		return connect()
	}
	return s.unconnected(kind)
}

// unconnected is the connection of a kind no model route plugin connected.
func (s *DeepSeekAuth) unconnected(kind DeepSeekAuthKind) (DeepSeekAuthConnection, error) {
	if kind == KindAPIKey {
		return DeepSeekAuthConnection{BaseURL: officialBaseURL}, nil
	}
	entry, ok := launchenvironment.LaunchEnvironmentOf(s.ctx).Get(deepseekBaseURLEnv)
	if !ok || entry.Value == "" {
		return DeepSeekAuthConnection{BaseURL: officialBaseURL}, nil
	}
	u, err := parseURL(entry.Value)
	if err != nil {
		return DeepSeekAuthConnection{}, &deploymentError{errors.New("Invalid URL")}
	}
	if (u.Scheme != "http" && u.Scheme != "https") || hasCredentials(u) {
		return DeepSeekAuthConnection{}, &deploymentError{fmt.Errorf("%s must be an HTTP(S) URL without credentials", deepseekBaseURLEnv)}
	}
	return DeepSeekAuthConnection{BaseURL: entry.Value}, nil
}

// apiKey is the API key read under the connection's reference, sent in the
// headers the request names.
func (s *DeepSeekAuth) apiKey(connection DeepSeekAuthConnection, endpoint string, request DeepSeekAuthRequest) DeepSeekAuthCandidate {
	ctx := s.ctx
	reference := connection.Reference
	if reference == "" {
		reference = deepseekAPIKey
	}
	owner := connection.Owner
	if owner == "" {
		owner = request.Consumer
	}
	headerNames := request.APIKeyHeaders
	if len(headerNames) == 0 {
		headerNames = []DeepSeekAPIKeyHeader{"authorization"}
	}
	return DeepSeekAuthCandidate{
		Kind: KindAPIKey, Endpoint: endpoint, Reference: reference,
		configured: func() (bool, error) { return credentials.CredentialRefConfigured(ctx, reference) },
		resolve: func(signal context.Context) (*DeepSeekAuthorization, error) {
			if signal != nil && signal.Err() != nil {
				return nil, context.Cause(signal)
			}
			raw, ok, err := credentials.ResolveCredentialRef(ctx, reference)
			if err != nil || !ok {
				return nil, err
			}
			checked := credentials.NormalizeApiKey(raw)
			if !checked.OK {
				return nil, NewDeepSeekAuthError(unusableKey(checked.Reason, owner, reference), CodeInvalidCredential, nil)
			}
			headers := map[string]string{}
			for _, header := range headerNames {
				if header == "authorization" {
					headers[header] = "Bearer " + checked.Value
				} else {
					headers[header] = checked.Value
				}
			}
			return &DeepSeekAuthorization{Kind: KindAPIKey, Endpoint: endpoint, Reference: reference, Headers: headers}, nil
		},
	}
}

// account is the account sign-in the account service releases for the
// endpoint; absent without that service.
func (s *DeepSeekAuth) account(endpoint string) DeepSeekAuthCandidate {
	ctx := s.ctx
	release := func() (*deepseekaccount.AccountRequestCredential, error) {
		account, ok := cordis.Get(ctx, accountKey)
		if !ok || account == nil {
			return nil, nil
		}
		return account.ResolveRequestCredential(endpoint)
	}
	return DeepSeekAuthCandidate{
		Kind: KindAccount, Endpoint: endpoint,
		configured: func() (bool, error) {
			credential, err := release()
			return credential != nil, err
		},
		resolve: func(signal context.Context) (*DeepSeekAuthorization, error) {
			if signal != nil && signal.Err() != nil {
				return nil, context.Cause(signal)
			}
			credential, err := release()
			if err != nil || credential == nil {
				return nil, err
			}
			return &DeepSeekAuthorization{Kind: KindAccount, Endpoint: endpoint, Headers: credential.Headers,
				Revoked: credential.Revoked, Reject: credential.Reject}, nil
		},
	}
}
