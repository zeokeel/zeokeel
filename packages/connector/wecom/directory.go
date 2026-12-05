// Port of DSH packages/connector/wecom/src/directory.ts.
//
// Managed wecom-cli location. DSH defaults to the platform binary package
// that `@wecom/cli` installs in node_modules; the Go Host has no
// node_modules, so without `binDir` it looks the program up on PATH
// (PARITY.md deviation 1).

package wecom

import (
	"fmt"
	"os/exec"
	"path/filepath"

	"github.com/zeokeel/zeokeel/internal/nodeos"
)

// PROGRAM is the name wecom-cli's guides and scripts run it by.
const PROGRAM = "wecom-cli"

// ExecutableFileName names the executable file as the platform package
// installs it: `wecom-cli`, or `wecom-cli.exe` on Windows (platform is a
// Node `process.platform` value).
func ExecutableFileName(platform string) string {
	if platform == "win32" {
		return PROGRAM + ".exe"
	}
	return PROGRAM
}

// platformPackage is `@wecom/cli-<platform>-<arch>`.
func platformPackage() string {
	return fmt.Sprintf("@wecom/cli-%s-%s", nodeos.Platform(), nodeos.Arch())
}

// lookPath is the PATH lookup (a test seam).
var lookPath = exec.LookPath

func platformDirectory() (string, error) {
	found, err := lookPath(ExecutableFileName(nodeos.Platform()))
	if err != nil {
		return "", fmt.Errorf("wecom: %s is not installed; @wecom/cli has no binary for this platform, or set binDir: %w", platformPackage(), err)
	}
	absolute, err := filepath.Abs(found)
	if err != nil {
		return "", err
	}
	return filepath.Dir(absolute), nil
}

// ResolveCliExecutable locates the managed executable: binDir when set,
// otherwise the directory of `wecom-cli` on PATH. It returns the absolute
// path of the executable `wecom-cli`, `wecom-cli.exe` on Windows, and fails
// when no executable is found or it is not executable.
func ResolveCliExecutable(binDir string) (string, error) {
	directory := binDir
	if directory == "" {
		var err error
		if directory, err = platformDirectory(); err != nil {
			return "", err
		}
	}
	program := filepath.Join(directory, ExecutableFileName(nodeos.Platform()))
	if err := nodeos.AccessExecutable(program); err != nil {
		return "", fmt.Errorf("wecom: %s is not executable; reinstall the plugin or set binDir: %w", program, err)
	}
	return program, nil
}
