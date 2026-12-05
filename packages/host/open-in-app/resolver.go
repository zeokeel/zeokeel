// Port of DSH packages/host/open-in-app/src/resolver.ts and internals.ts.
//
// Platform resolution for the open-in-app catalog: each entry's locator
// chain resolves to a verified OpenInAppResolvedLaunch — a launcher this host
// actually holds — and one resolution pass yields the map the routes serve
// and launch from. PATH names resolve in-process through the subprocess
// capability; the remaining host commands (`xcode-select`, `reg.exe`) run
// through native-command (argv, never a shell).

package openinapp

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	nativecommand "github.com/zeokeel/zeokeel/packages/util/native-command"
)

// Icon source kinds.
const (
	IconAppBundle  = "app-bundle"
	IconExecutable = "executable"
)

// OpenInAppIconSource is where this host holds one resolved application's
// icon pixels.
type OpenInAppIconSource struct {
	Kind string
	Path string
}

// OpenInAppResolvedLaunch is one entry's verified launchers and icon source
// on this host.
type OpenInAppResolvedLaunch struct {
	Launch         OpenInAppLaunch
	FallbackLaunch *OpenInAppLaunch
	// Icon is absent on Linux (the icon route follows the spec's desktop
	// entry instead) and for launchers with no artwork of their own.
	Icon *OpenInAppIconSource
}

// LaunchOptions are one detached launch's watch window and adapter-specific
// process options.
type LaunchOptions struct {
	WatchMs     int
	Env         map[string]string
	WindowsHide *bool
}

// OpenInAppLauncher is one detached GUI launch: spawn, then watch the window
// for early failure.
type OpenInAppLauncher func(command string, args []string, options LaunchOptions) error

// OpenInAppLaunchOutcome is how one launch attempt ended; `missing` marks a
// stale resolution (ENOENT).
type OpenInAppLaunchOutcome string

// Launch outcomes.
const (
	OutcomeLaunched OpenInAppLaunchOutcome = "launched"
	OutcomeMissing  OpenInAppLaunchOutcome = "missing"
	OutcomeFailed   OpenInAppLaunchOutcome = "failed"
)

// LaunchError is a launcher failure carrying Node's error code (`ENOENT` for
// a missing executable).
type LaunchError struct {
	Code    string
	Message string
	Cause   error
}

func (e *LaunchError) Error() string { return e.Message }
func (e *LaunchError) Unwrap() error { return e.Cause }

// scrubbedLaunchEnv is the credential-scrubbed parent environment without an
// inherited ELECTRON_RUN_AS_NODE (case-insensitive), overlaid with extra.
var scrubbedLaunchEnv func(extra map[string]string) []string

// LaunchDetachedApp launches one application adapter detached from this
// process: a credential-scrubbed environment plus the adapter's explicit
// entries, no stdio, and a process that outlives the host. It fails on a
// spawn failure and on a nonzero exit inside the watch window; a child still
// running when the window closes counts as launched and is never killed.
func LaunchDetachedApp(command string, args []string, options LaunchOptions) error {
	cmd := exec.Command(command, args...)
	cmd.Env = scrubbedLaunchEnv(options.Env)
	configureDetached(cmd, options.WindowsHide)
	if err := cmd.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
			return &LaunchError{Code: "ENOENT", Message: "spawn " + command + " ENOENT", Cause: err}
		}
		return &LaunchError{Message: err.Error(), Cause: err}
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	select {
	case <-time.After(time.Duration(options.WatchMs) * time.Millisecond):
		// Still running: counted launched; the goroutine keeps reaping it.
		return nil
	case err := <-exited:
		if err == nil {
			return nil
		}
		code, signal := "null", "null"
		if cmd.ProcessState != nil {
			if exit := cmd.ProcessState.ExitCode(); exit >= 0 {
				code = strconv.Itoa(exit)
			} else if name := signalName(cmd.ProcessState); name != "" {
				signal = name
			}
		}
		return &LaunchError{Message: "launcher exited with code " + code + ", signal " + signal, Cause: err}
	}
}

// OpenInAppInternals are injectable platform facts for deterministic tests.
type OpenInAppInternals struct {
	// Platform is a Node `process.platform` name; empty means the host.
	Platform string
	// SSH is the SSH launch fact from the inherited process layer; nil means
	// false.
	SSH *bool
	// ApplicationRoots replace `/Applications` and `~/Applications`.
	ApplicationRoots []string
	// Env is the environment for `${VAR}`/`%VAR%` expansion; nil means the
	// process environment.
	Env map[string]string
	// Home replaces a leading `~/` in candidates.
	Home   string
	Run    nativecommand.NativeCommandRunner
	Launch OpenInAppLauncher
	// ResolveExecutable is the in-process PATH-name resolution; ok=false when
	// the name is not on PATH. Required (the subprocess capability provides it).
	ResolveExecutable func(name string) (string, bool)
}

// Internals is the package-level test seam merged over the plugin's facts
// (DSH internals.ts `internals.catalog`).
var Internals struct {
	Catalog OpenInAppInternals
}

// mergeInternals overlays the non-zero fields of override on base (DSH
// `{ ...base, ...internals.catalog }`).
func mergeInternals(base, override OpenInAppInternals) OpenInAppInternals {
	if override.Platform != "" {
		base.Platform = override.Platform
	}
	if override.SSH != nil {
		base.SSH = override.SSH
	}
	if override.ApplicationRoots != nil {
		base.ApplicationRoots = override.ApplicationRoots
	}
	if override.Env != nil {
		base.Env = override.Env
	}
	if override.Home != "" {
		base.Home = override.Home
	}
	if override.Run != nil {
		base.Run = override.Run
	}
	if override.Launch != nil {
		base.Launch = override.Launch
	}
	if override.ResolveExecutable != nil {
		base.ResolveExecutable = override.ResolveExecutable
	}
	return base
}

// ResolvedInternals are the platform facts after the one explicit defaulting
// step at each public entry.
type ResolvedInternals struct {
	Platform          string
	SSH               bool
	ApplicationRoots  []string
	Env               map[string]string
	Home              string
	Run               nativecommand.NativeCommandRunner
	Launch            OpenInAppLauncher
	ResolveExecutable func(name string) (string, bool)
}

func hostPlatform() string {
	if runtime.GOOS == "windows" {
		return "win32"
	}
	return runtime.GOOS
}

func processEnv() map[string]string {
	env := map[string]string{}
	for _, entry := range os.Environ() {
		if key, value, ok := strings.Cut(entry, "="); ok {
			env[key] = value
		}
	}
	return env
}

// ResolveInternals resolves the injectable facts against the running host.
// ResolveExecutable has no host default, so a caller that omits it fails.
func ResolveInternals(internals OpenInAppInternals) (ResolvedInternals, error) {
	home := internals.Home
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if internals.ResolveExecutable == nil {
		return ResolvedInternals{}, errors.New("open-in-app: internals.resolveExecutable is required (the subprocess capability provides it)")
	}
	resolved := ResolvedInternals{
		Platform: internals.Platform, SSH: internals.SSH != nil && *internals.SSH, ApplicationRoots: internals.ApplicationRoots,
		Env: internals.Env, Home: home, Run: internals.Run, Launch: internals.Launch,
		ResolveExecutable: internals.ResolveExecutable,
	}
	if resolved.Platform == "" {
		resolved.Platform = hostPlatform()
	}
	if resolved.ApplicationRoots == nil {
		resolved.ApplicationRoots = []string{"/Applications", filepath.Join(home, "Applications")}
	}
	if resolved.Env == nil {
		resolved.Env = processEnv()
	}
	if resolved.Run == nil {
		resolved.Run = nativecommand.RunNativeCommand
	}
	if resolved.Launch == nil {
		resolved.Launch = LaunchDetachedApp
	}
	return resolved, nil
}

// output runs one bounded host command: stdout on exit 0; ok=false on any
// failure (spawn, nonzero exit, timeout).
func output(command string, args []string, timeoutMs int, internals ResolvedInternals) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()
	result, err := internals.Run(ctx, command, args, nativecommand.WindowHidden)
	if err != nil {
		return "", false
	}
	return result.Stdout, true
}

func isDirectory(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

var (
	candidateVar = regexp.MustCompile(`\$\{([^}]+)\}`)
	registryVar  = regexp.MustCompile(`%([^%]+)%`)
)

func expandVars(pattern *regexp.Regexp, template string, env map[string]string) (string, bool) {
	unset := false
	expanded := pattern.ReplaceAllStringFunc(template, func(token string) string {
		name := pattern.FindStringSubmatch(token)[1]
		value, ok := env[name]
		if !ok {
			unset = true
			return token
		}
		return value
	})
	return expanded, !unset
}

// ExpandCandidate expands `${VAR}` references and a leading `~/`; ok=false
// when a variable is unset.
func ExpandCandidate(template string, internals ResolvedInternals) (string, bool) {
	expanded, ok := expandVars(candidateVar, template, internals.Env)
	if !ok {
		return "", false
	}
	if strings.HasPrefix(expanded, "~/") {
		return filepath.Join(internals.Home, expanded[2:]), true
	}
	return expanded, true
}

func expandRegistryValue(value string, internals ResolvedInternals) (string, bool) {
	return expandVars(registryVar, value, internals.Env)
}

type windowsInstallRecord struct {
	displayName     string
	installLocation *string
	displayIcon     *string
}

// WindowsRegistryView is the Windows registry facts shared by one
// resolution pass.
type WindowsRegistryView struct {
	// AppPaths maps the lower-cased registered executable name to its
	// `App Paths` default value.
	AppPaths       map[string]string
	installRecords []windowsInstallRecord
}

var appPathsRoots = []string{
	`HKCU\Software\Microsoft\Windows\CurrentVersion\App Paths`,
	`HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths`,
}

var uninstallRoots = []string{
	`HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall`,
	`HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`,
	`HKLM\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall`,
}

var (
	registryLine   = regexp.MustCompile(`^\s+(.*?)\s+(REG_SZ|REG_EXPAND_SZ)\s+(.*)$`)
	defaultMarker  = regexp.MustCompile(`^\(.*\)$`)
	lineSplit      = regexp.MustCompile(`\r?\n`)
	surroundQuotes = regexp.MustCompile(`^"|"$`)
	iconIndex      = regexp.MustCompile(`,-?\d+$`)
)

// RegistryKey is one parsed `reg.exe` subkey with its string values.
type RegistryKey struct {
	Path   string
	Values map[string]string
}

// ParseRegistryDump parses `reg.exe query <root> /s` output into per-subkey
// REG_SZ/REG_EXPAND_SZ values, in output order; the localized default-value
// marker becomes `(Default)`.
func ParseRegistryDump(dump string) []RegistryKey {
	var keys []RegistryKey
	index := map[string]int{}
	current := -1
	for _, line := range lineSplit.Split(dump, -1) {
		if strings.HasPrefix(line, "HK") {
			path := strings.TrimSpace(line)
			if at, ok := index[path]; ok {
				keys[at].Values = map[string]string{}
				current = at
			} else {
				index[path] = len(keys)
				current = len(keys)
				keys = append(keys, RegistryKey{Path: path, Values: map[string]string{}})
			}
			continue
		}
		match := registryLine.FindStringSubmatch(line)
		if match == nil || current < 0 {
			continue
		}
		name := match[1]
		if defaultMarker.MatchString(name) {
			name = "(Default)"
		}
		keys[current].Values[name] = strings.TrimSpace(match[3])
	}
	return keys
}

// ReadWindowsRegistryView builds the Windows registry facts for one
// resolution pass, one `reg.exe query /s` per root.
func ReadWindowsRegistryView(timeoutMs int, internals ResolvedInternals) WindowsRegistryView {
	view := WindowsRegistryView{AppPaths: map[string]string{}}
	for _, root := range appPathsRoots {
		dump, ok := output("reg.exe", []string{"query", root, "/s"}, timeoutMs, internals)
		if !ok {
			continue
		}
		for _, key := range ParseRegistryDump(dump) {
			exe := strings.ToLower(key.Path[strings.LastIndex(key.Path, `\`)+1:])
			target, ok := key.Values["(Default)"]
			if _, seen := view.AppPaths[exe]; !strings.HasSuffix(exe, ".exe") || !ok || seen {
				continue
			}
			if expanded, ok := expandRegistryValue(surroundQuotes.ReplaceAllString(target, ""), internals); ok {
				view.AppPaths[exe] = expanded
			}
		}
	}
	for _, root := range uninstallRoots {
		dump, ok := output("reg.exe", []string{"query", root, "/s"}, timeoutMs, internals)
		if !ok {
			continue
		}
		for _, key := range ParseRegistryDump(dump) {
			displayName, ok := key.Values["DisplayName"]
			if !ok {
				continue
			}
			record := windowsInstallRecord{displayName: displayName}
			if value, ok := key.Values["InstallLocation"]; ok {
				record.installLocation = &value
			}
			if value, ok := key.Values["DisplayIcon"]; ok {
				record.displayIcon = &value
			}
			view.installRecords = append(view.installRecords, record)
		}
	}
	return view
}

// registryViewOnce reads the registry at most once per detection pass.
type registryViewOnce struct {
	once      sync.Once
	view      WindowsRegistryView
	timeoutMs int
	internals ResolvedInternals
}

func (r *registryViewOnce) read() WindowsRegistryView {
	r.once.Do(func() { r.view = ReadWindowsRegistryView(r.timeoutMs, r.internals) })
	return r.view
}

func recordLauncher(record windowsInstallRecord, relativeLauncher string, internals ResolvedInternals) (string, bool) {
	if relativeLauncher != "" && record.installLocation != nil && *record.installLocation != "" {
		if expanded, ok := expandRegistryValue(surroundQuotes.ReplaceAllString(*record.installLocation, ""), internals); ok {
			candidate := filepath.Join(expanded, relativeLauncher)
			if isFile(candidate) {
				return candidate, true
			}
		}
	}
	if record.displayIcon != nil {
		// DisplayIcon may carry a `,<index>` suffix and quotes around the path.
		bare := strings.TrimSpace(surroundQuotes.ReplaceAllString(iconIndex.ReplaceAllString(*record.displayIcon, ""), ""))
		if expanded, ok := expandRegistryValue(bare, internals); ok && strings.HasSuffix(strings.ToLower(expanded), ".exe") && isFile(expanded) {
			return expanded, true
		}
	}
	return "", false
}

// DesktopEntry is the fields of one parsed XDG desktop entry the resolver
// and icon route read.
type DesktopEntry struct {
	Exec    *string
	TryExec *string
	Icon    *string
}

// ParseDesktopEntry parses the `[Desktop Entry]` section's
// Exec/TryExec/Icon keys.
func ParseDesktopEntry(text string) DesktopEntry {
	fields := nativecommand.DesktopEntryFields(text)
	var entry DesktopEntry
	if value, ok := fields["Exec"]; ok {
		entry.Exec = &value
	}
	if value, ok := fields["TryExec"]; ok {
		entry.TryExec = &value
	}
	if value, ok := fields["Icon"]; ok {
		entry.Icon = &value
	}
	return entry
}

// XdgDataDirectories are the XDG data directories in precedence order.
func XdgDataDirectories(internals ResolvedInternals) []string {
	return nativecommand.DesktopDataDirectories(internals.Home, internals.Env)
}

// FindDesktopEntry reads one desktop entry by id from the XDG application
// directories.
func FindDesktopEntry(desktopID string, internals ResolvedInternals) (DesktopEntry, bool) {
	for _, dataDir := range XdgDataDirectories(internals) {
		data, err := os.ReadFile(filepath.Join(dataDir, "applications", desktopID+".desktop"))
		if err == nil {
			return ParseDesktopEntry(string(data)), true
		}
	}
	return DesktopEntry{}, false
}

func desktopLauncher(entry DesktopEntry, internals ResolvedInternals) (string, bool) {
	var candidate string
	if entry.TryExec != nil {
		candidate = *entry.TryExec
	} else if command, ok := ExecCommand(entry.Exec); ok {
		candidate = command
	}
	if candidate == "" {
		return "", false
	}
	if filepath.IsAbs(candidate) {
		return candidate, isFile(candidate)
	}
	return internals.ResolveExecutable(candidate)
}

var (
	quotedExec = regexp.MustCompile(`^"([^"]+)"`)
	bareExec   = regexp.MustCompile(`^\S+`)
)

// ExecCommand is the first token of an `Exec=` value: the quoted path or the
// run up to whitespace.
func ExecCommand(exec *string) (string, bool) {
	if exec == nil {
		return "", false
	}
	if match := quotedExec.FindStringSubmatch(*exec); match != nil {
		return match[1], true
	}
	if match := bareExec.FindString(*exec); match != "" {
		return match, true
	}
	return "", false
}

// SpecFor is the catalog entry's spec for one platform.
func SpecFor(app OpenInAppApp, platform string) *OpenInAppPlatformSpec {
	if platform == "darwin" || platform == "win32" || platform == "linux" {
		return app.Platforms[platform]
	}
	return nil
}

func executableIcon(path string, internals ResolvedInternals) *OpenInAppIconSource {
	if internals.Platform == "win32" {
		return &OpenInAppIconSource{Kind: IconExecutable, Path: path}
	}
	return nil
}

func argvLaunch(command string, args []string) OpenInAppLaunch {
	return OpenInAppLaunch{Kind: LaunchArgv, Command: command, Args: args}
}

// numericCompare approximates `localeCompare(b, 'en', { numeric: true })`:
// digit runs compare by value, other runs case-insensitively.
func numericCompare(a, b string) int {
	chunks := func(s string) []string {
		var out []string
		start := 0
		for i := 1; i <= len(s); i++ {
			if i == len(s) || unicode.IsDigit(rune(s[i])) != unicode.IsDigit(rune(s[start])) {
				out = append(out, s[start:i])
				start = i
			}
		}
		return out
	}
	ca, cb := chunks(a), chunks(b)
	for i := 0; i < len(ca) && i < len(cb); i++ {
		x, y := ca[i], cb[i]
		if unicode.IsDigit(rune(x[0])) && unicode.IsDigit(rune(y[0])) {
			nx, _ := strconv.ParseUint(x, 10, 64)
			ny, _ := strconv.ParseUint(y, 10, 64)
			if nx != ny {
				if nx < ny {
					return -1
				}
				return 1
			}
			continue
		}
		if c := strings.Compare(strings.ToLower(x), strings.ToLower(y)); c != 0 {
			return c
		}
	}
	return len(ca) - len(cb)
}

func newestFirst(entries []string, prefix string) []string {
	var versions []string
	for _, entry := range entries {
		if strings.HasPrefix(entry, prefix) {
			versions = append(versions, entry)
		}
	}
	sort.SliceStable(versions, func(i, j int) bool { return numericCompare(versions[i], versions[j]) > 0 })
	return versions
}

func readDirNames(root string) ([]string, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(entries))
	for i, entry := range entries {
		names[i] = entry.Name()
	}
	return names, nil
}

// locate resolves one locator to a verified launch, or nil.
func locate(locator OpenInAppLocator, probeTimeoutMs int, registry *registryViewOnce, internals ResolvedInternals) *OpenInAppResolvedLaunch {
	switch locator.Kind {
	case LocatorFixed:
		// A fixed entry ships with its OS: the icon path is trusted, only an
		// unset variable drops the icon claim.
		resolved := &OpenInAppResolvedLaunch{Launch: *locator.Launch}
		if iconPath, ok := ExpandCandidate(locator.IconPath, internals); ok {
			kind := IconAppBundle
			if internals.Platform == "win32" {
				kind = IconExecutable
			}
			resolved.Icon = &OpenInAppIconSource{Kind: kind, Path: iconPath}
		}
		return resolved
	case LocatorApp:
		for _, root := range internals.ApplicationRoots {
			for _, fsName := range locator.FsNames {
				bundle := filepath.Join(root, fsName)
				if isDirectory(bundle) {
					return &OpenInAppResolvedLaunch{
						Launch: argvLaunch("open", []string{"-a", bundle}),
						Icon:   &OpenInAppIconSource{Kind: IconAppBundle, Path: bundle},
					}
				}
			}
		}
		return nil
	case LocatorXcode:
		developer, ok := output("xcode-select", []string{"-p"}, probeTimeoutMs, internals)
		if !ok {
			return nil
		}
		bundle := filepath.Dir(filepath.Dir(strings.TrimSpace(developer)))
		if !strings.HasSuffix(bundle, ".app") || !isDirectory(bundle) {
			return nil
		}
		fallback := argvLaunch("open", []string{"-a", bundle})
		return &OpenInAppResolvedLaunch{
			Launch:         argvLaunch("xed", []string{}),
			FallbackLaunch: &fallback,
			Icon:           &OpenInAppIconSource{Kind: IconAppBundle, Path: bundle},
		}
	case LocatorCLI:
		if locator.RequiresDesktop && !nativecommand.CanOpenNativePath(nativecommand.PathOpenerInternals{Platform: internals.Platform, Env: internals.Env}) {
			return nil
		}
		found, ok := internals.ResolveExecutable(locator.Name)
		if !ok {
			return nil
		}
		return &OpenInAppResolvedLaunch{Launch: argvLaunch(found, locator.Args), Icon: executableIcon(found, internals)}
	case LocatorFile:
		for _, candidate := range locator.Candidates {
			if path, ok := ExpandCandidate(candidate, internals); ok && isFile(path) {
				return &OpenInAppResolvedLaunch{Launch: argvLaunch(path, locator.Args), Icon: executableIcon(path, internals)}
			}
		}
		return nil
	case LocatorScan:
		root, ok := ExpandCandidate(locator.Root, internals)
		if !ok {
			return nil
		}
		entries, err := readDirNames(root)
		if err != nil {
			return nil
		}
		for _, version := range newestFirst(entries, locator.NamePrefix) {
			launcher := filepath.Join(root, version, locator.RelativeLauncher)
			if isFile(launcher) {
				return &OpenInAppResolvedLaunch{Launch: argvLaunch(launcher, locator.Args), Icon: executableIcon(launcher, internals)}
			}
		}
		return nil
	case LocatorAppPaths:
		target, ok := registry.read().AppPaths[strings.ToLower(locator.Exe)]
		if !ok || !isFile(target) {
			return nil
		}
		return &OpenInAppResolvedLaunch{Launch: argvLaunch(target, locator.Args), Icon: &OpenInAppIconSource{Kind: IconExecutable, Path: target}}
	case LocatorInstallRecord:
		for _, record := range registry.read().installRecords {
			if !strings.HasPrefix(record.displayName, locator.DisplayNamePrefix) {
				continue
			}
			if launcher, ok := recordLauncher(record, locator.RelativeLauncher, internals); ok {
				return &OpenInAppResolvedLaunch{Launch: argvLaunch(launcher, locator.Args), Icon: &OpenInAppIconSource{Kind: IconExecutable, Path: launcher}}
			}
		}
		return nil
	case LocatorGitHubDesktop:
		root, ok := ExpandCandidate(locator.Root, internals)
		if !ok {
			return nil
		}
		entries, err := readDirNames(root)
		if err != nil {
			return nil
		}
		for _, version := range newestFirst(entries, "app-") {
			directory := filepath.Join(root, version)
			executable := filepath.Join(directory, "GitHubDesktop.exe")
			script := filepath.Join(directory, "resources", "app", "cli.js")
			if isFile(executable) && isFile(script) {
				hide := true
				return &OpenInAppResolvedLaunch{
					Launch: OpenInAppLaunch{Kind: LaunchArgv, Command: executable, Args: []string{script, "open"},
						Env: map[string]string{"ELECTRON_RUN_AS_NODE": "1"}, WindowsHide: &hide},
					Icon: &OpenInAppIconSource{Kind: IconExecutable, Path: executable},
				}
			}
		}
		return nil
	case LocatorDesktop:
		entry, ok := FindDesktopEntry(locator.DesktopID, internals)
		if !ok {
			return nil
		}
		launcher, ok := desktopLauncher(entry, internals)
		if !ok {
			return nil
		}
		return &OpenInAppResolvedLaunch{Launch: argvLaunch(launcher, locator.Args)}
	}
	panic(fmt.Sprintf("unhandled open-in-app catalog kind: %q", locator.Kind))
}

// ResolveLaunch resolves one catalog entry on this host: the platform's
// locators are tried in order and the first verified launcher wins; nil
// during SSH launches or when the entry is not installed here.
func ResolveLaunch(app OpenInAppApp, probeTimeoutMs int, internals OpenInAppInternals) (*OpenInAppResolvedLaunch, error) {
	resolved, err := ResolveInternals(internals)
	if err != nil {
		return nil, err
	}
	if resolved.SSH {
		return nil, nil
	}
	return resolveWithRegistry(app, probeTimeoutMs, &registryViewOnce{timeoutMs: probeTimeoutMs, internals: resolved}, resolved), nil
}

func resolveWithRegistry(app OpenInAppApp, probeTimeoutMs int, registry *registryViewOnce, internals ResolvedInternals) *OpenInAppResolvedLaunch {
	platformSpec := SpecFor(app, internals.Platform)
	if platformSpec == nil {
		return nil
	}
	for _, locator := range platformSpec.Locators {
		if found := locate(locator, probeTimeoutMs, registry, internals); found != nil {
			return found
		}
	}
	return nil
}

// ResolvedApps is the resolution map in catalog order: the mutable
// authority the routes serve and launch from.
type ResolvedApps struct {
	mu     sync.Mutex
	order  []string
	launch map[string]*OpenInAppResolvedLaunch
}

// Keys are the available ids in catalog order.
func (r *ResolvedApps) Keys() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	keys := []string{}
	for _, id := range r.order {
		if _, ok := r.launch[id]; ok {
			keys = append(keys, id)
		}
	}
	return keys
}

// Get returns one id's verified launch.
func (r *ResolvedApps) Get(id string) (*OpenInAppResolvedLaunch, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	launch, ok := r.launch[id]
	return launch, ok
}

// Set replaces one id's launch (catalog order is kept).
func (r *ResolvedApps) Set(id string, launch *OpenInAppResolvedLaunch) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.launch[id] = launch
}

// Delete removes one id.
func (r *ResolvedApps) Delete(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.launch, id)
}

// ResolveOpenInAppApps resolves the whole catalog once: every entry's
// verified launcher on this host, in menu order; the Windows registry is
// read at most once per pass. An SSH launch returns an empty map.
func ResolveOpenInAppApps(probeTimeoutMs int, internals OpenInAppInternals) (*ResolvedApps, error) {
	resolved, err := ResolveInternals(internals)
	if err != nil {
		return nil, err
	}
	apps := &ResolvedApps{launch: map[string]*OpenInAppResolvedLaunch{}}
	for _, app := range OpenInAppCatalog {
		apps.order = append(apps.order, app.ID)
	}
	if resolved.SSH {
		return apps, nil
	}
	registry := &registryViewOnce{timeoutMs: probeTimeoutMs, internals: resolved}
	results := make([]*OpenInAppResolvedLaunch, len(OpenInAppCatalog))
	var wg sync.WaitGroup
	for i, app := range OpenInAppCatalog {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = resolveWithRegistry(app, probeTimeoutMs, registry, resolved)
		}()
	}
	wg.Wait()
	for i, app := range OpenInAppCatalog {
		if results[i] != nil {
			apps.launch[app.ID] = results[i]
		}
	}
	return apps, nil
}

func launchArgs(args []string, path string) []string {
	for _, arg := range args {
		if strings.Contains(arg, PathToken) {
			out := make([]string, len(args))
			for i, a := range args {
				out[i] = strings.ReplaceAll(a, PathToken, path)
			}
			return out
		}
	}
	return append(append([]string{}, args...), path)
}

func isMissingExecutable(err error) bool {
	if nativecommand.ErrorCode(err) == "ENOENT" {
		return true
	}
	var launchErr *LaunchError
	return errors.As(err, &launchErr) && launchErr.Code == "ENOENT"
}

// runShellOpen opens one directory through the OS shell's open verb under
// the launch watch window; an opener still running when it closes counts as
// launched and keeps running.
func runShellOpen(path string, watchMs int, internals ResolvedInternals) OpenInAppLaunchOutcome {
	opening := make(chan error, 1)
	go func() {
		opening <- nativecommand.OpenNativePath(context.Background(), path, nativecommand.PathOpenerInternals{
			Platform: internals.Platform, Run: internals.Run, Env: internals.Env,
		})
	}()
	select {
	case <-time.After(time.Duration(watchMs) * time.Millisecond):
		return OutcomeLaunched
	case err := <-opening:
		switch {
		case err == nil:
			return OutcomeLaunched
		case isMissingExecutable(err):
			return OutcomeMissing
		}
		return OutcomeFailed
	}
}

func runLaunch(launch OpenInAppLaunch, path string, watchMs int, internals ResolvedInternals) OpenInAppLaunchOutcome {
	switch launch.Kind {
	case LaunchShellOpen:
		return runShellOpen(path, watchMs, internals)
	case LaunchArgv:
		err := internals.Launch(launch.Command, launchArgs(launch.Args, path), LaunchOptions{WatchMs: watchMs, Env: launch.Env, WindowsHide: launch.WindowsHide})
		switch {
		case err == nil:
			return OutcomeLaunched
		case isMissingExecutable(err):
			return OutcomeMissing
		}
		return OutcomeFailed
	}
	panic(fmt.Sprintf("unhandled open-in-app catalog kind: %q", launch.Kind))
}

// LaunchResolved launches one resolved application on a directory: the
// primary launcher, then the fallback when the primary fails inside the
// watch window. `missing` tells the caller to re-resolve once.
func LaunchResolved(resolved *OpenInAppResolvedLaunch, path string, watchMs int, internals OpenInAppInternals) (OpenInAppLaunchOutcome, error) {
	completed, err := ResolveInternals(internals)
	if err != nil {
		return "", err
	}
	primary := runLaunch(resolved.Launch, path, watchMs, completed)
	if primary == OutcomeLaunched || resolved.FallbackLaunch == nil {
		return primary, nil
	}
	fallback := runLaunch(*resolved.FallbackLaunch, path, watchMs, completed)
	if fallback == OutcomeLaunched {
		return OutcomeLaunched, nil
	}
	if primary == OutcomeMissing || fallback == OutcomeMissing {
		return OutcomeMissing, nil
	}
	return OutcomeFailed, nil
}
