// Port of DSH packages/mcp/mcp-client/src/oauth-options.ts: configuration for
// explicit MCP OAuth authorization.

package mcpclient

import (
	"github.com/zeokeel/zeokeel/packages/util/timeout"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Default OAuth budgets (ms).
const (
	DefaultOAuthRequestTimeoutMs       = 10_000
	DefaultOAuthAuthorizationTimeoutMs = 600_000
)

// McpOAuthConfig is one server's credential identity and authorization
// budgets.
type McpOAuthConfig struct {
	// CredentialKey is the stable `mcp-client/<id>` credential-record address,
	// unique per managed entry.
	CredentialKey string `json:"credentialKey"`
	// ClientID is a pre-registered public client ("" enables dynamic
	// registration).
	ClientID string `json:"clientId,omitempty"`
	// Scope is the requested scope ("" uses the server's challenge).
	Scope string `json:"scope,omitempty"`
	// RequestTimeoutMs bounds each authorization-server request.
	RequestTimeoutMs float64 `json:"requestTimeoutMs"`
	// AuthorizationTimeoutMs bounds the browser callback and token exchange.
	AuthorizationTimeoutMs float64 `json:"authorizationTimeoutMs"`
}

// OAuthSchema validates explicit OAuth configuration and resolves its request
// and interaction budgets.
var OAuthSchema = schemastery.Object(
	schemastery.Field("credentialKey", schemastery.String().Pattern(`^mcp-client/`).Required()),
	schemastery.Field("clientId", schemastery.String().Pattern(`\S`)),
	schemastery.Field("scope", schemastery.String()),
	schemastery.Field("requestTimeoutMs", schemastery.Number().Min(1).Max(timeout.MaxTimerDelayMs).Default(DefaultOAuthRequestTimeoutMs)),
	schemastery.Field("authorizationTimeoutMs", schemastery.Number().Min(1).Max(timeout.MaxTimerDelayMs).Default(DefaultOAuthAuthorizationTimeoutMs)),
)
