// Port of DSH vendor/hmr/src/index.ts.
//
// DSH watches `root` with chokidar, classifies changed files against Node's
// ESM load cache, re-imports the affected plugin entry files and swaps their
// fibers (`hmr/reload`); files outside the module graph are reported as
// `hmr/change`, Include config files are refreshed.
//
// Go deviation (PARITY.md, PORTING §7): there is no module graph to replace —
// plugins are compiled in and the embedded artifacts never change. The
// service keeps the DSH surface (`baseDir`, `config`, `getLinked()`,
// `getOuterStack()`, event names) and validates the Config, but opens no
// watcher and emits no events.

package hmr

import (
	"net/url"
	"os"
	"path/filepath"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/third_party/loader"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
	"github.com/zeokeel/zeokeel/third_party/timer"
)

// ServiceName is the Cordis service name (DSH `ctx.hmr`).
const ServiceName = "hmr"

// Key is the `hmr` service.
var Key = cordis.NewServiceKey[*Hmr](ServiceName)

// Event names (DSH `Events`), verbatim. Never emitted in Go (see package doc).
const (
	// EventChange is `hmr/change(url)`: a watched file has no module handler.
	EventChange = "hmr/change"
	// EventReload is `hmr/reload(reloads)`: module replacements finished.
	EventReload = "hmr/reload"
)

// Config is DSH `Hmr.Config`.
var Config = schemastery.Object(
	schemastery.Field("base", schemastery.String()),
	schemastery.Field("root", schemastery.Array(schemastery.String().Required()).Role("table").Default([]any{"."})),
	schemastery.Field("ignored", schemastery.Array(schemastery.String().Required()).Role("table").Default([]any{
		"**/node_modules",
		"**/.*",
		"cache",
		"data",
	})),
	schemastery.Field("debounce", schemastery.Natural().Role("ms").Default(100)),
)

// Options is the decoded Config (DSH `Hmr.Config`; chokidar options are not
// modelled).
type Options struct {
	Base     string   `json:"base,omitempty"`
	Root     []string `json:"root"`
	Ignored  []string `json:"ignored"`
	Debounce float64  `json:"debounce"`
}

// Hmr is the `hmr` service.
type Hmr struct {
	// BaseDir is the absolute base directory module watch roots resolve against.
	BaseDir string
	// Config is the validated configuration.
	Config Options
}

// Name implements the service name convention.
func (*Hmr) Name() string { return ServiceName }

// GetLinked returns the direct module dependency URLs of url. Go keeps no
// module cache, so the result is always empty (DSH: empty for an uncached module).
func (*Hmr) GetLinked(string) []string { return []string{} }

// GetOuterStack hides HMR frames from import diagnostics (always empty).
func (*Hmr) GetOuterStack() []string { return []string{} }

// Plugin is the Loader row `@deepseek-ai/cordis-plugin-hmr`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return ServiceName }

// Inject declares DSH's `@Inject('loader')`, `@Inject('timer')`.
func (*Plugin) Inject() []string { return []string{"loader", timer.ServiceName} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate decodes the Config, resolves `baseDir` and provides `hmr`.
func (*Plugin) Activate(ctx cordis.Context, config cordis.Value) error {
	var options Options
	if err := schemastery.Decode(config, &options); err != nil {
		return err
	}
	_, err := ctx.Provide(Key, &Hmr{BaseDir: ResolveBaseDir(ctx, options.Base), Config: options})
	return err
}

// ResolveBaseDir is DSH `fileURLToPath(new URL(config.base || '.', ctx.baseUrl))`.
// The base URL is the Loader root tree's (DSH: the owning tree's `ctx.baseUrl`),
// or the working directory when no Loader is available.
func ResolveBaseDir(ctx cordis.Context, base string) string {
	if base == "" {
		base = "."
	}
	dir := ""
	if l, ok := ctx.Get(loader.ServiceKey); ok && l != nil {
		if parsed, err := url.Parse(l.BaseURL()); err == nil && parsed.Scheme == "file" {
			dir = filepath.FromSlash(parsed.Path)
		}
	}
	if dir == "" {
		dir, _ = os.Getwd()
	}
	if filepath.IsAbs(base) {
		return filepath.Clean(base)
	}
	return filepath.Join(dir, filepath.FromSlash(base))
}
