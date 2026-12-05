// Port of DSH packages/llm/llm-pi-ai/src/provider.ts.

package llmpiai

import (
	"fmt"
	"strings"
)

// protocolOrder is PROTOCOLS' key order: the protocols a hand-declared route
// may name. DSH's provider.ts table has exactly these four; the catalog-only
// protocols (azure, vertex, mistral, codex, bedrock, pi-messages) are reached
// through their catalog provider and stay closed to route overrides.
var protocolOrder = []string{"openai-completions", "openai-responses", "anthropic-messages", "google-generative-ai"}

// supportedProtocols is provider.ts supportedProtocols.
func supportedProtocols() []string { return append([]string(nil), protocolOrder...) }

// providerSpec is ProviderSpec.
type providerSpec struct {
	provider        string
	displayName     string
	api             *string
	baseURL         *string
	models          []*piModel
	namesCredential bool
}

func routeAuth(spec providerSpec, catalog *catalogProviderData) piProviderAuth {
	if catalog == nil {
		return piProviderAuth{APIKey: harnessAPIKeyAuth(spec.displayName)}
	}
	auth := catalog.auth()
	if auth.APIKey != nil || !spec.namesCredential {
		return auth
	}
	auth.APIKey = harnessAPIKeyAuth(spec.displayName)
	return auth
}

// buildProvider is provider.ts buildProvider.
func buildProvider(spec providerSpec) (*piProvider, error) {
	catalog := catalogProvider(spec.provider)
	if catalog != nil && spec.api == nil {
		baseURL := ""
		if spec.baseURL != nil {
			baseURL = *spec.baseURL
		} else if catalog.BaseURL != nil {
			baseURL = *catalog.BaseURL
		}
		return &piProvider{ID: spec.provider, Name: spec.displayName, BaseURL: baseURL, Auth: routeAuth(spec, catalog), Models: spec.models, Catalog: catalog}, nil
	}
	if spec.api == nil || !routeProtocols[*spec.api] {
		api := "undefined"
		if spec.api != nil {
			api = *spec.api
		}
		return nil, &PiAiCatalogError{Message: fmt.Sprintf("llm-pi-ai: provider %q names api %q, which this build cannot serve;"+
			" supported protocols are %s", spec.provider, api, strings.Join(supportedProtocols(), ", "))}
	}
	baseURL := ""
	if spec.baseURL != nil {
		baseURL = *spec.baseURL
	}
	return &piProvider{ID: spec.provider, Name: spec.displayName, BaseURL: baseURL, Auth: routeAuth(spec, catalog), Models: spec.models, Single: *spec.api}, nil
}
