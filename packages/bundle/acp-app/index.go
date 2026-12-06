// Port of DSH packages/bundle/acp-app/src/index.ts.
//
// The ACP profile's command-line and stdin-lifetime provider. A successful parse
// publishes ACPAppStartupService; the ACP bridge waits for that service, so help
// starts no transport.

package acpapp

import (
	"fmt"
	"io"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/boot/cmdline"
)

// ACPAppRow is the Loader row of this entry (DSH row id `acp-app-startup`).
const ACPAppRow = PackageName

// ACPAppStartupService is the service the ACP bridge row waits for before
// claiming stdio.
const ACPAppStartupService = "acpAppStartup"

// ACPAppStartup is the value published as ACPAppStartupService.
type ACPAppStartup struct {
	Accepted bool
}

// ACPAppStartupKey is the service key of the readiness marker.
var ACPAppStartupKey = cordis.NewServiceKey[*ACPAppStartup](ACPAppStartupService)

// Plugin is the `@deepseek-ai/dsh-acp-app` Loader row.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "acp-app-startup" }

// Inject is DSH `static inject = ['cmdlineArgs']`.
func (*Plugin) Inject() []string { return []string{cmdline.CmdlineArgsName} }

// Activate implements cordis.Plugin: it accepts an ACP profile invocation,
// publishes readiness, and binds EOF to the launcher's bounded shutdown.
func (*Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	program := &acpProgram{}
	program.action = func() error {
		if err := cmdline.ExitOnStdinEnd(ctx, "acp-app.stdin"); err != nil {
			return err
		}
		_, err := ctx.Provide(ACPAppStartupKey, &ACPAppStartup{Accepted: true})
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

// ACPHelp is the zero-option command's help text (DSH acpCommand help).
func ACPHelp() string {
	return `Usage: dsh --profile acp

Serve automation clients over Agent Client Protocol stdio.

Options:
  -h, --help  show this help

Example:
  dsh --profile acp     serve ACP until the client disconnects
`
}

// acpProgram is DSH's zero-option commander program.
type acpProgram struct {
	action func() error
}

// Name implements cmdline.Program.
func (p *acpProgram) Name() string { return "dsh --profile acp" }

// HasAction implements cmdline.Program.
func (p *acpProgram) HasAction() bool { return p.action != nil }

// Parse implements cmdline.Program: only help is accepted; the action runs on a
// clean parse.
func (p *acpProgram) Parse(args []string, stdout, stderr io.Writer) error {
	for _, arg := range args {
		if arg == "-h" || arg == "--help" {
			_, _ = io.WriteString(stdout, ACPHelp())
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
		_, _ = fmt.Fprintln(stderr, "error: too many arguments")
		return &cmdline.CommanderError{
			Code: "commander.excessArguments", ExitCode: 1, Message: "too many arguments",
		}
	}
	return p.action()
}
