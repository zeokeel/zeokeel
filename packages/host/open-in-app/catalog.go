// Port of DSH packages/host/open-in-app/src/catalog.ts.
//
// The open-in-app application catalog: a compile-time table of launchable
// applications, each declaring per-platform launcher sources tried in order.

package openinapp

// PathToken is the launch-args token carrying the workspace directory.
const PathToken = "{path}"

// Launch kinds.
const (
	LaunchArgv      = "argv"
	LaunchShellOpen = "shell-open"
)

// OpenInAppLaunch is how a resolved application takes the workspace
// directory: `argv` spawns the launcher detached with the directory
// substituted into (or appended to) its argv; `shell-open` hands the
// directory to the OS shell's open verb.
type OpenInAppLaunch struct {
	Kind        string
	Command     string
	Args        []string
	Env         map[string]string
	WindowsHide *bool
}

// Locator kinds.
const (
	LocatorFixed         = "fixed"
	LocatorApp           = "app"
	LocatorXcode         = "xcode"
	LocatorCLI           = "cli"
	LocatorFile          = "file"
	LocatorScan          = "scan"
	LocatorAppPaths      = "app-paths"
	LocatorInstallRecord = "install-record"
	LocatorGitHubDesktop = "github-desktop"
	LocatorDesktop       = "desktop"
)

// OpenInAppLocator is how one platform derives a verified launcher (a
// flattened union keyed by Kind; see the DSH catalog for each kind's fields).
type OpenInAppLocator struct {
	Kind string
	// fixed
	Launch   *OpenInAppLaunch
	IconPath string
	// app
	FsNames []string
	// cli
	Name            string
	RequiresDesktop bool
	// file
	Candidates []string
	// scan, github-desktop
	Root       string
	NamePrefix string
	// scan, install-record ("" means the record's DisplayIcon executable)
	RelativeLauncher string
	// app-paths
	Exe string
	// install-record
	DisplayNamePrefix string
	// desktop
	DesktopID string
	// cli, file, scan, app-paths, install-record, desktop
	Args []string
}

// OpenInAppPlatformSpec is one platform's launcher sources and, on Linux, its
// icon-owning desktop entry.
type OpenInAppPlatformSpec struct {
	Locators  []OpenInAppLocator
	DesktopID string
}

// OpenInAppApp is one launchable application and the platforms that can
// offer it (keys: darwin, win32, linux).
type OpenInAppApp struct {
	ID        string
	Platforms map[string]*OpenInAppPlatformSpec
}

func macApp(fsNames ...string) *OpenInAppPlatformSpec {
	return &OpenInAppPlatformSpec{Locators: []OpenInAppLocator{{Kind: LocatorApp, FsNames: fsNames}}}
}

func spec(locators ...OpenInAppLocator) *OpenInAppPlatformSpec {
	return &OpenInAppPlatformSpec{Locators: locators}
}

func desktopSpec(desktopID string, locators ...OpenInAppLocator) *OpenInAppPlatformSpec {
	return &OpenInAppPlatformSpec{Locators: locators, DesktopID: desktopID}
}

func cli(name string, args ...string) OpenInAppLocator {
	return OpenInAppLocator{Kind: LocatorCLI, Name: name, Args: nonNil(args)}
}

func desktopCli(name string, args ...string) OpenInAppLocator {
	return OpenInAppLocator{Kind: LocatorCLI, Name: name, Args: nonNil(args), RequiresDesktop: true}
}

func file(candidates []string, args ...string) OpenInAppLocator {
	return OpenInAppLocator{Kind: LocatorFile, Candidates: candidates, Args: nonNil(args)}
}

func appPaths(exe string, args ...string) OpenInAppLocator {
	return OpenInAppLocator{Kind: LocatorAppPaths, Exe: exe, Args: nonNil(args)}
}

func installRecord(displayNamePrefix, relativeLauncher string, args ...string) OpenInAppLocator {
	return OpenInAppLocator{Kind: LocatorInstallRecord, DisplayNamePrefix: displayNamePrefix, RelativeLauncher: relativeLauncher, Args: nonNil(args)}
}

func desktop(desktopID string, args ...string) OpenInAppLocator {
	return OpenInAppLocator{Kind: LocatorDesktop, DesktopID: desktopID, Args: nonNil(args)}
}

func nonNil(args []string) []string {
	if args == nil {
		return []string{}
	}
	return args
}

// jetBrains is one JetBrains product entry.
func jetBrains(id, productName, cliName, winExe string, macNames ...string) OpenInAppApp {
	return OpenInAppApp{ID: id, Platforms: map[string]*OpenInAppPlatformSpec{
		"darwin": macApp(macNames...),
		"win32": spec(
			OpenInAppLocator{Kind: LocatorScan, Root: "${ProgramFiles}/JetBrains", NamePrefix: productName, RelativeLauncher: "bin/" + winExe, Args: []string{}},
			installRecord(productName, "bin/"+winExe),
		),
		"linux": spec(cli(cliName), file([]string{"~/.local/share/JetBrains/Toolbox/scripts/" + cliName})),
	}}
}

// OpenInAppCatalog is the launch catalog in menu order: file managers,
// editors and IDEs, Git GUIs, terminals.
var OpenInAppCatalog = []OpenInAppApp{
	{ID: "finder", Platforms: map[string]*OpenInAppPlatformSpec{
		"darwin": spec(OpenInAppLocator{Kind: LocatorFixed, Launch: &OpenInAppLaunch{Kind: LaunchShellOpen}, IconPath: "/System/Library/CoreServices/Finder.app"}),
	}},
	{ID: "explorer", Platforms: map[string]*OpenInAppPlatformSpec{
		"win32": spec(OpenInAppLocator{Kind: LocatorFixed, Launch: &OpenInAppLaunch{Kind: LaunchShellOpen}, IconPath: "${SystemRoot}/explorer.exe"}),
	}},
	{ID: "filemanager", Platforms: map[string]*OpenInAppPlatformSpec{"linux": spec(desktopCli("xdg-open"))}},
	{ID: "cursor", Platforms: map[string]*OpenInAppPlatformSpec{
		"darwin": macApp("Cursor.app"),
		"win32":  spec(appPaths("Cursor.exe"), installRecord("Cursor", ""), file([]string{"${LOCALAPPDATA}/Programs/cursor/Cursor.exe"})),
		"linux":  spec(cli("cursor")),
	}},
	{ID: "vscode", Platforms: map[string]*OpenInAppPlatformSpec{
		"darwin": macApp("Visual Studio Code.app"),
		"win32": spec(appPaths("Code.exe"), installRecord("Microsoft Visual Studio Code", "Code.exe"), file([]string{
			"${LOCALAPPDATA}/Programs/Microsoft VS Code/Code.exe",
			"${ProgramFiles}/Microsoft VS Code/Code.exe",
		})),
		"linux": desktopSpec("code", cli("code")),
	}},
	{ID: "vscodeinsiders", Platforms: map[string]*OpenInAppPlatformSpec{
		"darwin": macApp("Visual Studio Code - Insiders.app"),
		"win32": spec(appPaths("Code - Insiders.exe"), installRecord("Microsoft Visual Studio Code Insiders", "Code - Insiders.exe"),
			file([]string{"${LOCALAPPDATA}/Programs/Microsoft VS Code Insiders/Code - Insiders.exe"})),
		"linux": desktopSpec("code-insiders", cli("code-insiders")),
	}},
	{ID: "windsurf", Platforms: map[string]*OpenInAppPlatformSpec{
		"darwin": macApp("Windsurf.app"),
		"win32":  spec(appPaths("Windsurf.exe"), installRecord("Windsurf", ""), file([]string{"${LOCALAPPDATA}/Programs/Windsurf/Windsurf.exe"})),
		"linux":  spec(cli("windsurf")),
	}},
	{ID: "zed", Platforms: map[string]*OpenInAppPlatformSpec{
		"darwin": macApp("Zed.app", "Zed Preview.app"),
		"linux":  desktopSpec("dev.zed.Zed", cli("zed"), desktop("dev.zed.Zed")),
	}},
	{ID: "sublimetext", Platforms: map[string]*OpenInAppPlatformSpec{
		"darwin": macApp("Sublime Text.app"),
		"win32":  spec(appPaths("sublime_text.exe"), installRecord("Sublime Text", ""), file([]string{"${ProgramFiles}/Sublime Text/sublime_text.exe"})),
		"linux":  desktopSpec("sublime_text", cli("subl")),
	}},
	{ID: "xcode", Platforms: map[string]*OpenInAppPlatformSpec{"darwin": spec(OpenInAppLocator{Kind: LocatorXcode})}},
	{ID: "androidstudio", Platforms: map[string]*OpenInAppPlatformSpec{
		"darwin": macApp("Android Studio.app"),
		"win32":  spec(installRecord("Android Studio", "bin/studio64.exe"), file([]string{"${ProgramFiles}/Android/Android Studio/bin/studio64.exe"})),
		"linux": spec(cli("studio"), file([]string{
			"~/.local/share/JetBrains/Toolbox/scripts/studio",
			"/opt/android-studio/bin/studio.sh",
		})),
	}},
	jetBrains("intellij", "IntelliJ IDEA", "idea", "idea64.exe", "IntelliJ IDEA.app", "IntelliJ IDEA Ultimate.app", "IntelliJ IDEA CE.app"),
	jetBrains("pycharm", "PyCharm", "pycharm", "pycharm64.exe", "PyCharm.app", "PyCharm Professional.app", "PyCharm CE.app", "PyCharm Community.app"),
	jetBrains("webstorm", "WebStorm", "webstorm", "webstorm64.exe", "WebStorm.app"),
	jetBrains("phpstorm", "PhpStorm", "phpstorm", "phpstorm64.exe", "PhpStorm.app"),
	jetBrains("goland", "GoLand", "goland", "goland64.exe", "GoLand.app"),
	jetBrains("rider", "Rider", "rider", "rider64.exe", "Rider.app", "JetBrains Rider.app"),
	jetBrains("rustrover", "RustRover", "rustrover", "rustrover64.exe", "RustRover.app"),
	{ID: "fork", Platforms: map[string]*OpenInAppPlatformSpec{
		"darwin": macApp("Fork.app"),
		"win32":  spec(installRecord("Fork", ""), file([]string{"${LOCALAPPDATA}/Fork/Fork.exe"})),
	}},
	{ID: "sourcetree", Platforms: map[string]*OpenInAppPlatformSpec{"darwin": macApp("Sourcetree.app")}},
	{ID: "github", Platforms: map[string]*OpenInAppPlatformSpec{
		"darwin": macApp("GitHub Desktop.app"),
		"win32":  spec(OpenInAppLocator{Kind: LocatorGitHubDesktop, Root: "${LOCALAPPDATA}/GitHubDesktop"}),
	}},
	{ID: "tower", Platforms: map[string]*OpenInAppPlatformSpec{"darwin": macApp("Tower.app")}},
	{ID: "gitkraken", Platforms: map[string]*OpenInAppPlatformSpec{"darwin": macApp("GitKraken.app")}},
	{ID: "smartgit", Platforms: map[string]*OpenInAppPlatformSpec{"darwin": macApp("SmartGit.app")}},
	{ID: "sublimemerge", Platforms: map[string]*OpenInAppPlatformSpec{
		"darwin": macApp("Sublime Merge.app"),
		"win32":  spec(appPaths("sublime_merge.exe"), installRecord("Sublime Merge", ""), file([]string{"${ProgramFiles}/Sublime Merge/sublime_merge.exe"})),
		"linux":  desktopSpec("sublime_merge", cli("smerge")),
	}},
	{ID: "ghostty", Platforms: map[string]*OpenInAppPlatformSpec{
		"darwin": macApp("Ghostty.app"),
		"linux": desktopSpec("com.mitchellh.ghostty",
			cli("ghostty", "--working-directory="+PathToken),
			desktop("com.mitchellh.ghostty", "--working-directory="+PathToken)),
	}},
	{ID: "warp", Platforms: map[string]*OpenInAppPlatformSpec{"darwin": macApp("Warp.app")}},
	{ID: "iterm", Platforms: map[string]*OpenInAppPlatformSpec{"darwin": macApp("iTerm.app")}},
	{ID: "kitty", Platforms: map[string]*OpenInAppPlatformSpec{
		"darwin": macApp("kitty.app"),
		"linux":  desktopSpec("kitty", cli("kitty", "--directory"), desktop("kitty", "--directory")),
	}},
	{ID: "terminal", Platforms: map[string]*OpenInAppPlatformSpec{
		"darwin": spec(OpenInAppLocator{Kind: LocatorFixed, Launch: &OpenInAppLaunch{Kind: LaunchArgv, Command: "open", Args: []string{"-a", "Terminal"}}, IconPath: "/System/Applications/Utilities/Terminal.app"}),
	}},
	{ID: "windowsterminal", Platforms: map[string]*OpenInAppPlatformSpec{"win32": spec(cli("wt", "-d"))}},
	{ID: "gitbash", Platforms: map[string]*OpenInAppPlatformSpec{
		// Git for Windows registers as "Git version <x.y.z>"; the bare "Git"
		// prefix would also match "GitHub Desktop".
		"win32": spec(
			installRecord("Git version", "git-bash.exe", "--cd="+PathToken),
			file([]string{"${ProgramFiles}/Git/git-bash.exe"}, "--cd="+PathToken),
		),
	}},
	{ID: "gnometerminal", Platforms: map[string]*OpenInAppPlatformSpec{
		"linux": desktopSpec("org.gnome.Terminal",
			cli("gnome-terminal", "--working-directory="+PathToken),
			desktop("org.gnome.Terminal", "--working-directory="+PathToken)),
	}},
	{ID: "konsole", Platforms: map[string]*OpenInAppPlatformSpec{
		"linux": desktopSpec("org.kde.konsole", cli("konsole", "--workdir"), desktop("org.kde.konsole", "--workdir")),
	}},
}

// catalogEntry finds one catalog entry by id.
func catalogEntry(id string) (OpenInAppApp, bool) {
	for _, app := range OpenInAppCatalog {
		if app.ID == id {
			return app, true
		}
	}
	return OpenInAppApp{}, false
}
