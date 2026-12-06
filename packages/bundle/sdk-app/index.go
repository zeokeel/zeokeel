// Port of DSH packages/bundle/sdk-app/src/index.ts.
//
// The SDK profile's command-line and stdin-lifetime provider. A successful parse
// publishes SDKAppStartupService; the JSON-RPC server waits for that service, so
// help starts no transport.

package sdkapp

import (
	"fmt"
	"io"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"github.com/zeokeel/zeokeel/third_party/schemastery"

	"github.com/zeokeel/zeokeel/packages/boot/cmdline"
)

// SDKAppRow is the Loader row of this entry (DSH row id `sdk-app-startup`).
const SDKAppRow = PackageName

// SDKAppStartupService is the service the JSON-RPC server row waits for before
// claiming stdio.
const SDKAppStartupService = "sdkAppStartup"

// SDKAppStartup is the value published as SDKAppStartupService.
type SDKAppStartup struct {
	Accepted bool
}

// SDKAppStartupKey is the service key of the readiness marker.
var SDKAppStartupKey = cordis.NewServiceKey[*SDKAppStartup](SDKAppStartupService)

// Config is the SDK stdio startup configuration.
type Config struct {
	// Profile is the profile name rendered in help and diagnostics (default
	// `sdk`).
	Profile string
}

// ConfigSchema is DSH `Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("profile", schemastery.String().Default("sdk")),
)

// Plugin is the `@deepseek-ai/dsh-sdk-app` Loader row.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "sdk-app-startup" }

// Inject is DSH `static inject = ['cmdlineArgs']`.
func (*Plugin) Inject() []string { return []string{cmdline.CmdlineArgsName} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin: it accepts an SDK profile invocation,
// publishes readiness, and binds EOF to the launcher's bounded shutdown.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	if config.Profile == "" {
		config.Profile = "sdk"
	}
	program := &sdkProgram{profile: config.Profile}
	program.action = func() error {
		if err := cmdline.ExitOnStdinEnd(ctx, "sdk-app.stdin"); err != nil {
			return err
		}
		_, err := ctx.Provide(SDKAppStartupKey, &SDKAppStartup{Accepted: true})
		return err
	}
	if err := cmdline.ParseCmdline(ctx, program); err != nil {
		if cmdline.TerminalActivation(err) {
			return nil
		}
		return err
	}
	return nil
}

// SDKHelp is the zero-option command's help text (DSH sdkCommand help).
func SDKHelp(profile string) string {
	return fmt.Sprintf(`Usage: dsh --profile %s

Serve DeepSeek Harness SDK clients over stdio JSON-RPC.

Options:
  -h, --help  show this help

Example:
  dsh --profile %s     serve one SDK runtime until its client disconnects
`, profile, profile)
}

// sdkProgram is DSH's zero-option commander program.
type sdkProgram struct {
	profile string
	action  func() error
}

// Name implements cmdline.Program.
func (p *sdkProgram) Name() string { return "dsh --profile " + p.profile }

// HasAction implements cmdline.Program.
func (p *sdkProgram) HasAction() bool { return p.action != nil }

// Parse implements cmdline.Program: only help is accepted; the action runs on a
// clean parse.
func (p *sdkProgram) Parse(args []string, stdout, stderr io.Writer) error {
	for _, arg := range args {
		if arg == "-h" || arg == "--help" {
			_, _ = io.WriteString(stdout, SDKHelp(p.profile))
			return &cmdline.CommanderError{
				Code: "commander.helpDisplayed", ExitCode: 0, Message: "(outputHelp)",
			}
		}
		if strings.HasPrefix(arg, "-") {
			_, _ = fmt.Fprintf(stderr, "error: unknown option '%s'\n", arg)
			return &cmdline.CommanderError{
				Code: "commander.unknownOption", ExitCode: 1, Message: "unknown option: " + arg,
			}
		}
		_, _ = fmt.Fprintf(stderr, "error: too many arguments\n")
		return &cmdline.CommanderError{
			Code: "commander.excessArguments", ExitCode: 1, Message: "too many arguments",
		}
	}
	return p.action()
}
