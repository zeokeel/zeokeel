// Port of the Remote face of DSH
// packages/extensions/cordis-host-runner/src/index.ts (and src/types.ts).
//
// The dynamic Cordis runtime itself — package registry, host-half sandbox,
// client activation approval, invocation — is not ported (decision D5). This
// plugin keeps the row, the service key, the Config schema, and the three
// Remote methods a page uses without any dynamic Plugin in existence:
// `inventory` answers an empty list, `syncInspectManifest` mirrors the Client
// provider directory, and `resolveInspectQuery` answers a routed Client inspect
// query. It also provides `cordisInspect` beside the row and registers the
// first-party Host inspect providers this build can answer (inspect.go,
// inspect_providers.go), because neither belongs to the runner.

package cordishostrunner

import (
	"encoding/json"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the Cordis service name (`ctx.dynamicCordisRunner`).
const ServiceName = "dynamicCordisRunner"

// Namespace is the Remote wire namespace.
const Namespace = "dynamicCordisRunner"

// Key resolves the runner service.
var Key = cordis.NewServiceKey[*DynamicCordisRunnerService](ServiceName)

// Config defaults of the DSH schema (src/index.ts `static Config`).
const (
	DefaultVMTimeoutMs          = 5_000
	DefaultClientInspectTimeout = 10_000
)

// Config is the DSH `DynamicCordisRunnerService.Config` schema, kept so a
// settings page renders the same two fields with the same defaults.
var Config = schemastery.Object(
	schemastery.Field("vmTimeoutMs", schemastery.Number().Min(1).Default(float64(DefaultVMTimeoutMs))),
	schemastery.Field("clientInspectTimeoutMs", schemastery.Number().Step(1).Min(1).Max(2_147_483_647).Default(float64(DefaultClientInspectTimeout))),
)

// Options is the decoded Config.
type Options struct {
	VMTimeoutMs            int64 `json:"vmTimeoutMs"`
	ClientInspectTimeoutMs int64 `json:"clientInspectTimeoutMs"`
}

// Plugin mounts the runner's Remote face.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "DynamicCordisRunner" }

// Inject is DSH `static inject = ['tools']`.
func (*Plugin) Inject() []string { return []string{"tools"} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate implements cordis.Plugin.
func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var options Options
	if err := schemastery.Decode(value, &options); err != nil {
		return err
	}
	if options.VMTimeoutMs == 0 {
		options.VMTimeoutMs = DefaultVMTimeoutMs
	}
	if options.ClientInspectTimeoutMs == 0 {
		options.ClientInspectTimeoutMs = DefaultClientInspectTimeout
	}
	service := &DynamicCordisRunnerService{options: options}
	if _, err := ctx.Provide(Key, service); err != nil {
		return err
	}
	// The inspect registry is the service the model-facing `cordis_inspect`
	// tool reads. It is not runner machinery: the row provides it, registers
	// the first-party Host providers this build can answer, and routes Client
	// queries to connected pages (see inspect.go and inspect_providers.go).
	inspect := NewCordisInspectRegistry()
	if err := inspect.bind(ctx, options.ClientInspectTimeoutMs); err != nil {
		return err
	}
	for _, provider := range hostInspectProviders(ctx) {
		if _, err := ctx.Effect(func() cordis.Effect {
			dispose, err := inspect.Register(provider)
			if err != nil {
				// DSH's `ctx.effect(() => register(...))` throws out of the
				// constructor; a fiber effect cannot, so the provider is simply
				// absent and the reason is logged.
				ctx.Logger().Warn("cordis-host-runner: inspect "+provider.Manifest.ID+": "+err.Error(), nil)
				return nil
			}
			return cordis.Effect{cordis.CleanupOf(dispose)}
		}); err != nil {
			return err
		}
	}
	if _, err := ctx.Provide(InspectKey, inspect); err != nil {
		return err
	}
	service.inspect = inspect
	_, err := gateway.Register(ctx, cordisHostRunnerMethods...)
	return err
}

type noArgs struct{}

// resolveInspectQueryArgs is the wire argument list of
// `dynamicCordisRunner/resolveInspectQuery`: (agentId, requestId, resolution).
type resolveInspectQueryArgs struct {
	AgentID    string                       `remote:"agentId"`
	RequestID  string                       `remote:"requestId"`
	Resolution CordisInspectQueryResolution `remote:"resolution"`
}

// syncManifestArgs is the wire argument list of
// `dynamicCordisRunner/syncInspectManifest`: (providers).
type syncManifestArgs struct {
	Providers []InspectProviderManifest `remote:"providers"`
}

// DynamicCordisRunnerService is the Host service backing the
// `dynamicCordisRunner` Remote namespace.
type DynamicCordisRunnerService struct {
	options Options

	// inspect is the provider registry the Client manifest is mirrored into.
	inspect *CordisInspectRegistry

	mu        sync.Mutex
	providers []InspectProviderManifest
}

// Options is the resolved Config this service runs with.
func (s *DynamicCordisRunnerService) Options() Options { return s.options }

// Inventory answers the frame-wide inventory: no dynamic Plugin can be
// defined without the runner this port does not include (D5), so the answer is
// always an empty list.
func (*DynamicCordisRunnerService) Inventory() []InventoryRow { return []InventoryRow{} }

// SyncInspectManifest replaces the Host mirror of the Client inspect provider
// directory and exposes it through InspectProviders. DSH validates the whole
// snapshot before replacing the previous one, and so does this port: a refusal
// leaves the last accepted directory in place.
func (s *DynamicCordisRunnerService) SyncInspectManifest(providers []InspectProviderManifest) error {
	copied := make([]InspectProviderManifest, len(providers))
	copy(copied, providers)
	if s.inspect != nil {
		// DSH's `syncInspectManifest` writes the directory into the inspect
		// registry, which is what routes a Client query.
		if err := s.inspect.SyncClientManifest(copied); err != nil {
			return err
		}
	}
	s.mu.Lock()
	s.providers = copied
	s.mu.Unlock()
	return nil
}

// InspectProviders returns the last accepted Client provider manifest.
func (s *DynamicCordisRunnerService) InspectProviders() []InspectProviderManifest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]InspectProviderManifest(nil), s.providers...)
}

// cordisHostRunnerOf resolves the service owning one invocation of this package.
// The Gateway already refused the call when the service is absent.
func cordisHostRunnerOf(inv *gateway.Invocation) *DynamicCordisRunnerService {
	return gateway.MustReceiver[*DynamicCordisRunnerService](inv)
}

// owner is the option every `dynamicCordisRunner` method carries: the Cordis
// key checked (and resolved) at call time.
var owner = gateway.WithService(ServiceName)

// cordisHostRunnerMethods is this package's static Remote surface, declared at
// package load (see packages/api/gateway/static.go).
var cordisHostRunnerMethods = []gateway.Method{
	gateway.Unary(Namespace, "inventory", func(inv *gateway.Invocation, _ noArgs) ([]InventoryRow, error) {
		return cordisHostRunnerOf(inv).Inventory(), nil
	}, owner),
	gateway.Unary(Namespace, "syncInspectManifest", func(inv *gateway.Invocation, args syncManifestArgs) (json.RawMessage, error) {
		if err := cordisHostRunnerOf(inv).SyncInspectManifest(args.Providers); err != nil {
			return nil, err
		}
		// DSH's result type is `null`, not `undefined`: the envelope must
		// carry an explicit `"value":null` for the strict codec.
		return json.RawMessage("null"), nil
	}, owner),
	gateway.Unary(Namespace, "resolveInspectQuery",
		// DSH's `resolution` is a strict union; its parameter codec
		// (`CordisInspectQueryResolution.UnmarshalJSON`) refuses an unknown
		// reason, a missing `data`/`message`, or an extra member before this
		// handler runs, with the gateway's `wire field "resolution" failed
		// boundary validation` failure.
		func(inv *gateway.Invocation, args resolveInspectQueryArgs) (CordisInspectResolveAck, error) {
			return cordisHostRunnerOf(inv).inspect.ResolveClientQuery(args.AgentID, args.RequestID, args.Resolution), nil
		},
		owner,
		// DSH `@Remote({ resources: { session: agentId => agentId } })`.
		gateway.WithResources(map[string]gateway.ResourceReader{
			"session": func(args ...any) (any, error) {
				if len(args) == 0 {
					return nil, nil
				}
				if id, ok := args[0].(string); ok {
					return id, nil
				}
				return nil, nil
			},
		}),
	),
}

func init() { gateway.Declare(PackageName, cordisHostRunnerMethods...) }
