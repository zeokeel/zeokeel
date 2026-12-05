// Port of DSH packages/shell/shell-env/src/index.ts.
//
// Tool-independent shell environment plugin: owns the `ctx.shellEnv` registry
// of trusted, per-execution `DSH_*` variables consumed by the model-facing
// shell tools. Built-in shell facts are owned by the registry itself while
// plugins can register additional, enumerable facts with effect-scoped
// disposal.

package shellenv

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/shell/shell"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name.
const Name = "shell-env"

// ServiceName is the DSH Context property (`ctx.shellEnv`).
const ServiceName = "shellEnv"

// Key is the `shellEnv` service key.
var Key = cordis.NewServiceKey[*ShellEnvRegistry](ServiceName)

// Config is the plugin config (all optional — the built-in facts resolve
// without defaults).
type Config struct {
	// DshHome is the harness home exposed as `DSH_HOME`; "" = the home-paths
	// default ($ZEOKEEL_HOME or ~/.zeokeel).
	DshHome string `json:"dshHome,omitempty"`
}

// ConfigSchema is DSH `Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("dshHome", schemastery.String()),
)

// BashEnvVariable is the model-visible metadata for one managed `DSH_*`
// environment variable.
type BashEnvVariable struct {
	// Description is a concise description of the environment fact.
	Description string `json:"description"`
}

// BashEnvContributor is a plugin contribution to the managed environment of
// each model shell call. Declared keys make ownership conflicts detectable
// before the first command; Resolve computes only the values available for
// the current execution.
type BashEnvContributor struct {
	// Name is the stable contributor name used in diagnostics and duplicate
	// detection.
	Name string
	// Variables is the complete set of `DSH_*` keys this contributor may
	// return.
	Variables map[string]BashEnvVariable
	// Resolve returns this contributor's available values for one tool
	// execution: a partial map containing only declared keys.
	Resolve func(execution *tools.ToolExecution) map[string]string
}

// BashEnvVariableInfo is an enumerable declaration returned by List.
type BashEnvVariableInfo struct {
	// Contributor owns the variable.
	Contributor string `json:"contributor"`
	Description string `json:"description"`
	// Key is the declared `DSH_*` environment variable name.
	Key string `json:"key"`
}

// DSH_HOME_KEY is the managed home variable. DSH names it after
// `DSH_HOME_ENV`; the Go home-paths override is `$ZEOKEEL_HOME`, which is not
// in the managed `DSH_*` namespace, so the shell-facing name stays `DSH_HOME`.
const DSH_HOME_KEY = shell.DSH_ENV_PREFIX + "HOME"

const (
	dshShellKey          = shell.DSH_ENV_PREFIX + "SHELL"
	dshSessionIDKey      = shell.DSH_ENV_PREFIX + "SESSION_ID"
	dshProfileKey        = shell.DSH_ENV_PREFIX + "PROFILE"
	dshProfileDirKey     = shell.DSH_ENV_PREFIX + "PROFILE_DIR"
	dshInstallDirKey     = shell.DSH_ENV_PREFIX + "INSTALL_DIR"
	dshNodeExecutableKey = shell.DSH_ENV_PREFIX + "NODE_EXECUTABLE"
)

var reservedBashEnvKeys = map[string]bool{
	DSH_HOME_KEY:         true,
	dshShellKey:          true,
	dshSessionIDKey:      true,
	dshProfileKey:        true,
	dshProfileDirKey:     true,
	dshInstallDirKey:     true,
	dshNodeExecutableKey: true,
}

var bashEnvKeySuffix = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)

var (
	collatorMu sync.Mutex
	collator   = collate.New(language.Und)
)

// localeCompare is `String.prototype.localeCompare` (ICU root collation).
func localeCompare(a, b string) int {
	collatorMu.Lock()
	defer collatorMu.Unlock()
	return collator.CompareString(a, b)
}

// ShellEnvRegistry is the `ctx.shellEnv` registry for trusted,
// per-execution `DSH_*` variables. The namespace is rebuilt for every model
// shell call: ambient `DSH_*` values are discarded by the executor, then the
// registry's current snapshot is injected.
type ShellEnvRegistry struct {
	ctx     cordis.Context
	dshHome string

	mu           sync.Mutex
	contributors map[string]BashEnvContributor
	keyOwners    map[string]string
}

// NewShellEnvRegistry creates the registry without providing it (DSH `new
// ShellEnvRegistry(ctx, config)` minus the service install; see Plugin).
func NewShellEnvRegistry(ctx cordis.Context, config Config) *ShellEnvRegistry {
	return &ShellEnvRegistry{
		ctx:          ctx,
		dshHome:      homepaths.ResolveDshHome(config.DshHome, nil),
		contributors: map[string]BashEnvContributor{},
		keyOwners:    map[string]string{},
	}
}

// Register registers one environment contributor on owner's fiber. Names and
// keys are unique; built-in keys are reserved. The returned func unregisters
// the contribution; the registration is also disposed with owner.
//
// DSH validates and inserts inside one synchronous effect body, which is atomic
// on its single-threaded event loop. Here validation and insertion must happen
// under one lock hold, otherwise two concurrent registrations can both pass the
// check and the second silently steals the first one's key ownership
// (AUDIT-2026-12-03 #13). The effect only carries the cleanup.
func (r *ShellEnvRegistry) Register(owner cordis.Context, contributor BashEnvContributor) (func(), error) {
	keys := slices.Sorted(maps.Keys(contributor.Variables))
	claimed := false
	var claimErr error
	disposer, err := owner.EffectLabeled("bashEnv.register()", func() cordis.Effect {
		claimErr = r.claim(contributor, keys)
		claimed = claimErr == nil
		return cordis.Effect{cordis.CleanupOf(func() {
			if claimed {
				r.release(contributor.Name, keys)
			}
		})}
	})
	if err != nil {
		return nil, err
	}
	if claimErr != nil {
		disposer.Dispose()
		return nil, claimErr
	}
	return disposer.Dispose, nil
}

// claim validates contributor and inserts it while holding the registry lock.
func (r *ShellEnvRegistry) claim(contributor BashEnvContributor, keys []string) error {
	if strings.TrimSpace(contributor.Name) == "" {
		return errors.New("bash env contributor name must be non-empty")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.contributors[contributor.Name]; ok {
		return fmt.Errorf(`bash env contributor "%s" is already registered`, contributor.Name)
	}
	for _, key := range keys {
		variable := contributor.Variables[key]
		if !strings.HasPrefix(key, shell.DSH_ENV_PREFIX) || !bashEnvKeySuffix.MatchString(key[len(shell.DSH_ENV_PREFIX):]) {
			return fmt.Errorf(`bash env contributor "%s" declared invalid key "%s"`, contributor.Name, key)
		}
		if reservedBashEnvKeys[key] {
			return fmt.Errorf(`bash env contributor "%s" cannot own reserved key "%s"`, contributor.Name, key)
		}
		if strings.TrimSpace(variable.Description) == "" {
			return fmt.Errorf(`bash env contributor "%s" must describe "%s"`, contributor.Name, key)
		}
		if previous, ok := r.keyOwners[key]; ok {
			return fmt.Errorf(`bash env key "%s" is already owned by contributor "%s"; contributor "%s" cannot also own it`, key, previous, contributor.Name)
		}
	}
	r.contributors[contributor.Name] = contributor
	for _, key := range keys {
		r.keyOwners[key] = contributor.Name
	}
	return nil
}

// release removes one contributor's claim.
func (r *ShellEnvRegistry) release(name string, keys []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.contributors, name)
	for _, key := range keys {
		delete(r.keyOwners, key)
	}
}

// Collect builds the trusted `DSH_*` snapshot for one shell tool execution:
// built-ins plus current contributions.
func (r *ShellEnvRegistry) Collect(execution *tools.ToolExecution) (shell.DshEnvironment, error) {
	values := map[string]string{
		DSH_HOME_KEY: r.dshHome,
		dshShellKey:  "1",
	}
	// DSH sets DSH_NODE_EXECUTABLE to process.execPath unless it runs as a
	// single-executable application. The Go binary is always one, so the key
	// is never set.
	if execution != nil && execution.Agent != nil {
		values[dshSessionIDKey] = string(execution.Agent.Session().Header().ID)
	}
	if profile, ok := cordis.Get(r.ctx, appboot.ProfileContextKey); ok && profile != nil {
		values[dshProfileKey] = profile.Name
		values[dshProfileDirKey] = profile.Dir
		values[dshInstallDirKey] = filepath.Dir(profile.InstallAnchor)
	}

	r.mu.Lock()
	contributors := slices.Collect(maps.Values(r.contributors))
	r.mu.Unlock()
	slices.SortStableFunc(contributors, func(left, right BashEnvContributor) int { return localeCompare(left.Name, right.Name) })
	for _, contributor := range contributors {
		var resolved map[string]string
		if contributor.Resolve != nil {
			resolved = contributor.Resolve(execution)
		}
		for _, key := range slices.Sorted(maps.Keys(resolved)) {
			if _, declared := contributor.Variables[key]; !declared {
				return nil, NewShellEnvError(fmt.Sprintf(`bash env contributor "%s" returned undeclared key "%s"`, contributor.Name, key), SHELL_ENV_CONTRIBUTION_INVALID)
			}
			values[key] = resolved[key]
		}
	}
	return values, nil
}

// SortedKeys returns env's keys in DSH's collected order (localeCompare).
func SortedKeys(env shell.DshEnvironment) []string {
	keys := slices.Collect(maps.Keys(env))
	slices.SortStableFunc(keys, localeCompare)
	return keys
}

// List enumerates plugin-contributed variables without executing their
// resolvers, sorted by environment variable name.
//
// TODO(bash-env-list-builtins): Include registry-owned built-ins before
// diagnostics, prompt, or UI code treats List() as an exhaustive catalog.
func (r *ShellEnvRegistry) List() []BashEnvVariableInfo {
	r.mu.Lock()
	out := []BashEnvVariableInfo{}
	for _, contributor := range r.contributors {
		for key, variable := range contributor.Variables {
			out = append(out, BashEnvVariableInfo{Contributor: contributor.Name, Description: variable.Description, Key: key})
		}
	}
	r.mu.Unlock()
	slices.SortStableFunc(out, func(left, right BashEnvVariableInfo) int { return localeCompare(left.Key, right.Key) })
	return out
}

// Plugin is the `shell-env` Loader row: it provides the `ctx.shellEnv`
// registry service.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements cordis.PluginInject (DSH `inject: []`).
func (*Plugin) Inject() []string { return []string{} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	_, err := ctx.Provide(Key, NewShellEnvRegistry(ctx, config))
	return err
}
