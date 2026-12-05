// Port of DSH packages/connector/feishu/src/cli.ts.
//
// Managed lark-cli: its location and the JSON output of its commands. DSH
// locates lark-cli in the installed `@larksuite/cli` npm package and downloads
// a missing one by running that package's install script with Node. ZeoKeel
// never downloads (HANDOFF.md §7 D7): without `binDir` it uses lark-cli from
// PATH, else `$ZEOKEEL_HOME/cache/feishu/bin`, and an install step with
// nothing in place reports DSH's own remedy text — "set binDir to a directory
// containing an executable lark-cli" — instead of fetching the binary.

package feishu

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/nodeos"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
)

// PROGRAM is the name lark-cli's guides run it by.
const PROGRAM = "lark-cli"

// ExecutableFileName names the executable file as `@larksuite/cli` installs
// it: `lark-cli`, or `lark-cli.exe` on Windows (platform is a Node
// `process.platform` value).
func ExecutableFileName(platform string) string {
	if platform == "win32" {
		return PROGRAM + ".exe"
	}
	return PROGRAM
}

// lookPath is the PATH lookup (a test seam).
var lookPath = exec.LookPath

// LarkCli is the managed executable. Without `binDir` it is lark-cli on
// PATH; when there is none at load, it is the file `lark-cli` under the
// Host cache (`cache/feishu/bin`, DSH's layout), which only the user puts
// there.
type LarkCli struct {
	// Executable is the absolute path of `lark-cli`, `lark-cli.exe` on
	// Windows; the file is there while Installed returns true.
	Executable string
	// installer puts the executable in place. It is nil when `binDir` names
	// the directory; without it, the default step reports DSH's remedy text
	// because ZeoKeel downloads nothing (D7), and tests substitute a fake
	// that creates the file like a user installation would.
	installer func(signal context.Context) error
	logger    *cordis.Logger
}

// NewLarkCli locates lark-cli; it fails when binDir holds no executable
// `lark-cli`.
func NewLarkCli(binDir string, logger *cordis.Logger) (*LarkCli, error) {
	file := ExecutableFileName(nodeos.Platform())
	cli := &LarkCli{logger: logger}
	if binDir != "" {
		cli.Executable = filepath.Join(binDir, file)
		if !cli.Installed() {
			return nil, cli.notExecutable()
		}
		return cli, nil
	}
	if found, err := lookPath(file); err == nil {
		if absolute, err := filepath.Abs(found); err == nil {
			cli.Executable = absolute
		}
	}
	if cli.Executable == "" {
		cli.Executable = homepaths.DshCachePath("feishu", "bin", file)
	}
	// The install step this Host performs when the file is not in place: it
	// names DSH's remedy for a missing executable. Never downloads (D7).
	cli.installer = func(context.Context) error { return cli.notExecutable() }
	return cli, nil
}

// Installed reports whether Executable is an executable file.
func (c *LarkCli) Installed() bool { return nodeos.AccessExecutable(c.Executable) == nil }

// Install runs the prepared install step for a missing executable. With
// `binDir` it fails because the configured directory lost its file; without
// it the default step reports DSH's remedy text (ZeoKeel never downloads,
// HANDOFF.md §7 D7). A failure other than an abort is logged as a warning
// before it is returned, because the account operation that runs the step
// discards what it returns; an abort returns the signal's cause.
func (c *LarkCli) Install(signal context.Context) error {
	err := c.download(signal)
	if err != nil && signal.Err() == nil {
		c.logger.Warn("feishu: could not download lark-cli", map[string]any{"error": err.Error()})
	}
	return err
}

func (c *LarkCli) download(signal context.Context) error {
	if c.installer == nil {
		return c.notExecutable()
	}
	err := c.installer(signal)
	if signal.Err() != nil {
		return context.Cause(signal)
	}
	// The file decides, not the result: a user may have put the executable in place
	// while the step ran.
	if !c.Installed() {
		if err == nil {
			err = fmt.Errorf("feishu: the download left no executable %s", c.Executable)
		}
		return err
	}
	return nil
}

func (c *LarkCli) notExecutable() error {
	return fmt.Errorf("feishu: %s is not executable; set binDir to a directory containing an executable %s", c.Executable, ExecutableFileName(nodeos.Platform()))
}

// ParseJSON parses one command's JSON output; args are the command's native
// arguments, for the error message.
func ParseJSON(args []string, output string) (any, error) {
	var value any
	if err := json.Unmarshal([]byte(output), &value); err != nil {
		return nil, fmt.Errorf("%s returned invalid JSON: %w", strings.Join(append([]string{PROGRAM}, args...), " "), err)
	}
	return value, nil
}
