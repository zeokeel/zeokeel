// Port of DSH packages/experimental/forge-gitlab/src/index.ts: the plugin that
// registers the GitLab provider of `ctx.forge` and, while forge-session runs,
// the `glab` commands that bind merge requests to a Session.

package forgegitlab

import (
	"context"
	"errors"
	"fmt"
	"math"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/experimental/forge"
	forgesession "github.com/zeokeel/zeokeel/packages/experimental/forge-session"
	"github.com/zeokeel/zeokeel/packages/settings/settings"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// PluginName is the DSH plugin name (`export const name`).
const PluginName = "forge-gitlab"

// maxSafeInteger is `Number.MAX_SAFE_INTEGER`.
const maxSafeInteger = 1<<53 - 1

// HostPattern is one host name with an optional port, as `hosts` lists it.
const HostPattern = `^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*(:\d+)?$`

// ConfigSchema is the DSH `Config`: GitLab CLI executable, served hosts, and read
// limits.
var ConfigSchema = schemastery.Object(
	schemastery.Field("glabCommand", schemastery.String().Default("glab")),
	schemastery.Field("hosts", schemastery.Array(schemastery.String().Pattern(HostPattern, "i")).Min(1).
		Default([]any{"gitlab.com"}).Volatile()),
	schemastery.Field("timeoutMs", schemastery.Number().Default(30_000)),
	schemastery.Field("maxOutputBytes", schemastery.Number().Default(8_388_608)),
	schemastery.Field("maxReviewThreads", schemastery.Number().Default(1_000)),
	schemastery.Field("maxCommits", schemastery.Number().Default(250)),
	// One merge request per query. GitLab 19.5.1 answers `detailedMergeStatus:
	// CONFLICT` for a mergeable merge request at every alias after the first
	// of one query when the aliases select `diffStatsSummary`, while the same
	// answer carries `mergeStatusEnum: CAN_BE_MERGED` and `conflicts: false`;
	// read alone, the merge request answers `MERGEABLE`.
	schemastery.Field("statusBatchSize", schemastery.Number().Default(1)),
	schemastery.Field("maxConcurrentRequests", schemastery.Number().Default(4)),
	schemastery.Field("maxCachedVersionBytes", schemastery.Number().Default(16_777_216)),
)

// Config is the decoded DSH `Config`.
type Config struct {
	// GlabCommand is the GitLab CLI executable name or absolute host path.
	GlabCommand string `json:"glabCommand"`
	// Hosts are the host names this provider serves, at least one; self-managed
	// hosts must be listed explicitly. Editable live: the provider registers
	// again with the new list.
	Hosts *cosmokit.Volatile `json:"hosts"`
	// TimeoutMs is the deadline in milliseconds for one `glab` invocation.
	TimeoutMs float64 `json:"timeoutMs"`
	// MaxOutputBytes is the maximum captured bytes per `glab` output stream and
	// combined JSON bytes of one complete check read or review read.
	MaxOutputBytes float64 `json:"maxOutputBytes"`
	// MaxReviewThreads is the most review threads one review read returns.
	MaxReviewThreads float64 `json:"maxReviewThreads"`
	// MaxCommits is the most commits one merge request commit listing returns.
	MaxCommits float64 `json:"maxCommits"`
	// StatusBatchSize is the most merge requests one status query reads.
	StatusBatchSize float64 `json:"statusBatchSize"`
	// MaxConcurrentRequests is the most `glab` processes one status fetch runs
	// at once.
	MaxConcurrentRequests float64 `json:"maxConcurrentRequests"`
	// MaxCachedVersionBytes is the most bytes of diff version patches kept in
	// memory for the hunks of outdated review threads.
	MaxCachedVersionBytes float64 `json:"maxCachedVersionBytes"`
}

// Plugin mounts the GitLab provider.
type Plugin struct {
	// hostsRef is the `hosts` reference this activation holds; a test seam for
	// the loader's live config commits (Go has no equivalent of a directly
	// reachable live config object).
	hostsRef *cosmokit.Volatile
}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return PluginName }

// Inject implements cordis.PluginInjector: the forge registry.
func (*Plugin) Inject() []string { return []string{forge.ServiceName} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// resolvedConfig is the validated configuration. hosts is the live reference
// the loader replaces on a config edit, so every provider a replacement builds
// reads the current list.
type resolvedConfig struct {
	glabCommand string
	hosts       *cosmokit.Volatile
	limits      GitLabLimits
}

// unsafeConfigError is the configuration the schema accepts but the provider
// refuses, as DSH's `apply` throws it after validation.
func unsafeConfigError(message string) error { return errors.New(message) }

// resolveConfig validates the decoded configuration. It returns DSH's messages
// for a value that is not an integer in range.
func resolveConfig(config Config) (resolvedConfig, error) {
	resolved := resolvedConfig{glabCommand: config.GlabCommand}
	if jsTrimSpace(resolved.glabCommand) == "" {
		return resolvedConfig{}, unsafeConfigError("forge-gitlab: glabCommand must not be empty")
	}
	if !isInteger(config.TimeoutMs) || config.TimeoutMs <= 0 || config.TimeoutMs > timeout.MaxTimerDelayMs {
		return resolvedConfig{}, unsafeConfigError(fmt.Sprintf("forge-gitlab: timeoutMs must be a positive integer no greater than %d",
			timeout.MaxTimerDelayMs))
	}
	fields := []struct {
		key    string
		value  float64
		target *int
	}{
		{"maxOutputBytes", config.MaxOutputBytes, &resolved.limits.MaxOutputBytes},
		{"maxReviewThreads", config.MaxReviewThreads, &resolved.limits.MaxReviewThreads},
		{"maxCommits", config.MaxCommits, &resolved.limits.MaxCommits},
		{"statusBatchSize", config.StatusBatchSize, &resolved.limits.StatusBatchSize},
		{"maxConcurrentRequests", config.MaxConcurrentRequests, &resolved.limits.MaxConcurrentRequests},
		{"maxCachedVersionBytes", config.MaxCachedVersionBytes, &resolved.limits.MaxCachedVersionBytes},
	}
	for _, field := range fields {
		if !isSafePositiveInteger(field.value) {
			return resolvedConfig{}, unsafeConfigError("forge-gitlab: " + field.key + " must be a positive safe integer")
		}
		*field.target = int(field.value)
	}
	resolved.hosts = config.Hosts
	if resolved.hosts == nil {
		reference, err := cosmokit.CreateVolatile([]string{"gitlab.com"})
		if err != nil {
			return resolvedConfig{}, err
		}
		resolved.hosts = reference
	}
	return resolved, nil
}

// isInteger reports whether value is a whole number.
func isInteger(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && math.Trunc(value) == value
}

// isSafePositiveInteger is `Number.isSafeInteger(value) && value > 0`.
func isSafePositiveInteger(value float64) bool {
	return isInteger(value) && value > 0 && value <= maxSafeInteger
}

// hostList is the list a `hosts` reference holds.
func hostList(reference *cosmokit.Volatile) []string {
	if reference == nil {
		return []string{"gitlab.com"}
	}
	switch value := reference.Get().(type) {
	case []string:
		return append([]string{}, value...)
	case []any:
		hosts := make([]string, 0, len(value))
		for _, entry := range value {
			if host, ok := entry.(string); ok {
				hosts = append(hosts, host)
			}
		}
		return hosts
	}
	return []string{"gitlab.com"}
}

// gitLabLimits is the provider's bounds.
func (r resolvedConfig) gitLabLimits() GitLabLimits { return r.limits }

// Activate implements cordis.Plugin.
func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	resolved, err := resolveConfig(config)
	if err != nil {
		return err
	}
	p.hostsRef = resolved.hosts
	build := func() *GitLabProvider {
		runner := NewGlabRunner(GlabConfig{GlabCommand: resolved.glabCommand, TimeoutMs: int64(config.TimeoutMs),
			MaxOutputBytes: resolved.limits.MaxOutputBytes})
		return NewGitLabProvider(runner, hostList(resolved.hosts), resolved.gitLabLimits())
	}
	service, ok := cordis.Get(ctx, forge.Key)
	if !ok || service == nil {
		return errors.New("forge-gitlab: the forge service is unavailable")
	}
	registration, err := service.Register(ctx, build())
	if err != nil {
		return err
	}
	// A list the registry refuses, because the GitHub provider serves one of
	// its hosts, logs the failure here and the previous list keeps being
	// served.
	if _, err := ctx.On("loader/volatile-update", func([]cordis.Value) cordis.EventResult {
		if replaceErr := registration.Replace(build()); replaceErr != nil {
			ctx.Logger().Warn(replaceErr.Error(), nil)
		}
		return cordis.Continue()
	}); err != nil {
		ctx.Logger().Warn("forge-gitlab: the loader/volatile-update listener is unavailable: "+err.Error(), nil)
	}
	// The Forge panel draws the host list on this row's Plugins page.
	if err := settings.ConfigurePresentation(ctx, settings.Presentation{Auto: settings.Bool(false)}); err != nil {
		return err
	}
	_, err = ctx.Inject([]string{forgesession.ServiceName}, func(scope cordis.Context) error {
		commands, ok := cordis.Get(scope, forgesession.Key)
		if !ok || commands == nil {
			return nil
		}
		_, err := commands.RegisterCommands(scope, GLABCommandRules)
		return err
	})
	return err
}

// ensure the provider satisfies the forge contract at compile time.
var (
	_ forge.Provider          = (*GitLabProvider)(nil)
	_ forge.ChecksFetcher     = (*GitLabProvider)(nil)
	_ forge.SnapshotBatcher   = (*GitLabProvider)(nil)
	_ forge.ViewerLister      = (*GitLabProvider)(nil)
	_ forge.DescriptionReader = (*GitLabProvider)(nil)
	_ forge.ActivityReader    = (*GitLabProvider)(nil)
	_ forge.Commenter         = (*GitLabProvider)(nil)
	_ forge.ReviewSubmitter   = (*GitLabProvider)(nil)
	_ forge.ReviewReader      = (*GitLabProvider)(nil)
	_ forge.ReviewWriter      = (*GitLabProvider)(nil)
	_ forge.CommitsReader     = (*GitLabProvider)(nil)
	_ forge.MergeBaseReader   = (*GitLabProvider)(nil)
	_ forge.ChecksRerunner    = (*GitLabProvider)(nil)
	_ forge.ReviewRequester   = (*GitLabProvider)(nil)
	_ forge.BranchUpdater     = (*GitLabProvider)(nil)
	_ forge.AutoMerger        = (*GitLabProvider)(nil)
	_                         = context.Canceled
)
