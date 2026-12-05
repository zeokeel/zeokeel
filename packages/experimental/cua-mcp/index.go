// Port of DSH packages/experimental/cua-mcp/src/index.ts.
//
// The Computer Use MCP stdio application: the standalone cua-mcp profile's
// frontend, serving the `cua` API reference, the Agent's `cua_run_code`
// registration, and `cua_reset` to an external MCP client. Help exits without
// claiming stdio; a served connection owns one Agent, created in the
// configured workspace before the transport opens, until the client closes
// stdin.

package cuamcp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"github.com/zeokeel/zeokeel/third_party/schemastery"

	attachment "github.com/zeokeel/zeokeel/packages/attachment/attachment"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/packages/boot/cmdline"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	agentpresetregistry "github.com/zeokeel/zeokeel/packages/preset/agent-preset-registry"
)

// Name is the Cordis frontend identity.
const Name = "cua-mcp"

// Config is the connection policy configurable from the profile patch.
type Config struct {
	// Consent says who grants application and pointer consent for the
	// connection's Agent: `allow` grants every request for this session
	// without a human; `elicit` forwards each request to the MCP client as a
	// form elicitation.
	Consent ConsentMode `json:"consent"`
	// Workspace is the absolute directory the connection's Agent works in:
	// its programs start there, and it is their `workspace-write` root.
	// Startup creates it when missing; a relative path or a directory that
	// cannot be created is reported on stderr and ends the process with exit
	// code 1.
	Workspace string `json:"workspace"`
}

// ConfigSchema validates the consent mode and requires a workspace; the
// bundle patch maps `DSH_CUA_CONSENT` and `DSH_CUA_WORKSPACE` onto them.
var ConfigSchema = schemastery.Object(
	schemastery.Field("consent", schemastery.Union(schemastery.Const("allow"), schemastery.Const("elicit")).Default("elicit")),
	schemastery.Field("workspace", schemastery.String().Required()),
)

// ParseConfig validates a configuration value (DSH `Config(value)`).
func ParseConfig(value cordis.Value) (Config, error) {
	return schemastery.Parse[Config](ConfigSchema, value)
}

// Plugin is the `@deepseek-ai/dsh-cua-mcp` Loader row.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return Name }

// Inject is DSH `inject`: the launcher facts and the Agent, preset, tool,
// prompt, and attachment services a served connection uses.
func (Plugin) Inject() []string {
	return []string{
		cmdline.CmdlineArgsName, cmdline.AppReadyName, cmdline.AppExitName, "profileContext",
		coreagent.ServiceName, agentpresetregistry.ServiceName, tools.ServiceName, systemprompt.ServiceName, attachment.ServiceName,
	}
}

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin.
func (Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := ParseConfig(value)
	if err != nil {
		return err
	}
	return Apply(ctx, config)
}

// nodeErrnoCodes are the Node error codes of the errnos mkdir reports.
var nodeErrnoCodes = map[syscall.Errno]string{
	syscall.ENOTDIR: "ENOTDIR", syscall.EACCES: "EACCES", syscall.EEXIST: "EEXIST", syscall.ENOENT: "ENOENT",
	syscall.EROFS: "EROFS", syscall.EPERM: "EPERM", syscall.ENOSPC: "ENOSPC", syscall.ELOOP: "ELOOP",
	syscall.ENAMETOOLONG: "ENAMETOOLONG",
}

// nodeMkdirError renders a mkdir failure the way Node's String(error) does:
// `Error: <CODE>: <description>, mkdir '<path>'`.
func nodeMkdirError(err error, path string) string {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		if code, ok := nodeErrnoCodes[errno]; ok {
			return fmt.Sprintf("Error: %s: %s, mkdir '%s'", code, errno.Error(), path)
		}
	}
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return fmt.Sprintf("Error: %s, mkdir '%s'", pathErr.Err.Error(), path)
	}
	return "Error: " + err.Error()
}

// prepareWorkspace creates the directory a served connection works in. A
// relative path, or a directory that cannot be created, is an error naming
// the configured path.
func prepareWorkspace(workspace string) error {
	if !filepath.IsAbs(workspace) {
		return fmt.Errorf("the workspace %s is not an absolute directory path; set DSH_CUA_WORKSPACE to an absolute path", jsonString(workspace))
	}
	if err := os.MkdirAll(workspace, 0o777); err != nil {
		return fmt.Errorf("the workspace directory %s cannot be created (%s); set DSH_CUA_WORKSPACE to a writable location", jsonString(workspace), nodeMkdirError(err, workspace))
	}
	return nil
}

// createServer is the server constructor; tests substitute it (DSH mocks
// `createCuaMcpServer`).
var createServer = CreateCuaMcpServer

// newTransport is the stdio transport constructor; tests substitute it (DSH
// mocks `StdioServerTransport`).
var newTransport = func(in io.Reader, out io.Writer) Transport { return NewStdioServerTransport(in, out) }

// Apply accepts the profile invocation and, once the launcher commits
// readiness, creates the workspace and serves MCP over stdio; help exits
// before anything starts. A startup failure, including a relative workspace
// path or a workspace directory that cannot be created, is reported on stderr
// and ends the process with exit code 1. Stdin EOF ends the process through
// the launcher's bounded shutdown. It fails when the plugin runs outside the
// dsh profile launcher.
func Apply(ctx cordis.Context, config Config) error {
	ready, okReady := ctx.Get(cmdline.AppReadyKey)
	exit, okExit := ctx.Get(cmdline.AppExitKey)
	profile, okProfile := ctx.Get(appboot.ProfileContextKey)
	if !okReady || ready == nil || !okExit || exit == nil || !okProfile || profile == nil {
		return errors.New("Computer Use MCP requires the dsh profile launcher")
	}
	commandName := "dsh --profile " + profile.Name
	accepted := false
	program := &cuaMcpProgram{name: commandName, action: func() error { accepted = true; return nil }}
	if err := cmdline.ParseCmdline(ctx, program); err != nil {
		return err
	}
	if !accepted {
		return nil
	}
	in, out, restoreStdin, err := stdioStreams()
	if err != nil {
		return err
	}
	if _, err := ctx.EffectLabeled("cua-mcp: stdin streams", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(restoreStdin)}
	}); err != nil {
		restoreStdin()
		return err
	}
	if err := cmdline.ExitOnStdinEnd(ctx, "cua-mcp: stdin"); err != nil {
		return err
	}
	_, err = ctx.EffectLabeled("cua-mcp: server", func() cordis.Effect {
		lifetime, abort := context.WithCancel(context.Background())
		var mu sync.Mutex
		var adapter *CuaMcpServer
		opening := make(chan struct{})
		started := false
		stopReady := ready.OnReady(func() {
			mu.Lock()
			if lifetime.Err() != nil {
				mu.Unlock()
				return
			}
			started = true
			mu.Unlock()
			go func() {
				defer close(opening)
				// The workspace exists, and then the Agent with the provider's
				// tools registered for it, before the client can list or call
				// anything.
				err := prepareWorkspace(config.Workspace)
				var created *CuaMcpServer
				if err == nil {
					created, err = createServer(ctx, CuaMcpServerOptions{Consent: config.Consent, Cwd: config.Workspace, Signal: lifetime})
				}
				if created != nil {
					mu.Lock()
					adapter = created
					mu.Unlock()
					err = created.Server.Connect(newTransport(in, out))
				}
				if err == nil || lifetime.Err() != nil {
					return
				}
				// The profile mounts no log sink, and stdout belongs to the
				// protocol: stderr is the only place a client or its user sees
				// this.
				stderr := cmdline.Internals().Stderr
				if stderr == nil {
					stderr = os.Stderr
				}
				_, _ = io.WriteString(stderr, "dsh: MCP startup failed: "+err.Error()+"\n")
				exit(1)
			}()
		})
		return cordis.Effect{cordis.CleanupOf(func() {
			stopReady()
			mu.Lock()
			abort()
			wasStarted := started
			mu.Unlock()
			if wasStarted {
				<-opening
			}
			mu.Lock()
			created := adapter
			mu.Unlock()
			if created != nil {
				_ = created.Dispose()
			}
		})}
	})
	return err
}

// --- command line (DSH commander `Command`) ---

// CuaMcpHelp is the program's help text (commander's formatHelp plus the
// `after` text).
func CuaMcpHelp(commandName string) string {
	return "Usage: " + commandName + " [options]\n" +
		"\n" +
		"Serve DeepSeek Harness Computer Use to an MCP client over stdio.\n" +
		"\n" +
		"Options:\n" +
		"  -h, --help  display help for command\n" +
		"\n" +
		"Examples:\n" +
		"  " + commandName + "                          serve one MCP client until it closes stdin\n" +
		"  DSH_CUA_CONSENT=allow " + commandName + "    grant application access without a human\n" +
		"  DSH_CUA_WORKSPACE=/work " + commandName + "  start programs in /work and let them write there\n" +
		"\n"
}

// cuaMcpProgram is DSH's option-less commander program: only help is
// declared, and the action accepts the invocation.
type cuaMcpProgram struct {
	name   string
	action func() error
}

// Name implements cmdline.Program.
func (p *cuaMcpProgram) Name() string { return p.name }

// HasAction implements cmdline.Program.
func (p *cuaMcpProgram) HasAction() bool { return p.action != nil }

// Parse implements cmdline.Program with commander's parse order: options
// anywhere until `--`, everything after an unknown option is unknown, help
// wins over an unknown option, and an unknown option is reported before
// excess arguments.
func (p *cuaMcpProgram) Parse(args []string, stdout, stderr io.Writer) error {
	var operands, unknown []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if len(unknown) > 0 {
			unknown = append(unknown, arg)
			continue
		}
		if arg == "--" {
			operands = append(operands, args[i+1:]...)
			break
		}
		if arg == "-h" || arg == "--help" {
			unknown = append(unknown, arg)
			continue
		}
		if len(arg) > 1 && strings.HasPrefix(arg, "-") {
			unknown = append(unknown, arg)
			continue
		}
		operands = append(operands, arg)
	}
	for _, arg := range unknown {
		if arg == "-h" || arg == "--help" {
			_, _ = io.WriteString(stdout, CuaMcpHelp(p.name))
			return &cmdline.CommanderError{Code: "commander.helpDisplayed", ExitCode: 0, Message: "(outputHelp)"}
		}
	}
	if len(unknown) > 0 {
		message := "error: unknown option '" + unknown[0] + "'" + suggestSimilar(unknown[0], []string{"--help"})
		_, _ = io.WriteString(stderr, message+"\n")
		return &cmdline.CommanderError{Code: "commander.unknownOption", ExitCode: 1, Message: message}
	}
	if len(operands) > 0 {
		message := fmt.Sprintf("error: too many arguments. Expected 0 arguments but got %d: %s.", len(operands), strings.Join(operands, ", "))
		_, _ = io.WriteString(stderr, message+"\n")
		return &cmdline.CommanderError{Code: "commander.excessArguments", ExitCode: 1, Message: message}
	}
	return p.action()
}

// suggestSimilar is commander's suggestion for an unknown long option.
func suggestSimilar(word string, candidates []string) string {
	if !strings.HasPrefix(word, "--") {
		return ""
	}
	const maxDistance = 3
	searched := []rune(strings.TrimPrefix(word, "--"))
	var similar []string
	best := maxDistance
	for _, candidate := range candidates {
		name := []rune(strings.TrimPrefix(candidate, "--"))
		if len(name) <= 1 {
			continue
		}
		distance := editDistance(searched, name, maxDistance)
		length := max(len(searched), len(name))
		if float64(length-distance)/float64(length) > 0.4 {
			if distance < best {
				best = distance
				similar = []string{candidate}
			} else if distance == best {
				similar = append(similar, candidate)
			}
		}
	}
	switch len(similar) {
	case 0:
		return ""
	case 1:
		return "\n(Did you mean " + similar[0] + "?)"
	default:
		return "\n(Did you mean one of " + strings.Join(similar, ", ") + "?)"
	}
}

// editDistance is commander's optimal-string-alignment distance.
func editDistance(a, b []rune, maxDistance int) int {
	if d := len(a) - len(b); d > maxDistance || -d > maxDistance {
		return max(len(a), len(b))
	}
	d := make([][]int, len(a)+1)
	for i := range d {
		d[i] = make([]int, len(b)+1)
		d[i][0] = i
	}
	for j := 0; j <= len(b); j++ {
		d[0][j] = j
	}
	for j := 1; j <= len(b); j++ {
		for i := 1; i <= len(a); i++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			d[i][j] = min(d[i-1][j]+1, d[i][j-1]+1, d[i-1][j-1]+cost)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				d[i][j] = min(d[i][j], d[i-2][j-2]+1)
			}
		}
	}
	return d[len(a)][len(b)]
}
