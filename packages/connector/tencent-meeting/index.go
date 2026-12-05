// Port of DSH packages/connector/tencent-meeting/src/index.ts.
//
// Tencent Meeting plugin: registers the `tencent-meeting` entry skill with
// `upstreamSkills`, which downloads the upstream guide it indexes, and
// registers the managed tmeet and its account with `cliAccounts`, which tells
// the model the CLI's absolute path once the guide is in place and shows the
// account on the Plugins page. The CLI's default sign-in is shared with the
// user's own terminal.

package tencentmeeting

import (
	"context"
	"path/filepath"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/packaged"
	cliaccount "github.com/zeokeel/zeokeel/packages/connector/cli-account"
	upstreamskills "github.com/zeokeel/zeokeel/packages/connector/upstream-skills"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the plugin name.
const Name = "tencent-meeting"

// Inject lists the services the CLI's account and the entry skill
// register with.
var Inject = []string{cliaccount.ServiceName, upstreamskills.ServiceName}

// Config is where tmeet and the upstream guide are.
type Config struct {
	// BinDir is the absolute directory holding the `tmeet` executable;
	// defaults to the managed install (PARITY.md deviation 1).
	BinDir string `json:"binDir,omitempty"`
	// SkillsDir is the absolute directory holding the upstream guide at
	// their repository paths; when set, nothing is downloaded.
	SkillsDir string `json:"skillsDir,omitempty"`
}

// ConfigSchema validates Config.
var ConfigSchema = schemastery.Object(
	schemastery.Field("binDir", schemastery.String().Min(1)),
	schemastery.Field("skillsDir", schemastery.String().Min(1)),
)

// Plugin is the Loader row `@deepseek-ai/dsh-tencent-meeting`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return Name }

// Inject implements cordis.Plugin.
func (Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate registers the entry skill, and the CLI with its account, whose
// check first waits for the guide's download. It fails when this platform
// has no packaged `tmeet`, `tmeet` is not executable, or `skillsDir` is not
// a directory.
func (Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	_, err = Apply(ctx, config)
	return err
}

// Apply is DSH `apply`; it returns the registered account's handle.
func Apply(ctx cordis.Context, config Config) (*cliaccount.CliAccountHandle, error) {
	executable, err := ResolveCliExecutable(config.BinDir)
	if err != nil {
		return nil, err
	}
	root, err := packaged.Materialize(ctx, "dsh-tencent-meeting-", packagedSkills, "skills")
	if err != nil {
		return nil, err
	}
	upstream, err := cordis.Require(ctx, upstreamskills.Key)
	if err != nil {
		return nil, err
	}
	guides, err := upstream.Register(ctx, upstreamskills.UpstreamSkillsRegistration{
		Name: Name, Entry: filepath.Join(root, "skills", "tencent-meeting", "SKILL.md"), Set: TMEET_SKILLS, SkillsDir: config.SkillsDir,
	})
	if err != nil {
		return nil, err
	}
	accounts, err := cordis.Require(ctx, cliaccount.Key)
	if err != nil {
		return nil, err
	}
	return accounts.Register(ctx, cliaccount.CliAccountRegistration{
		Name:        Name,
		PackageName: TENCENT_MEETING_PACKAGE,
		Cli:         cliaccount.CliPathContext{Product: "Tencent Meeting", Program: PROGRAM, Executable: executable},
		Prepare: &cliaccount.CliAccountPreparation{
			Phase:      PhaseDownloading,
			Unprepared: TencentMeetingAccountState{State: "not-installed"},
			Ready:      guides.Installed,
			Run:        func(signal context.Context) error { return guides.Install(signal) },
		},
		Account:            TencentMeetingAccountState{State: "unchecked"},
		Check:              OperationCheck,
		Cancellable:        []string{PhaseDownloading, PhaseAuthorizing},
		AuthorizationHosts: []string{"meeting.tencent.com"},
		Perform:            Perform,
		Dictionaries:       dictionaries,
		Operations:         Operations,
		Copy:               Copy,
		Present:            PresentAccount,
	})
}
