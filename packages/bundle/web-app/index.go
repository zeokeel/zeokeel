// DSH packages/bundle/web-app/src/index.ts（`@deepseek-ai/dsh-web-app`，`web-runtime` 行）：校验对外 URL、
// 提供 `webApp`，并在内嵌的 DSH 外壳上挂载 frontend-static。打印 URL 与打开浏览器由 apps/cli 在启动后完成
// （DSH 在本插件里做），见 PARITY.md。

package webapp

import (
	"encoding/json"
	"fmt"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/tools"
	frontendstatic "github.com/zeokeel/zeokeel/packages/host/frontend-static"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
	shellenv "github.com/zeokeel/zeokeel/packages/shell/shell-env"
	"github.com/zeokeel/zeokeel/packages/util/webbrand"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// WebRuntimeRow 是本包主入口的 Loader 行名。
const WebRuntimeRow = PackageName

// WebApp is the `webApp` service.
type WebApp struct {
	publicURL string
	server    *webserver.WebServer
}

// GetAdvertisedURL is the public URL, or the bound origin.
func (w *WebApp) GetAdvertisedURL() (string, error) {
	if w.publicURL != "" {
		return w.publicURL, nil
	}
	return w.server.GetOrigin()
}

// WebAppKey is the `webApp` service.
var WebAppKey = cordis.NewServiceKey[*WebApp]("webApp")

// WebVariable is the managed shell variable naming this GUI (DSH `DSH_WEB_URL`).
// HANDOFF §7 D15 renames the non-home `DSH_*` variables in M6; until then the
// name stays DSH's, like the other shell-env variables.
const WebVariable = "DSH_WEB_URL"

// ConfigSchema is DSH `export const Config`: composed deployment settings plus
// per-invocation command-line values, all defaulting to enabled.
var ConfigSchema = schemastery.Object(
	schemastery.Field("openBrowser", schemastery.Boolean().Default(true)),
	schemastery.Field("printUrl", schemastery.Boolean().Default(true)),
	schemastery.Field("surfaceContext", schemastery.Boolean().Default(true)),
	// DSH `z.transform(z.string(), value => parsePublicUrl(value).href)`: it
	// throws on a malformed root and normalizes the path to end in `/`. The
	// transform node is declared for the projection; the callback is a
	// pass-through because this kernel replaces a schema rejection with the
	// bare "invalid config" (HANDOFF §5, kernel item). Activate runs
	// ParsePublicURL, which rejects and normalizes with the same rules.
	schemastery.Field("publicUrl", schemastery.Transform(schemastery.String(), func(value any, _ *schemastery.Options) (any, error) {
		return value, nil
	})),
)

// webRuntimeConfig is the decoded {@link ConfigSchema}. Absent keys fall back
// to their schema default; direct Go callers may pass nil for the whole value.
type webRuntimeConfig struct {
	OpenBrowser    *bool   `json:"openBrowser"`
	PrintURL       *bool   `json:"printUrl"`
	SurfaceContext *bool   `json:"surfaceContext"`
	PublicURL      *string `json:"publicUrl"`
}

// enabled applies the schema default (true) to an absent boolean.
func enabled(value *bool) bool { return value == nil || *value }

type RuntimePlugin struct{}

func (RuntimePlugin) Name() string     { return "web-app" }
func (RuntimePlugin) Inject() []string { return []string{"webServer"} }

// ConfigSchema is DSH's `export const Config`.
func (RuntimePlugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

func (RuntimePlugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config webRuntimeConfig
	if value != nil {
		data, err := json.Marshal(value)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(data, &config); err != nil {
			return err
		}
	}
	// The schema validates a present string; an explicit YAML `null` bypasses
	// the string transform and reaches here, meaning unset.
	publicURL := ""
	if config.PublicURL != nil {
		parsed, err := ParsePublicURL(*config.PublicURL, "publicUrl")
		if err != nil {
			return err
		}
		publicURL = parsed.String()
	}
	server, err := ctx.Require(webserver.Key)
	if err != nil {
		return err
	}
	if publicURL == "" && webserver.BindURLHost(server.Host()) == "" {
		return fmt.Errorf("web-app: bind address %s carries an interface zone id, which no URL can express;"+
			" pass --public-url with the root browsers actually reach it through", jsonQuote(server.Host()))
	}
	if server.Protocol() == "http:" && !webserver.IsLoopbackHost(server.Host()) {
		ctx.LoggerNamed("web-app").Warn(fmt.Sprintf("dsh web: listening on %s over plain HTTP; restrict this port to a trusted proxy or network", server.Host()), nil)
	}
	app := &WebApp{publicURL: publicURL, server: server}
	if _, err := ctx.Provide(WebAppKey, app); err != nil {
		return err
	}
	if _, err := ctx.Plugin(&frontendstatic.Plugin{}, map[string]any{"distIndex": "dist/web/index.html"}); err != nil {
		return err
	}
	// The Host serves the DSH frontend package unmodified, so its index still
	// names DeepSeek Harness. The brand overlay is the Go-side replacement PLAN
	// §0 calls for; it is mounted right after the static host it decorates.
	if _, err := ctx.Plugin(&webbrand.Plugin{}, nil); err != nil {
		return err
	}
	if enabled(config.SurfaceContext) {
		// The runtime variable is an optional contribution: a composition
		// without `shellEnv` (no model-facing shell) still mounts this row.
		if _, err := ctx.Inject([]string{shellenv.ServiceName}, func(scope cordis.Context) error {
			registry, err := scope.Require(shellenv.Key)
			if err != nil {
				return err
			}
			_, err = registry.Register(scope, shellenv.BashEnvContributor{
				Name: "web-runtime",
				Variables: map[string]shellenv.BashEnvVariable{
					WebVariable: {Description: "Advertised URL of the DeepSeek Harness Web GUI serving this session."},
				},
				Resolve: func(*tools.ToolExecution) map[string]string {
					url, err := app.GetAdvertisedURL()
					if err != nil {
						return nil
					}
					return map[string]string{WebVariable: url}
				},
			})
			return err
		}); err != nil {
			return err
		}
	}
	return nil
}
