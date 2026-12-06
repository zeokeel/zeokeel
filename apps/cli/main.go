// Command zeokeel is the Go counterpart of DSH apps/cli (the `dsh` bin):
// `zeokeel <profile>` boots a profile the way DSH apps/cli/src/profile-boot.ts
// runProfile does, prints the web login URL when the composition serves one,
// and runs until SIGINT/SIGTERM. The launcher's own flags (`--profile`,
// `--patch`, `--dump-config`, …) are resolved by ParseArgs; everything after
// them belongs to the booted app.
//
// Go deviations (PARITY.md): rows without a Go implementation are skipped and
// listed at startup.

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/frontend"
	"github.com/zeokeel/zeokeel/internal/browsermcp"
	"github.com/zeokeel/zeokeel/internal/registry"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/packages/boot/cmdline"
	webapp "github.com/zeokeel/zeokeel/packages/bundle/web-app"
	environment "github.com/zeokeel/zeokeel/packages/experimental/environment"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
	sandboxlocal "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-local"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
	httpproxy "github.com/zeokeel/zeokeel/packages/util/http-proxy"
	launchenvironment "github.com/zeokeel/zeokeel/packages/util/launch-environment"
	"github.com/zeokeel/zeokeel/third_party/include"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// Name is the diagnostic prefix (DSH `dsh`).
const Name = "zeokeel"

// Version is the release `-V`/`--version` prints: the DSH release this build
// targets, exactly what DSH's getDshRuntimeVersion() reports from the app-boot
// package it reads.
const Version = appboot.DshRuntimeVersion

// DefaultProfile is the profile a bare `zeokeel web` boots.
const DefaultProfile = "web"

// profileRootFilename is the root config filename inside a profile directory.
const profileRootFilename = "cordis.yml"

// Lookup resolves a Loader row name through the compile-time registry.
func Lookup(name string) (registry.Factory, bool) { return registry.Lookup(name) }

// hasClientHalf reports whether the embedded build ships a browser half for
// a package (the collector embeds exactly the `dsh.client` packages).
func hasClientHalf(name string) bool {
	_, err := fs.Stat(frontend.FS, path.Join("dist/packages", name, "package.json"))
	return err == nil
}

// osProcess is the fail-loud process of a real run: stderr plus process exit.
type osProcess struct{ stderr io.Writer }

func (p osProcess) Stderr() io.Writer { return p.stderr }
func (p osProcess) Exit(code int)     { os.Exit(code) }

// WebOptions are the process facts a web session starts from.
type WebOptions struct {
	// Args are the arguments after `web` (launcher flags are already split).
	Args []string
	// Home overrides the Harness home (default: ZEOKEEL_HOME, then ~/.zeokeel).
	Home string
	// Cwd overrides the invoking directory (default: the process directory).
	Cwd string
	// Stderr receives diagnostics; nil discards them.
	Stderr io.Writer
	// LookupEnv reads the environment; nil uses os.LookupEnv.
	LookupEnv func(string) (string, bool)
	// Snapshot overrides this run's launch-environment snapshot; nil loads the
	// `$ZEOKEEL_HOME`/`.env` layers.
	Snapshot launchenvironment.LaunchEnvironmentSnapshot
	// FailLoud overrides the fatal-failure process; nil uses the real process.
	FailLoud appboot.FailLoudProcess
}

// ProfileOptions are the facts a profile boot starts from.
type ProfileOptions struct {
	// Profile is the profile name to boot (default: "web").
	Profile string
	// FromDefaultProfile replaces the profile with a shipped template first.
	FromDefaultProfile string
	// Patches are `--patch` overlay files, in argv order.
	Patches []string
	// Args are the arguments after the launcher's own flags, verbatim.
	Args []string
	// Home overrides the Harness home.
	Home string
	// Cwd overrides the invoking directory.
	Cwd string
	// Stderr receives diagnostics; nil discards them.
	Stderr io.Writer
	// LookupEnv reads the environment; nil uses os.LookupEnv.
	LookupEnv func(string) (string, bool)
	// Snapshot overrides this run's launch-environment snapshot.
	Snapshot launchenvironment.LaunchEnvironmentSnapshot
	// FailLoud overrides the fatal-failure process.
	FailLoud appboot.FailLoudProcess
	// PackageManager is the installed carrier's bundled package manager
	// (DSH `RunCliOptions.packageManager`); this build runs no package
	// operations (HANDOFF §7 D6), so it is carried, not used.
	PackageManager *appboot.ProfilePnpmInvocation
}

// WebSession is a booted profile.
type WebSession struct {
	App     *appboot.App
	Profile *appboot.Profile
	Startup *webapp.WebStartup
	// Snapshot is the launch environment every plugin resolved through.
	Snapshot launchenvironment.LaunchEnvironmentSnapshot
	// Patches are the composed patch layers the root Include applies.
	Patches []include.PatchOptions
	Info    webserver.LaunchInfo
	// exits carries the tree's `appExit` requests (DSH wires appExit to the
	// launcher's shutdown controller).
	exits chan int
	// requestedExit is the first appExit code, kept even when the boot fails
	// afterwards. A terminal command line (help, version, a rejected argument)
	// exits before the tree is complete, so the audit that follows must not
	// turn that exit into "startup failed".
	requestedExit atomic.Int64
	once          sync.Once
	err           error
	// disposeProxy releases the outbound proxy installation (DSH disposeProxy).
	disposeProxy func()
	// failLoud is the installed fatal-failure guard.
	failLoud *appboot.FailLoud
}

// ExitRequests delivers the exit codes the tree requested through `appExit`.
func (s *WebSession) ExitRequests() <-chan int { return s.exits }

// RequestedExit reports an appExit code the tree asked for before the boot
// finished, which is how a terminal command line (help, version, a rejected
// argument) ends without the composition being complete.
func (s *WebSession) RequestedExit() (int, bool) {
	code := s.requestedExit.Load()
	return int(code), code != noExitRequested
}

// noExitRequested is the requestedExit sentinel; a real request is >= -1 by
// convention, and launchers only ever send 0 or a positive code.
const noExitRequested int64 = -1 << 62

// Dispose disposes the whole tree and the proxy installation once.
func (s *WebSession) Dispose() error {
	s.once.Do(func() {
		if s.failLoud != nil {
			s.failLoud.Uninstall()
		}
		if s.disposeProxy != nil {
			s.disposeProxy()
		}
		if s.App != nil {
			s.err = s.App.Dispose()
		}
	})
	return s.err
}

// userAgentProfile renders a profile name as an RFC 9110 User-Agent product
// version: bytes outside `tchar`, and `%`, are percent-encoded. DSH encodes with
// `encodeURIComponent` and then escapes `(` and `)`, the two characters it
// leaves outside `tchar`.
func userAgentProfile(name string) string {
	var b strings.Builder
	for index := 0; index < len(name); index++ {
		c := name[index]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
			b.WriteByte(c)
		case strings.IndexByte("-_.!~*'", c) >= 0:
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// stderrExporter prints warnings and errors; the Loader's per-row
// `Cannot find package` warnings are folded into the unresolved-rows note.
// The kernel logs from several goroutines at once, and a caller's writer (a
// test's strings.Builder, a buffered file) need not be safe for concurrent
// use, so the exporter serializes its writes.
type stderrExporter struct {
	mu sync.Mutex
	w  io.Writer
}

func (e *stderrExporter) LogLevel() cordis.LogLevel { return cordis.LogWarn }
func (e *stderrExporter) Export(record cordis.LogRecord) {
	if record.Level > cordis.LogWarn {
		return
	}
	if record.Name == "loader" && strings.HasPrefix(record.Message, "Cannot find package ") {
		return
	}
	level := "warn"
	if record.Level == cordis.LogError {
		level = "error"
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	fmt.Fprintf(e.w, "%s [%s] %s: %s\n", Name, level, record.Name, record.Message)
}

// StartWeb boots the web profile: DSH's default profile, with its own flag
// family parsed before the boot.
func StartWeb(options WebOptions) (*WebSession, error) {
	patchFiles, args, err := splitLauncherArgs(options.Args)
	if err != nil {
		return nil, err
	}
	session, err := StartProfile(ProfileOptions{
		Profile:   DefaultProfile,
		Patches:   patchFiles,
		Args:      args,
		Home:      options.Home,
		Cwd:       options.Cwd,
		Stderr:    options.Stderr,
		LookupEnv: options.LookupEnv,
		Snapshot:  options.Snapshot,
		FailLoud:  options.FailLoud,
	})
	if err != nil {
		return nil, err
	}
	return session, nil
}

// StartProfile boots the named profile and starts whatever listener the
// composition provides. It loads the layered `.env` environment, installs the
// outbound proxy, arms the fail-loud guard, and mounts every patch layer over
// the profile's empty root config before the tree mounts.
func StartProfile(options ProfileOptions) (session *WebSession, err error) {
	stderr := options.Stderr
	if stderr == nil {
		stderr = io.Discard
	}
	lookupEnv := options.LookupEnv
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	profileName := options.Profile
	if profileName == "" {
		profileName = DefaultProfile
	}
	cwd := options.Cwd
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	home := options.Home
	if home == "" {
		home = homepaths.ResolveDshHome("", homepaths.Env(lookupEnv))
	}
	// Model providers see which profile sent a request (DSH sets the same name
	// before the first plugin mounts).
	_ = os.Setenv("DSH_USER_AGENT_SUFFIX", "dsh-profile/"+userAgentProfile(profileName))
	session = &WebSession{exits: make(chan int, 1)}
	// Fail loud first: a panic anywhere in the remaining start (environment
	// layers, proxy install, composition, tree mount) becomes one labelled line
	// and exit 1, after the tree gets a bounded chance to dispose.
	proc := options.FailLoud
	if proc == nil {
		proc = osProcess{stderr: stderr}
	}
	var apps appHolder
	session.failLoud = appboot.InstallFailLoud(Name, proc, func() { apps.dispose() })
	defer func() {
		value := recover()
		if value == nil {
			return
		}
		// Fail loud owns the exit; the error keeps a library caller informed
		// when the process is not the launcher's.
		session.failLoud.LoadFailure(panicValue(value))
		session, err = nil, fmt.Errorf("%s: %s", Name, appboot.FailLoudLoadLabel)
	}()
	// Before the first plugin mounts and before anything can issue a request:
	// resolve the proxy from the launcher's snapshot — not the live process
	// environment — so a proxy declared in a `.env` layer works.
	snapshot := options.Snapshot
	if snapshot == nil {
		loaded, loadErr := appboot.LoadLayeredEnv(Name, cwd, home, func(line string) { io.WriteString(stderr, line) })
		if loadErr != nil {
			return nil, loadErr
		}
		snapshot = loaded
	}
	session.Snapshot = snapshot
	disposeProxy := httpproxy.InstallProxyFromEnvironment(
		func(name string) (string, bool) {
			entry, ok := snapshot.Get(name)
			return entry.Value, ok
		},
		func(message string) { fmt.Fprintf(stderr, "%s: %s\n", Name, message) },
		httpproxy.DispatcherOptions{},
	)
	session.disposeProxy = disposeProxy
	profile, err := prepareProfile(profileName, home, options.FromDefaultProfile, true, stderr)
	if err != nil {
		session.Dispose()
		return nil, err
	}
	overlays := make([]string, len(options.Patches))
	for i, file := range options.Patches {
		if overlays[i], err = filepath.Abs(file); err != nil {
			session.Dispose()
			return nil, err
		}
	}
	if hasWebBundle(profile) {
		// DSH lets the web bundle's own startup row parse its flags; this build
		// validates them before the tree mounts and prints the same texts.
		startup, startupErr := webapp.ParseWebStartup(options.Args)
		if startupErr != nil {
			session.Dispose()
			return nil, startupErr
		}
		session.Startup = startup
	}
	started := bundleNames(profile)
	var telemetry *string
	// HANDOFF D15: the non-home DSH_* switch is renamed; the DSH-named
	// variable is no longer read.
	if v, ok := lookupEnv("ZEOKEEL_TELEMETRY_DISABLED"); ok {
		telemetry = &v
	}
	profileContext := &appboot.ProfileContext{
		Name: profileName, Dir: profile.Dir, PatchPath: profile.PatchPath, InstallAnchor: appboot.NoInstallationAnchor,
		Cwd: cwd, Home: home, StartedBundles: started, OverlayPaths: overlays, TelemetryDisabledEnv: telemetry,
		PackageManager: options.PackageManager,
		Options:        appboot.ProfileOptions{},
	}
	patches, err := appboot.ReadProfilePatches(Name, profileContext, profile)
	if err != nil {
		session.Dispose()
		return nil, err
	}
	ready := newAppReady()
	root := cordis.Root()
	root.LoggerService().Exporter(&stderrExporter{w: stderr})
	env := loader.DefaultEnv()
	// Every launch-time value comes from the same immutable snapshot, so a
	// value a `.env` layer supplied reaches the plugins that read the Loader
	// environment.
	env.LookupEnv = appboot.LoaderEnvLookup(func(name string) (string, bool) {
		entry, ok := snapshot.Get(name)
		return entry.Value, ok
	})
	app, err := appboot.Boot(Name, filepath.Join(profile.Dir, profileRootFilename), appboot.BootOptions{
		Patches: patches,
		Lookup:  Lookup,
		Home:    home,
		Env:     &env,
		Root:    &root,
		Warn:    func(text string) { io.WriteString(stderr, text) },
		Prepare: func(ctx cordis.Context) error {
			if _, err := ctx.Provide(appboot.ProfileContextKey, profileContext); err != nil {
				return err
			}
			// DSH provides the launch snapshot before any config-tree entry
			// mounts.
			if _, err := ctx.Provide(launchenvironment.LaunchEnvironmentKey, snapshot); err != nil {
				return err
			}
			// DSH mounts `PluginPackages` here: display metadata, compatibility
			// admission and the package inventory resolve through this service.
			packages := appboot.NewPluginPackages(profile.Dir, profileContext.Options)
			if err := packages.SelectProfileBundles(profile); err != nil {
				return err
			}
			// The profile's package table: DSH computes it here and installs it
			// as the runtime resolution; this build consults the same table
			// directly (app-boot PARITY.md).
			resolution, err := appboot.CreateRuntimeResolution(appboot.RuntimeResolutionOptions{
				InstallAnchor: profileContext.InstallAnchor, Profile: profile, Home: home,
				Options: profileContext.Options,
			})
			if err != nil {
				return err
			}
			io.WriteString(stderr, appboot.ReportBundlePluginWarnings(Name, resolution))
			packages.UseResolution(resolution)
			if _, err := ctx.Provide(appboot.PluginPackagesKey, packages); err != nil {
				return err
			}
			// The launcher owns the process streams, so a stdio app's
			// lifetime binding (ExitOnStdinEnd, used by the acp and sdk
			// profiles) sees the real stdin. DSH's internals start with
			// `stdin: process.stdin`; installing it here keeps the two hosts
			// equivalent.
			cmdline.SetInternals(cmdline.DefaultInternals())
			session.requestedExit.Store(noExitRequested)
			return cmdline.ProvideCmdline(ctx, cmdline.CmdlineHost{Args: options.Args, Exit: func(code int) {
				session.requestedExit.CompareAndSwap(noExitRequested, int64(code))
				select {
				case session.exits <- code:
				default:
				}
			}, Ready: ready})
		},
	})
	if err != nil {
		// A terminal command line exits while the tree is still mounting: the
		// appExit request is the outcome, and the incomplete composition is a
		// consequence of it, not a failure.
		if code, ok := session.RequestedExit(); ok {
			session.Dispose()
			return nil, &TerminalExitError{Code: code}
		}
		session.Dispose()
		return nil, err
	}
	apps.set(app)
	session.App = app
	session.Profile = profile
	session.Patches = patches
	// DSH profile-boot commits readiness once boot() returned an active tree.
	if _, ok := app.Ctx.Get(loader.ServiceKey); ok {
		ready.commit()
	}
	// A composition that serves the browser UI provides the web server; any
	// other profile (headless, sdk, acp) runs without a listener.
	if _, ok := app.Ctx.Get(webserver.Key); ok {
		info, err := webserver.Launch(app.Ctx)
		if err != nil {
			session.Dispose()
			return nil, fmt.Errorf("%s: %w", Name, err)
		}
		session.Info = info
	}
	io.WriteString(stderr, appboot.UnresolvedDiagnostic(Name, app.Unresolved(), hasClientHalf))
	return session, nil
}

// splitLauncherArgs removes the launcher's own `--patch <file>` overlays from
// the app arguments. ParseArgs already does this for the command line; this
// keeps the library entry point (desktop host, tests) usable with raw flags.
func splitLauncherArgs(args []string) (patches, rest []string, err error) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if value, ok := strings.CutPrefix(arg, "--patch="); ok {
			patches = append(patches, value)
			continue
		}
		if arg == "--patch" {
			if i+1 >= len(args) {
				return nil, nil, errors.New("error: option '--patch <path>' argument missing")
			}
			patches = append(patches, args[i+1])
			i++
			continue
		}
		rest = append(rest, arg)
	}
	return patches, rest, nil
}

// launchedThroughSsh reports an SSH session, where the bind URL belongs to
// the remote host and no local browser can open it.
func launchedThroughSsh(lookupEnv func(string) (string, bool)) bool {
	for _, name := range []string{"SSH_CONNECTION", "SSH_CLIENT", "SSH_TTY"} {
		if v, ok := lookupEnv(name); ok && v != "" {
			return true
		}
	}
	return false
}

// openBrowser hands url to the operating system's default browser.
func openBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	cmd.Stdout, cmd.Stderr = nil, nil
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// Run executes one invocation and returns the process exit code. A panic in any
// launcher path is reported as one labelled line and exit 1 (the fail-loud
// contract) instead of escaping as a Go panic dump.
func Run(args []string, stdout, stderr io.Writer, signals <-chan os.Signal) (code int) {
	return RunWithOptions(args, stdout, stderr, signals, RunOptions{})
}

// RunOptions are installation-owned runtime options (DSH `RunCliOptions`): a
// packaged launcher supplies them instead of letting the launcher read the
// environment.
type RunOptions struct {
	// PackageManager is the bundled package manager executable the installed
	// carrier owns (DSH `RunCliOptions.packageManager`).
	PackageManager *appboot.ProfilePnpmInvocation
	// ManageDesktopProfile permits plugin commands for Desktop's existing
	// profile; reserved for its installed carrier (DSH
	// `RunCliOptions.manageDesktopProfile`).
	ManageDesktopProfile bool
}

// RunWithOptions executes one invocation with installation-owned options and
// returns the process exit code.
func RunWithOptions(args []string, stdout, stderr io.Writer, signals <-chan os.Signal, options RunOptions) (code int) {
	guard := appboot.InstallFailLoud(Name, osProcess{stderr: stderr}, nil)
	defer func() {
		value := recover()
		if value == nil {
			return
		}
		guard.UncaughtException(panicValue(value))
		code = 1
	}()
	return run(args, stdout, stderr, signals, options)
}

// environmentDaemonCommand is the reserved argv[1] that runs the execution
// environment daemon (DSH starts its `daemon.js` the same way, through `node`).
const environmentDaemonCommand = "__environment-daemon"

// run dispatches one invocation after Run installed the fail-loud guard.
func run(args []string, stdout, stderr io.Writer, signals <-chan os.Signal, options RunOptions) int {
	// Reserved argv[1] values run the sandbox runners DSH ships as separate
	// executables (`landlock-run`, the windows-acl runner.js); see
	// packages/sandbox/sandbox-local HiddenCommand and PARITY.md.
	if code, handled := sandboxlocal.HiddenCommand(args, stdout, stderr); handled {
		return code
	}
	// The Linux user-systemd scope bootstrap the subprocess provider launches
	// (`systemd-run --user --scope … -- <this exe> __subprocess-scope-bootstrap
	// <request.json> -- <argv>`); see packages/subprocess/subprocess-local.
	if code, handled := subprocesslocal.ScopeBootstrapHiddenCommand(args, stderr); handled {
		return code
	}
	// The built-in browser MCP server the experimental browser providers fall
	// back to when no Node-packaged upstream server is available
	// (`<this exe> __browser-mcp --dialect …`); see internal/browsermcp.
	if code, handled := browsermcp.HiddenCommand(args, os.Stdin, stdout, stderr); handled {
		return code
	}
	// The execution-environment daemon a provider starts over its transport
	// (`… __environment-daemon serve --stdio …`); DSH ships it as `node
	// daemon.js`, the port as ./apps/environment-daemon (itself wrapped into the
	// self-extracting artifact). See packages/experimental/environment.
	if len(args) > 0 && args[0] == environmentDaemonCommand {
		return environment.RunDaemonEntry(context.Background(), args[1:], os.Stdin, os.Stdout, stderr)
	}
	invocation := ParseArgs(args, ArgsOptions{Version: Version, Stdout: stdout, Stderr: stderr})
	home := ResolveHome(os.LookupEnv)
	switch invocation.Mode {
	case ModeExit:
		return invocation.ExitCode
	case ModeDumpConfig:
		return runDumpConfig(invocation.Profile, invocation.DefaultOnly, invocation.Patches,
			invocation.FromDefaultProfile, home, stdout, stderr)
	case ModeDumpConfigSchema:
		return runDumpConfigSchema(invocation.Profile, invocation.Patches,
			invocation.FromDefaultProfile, home, stdout, stderr)
	case ModePlugin:
		return runPluginCommand(invocation.Profile, home, options.PackageManager, invocation.Args, stdout, stderr)
	}
	return runProfile(invocation, home, options.PackageManager, stdout, stderr, signals)
}

// runProfile boots the invocation's profile, prints the login URL the
// composition serves, opens the browser unless the app declined or the run is
// remote, and waits for a signal or the tree's own exit request.
// TerminalExitError reports an appExit code the tree requested before its boot
// completed: help, version, or a rejected command line.
type TerminalExitError struct {
	// Code is the exit code the app asked for.
	Code int
}

// Error implements error.
func (e *TerminalExitError) Error() string {
	return fmt.Sprintf("%s: the app ended the invocation with exit %d", Name, e.Code)
}

// ExitCode is the process exit code to return.
func (e *TerminalExitError) ExitCode() int { return e.Code }

func runProfile(invocation Invocation, home string, packageManager *appboot.ProfilePnpmInvocation, stdout, stderr io.Writer, signals <-chan os.Signal) int {
	session, err := StartProfile(ProfileOptions{
		Profile:            invocation.Profile,
		FromDefaultProfile: invocation.FromDefaultProfile,
		Patches:            invocation.Patches,
		Args:               invocation.Args,
		Stderr:             stderr,
		PackageManager:     packageManager,
	})
	if errors.Is(err, webapp.ErrHelp) {
		io.WriteString(stdout, webapp.WebHelp)
		return 0
	}
	// Help, version, and a rejected command line end the invocation before any
	// app service is published. commander already wrote the text; the profile's
	// required-plugin audit must not turn that into "startup failed".
	if code, ok := cmdline.TerminalExitCode(err); ok {
		return code
	}
	var terminal *TerminalExitError
	if errors.As(err, &terminal) {
		return terminal.Code
	}
	if err != nil {
		var startup *appboot.StartupError
		if errors.As(err, &startup) {
			// A startup audit failure saves a private report under the Harness
			// home and prints its path after the concise message.
			if reportErr := reportStartupFailure(startup, startupDiagnosticContext{
				Home: home, Version: Version, Profile: invocation.Profile,
			}, func(text string) error {
				_, writeErr := io.WriteString(stderr, text)
				return writeErr
			}, time.Now()); reportErr != nil {
				// The report body is already on stderr; say why the file the
				// message just named is not there.
				fmt.Fprintf(stderr, "%s: could not save the diagnostics report: %v\n", Name, reportErr)
			}
			return 1
		}
		fmt.Fprintln(stderr, err.Error())
		return 1
	}
	if session.Info.LoginURL != "" {
		fmt.Fprintf(stdout, "%s %s: %s\n", Name, invocation.Profile, session.Info.LoginURL)
	}
	if session.Startup != nil && session.Startup.OpenBrowser && !launchedThroughSsh(os.LookupEnv) {
		if err := openBrowser(session.Info.LoginURL); err != nil {
			fmt.Fprintf(stderr, "%s %s: could not open a browser (%v); open the URL above manually\n",
				Name, invocation.Profile, err)
		}
	}
	code := 0
	select {
	case sig := <-signals:
		// SIGTERM is a supervisor's ordinary stop request; SIGINT is a user interrupt.
		if sig == os.Interrupt {
			code = 130
		}
	case code = <-session.ExitRequests():
	}
	if err := session.Dispose(); err != nil {
		fmt.Fprintf(stderr, "%s: shutdown: %v\n", Name, err)
		if code == 0 {
			code = 1
		}
	}
	return code
}

// appHolder carries the booted tree to the fail-loud release hook, which runs on
// its own goroutine while the boot path may still be unwinding.
type appHolder struct {
	mu  sync.Mutex
	app *appboot.App
}

// set publishes the booted tree.
func (h *appHolder) set(app *appboot.App) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.app = app
}

// dispose disposes the published tree once, if any.
func (h *appHolder) dispose() {
	h.mu.Lock()
	app := h.app
	h.app = nil
	h.mu.Unlock()
	if app != nil {
		_ = app.Dispose()
	}
}

// hasWebBundle reports whether the profile composes the browser bundle, the
// only surface with a `web` flag family and a login URL.
func hasWebBundle(profile *appboot.Profile) bool {
	for _, layer := range profile.Layers {
		if layer.PackageName == "@deepseek-ai/dsh-web-app" {
			return true
		}
	}
	return false
}

// panicValue renders a recovered panic for the fail-loud line.
func panicValue(value any) any {
	if err, ok := value.(error); ok {
		return err.Error()
	}
	return value
}
