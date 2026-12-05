// Port of DSH packages/subagent/subagent-dsh-sdk/src/index.ts.
//
// Out-of-process SDK subagent backend. Each child is a complete DeepSeek
// Harness runtime in its own process — own named profile and patch
// composition, session, model route, and tools — driven over stdio JSON-RPC
// through the SDK client, so it shares no Cordis context.

package subagentdshsdk

import (
	"os"
	"path/filepath"
	"strconv"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the plugin name (DSH `export const name`).
const Name = "subagent-dsh-sdk"

// Inject is DSH `export const inject = ['subagents']`.
var Inject = []string{subagent.ServiceName}

// Config is how to spawn and drive the child SDK runtime process.
type Config struct {
	// ProviderName is the provider name on `ctx.subagents` (default `dsh-sdk`).
	ProviderName string `json:"providerName"`
	// DshBin is an explicit dsh CLI module, resolved and checked at plugin
	// load; "" uses the SDK client's own runtime.
	DshBin string `json:"dshBin"`
	// Profile is the named child profile (default `sdk`).
	Profile string `json:"profile"`
	// Patches are ordered per-launch profile patch files, resolved and checked
	// at plugin load.
	Patches []string `json:"patches"`
	// DshHome is the absolute isolated harness home for every nested child.
	DshHome string `json:"dshHome"`
	// Provider is the provider route the child runtime initializes with.
	Provider string `json:"provider"`
	// Model is the model the child runtime initializes with.
	Model string `json:"model"`
	// MaxTokens is the optional per-request output-token cap.
	MaxTokens *int `json:"maxTokens"`
	// Env holds extra environment variables for the child process.
	Env map[string]string `json:"env"`
	// ShutdownTimeoutMs bounds the protocol `shutdown` exchange during
	// dispose.
	ShutdownTimeoutMs float64 `json:"shutdownTimeoutMs"`
	// DisposeEofGraceMs is the child's EOF-driven quiesce window on dispose.
	DisposeEofGraceMs float64 `json:"disposeEofGraceMs"`
	// DisposeGraceMs is the termination confirmation window.
	DisposeGraceMs float64 `json:"disposeGraceMs"`
}

// ConfigSchema is DSH `Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("providerName", schemastery.String().Default("dsh-sdk")),
	schemastery.Field("dshBin", schemastery.String()),
	schemastery.Field("profile", schemastery.String().Default("sdk")),
	schemastery.Field("patches", schemastery.Array(schemastery.String()).Default([]any{})),
	schemastery.Field("dshHome", schemastery.String().Required()),
	schemastery.Field("provider", schemastery.String().Default("deepseek-official")),
	schemastery.Field("model", schemastery.String().Default("deepseek-v4-flash")),
	schemastery.Field("maxTokens", schemastery.Number().Step(1).Min(1)),
	schemastery.Field("env", schemastery.Dict(schemastery.String()).Default(map[string]any{})),
	schemastery.Field("shutdownTimeoutMs", schemastery.Number().Default(float64(DefaultShutdownTimeoutMs))),
	schemastery.Field("disposeEofGraceMs", schemastery.Number().Default(float64(DefaultDisposeEofGraceMs))),
	schemastery.Field("disposeGraceMs", schemastery.Number().Default(float64(DefaultDisposeGraceMs))),
)

// resolveConfiguredFile resolves one configured runtime file against the
// harness launch directory and requires a regular file.
func resolveConfiguredFile(field, value string) (string, error) {
	path, err := filepath.Abs(value)
	if err != nil {
		return "", &TypeError{Message: "subagent-dsh-sdk " + field + " must name an existing file: " + value}
	}
	info, statErr := os.Stat(path)
	if statErr != nil || info.IsDir() {
		return "", &TypeError{Message: "subagent-dsh-sdk " + field + " must name an existing file: " + path}
	}
	return path, nil
}

// TypeError is DSH's `TypeError` for a config shape violation.
type TypeError struct {
	// Message is the fixed error text.
	Message string
}

// Error implements error.
func (e *TypeError) Error() string { return e.Message }

// sdkStartCapabilities: the SDK can apply Agent route options while the other
// start features remain child-owned.
var sdkStartCapabilities = subagent.Capabilities{
	AgentOptions: true,
	AgentPreset:  false,
	OutputSchema: false,
	DepthLimit:   false,
}

// SdkRoute is the resolved child route.
type SdkRoute struct {
	// Provider is the child provider route.
	Provider string
	// Model is the child model.
	Model string
	// ReasoningEffort is the optional adapter-owned reasoning effort.
	ReasoningEffort string
	// MaxTokens is the optional per-request output-token cap.
	MaxTokens *int
}

// resolveSdkRoute merges the request's supported route fields over this
// provider instance's defaults.
func resolveSdkRoute(config Config, requested *agent.AgentOptions) SdkRoute {
	route := SdkRoute{Provider: config.Provider, Model: config.Model, MaxTokens: config.MaxTokens}
	if requested == nil {
		return route
	}
	if requested.Provider != "" {
		route.Provider = requested.Provider
	}
	if requested.Model != "" {
		route.Model = requested.Model
	}
	if requested.ReasoningEffort != "" {
		route.ReasoningEffort = string(requested.ReasoningEffort)
	}
	if requested.MaxTokens != nil {
		route.MaxTokens = requested.MaxTokens
	}
	return route
}

// SdkSubagentProvider drives one child harness runtime per run.
type SdkSubagentProvider struct {
	name     string
	ctx      cordis.Context
	config   Config
	defaults AgentRouteDefaults
}

// AgentRouteDefaults is the provider's static route.
type AgentRouteDefaults struct {
	// Provider is the child provider route.
	Provider string
	// Model is the child model.
	Model string
}

// Name implements subagent.Provider.
func (p *SdkSubagentProvider) Name() string { return p.name }

// Capabilities implements subagent.Provider.
func (*SdkSubagentProvider) Capabilities() subagent.Capabilities { return sdkStartCapabilities }

// InheritsParentContext implements subagent.Provider.
func (*SdkSubagentProvider) InheritsParentContext() bool { return false }

// AgentRouteDefaults implements subagent.ProviderRouteDefaults.
func (p *SdkSubagentProvider) AgentRouteDefaults() (string, string, bool) {
	return p.defaults.Provider, p.defaults.Model, true
}

// Start implements subagent.ProviderStarter.
func (p *SdkSubagentProvider) Start(request subagent.ResolvedStartRequest) (*subagent.Run, error) {
	if isAborted(request.Signal) {
		return nil, newError("subagent request was aborted before the SDK child started")
	}
	cwd, err := subagent.AssertUsableCwd("subagent-dsh-sdk", "child cwd", request.Cwd)
	if err != nil {
		failure := SdkConfigurationFailure(err)
		p.ctx.Logger().Warn("subagent-dsh-sdk \""+p.name+"\": child start failed: "+err.Error(), nil)
		return nil, failure
	}
	route := resolveSdkRoute(p.config, request.AgentOptions)
	originCwd := ""
	if request.Parent != nil && request.Parent.Session() != nil {
		originCwd = request.Parent.Session().Header().Cwd
	}
	spec := SdkRunSpec{
		DshBin:            p.config.DshBin,
		Profile:           p.config.Profile,
		Patches:           p.config.Patches,
		DshHome:           p.config.DshHome,
		Cwd:               cwd,
		OriginCwd:         originCwd,
		Provider:          route.Provider,
		Model:             route.Model,
		ReasoningEffort:   route.ReasoningEffort,
		MaxTokens:         route.MaxTokens,
		Env:               p.config.Env,
		ShutdownTimeoutMs: p.config.ShutdownTimeoutMs,
		DisposeEofGraceMs: p.config.DisposeEofGraceMs,
		DisposeGraceMs:    p.config.DisposeGraceMs,
		OnError: func(startErr error, stopReason subagent.StopReason) {
			p.ctx.Logger().Warn("subagent-dsh-sdk \""+p.name+"\": child run failed ("+string(stopReason)+"): "+startErr.Error(), nil)
		},
	}
	return StartSdkRun(request.StartRequest, spec)
}

// Plugin is the Loader row `@deepseek-ai/dsh-subagent-dsh-sdk`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements the DSH `static inject`.
func (*Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate registers the SDK provider.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	if config.ProviderName == "" {
		config.ProviderName = "dsh-sdk"
	}
	if config.Profile == "" {
		config.Profile = "sdk"
	}
	if config.Provider == "" {
		config.Provider = "deepseek-official"
	}
	if config.Model == "" {
		config.Model = "deepseek-v4-flash"
	}
	if config.Env == nil {
		config.Env = map[string]string{}
	}
	if err := subagent.AssertPositiveFinite("subagent-dsh-sdk", "shutdownTimeoutMs", config.ShutdownTimeoutMs); err != nil {
		return err
	}
	if err := subagent.AssertPositiveFinite("subagent-dsh-sdk", "disposeEofGraceMs", config.DisposeEofGraceMs); err != nil {
		return err
	}
	if err := subagent.AssertPositiveFinite("subagent-dsh-sdk", "disposeGraceMs", config.DisposeGraceMs); err != nil {
		return err
	}
	if config.MaxTokens != nil && *config.MaxTokens <= 0 {
		return &TypeError{Message: "subagent-dsh-sdk maxTokens must be a positive safe integer"}
	}
	if !filepath.IsAbs(config.DshHome) {
		return &TypeError{Message: "subagent-dsh-sdk dshHome must be an absolute path"}
	}
	resolvedPatches := make([]string, 0, len(config.Patches))
	for index, patch := range config.Patches {
		path, err := resolveConfiguredFile("patches["+strconv.Itoa(index)+"]", patch)
		if err != nil {
			return err
		}
		resolvedPatches = append(resolvedPatches, path)
	}
	config.Patches = resolvedPatches
	if config.DshBin != "" {
		path, err := resolveConfiguredFile("dshBin", config.DshBin)
		if err != nil {
			return err
		}
		config.DshBin = path
	}
	runtime, ok := cordis.Get(ctx, subagent.Key)
	if !ok || runtime == nil {
		return newError("subagent-dsh-sdk: the subagents service is unavailable")
	}
	dispose, err := runtime.RegisterProvider(&SdkSubagentProvider{
		name:     config.ProviderName,
		ctx:      ctx,
		config:   config,
		defaults: AgentRouteDefaults{Provider: config.Provider, Model: config.Model},
	})
	if err != nil {
		return err
	}
	if _, err := ctx.Effect(func() cordis.Effect { return cordis.Effect{dispose} }); err != nil {
		return err
	}
	return nil
}
