// Port of DSH packages/bundle/headless/src/startup.ts.
//
// The one-shot app's command-line provider: it parses the task positional, the
// Session identity, permission options, output mode, and help, then publishes the
// startup service. The runner is an ordinary consumer whose lazy config waits for
// that service.

package headless

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/boot/cmdline"
	userapproval "github.com/zeokeel/zeokeel/packages/interaction/user-approval"
)

// StartupService is the service provided by this plugin and injected by the
// one-shot runner.
const StartupService = "headlessStartup"

// StartupValues are what the runner row reads from StartupService.
type StartupValues struct {
	// Task is the task text this invocation asked for ("" = read stdin; "-"
	// also reads stdin).
	Task string
	// SessionID is the exact Session identity to adopt ("" = a fresh random
	// identity).
	SessionID string
	// JSON selects the machine-readable event stream instead of the final text.
	JSON bool
	// PermissionMode is the permission preset to apply before the task ("" =
	// preserve the session policy).
	PermissionMode string
	// ApprovalPolicy is the approval behavior applied after the preset ("" =
	// keep the current policy).
	ApprovalPolicy userapproval.ApprovalPolicy
	// AdditionalWritableRoots are the explicit absolute write grants of this
	// invocation.
	AdditionalWritableRoots []string
}

// StartupKey is the service key of the parsed invocation.
var StartupKey = cordis.NewServiceKey[*StartupValues](StartupService)

// Help is this app's command help (DSH headlessCommand help text).
func Help() string {
	return `Usage: dsh --profile headless [options] [task...]

Answer one task and exit; the answer goes to stdout and diagnostics to stderr.

Options:
  --json                        write newline-delimited run events to stdout instead of the final message
  --session-id <id>             adopt the persisted Session with this id; an unknown id is an error
  --permission-mode <preset>    select a configured permission preset for this task, including on resume
  --approval-policy <policy>    set approval behavior after selecting the permission preset
  --add-dir <path>              allow an additional physical absolute directory under workspace-write (repeatable)
  -h, --help                    show this help

Examples:
  dsh --profile headless "run the tests"          answer one task and exit
  echo "run the tests" | dsh --profile headless   read the task from stdin
  dsh --profile headless --json "run the tests"   emit machine-readable run events
  dsh --profile headless --session-id session-… "continue"   resume an existing Session
  dsh --profile headless --permission-mode workspace-write --add-dir /repo/.git "commit the fix"
                                                        grant shared Git metadata for this task
`
}

// StartupPlugin is the `headless-startup` row.
type StartupPlugin struct {
	// Hooks are the Go-only process facts (DSH startup-internals): stdin
	// TTY detection and the stdout sink. Nil uses the process streams.
	Hooks *StartupHooks
}

// StartupHooks are the process facts the provider reads.
type StartupHooks struct {
	// StdinIsTTY reports whether stdin is a terminal (a missing task is then a
	// usage error instead of a stdin read).
	StdinIsTTY func() bool
	// Stdout receives the JSON rejection line.
	Stdout io.Writer
}

// Name implements cordis.Plugin.
func (*StartupPlugin) Name() string { return "headless-startup" }

// Inject is DSH `static inject = ['cmdlineArgs']`.
func (*StartupPlugin) Inject() []string { return []string{cmdline.CmdlineArgsName} }

// Activate parses the invocation and provides the one-shot task as an ordinary
// Cordis service.
func (p *StartupPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	hooks := StartupHooks{}
	if p.Hooks != nil {
		hooks = *p.Hooks
	}
	program := &headlessProgram{}
	// The raw snapshot decides the JSON contract: a grammar error still owes a
	// --json caller the error event.
	args, _ := ctx.Get(cmdline.CmdlineArgsKey)
	jsonRequested := false
	if args != nil {
		jsonRequested = jsonFlagRequested(args.Get())
	}
	program.onError = func(message string) error {
		if !jsonRequested {
			return nil
		}
		payload := BoundJSONLine(map[string]any{
			"type": "error", "message": strings.TrimPrefix(message, "error: "),
		}, 0, 0)
		stdout := hooks.Stdout
		if stdout == nil {
			stdout = cmdline.Internals().Stdout
		}
		_, _ = io.WriteString(stdout, payload+"\n")
		return nil
	}
	program.publish = func(values StartupValues) error {
		_, err := ctx.Provide(StartupKey, &values)
		return err
	}
	program.stdinIsTTY = hooks.StdinIsTTY
	if err := cmdline.ParseCmdline(ctx, program); err != nil {
		if cmdline.TerminalActivation(err) {
			// Help/version/rejection ended the invocation before the runner could
			// read the startup service; that is the outcome, not a plugin fault.
			return nil
		}
		return err
	}
	return nil
}

// jsonFlagRequested reports whether `--json` is a real flag of this invocation:
// the scan stops at `--` and skips option operands.
func jsonFlagRequested(argv []string) bool {
	for index := 0; index < len(argv); index++ {
		argument := argv[index]
		if argument == "--" {
			return false
		}
		if argument == "--json" {
			return true
		}
		switch argument {
		case "--session-id", "--permission-mode", "--approval-policy", "--add-dir":
			index++
		}
	}
	return false
}

// headlessProgram is DSH's commander program for the one-shot app.
type headlessProgram struct {
	onError    func(message string) error
	publish    func(values StartupValues) error
	stdinIsTTY func() bool
}

// Name implements cmdline.Program.
func (p *headlessProgram) Name() string { return "dsh --profile headless" }

// HasAction implements cmdline.Program.
func (p *headlessProgram) HasAction() bool { return p.publish != nil }

// Parse implements cmdline.Program.
func (p *headlessProgram) Parse(args []string, stdout, stderr io.Writer) error {
	usage := func(message string) error {
		if p.onError != nil {
			if err := p.onError(message); err != nil {
				return err
			}
		}
		_, _ = fmt.Fprintln(stderr, message)
		return &cmdline.CommanderError{Code: "commander.error", ExitCode: 1, Message: message}
	}
	values := StartupValues{}
	positional := make([]string, 0, len(args))
	addDirs := make([]string, 0, 2)
	for index := 0; index < len(args); index++ {
		argument := args[index]
		switch {
		case argument == "-h" || argument == "--help":
			_, _ = io.WriteString(stdout, Help())
			return &cmdline.CommanderError{Code: "commander.helpDisplayed", ExitCode: 0, Message: "(outputHelp)"}
		case argument == "--json":
			values.JSON = true
		case argument == "--session-id" || argument == "--permission-mode" ||
			argument == "--approval-policy" || argument == "--add-dir":
			if index+1 >= len(args) {
				return usage("error: option '" + argument + "' argument missing")
			}
			index++
			operand := args[index]
			switch argument {
			case "--session-id":
				values.SessionID = operand
			case "--permission-mode":
				values.PermissionMode = operand
			case "--approval-policy":
				if !isApprovalPolicy(operand) {
					return usage("error: option '--approval-policy <policy>' argument '" + operand + "' is invalid")
				}
				values.ApprovalPolicy = userapproval.ApprovalPolicy(operand)
			case "--add-dir":
				addDirs = append(addDirs, operand)
			}
		case strings.HasPrefix(argument, "--") && len(argument) > 2:
			return usage("error: unknown option '" + argument + "'")
		case argument == "--":
			positional = append(positional, args[index+1:]...)
			index = len(args)
		default:
			positional = append(positional, argument)
		}
	}
	if len(positional) > 1 && containsString(positional, "-") {
		return usage("error: `-` must be the only task argument")
	}
	joined := strings.Join(positional, " ")
	if len(positional) > 0 && strings.TrimSpace(joined) == "" {
		return usage("error: a task is required, for example: dsh --profile headless \"run the tests\"")
	}
	if len(positional) > 0 {
		values.Task = joined
	}
	if values.Task == "" && p.stdinIsTTY != nil && p.stdinIsTTY() {
		return usage("error: a task is required, for example: dsh --profile headless \"run the tests\"")
	}
	// A SessionId is opaque, so whitespace is part of the identity: validate
	// emptiness on the trimmed value but hand the runner the exact string.
	if strings.TrimSpace(values.SessionID) == "" && values.SessionID != "" {
		return usage("error: --session-id requires a non-empty session id")
	}
	if strings.TrimSpace(values.PermissionMode) == "" && values.PermissionMode != "" {
		return usage("error: --permission-mode requires a non-empty preset name")
	}
	for _, path := range addDirs {
		if !filepath.IsAbs(path) || strings.ContainsRune(path, 0) {
			return usage("error: --add-dir requires an absolute directory path in the execution environment")
		}
	}
	if len(addDirs) > 0 {
		values.AdditionalWritableRoots = uniqueStrings(addDirs)
	}
	values.PermissionMode = strings.TrimSpace(values.PermissionMode)
	return p.publish(values)
}

// isApprovalPolicy reports whether value is one of DSH's approval policies.
func isApprovalPolicy(value string) bool {
	for _, policy := range userapproval.APPROVAL_POLICIES {
		if string(policy) == value {
			return true
		}
	}
	return false
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func uniqueStrings(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		if seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}
