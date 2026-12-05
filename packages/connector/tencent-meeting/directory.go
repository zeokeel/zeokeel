// Port of DSH packages/connector/tencent-meeting/src/directory.ts.
//
// Managed tmeet location. DSH defaults to the platform executable that
// `@tencentcloud/tmeet` ships in node_modules; the Go Host has no
// node_modules, so without `binDir` it looks `tmeet` up on PATH (PARITY.md
// deviation 1).

package tencentmeeting

import (
	"fmt"
	"os/exec"
	"path/filepath"

	"github.com/zeokeel/zeokeel/internal/nodeos"
)

// PROGRAM is the name tmeet's guides run it by.
const PROGRAM = "tmeet"

// ExecutableFileName names the executable file a `binDir` holds: `tmeet`, or
// `tmeet.exe` on Windows (platform is a Node `process.platform` value).
func ExecutableFileName(platform string) string {
	if platform == "win32" {
		return PROGRAM + ".exe"
	}
	return PROGRAM
}

// PLATFORM_EXECUTABLES are the platform executables in the package's `dist`,
// named as the package's own launcher maps them; a platform outside it has
// no packaged tmeet.
var PLATFORM_EXECUTABLES = map[string]string{
	"darwin-arm64": "tmeet-macOS-AppleSilicon",
	"darwin-x64":   "tmeet-macOS-Intel",
	"linux-arm64":  "tmeet-Linux-ARM64",
	"linux-x64":    "tmeet-Linux-x86_64",
	"win32-x64":    "tmeet-Windows-x86_64.exe",
}

// lookPath is the PATH lookup (a test seam).
var lookPath = exec.LookPath

// platform is `<process.platform>-<process.arch>` (a test seam).
var platform = func() string { return nodeos.Platform() + "-" + nodeos.Arch() }

func requireExecutable(program, remedy string) error {
	if err := nodeos.AccessExecutable(program); err != nil {
		return fmt.Errorf("tencent-meeting: %s is not executable; %s: %w", program, remedy, err)
	}
	return nil
}

func platformExecutable() (string, error) {
	key := platform()
	if _, ok := PLATFORM_EXECUTABLES[key]; !ok {
		return "", fmt.Errorf("tencent-meeting: @tencentcloud/tmeet has no executable for %s; set binDir", key)
	}
	found, err := lookPath(ExecutableFileName(nodeos.Platform()))
	if err != nil {
		return "", fmt.Errorf("tencent-meeting: %s is not installed; install tmeet on PATH or set binDir: %w", PROGRAM, err)
	}
	return filepath.Abs(found)
}

// ResolveCliExecutable locates the managed executable: `tmeet` (`tmeet.exe`
// on Windows) in binDir when set, otherwise the one on PATH. It returns the
// absolute path of the executable and fails when the platform has no
// packaged executable or the executable is missing or not executable.
func ResolveCliExecutable(binDir string) (string, error) {
	if binDir != "" {
		file := ExecutableFileName(nodeos.Platform())
		executable := filepath.Join(binDir, file)
		if err := requireExecutable(executable, "set binDir to a directory containing an executable "+file); err != nil {
			return "", err
		}
		return executable, nil
	}
	executable, err := platformExecutable()
	if err != nil {
		return "", err
	}
	if err := requireExecutable(executable, "reinstall the plugin or set binDir"); err != nil {
		return "", err
	}
	return executable, nil
}
