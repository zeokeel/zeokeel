// Workload identity federation for the Anthropic protocol: with the three
// ANTHROPIC_* federation variables set (and no API key or auth header), the
// Anthropic SDK exchanges the identity token file for an access token at
// POST /v1/oauth/token (the JWT-bearer grant) and authenticates the Messages
// request with that token as a bearer. pi-ai hands the exchange to the SDK
// (`config: { organization_id, workspace_id, authentication: { type:
// "oidc_federation", … } }`); this file is the same exchange.
//
// The token is cached per [base URL, federation config] until it expires, as
// the SDK caches it per client.

package llmpiai

import (
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// anthropicFederationEndpoint is the SDK's OAuth token endpoint.
const anthropicFederationEndpoint = "https://api.anthropic.com/v1/oauth/token"

// anthropicFederationBeta is the beta header the exchange carries.
const anthropicFederationBeta = "oauth-2025-04-20,oidc-federation-2026-04-01"

// anthropicFederation is getAnthropicFederation's config.
type anthropicFederation struct {
	ruleID            string
	organizationID    string
	workspaceID       string
	serviceAccountID  string
	identityTokenFile string
}

// key is the cache identity: the SDK keys its client on [baseUrl, config].
func (f *anthropicFederation) key(baseURL string) string {
	return strings.Join([]string{baseURL, f.ruleID, f.organizationID, f.workspaceID, f.serviceAccountID, f.identityTokenFile}, "\x00")
}

// anthropicFederationConfig is getAnthropicFederation: only the anthropic
// provider, only when nothing else supplies request auth.
func anthropicFederationConfig(model *piModel, apiKey *string, headers *headerList, env map[string]string) *anthropicFederation {
	if model.Provider != "anthropic" || anthropicHasAuthValues(apiKey, headers) {
		return nil
	}
	ruleID := providerEnv("ANTHROPIC_FEDERATION_RULE_ID", env)
	organizationID := providerEnv("ANTHROPIC_ORGANIZATION_ID", env)
	identityTokenFile := providerEnv("ANTHROPIC_IDENTITY_TOKEN_FILE", env)
	if ruleID == "" || organizationID == "" || identityTokenFile == "" {
		return nil
	}
	return &anthropicFederation{
		ruleID:            ruleID,
		organizationID:    organizationID,
		workspaceID:       providerEnv("ANTHROPIC_WORKSPACE_ID", env),
		serviceAccountID:  providerEnv("ANTHROPIC_SERVICE_ACCOUNT_ID", env),
		identityTokenFile: identityTokenFile,
	}
}

// anthropicFederationTokens caches exchanged tokens per federation identity.
var anthropicFederationTokens = struct {
	sync.Mutex
	entries map[string]anthropicFederationToken
}{entries: map[string]anthropicFederationToken{}}

type anthropicFederationToken struct {
	accessToken string
	expiresAt   time.Time
}

// anthropicFederatedToken returns the access token for a federation config,
// exchanging the identity token when the cached one is missing or expired.
func anthropicFederatedToken(config *anthropicFederation, baseURL string, client *http.Client) (string, error) {
	key := config.key(baseURL)
	anthropicFederationTokens.Lock()
	cached, ok := anthropicFederationTokens.entries[key]
	anthropicFederationTokens.Unlock()
	if ok && time.Now().Before(cached.expiresAt) {
		return cached.accessToken, nil
	}
	assertion, err := os.ReadFile(config.identityTokenFile)
	if err != nil {
		return "", fmt.Errorf("Failed to read identity token file at %s: %v", config.identityTokenFile, err)
	}
	body := newJSObject().
		set("grant_type", "urn:ietf:params:oauth:grant-type:jwt-bearer").
		set("assertion", strings.TrimSpace(string(assertion))).
		set("federation_rule_id", config.ruleID).
		set("organization_id", config.organizationID)
	if config.serviceAccountID != "" {
		body.set("service_account_id", config.serviceAccountID)
	}
	if config.workspaceID != "" {
		body.set("workspace_id", config.workspaceID)
	}
	headers := newHeaderList().
		set("anthropic-beta", anthropicFederationBeta).
		set("content-type", "application/json")
	if client == nil {
		client = http.DefaultClient
	}
	request, err := http.NewRequest(http.MethodPost, anthropicFederationEndpoint, strings.NewReader(jsStringify(body)))
	if err != nil {
		return "", err
	}
	headers.apply(request.Header)
	response, err := client.Do(request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	text := readAllString(response.Body)
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return "", fmt.Errorf("%d %s", response.StatusCode, strings.TrimSpace(text))
	}
	parsed, err := jsParse([]byte(text))
	if err != nil {
		return "", fmt.Errorf("Token endpoint returned non-JSON response (status %d)", response.StatusCode)
	}
	payload, ok := jsObjectOf(parsed)
	accessToken, _ := strField(payload, "access_token")
	if !ok || accessToken == "" {
		return "", fmt.Errorf("Token endpoint returned non-JSON response (status %d)", response.StatusCode)
	}
	expiresIn := 3600.0
	if value, ok := numField(payload, "expires_in"); ok {
		expiresIn = value
	}
	entry := anthropicFederationToken{
		accessToken: accessToken,
		expiresAt:   time.Now().Add(time.Duration(expiresIn * float64(time.Second))),
	}
	anthropicFederationTokens.Lock()
	anthropicFederationTokens.entries[key] = entry
	anthropicFederationTokens.Unlock()
	return entry.accessToken, nil
}

// resetAnthropicFederationTokens clears the cache (tests).
func resetAnthropicFederationTokens() {
	anthropicFederationTokens.Lock()
	anthropicFederationTokens.entries = map[string]anthropicFederationToken{}
	anthropicFederationTokens.Unlock()
}
