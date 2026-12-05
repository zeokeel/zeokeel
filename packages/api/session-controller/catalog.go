// Port of DSH packages/api/session-controller/src/catalog.ts.
//
// Shared projection of the live LLM registry into the browser model catalog.

package sessioncontroller

import (
	"context"
	"fmt"
	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/settings/settings"
	"github.com/zeokeel/zeokeel/packages/typert/protocol"
)

// BuildModelCatalog builds the browser model catalog without requiring a
// Session: successful non-empty provider groups plus isolated provider
// failures.
func BuildModelCatalog(ctx cordis.Context, defaultSelection ModelSelection) (ModelCatalog, error) {
	runtime, ok := cordis.Get(ctx, llm.Key)
	if !ok || runtime == nil {
		return ModelCatalog{}, fmt.Errorf("session-controller: llm service is unavailable")
	}
	providers := runtime.ListProviders()
	groups := make([]ModelProviderGroup, 0, len(providers))
	failures := make([]ModelCatalogFailure, 0)
	for _, provider := range providers {
		group, failure := catalogGroup(runtime, provider)
		if failure != nil {
			failures = append(failures, *failure)
			continue
		}
		if len(group.Models) == 0 {
			continue
		}
		groups = append(groups, group)
	}
	routable := make([]string, 0, len(groups))
	for _, group := range groups {
		routable = append(routable, group.ID)
	}
	return ModelCatalog{
		Default:           defaultSelection,
		RoutableProviders: routable,
		Groups:            groups,
		Failures:          failures,
	}, nil
}

// catalogGroup resolves one provider's catalog. A failure in listing or in
// any single model's metadata fails the whole provider, as DSH's per-provider
// try/catch does.
func catalogGroup(runtime *llm.LlmRuntime, provider llm.LlmProviderInfo) (ModelProviderGroup, *ModelCatalogFailure) {
	models, err := runtime.ListModels(provider.ID)
	if err != nil {
		return ModelProviderGroup{}, providerFailure(provider, err)
	}
	entries := make([]ModelCatalogModel, 0, len(models))
	for _, model := range models {
		resolved, err := runtime.ResolveModelInfo(context.Background(), provider.ID, model.ID)
		if err != nil {
			return ModelProviderGroup{}, providerFailure(provider, err)
		}
		entries = append(entries, ModelCatalogModel{
			ID:          model.ID,
			Name:        model.Name,
			Description: model.Description,
			Reasoning:   modelReasoning(resolved.Reasoning),
			Badge:       model.Badge,
		})
	}
	return ModelProviderGroup{ID: provider.ID, Name: provider.Name, Models: entries}, nil
}

// modelReasoning projects the adapter-owned reasoning metadata.
func modelReasoning(info *llm.LlmModelReasoningInfo) *ModelReasoning {
	if info == nil {
		return nil
	}
	efforts := make([]ModelReasoningEffort, 0, len(info.Efforts))
	for _, effort := range info.Efforts {
		efforts = append(efforts, ModelReasoningEffort{
			ID:          string(effort.ID),
			Name:        effort.Name,
			Description: effort.Description,
		})
	}
	return &ModelReasoning{Efforts: efforts, DefaultEffort: string(info.DefaultEffort)}
}

// providerFailure wraps one provider's catalog error the way DSH reads
// `error.message` (a RemoteError's message, otherwise the error text).
func providerFailure(provider llm.LlmProviderInfo, cause error) *ModelCatalogFailure {
	return &ModelCatalogFailure{ID: provider.ID, Name: provider.Name, Message: errorText(cause)}
}

// errorText is DSH `error instanceof Error ? error.message : String(error)`.
func errorText(cause error) string {
	if cause == nil {
		return ""
	}
	if remote := protocol.RemoteErrorOf(cause); remote != nil {
		return remote.Message
	}
	return cause.Error()
}

// hasProviderAPIKey checks configured provider API-key references
// independently of model availability (DSH `hasProviderApiKey`).
func hasProviderAPIKey(ctx cordis.Context) (bool, error) {
	settingsService, settingsOK := cordis.Get(ctx, settings.Key)
	credentialsService, credentialsOK := cordis.Get(ctx, credentials.Key)
	if !settingsOK || settingsService == nil || !credentialsOK || credentialsService == nil {
		return false, gateway.NewRemoteError("session/provider-credentials-unavailable",
			"provider credentials are unavailable", map[string]any{})
	}
	runtime, ok := cordis.Get(ctx, llm.Key)
	if !ok || runtime == nil {
		return false, gateway.NewRemoteError("gateway/internal", "the llm service is unavailable", map[string]any{})
	}
	descriptors, err := settingsService.Describe(settings.SettingsDescribeOptions{RedactSecrets: true})
	if err != nil {
		return false, err
	}
	namespaces := map[string]any{}
	for _, descriptor := range descriptors {
		namespaces[descriptor.NS] = descriptor.Value
	}
	for _, provider := range runtime.ListConfigurableProviders() {
		if provider.Provider == "deepseek-account" {
			continue
		}
		profile, hasProfile := namespaces[provider.SettingsNs]
		if !hasProfile {
			continue
		}
		// A settings value is an ordered object on the wire (D12); read its
		// members regardless of which representation the service handed back.
		for _, key := range provider.SettingsPath {
			object, ok := sessionformat.Members(profile)
			if !ok {
				profile = nil
				break
			}
			profile, hasProfile = object[key]
			if !hasProfile {
				profile = nil
				break
			}
		}
		object, ok := sessionformat.Members(profile)
		if !ok {
			continue
		}
		ref, ok := object["apiKeyEnv"].(string)
		if !ok || ref == "" {
			continue
		}
		credentialRef, err := credentials.NewCredentialRef(ref)
		if err != nil {
			continue
		}
		// A credential read failure is not "no key configured": DSH awaits the
		// describe and lets its rejection propagate.
		info, err := credentialsService.Describe(credentialRef)
		if err != nil {
			return false, err
		}
		if info.Configured {
			return true, nil
		}
	}
	return false, nil
}
