// Port of DSH packages/web/web-fetch-http/src/index.ts.
//
// Anonymous HTTP(S) WebFetchProvider plugin. It contributes to the `ctx.web`
// registry without owning the service.

package webfetchhttp

import (
	"errors"
	"fmt"
	"math"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/web/web"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

const maxNodeTimerDelayMs = 2_147_483_647

// DefaultUserAgent is the default `User-Agent`: an explicit product agent,
// never a browser disguise.
const DefaultUserAgent = "deepseek-harness/0.0.1 (+https://github.com/deepseek-ai)"

// Name is the Cordis plugin name used by loader diagnostics.
const Name = "web-fetch-http"

// Config is the plugin config schema: the provider's transport and size
// limits plus its `User-Agent` (all defaulted).
var Config = schemastery.Object(
	schemastery.Field("maxResponseBytes", schemastery.Number().Default(5_000_000)),
	schemastery.Field("maxBodyChars", schemastery.Number().Default(100_000)),
	schemastery.Field("timeoutMs", schemastery.Number().Default(30_000)),
	schemastery.Field("maxRedirects", schemastery.Number().Default(5)),
	schemastery.Field("userAgent", schemastery.String().Default(DefaultUserAgent)),
)

// PluginConfig is the decoded Config (every field defaulted).
type PluginConfig struct {
	MaxResponseBytes float64 `json:"maxResponseBytes"`
	MaxBodyChars     float64 `json:"maxBodyChars"`
	TimeoutMs        float64 `json:"timeoutMs"`
	MaxRedirects     float64 `json:"maxRedirects"`
	UserAgent        string  `json:"userAgent"`
}

// Plugin registers the local HTTP(S) fetch provider with `ctx.web`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject is the web seam this provider registers into.
func (*Plugin) Inject() []string { return []string{web.ServiceName} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate implements cordis.Plugin (DSH `apply`).
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	// schemastery (Config) has already filled every defaulted field.
	var config PluginConfig
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	limits, err := ResolveLimits(config)
	if err != nil {
		return err
	}
	runtime, err := cordis.Require(ctx, web.Key)
	if err != nil {
		return err
	}
	_, err = runtime.RegisterFetchProvider(ctx, NewHttpFetchProvider(limits))
	return err
}

// ResolveLimits validates the decoded config into provider limits.
func ResolveLimits(config PluginConfig) (HttpFetchLimits, error) {
	if err := assertPositiveFinite("maxResponseBytes", config.MaxResponseBytes); err != nil {
		return HttpFetchLimits{}, err
	}
	if err := assertPositiveFinite("maxBodyChars", config.MaxBodyChars); err != nil {
		return HttpFetchLimits{}, err
	}
	if err := assertTimeoutMs(config.TimeoutMs); err != nil {
		return HttpFetchLimits{}, err
	}
	if err := assertNonNegativeInteger("maxRedirects", config.MaxRedirects); err != nil {
		return HttpFetchLimits{}, err
	}
	return HttpFetchLimits{
		MaxResponseBytes: config.MaxResponseBytes,
		MaxBodyChars:     config.MaxBodyChars,
		TimeoutMs:        config.TimeoutMs,
		MaxRedirects:     int(config.MaxRedirects),
		UserAgent:        config.UserAgent,
	}, nil
}

// assertPositiveFinite: a resource limit must be a positive finite number.
func assertPositiveFinite(name string, value float64) error {
	if math.IsInf(value, 0) || math.IsNaN(value) || value <= 0 {
		return fmt.Errorf("web-fetch-http: %s must be a positive finite number", name)
	}
	return nil
}

// assertTimeoutMs: Node coerces larger timer delays to 1 ms, so reject them
// at configuration time.
func assertTimeoutMs(value float64) error {
	if err := assertPositiveFinite("timeoutMs", value); err != nil {
		return err
	}
	if value > maxNodeTimerDelayMs {
		return fmt.Errorf("web-fetch-http: timeoutMs must be no greater than %d", maxNodeTimerDelayMs)
	}
	return nil
}

// assertNonNegativeInteger: the redirect hop cap must be a non-negative
// integer (0 follows no redirects).
func assertNonNegativeInteger(name string, value float64) error {
	if math.IsInf(value, 0) || math.IsNaN(value) || value != math.Trunc(value) || value < 0 {
		return errors.New("web-fetch-http: " + name + " must be a non-negative integer")
	}
	return nil
}
