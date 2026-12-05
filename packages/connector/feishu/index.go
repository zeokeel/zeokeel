// Port of DSH packages/connector/feishu/src/index.ts.
//
// Feishu plugin: registers the managed lark-cli and its account with
// `cliAccounts`, which tells the model the CLI's absolute path once the CLI
// is installed and shows the account on the Plugins page, and lists the
// packaged `feishu` skill that indexes the guides embedded in that CLI. A
// missing lark-cli is installed after loading (PARITY.md deviation 1). The
// CLI's default account is shared with the user's own terminal.

package feishu

import (
	"context"
	"path/filepath"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/packaged"
	cliaccount "github.com/zeokeel/zeokeel/packages/connector/cli-account"
	"github.com/zeokeel/zeokeel/packages/skill/skill"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the plugin name.
const Name = "feishu"

// Inject lists the services the CLI's account and its skill register with,
// and the one that runs the CLI's install script.
var Inject = []string{cliaccount.ServiceName, skill.ServiceName, subprocess.ServiceName}

// Config is where lark-cli is.
type Config struct {
	// BinDir is the absolute directory holding the `lark-cli` executable,
	// which the plugin then never downloads. Defaults to the managed install.
	BinDir string `json:"binDir,omitempty"`
}

// ConfigSchema validates Config.
var ConfigSchema = schemastery.Object(
	schemastery.Field("binDir", schemastery.String().Min(1)),
)

// Plugin is the Loader row `@deepseek-ai/dsh-feishu`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return Name }

// Inject implements cordis.Plugin.
func (Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate registers the CLI with its account, and the skill, and starts
// downloading a missing CLI. It fails when `binDir` holds no executable
// `lark-cli`, or the packaged entry skill has no name or description.
func (Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	_, err = Apply(ctx, config, nil)
	return err
}

// Apply is DSH `apply`; it returns the registered account's handle. cli
// replaces the located lark-cli when non-nil (a test seam).
func Apply(ctx cordis.Context, config Config, cli *LarkCli) (*cliaccount.CliAccountHandle, error) {
	if cli == nil {
		var err error
		if cli, err = NewLarkCli(config.BinDir, ctx.Logger()); err != nil {
			return nil, err
		}
	}
	root, err := packaged.Materialize(ctx, "dsh-feishu-", packagedSkills, "skills")
	if err != nil {
		return nil, err
	}
	entry := filepath.Join(root, "skills", "feishu", "SKILL.md")
	skills, err := cordis.Require(ctx, skill.Key)
	if err != nil {
		return nil, err
	}
	var provider *FeishuSkillProvider
	if _, err := skills.RegisterProvider(ctx, func(control skill.SkillProviderControl) (skill.SkillProvider, error) {
		created, err := NewFeishuSkillProvider(entry, cli.Installed, control.Invalidate)
		provider = created
		return created, err
	}); err != nil {
		return nil, err
	}
	accounts, err := cordis.Require(ctx, cliaccount.Key)
	if err != nil {
		return nil, err
	}
	account, err := accounts.Register(ctx, cliaccount.CliAccountRegistration{
		Name:        Name,
		PackageName: FEISHU_PACKAGE,
		Cli:         cliaccount.CliPathContext{Product: "Feishu", Program: PROGRAM, Executable: cli.Executable},
		Prepare: &cliaccount.CliAccountPreparation{
			Phase:      PhaseDownloading,
			Unprepared: FeishuAccountState{State: "not-installed"},
			Ready:      cli.Installed,
			Run: func(signal context.Context) error {
				// A cancelled or failed install may already have put lark-cli in place.
				defer provider.Relist()
				return cli.Install(signal)
			},
		},
		Account:            FeishuAccountState{State: "unchecked"},
		Check:              OperationCheck,
		Cancellable:        []string{PhaseDownloading, PhaseConfiguring, PhaseAuthorizing},
		AuthorizationHosts: []string{"feishu.cn", "larksuite.com"},
		Perform: func(kind string, control cliaccount.CliOperationControl, signal context.Context) error {
			// lark-cli may have been installed outside this plugin's download since the catalog was listed.
			provider.Relist()
			return Perform(kind, control, signal)
		},
		Dictionaries: dictionaries,
		Operations:   Operations,
		Copy:         Copy,
		Present:      PresentAccount,
	})
	if err != nil {
		return nil, err
	}
	// Download a missing lark-cli without waiting for the Plugins page, so a session without a browser gets it.
	if !cli.Installed() {
		account.Refresh()
	}
	return account, nil
}
