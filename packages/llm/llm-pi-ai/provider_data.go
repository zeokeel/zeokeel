// Port of DSH packages/llm/llm-pi-ai/src/provider-data.ts.

package llmpiai

import (
	"strings"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

type providerDataEntry struct {
	env            []string
	defaultBaseURL string
	baseURLEnv     []string
}

// providerDefaultsOf is provider-data.ts providerDefaultsOf.
func providerDefaultsOf(provider *piProvider, entry *llm.LlmConfigurableProvider) {
	data, ok := providerData[provider.ID]
	if !ok {
		if provider.BaseURL != "" && !strings.Contains(provider.BaseURL, "{") {
			entry.DefaultBaseURL = provider.BaseURL
		}
		return
	}
	entry.DefaultBaseURL = data.defaultBaseURL
	entry.BaseURLEnv = append([]string(nil), data.baseURLEnv...)
	env := append([]string{}, data.env...)
	entry.NativeAuth = &llm.LlmNativeAuth{Env: env, OAuth: provider.Auth.OAuth != nil}
}
