// Port of DSH packages/experimental/forge-github/src/index.ts.
//
// Registers the GitHub provider of `ctx.forge`, which reads pull requests
// through the GitHub CLI on the host, and, while forge-session runs, the `gh`
// commands that bind pull requests to a Session.

package forgegithub

import (
	"errors"
	"fmt"
	"math"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
	forgesession "github.com/zeokeel/zeokeel/packages/experimental/forge-session"
	"github.com/zeokeel/zeokeel/packages/settings/settings"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
	"github.com/zeokeel/zeokeel/third_party/schemastery"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// hostPattern is a host name with an optional port, as `hosts` lists it.
const hostPattern = `^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*(:\d+)?$`

// searchPage is the most results one GitHub search page returns.
const searchPage = 100

// ConfigSchema is the `forge-github` configuration (DSH defaults).
var ConfigSchema = schemastery.Object(
	schemastery.Field("ghCommand", schemastery.String().Default("gh")),
	schemastery.Field("hosts", schemastery.Array(schemastery.String().Pattern(hostPattern, "i")).Min(1).
		Default([]any{"github.com"}).Volatile()),
	schemastery.Field("timeoutMs", schemastery.Number().Default(float64(30_000))),
	schemastery.Field("maxOutputBytes", schemastery.Number().Default(float64(8_388_608))),
	schemastery.Field("maxReviewThreads", schemastery.Number().Default(float64(1_000))),
	schemastery.Field("snapshotBatchSize", schemastery.Number().Default(float64(8))),
	schemastery.Field("briefBatchSize", schemastery.Number().Default(float64(25))),
	schemastery.Field("maxCommits", schemastery.Number().Default(float64(250))),
	schemastery.Field("maxViewedFiles", schemastery.Number().Default(float64(3_000))),
	schemastery.Field("maxViewerItems", schemastery.Number().Default(float64(50))),
)

// Config is the decoded `forge-github` configuration.
type Config struct {
	// GhCommand is the GitHub CLI executable name or absolute host path.
	GhCommand string `json:"ghCommand"`
	// Hosts are the host names this provider serves.
	Hosts *cosmokit.Volatile `json:"hosts"`
	// TimeoutMs is the deadline in milliseconds for one `gh` invocation.
	TimeoutMs float64 `json:"timeoutMs"`
	// MaxOutputBytes is the maximum captured bytes per `gh` output stream.
	MaxOutputBytes float64 `json:"maxOutputBytes"`
	// MaxReviewThreads bounds the review threads counted and read.
	MaxReviewThreads float64 `json:"maxReviewThreads"`
	// SnapshotBatchSize is the most pull requests one snapshot query reads.
	SnapshotBatchSize float64 `json:"snapshotBatchSize"`
	// BriefBatchSize is the same bound for one brief query.
	BriefBatchSize float64 `json:"briefBatchSize"`
	// MaxCommits is the most commits one commit listing returns.
	MaxCommits float64 `json:"maxCommits"`
	// MaxViewedFiles is the most files whose viewed marks one read lists.
	MaxViewedFiles float64 `json:"maxViewedFiles"`
	// MaxViewerItems is the most pull requests one viewer list read returns.
	MaxViewerItems float64 `json:"maxViewerItems"`
}

// Plugin is the `@deepseek-ai/dsh-experimental-forge-github` Loader row.
type Plugin struct{}

// Name implements cordis.Plugin (DSH `export const name = 'forge-github'`).
func (*Plugin) Name() string { return "forge-github" }

// Inject is DSH `static inject = ['forge']`.
func (*Plugin) Inject() []string { return []string{forge.ServiceName} }

// ConfigSchema implements the configurable plugin protocol.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate registers the GitHub provider for the configured hosts.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	// The kernel (or the Loader) validates a plugin config against
	// ConfigSchema and applies its defaults before activation, which leaves the
	// volatile host list as a reference. A raw config (a direct call) is
	// validated here instead so every entry point checks the same schema.
	if !isValidatedConfig(value) {
		if value == nil {
			value = map[string]any{}
		}
		validated, err := ConfigSchema.Validate(value)
		if err != nil {
			return err
		}
		value = validated
	}
	var config Config
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	limits, hosts, err := resolveConfig(config)
	if err != nil {
		return err
	}
	registry, err := ctx.Require(forge.Key)
	if err != nil {
		return err
	}
	gh := GhRunnerFor(GhConfig{GhCommand: config.GhCommand, TimeoutMs: int64(config.TimeoutMs),
		MaxOutputBytes: int(config.MaxOutputBytes)})
	provider := func() *GitHubProvider {
		return NewGitHubProvider(gh, readHosts(config.Hosts, hosts), limits)
	}
	registration, err := registry.Register(ctx, provider())
	if err != nil {
		return err
	}
	// A list the registry refuses, because another provider serves one of its
	// hosts, throws here: the Loader logs it and the previous list keeps being
	// served.
	if _, err := ctx.On("loader/volatile-update", func([]cordis.Value) cordis.EventResult {
		if err := registration.Replace(provider()); err != nil {
			ctx.Logger().Warn(err.Error(), nil)
		}
		return cordis.Continue()
	}); err != nil {
		return err
	}
	// The Forge panel draws the host list on this row's Plugins page.
	if err := settings.ConfigurePresentation(ctx, settings.Presentation{Auto: settings.Bool(false)}); err != nil {
		return err
	}
	// `gh` commands bind pull requests to a Session while forge-session runs.
	if _, err := ctx.Inject([]string{forgesession.ServiceName}, func(scope cordis.Context) error {
		service, ok := scope.Get(forgesession.Key)
		if !ok || service == nil {
			return nil
		}
		_, err := service.RegisterCommands(scope, GhCommands())
		return err
	}); err != nil {
		return err
	}
	return nil
}

// isValidatedConfig reports whether a config already carries schema defaults
// and volatile references.
func isValidatedConfig(value cordis.Value) bool {
	object, ok := sf.Members(value)
	if !ok {
		return false
	}
	_, ok = object["hosts"].(*cosmokit.Volatile)
	return ok
}

// resolveConfig checks the resolved configuration and builds its limits.
func resolveConfig(config Config) (GitHubLimits, []string, error) {
	if strings.TrimSpace(config.GhCommand) == "" {
		return GitHubLimits{}, nil, errors.New("forge-github: ghCommand must not be empty")
	}
	if !isSafeInteger(config.TimeoutMs) || config.TimeoutMs <= 0 || config.TimeoutMs > timeout.MaxTimerDelayMs {
		return GitHubLimits{}, nil, fmt.Errorf(
			"forge-github: timeoutMs must be a positive integer no greater than %d", timeout.MaxTimerDelayMs)
	}
	positive := []struct {
		key   string
		value float64
	}{
		{"maxOutputBytes", config.MaxOutputBytes}, {"maxReviewThreads", config.MaxReviewThreads},
		{"snapshotBatchSize", config.SnapshotBatchSize}, {"briefBatchSize", config.BriefBatchSize},
		{"maxCommits", config.MaxCommits}, {"maxViewedFiles", config.MaxViewedFiles},
		{"maxViewerItems", config.MaxViewerItems},
	}
	for _, entry := range positive {
		if !isSafeInteger(entry.value) || entry.value <= 0 {
			return GitHubLimits{}, nil, fmt.Errorf("forge-github: %s must be a positive safe integer", entry.key)
		}
	}
	if config.MaxViewerItems > searchPage {
		return GitHubLimits{}, nil, fmt.Errorf("forge-github: maxViewerItems must be no greater than %d", searchPage)
	}
	hosts := readHosts(config.Hosts, nil)
	return GitHubLimits{
		MaxOutputBytes: int(config.MaxOutputBytes), MaxReviewThreads: int(config.MaxReviewThreads),
		SnapshotBatchSize: int(config.SnapshotBatchSize), BriefBatchSize: int(config.BriefBatchSize),
		MaxCommits: int(config.MaxCommits), MaxViewedFiles: int(config.MaxViewedFiles),
		MaxViewerItems: int(config.MaxViewerItems),
	}, hosts, nil
}

// readHosts reads the volatile host list, falling back to fallback when the
// reference holds no list.
func readHosts(ref *cosmokit.Volatile, fallback []string) []string {
	if ref != nil {
		switch value := ref.Get().(type) {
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
	}
	return append([]string{}, fallback...)
}

// isSafeInteger reports whether value is an integral JavaScript safe integer.
func isSafeInteger(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value == math.Trunc(value) &&
		value >= -maxSafeInteger && value <= maxSafeInteger
}
