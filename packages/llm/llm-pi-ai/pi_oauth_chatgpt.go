// Go-only: pi-ai auth/oauth/openai-chatgpt.js — "Sign in with ChatGPT" for the
// public `openai` route. The flow registers a dynamic client per login, so the
// issued client id rides along in the grant and the refresh reuses it.
//
// DSH does not offer this login (it needs an installation id the harness keeps
// for no third party), so only the refresh path is reached in practice; the
// login exists so a grant created by pi itself keeps working.

package llmpiai

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// openaiChatGPTConfig is auth/oauth/openai-chatgpt.js.
type openaiChatGPTConfig struct {
	authorizeURL string
	tokenURL     string
	resource     string
	clientID     string
	scope        string
	callbackHost string
	callbackPort int
	callbackPath string
	redirectURI  string
}

var openaiChatGPT = openaiChatGPTConfig{
	authorizeURL: "https://auth.openai.com/api/accounts/authorize",
	tokenURL:     "https://auth.openai.com/api/accounts/oauth/token",
	resource:     "https://api.openai.com/v1",
	clientID:     "dynamic_agent_client",
	scope:        "openid profile email offline_access resource.invoke chatgpt.tokens.use.direct",
	callbackHost: "127.0.0.1",
	callbackPort: 1455,
	callbackPath: "/auth/callback",
	redirectURI:  "http://127.0.0.1:1455/auth/callback",
}

// DIRECT_TOKEN_SCOPE / EXPIRY_MARGIN_MS.
const (
	openaiDirectTokenScope = "chatgpt.tokens.use.direct"
	openaiExpiryMargin     = 3 * time.Minute
)

// openaiChatGPTGrant is credentialFromTokenResponse.
func openaiChatGPTGrant(token *jsObject, clientID string) (*jsObject, error) {
	access, _ := strField(token, "access_token")
	refresh, _ := strField(token, "refresh_token")
	scope, _ := strField(token, "scope")
	expiresIn, _ := numField(token, "expires_in")
	if access == "" {
		return nil, &piError{message: "OpenAI OAuth token response has invalid access_token"}
	}
	if refresh == "" {
		return nil, &piError{message: "OpenAI OAuth token response has invalid refresh_token"}
	}
	if scope == "" {
		return nil, &piError{message: "OpenAI OAuth token response has invalid scope"}
	}
	if expiresIn <= 0 {
		return nil, &piError{message: "OpenAI OAuth token response has invalid expires_in"}
	}
	scopes := []string{}
	for _, entry := range strings.Fields(scope) {
		scopes = append(scopes, entry)
	}
	found := false
	for _, entry := range scopes {
		if entry == openaiDirectTokenScope {
			found = true
		}
	}
	if !found {
		return nil, &piError{message: "OpenAI OAuth grant did not include " + openaiDirectTokenScope}
	}
	scopeValues := make([]any, len(scopes))
	for i, entry := range scopes {
		scopeValues[i] = entry
	}
	return oauthGrant(access, refresh, oauthTokenExpiry(expiresIn, openaiExpiryMargin),
		"clientId", clientID, "scopes", scopeValues), nil
}

// openaiChatGPTToken is requestToken.
func openaiChatGPTToken(client *http.Client, body string, signal context.Context) (*jsObject, error) {
	result, err := oauthDo(client, signal, http.MethodPost, openaiChatGPT.tokenURL, "application/x-www-form-urlencoded", body)
	if err != nil {
		return nil, err
	}
	if !result.ok() {
		text := result.body
		if text == "" {
			text = http.StatusText(result.status)
		}
		return nil, &piError{message: fmt.Sprintf("OpenAI OAuth token request failed (%d): %s", result.status, text)}
	}
	if result.json == nil {
		return nil, &piError{message: "OpenAI OAuth token response must be an object"}
	}
	return result.json, nil
}

// openaiChatGPTRefresh is refreshAccessToken.
func openaiChatGPTRefresh(client *http.Client, credential *jsObject, signal context.Context) (*jsObject, error) {
	clientID := oauthGrantString(credential, "clientId")
	if strings.TrimSpace(clientID) == "" {
		return nil, &piError{message: "Stored OpenAI OAuth credential does not contain an issued client ID; reconnect ChatGPT"}
	}
	token, err := openaiChatGPTToken(client, oauthForm(
		"grant_type", "refresh_token",
		"client_id", clientID,
		"refresh_token", oauthGrantString(credential, oauthRefreshField),
		"resource", openaiChatGPT.resource,
	), signal)
	if err != nil {
		return nil, err
	}
	return openaiChatGPTGrant(token, clientID)
}

// openaiChatGPTLogin is loginOpenAIChatGPT. It needs the app's installation id
// (`getDeviceId`), which this build does not have.
func openaiChatGPTLogin(client *http.Client, interaction piAuthInteraction) (*jsObject, error) {
	return nil, &piError{message: "Sign in with ChatGPT requires a device ID (UUID) for this installation"}
}

// openaiChatGPTAuthorizeURL is the authorize URL for one login attempt.
func openaiChatGPTAuthorizeURL(state, challenge, nonce, hostID string) string {
	params := url.Values{}
	params.Set("client_id", openaiChatGPT.clientID)
	params.Set("agent_name_hint", "Pi")
	params.Set("ext_agent_host_id", hostID)
	params.Set("response_type", "code")
	params.Set("redirect_uri", openaiChatGPT.redirectURI)
	params.Set("resource", openaiChatGPT.resource)
	params.Set("scope", openaiChatGPT.scope)
	params.Set("state", state)
	params.Set("code_challenge", challenge)
	params.Set("code_challenge_method", "S256")
	params.Set("nonce", nonce)
	return openaiChatGPT.authorizeURL + "?" + params.Encode()
}
