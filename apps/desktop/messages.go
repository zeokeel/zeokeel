// Port of DSH apps/desktop/src/locale.ts (message catalog) for the strings the
// native shell renders.
//
// DSH ships a full locale catalog (1614 lines, English + zh-CN + system
// resolution). ZeoKeel renders native chrome in English with the ZeoKeel
// product name (HANDOFF D15); the renderer keeps the DSH package's own locale
// files, which the brand overlay does not touch. Adding more locales here is a
// pure data change.

package main

// Messages are the shell's user-facing strings.
type Messages struct {
	// Application is the application-menu label on non-macOS platforms.
	Application string
	// AboutMenu, SettingsMenu, and CheckUpdatesMenu are application-menu
	// entries.
	AboutMenu        string
	SettingsMenu     string
	CheckUpdatesMenu string
	// CliCommandMenu opens the desktop-installed CLI information.
	CliCommandMenu string
	// ReloadPageMenu and RestartAppHostMenu exist only in development builds.
	ReloadPageMenu     string
	RestartAppHostMenu string
	// ToggleDevToolsMenu is the developer-tools entry.
	ToggleDevToolsMenu string
	// HideApplication, HideOtherApplications, and ShowAllApplications are the
	// macOS application-hide commands.
	HideApplication       string
	HideOtherApplications string
	ShowAllApplications   string
	// QuitApplication (macOS), ExitApplication (Windows), and Quit are the
	// quit entries.
	QuitApplication string
	ExitApplication string
	Quit            string
	Cancel          string
	// QuitTitle and the three explanations are the quit confirmation.
	QuitTitle                   string
	QuitActiveTasks             string
	QuitScheduledTasks          string
	QuitActiveAndScheduledTasks string
	// FileMenu and ClosePage are the macOS File menu.
	FileMenu  string
	ClosePage string
	// Edit is the menu-bar title of the Edit menu (Electron's localized
	// `editMenu` role label; DSH never labels the item itself). Without it the
	// submenu has no visible title in the menu bar.
	Edit string
	// OpenApplication and QuitApplicationTray are the tray entries.
	OpenApplication     string
	QuitApplicationTray string
	// BackgroundNoticeBody and BackgroundNoticeConfirm are the one-time
	// "closing hides the window in the tray" confirmation.
	BackgroundNoticeBody    string
	BackgroundNoticeConfirm string
	// UpdateAvailableTitle and UpdateAvailableBody describe a newer release.
	UpdateAvailableTitle string
	UpdateAvailableBody  string
	UpdateAcknowledge    string
	// UpdateFailedTitle reports a failed or refused update check.
	UpdateFailedTitle string
	UpdateFailedBody  string
	// The update flow's strings keep DSH's wording and its `{version}` /
	// `{asset}` placeholders (update-coordinator.ts).
	UpdateTitle             string
	UpdateAvailableLine     string
	UpdateDetail            string
	UpdateAssetLine         string
	UpdateCurrent           string
	UpdateCurrentDetail     string
	UpdateDownload          string
	UpdateLater             string
	UpdateLaterNote         string
	UpdateReadyLine         string
	UpdateReadyDetail       string
	UpdateInstall           string
	UpdateRestartNote       string
	UpdateActiveTasks       string
	UpdateActiveTasksDetail string
	UpdateStopTasks         string
	// AboutTitle and AboutBody are the About box; AboutProduct is the product
	// name DSH uses as the dialog title and the about menu label.
	AboutTitle   string
	AboutBody    string
	AboutProduct string
	// SubstitutionsMenu and SpeechMenu are the macOS Edit menu's last two
	// submenus (DSH macEditMenu).
	SubstitutionsMenu string
	SpeechMenu        string
	// The fatal recovery dialog (fatal-recovery.ts).
	StartupFailed          string
	FatalSummary           string
	StartupAddressInUse    string
	DiagnosticTruncated    string
	ReportWrittenTo        string
	GetDiagnosticReport    string
	ReportPending          string
	ReportUnavailable      string
	ReportShareHint        string
	ReportRevealFailed     string
	StartupReinstallAdvice string
}

// DefaultMessages is the English catalog DSH's default locale resolves to.
var DefaultMessages = Messages{
	Application:                 "Application",
	AboutMenu:                   "About " + ProductName,
	SettingsMenu:                "Settings…",
	CheckUpdatesMenu:            "Check for Updates…",
	CliCommandMenu:              "Command-Line Tool…",
	ReloadPageMenu:              "Reload Page",
	RestartAppHostMenu:          "Restart Application Host",
	ToggleDevToolsMenu:          "Toggle Developer Tools",
	HideApplication:             "Hide " + ProductName,
	HideOtherApplications:       "Hide Others",
	ShowAllApplications:         "Show All",
	QuitApplication:             "Quit " + ProductName,
	ExitApplication:             "Exit",
	Quit:                        "Quit",
	Cancel:                      "Cancel",
	QuitTitle:                   "Quit " + ProductName + "?",
	QuitActiveTasks:             "Running tasks will be interrupted.",
	QuitScheduledTasks:          "Scheduled tasks will not run while the app is closed.",
	QuitActiveAndScheduledTasks: "Running tasks will be interrupted, and scheduled tasks will not run while the app is closed.",
	FileMenu:                    "File",
	ClosePage:                   "Close Page",
	Edit:                        "Edit",
	OpenApplication:             "Open " + ProductName,
	QuitApplicationTray:         "Quit " + ProductName,
	BackgroundNoticeBody:        "Running tasks will continue. You can reopen the window from the system tray.",
	BackgroundNoticeConfirm:     "Confirm",
	UpdateAvailableTitle:        ProductName + " Update",
	UpdateAvailableBody:         "A newer version is available.",
	UpdateAcknowledge:           "OK",
	UpdateFailedTitle:           ProductName + " Update",
	UpdateFailedBody:            "The update check failed.",
	// DSH apps/desktop/src/locale.ts (update-* keys); the product name replaces
	// DSH's in the dialog title only (HANDOFF D15).
	UpdateTitle:             ProductName + " Update",
	UpdateAvailableLine:     "New version available: {version}",
	UpdateDetail:            "Once the download is complete, you can install the update and restart the app.",
	UpdateAssetLine:         "Download: {asset}",
	UpdateCurrent:           "You’re up to date!",
	UpdateCurrentDetail:     "Current version: {version}",
	UpdateDownload:          "Download update",
	UpdateLater:             "Later",
	UpdateLaterNote:         "The update is downloaded but not installed:",
	UpdateReadyLine:         "Version {version} is ready to install",
	UpdateReadyDetail:       "ZeoKeel applies the update in place; start it again when installation finishes (the shell cannot relaunch itself).",
	UpdateInstall:           "Install update",
	UpdateRestartNote:       "The update is installed. Restart ZeoKeel to start the new version.",
	UpdateActiveTasks:       "Tasks are still in progress",
	UpdateActiveTasksDetail: "Updating stops the tasks that are running. Continue?",
	UpdateStopTasks:         "Stop tasks and update",
	AboutProduct:            ProductName,
	SubstitutionsMenu:       "Substitutions",
	SpeechMenu:              "Speech",
	StartupFailed:           ProductName + " is unavailable",
	FatalSummary:            "The application could not start or stopped unexpectedly.",
	StartupAddressInUse:     "Another " + ProductName + " instance (such as zeokeel web or the desktop app) is running. They cannot start at the same time. Quit the other running " + ProductName + " instance, then restart.",
	DiagnosticTruncated:     "… Error details shortened.",
	ReportWrittenTo:         "Diagnostic report: {path}",
	GetDiagnosticReport:     "Get diagnostic report",
	ReportPending:           "The diagnostic report is still being saved. Choose Get diagnostic report to check again.",
	ReportUnavailable:       "The diagnostic report could not be saved. You can provide a screenshot of this dialog when requesting support.",
	ReportShareHint:         "The report location has been opened. Attach the selected file to your support ticket.",
	ReportRevealFailed:      "The report location could not be opened. Use the path below to find the file.",
	StartupReinstallAdvice:  "If application files are missing or damaged, close the application and reinstall it. Your tasks are stored separately.",
	AboutTitle:              "About " + ProductName,
	AboutBody: ProductName + " " + ProductVersion + "\n\n" +
		"A desktop shell for DeepSeek Harness, rebuilt in Go.\n" +
		"DeepSeek Harness is MIT licensed; see the THIRD_PARTY notices.",
}
