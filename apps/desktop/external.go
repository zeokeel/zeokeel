// Port of DSH apps/desktop/src/main.ts (`shell.openExternal` call sites).
//
// External links leave the shell through the operating system's default
// browser. The opener validates the scheme first, so a page cannot use a link
// click to launch a file handler or a script.

package main

import (
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// ErrUnsupportedExternalScheme reports a URL the shell refuses to hand to the
// operating system.
var ErrUnsupportedExternalScheme = errors.New("desktop: unsupported external URL")

// ExecRunner starts an operating-system command; tests replace it.
type ExecRunner func(name string, args ...string) error

// ExternalOpener opens validated URLs in the default browser.
type ExternalOpener struct {
	// Run starts the command. A nil Run uses os/exec and does not wait.
	Run ExecRunner
	// GOOS overrides runtime.GOOS (tests).
	GOOS string
}

// Open hands one URL to the default browser.
//
// Only http and https are accepted; every other scheme fails with
// ErrUnsupportedExternalScheme, matching DSH's scheme check on both the
// window-open handler and the will-navigate handler.
func (o ExternalOpener) Open(rawURL string) error {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnsupportedExternalScheme, err)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if !SupportedExternalSchemes[scheme] || parsed.Host == "" {
		return fmt.Errorf("%w: %q", ErrUnsupportedExternalScheme, scheme)
	}
	command, args := o.command(parsed.String())
	run := o.Run
	if run == nil {
		run = defaultRun
	}
	return run(command, args...)
}

// command is the platform browser handoff (the same three DSH relies on
// through Electron).
func (o ExternalOpener) command(target string) (string, []string) {
	goos := o.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	switch goos {
	case "darwin":
		return "open", []string{target}
	case "windows":
		return "rundll32", []string{"url.dll,FileProtocolHandler", target}
	default:
		return "xdg-open", []string{target}
	}
}

// OpenPath hands a local file or directory to the desktop (DSH's
// `shell.openPath`), which the update flow uses for a manual install: a mounted
// dmg, a downloaded package, or the staging directory a tarball landed in.
//
// Only absolute paths are accepted, so a page-supplied string can never become a
// relative-path lookup; the URL opener's scheme allow-list is deliberately not
// reused here because these targets are ordinary files.
func (o ExternalOpener) OpenPath(path string) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("%w: %q is not absolute", ErrUnsupportedExternalScheme, path)
	}
	command, args := o.pathCommand(path)
	run := o.Run
	if run == nil {
		run = defaultRun
	}
	return run(command, args...)
}

// pathCommand is the platform's "reveal this file" invocation.
func (o ExternalOpener) pathCommand(path string) (string, []string) {
	goos := o.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	switch goos {
	case "darwin":
		return "open", []string{path}
	case "windows":
		return "explorer", []string{path}
	default:
		return "xdg-open", []string{path}
	}
}

// defaultRun starts the command without waiting for it.
func defaultRun(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
