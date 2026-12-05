// Go-only: the provider OAuth flows (pi-ai auth/oauth/*.js). One entry per
// catalog provider that advertises an OAuth method; `oauthProviderAuth` maps a
// provider id onto its flow (auth/oauth/load.js).
//
// Each flow's endpoints live in a package-level config value so a test can
// point it at a local server. Production values are the published ones.

package llmpiai

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// ---------------------------------------------------------------------------
// anthropic
// ---------------------------------------------------------------------------

// anthropicOAuthConfig is auth/oauth/anthropic.js.
type anthropicOAuthConfig struct {
	authorizeURL     string
	tokenURL         string
	copyCodeRedirect string
	clientID         string
	scopes           string
	callbackHost     string
	callbackPort     int
	callbackPath     string
}

var anthropicOAuth = anthropicOAuthConfig{
	authorizeURL:     "https://claude.ai/oauth/authorize",
	tokenURL:         "https://platform.claude.com/v1/oauth/token",
	copyCodeRedirect: "https://platform.claude.com/oauth/code/callback",
	clientID:         "9d1c250a-e61b-44d9-88ed-5944d1962f5e",
	scopes:           "org:create_api_key user:profile user:inference user:sessions:claude_code user:mcp_servers user:file_upload",
	callbackHost:     "127.0.0.1",
	callbackPort:     53692,
	callbackPath:     "/callback",
}

// anthropicRedirectURI is REDIRECT_URI (the fixed loopback the flow advertises).
func anthropicRedirectURI() string {
	return fmt.Sprintf("http://localhost:%d%s", anthropicOAuth.callbackPort, anthropicOAuth.callbackPath)
}

// anthropicAuthURL is the authorize URL for one redirect and PKCE pair.
func anthropicAuthURL(redirectURI, challenge, verifier string) string {
	params := oauthForm(
		"code", "true",
		"client_id", anthropicOAuth.clientID,
		"response_type", "code",
		"redirect_uri", redirectURI,
		"scope", anthropicOAuth.scopes,
		"code_challenge", challenge,
		"code_challenge_method", "S256",
		"state", verifier,
	)
	return anthropicOAuth.authorizeURL + "?" + params
}

// anthropicExchange is exchangeAuthorizationCode (JSON body, JSON response).
func anthropicExchange(client *http.Client, signal context.Context, code, state, verifier, redirectURI string) (*jsObject, error) {
	body := oauthJSONBody(
		"grant_type", "authorization_code",
		"client_id", anthropicOAuth.clientID,
		"code", code,
		"state", state,
		"redirect_uri", redirectURI,
		"code_verifier", verifier,
	)
	result, err := oauthDo(client, signal, http.MethodPost, anthropicOAuth.tokenURL, "application/json", body)
	if err != nil {
		return nil, &piError{message: fmt.Sprintf("Token exchange request failed. url=%s; redirect_uri=%s; response_type=authorization_code; details=%s", anthropicOAuth.tokenURL, redirectURI, err.Error())}
	}
	if !result.ok() {
		return nil, &piError{message: fmt.Sprintf("HTTP request failed. status=%d; url=%s; body=%s", result.status, anthropicOAuth.tokenURL, result.body)}
	}
	if result.json == nil {
		return nil, &piError{message: fmt.Sprintf("Token exchange returned invalid JSON. url=%s; body=%s", anthropicOAuth.tokenURL, result.body)}
	}
	return anthropicGrant(result.json)
}

// anthropicGrant maps the token response onto a grant.
func anthropicGrant(token *jsObject) (*jsObject, error) {
	refresh, _ := strField(token, "refresh_token")
	access, _ := strField(token, "access_token")
	expiresIn, _ := numField(token, "expires_in")
	if access == "" || refresh == "" || expiresIn <= 0 {
		return nil, &piError{message: "Anthropic token response is missing access_token, refresh_token or expires_in"}
	}
	return oauthGrant(access, refresh, oauthTokenExpiry(expiresIn, oauthExpiringSkew)), nil
}

// anthropicLogin runs anthropicOAuth.login (the method picker plus the flow).
func anthropicLogin(client *http.Client, interaction piAuthInteraction) (*jsObject, error) {
	method, err := interaction.Prompt(piAuthPrompt{
		Kind: "select", Message: "Select Anthropic login method:",
		Options: []piAuthPromptOption{
			{ID: "browser", Label: "Browser login (default)"},
			{ID: "copy_code", Label: "Copy code login (headless)"},
		},
	})
	if err != nil {
		return nil, err
	}
	if method == "copy_code" {
		return anthropicLoginCopyCode(client, interaction)
	}
	if method != "browser" {
		return nil, &piError{message: "Unknown Anthropic login method: " + method}
	}
	verifier, challenge, err := oauthPKCE()
	if err != nil {
		return nil, err
	}
	start := func(port int) (*oauthCallbackServer, error) {
		return startOAuthCallbackServer("Anthropic", anthropicOAuth.callbackHost, "localhost", port, anthropicOAuth.callbackPath, verifier,
			func(code string) (string, error) { return code, nil }, interaction.Signal())
	}
	callback, err := start(anthropicOAuth.callbackPort)
	if err != nil {
		callback, err = start(0)
	}
	if err != nil {
		callback = nil
	}
	redirectURI := anthropicRedirectURI()
	if callback != nil {
		redirectURI = callback.RedirectURI
	}
	defer func() {
		if callback != nil {
			callback.close()
		}
	}()
	interaction.Notify(piAuthEvent{
		Type: "auth_url", URL: anthropicAuthURL(redirectURI, challenge, verifier),
		Instructions: "Complete login in your browser. If the browser is on another machine, paste the final redirect URL here.",
	})
	outcome, err := waitForCallbackOrManualInput(interaction, callback,
		"Complete login in your browser, or paste the authorization code / redirect URL here:", redirectURI)
	if err != nil {
		return nil, err
	}
	code := ""
	state := verifier
	if outcome.ambiguous {
		code = outcome.value
	} else {
		parsedCode, parsedState := parseOAuthCodeInput(outcome.input)
		if parsedState != "" && parsedState != verifier {
			return nil, &piError{message: "OAuth state mismatch"}
		}
		code = parsedCode
		if parsedState != "" {
			state = parsedState
		}
	}
	if code == "" {
		return nil, &piError{message: "Missing authorization code"}
	}
	interaction.Notify(piAuthEvent{Type: "progress", Message: "Exchanging authorization code for tokens..."})
	return anthropicExchange(client, interaction.Signal(), code, state, verifier, redirectURI)
}

// anthropicLoginCopyCode is loginAnthropicCopyCode (paste `code#state`).
func anthropicLoginCopyCode(client *http.Client, interaction piAuthInteraction) (*jsObject, error) {
	verifier, challenge, err := oauthPKCE()
	if err != nil {
		return nil, err
	}
	interaction.Notify(piAuthEvent{
		Type: "auth_url", URL: anthropicAuthURL(anthropicOAuth.copyCodeRedirect, challenge, verifier),
		Instructions: "Complete login in your browser, then copy the code Anthropic shows and paste it here.",
	})
	input, err := interaction.Prompt(piAuthPrompt{
		Kind: "manual_code", Message: "Paste the code Anthropic shows after you sign in:", Placeholder: "code#state",
		Signal: interaction.Signal(),
	})
	if err != nil {
		return nil, err
	}
	code, state := parseOAuthCodeInput(input)
	if state != "" && state != verifier {
		return nil, &piError{message: "OAuth state mismatch"}
	}
	if code == "" {
		return nil, &piError{message: "Missing authorization code"}
	}
	if state == "" {
		state = verifier
	}
	interaction.Notify(piAuthEvent{Type: "progress", Message: "Exchanging authorization code for tokens..."})
	return anthropicExchange(client, interaction.Signal(), code, state, verifier, anthropicOAuth.copyCodeRedirect)
}

// anthropicRefresh is refreshAnthropicToken.
func anthropicRefresh(client *http.Client, credential *jsObject, signal context.Context) (*jsObject, error) {
	body := oauthJSONBody(
		"grant_type", "refresh_token",
		"client_id", anthropicOAuth.clientID,
		"refresh_token", oauthGrantString(credential, oauthRefreshField),
	)
	result, err := oauthDo(client, signal, http.MethodPost, anthropicOAuth.tokenURL, "application/json", body)
	if err != nil {
		return nil, &piError{message: "Anthropic token refresh request failed. url=" + anthropicOAuth.tokenURL + "; details=" + err.Error()}
	}
	if !result.ok() {
		return nil, &piError{message: fmt.Sprintf("HTTP request failed. status=%d; url=%s; body=%s", result.status, anthropicOAuth.tokenURL, result.body)}
	}
	if result.json == nil {
		return nil, &piError{message: "Anthropic token refresh returned invalid JSON. url=" + anthropicOAuth.tokenURL + "; body=" + result.body}
	}
	return anthropicGrant(result.json)
}

// ---------------------------------------------------------------------------
// openai-codex / openai (Sign in with ChatGPT)
// ---------------------------------------------------------------------------

// openaiCodexOAuthConfig is auth/oauth/openai-codex.js.
type openaiCodexOAuthConfig struct {
	authorizeURL          string
	tokenURL              string
	deviceUserCodeURL     string
	deviceTokenURL        string
	deviceVerificationURI string
	deviceRedirectURI     string
	clientID              string
	scope                 string
	callbackHost          string
	callbackPort          int
	callbackPath          string
	redirectURI           string
}

var openaiCodexOAuth = openaiCodexOAuthConfig{
	authorizeURL:          "https://auth.openai.com/oauth/authorize",
	tokenURL:              "https://auth.openai.com/oauth/token",
	deviceUserCodeURL:     "https://auth.openai.com/api/accounts/deviceauth/usercode",
	deviceTokenURL:        "https://auth.openai.com/api/accounts/deviceauth/token",
	deviceVerificationURI: "https://auth.openai.com/codex/device",
	deviceRedirectURI:     "https://auth.openai.com/deviceauth/callback",
	clientID:              "app_EMoamEEZ73f0CkXaXp7hrann",
	scope:                 "openid profile email offline_access",
	callbackHost:          "127.0.0.1",
	callbackPort:          1455,
	callbackPath:          "/auth/callback",
	redirectURI:           "http://localhost:1455/auth/callback",
}

// codexGrantFromToken is credentialsFromToken: the access token's JWT must
// carry the ChatGPT account id, which ride-along on the grant.
func codexGrantFromToken(token *jsObject) (*jsObject, error) {
	access, _ := strField(token, "access_token")
	refresh, _ := strField(token, "refresh_token")
	expiresIn, _ := numField(token, "expires_in")
	if access == "" || refresh == "" || expiresIn <= 0 {
		return nil, &piError{message: "OpenAI Codex token response missing fields: " + jsStringify(token)}
	}
	accountID, err := extractCodexAccountID(access)
	if err != nil {
		return nil, &piError{message: "Failed to extract accountId from token"}
	}
	return oauthGrant(access, refresh, time.Now().UnixMilli()+int64(expiresIn*1000), "accountId", accountID), nil
}

// codexTokenResponse reads one token response (exchange or refresh).
func codexTokenResponse(client *http.Client, signal context.Context, operation, body string) (*jsObject, error) {
	result, err := oauthDo(client, signal, http.MethodPost, openaiCodexOAuth.tokenURL, "application/x-www-form-urlencoded", body)
	if err != nil {
		if operation == "refresh" {
			return nil, &piError{message: "OpenAI Codex token refresh error: " + err.Error()}
		}
		return nil, err
	}
	if !result.ok() {
		text := result.body
		if text == "" {
			text = http.StatusText(result.status)
		}
		return nil, &piError{message: fmt.Sprintf("OpenAI Codex token %s failed (%d): %s", operation, result.status, text)}
	}
	if result.json == nil {
		return nil, &piError{message: fmt.Sprintf("OpenAI Codex token %s response missing fields: %s", operation, result.body)}
	}
	return codexGrantFromToken(result.json)
}

// codexLogin runs openaiCodexOAuth.login.
func codexLogin(client *http.Client, interaction piAuthInteraction) (*jsObject, error) {
	method, err := interaction.Prompt(piAuthPrompt{
		Kind: "select", Message: "Select OpenAI Codex login method:",
		Options: []piAuthPromptOption{
			{ID: "browser", Label: "Browser login (default)"},
			{ID: "device_code", Label: "Device code login (headless)"},
		},
	})
	if err != nil {
		return nil, err
	}
	if method == "device_code" {
		return codexLoginDeviceCode(client, interaction)
	}
	if method != "browser" {
		return nil, &piError{message: "Unknown OpenAI Codex login method: " + method}
	}
	verifier, challenge, err := oauthPKCE()
	if err != nil {
		return nil, err
	}
	state := oauthRandomHex()
	authorize := openaiCodexOAuth.authorizeURL + "?" + oauthForm(
		"response_type", "code",
		"client_id", openaiCodexOAuth.clientID,
		"redirect_uri", openaiCodexOAuth.redirectURI,
		"scope", openaiCodexOAuth.scope,
		"code_challenge", challenge,
		"code_challenge_method", "S256",
		"state", state,
		"id_token_add_organizations", "true",
		"codex_cli_simplified_flow", "true",
		"originator", "pi",
	)
	// Port 1455 is shared with the Codex CLI; when it is taken, the pasted
	// redirect URL is the fallback.
	callback, callbackErr := startOAuthCallbackServer("OpenAI", openaiCodexOAuth.callbackHost, "", openaiCodexOAuth.callbackPort,
		openaiCodexOAuth.callbackPath, state, func(code string) (string, error) { return code, nil }, interaction.Signal())
	if callbackErr != nil {
		callback = nil
	}
	defer func() {
		if callback != nil {
			callback.close()
		}
	}()
	interaction.Notify(piAuthEvent{Type: "auth_url", URL: authorize, Instructions: "A browser window should open. Complete login to finish."})
	outcome, err := waitForCallbackOrManualInput(interaction, callback,
		"Complete login in your browser, or paste the authorization code / redirect URL here:", openaiCodexOAuth.redirectURI)
	if err != nil {
		return nil, err
	}
	code := ""
	if outcome.ambiguous {
		code = outcome.value
	} else {
		parsedCode, parsedState := parseOAuthCodeInput(outcome.input)
		if parsedState != "" && parsedState != state {
			return nil, &piError{message: "State mismatch"}
		}
		code = parsedCode
	}
	if code == "" {
		return nil, &piError{message: "Missing authorization code"}
	}
	body := oauthForm(
		"grant_type", "authorization_code",
		"client_id", openaiCodexOAuth.clientID,
		"code", code,
		"code_verifier", verifier,
		"redirect_uri", openaiCodexOAuth.redirectURI,
	)
	return codexTokenResponse(client, interaction.Signal(), "exchange", body)
}

// codexLoginDeviceCode is loginOpenAICodexDeviceCode.
func codexLoginDeviceCode(client *http.Client, interaction piAuthInteraction) (*jsObject, error) {
	result, err := oauthDo(client, interaction.Signal(), http.MethodPost, openaiCodexOAuth.deviceUserCodeURL, "application/json",
		oauthJSONBody("client_id", openaiCodexOAuth.clientID))
	if err != nil {
		return nil, err
	}
	if !result.ok() {
		if result.status == 404 {
			return nil, &piError{message: "OpenAI Codex device code login is not enabled for this server. Use browser login or verify the server URL."}
		}
		message := fmt.Sprintf("OpenAI Codex device code request failed with status %d", result.status)
		if result.body != "" {
			message += ": " + result.body
		}
		return nil, &piError{message: message}
	}
	deviceAuthID, _ := strField(result.json, "device_auth_id")
	userCode, _ := strField(result.json, "user_code")
	interval, hasInterval := numField(result.json, "interval")
	if !hasInterval {
		if text, ok := strField(result.json, "interval"); ok {
			interval, hasInterval = parseFloat(text)
		}
	}
	if deviceAuthID == "" || userCode == "" || !hasInterval || interval < 0 {
		return nil, &piError{message: "Invalid OpenAI Codex device code response: " + jsStringify(result.json)}
	}
	interaction.Notify(piAuthEvent{
		Type: "device_code", UserCode: userCode, VerificationURI: openaiCodexOAuth.deviceVerificationURI,
		IntervalSeconds: floatPtr(interval), ExpiresInSeconds: floatPtr(15 * 60),
	})
	type codePair struct {
		authorizationCode string
		codeVerifier      string
	}
	value, err := oauthPollDeviceCode(floatPtr(interval), floatPtr(15*60), interaction.Signal(), false, func() (oauthDevicePollResult, error) {
		result, err := oauthDo(client, interaction.Signal(), http.MethodPost, openaiCodexOAuth.deviceTokenURL, "application/json",
			oauthJSONBody("device_auth_id", deviceAuthID, "user_code", userCode))
		if err != nil {
			return oauthDevicePollResult{}, err
		}
		if result.ok() {
			authorizationCode, _ := strField(result.json, "authorization_code")
			codeVerifier, _ := strField(result.json, "code_verifier")
			if authorizationCode == "" || codeVerifier == "" {
				return oauthDevicePollResult{status: "failed", message: "Invalid OpenAI Codex device auth token response: " + jsStringify(result.json)}, nil
			}
			pair := codePair{authorizationCode: authorizationCode, codeVerifier: codeVerifier}
			return oauthDevicePollResult{status: "complete", value: func() (*jsObject, error) {
				body := oauthForm(
					"grant_type", "authorization_code",
					"client_id", openaiCodexOAuth.clientID,
					"code", pair.authorizationCode,
					"code_verifier", pair.codeVerifier,
					"redirect_uri", openaiCodexOAuth.deviceRedirectURI,
				)
				return codexTokenResponse(client, interaction.Signal(), "exchange", body)
			}}, nil
		}
		if result.status == 403 || result.status == 404 {
			return oauthDevicePollResult{status: "pending"}, nil
		}
		errorCode := ""
		if result.json != nil {
			if text, ok := strField(result.json, "error"); ok {
				errorCode = text
			} else if nested := objField(result.json, "error"); nested != nil {
				errorCode, _ = strField(nested, "code")
			}
		}
		switch errorCode {
		case "deviceauth_authorization_pending":
			return oauthDevicePollResult{status: "pending"}, nil
		case "slow_down":
			return oauthDevicePollResult{status: "slow_down"}, nil
		}
		message := fmt.Sprintf("OpenAI Codex device auth failed with status %d", result.status)
		if result.body != "" {
			message += ": " + result.body
		}
		return oauthDevicePollResult{status: "failed", message: message}, nil
	})
	if err != nil {
		return nil, err
	}
	return value, nil
}

// codexRefresh is refreshOpenAICodexToken.
func codexRefresh(client *http.Client, credential *jsObject, signal context.Context) (*jsObject, error) {
	body := oauthForm(
		"grant_type", "refresh_token",
		"refresh_token", oauthGrantString(credential, oauthRefreshField),
		"client_id", openaiCodexOAuth.clientID,
	)
	return codexTokenResponse(client, signal, "refresh", body)
}

// ---------------------------------------------------------------------------
// github-copilot
// ---------------------------------------------------------------------------

// copilotOAuthConfig is auth/oauth/github-copilot.js.
type copilotOAuthConfig struct {
	clientID     string
	apiVersion   string
	callbackHost string
}

var copilotOAuth = copilotOAuthConfig{
	clientID: "Iv1.b507a08c87ecfe98", apiVersion: "2026-06-01",
}

// copilotHeaders is COPILOT_HEADERS.
func copilotHeaders() map[string]string {
	return map[string]string{
		"User-Agent":             "GitHubCopilotChat/0.35.0",
		"Editor-Version":         "vscode/1.107.0",
		"Editor-Plugin-Version":  "copilot-chat/0.35.0",
		"Copilot-Integration-Id": "vscode-chat",
	}
}

// copilotEndpointOverride replaces the GitHub URLs (tests point the flow at a
// local server; production leaves it empty).
var copilotEndpointOverride struct {
	device       string
	accessToken  string
	copilotToken string
	apiBase      string
}

// copilotURLs is getUrls(domain).
func copilotURLs(domain string) (deviceCodeURL, accessTokenURL, copilotTokenURL string) {
	if copilotEndpointOverride.device != "" {
		return copilotEndpointOverride.device, copilotEndpointOverride.accessToken, copilotEndpointOverride.copilotToken
	}
	return "https://" + domain + "/login/device/code",
		"https://" + domain + "/login/oauth/access_token",
		"https://api." + domain + "/copilot_internal/v2/token"
}

// copilotBaseURLFromToken is getGitHubCopilotBaseUrl: the token's proxy-ep
// names the account's endpoint.
func copilotBaseURLFromToken(token, enterpriseDomain string) string {
	if copilotEndpointOverride.apiBase != "" {
		return copilotEndpointOverride.apiBase
	}
	if token != "" {
		if index := strings.Index(token, "proxy-ep="); index >= 0 {
			rest := token[index+len("proxy-ep="):]
			if end := strings.Index(rest, ";"); end >= 0 {
				rest = rest[:end]
			}
			host := strings.TrimPrefix(rest, "proxy.")
			return "https://api." + host
		}
	}
	if enterpriseDomain != "" {
		return "https://copilot-api." + enterpriseDomain
	}
	return "https://api.individual.githubcopilot.com"
}

// copilotEnterpriseDomain is copilotEnterpriseDomain.
func copilotEnterpriseDomain(credential *jsObject) string {
	value := oauthGrantString(credential, "enterpriseUrl")
	return normalizeCopilotDomain(value)
}

// normalizeCopilotDomain is normalizeDomain.
func normalizeCopilotDomain(input string) string {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		return ""
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "https://" + trimmed
	}
	parsed, err := parseURL(trimmed)
	if err != nil {
		return ""
	}
	return parsed.Hostname()
}

// copilotRefreshToken is refreshGitHubCopilotAccessToken.
func copilotRefreshToken(client *http.Client, refreshToken, enterpriseDomain string, signal context.Context) (*jsObject, error) {
	domain := enterpriseDomain
	if domain == "" {
		domain = "github.com"
	}
	_, _, copilotTokenURL := copilotURLs(domain)
	request, err := http.NewRequest(http.MethodGet, copilotTokenURL, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Authorization", "Bearer "+refreshToken)
	for name, value := range copilotHeaders() {
		request.Header.Set(name, value)
	}
	result, err := oauthSend(client, signal, request)
	if err != nil {
		return nil, err
	}
	if !result.ok() {
		return nil, &piError{message: fmt.Sprintf("%d %s: %s", result.status, http.StatusText(result.status), result.body)}
	}
	if result.json == nil {
		return nil, &piError{message: "Invalid Copilot token response"}
	}
	token, _ := strField(result.json, "token")
	expiresAt, _ := numField(result.json, "expires_at")
	if token == "" || expiresAt <= 0 {
		return nil, &piError{message: "Invalid Copilot token response fields"}
	}
	extras := []any{}
	if enterpriseDomain != "" {
		extras = append(extras, "enterpriseUrl", enterpriseDomain)
	}
	return oauthGrant(token, refreshToken, int64(expiresAt*1000)-oauthExpiringSkew.Milliseconds(), extras...), nil
}

// copilotLogin runs loginGitHubCopilot: device flow, token exchange, then the
// account's model list.
func copilotLogin(client *http.Client, interaction piAuthInteraction) (*jsObject, error) {
	input, err := interaction.Prompt(piAuthPrompt{
		Kind: "text", Message: "GitHub Enterprise URL/domain (blank for github.com)", Placeholder: "company.ghe.com",
	})
	if err != nil {
		return nil, err
	}
	if signal := interaction.Signal(); signal != nil && signal.Err() != nil {
		return nil, &piError{message: "Login cancelled"}
	}
	trimmed := strings.TrimSpace(input)
	enterpriseDomain := normalizeCopilotDomain(input)
	if trimmed != "" && enterpriseDomain == "" {
		return nil, &piError{message: "Invalid GitHub Enterprise URL/domain"}
	}
	domain := enterpriseDomain
	if domain == "" {
		domain = "github.com"
	}
	deviceCodeURL, accessTokenURL, _ := copilotURLs(domain)
	deviceResult, err := oauthDo(client, interaction.Signal(), http.MethodPost, deviceCodeURL, "application/x-www-form-urlencoded",
		oauthForm("client_id", copilotOAuth.clientID, "scope", "read:user"))
	if err != nil {
		return nil, err
	}
	if !deviceResult.ok() {
		return nil, &piError{message: fmt.Sprintf("%d %s: %s", deviceResult.status, http.StatusText(deviceResult.status), deviceResult.body)}
	}
	deviceCode, _ := strField(deviceResult.json, "device_code")
	userCode, _ := strField(deviceResult.json, "user_code")
	verificationURI, _ := strField(deviceResult.json, "verification_uri")
	expiresIn, _ := numField(deviceResult.json, "expires_in")
	interval, hasInterval := numField(deviceResult.json, "interval")
	if deviceCode == "" || userCode == "" || verificationURI == "" || expiresIn <= 0 {
		return nil, &piError{message: "Invalid device code response fields"}
	}
	trusted := trustedHTTPURL(verificationURI)
	if trusted == "" {
		return nil, &piError{message: "Untrusted verification_uri in device code response"}
	}
	var intervalSeconds *float64
	if hasInterval {
		intervalSeconds = &interval
	}
	interaction.Notify(piAuthEvent{
		Type: "device_code", UserCode: userCode, VerificationURI: trusted,
		IntervalSeconds: intervalSeconds, ExpiresInSeconds: floatPtr(expiresIn),
	})
	githubToken, err := oauthPollDeviceCode(intervalSeconds, floatPtr(expiresIn), interaction.Signal(), true, func() (oauthDevicePollResult, error) {
		result, err := oauthDo(client, interaction.Signal(), http.MethodPost, accessTokenURL, "application/x-www-form-urlencoded",
			oauthForm("client_id", copilotOAuth.clientID, "device_code", deviceCode,
				"grant_type", "urn:ietf:params:oauth:grant-type:device_code"))
		if err != nil {
			return oauthDevicePollResult{}, err
		}
		if result.json != nil {
			if accessToken, ok := strField(result.json, "access_token"); ok && accessToken != "" {
				return oauthDevicePollResult{status: "complete", value: func() (*jsObject, error) {
					return oauthGrant(accessToken, "", 0), nil
				}}, nil
			}
			errorCode, _ := strField(result.json, "error")
			switch errorCode {
			case "authorization_pending":
				return oauthDevicePollResult{status: "pending"}, nil
			case "slow_down":
				interval, hasInterval := numField(result.json, "interval")
				var seconds *float64
				if hasInterval && interval > 0 {
					seconds = &interval
				}
				return oauthDevicePollResult{status: "slow_down", intervalSeconds: seconds}, nil
			}
			if errorCode != "" {
				description := ""
				if text, ok := strField(result.json, "error_description"); ok && text != "" {
					description = ": " + text
				}
				return oauthDevicePollResult{status: "failed", message: "Device flow failed: " + errorCode + description}, nil
			}
		}
		if !result.ok() {
			return oauthDevicePollResult{status: "failed", message: fmt.Sprintf("%d %s: %s", result.status, http.StatusText(result.status), result.body)}, nil
		}
		return oauthDevicePollResult{status: "failed", message: "Invalid device token response"}, nil
	})
	if err != nil {
		return nil, err
	}
	githubAccessToken := oauthGrantString(githubToken, oauthAccessField)
	credential, err := copilotRefreshToken(client, githubAccessToken, enterpriseDomain, interaction.Signal())
	if err != nil {
		return nil, err
	}
	catalog, err := copilotModelCatalog(client, oauthGrantString(credential, oauthAccessField), enterpriseDomain, interaction.Signal(), 2, 5000)
	if err != nil {
		return nil, err
	}
	enabled := []string{}
	if len(catalog.policyModelIDs) > 0 {
		interaction.Notify(piAuthEvent{Type: "progress", Message: "Enabling models..."})
		enabled = copilotEnableModels(client, oauthGrantString(credential, oauthAccessField), catalog.policyModelIDs, enterpriseDomain, interaction.Signal())
	}
	available := append(append([]string{}, catalog.availableModelIDs...), enabled...)
	credential.set("availableModelIds", stringSliceValues(uniqueStrings(available)))
	credential.set("availableClassifierModelIds", catalog.classifierModelIDs)
	return credential, nil
}

// copilotCatalog is parseGitHubCopilotModelCatalog's result.
type copilotCatalog struct {
	availableModelIDs  []string
	classifierModelIDs []string
	policyModelIDs     []string
}

// copilotModelCatalog is fetchGitHubCopilotModels.
func copilotModelCatalog(client *http.Client, token, enterpriseDomain string, signal context.Context, maxRetries int, maxElapsedMs int64) (copilotCatalog, error) {
	baseURL := copilotBaseURLFromToken(token, enterpriseDomain)
	allowPolicyFallback := baseURL == "https://api.individual.githubcopilot.com"
	request, err := http.NewRequest(http.MethodGet, baseURL+"/models", nil)
	if err != nil {
		return copilotCatalog{}, err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Authorization", "Bearer "+token)
	for name, value := range copilotHeaders() {
		request.Header.Set(name, value)
	}
	request.Header.Set("X-GitHub-Api-Version", copilotOAuth.apiVersion)
	result, err := oauthSend(client, signal, request)
	if err != nil {
		return copilotCatalog{}, err
	}
	if !result.ok() {
		return copilotCatalog{}, &piError{message: fmt.Sprintf("%d %s: %s", result.status, http.StatusText(result.status), result.body)}
	}
	if result.json == nil {
		return copilotCatalog{}, &piError{message: "Invalid Copilot models response"}
	}
	return parseCopilotModelCatalog(result.json, allowPolicyFallback)
}

// parseCopilotModelCatalog is parseGitHubCopilotModelCatalog.
func parseCopilotModelCatalog(raw *jsObject, allowPolicyFallback bool) (copilotCatalog, error) {
	entries, ok := arrField(raw, "data")
	if !ok {
		return copilotCatalog{}, &piError{message: "Invalid Copilot models response"}
	}
	type accountModel struct {
		id            string
		modelType     string
		pickerEnabled bool
		policyState   string
	}
	var models []accountModel
	for _, entry := range entries {
		item, _ := entry.(*jsObject)
		if item == nil {
			continue
		}
		id, _ := strField(item, "id")
		if id == "" {
			continue
		}
		capabilities := objField(item, "capabilities")
		supports := objField(capabilities, "supports")
		if supports != nil {
			if toolCalls, ok := supports.get("tool_calls"); ok && toolCalls == false {
				continue
			}
		}
		modelType, _ := strField(capabilities, "type")
		picker, _ := item.get("model_picker_enabled")
		policy, _ := strField(objField(item, "policy"), "state")
		models = append(models, accountModel{id: id, modelType: modelType, pickerEnabled: picker == true, policyState: policy})
	}
	var classifierModelIDs, pickerModelIDs []string
	for _, model := range models {
		if model.modelType == "decisions" && model.policyState != "disabled" {
			classifierModelIDs = append(classifierModelIDs, model.id)
		}
		if model.pickerEnabled && model.policyState != "disabled" {
			pickerModelIDs = append(pickerModelIDs, model.id)
		}
	}
	usePolicyFallback := allowPolicyFallback && len(pickerModelIDs) == 0
	availableModelIDs := pickerModelIDs
	if len(pickerModelIDs) == 0 && allowPolicyFallback {
		availableModelIDs = nil
		for _, model := range models {
			if model.policyState == "enabled" {
				availableModelIDs = append(availableModelIDs, model.id)
			}
		}
	}
	var policyModelIDs []string
	for _, model := range models {
		if model.policyState != "unconfigured" {
			continue
		}
		if _, known := githubCopilotCatalogModels()[model.id]; !known {
			continue
		}
		if model.pickerEnabled || usePolicyFallback {
			policyModelIDs = append(policyModelIDs, model.id)
		}
	}
	return copilotCatalog{availableModelIDs: availableModelIDs, classifierModelIDs: classifierModelIDs, policyModelIDs: policyModelIDs}, nil
}

// copilotEnableModels is enableGitHubCopilotModels (best effort).
func copilotEnableModels(client *http.Client, token string, modelIDs []string, enterpriseDomain string, signal context.Context) []string {
	baseURL := copilotBaseURLFromToken(token, enterpriseDomain)
	enabled := []string{}
	for _, modelID := range modelIDs {
		request, err := http.NewRequest(http.MethodPost, baseURL+"/models/"+modelID+"/policy", strings.NewReader(`{"state":"enabled"}`))
		if err != nil {
			break
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", "Bearer "+token)
		for name, value := range copilotHeaders() {
			request.Header.Set(name, value)
		}
		request.Header.Set("openai-intent", "chat-policy")
		request.Header.Set("x-interaction-type", "chat-policy")
		result, err := oauthSend(client, signal, request)
		if err != nil {
			if signal != nil && signal.Err() != nil {
				break
			}
			continue
		}
		if result.status == 429 {
			break
		}
		if result.ok() {
			enabled = append(enabled, modelID)
		}
	}
	return enabled
}

// githubCopilotCatalogModels is GITHUB_COPILOT_MODELS (the installed catalog's
// chat models, by id).
func githubCopilotCatalogModels() map[string]bool {
	out := map[string]bool{}
	for _, model := range catalogModels("github-copilot") {
		out[model.ID] = true
	}
	return out
}

// copilotRefresh is refreshGitHubCopilotToken: the access token plus the
// account's model list.
func copilotRefresh(client *http.Client, credential *jsObject, signal context.Context) (*jsObject, error) {
	refreshed, err := copilotRefreshToken(client, oauthGrantString(credential, oauthRefreshField), copilotEnterpriseDomain(credential), signal)
	if err != nil {
		return nil, err
	}
	catalog, err := copilotModelCatalog(client, oauthGrantString(refreshed, oauthAccessField), copilotEnterpriseDomain(credential), signal, 0, 0)
	if err != nil {
		return nil, err
	}
	refreshed.set("availableModelIds", stringSliceValues(catalog.availableModelIDs))
	refreshed.set("availableClassifierModelIds", stringSliceValues(catalog.classifierModelIDs))
	return refreshed, nil
}

// ---------------------------------------------------------------------------
// kimi-coding
// ---------------------------------------------------------------------------

// kimiOAuthConfig is auth/oauth/kimi-coding.js.
type kimiOAuthConfig struct {
	oauthHost string
	clientID  string
}

var kimiOAuth = kimiOAuthConfig{oauthHost: "https://auth.kimi.com", clientID: "17e5f671-d194-4dfb-9706-5516cb48c098"}

// kimiHost is getOauthHost (KIMI_CODE_OAUTH_HOST / KIMI_OAUTH_HOST override).
func kimiHost(env map[string]string) string {
	override := providerEnv("KIMI_CODE_OAUTH_HOST", env)
	if override == "" {
		override = providerEnv("KIMI_OAUTH_HOST", env)
	}
	if override == "" {
		return kimiOAuth.oauthHost
	}
	return strings.TrimRight(override, "/")
}

// kimiToken is parseTokenResponse.
func kimiToken(json *jsObject, operation string) (*jsObject, error) {
	access, _ := strField(json, "access_token")
	refresh, _ := strField(json, "refresh_token")
	expiresIn, _ := numField(json, "expires_in")
	if access == "" || refresh == "" || expiresIn <= 0 {
		return nil, &piError{message: "Kimi Code token " + operation + " response missing fields: " + jsStringify(json)}
	}
	return oauthGrant(access, refresh, time.Now().UnixMilli()+int64(expiresIn*1000)), nil
}

// kimiLogin is loginKimiCoding.
func kimiLogin(client *http.Client, interaction piAuthInteraction, env map[string]string) (*jsObject, error) {
	host := kimiHost(env)
	result, err := oauthDo(client, interaction.Signal(), http.MethodPost, host+"/api/oauth/device_authorization",
		"application/x-www-form-urlencoded", oauthForm("client_id", kimiOAuth.clientID))
	if err != nil {
		return nil, err
	}
	if !result.ok() {
		message := fmt.Sprintf("Kimi Code device authorization failed with status %d", result.status)
		if result.body != "" {
			message += ": " + result.body
		}
		return nil, &piError{message: message}
	}
	deviceCode, _ := strField(result.json, "device_code")
	userCode, _ := strField(result.json, "user_code")
	verificationURI := trustedHTTPURL(oauthGrantString(result.json, "verification_uri"))
	verificationComplete := trustedHTTPURL(oauthGrantString(result.json, "verification_uri_complete"))
	if deviceCode == "" || userCode == "" || verificationURI == "" || verificationComplete == "" {
		return nil, &piError{message: "Invalid Kimi Code device authorization response: " + jsStringify(result.json)}
	}
	intervalSeconds := float64(5)
	if interval, ok := numField(result.json, "interval"); ok && interval > 0 {
		intervalSeconds = interval
	}
	expiresIn := float64(15 * 60)
	if expires, ok := numField(result.json, "expires_in"); ok && expires > 0 {
		expiresIn = expires
	}
	interaction.Notify(piAuthEvent{
		Type: "device_code", UserCode: userCode, VerificationURI: verificationComplete,
		IntervalSeconds: floatPtr(intervalSeconds), ExpiresInSeconds: floatPtr(expiresIn),
	})
	return oauthPollDeviceCode(&intervalSeconds, &expiresIn, interaction.Signal(), true, func() (oauthDevicePollResult, error) {
		body := oauthForm("client_id", kimiOAuth.clientID, "device_code", deviceCode,
			"grant_type", "urn:ietf:params:oauth:grant-type:device_code")
		result, err := oauthDo(client, interaction.Signal(), http.MethodPost, host+"/api/oauth/token", "application/x-www-form-urlencoded", body)
		if err != nil {
			return oauthDevicePollResult{}, err
		}
		if result.status >= 500 {
			message := fmt.Sprintf("Kimi Code device token request failed with status %d", result.status)
			if result.body != "" {
				message += ": " + result.body
			}
			return oauthDevicePollResult{status: "failed", message: message}, nil
		}
		if result.ok() {
			if access, ok := strField(result.json, "access_token"); ok && access != "" {
				grant, err := kimiToken(result.json, "poll")
				if err != nil {
					return oauthDevicePollResult{status: "failed", message: err.Error()}, nil
				}
				return oauthDevicePollResult{status: "complete", value: func() (*jsObject, error) { return grant, nil }}, nil
			}
		}
		errorCode, _ := strField(result.json, "error")
		switch errorCode {
		case "authorization_pending":
			return oauthDevicePollResult{status: "pending"}, nil
		case "slow_down":
			var seconds *float64
			if interval, ok := numField(result.json, "interval"); ok && interval > 0 {
				seconds = &interval
			}
			return oauthDevicePollResult{status: "slow_down", intervalSeconds: seconds}, nil
		case "expired_token":
			return oauthDevicePollResult{status: "failed", message: "Kimi Code device authorization expired. Please restart login."}, nil
		case "access_denied":
			return oauthDevicePollResult{status: "failed", message: "Kimi Code login was denied."}, nil
		}
		message := fmt.Sprintf("Kimi Code device token request failed (status %d)", result.status)
		if errorCode != "" {
			description := ""
			if text, ok := strField(result.json, "error_description"); ok && text != "" {
				description = ": " + text
			}
			message += ": " + errorCode + description
		}
		return oauthDevicePollResult{status: "failed", message: message}, nil
	})
}

// kimiRefresh is refreshToken (with the flow's retry policy).
func kimiRefresh(client *http.Client, credential *jsObject, signal context.Context, env map[string]string) (*jsObject, error) {
	host := kimiHost(env)
	var lastErr error
	for attempt := 0; attempt <= 3; attempt++ {
		if attempt > 0 {
			if err := oauthAbortableSleep(1000*int64(1<<(attempt-1)), signal, "Kimi Code token refresh aborted"); err != nil {
				return nil, err
			}
		}
		if signal != nil && signal.Err() != nil {
			return nil, &piError{message: "Kimi Code token refresh aborted"}
		}
		body := oauthForm("client_id", kimiOAuth.clientID, "grant_type", "refresh_token",
			"refresh_token", oauthGrantString(credential, oauthRefreshField))
		result, err := oauthDo(client, signal, http.MethodPost, host+"/api/oauth/token", "application/x-www-form-urlencoded", body)
		if err != nil {
			lastErr = err
			continue
		}
		if result.ok() {
			return kimiToken(result.json, "refresh")
		}
		errorCode, _ := strField(result.json, "error")
		if result.status == 401 || result.status == 403 || errorCode == "invalid_grant" {
			description := ""
			if text, ok := strField(result.json, "error_description"); ok && text != "" {
				description = ": " + text
			}
			return nil, &piError{message: fmt.Sprintf("Kimi Code token refresh unauthorized (status %d)%s", result.status, description)}
		}
		if (result.status == 429 || result.status >= 500) && attempt < 3 {
			lastErr = &piError{message: fmt.Sprintf("Kimi Code token refresh failed with status %d", result.status)}
			continue
		}
		return nil, &piError{message: fmt.Sprintf("Kimi Code token refresh failed with status %d: %s", result.status, result.body)}
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, &piError{message: "Kimi Code token refresh failed"}
}

// ---------------------------------------------------------------------------
// meta
// ---------------------------------------------------------------------------

// metaOAuthConfig is auth/oauth/meta.js.
type metaOAuthConfig struct {
	deviceAuthorizationURL string
	deviceTokenURL         string
	apiKeyMintURL          string
	clientID               string
}

var metaOAuth = metaOAuthConfig{
	deviceAuthorizationURL: "https://auth.meta.com/oidc/device/authorization/",
	deviceTokenURL:         "https://auth.meta.com/oidc/device/token/",
	apiKeyMintURL:          "https://api.meta.ai/muse-code/key",
	clientID:               "1031625952748946",
}

// metaErrorDetail is errorDetail.
func metaErrorDetail(json *jsObject) string {
	for _, key := range []string{"error_description", "detail", "message", "error"} {
		if text, ok := strField(json, key); ok && strings.TrimSpace(text) != "" {
			return ": " + strings.TrimSpace(text)
		}
	}
	return ""
}

// metaMintKey exchanges an identity token for a Model API key.
func metaMintKey(client *http.Client, identityToken string, signal context.Context) (*jsObject, error) {
	request, err := http.NewRequest(http.MethodPost, metaOAuth.apiKeyMintURL, strings.NewReader("{}"))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Authorization", "Bearer "+identityToken)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("x-api-version", "1.0.0")
	result, err := oauthSend(client, signal, request)
	if err != nil {
		return nil, err
	}
	if result.status == 401 || result.status == 403 {
		return nil, &piError{message: fmt.Sprintf("Meta session expired (status %d). Run `/login meta` to sign in again.%s", result.status, metaErrorDetail(result.json))}
	}
	if !result.ok() {
		return nil, &piError{message: fmt.Sprintf("Meta API key mint failed with status %d%s", result.status, metaErrorDetail(result.json))}
	}
	apiKey, _ := strField(result.json, "api_key")
	if apiKey == "" {
		actionURL := trustedHTTPURL(oauthGrantString(result.json, "action_url"))
		message := "Meta did not issue an API key."
		if actionURL != "" {
			message += " Complete setup at " + actionURL
		}
		return nil, &piError{message: message}
	}
	return oauthGrant(apiKey, identityToken, time.Now().UnixMilli()+(24*60*60*1000)), nil
}

// metaLogin is loginMeta.
func metaLogin(client *http.Client, interaction piAuthInteraction) (*jsObject, error) {
	result, err := oauthDo(client, interaction.Signal(), http.MethodPost, metaOAuth.deviceAuthorizationURL,
		"application/x-www-form-urlencoded", oauthForm("client_id", metaOAuth.clientID))
	if err != nil {
		return nil, err
	}
	if !result.ok() {
		return nil, &piError{message: fmt.Sprintf("Meta device authorization failed with status %d%s", result.status, metaErrorDetail(result.json))}
	}
	deviceCode, _ := strField(result.json, "device_code")
	userCode, _ := strField(result.json, "user_code")
	verificationURI := trustedHTTPURL(oauthGrantString(result.json, "verification_uri_complete"))
	if verificationURI == "" {
		verificationURI = trustedHTTPURL(oauthGrantString(result.json, "verification_uri"))
	}
	if deviceCode == "" || userCode == "" || verificationURI == "" {
		return nil, &piError{message: "Invalid Meta device authorization response: " + jsStringify(result.json)}
	}
	var intervalSeconds, expiresIn *float64
	if interval, ok := numField(result.json, "interval"); ok && interval > 0 {
		intervalSeconds = &interval
	}
	if expires, ok := numField(result.json, "expires_in"); ok && expires > 0 {
		expiresIn = &expires
	}
	interaction.Notify(piAuthEvent{
		Type: "device_code", UserCode: userCode, VerificationURI: verificationURI,
		IntervalSeconds: intervalSeconds, ExpiresInSeconds: expiresIn,
	})
	identityToken, err := oauthPollDeviceCode(intervalSeconds, expiresIn, interaction.Signal(), true, func() (oauthDevicePollResult, error) {
		body := oauthForm("grant_type", "urn:ietf:params:oauth:grant-type:device_code",
			"device_code", deviceCode, "client_id", metaOAuth.clientID)
		result, err := oauthDo(client, interaction.Signal(), http.MethodPost, metaOAuth.deviceTokenURL, "application/x-www-form-urlencoded", body)
		if err != nil {
			return oauthDevicePollResult{}, err
		}
		if result.ok() {
			if accessToken, ok := strField(result.json, "access_token"); ok && accessToken != "" {
				return oauthDevicePollResult{status: "complete", value: func() (*jsObject, error) {
					return oauthGrant(accessToken, "", 0), nil
				}}, nil
			}
		}
		errorCode, _ := strField(result.json, "error")
		switch errorCode {
		case "authorization_pending":
			return oauthDevicePollResult{status: "pending"}, nil
		case "slow_down":
			var seconds *float64
			if interval, ok := numField(result.json, "interval"); ok && interval > 0 {
				seconds = &interval
			}
			return oauthDevicePollResult{status: "slow_down", intervalSeconds: seconds}, nil
		case "access_denied":
			return oauthDevicePollResult{status: "failed", message: "Meta login was denied."}, nil
		case "expired_token":
			return oauthDevicePollResult{status: "failed", message: "Meta device authorization expired. Please restart login."}, nil
		}
		return oauthDevicePollResult{status: "failed", message: fmt.Sprintf("Meta device token request failed with status %d%s", result.status, metaErrorDetail(result.json))}, nil
	})
	if err != nil {
		if signal := interaction.Signal(); signal != nil && signal.Err() != nil {
			return nil, &piError{message: "Login cancelled"}
		}
		return nil, err
	}
	interaction.Notify(piAuthEvent{Type: "progress", Message: "Enabling Meta Model API access..."})
	return metaMintKey(client, oauthGrantString(identityToken, oauthAccessField), interaction.Signal())
}

// ---------------------------------------------------------------------------
// openrouter
// ---------------------------------------------------------------------------

// openrouterOAuthConfig is auth/oauth/openrouter.js.
type openrouterOAuthConfig struct {
	authorizeURL string
	tokenURL     string
	callbackHost string
}

var openrouterOAuth = openrouterOAuthConfig{
	authorizeURL: "https://openrouter.ai/auth", tokenURL: "https://openrouter.ai/api/v1/auth/keys",
}

// openrouterExchange is exchangeAuthorizationCode: a permanent, user-controlled
// API key rather than an expiring token pair.
func openrouterExchange(client *http.Client, code, verifier string, signal context.Context) (*jsObject, error) {
	result, err := oauthDo(client, signal, http.MethodPost, openrouterOAuth.tokenURL, "application/json",
		oauthJSONBody("code", code, "code_verifier", verifier, "code_challenge_method", "S256"))
	if err != nil {
		if signal != nil && signal.Err() != nil {
			return nil, &piError{message: "Login cancelled"}
		}
		return nil, err
	}
	if !result.ok() {
		detail := ""
		if result.json != nil {
			for _, key := range []string{"error_description", "message"} {
				if text, ok := strField(result.json, key); ok && text != "" {
					detail = ": " + text
					break
				}
			}
			if detail == "" {
				if text, ok := strField(result.json, "error"); ok && text != "" {
					detail = ": " + text
				}
			}
		}
		return nil, &piError{message: fmt.Sprintf("OpenRouter OAuth key exchange failed (HTTP %d)%s", result.status, detail)}
	}
	key, _ := strField(result.json, "key")
	if key == "" {
		return nil, &piError{message: `OpenRouter OAuth response carries no "key"`}
	}
	return oauthGrant(key, "", javaScriptMaxSafeInteger), nil
}

// openrouterLogin is loginOpenRouter.
func openrouterLogin(client *http.Client, interaction piAuthInteraction) (*jsObject, error) {
	verifier, challenge, err := oauthPKCE()
	if err != nil {
		return nil, err
	}
	// OpenRouter sends no `state`; the random path keeps stray requests from
	// completing the sign-in.
	callback, err := startOAuthCallbackServer("OpenRouter", oauthCallbackHost(nil), "", 0, "/oauth/callback/"+oauthRandomUUID(), "",
		func(code string) (string, error) { return code, nil }, interaction.Signal())
	if err != nil {
		return nil, err
	}
	defer callback.close()
	authorize := openrouterOAuth.authorizeURL + "?" + oauthForm(
		"callback_url", callback.RedirectURI,
		"code_challenge", challenge,
		"code_challenge_method", "S256",
	)
	interaction.Notify(piAuthEvent{Type: "progress", Message: "Listening for OpenRouter OAuth callback on " + callback.RedirectURI})
	interaction.Notify(piAuthEvent{
		Type: "auth_url", URL: authorize,
		Instructions: "Complete sign-in in your browser. If the browser is on another machine, paste the final redirect URL here.",
	})
	outcome, err := waitForCallbackOrManualInput(interaction, callback,
		"Complete sign-in in your browser, or paste the authorization code / redirect URL here:", callback.RedirectURI)
	if err != nil {
		return nil, err
	}
	code := ""
	if outcome.ambiguous {
		code = outcome.value
	} else {
		parsedCode, _ := parseOAuthCodeInput(outcome.input)
		code = parsedCode
	}
	if code == "" {
		return nil, &piError{message: "Missing authorization code"}
	}
	interaction.Notify(piAuthEvent{Type: "progress", Message: "Exchanging authorization code for an API key..."})
	return openrouterExchange(client, code, verifier, interaction.Signal())
}

// ---------------------------------------------------------------------------
// radius
// ---------------------------------------------------------------------------

// radiusOAuthConfig is auth/oauth/radius.js (endpoints live on the gateway).
type radiusOAuthConfig struct {
	gateway      string
	callbackHost string
	callbackPort int
	callbackPath string
	clientID     string
	scope        string
}

var radiusOAuth = radiusOAuthConfig{
	gateway: "https://radius.pi.dev", callbackHost: "127.0.0.1", callbackPort: 1456,
	callbackPath: "/oauth/callback", clientID: "pi-gateway", scope: "gateway offline_access",
}

// radiusRedirectURI is REDIRECT_URI.
func radiusRedirectURI() string {
	return fmt.Sprintf("http://%s:%d%s", radiusOAuth.callbackHost, radiusOAuth.callbackPort, radiusOAuth.callbackPath)
}

// radiusTokenGrant is requestOAuthToken.
func radiusTokenGrant(client *http.Client, body string, signal context.Context) (*jsObject, error) {
	result, err := oauthDo(client, signal, http.MethodPost, radiusOAuth.gateway+"/v1/oauth/token", "application/x-www-form-urlencoded", body)
	if err != nil {
		return nil, err
	}
	if !result.ok() {
		return nil, radiusOAuthError(result)
	}
	access, _ := strField(result.json, "access_token")
	refresh, _ := strField(result.json, "refresh_token")
	expiresIn, _ := numField(result.json, "expires_in")
	if access == "" || refresh == "" || expiresIn <= 0 {
		return nil, &piError{message: "Radius OAuth token response is missing fields"}
	}
	return oauthGrant(access, refresh, oauthTokenExpiry(expiresIn, time.Minute), "scope", oauthGrantString(result.json, "scope")), nil
}

// radiusOAuthError is readOAuthResponseError.
func radiusOAuthError(result oauthHTTPResult) error {
	errorCode, description := "", ""
	if result.json != nil {
		errorCode, _ = strField(result.json, "error")
		description, _ = strField(result.json, "error_description")
	}
	if errorCode == "" && description == "" {
		description = result.body
	}
	detail := description
	if errorCode != "" {
		detail = errorCode
		if description != "" {
			detail = errorCode + ": " + description
		}
	}
	if detail == "" {
		detail = strconv.Itoa(result.status)
	}
	return &radiusOAuthStatusError{status: result.status, oauthError: errorCode, message: "Radius OAuth token request failed: " + detail}
}

// radiusOAuthStatusError keeps the OAuth error code for the device-code loop.
type radiusOAuthStatusError struct {
	status     int
	oauthError string
	message    string
}

func (e *radiusOAuthStatusError) Error() string { return e.message }

// radiusLogin is createRadiusOAuth's login (browser or device code).
func radiusLogin(client *http.Client, interaction piAuthInteraction) (*jsObject, error) {
	method, err := interaction.Prompt(piAuthPrompt{
		Kind: "select", Message: "Sign in to Radius:",
		Options: []piAuthPromptOption{
			{ID: "browser", Label: "Sign in with browser (recommended)"},
			{ID: "device-code", Label: "Sign in with device code (when signing in from another device)"},
		},
	})
	if err != nil {
		return nil, err
	}
	switch method {
	case "device-code":
		return radiusLoginDeviceCode(client, interaction)
	case "browser":
		discovery, err := oauthDo(client, interaction.Signal(), http.MethodGet, radiusOAuth.gateway+"/v1/oauth", "", "")
		if err != nil {
			return nil, err
		}
		if !discovery.ok() {
			return nil, &piError{message: fmt.Sprintf("Could not load Radius OAuth config from %s: %d %s", radiusOAuth.gateway, discovery.status, discovery.body)}
		}
		authorizationEndpoint := trustedHTTPURL(oauthGrantString(discovery.json, "authorizationEndpoint"))
		if authorizationEndpoint == "" {
			return nil, &piError{message: "Invalid Radius OAuth config from " + radiusOAuth.gateway}
		}
		return radiusLoginBrowser(client, authorizationEndpoint, interaction)
	}
	return nil, &piError{message: "Unknown Radius sign-in method: " + method}
}

// radiusLoginBrowser is loginWithBrowser.
func radiusLoginBrowser(client *http.Client, authorizationEndpoint string, interaction piAuthInteraction) (*jsObject, error) {
	verifier, challenge, err := oauthPKCE()
	if err != nil {
		return nil, err
	}
	state := oauthRandomUUID()
	authorize := authorizationEndpoint + "?" + oauthForm(
		"response_type", "code",
		"client_id", radiusOAuth.clientID,
		"redirect_uri", radiusRedirectURI(),
		"scope", radiusOAuth.scope,
		"code_challenge", challenge,
		"code_challenge_method", "S256",
		"handoff", "url",
		"state", state,
	)
	var grant *jsObject
	callback, err := startOAuthCallbackServer("Radius", radiusOAuth.callbackHost, "", radiusOAuth.callbackPort, radiusOAuth.callbackPath, state,
		func(code string) (string, error) {
			exchanged, err := radiusTokenGrant(client, oauthForm(
				"grant_type", "authorization_code",
				"client_id", radiusOAuth.clientID,
				"redirect_uri", radiusRedirectURI(),
				"code", code,
				"code_verifier", verifier,
			), interaction.Signal())
			if err != nil {
				return "", err
			}
			grant = exchanged
			return "granted", nil
		}, interaction.Signal())
	if err != nil {
		return nil, err
	}
	defer callback.close()
	interaction.Notify(piAuthEvent{Type: "progress", Message: "Listening for OAuth callback on " + radiusRedirectURI()})
	interaction.Notify(piAuthEvent{Type: "auth_url", URL: authorize, Instructions: "Continue in your browser."})
	outcome, err := waitForCallbackOrManualInput(interaction, callback, "Continue in your browser.", radiusRedirectURI())
	if err != nil {
		return nil, err
	}
	if !outcome.ambiguous {
		code, _ := parseOAuthCodeInput(outcome.input)
		if code == "" {
			return nil, &piError{message: "Missing authorization code"}
		}
		grant, err = radiusTokenGrant(client, oauthForm(
			"grant_type", "authorization_code",
			"client_id", radiusOAuth.clientID,
			"redirect_uri", radiusRedirectURI(),
			"code", code,
			"code_verifier", verifier,
		), interaction.Signal())
		if err != nil {
			return nil, err
		}
	}
	if grant == nil {
		return nil, &piError{message: "OAuth callback did not complete."}
	}
	return grant, nil
}

// radiusLoginDeviceCode is loginWithDeviceCode.
func radiusLoginDeviceCode(client *http.Client, interaction piAuthInteraction) (*jsObject, error) {
	result, err := oauthDo(client, interaction.Signal(), http.MethodPost, radiusOAuth.gateway+"/v1/oauth/device",
		"application/x-www-form-urlencoded", oauthForm("client_id", radiusOAuth.clientID, "scope", radiusOAuth.scope))
	if err != nil {
		return nil, err
	}
	if !result.ok() {
		return nil, radiusOAuthError(result)
	}
	deviceCode, _ := strField(result.json, "device_code")
	userCode, _ := strField(result.json, "user_code")
	expiresIn, _ := numField(result.json, "expires_in")
	verificationURI := trustedHTTPURL(oauthGrantString(result.json, "verification_uri"))
	if deviceCode == "" || userCode == "" || expiresIn <= 0 || verificationURI == "" {
		return nil, &piError{message: "Radius OAuth device authorization response is missing required fields"}
	}
	var intervalSeconds *float64
	if interval, ok := numField(result.json, "interval"); ok {
		intervalSeconds = &interval
	}
	interaction.Notify(piAuthEvent{
		Type: "device_code", UserCode: userCode, VerificationURI: verificationURI,
		IntervalSeconds: intervalSeconds, ExpiresInSeconds: floatPtr(expiresIn),
	})
	return oauthPollDeviceCode(intervalSeconds, &expiresIn, interaction.Signal(), false, func() (oauthDevicePollResult, error) {
		grant, err := radiusTokenGrant(client, oauthForm(
			"grant_type", "urn:ietf:params:oauth:grant-type:device_code",
			"client_id", radiusOAuth.clientID,
			"device_code", deviceCode,
		), interaction.Signal())
		if err != nil {
			var statusErr *radiusOAuthStatusError
			if !errors.As(err, &statusErr) {
				return oauthDevicePollResult{}, err
			}
			switch statusErr.oauthError {
			case "authorization_pending":
				return oauthDevicePollResult{status: "pending"}, nil
			case "slow_down":
				return oauthDevicePollResult{status: "slow_down"}, nil
			case "expired_token":
				return oauthDevicePollResult{status: "failed", message: "Device authorization expired."}, nil
			case "access_denied":
				return oauthDevicePollResult{status: "failed", message: "Device authorization was denied."}, nil
			}
			return oauthDevicePollResult{}, err
		}
		return oauthDevicePollResult{status: "complete", value: func() (*jsObject, error) { return grant, nil }}, nil
	})
}

// radiusRefresh is createRadiusOAuth's refresh.
func radiusRefresh(client *http.Client, credential *jsObject, signal context.Context) (*jsObject, error) {
	return radiusTokenGrant(client, oauthForm(
		"grant_type", "refresh_token",
		"client_id", radiusOAuth.clientID,
		"refresh_token", oauthGrantString(credential, oauthRefreshField),
	), signal)
}

// ---------------------------------------------------------------------------
// xai
// ---------------------------------------------------------------------------

// xaiOAuthConfig is auth/oauth/xai.js.
type xaiOAuthConfig struct {
	deviceCodeURL string
	tokenURL      string
	clientID      string
	scope         string
}

var xaiOAuth = xaiOAuthConfig{
	deviceCodeURL: "https://auth.x.ai/oauth2/device/code",
	tokenURL:      "https://auth.x.ai/oauth2/token",
	clientID:      "b1a00492-073a-47ea-816f-4c329264a828",
	scope:         "openid profile email offline_access grok-cli:access api:access",
}

// xaiCredentials is credentialsFromTokenResponse.
func xaiCredentials(body *jsObject, previousRefresh string) (*jsObject, error) {
	access, _ := strField(body, "access_token")
	if access == "" {
		return nil, &piError{message: "Invalid xAI OAuth response field: access_token"}
	}
	refresh, _ := strField(body, "refresh_token")
	if refresh == "" {
		if previousRefresh == "" {
			return nil, &piError{message: "Invalid xAI OAuth response field: refresh_token"}
		}
		refresh = previousRefresh
	}
	expiresIn := float64(3600)
	if value, ok := numField(body, "expires_in"); ok {
		if value <= 0 {
			return nil, &piError{message: "Invalid xAI OAuth response field: expires_in"}
		}
		expiresIn = value
	}
	return oauthGrant(access, refresh, oauthTokenExpiry(expiresIn, oauthExpiringSkew)), nil
}

// xaiLogin is loginXai.
func xaiLogin(client *http.Client, interaction piAuthInteraction) (*jsObject, error) {
	result, err := oauthDo(client, interaction.Signal(), http.MethodPost, xaiOAuth.deviceCodeURL,
		"application/x-www-form-urlencoded", oauthForm(
			"client_id", xaiOAuth.clientID, "scope", xaiOAuth.scope, "referrer", "pi"))
	if err != nil {
		return nil, err
	}
	if !result.ok() {
		return nil, xaiRequestFailure("device authorization", result)
	}
	deviceCode, _ := strField(result.json, "device_code")
	userCode, _ := strField(result.json, "user_code")
	verificationURI, _ := strField(result.json, "verification_uri")
	expiresIn, _ := numField(result.json, "expires_in")
	if deviceCode == "" || userCode == "" || verificationURI == "" || expiresIn <= 0 {
		return nil, &piError{message: "Invalid xAI OAuth device code response"}
	}
	trustedVerification := trustedHTTPURL(verificationURI)
	if trustedVerification == "" || !strings.HasPrefix(trustedVerification, "https://") {
		return nil, &piError{message: "Untrusted verification URI in xAI OAuth response"}
	}
	verificationComplete := ""
	if value, ok := strField(result.json, "verification_uri_complete"); ok && value != "" {
		verificationComplete = trustedHTTPURL(value)
		if verificationComplete == "" || !strings.HasPrefix(verificationComplete, "https://") {
			return nil, &piError{message: "Untrusted verification URI in xAI OAuth response"}
		}
	}
	var intervalSeconds *float64
	if interval, ok := numField(result.json, "interval"); ok && interval > 0 {
		intervalSeconds = &interval
	}
	notifiedURI := trustedVerification
	if verificationComplete != "" {
		notifiedURI = verificationComplete
	}
	interaction.Notify(piAuthEvent{
		Type: "device_code", UserCode: userCode, VerificationURI: notifiedURI,
		IntervalSeconds: intervalSeconds, ExpiresInSeconds: floatPtr(expiresIn),
	})
	return oauthPollDeviceCode(intervalSeconds, &expiresIn, interaction.Signal(), true, func() (oauthDevicePollResult, error) {
		result, err := oauthDo(client, interaction.Signal(), http.MethodPost, xaiOAuth.tokenURL, "application/x-www-form-urlencoded",
			oauthForm(
				"grant_type", "urn:ietf:params:oauth:grant-type:device_code",
				"client_id", xaiOAuth.clientID,
				"device_code", deviceCode,
			))
		if err != nil {
			return oauthDevicePollResult{}, err
		}
		if result.ok() {
			grant, err := xaiCredentials(result.json, "")
			if err != nil {
				return oauthDevicePollResult{status: "failed", message: err.Error()}, nil
			}
			return oauthDevicePollResult{status: "complete", value: func() (*jsObject, error) { return grant, nil }}, nil
		}
		errorCode, _ := strField(result.json, "error")
		switch errorCode {
		case "authorization_pending":
			return oauthDevicePollResult{status: "pending"}, nil
		case "slow_down":
			var seconds *float64
			if interval, ok := numField(result.json, "interval"); ok {
				seconds = &interval
			}
			return oauthDevicePollResult{status: "slow_down", intervalSeconds: seconds}, nil
		case "access_denied", "authorization_denied":
			return oauthDevicePollResult{status: "failed", message: "xAI device authorization was denied"}, nil
		case "expired_token":
			return oauthDevicePollResult{status: "failed", message: "xAI device code expired"}, nil
		}
		return oauthDevicePollResult{status: "failed", message: xaiRequestFailure("device token polling", result).Error()}, nil
	})
}

// xaiRequestFailure is requestFailure.
func xaiRequestFailure(action string, result oauthHTTPResult) error {
	detail := ""
	if result.json != nil {
		errorCode, _ := strField(result.json, "error")
		description, _ := strField(result.json, "error_description")
		parts := []string{}
		if errorCode != "" {
			parts = append(parts, errorCode)
		}
		if description != "" {
			parts = append(parts, description)
		}
		detail = strings.Join(parts, ": ")
	}
	message := fmt.Sprintf("xAI OAuth %s failed (HTTP %d)", action, result.status)
	if detail != "" {
		message += ": " + detail
	}
	return &piError{message: message}
}

// xaiRefresh is refreshXaiToken.
func xaiRefresh(client *http.Client, credential *jsObject, signal context.Context) (*jsObject, error) {
	result, err := oauthDo(client, signal, http.MethodPost, xaiOAuth.tokenURL, "application/x-www-form-urlencoded", oauthForm(
		"grant_type", "refresh_token",
		"client_id", xaiOAuth.clientID,
		"refresh_token", oauthGrantString(credential, oauthRefreshField),
	))
	if err != nil {
		return nil, err
	}
	if !result.ok() {
		return nil, xaiRequestFailure("token refresh", result)
	}
	return xaiCredentials(result.json, oauthGrantString(credential, oauthRefreshField))
}

// ---------------------------------------------------------------------------
// provider map
// ---------------------------------------------------------------------------

// oauthProviderAuth is auth/oauth/load.js: the OAuth flow one catalog provider
// advertises, or nil when it ships none.
func oauthProviderAuth(providerID string) *piOAuthAuth {
	switch providerID {
	case "anthropic":
		return &piOAuthAuth{
			Name: "Anthropic (Claude Pro/Max)", IsSubscription: true,
			Login: func(interaction piAuthInteraction) (*jsObject, error) { return anthropicLogin(nil, interaction) },
			Refresh: func(credential *jsObject, signal context.Context) (*jsObject, error) {
				return anthropicRefresh(nil, credential, signal)
			},
			ToAuth: func(credential *jsObject) (*piAuthResult, error) {
				return &piAuthResult{APIKey: oauthGrantString(credential, oauthAccessField)}, nil
			},
		}
	case "openai-codex":
		return &piOAuthAuth{
			Name: "OpenAI (ChatGPT Plus/Pro)", IsSubscription: true,
			Login: func(interaction piAuthInteraction) (*jsObject, error) { return codexLogin(nil, interaction) },
			Refresh: func(credential *jsObject, signal context.Context) (*jsObject, error) {
				return codexRefresh(nil, credential, signal)
			},
			ToAuth: func(credential *jsObject) (*piAuthResult, error) {
				return &piAuthResult{APIKey: oauthGrantString(credential, oauthAccessField)}, nil
			},
		}
	case "openai":
		return &piOAuthAuth{
			Name: "OpenAI (ChatGPT subscription)", LoginLabel: "Sign in with ChatGPT", IsSubscription: true,
			Login: func(interaction piAuthInteraction) (*jsObject, error) { return openaiChatGPTLogin(nil, interaction) },
			Refresh: func(credential *jsObject, signal context.Context) (*jsObject, error) {
				return openaiChatGPTRefresh(nil, credential, signal)
			},
			ToAuth: func(credential *jsObject) (*piAuthResult, error) {
				return &piAuthResult{APIKey: oauthGrantString(credential, oauthAccessField)}, nil
			},
		}
	case "github-copilot":
		return &piOAuthAuth{
			Name: "GitHub Copilot", IsSubscription: true,
			Login: func(interaction piAuthInteraction) (*jsObject, error) { return copilotLogin(nil, interaction) },
			Refresh: func(credential *jsObject, signal context.Context) (*jsObject, error) {
				return copilotRefresh(nil, credential, signal)
			},
			ToAuth: func(credential *jsObject) (*piAuthResult, error) {
				access := oauthGrantString(credential, oauthAccessField)
				return &piAuthResult{APIKey: access, BaseURL: copilotBaseURLFromToken(access, copilotEnterpriseDomain(credential))}, nil
			},
		}
	case "kimi-coding":
		return &piOAuthAuth{
			Name: "Kimi Code (subscription)", LoginLabel: "Sign in with Kimi Code", IsSubscription: true,
			Login: func(interaction piAuthInteraction) (*jsObject, error) { return kimiLogin(nil, interaction, nil) },
			Refresh: func(credential *jsObject, signal context.Context) (*jsObject, error) {
				return kimiRefresh(nil, credential, signal, nil)
			},
			ToAuth: func(credential *jsObject) (*piAuthResult, error) {
				return &piAuthResult{Headers: newHeaderList().set("Authorization", "Bearer "+oauthGrantString(credential, oauthAccessField))}, nil
			},
		}
	case "meta":
		return &piOAuthAuth{
			Name: "Meta (Muse subscription)", LoginLabel: "Sign in with Meta", IsSubscription: true,
			Login: func(interaction piAuthInteraction) (*jsObject, error) { return metaLogin(nil, interaction) },
			Refresh: func(credential *jsObject, signal context.Context) (*jsObject, error) {
				return metaMintKey(nil, oauthGrantString(credential, oauthRefreshField), signal)
			},
			ToAuth: func(credential *jsObject) (*piAuthResult, error) {
				return &piAuthResult{APIKey: oauthGrantString(credential, oauthAccessField)}, nil
			},
		}
	case "openrouter":
		return &piOAuthAuth{
			Name: "OpenRouter OAuth", LoginLabel: "Sign in with OpenRouter",
			Login:   func(interaction piAuthInteraction) (*jsObject, error) { return openrouterLogin(nil, interaction) },
			Refresh: func(credential *jsObject, signal context.Context) (*jsObject, error) { return credential, nil },
			ToAuth: func(credential *jsObject) (*piAuthResult, error) {
				return &piAuthResult{APIKey: oauthGrantString(credential, oauthAccessField)}, nil
			},
		}
	case "radius":
		return &piOAuthAuth{
			Name:  "Radius",
			Login: func(interaction piAuthInteraction) (*jsObject, error) { return radiusLogin(nil, interaction) },
			Refresh: func(credential *jsObject, signal context.Context) (*jsObject, error) {
				return radiusRefresh(nil, credential, signal)
			},
			ToAuth: func(credential *jsObject) (*piAuthResult, error) {
				return &piAuthResult{APIKey: oauthGrantString(credential, oauthAccessField)}, nil
			},
		}
	case "xai":
		return &piOAuthAuth{
			Name: "xAI (Grok/X subscription)", LoginLabel: "Sign in with SuperGrok or X Premium", IsSubscription: true,
			Login: func(interaction piAuthInteraction) (*jsObject, error) { return xaiLogin(nil, interaction) },
			Refresh: func(credential *jsObject, signal context.Context) (*jsObject, error) {
				return xaiRefresh(nil, credential, signal)
			},
			ToAuth: func(credential *jsObject) (*piAuthResult, error) {
				return &piAuthResult{APIKey: oauthGrantString(credential, oauthAccessField)}, nil
			},
		}
	}
	return nil
}
