// Port of DSH packages/client/connection/src/index.ts (Host entry).
//
// Provides carrier-neutral RPC and Fetch registries. When `webServer` is
// present, the plugin applies Host/Origin checks and registered
// authentication to WebServer routes and mounts the `/api` browser transport.

package connection

import (
	"fmt"
	"math"
	"net/http"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"gopkg.in/yaml.v3"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the stable Cordis plugin name.
const Name = "client-connection"

// EventRequest admits or wraps an authenticated shared API request,
// including body transfer. Args: [*http.Request, http.ResponseWriter]. Mode:
// waterfall; `next()` delegates to the next listener or the shared API
// bridge; values are errors.
const EventRequest = "connection/request"

// RequestMiddleware is one `connection/request` waterfall listener.
type RequestMiddleware func(w http.ResponseWriter, r *http.Request, next func() error) error

// OnRequest registers a `connection/request` listener owned by ctx.
func OnRequest(ctx cordis.Context, middleware RequestMiddleware) (*cordis.Disposer, error) {
	return ctx.OnWaterfall(EventRequest, func(args []cordis.Value, next *cordis.WaterfallNext) cordis.Value {
		r, _ := args[0].(*http.Request)
		w, _ := args[1].(http.ResponseWriter)
		err := middleware(w, r, func() error {
			err, _ := next.Next().(error)
			return err
		})
		if err != nil {
			return err
		}
		return nil
	})
}

// Inject lists the services required before providing Connection (none).
var Inject = []string{}

// ConnectionRecoveryConfigSchema is DSH's shared recovery schema: the timing
// defaults the Host plugin and the Client's recovery parser both use.
var ConnectionRecoveryConfigSchema = schemastery.Object(
	schemastery.Field("backoffBaseMs", schemastery.Natural().Min(1).Max(maxTimerMs).Default(500.0)),
	schemastery.Field("backoffFactor", schemastery.Number().Min(1).Max(math.MaxFloat64).Default(2.0)),
	schemastery.Field("backoffMaxMs", schemastery.Natural().Min(1).Max(maxTimerMs).Default(10000.0)),
	schemastery.Field("generationReadyWarnMs", schemastery.Natural().Min(1).Max(maxTimerMs).Default(3000.0)),
	schemastery.Field("generationReadyTimeoutMs", schemastery.Natural().Min(1).Max(maxTimerMs).Default(15000.0)),
)

// Config is DSH's `Config` schema: request limits and trusted authorities, plus
// the `recovery` timing that is synced to the browser (the only volatile
// field).
var Config = schemastery.Object(
	schemastery.Field("recovery", ConnectionRecoveryConfigSchema.Default(map[string]any{}).Volatile()),
	schemastery.Field("trustedHosts", schemastery.Array(schemastery.String().Required()).Default([]any{})),
	schemastery.Field("maxRequestBodyBytes", schemastery.Natural().Min(1).Default(float64(DefaultMaxRequestBodyBytes))),
)

// RequestEnvelopeHeadroomBytes is the headroom for RPC JSON fields around
// aggregate base64 image payloads (DSH REQUEST_ENVELOPE_HEADROOM_BYTES).
const RequestEnvelopeHeadroomBytes = 1024 * 1024

// AssertImageBodyCapacity fails the load when the carrier cap cannot hold the
// `attachments` service's aggregate image limit: the base64 expansion of
// `imageLimits.maxMessageImageBytes` plus the envelope headroom (DSH
// assertImageBodyCapacity; without it a small cap fails only at request time).
func AssertImageBodyCapacity(ctx cordis.Context, maxRequestBodyBytes int64) error {
	store, ok := ctx.Get(attachment.Key)
	if !ok || store == nil {
		return nil
	}
	requiredImageBodyBytes := int64(math.Ceil(float64(store.ImageLimits().MaxMessageImageBytes)*4/3)) + RequestEnvelopeHeadroomBytes
	if maxRequestBodyBytes < requiredImageBodyBytes {
		return fmt.Errorf(
			"client-connection maxRequestBodyBytes (%d) must be at least %d for the configured aggregate image limit",
			maxRequestBodyBytes, requiredImageBodyBytes,
		)
	}
	return nil
}

// ParseConfig validates the Host request limits and trusted authorities and
// applies the schema defaults.
func ParseConfig(value cordis.Value) (ConnectionConfig, error) {
	config := ConnectionConfig{TrustedHosts: []string{}, MaxRequestBodyBytes: DefaultMaxRequestBodyBytes}
	switch v := value.(type) {
	case nil:
		return config, nil
	case ConnectionConfig:
		if v.TrustedHosts == nil {
			v.TrustedHosts = []string{}
		}
		if v.MaxRequestBodyBytes == 0 {
			v.MaxRequestBodyBytes = DefaultMaxRequestBodyBytes
		}
		return v, nil
	case *ConnectionConfig:
		if v == nil {
			return config, nil
		}
		return ParseConfig(*v)
	}
	var raw struct {
		Recovery            *ConnectionRecoveryConfig `yaml:"recovery"`
		TrustedHosts        []string                  `yaml:"trustedHosts"`
		MaxRequestBodyBytes *float64                  `yaml:"maxRequestBodyBytes"`
	}
	encoded, err := yaml.Marshal(plainConfig(value))
	if err == nil {
		err = yaml.Unmarshal(encoded, &raw)
	}
	if err != nil {
		return ConnectionConfig{}, fmt.Errorf("client-connection: invalid config: %w", err)
	}
	config.Recovery = raw.Recovery
	if raw.TrustedHosts != nil {
		config.TrustedHosts = raw.TrustedHosts
	}
	if raw.MaxRequestBodyBytes != nil {
		limit := *raw.MaxRequestBodyBytes
		if limit != math.Trunc(limit) || limit < 1 {
			return ConnectionConfig{}, fmt.Errorf("client-connection: maxRequestBodyBytes must be a natural number of at least 1")
		}
		config.MaxRequestBodyBytes = int64(limit)
	}
	return config, nil
}

// plainConfig replaces volatile references with their current snapshot: the
// validated config holds `recovery` as a reference (DSH `config.recovery.get()`),
// and the YAML round trip below sees plain values only.
func plainConfig(value any) any {
	switch v := value.(type) {
	case interface{ Get() any }:
		return plainConfig(v.Get())
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			out[key] = plainConfig(item)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = plainConfig(item)
		}
		return out
	default:
		return value
	}
}

// Plugin is the Host Connection plugin (DSH exports name, inject, Config,
// apply).
type Plugin struct{}

// Name is the plugin display name.
func (Plugin) Name() string { return Name }

// Inject declares the gating services.
func (Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema (DSH `export const Config`).
func (Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate parses config and applies the plugin.
func (Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := ParseConfig(value)
	if err != nil {
		return err
	}
	return Apply(ctx, config)
}

// Apply provides `connection.authentication` and `connection` on ctx and,
// while `webServer` is present, mounts the `/api` route.
func Apply(ctx cordis.Context, config ConnectionConfig) error {
	// Config boundary: an unprojectable recovery value is rejected at load.
	if _, err := ResolveConnectionConfig(config.Recovery); err != nil {
		return err
	}
	trustedHosts := config.TrustedHosts
	maxRequestBodyBytes := config.MaxRequestBodyBytes
	if maxRequestBodyBytes <= 0 {
		maxRequestBodyBytes = DefaultMaxRequestBodyBytes
	}
	// Config boundary: a malformed entry fails the load loudly.
	for _, entry := range trustedHosts {
		if err := AssertTrustedAuthority(entry); err != nil {
			return err
		}
	}
	// DSH fails the load here rather than at request time when the carrier cap
	// cannot hold the configured image batch.
	if err := AssertImageBodyCapacity(ctx, maxRequestBodyBytes); err != nil {
		return err
	}
	if _, err := NewConnectionAuthentication(ctx); err != nil {
		return err
	}
	_, err := ctx.Inject([]string{AuthenticationServiceName}, func(connectionCtx cordis.Context) error {
		connection, err := NewHostConnectionService(connectionCtx, trustedHosts)
		if err != nil {
			return err
		}
		_, err = connectionCtx.Inject([]string{webserver.ServiceName}, func(webCtx cordis.Context) error {
			server, err := webCtx.Require(webserver.Key)
			if err != nil {
				return err
			}
			if err := AssertImageBodyCapacity(webCtx, maxRequestBodyBytes); err != nil {
				return err
			}
			fetchHandler := connection.CreateSharedFetchHandler(APIPath)
			route := webserver.WebRoute{
				Kind: webserver.RoutePrefix, Path: APIPath, Auth: webserver.AuthRequired,
				Handler: func(w http.ResponseWriter, r *http.Request, peer webserver.PeerScope) error {
					if peer == nil || r.Context().Err() != nil {
						return nil
					}
					value := webCtx.Waterfall(EventRequest, []cordis.Value{r, w}, func([]cordis.Value) cordis.Value {
						if err := Bridge(w, r, fetchHandler, peer, maxRequestBodyBytes); err != nil {
							return err
						}
						return nil
					})
					err, _ := value.(error)
					return err
				},
			}
			_, err = registerEffect(webCtx, "client-connection: /api route", func() (func(), error) {
				return server.Register(route)
			})
			return err
		})
		return err
	})
	if err != nil {
		return err
	}
	// The store can mount after Connection; the same boundary applies then.
	if _, err := ctx.Inject([]string{attachment.ServiceName}, func(attachmentCtx cordis.Context) error {
		return AssertImageBodyCapacity(attachmentCtx, maxRequestBodyBytes)
	}); err != nil {
		return err
	}
	return nil
}
