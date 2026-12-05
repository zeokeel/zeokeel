// Go-only: the Cloudflare provider wrappers (pi-ai
// providers/cloudflare-auth.js and providers/cloudflare-stream.js).
//
// Both catalog providers serve ordinary protocols; the wrapper contributes two
// things: an auth resolution that merges the API key with the account (and
// gateway) id per field from a stored credential or the ambient environment,
// and a base-URL substitution that materializes the `{CLOUDFLARE_ACCOUNT_ID}` /
// `{CLOUDFLARE_GATEWAY_ID}` placeholders in the catalog endpoint before
// dispatch.
//
// AI Gateway authenticates with `cf-aig-authorization` and must suppress the
// driver's own `Authorization` / `x-api-key` headers: a request-supplied
// provider auth header would override the gateway's stored keys.

package llmpiai

import "strings"

// Cloudflare environment names (cloudflare-auth.js constants).
const (
	cloudflareAPIKey    = "CLOUDFLARE_API_KEY"
	cloudflareAccountID = "CLOUDFLARE_ACCOUNT_ID"
	cloudflareGatewayID = "CLOUDFLARE_GATEWAY_ID"
)

// cloudflareAuthKind selects the placeholder set (and the auth header shape)
// of one Cloudflare provider.
type cloudflareAuthKind int

const (
	cloudflareWorkersAI cloudflareAuthKind = iota
	cloudflareAIGateway
)

// isCloudflareProvider reports whether the catalog provider is wrapped by
// cloudflareStreams (base-URL placeholder substitution).
func isCloudflareProvider(provider string) bool {
	return provider == "cloudflare-ai-gateway" || provider == "cloudflare-workers-ai"
}

// resolveCloudflareModel is cloudflare-stream.js resolveCloudflareModel: every
// placeholder materializes from the resolved provider env, and an unset one
// stays as written.
func resolveCloudflareModel(model *piModel, env map[string]string) *piModel {
	if env == nil {
		return model
	}
	baseURL := model.BaseURL
	for _, name := range []string{cloudflareAccountID, cloudflareGatewayID} {
		placeholder := "{" + name + "}"
		if !strings.Contains(baseURL, placeholder) {
			continue
		}
		value := env[name]
		if value == "" {
			continue
		}
		baseURL = strings.ReplaceAll(baseURL, placeholder, value)
	}
	if baseURL == model.BaseURL {
		return model
	}
	clone := model.clone()
	clone.BaseURL = baseURL
	return clone
}

// resolveCloudflareValue is cloudflare-auth.js resolveValue: the credential
// value wins, then the ambient environment.
func resolveCloudflareValue(name string, ctx piAuthContext, credential *piCredential) string {
	fromCredential := ""
	if credential != nil {
		if name == cloudflareAPIKey {
			fromCredential = credential.Key
		} else if credential.Env != nil {
			fromCredential = credential.Env[name]
		}
	}
	if fromCredential != "" {
		return fromCredential
	}
	return env(ctx, name)
}

// cloudflareAuth is cloudflare-auth.js's shared resolve.
func cloudflareAuth(kind cloudflareAuthKind) *piAPIKeyAuth {
	name := "Cloudflare API key"
	return &piAPIKeyAuth{Name: name, Login: true, resolve: func(ctx piAuthContext, credential *piCredential) (*piAuthResult, error) {
		apiKey := resolveCloudflareValue(cloudflareAPIKey, ctx, credential)
		accountID := resolveCloudflareValue(cloudflareAccountID, ctx, credential)
		gatewayID := ""
		if kind == cloudflareAIGateway {
			gatewayID = resolveCloudflareValue(cloudflareGatewayID, ctx, credential)
		}
		if apiKey == "" || accountID == "" || (kind == cloudflareAIGateway && gatewayID == "") {
			return nil, nil
		}
		envs := map[string]string{cloudflareAccountID: accountID}
		if gatewayID != "" {
			envs[cloudflareGatewayID] = gatewayID
		}
		if kind == cloudflareWorkersAI {
			return &piAuthResult{APIKey: apiKey, Env: envs}, nil
		}
		headers := newHeaderList().
			set("cf-aig-authorization", "Bearer "+apiKey).
			remove("Authorization").
			remove("x-api-key")
		return &piAuthResult{Headers: headers, Env: envs}, nil
	}}
}

// cloudflareWorkersAIAuth is providers/cloudflare-auth.js
// cloudflareWorkersAIAuth.
func cloudflareWorkersAIAuth() *piAPIKeyAuth { return cloudflareAuth(cloudflareWorkersAI) }

// cloudflareAIGatewayAuth is providers/cloudflare-auth.js
// cloudflareAIGatewayAuth.
func cloudflareAIGatewayAuth() *piAPIKeyAuth { return cloudflareAuth(cloudflareAIGateway) }
