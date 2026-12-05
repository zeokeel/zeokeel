// Port of DSH packages/mcp/mcp-client/src/oauth-credentials.ts: durable MCP
// OAuth records and refresh serialized by the credential provider, plus the
// authorization-server requests the SDK used to perform (Go has no SDK; the
// RFC 6749 / 8414 / 7591 exchanges are implemented in oauth.go).

package mcpclient

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	credentials "github.com/zeokeel/zeokeel/packages/credentials/credentials"
	"github.com/zeokeel/zeokeel/packages/util/crypto"
)

// OAuth record types.
const (
	OAuthGrantType  = "mcp-oauth-grant"
	OAuthClientType = "mcp-oauth-client"
)

// OAuthTokens is one token response.
type OAuthTokens struct {
	AccessToken  string   `json:"access_token"`
	TokenType    string   `json:"token_type,omitempty"`
	ExpiresIn    *float64 `json:"expires_in,omitempty"`
	RefreshToken string   `json:"refresh_token,omitempty"`
	Scope        string   `json:"scope,omitempty"`
	IDToken      string   `json:"id_token,omitempty"`
}

// OAuthClientInformation is one client registration.
type OAuthClientInformation struct {
	ClientID                string   `json:"client_id"`
	ClientSecret            string   `json:"client_secret,omitempty"`
	ClientIDIssuedAt        *float64 `json:"client_id_issued_at,omitempty"`
	ClientSecretExpiresAt   *float64 `json:"client_secret_expires_at,omitempty"`
	RedirectURIs            []string `json:"redirect_uris,omitempty"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method,omitempty"`
	GrantTypes              []string `json:"grant_types,omitempty"`
	ResponseTypes           []string `json:"response_types,omitempty"`
	ClientName              string   `json:"client_name,omitempty"`
	Scope                   string   `json:"scope,omitempty"`
}

// OAuthMetadata is authorization-server metadata (RFC 8414 / OIDC discovery).
type OAuthMetadata struct {
	Issuer                                     string   `json:"issuer"`
	AuthorizationEndpoint                      string   `json:"authorization_endpoint"`
	TokenEndpoint                              string   `json:"token_endpoint"`
	RegistrationEndpoint                       string   `json:"registration_endpoint,omitempty"`
	ScopesSupported                            []string `json:"scopes_supported,omitempty"`
	ResponseTypesSupported                     []string `json:"response_types_supported,omitempty"`
	GrantTypesSupported                        []string `json:"grant_types_supported,omitempty"`
	CodeChallengeMethodsSupported              []string `json:"code_challenge_methods_supported,omitempty"`
	TokenEndpointAuthMethodsSupported          []string `json:"token_endpoint_auth_methods_supported,omitempty"`
	AuthorizationResponseIssParameterSupported bool     `json:"authorization_response_iss_parameter_supported,omitempty"`
}

// McpOAuthGrant is the committed token binding of one authorization identity
// and resolved MCP endpoint.
type McpOAuthGrant struct {
	Version            int            `json:"version"`
	Type               string         `json:"type"`
	ID                 string         `json:"id"`
	ServerURL          string         `json:"serverUrl"`
	Issuer             string         `json:"issuer"`
	ClientKey          string         `json:"clientKey"`
	ClientID           string         `json:"clientId"`
	ConfiguredClientID string         `json:"configuredClientId,omitempty"`
	ConfiguredScope    string         `json:"configuredScope,omitempty"`
	Resource           string         `json:"resource,omitempty"`
	Metadata           *OAuthMetadata `json:"metadata,omitempty"`
	Tokens             OAuthTokens    `json:"tokens"`
	ExpiresAt          *float64       `json:"expiresAt,omitempty"`
}

// OAuthClientRecord is one stored client registration.
type OAuthClientRecord struct {
	Version     int                    `json:"version"`
	Type        string                 `json:"type"`
	Issuer      string                 `json:"issuer"`
	Information OAuthClientInformation `json:"information"`
}

// OAuthRecord encodes an OAuth payload for the credential provider's opaque
// record storage.
func OAuthRecord(payload any) credentials.CredentialRecord {
	encoded, _ := json.Marshal(payload)
	var generic any
	_ = json.Unmarshal(encoded, &generic)
	return credentials.CredentialRecord{Kind: credentials.KindGrant, Payload: generic}
}

// SafeOAuthError removes upstream error text while retaining actionable
// authorization reasons.
func SafeOAuthError(err error) error {
	if failure, ok := OAuthFailure(err); ok {
		return failure
	}
	if _, ok := IsMcpLocalError(err); ok {
		return err
	}
	return NewMcpLocalError("MCP OAuth request failed", CodeOAuthFailed, nil)
}

// AssertOAuthURL requires HTTPS, or HTTP on a loopback host, for an OAuth
// request or browser page.
func AssertOAuthURL(value string) error {
	parsed, err := url.Parse(value)
	if err != nil {
		return NewMcpLocalError("MCP OAuth requires HTTPS except for loopback HTTP", CodeOAuthFailed, err)
	}
	if parsed.Scheme == "https" {
		return nil
	}
	if parsed.Scheme == "http" && (parsed.Hostname() == "localhost" || parsed.Hostname() == "127.0.0.1" || parsed.Hostname() == "::1") {
		return nil
	}
	return NewMcpLocalError("MCP OAuth requires HTTPS except for loopback HTTP", CodeOAuthFailed, nil)
}

// oauthFetch creates cancellable OAuth requests that reject redirects and
// inherit no resource headers.
func oauthFetch(signal context.Context, timeoutMs float64) FetchFunc {
	return func(ctx context.Context, request *httpRequest) (*httpResponse, error) {
		if err := signal.Err(); err != nil {
			return nil, err
		}
		if err := AssertOAuthURL(request.URL); err != nil {
			return nil, err
		}
		requestCtx, cancel := context.WithTimeout(ctx, durationFromMs(timeoutMs))
		request.Headers.Set("x-oauth-no-redirect", "1")
		response, err := fetchNoRedirect(requestCtx, request)
		if err != nil {
			cancel()
			return nil, err
		}
		return &httpResponse{Status: response.Status, Header: response.Header, Body: &cancelOnClose{ReadCloser: response.Body, cancel: cancel}}, nil
	}
}

// fetchNoRedirect sends one request refusing redirects.
func fetchNoRedirect(ctx context.Context, request *httpRequest) (*httpResponse, error) {
	outgoing, err := http.NewRequestWithContext(ctx, request.Method, request.URL, strings.NewReader(string(request.Body)))
	if err != nil {
		return nil, err
	}
	for name, values := range request.Headers {
		if name == "x-oauth-no-redirect" {
			continue
		}
		for _, value := range values {
			outgoing.Header.Add(name, value)
		}
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return errors.New("redirect refused")
	}}
	response, err := client.Do(outgoing)
	if err != nil {
		return nil, err
	}
	return &httpResponse{Status: response.StatusCode, Header: response.Header, Body: response.Body}, nil
}

// cancelOnClose cancels the request context when the body closes.
type cancelOnClose struct {
	io.ReadCloser
	cancel context.CancelFunc
}

// Close implements io.Closer.
func (c *cancelOnClose) Close() error {
	err := c.ReadCloser.Close()
	c.cancel()
	return err
}

// McpOAuthCredentials owns an entry's grant and compatible client
// registrations; it never starts interactive authorization.
type McpOAuthCredentials struct {
	ctx    cordis.Context
	config McpOAuthConfig
	// Key is the durable address of the entry's active grant.
	Key credentials.CredentialKey
}

// NewMcpOAuthCredentials validates the OAuth configuration and requires a
// credentials provider.
func NewMcpOAuthCredentials(ctx cordis.Context, config McpOAuthConfig) (*McpOAuthCredentials, error) {
	validated, err := schemasteryParseOAuth(config)
	if err != nil {
		return nil, err
	}
	key, err := credentials.ParseCredentialKey(validated.CredentialKey)
	if err != nil {
		return nil, NewMcpLocalError("MCP OAuth credentialKey is invalid: "+err.Error(), CodeOAuthFailed, err)
	}
	if _, ok := cordis.Get(ctx, credentials.Key); !ok {
		return nil, NewMcpLocalError("MCP OAuth requires a credentials provider", CodeCredentialsUnavailable, nil)
	}
	return &McpOAuthCredentials{ctx: ctx, config: validated, Key: key}, nil
}

// schemasteryParseOAuth resolves the OAuth defaults through its schema.
func schemasteryParseOAuth(config McpOAuthConfig) (McpOAuthConfig, error) {
	raw := map[string]any{
		"credentialKey":          config.CredentialKey,
		"requestTimeoutMs":       config.RequestTimeoutMs,
		"authorizationTimeoutMs": config.AuthorizationTimeoutMs,
	}
	if config.ClientID != "" {
		raw["clientId"] = config.ClientID
	}
	if config.Scope != "" {
		raw["scope"] = config.Scope
	}
	var resolved McpOAuthConfig
	if err := parseWithSchema(OAuthSchema, raw, &resolved); err != nil {
		return McpOAuthConfig{}, err
	}
	return resolved, nil
}

func (c *McpOAuthCredentials) store() (credentials.CredentialProvider, error) {
	provider, ok := cordis.Get(c.ctx, credentials.Key)
	if !ok {
		return nil, NewMcpLocalError("MCP OAuth requires a credentials provider", CodeCredentialsUnavailable, nil)
	}
	return provider, nil
}

// ClientKey addresses a registration for the configured client ID and scope.
func (c *McpOAuthCredentials) ClientKey(serverURL, issuer, redirectURI string) credentials.CredentialKey {
	digest := sha256Hex([]string{serverURL, issuer, redirectURI, c.config.ClientID, c.config.Scope})
	return credentials.MustCredentialKey(credentials.CredentialKeyScope(c.Key),
		credentials.CredentialKeyID(c.Key)+"-client-"+digest)
}

// Client reads one registration, including its token endpoint authentication
// method.
func (c *McpOAuthCredentials) Client(key credentials.CredentialKey, issuer string) (*OAuthClientInformation, error) {
	provider, err := c.store()
	if err != nil {
		return nil, err
	}
	record, err := provider.ReadRecord(key)
	if err != nil || record == nil {
		return nil, err
	}
	information, err := parseClientRecord(record)
	if err != nil {
		return nil, err
	}
	if information.Issuer != issuer {
		return nil, NewMcpAuthorizationRequired(ReasonBinding)
	}
	return &information.Information, nil
}

func parseClientRecord(record *credentials.CredentialRecord) (OAuthClientRecord, error) {
	if record.Kind != credentials.KindGrant {
		return OAuthClientRecord{}, NewMcpAuthorizationRequired(ReasonBinding)
	}
	encoded, err := json.Marshal(record.Payload)
	if err != nil {
		return OAuthClientRecord{}, NewMcpAuthorizationRequired(ReasonBinding)
	}
	var client OAuthClientRecord
	if err := json.Unmarshal(encoded, &client); err != nil || client.Version != 1 || client.Type != OAuthClientType || client.Information.ClientID == "" {
		return OAuthClientRecord{}, NewMcpAuthorizationRequired(ReasonBinding)
	}
	return client, nil
}

// SaveClient persists a registration after checking cancellation under the
// write lock.
func (c *McpOAuthCredentials) SaveClient(ctx context.Context, key credentials.CredentialKey, issuer string, information OAuthClientInformation) error {
	provider, err := c.store()
	if err != nil {
		return err
	}
	_, err = provider.ModifyRecord(key, func(current *credentials.CredentialRecord) (*credentials.CredentialRecord, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if current != nil {
			if _, err := parseClientRecord(current); err != nil {
				return nil, NewMcpLocalError("MCP OAuth client record is incompatible", CodeOAuthFailed, nil)
			}
		}
		record := OAuthRecord(OAuthClientRecord{Version: 1, Type: OAuthClientType, Issuer: issuer, Information: information})
		return &record, nil
	})
	return err
}

// InvalidateClient deletes a rejected dynamic registration; a configured
// client identity is preserved.
func (c *McpOAuthCredentials) InvalidateClient(key credentials.CredentialKey) error {
	if c.config.ClientID != "" {
		return nil
	}
	provider, err := c.store()
	if err != nil {
		return err
	}
	return provider.DeleteRecord(key)
}

func (c *McpOAuthCredentials) parseGrant(record *credentials.CredentialRecord, serverURL string) (*McpOAuthGrant, error) {
	if record == nil {
		return nil, NewMcpAuthorizationRequired(ReasonMissing)
	}
	if record.Kind != credentials.KindGrant {
		return nil, NewMcpAuthorizationRequired(ReasonBinding)
	}
	encoded, err := json.Marshal(record.Payload)
	if err != nil {
		return nil, NewMcpAuthorizationRequired(ReasonBinding)
	}
	var grant McpOAuthGrant
	if err := json.Unmarshal(encoded, &grant); err != nil || grant.Version != 1 || grant.Type != OAuthGrantType ||
		grant.ID == "" || grant.ServerURL == "" || grant.ClientKey == "" || grant.ClientID == "" || grant.Tokens.AccessToken == "" {
		return nil, NewMcpAuthorizationRequired(ReasonBinding)
	}
	if grant.ServerURL != serverURL || grant.ConfiguredClientID != c.config.ClientID || grant.ConfiguredScope != c.config.Scope {
		return nil, NewMcpAuthorizationRequired(ReasonBinding)
	}
	if _, err := credentials.ParseCredentialKey(grant.ClientKey); err != nil {
		return nil, NewMcpAuthorizationRequired(ReasonBinding)
	}
	return &grant, nil
}

// Read rejects missing grants or incompatible endpoint and OAuth options.
func (c *McpOAuthCredentials) Read(ctx context.Context, serverURL string) (*McpOAuthGrant, error) {
	provider, err := c.store()
	if err != nil {
		return nil, err
	}
	record, err := provider.ReadRecord(c.Key)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return c.parseGrant(record, serverURL)
}

// refresh exchanges the grant's refresh token, serialized by the provider.
func (c *McpOAuthCredentials) refresh(ctx context.Context, bound *McpOAuthGrant, token string) (*McpOAuthGrant, error) {
	provider, err := c.store()
	if err != nil {
		return nil, err
	}
	record, err := provider.ModifyRecord(c.Key, func(record *credentials.CredentialRecord) (*credentials.CredentialRecord, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		current, err := c.parseGrant(record, bound.ServerURL)
		if err != nil {
			return nil, err
		}
		if current.ID != bound.ID {
			return nil, NewMcpAuthorizationRequired(ReasonBinding)
		}
		if current.Tokens.AccessToken != token {
			return nil, nil
		}
		if current.Tokens.RefreshToken == "" {
			return nil, NewMcpAuthorizationRequired(ReasonExpired)
		}
		clientKey, err := credentials.ParseCredentialKey(current.ClientKey)
		if err != nil {
			return nil, NewMcpAuthorizationRequired(ReasonBinding)
		}
		client, err := c.Client(clientKey, current.Issuer)
		if err != nil {
			return nil, err
		}
		if client.ClientID != current.ClientID {
			return nil, NewMcpAuthorizationRequired(ReasonBinding)
		}
		tokens, err := refreshTokens(ctx, current, client, oauthFetch(ctx, c.config.RequestTimeoutMs))
		if err != nil {
			return nil, err
		}
		updated := *current
		if tokens.Scope == "" {
			tokens.Scope = current.Tokens.Scope
		}
		updated.Tokens = *tokens
		updated.ExpiresAt = nil
		if tokens.ExpiresIn != nil {
			expires := float64(time.Now().UnixMilli()) + *tokens.ExpiresIn*1000
			updated.ExpiresAt = &expires
		}
		encoded := OAuthRecord(updated)
		return &encoded, nil
	})
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return c.parseGrant(record, bound.ServerURL)
}

// OAuthTransport is the passive authentication surface of one grant.
type OAuthTransport struct {
	// Token returns the grant's current access token, refreshing when expired.
	Token func(ctx context.Context) (string, error)
	// OnUnauthorized refreshes after one 401 of the bound request.
	OnUnauthorized func(ctx context.Context, token string) error
	// Fetch sends one request bound to the active grant.
	Fetch FetchFunc
}

// Transport binds requests and serialized refresh to one grant identity.
func (c *McpOAuthCredentials) Transport(bound *McpOAuthGrant, signal context.Context, send FetchFunc) *OAuthTransport {
	current := func(ctx context.Context) (*McpOAuthGrant, error) {
		grant, err := c.Read(ctx, bound.ServerURL)
		if err != nil {
			return nil, err
		}
		if grant.ID != bound.ID {
			return nil, NewMcpAuthorizationRequired(ReasonBinding)
		}
		return grant, nil
	}
	return &OAuthTransport{
		Token: func(ctx context.Context) (token string, err error) {
			defer func() {
				if err != nil {
					err = SafeOAuthError(err)
				}
			}()
			grant, err := current(ctx)
			if err != nil {
				return "", err
			}
			if grant.ExpiresAt != nil && *grant.ExpiresAt <= float64(time.Now().UnixMilli()) {
				grant, err = c.refresh(ctx, bound, grant.Tokens.AccessToken)
				if err != nil {
					return "", err
				}
			}
			return grant.Tokens.AccessToken, nil
		},
		OnUnauthorized: func(ctx context.Context, token string) (err error) {
			defer func() {
				if err != nil {
					err = SafeOAuthError(err)
				}
			}()
			_, err = c.refresh(ctx, bound, token)
			return err
		},
		Fetch: func(ctx context.Context, request *httpRequest) (response *httpResponse, err error) {
			defer func() {
				if err != nil {
					err = SafeOAuthError(err)
				}
			}()
			if err := AssertOAuthURL(request.URL); err != nil {
				return nil, err
			}
			if _, err := current(ctx); err != nil {
				return nil, err
			}
			authorization := request.Headers.Get("authorization")
			if !strings.HasPrefix(authorization, "Bearer ") {
				return nil, NewMcpLocalError("MCP OAuth request has no bearer token", CodeOAuthFailed, nil)
			}
			token := strings.TrimPrefix(authorization, "Bearer ")
			response, err = send(ctx, request)
			if err != nil {
				return nil, err
			}
			if response.Status == http.StatusUnauthorized {
				if err := c.Transport(bound, signal, send).OnUnauthorized(ctx, token); err == nil {
					// The caller retries with the refreshed token.
					return response, nil
				}
			}
			return response, nil
		},
	}
}

// sha256Hex hashes a list of strings the way DSH's clientKey digest does.
func sha256Hex(parts []string) string {
	encoded, _ := json.Marshal(parts)
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

// RandomID returns a random UUIDv4-shaped identity.
func RandomID() string { return crypto.RandomUUID() }

// RandomState returns a 32-byte base64url nonce.
func RandomState() string {
	buffer := make([]byte, 32)
	if _, err := rand.Read(buffer); err != nil {
		return crypto.RandomUUID()
	}
	return base64URL(buffer)
}

func sortStrings2(values []string) { sort.Strings(values) }

var _ = fmt.Sprintf
