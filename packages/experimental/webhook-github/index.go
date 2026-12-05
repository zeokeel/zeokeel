// Port of DSH packages/experimental/webhook-github/src/index.ts.
//
// Signed GitHub HTTP adapter for the provider-neutral webhook runtime.

package webhookgithub

import (
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	"github.com/zeokeel/zeokeel/packages/experimental/webhook"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis function-plugin name (DSH `export const name`).
const Name = "webhook-github"

// Inject lists the host services required before the exact route can register.
var Inject = []string{webserver.ServiceName, webhook.ServiceName, credentials.ServiceName}

// Config is the required GitHub ingress configuration.
type Config struct {
	// Source is the adapter instance name carried to rules.
	Source string `json:"source"`
	// Path is the exact absolute route path.
	Path string `json:"path"`
	// SecretEnv is the credential reference containing the shared webhook
	// secret.
	SecretEnv string `json:"secretEnv"`
	// MaxBodyBytes is the positive raw body ceiling in bytes.
	MaxBodyBytes float64 `json:"maxBodyBytes"`
}

// ConfigSchema is the runtime configuration schema (DSH `export const Config`).
var ConfigSchema = schemastery.Object(
	schemastery.Field("source", schemastery.String().Required()),
	schemastery.Field("path", schemastery.String().Required()),
	schemastery.Field("secretEnv", schemastery.String().Role("credential-ref").Required()),
	schemastery.Field("maxBodyBytes", schemastery.Number().Step(1).Min(1).Max(maxBodyBytesCeiling).Required()),
)

// AssertConfig validates route and source facts that Schemastery cannot
// express.
func AssertConfig(config Config) error {
	if strings.TrimSpace(config.Source) != config.Source || config.Source == "" {
		return &configError{"webhook-github source must be a non-empty trimmed string"}
	}
	if !strings.HasPrefix(config.Path, "/") || config.Path == "/" || strings.HasSuffix(config.Path, "/") ||
		strings.Contains(config.Path, "?") || strings.Contains(config.Path, "#") {
		return &configError{"webhook-github path must be an absolute non-root pathname without a trailing slash, query, or fragment"}
	}
	return nil
}

// configError is a plain configuration failure (DSH `new Error`).
type configError struct{ message string }

// Error implements error.
func (e *configError) Error() string { return e.message }

// RouteRegistrar is the exact-route registration surface Apply uses
// (`ctx.webServer`). It is a Go-only test seam: DSH's config spec stubs the
// webServer service through `ctx.provide`, which Go cannot do for the concrete
// *webserver.WebServer type, so tests inject this narrow surface instead. See
// PARITY.md "偏差".
type RouteRegistrar interface {
	Register(route webserver.WebRoute) (func(), error)
}

// Apply registers one signed GitHub endpoint on the injected WebServer.
func Apply(ctx cordis.Context, config Config) error { return ApplyWith(ctx, config, nil) }

// ApplyWith is Apply over an explicit registrar; nil uses `ctx.webServer`.
func ApplyWith(ctx cordis.Context, config Config, registrar RouteRegistrar) error {
	if err := AssertConfig(config); err != nil {
		return err
	}
	if !validateMaxBodyBytes(config.MaxBodyBytes) {
		return &configError{"webhook-github maxBodyBytes must be a positive safe integer"}
	}
	secretEnv, err := credentials.NewCredentialRef(config.SecretEnv)
	if err != nil {
		return err
	}
	if registrar == nil {
		server, requireErr := ctx.Require(webserver.Key)
		if requireErr != nil {
			return requireErr
		}
		registrar = server
	}
	route := webserver.WebRoute{
		Kind: webserver.RouteExact,
		Auth: webserver.AuthAnonymous,
		Path: config.Path,
		Handler: CreateGitHubWebhookHandler(ctx, GitHubWebhookHandlerConfig{
			Source:       config.Source,
			SecretEnv:    secretEnv,
			MaxBodyBytes: int(config.MaxBodyBytes),
		}),
	}
	_, err = ctx.Effect(func() cordis.Effect {
		remove, registerErr := registrar.Register(route)
		if registerErr != nil {
			return nil
		}
		return cordis.Effect{func() {
			if remove != nil {
				remove()
			}
		}}
	})
	return err
}

// Plugin is the Loader row `@deepseek-ai/dsh-webhook-github`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements the Cordis inject declaration.
func (*Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (p *Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate validates the configuration and registers the exact route.
func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	return Apply(ctx, config)
}
