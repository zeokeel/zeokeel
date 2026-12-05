// Port of DSH apps/desktop/src/main.ts (window, menu, tray, single instance,
// deep link, file drop, quit handling) on Wails 3.1.0.
//
// The reference shell owns the Desktop profile: it claims the single-instance
// lock before touching any profile, starts the Host, then builds the window,
// application menu, tray, and quit confirmation. The Go shell does the same,
// with apps/desktop-host as the in-process host and shell.go as the window's
// document origin.
//
// Go deviation (PARITY.md): Wails' WebView has no `will-navigate` or
// `setWindowOpenHandler`, and its context-menu channel carries no `editFlags`,
// so navigation policy and the external-link handoff are tested policy
// functions (navigation.go, external.go), the host's `open-in-app` package
// serves the renderer's open requests, and right-click keeps the WebView's own
// menu (ContextMenuItems is the DSH template model only).

package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	desktophost "github.com/zeokeel/zeokeel/apps/desktop-host"
	sandboxlocal "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-local"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
)

// shellState is everything the window's actions share.
type shellState struct {
	app      *application.App
	window   *application.WebviewWindow
	host     *desktophost.Host
	doc      *Shell
	messages Messages
	opener   ExternalOpener
	quit     *QuitConfirmer
	notice   *BackgroundNotice
	tray     *application.SystemTray
	dataDir  string
	// logDir is the user-visible logs directory (DSH app.getPath('logs')); crash
	// reports live there and the recovery dialog names the path.
	logDir   string
	recovery *FatalRecovery
	schedule *UpdateScheduler

	mu       sync.Mutex
	quitting bool
	shutdown bool
	// trayDegraded reports that the shell runs without a tray: either the
	// session cannot host one (TrayProbe) or the toolkit failed to register it
	// at run time (ErrorHandler). The window then stays the only surface and the
	// tray actions live in the application menu.
	trayDegraded bool
}

// run starts the desktop shell and returns the process exit code.
func run(args []string) int {
	// The sandbox launchers re-execute this binary with a reserved argv[1];
	// serve them before any window or host starts (same seat as apps/cli).
	if code, handled := sandboxHiddenCommand(args); handled {
		return code
	}
	// A second launch routes its arguments to the running instance; the first
	// instance only needs its own launch classified.
	actions, warnings := ClassifyLaunch(args)
	for _, warning := range warnings {
		fmt.Fprintf(os.Stderr, "%s: %v\n", ProductName, warning)
	}
	focusOnStart := false
	for _, action := range actions {
		if action == ActionFocus {
			focusOnStart = true
		}
	}

	state := &shellState{messages: DefaultMessages, opener: ExternalOpener{}}
	state.dataDir = shellDataDir()
	state.logDir = shellLogDir(state.dataDir, runtime.GOOS)
	state.notice = &BackgroundNotice{MarkerPath: filepath.Join(state.dataDir, "background-close-confirmed")}
	state.recovery = state.newFatalRecovery()
	// Reports from earlier runs are pruned before this run adds its own, so the
	// directory keeps the newest CrashReportsRetained files (DSH prunes at
	// startup too).
	if _, err := PruneCrashReports(state.logDir, CrashReportsRetained, func(err error) {
		fmt.Fprintf(os.Stderr, "%s: stale crash report: %v\n", ProductName, err)
	}); err != nil {
		fmt.Fprintf(os.Stderr, "%s: crash report directory: %v\n", ProductName, err)
	}

	// The single-instance lock comes first (DSH `claimDesktopSingleInstance`
	// runs before any profile work): a second launch forwards its arguments to
	// the owner and exits here, without starting a Host, a document server, or a
	// window. `application.New` claims the lock and exits the process when
	// another instance owns it.
	app := application.New(application.Options{
		Name:        ProductName,
		Description: "ZeoKeel desktop",
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: ApplicationID,
			OnSecondInstanceLaunch: func(data application.SecondInstanceData) {
				state.focusPrimaryWindow()
				if actions, warnings := ClassifyLaunch(data.Args); len(warnings) == 0 && len(actions) > 0 {
					fmt.Fprintf(os.Stderr, "%s: forwarded launch focused the window\n", ProductName)
				}
			},
		},
		ErrorHandler: func(err error) {
			// A tray that failed to register is the one toolkit error the shell
			// turns into a capability change; everything else keeps the generic
			// stderr path DSH's crash/handled-error reporting has.
			if state.handleToolkitError(err) {
				return
			}
			fmt.Fprintf(os.Stderr, "%s: %v\n", ProductName, err)
		},
		OnShutdown: func() {
			state.mu.Lock()
			state.shutdown = true
			quit := state.quit
			state.mu.Unlock()
			if quit != nil {
				quit.Dispose()
			}
			state.notice.Dispose()
		},
		ShouldQuit: func() bool {
			state.mu.Lock()
			if state.quitting {
				state.mu.Unlock()
				return true
			}
			quit := state.quit
			state.mu.Unlock()
			if quit == nil {
				return true
			}
			approved, err := quit.Confirm(context.Background())
			if err != nil {
				fmt.Fprintf(os.Stderr, "%s: quit confirmation: %v\n", ProductName, err)
			}
			if approved {
				state.mu.Lock()
				state.quitting = true
				state.mu.Unlock()
			}
			return approved
		},
	})
	state.quit = &QuitConfirmer{
		Inspect: func(ctx context.Context) (desktophost.DesktopQuitInspection, error) {
			if host := state.hostRef(); host != nil {
				return host.InspectQuit(ctx)
			}
			// No Host yet: nothing can be running, and the quit proceeds
			// (DSH's `inspect` is undefined until the Host is ready).
			return desktophost.DesktopQuitInspection{}, ErrNoInspection
		},
		Ask: func(_ context.Context, prompt QuitPrompt) (bool, error) {
			return state.askQuit(prompt), nil
		},
	}

	state.app = app
	// Decide about the tray before anything is built: a session with no display
	// or no D-Bus session bus cannot register an icon, and the shell degrades to
	// "window + application menu" with a diagnostics record instead of starting a
	// tray that will silently never appear (tray.go).
	if probe := ProbeTray(TrayEnvironment{GOOS: runtime.GOOS}); !probe.Supported() {
		state.degradeTray(probe)
	}

	// A Desktop launch inherits only the session manager's environment; the
	// user's login-shell environment supplies PATH for every tool the Host
	// spawns (login_shell_environment.go).
	state.applyLoginShellEnvironment(os.Stderr)

	// The Desktop login (HANDOFF D15 / DSH parent-authentication): the shell
	// generates the credential, holds it in memory, and delivers it once to the
	// owned Host over the private channel. The Host authenticates every
	// forwarded request with it, so no launcher token is printed, stored, or
	// handed to the page.
	credential, err := desktophost.NewDesktopCredential()
	if err != nil {
		state.reportFatal(err, CrashSourceMain)
		return 1
	}
	defer credential.Clear()
	if err := credential.Deliver(); err != nil {
		state.reportFatal(err, CrashSourceMain)
		return 1
	}
	host, err := desktophost.Start(desktophost.Options{
		Stderr:     os.Stderr,
		Credential: credential,
		OnPluginOperation: func(record desktophost.PluginOperationRecord) {
			fmt.Fprintf(os.Stderr, "%s: plugin operation %s\n", ProductName, record)
		},
	})
	if err != nil {
		state.reportFatal(err, CrashSourceMain)
		return 1
	}
	state.mu.Lock()
	state.host = host
	state.mu.Unlock()
	defer func() {
		if err := host.Stop(); err != nil {
			fmt.Fprintf(os.Stderr, "%s: shutdown: %v\n", ProductName, err)
		}
	}()

	cookie := host.DesktopCookie()
	if cookie == "" {
		state.reportFatal(errors.New("desktop: the host accepted no Desktop credential"), CrashSourceMain)
		return 1
	}
	upstream, err := parseLoopbackOrigin(host.Origin())
	if err != nil {
		state.reportFatal(err, CrashSourceMain)
		return 1
	}
	// The DOM automation channel is created before the shell so the document
	// server knows about it from its first request; the window binds to it once
	// it exists (see SetWindow).
	var e2e *uiE2EBridge
	if UIE2EEnabled() {
		e2e = newUIE2EBridge(nil)
	}
	doc, err := NewShell(ShellOptions{
		Upstream: upstream, Cookie: cookie,
		// The window's own capabilities, answered on the shell's origin (see
		// bridge.go). The Host keeps every other authority.
		Bridge: &ShellBridge{PickDirectory: nativeDirectoryPicker(app)},
		// The DOM automation channel exists only in a diagnosing launch.
		E2E: e2e,
	})
	if err != nil {
		state.reportFatal(err, CrashSourceMain)
		return 1
	}
	if err := doc.Start(); err != nil {
		state.reportFatal(err, CrashSourceMain)
		return 1
	}
	state.doc = doc
	if e2e != nil {
		// The bridge runs caller expressions in this window and the page posts
		// the outcome back on the shell origin (see uiautomation.go). The
		// endpoint is announced once, so a runner never has to guess which of the
		// process's loopback ports is the window's origin.
		doc.SetE2EBridge(e2e)
		fmt.Fprintf(os.Stderr, "%s: UI automation endpoint %s%s\n", ProductName, doc.Origin(), UIE2EPath)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = doc.Close(ctx)
	}()

	window := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:      "main",
		Title:     ProductName,
		URL:       doc.URL(),
		Width:     1280,
		Height:    820,
		MinWidth:  520,
		MinHeight: 600,
	})
	state.window = window
	// The automation channel drives this window from now on: bind it
	// unconditionally so the document server always has a live target, and the
	// shell itself decides whether the endpoint is open.
	doc.SetWindow(window)
	// The close handler must be a *hook*: only hooks run before the toolkit's
	// own close listener and can cancel it, which is what "closing hides"
	// needs. Listeners (OnWindowEvent) run afterwards, in goroutines.
	window.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
		state.mu.Lock()
		quitting := state.quitting
		shutdown := state.shutdown
		state.mu.Unlock()
		hides := WindowCloseHides(quitting)
		if !hides && !quitting && state.trayUnavailable() {
			// With no tray there is nothing to bring a hidden window back: the
			// close button quits instead of hiding (window_close.go).
			hides = WindowCloseHidesWithoutTray(runtime.GOOS, quitting)
		}
		if shutdown {
			return
		}
		if !hides {
			if state.trayUnavailable() && !quitting {
				// The window is the only surface left: closing it ends the app.
				// App.Quit runs ShouldQuit, which is where the quit confirmation
				// lives, so this takes the same path as the menu's Quit.
				event.Cancel()
				go state.app.Quit()
				return
			}
			return
		}
		// Closing hides the window, it never quits: the page and the Host keep
		// running (DSH's close handler). The way back is the tray where the
		// session has one, the application menu with a visible window, and a
		// second launch in every case — on a session without a tray that is the
		// only way back, exactly as in DSH, which has no Linux tray at all.
		// Only Windows asks once before the first hide.
		event.Cancel()
		hide := func() { window.Hide() }
		if runtime.GOOS != "windows" {
			hide()
			return
		}
		state.notice.Close(state.messages, hide, func() { window.Show(); window.Focus() })
	})
	window.OnWindowEvent(events.Common.WindowShow, func(*application.WindowEvent) {
		state.attachRecoveryPresenter()
	})
	window.OnWindowEvent(events.Common.WindowFilesDropped, func(event *application.WindowEvent) {
		files, err := NormalizeDropPaths(event.Context().DroppedFiles())
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s: file drop: %v\n", ProductName, err)
			return
		}
		app.Event.Emit(DropEventName, files)
	})

	state.installMenu()
	state.installTray()
	state.startUpdateSchedule()
	if focusOnStart {
		state.focusPrimaryWindow()
	}

	if err := app.Run(); err != nil {
		if state.recovery != nil {
			state.recovery.ClearPresenter()
		}
		state.reportFatal(err, CrashSourceMain)
		return 1
	}
	return 0
}

// installMenu renders the platform menu template into the toolkit menu.
func (s *shellState) installMenu() {
	template := BuildMenu(runtime.GOOS, s.messages, shellMenuState(isDevelopment()))
	if s.trayUnavailable() {
		template = withTrayFallback(template, s.messages)
	}
	menu := s.app.Menu.New()
	for _, item := range template {
		appendMenuItem(menu, item, s.handleAction)
	}
	s.app.Menu.Set(menu)
	// DSH keeps accelerator-only entries invisible (`visible: false`). The GTK
	// toolkit has no hidden menu item — it renders one as a blank row — so their
	// accelerators are bound to the window instead, which is the user-visible
	// effect those entries exist for.
	for _, binding := range HiddenAccelerators(template) {
		s.bindHiddenAccelerator(binding)
	}
}

// bindHiddenAccelerator wires one invisible template entry's accelerator to the
// window, so the shortcut works while the menu stays clean.
func (s *shellState) bindHiddenAccelerator(binding HiddenAccelerator) {
	window := s.window
	if window == nil {
		return
	}
	switch {
	case binding.Role == RoleToggleDevTools:
		window.RegisterKeyBinding(binding.Accelerator, func(application.Window) { window.OpenDevTools() })
	case binding.Role == RoleReload:
		window.RegisterKeyBinding(binding.Accelerator, func(application.Window) { window.Reload() })
	case binding.Action != "":
		act := binding.Action
		window.RegisterKeyBinding(binding.Accelerator, func(application.Window) { s.handleAction(act) })
	}
}

// appendMenuItem converts one model item recursively.
func appendMenuItem(menu *application.Menu, item MenuItem, action func(ShellAction)) {
	switch {
	case item.Separator:
		menu.AddSeparator()
	case item.Hidden:
		// Invisible entries carry an accelerator only (DSH's `visible:false`
		// developer tools alias, `acceleratorWorksWhenHidden`); the toolkit would
		// draw them as blank rows, so installMenu binds the accelerator instead.
	case len(item.Submenu) > 0:
		// A submenu is reached through its title: an unlabelled one is an
		// invisible menu bar entry whose items cannot be clicked. A role that
		// carries the toolkit's own submenu (the Edit menu) therefore falls back
		// to the toolkit's role entry when the template names no title, so a
		// template mistake degrades to a localized menu instead of no menu.
		if item.Label == "" && item.Role != "" {
			if role := wailsRole(item.Role); role != application.NoRole {
				menu.AddRole(role)
				break
			}
		}
		sub := menu.AddSubmenu(item.Label)
		for _, child := range item.Submenu {
			appendMenuItem(sub, child, action)
		}
	case item.Role != "":
		role := wailsRole(item.Role)
		if role == application.NoRole {
			entry := menu.Add(item.Label)
			entry.SetHidden(item.Hidden)
			break
		}
		if item.Accelerator == "" && item.Label == "" {
			// A role without a custom accelerator or label takes the
			// toolkit's own entry, including its localized label.
			menu.AddRole(role)
			break
		}
		// A role that needs DSH's accelerator (macOS "Paste and Match Style" at
		// Shift+Command+V) is built as an item with the role selector: the
		// toolkit's role helper always registers its own accelerator.
		entry := menu.Add(item.Label)
		entry.SetRole(role)
		if item.Accelerator != "" {
			entry.SetAccelerator(item.Accelerator)
		}
		entry.SetHidden(item.Hidden)
	case item.Action != "":
		entry := menu.Add(item.Label)
		entry.SetEnabled(!item.Disabled)
		if item.Accelerator != "" {
			entry.SetAccelerator(item.Accelerator)
		}
		act := item.Action
		entry.OnClick(func(*application.Context) { action(act) })
	}
}

// wailsRole maps one menu role to the toolkit role.
func wailsRole(role MenuRole) application.Role {
	switch role {
	case RoleAbout:
		return application.About
	case RoleQuit:
		return application.Quit
	case RoleEditMenu:
		return application.EditMenu
	case RoleWindowMenu:
		return application.WindowMenu
	case RoleToggleDevTools:
		return application.OpenDevTools
	case RoleReload:
		return application.Reload
	case RoleHide:
		return application.Hide
	case RoleHideOthers:
		return application.HideOthers
	case RoleUnhide:
		return application.UnHide
	case RoleCut:
		return application.Cut
	case RoleCopy:
		return application.Copy
	case RolePaste:
		return application.Paste
	case RoleSelectAll:
		return application.SelectAll
	case RoleUndo:
		return application.Undo
	case RoleRedo:
		return application.Redo
	case RoleDelete:
		return application.Delete
	case RoleMinimize:
		return application.Minimise
	case RoleZoom:
		return application.Zoom
	case RoleFront:
		return application.BringAllToFront
	}
	return application.NoRole
}

// installTray adds the tray icon and its menu.
//
// A session the probe already ruled out gets no tray at all: creating one would
// make the toolkit log a registration failure and leave a menu the user can
// never open. The tray's actions are in the application menu instead
// (withTrayFallback).
func (s *shellState) installTray() {
	if s.trayUnavailable() {
		return
	}
	tray := s.app.SystemTray.New()
	tray.SetIcon(FaviconSVG)
	tray.SetTooltip(ProductName)
	tray.OnClick(func() { s.focusPrimaryWindow() })
	menu := s.app.Menu.New()
	for _, item := range TrayMenu(s.messages) {
		if item.Role != "" {
			menu.AddRole(wailsRole(item.Role))
		} else if item.Separator {
			menu.AddSeparator()
		} else {
			act := item.Action
			menu.Add(item.Label).OnClick(func(*application.Context) { s.handleAction(act) })
		}
	}
	tray.SetMenu(menu)
	s.mu.Lock()
	s.tray = tray
	s.mu.Unlock()
}

// handleAction performs one menu or tray action.
func (s *shellState) handleAction(action ShellAction) {
	switch action {
	case ActionAbout:
		s.showInfo(s.messages.AboutTitle, s.messages.AboutBody)
	case ActionSettings, ActionCliCommand:
		// Settings and the command-line information are renderer surfaces in
		// DSH (the shell sends an IPC command); the Wails shell focuses the
		// window and lets the page own them.
		s.focusPrimaryWindow()
	case ActionClosePage:
		s.focusPrimaryWindow()
	case ActionCheckUpdates:
		go s.runUpdateCheck()
	case ActionRestartHost:
		// The in-process host cannot be restarted without restarting the
		// process; the development entry reports rather than pretending.
		fmt.Fprintf(os.Stderr, "%s: restart the process to restart the host\n", ProductName)
	case ActionFocusWindow:
		s.focusPrimaryWindow()
	}
}

// runUpdateCheck performs the whole update (check, download, verify, install)
// and reports the outcome. The questions use the same native dialog shape as
// the quit confirmation; the flow itself is the tested RunUpdate.
func (s *shellState) runUpdateCheck() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	exePath := shellExecutablePath()
	outcome, err := RunUpdate(ctx, UpdateFlowOptions{
		Messages:     s.messages,
		Update:       UpdateOptions{Current: ProductVersion},
		ExePath:      exePath,
		Open:         s.opener.OpenPath,
		Confirm:      s.confirmUpdate,
		InspectTasks: s.inspectUpdateTasks,
		// An AppImage, a macOS bundle and the Windows installer install
		// themselves once this process exits (update_helper.go).
		Helper: func(step InstallStep) error {
			plan, planErr := PlanUpdateHelper(runtime.GOOS, step.AssetName, step.AssetPath, exePath)
			if planErr != nil {
				// Nothing staged: the in-process installer handles this format.
				return ExecuteInstall(ctx, step, InstallExecution{Open: s.opener.OpenPath})
			}
			if err := RunUpdateHelper(plan, step.AssetPath, filepath.Dir(step.AssetPath)); err != nil {
				return err
			}
			// The helper waits for this PID: quit so it can start.
			s.quitting = true
			s.app.Quit()
			return nil
		},
	})
	if err != nil {
		if isUpdateSourceGap(err) && outcome.Check.ReleaseURL != "" {
			// A release the shell cannot install here: open its page instead of
			// leaving the user with an error and no next step.
			if openErr := s.opener.Open(outcome.Check.ReleaseURL); openErr != nil {
				fmt.Fprintf(os.Stderr, "%s: open release page: %v\n", ProductName, openErr)
			}
			s.showInfo(s.messages.UpdateTitle, err.Error()+"\n\n"+outcome.Check.ReleaseURL)
			return
		}
		s.showError(s.messages.UpdateFailedTitle, s.messages.UpdateFailedBody+"\n\n"+err.Error())
		return
	}
	switch {
	case !outcome.Check.Available:
		s.showInfo(s.messages.UpdateTitle, s.messages.UpdateCurrent+"\n"+
			FillUpdateTemplate(s.messages.UpdateCurrentDetail, "version", outcome.Check.Current))
	case outcome.Installed:
		s.showInfo(s.messages.UpdateTitle, outcome.Note)
	case outcome.Manual:
		s.showInfo(s.messages.UpdateTitle, outcome.Note)
	case outcome.Deferred && outcome.Downloaded:
		s.showInfo(s.messages.UpdateTitle, outcome.Note)
	}
}

// confirmUpdate asks one update question with the native question dialog.
func (s *shellState) confirmUpdate(_ context.Context, prompt UpdatePrompt) bool {
	answer := make(chan bool, 1)
	dialog := s.app.Dialog.Question().SetTitle(prompt.Title).SetMessage(prompt.Body)
	dialog.AddButton(prompt.ConfirmLabel).SetAsDefault().OnClick(func() {
		select {
		case answer <- true:
		default:
		}
	})
	dialog.AddButton(prompt.CancelLabel).SetAsCancel().OnClick(func() {
		select {
		case answer <- false:
		default:
		}
	})
	dialog.Show()
	select {
	case confirmed := <-answer:
		return confirmed
	case <-time.After(5 * time.Minute):
		// A question left unanswered for five minutes is treated as "later".
		return false
	}
}

// inspectUpdateTasks reports what installing now would interrupt, through the
// same Host inspection the quit confirmation uses (desktop-host/update-tasks.go
// is the shared counting rule).
func (s *shellState) inspectUpdateTasks(ctx context.Context) (UpdateTaskReport, error) {
	if s.host == nil {
		return UpdateTaskReport{}, nil
	}
	inspection, err := s.host.InspectQuit(ctx)
	if err != nil {
		return UpdateTaskReport{}, err
	}
	return UpdateTaskReport{Active: inspection.ActiveTasks, Scheduled: inspection.ScheduledTasks}, nil
}

// shellExecutablePath is the running executable (replace strategy target).
func shellExecutablePath() string {
	path, err := os.Executable()
	if err != nil {
		return ""
	}
	return path
}

// showInfo raises one informational dialog with the acknowledge button.
func (s *shellState) showInfo(title, message string) {
	dialog := s.app.Dialog.Info().SetTitle(title).SetMessage(message)
	dialog.AddButton(s.messages.UpdateAcknowledge)
	dialog.Show()
}

// showError raises one error dialog with the acknowledge button.
func (s *shellState) showError(title, message string) {
	dialog := s.app.Dialog.Error().SetTitle(title).SetMessage(message)
	dialog.AddButton(s.messages.UpdateAcknowledge)
	dialog.Show()
}

// focusPrimaryWindow restores, shows, and focuses the window.
func (s *shellState) focusPrimaryWindow() {
	if s.window == nil {
		return
	}
	s.window.Show()
	s.window.Restore()
	s.window.Focus()
}

// hostRef reads the Host safely (it is assigned after the single-instance lock).
func (s *shellState) hostRef() *desktophost.Host {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.host
}

// shellDataDir is the shell's own data directory (DSH uses Electron userData).
// shellLogDir resolves the user-visible logs directory for this platform.
func shellLogDir(shellDataDir, goos string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	return CrashLogDir(shellDataDir, home, goos)
}

func shellDataDir() string {
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		base = filepath.Join(homepaths.ResolveDshHome("", homepaths.Env(os.LookupEnv)), "desktop")
	}
	return filepath.Join(base, ProductName)
}

// isDevelopment reports an unpackaged launch.
func isDevelopment() bool {
	return os.Getenv("ZEOKEEL_DESKTOP_DEV") == "1"
}

// newFatalRecovery builds the crash-report and recovery pipeline for this run.
//
// The presenter is attached once the toolkit exists; before that a fatal
// failure still writes its report and prints the bounded diagnostic.
func (s *shellState) newFatalRecovery() *FatalRecovery {
	return &FatalRecovery{
		Messages:    s.messages,
		WriteReport: s.writeCrashReport,
		Exit: func() {
			s.mu.Lock()
			s.quitting = true
			s.mu.Unlock()
		},
		Reveal: func(path string) error { return s.opener.OpenPath(path) },
		Notify: func(format string, args ...any) {
			fmt.Fprintf(os.Stderr, "%s: "+format+"\n", append([]any{ProductName}, args...)...)
		},
	}
}

// attachRecoveryPresenter makes the recovery dialog available.
//
// It is attached when the main window is shown (the toolkit is running by
// then) and cleared when `App.Run` returns, so a failure that happens before
// the toolkit exists only writes its report and exits instead of waiting on a
// dialog that cannot appear.
func (s *shellState) attachRecoveryPresenter() {
	if s.recovery == nil {
		return
	}
	s.recovery.SetPresenter(s.askRecovery)
}

// reportFatal writes the crash report for one fatal failure, prints the same
// bounded diagnostic DSH sends to the crash reporter, and (when the toolkit
// exists) offers the recovery dialog.
func (s *shellState) reportFatal(err error, source CrashReportSource) {
	fmt.Fprintf(os.Stderr, "%s: %s\n\n%s\n", ProductName, err.Error(), desktophost.FormatFatalDiagnostic(err))
	if s.recovery == nil {
		return
	}
	s.recovery.Report(fatalDiagnostic(err), source)
}

// writeCrashReport persists one crash report under the shell's logs directory.
func (s *shellState) writeCrashReport(diagnostic string, source CrashReportSource) (string, error) {
	input := CrashReportInput{
		Source:          source,
		Phase:           s.crashPhase(),
		Diagnostic:      diagnostic,
		RendererConsole: nil,
		PID:             os.Getpid(),
		App:             DefaultCrashReportApp(""),
		Time:            time.Now(),
	}
	return WriteCrashReport(s.logDir, input)
}

// crashPhase reports whether the Host had reached ready when the failure
// surfaced.
func (s *shellState) crashPhase() CrashReportPhase {
	if s.host != nil {
		return CrashPhaseRunning
	}
	return CrashPhaseStartup
}

// askRecovery shows the recovery dialog and reports the chosen action.
func (s *shellState) askRecovery(prompt RecoveryPrompt) RecoveryAction {
	if s.app == nil {
		return RecoveryExit
	}
	answer := make(chan RecoveryAction, 1)
	dialog := s.app.Dialog.Error().SetTitle(prompt.Title).SetMessage(prompt.Message + "\n\n" + prompt.Detail)
	for _, button := range prompt.Buttons {
		action := button.Action
		entry := dialog.AddButton(button.Label)
		if action == RecoveryGetReport {
			entry.SetAsDefault()
		}
		entry.OnClick(func() {
			select {
			case answer <- action:
			default:
			}
		})
	}
	dialog.Show()
	select {
	case action := <-answer:
		return action
	case <-time.After(10 * time.Minute):
		return RecoveryExit
	}
}

// startUpdateSchedule wires the shared update-check deadline to the window's
// focus event and runs the first automatic check.
//
// The automatic path is silent: DSH publishes the update state to the page,
// where a status indicator owns the passive surface; ZeoKeel has no such
// surface (the shell has no preload bridge), so an automatic check only
// records what it found and the menu entry performs the dialog flow.
func (s *shellState) startUpdateSchedule() {
	config, err := ResolveUpdateScheduleConfig(os.Getenv)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", ProductName, err)
		return
	}
	if config.Disabled {
		// Privacy opt-out: no timer, no focus trigger, no startup check. The
		// manual "Check for Updates…" entry owns its own request.
		fmt.Fprintf(os.Stderr, "%s: automatic update checks are disabled\n", ProductName)
		return
	}
	schedule := NewUpdateScheduler(config, func(bool) error { return s.checkForUpdateQuietly() })
	schedule.OnError = func(err error) {
		fmt.Fprintf(os.Stderr, "%s: update check: %v\n", ProductName, err)
	}
	s.mu.Lock()
	s.schedule = schedule
	s.mu.Unlock()
	if s.window != nil {
		s.window.OnWindowEvent(events.Common.WindowFocus, func(*application.WindowEvent) {
			_, _ = schedule.Run(false, false)
		})
	}
	// DSH runs the first automatic check at startup; it is due immediately.
	go func() {
		if _, err := schedule.Run(false, false); err != nil {
			fmt.Fprintf(os.Stderr, "%s: update check: %v\n", ProductName, err)
		}
	}()
}

// checkForUpdateQuietly is one automatic check: no prompt, no download.
func (s *shellState) checkForUpdateQuietly() error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	check, err := CheckForUpdate(ctx, UpdateOptions{Current: ProductVersion})
	if err != nil {
		return err
	}
	if check.Available {
		fmt.Fprintf(os.Stderr, "%s: update available: %s (use Check for Updates…)%s\n",
			ProductName, check.Latest, "")
	}
	return nil
}

// askQuit shows the native quit confirmation and reports approval.
//
// Wails' message dialog is fire-and-forget; the buttons close over a buffered
// channel so the answer still arrives synchronously to the quit path.
func (s *shellState) askQuit(prompt QuitPrompt) bool {
	answer := make(chan bool, 1)
	// DSH's box: the product name is the title, "Quit <product>?" the heading,
	// and the inspection result explains why quitting interrupts work.
	detail := PromptText(prompt, s.messages)
	message := s.messages.QuitTitle
	if detail != "" {
		message += "\n\n" + detail
	}
	dialog := s.app.Dialog.Warning().
		SetTitle(s.messages.AboutProduct).
		SetMessage(message)
	dialog.AddButton(s.messages.Quit).SetAsDefault().OnClick(func() {
		select {
		case answer <- true:
		default:
		}
	})
	dialog.AddButton(s.messages.Cancel).SetAsCancel().OnClick(func() {
		select {
		case answer <- false:
		default:
		}
	})
	dialog.Show()
	select {
	case approved := <-answer:
		return approved
	case <-time.After(2 * time.Minute):
		// A dialog left open for two minutes is treated as "do not quit".
		return false
	}
}

// sandboxHiddenCommand serves the reserved sandbox runner argv shapes.
func sandboxHiddenCommand(args []string) (int, bool) {
	if code, handled := sandboxlocal.HiddenCommand(args, os.Stdout, os.Stderr); handled {
		return code, true
	}
	// The Linux user-systemd scope bootstrap (see apps/cli run and
	// packages/subprocess/subprocess-local).
	return subprocesslocal.ScopeBootstrapHiddenCommand(args, os.Stderr)
}

// parseLoopbackOrigin parses the host origin the shell forwards to.
func parseLoopbackOrigin(raw string) (*url.URL, error) {
	return url.Parse(raw)
}
