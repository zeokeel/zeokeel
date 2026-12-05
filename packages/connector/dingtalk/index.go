// Port of DSH packages/connector/dingtalk/src/index.ts.
//
// DingTalk plugin: installs dws and its upstream skills from the pinned
// release into the DSH cache, registers dws and its account with
// `cliAccounts`, which tells the model dws's absolute path once both are
// installed and shows the account on the Plugins page, and registers the
// `dingtalk` skill once its root is published. In a profile, the release in
// place replaces the earlier ones in that profile's cache directory. The
// CLI's sign-in is shared with the user's own terminal.

package dingtalk

import (
	"context"
	"embed"
	"fmt"
	"net/url"
	"path/filepath"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/nodeos"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	cliaccount "github.com/zeokeel/zeokeel/packages/connector/cli-account"
	"github.com/zeokeel/zeokeel/packages/skill/skill"
	skillfilesystem "github.com/zeokeel/zeokeel/packages/skill/skill-filesystem"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// packagedSkills is the package's `skills/` directory; the entry
// `skills/dingtalk/SKILL.md` is copied into every skill root.
//
//go:embed skills
var packagedSkills embed.FS

// Name is the plugin name.
const Name = "dingtalk"

// Inject lists the services the CLI's account and its skill register with.
var Inject = []string{cliaccount.ServiceName, skill.ServiceName}

// Config is where dws and its skills come from, and how long one download
// may take.
type Config struct {
	// BinDir is the absolute directory holding the `dws` executable; when
	// set, dws is not downloaded.
	BinDir string `json:"binDir,omitempty"`
	// SkillsDir holds the upstream skills laid out as `multi/` in the
	// release's `dws-skills.zip`; when set, they are not downloaded.
	SkillsDir string `json:"skillsDir,omitempty"`
	// ReleaseURLs are release download prefixes tried in order for what
	// BinDir and SkillsDir do not provide; each serves `v<version>/<asset name>`.
	ReleaseURLs []string `json:"releaseUrls"`
	// ReleaseTimeoutMs is how long one prefix may take to deliver an asset
	// before the next one is tried.
	ReleaseTimeoutMs float64 `json:"releaseTimeoutMs"`
}

// parsedURL refuses a download prefix that the pattern admits but that does
// not parse as a URL, such as `https://[`.
func parsedURL(value any, _ *schemastery.Options) (any, error) {
	text, _ := value.(string)
	if parsed, err := url.Parse(text); err != nil || parsed.Hostname() == "" {
		return nil, fmt.Errorf("releaseUrls: %s is not a URL", text)
	}
	return text, nil
}

// ConfigSchema validates Config.
var ConfigSchema = schemastery.Object(
	schemastery.Field("binDir", schemastery.String().Min(1)),
	schemastery.Field("skillsDir", schemastery.String().Min(1)),
	schemastery.Field("releaseUrls", schemastery.Array(schemastery.Transform(schemastery.String().Pattern(`^https:\/\/[^\s?#@]+$`), parsedURL)).Min(1).Default([]any{
		"https://github.com/DingTalk-Real-AI/dingtalk-workspace-cli/releases/download",
		"https://gitee.com/dingtalk-real-ai/dingtalk-workspace-cli/releases/download",
	})),
	schemastery.Field("releaseTimeoutMs", schemastery.Natural().Min(1).Max(timeout.MaxTimerDelayMs).Default(300_000)),
)

// Plugin is the Loader row `@deepseek-ai/dsh-dingtalk`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return Name }

// Inject implements cordis.Plugin.
func (Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate registers dws with its account, and its skill, and starts
// preparing both. It fails when `binDir` holds no executable `dws`,
// `skillsDir` is not a directory, the pinned release has no archive for this
// platform, or the skill root cannot be written.
func (Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	_, _, err = Apply(ctx, config, nil)
	return err
}

// Apply is DSH `apply`; it returns the release and the registered account's
// handle. release nil is DWS_RELEASE (a test seam).
func Apply(ctx cordis.Context, config Config, manifest *DwsReleaseManifest) (*DwsRelease, *cliaccount.CliAccountHandle, error) {
	options := DwsReleaseOptions{
		BinDir: config.BinDir, SkillsDir: config.SkillsDir, ReleaseURLs: config.ReleaseURLs, ReleaseTimeoutMs: config.ReleaseTimeoutMs,
	}
	// The launcher-provided profile owns the downloads.
	if profile, ok := cordis.Get(ctx, appboot.ProfileContextKey); ok && profile != nil {
		options.Profile = &DwsProfile{Home: profile.Home, Name: profile.Name}
	}
	release, err := NewDwsRelease(options, ctx.Logger(), manifest)
	if err != nil {
		return nil, nil, err
	}
	accounts, err := cordis.Require(ctx, cliaccount.Key)
	if err != nil {
		return nil, nil, err
	}
	account, err := accounts.Register(ctx, cliaccount.CliAccountRegistration{
		Name:        Name,
		PackageName: DINGTALK_PACKAGE,
		Cli: cliaccount.CliPathContext{
			Product: "DingTalk", Program: PROGRAM, Executable: filepath.Join(release.Directory, ExecutableFileName(nodeos.Platform())), Scripts: true,
		},
		Prepare: &cliaccount.CliAccountPreparation{
			Phase:      PhaseDownloading,
			Unprepared: DingtalkAccountState{State: "not-installed"},
			Ready:      release.Installed,
			Run:        func(signal context.Context) error { return release.Install(signal) },
		},
		Account:            DingtalkAccountState{State: "unchecked"},
		Check:              OperationCheck,
		Cancellable:        []string{PhaseDownloading, PhaseAuthorizing},
		AuthorizationHosts: []string{"login.dingtalk.com"},
		Perform:            CreatePerform(),
		Dictionaries:       dictionaries,
		Operations:         Operations,
		Copy:               Copy,
		Present:            PresentAccount,
	})
	if err != nil {
		return nil, nil, err
	}
	// Watched: the first download publishes the root after the catalog may have been listed.
	fiber, err := ctx.Plugin(skillfilesystem.Plugin{}, map[string]any{
		"providerName":        "dingtalk",
		"includeDefaultRoots": false,
		"watch":               true,
		"bundledSkillDir":     release.SkillRoot,
	})
	if err != nil {
		return nil, nil, err
	}
	if detail := fiber.ErrorDetail(); detail != nil {
		return nil, nil, fmt.Errorf("dingtalk: %v", detail)
	}
	// Prepare dws and its skills without waiting for the Plugins page, so a session without a browser finds them.
	account.Refresh()
	// A release already in place runs no installation, so the ones it replaces are deleted here.
	go release.Prune()
	return release, account, nil
}
