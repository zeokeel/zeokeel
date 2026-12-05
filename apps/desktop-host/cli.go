// Port of DSH apps/desktop-host/src/cli.ts.
//
// Public dsh commands using the immutable runtime carried by the Desktop
// installation. DSH passes `manageDesktopProfile: true` plus Desktop's bundled
// pnpm (Electron run-as-node) so plugin management operates on the Desktop
// profile; ZeoKeel has no package manager and only source plugins, so the
// desktop-installed command is the ordinary CLI (HANDOFF D6) and needs no
// runtime path.

package desktophost

import (
	"io"
	"os"
	"path/filepath"

	cli "github.com/zeokeel/zeokeel/apps/cli"
)

// RunDesktopCLI runs the ordinary CLI the Desktop installation ships.
//
// The caller owns signals and exit; profile plugins own their process
// lifetime, exactly as the reference command does.
func RunDesktopCLI(args []string, stdout, stderr io.Writer, signals <-chan os.Signal) int {
	return cli.Run(args, stdout, stderr, signals)
}

// RuntimeArchivePath reports the archive containing a packaged runtime
// (DSH `runtimeArchivePath`): the parent directory when it is `app.asar`.
// Packaged ZeoKeel installs carry no asar archive, so this is "" for every
// directory; the function stays for the packaging step's parity checks.
func RuntimeArchivePath(runtimeDir string) string {
	parent := filepath.Dir(runtimeDir)
	if filepath.Base(parent) == "app.asar" {
		return parent
	}
	return ""
}
