// Go-only plugin glue for DSH `export default LlmRuntime` (a Cordis Service
// class loaded as the `llm` row) and its `@Remote` methods
// (TypertRemoteService `llm`): `llm/listProviders`,
// `llm/listConfigurableProviders`, `llm/discoverModels`.

package llm

import (
	"context"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
)

// Plugin mounts the `llm` service and registers its Remote methods.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return PackageName }

// Activate implements cordis.Plugin.
func (Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := Apply(ctx)
	return err
}

// Apply provides a fresh LlmRuntime on ctx and registers its Remotes.
func Apply(ctx cordis.Context) (*LlmRuntime, error) {
	runtime := NewLlmRuntime(ctx)
	if _, err := ctx.Provide(Key, runtime); err != nil {
		return nil, err
	}
	if _, err := RegisterRemotes(ctx, runtime); err != nil {
		return nil, err
	}
	return runtime, nil
}

type noArgs struct{}

type discoverModelsArgs struct {
	SettingsNs string                   `remote:"settingsNs"`
	Request    LlmModelDiscoveryRequest `remote:"request"`
}

// RegisterRemotes registers the service's Remote methods owned by ctx.
// RegisterRemotes registers the service's Remote methods owned by ctx. The
// surface is static (gateway.Declare), so the methods resolve their receiver
// from the invocation; the argument keeps the DSH-shaped construction API.
func RegisterRemotes(ctx cordis.Context, _ *LlmRuntime) (func(), error) {
	return gateway.Register(ctx, llmMethods...)
}

// RemoteDiscoverModels is the Remote adapter for one draft interrogation
// (DSH remoteDiscoverModels): any failure becomes RemoteError
// `llm/model-discovery-rejected` with details {settingsNs, baseURL?}.
func (r *LlmRuntime) RemoteDiscoverModels(signal context.Context, settingsNs string, request LlmModelDiscoveryRequest) ([]LlmDiscoveredModel, error) {
	models, err := r.DiscoverModels(signal, settingsNs, request)
	if err == nil {
		return models, nil
	}
	details := map[string]any{"settingsNs": settingsNs}
	if request.BaseURL != "" {
		details["baseURL"] = request.BaseURL
	}
	remote := gateway.NewRemoteError(RemoteErrorModelDiscoveryRejected, err.Error(), details)
	remote.Cause = err
	return nil, remote
}

// llmRuntimeOf resolves the runtime owning one `llm` invocation. The Gateway
// already refused the call when the service is absent.
func llmRuntimeOf(inv *gateway.Invocation) *LlmRuntime {
	return gateway.MustReceiver[*LlmRuntime](inv)
}

// llmMethods is this package's static Remote surface, declared at package load
// (see packages/api/gateway/static.go).
var llmMethods = []gateway.Method{
	gateway.Unary("llm", "listProviders", func(inv *gateway.Invocation, _ noArgs) ([]LlmProviderInfo, error) {
		return llmRuntimeOf(inv).ListProviders(), nil
	}, gateway.WithService(ServiceName)),
	gateway.Unary("llm", "listConfigurableProviders", func(inv *gateway.Invocation, _ noArgs) ([]LlmConfigurableProvider, error) {
		return llmRuntimeOf(inv).ListConfigurableProviders(), nil
	}, gateway.WithService(ServiceName)),
	gateway.Unary("llm", "discoverModels", func(inv *gateway.Invocation, args discoverModelsArgs) ([]LlmDiscoveredModel, error) {
		return llmRuntimeOf(inv).RemoteDiscoverModels(inv.Signal, args.SettingsNs, args.Request)
	}, gateway.WithService(ServiceName), gateway.WithCancellation()),
}

func init() { gateway.Declare(PackageName, llmMethods...) }
