// Port of DSH packages/util/native-command/src/path-opener.ts.
//
// Cross-platform native path and text-document openers for Host UI
// integrations.
//
// The default intent prefers the default browser for documents it renders
// when the platform can name one, then falls back to the default application.
// WSL translates every path for the Windows desktop instead of assuming a
// Linux GUI. The text-editor intent never consults the browser. Windows hands
// every intent to Explorer: the shell's own default-application resolution,
// the one a double-click uses, selects the application, while a process that
// resolves the association itself reads a narrower record and reports none.

package nativecommand

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// PathOpenerRunner is the testable command boundary; native implementations
// never invoke a shell.
type PathOpenerRunner = NativeCommandRunner

// PathOpenerInternals are injectable platform facts for deterministic adapter
// tests. Zero fields use the current host (see HostEnvironmentFacts); a nil
// Run uses RunNativeCommand.
type PathOpenerInternals struct {
	Platform string
	// OSRelease overrides the kernel release used to distinguish WSL from
	// desktop Linux.
	OSRelease string
	// Env is used for WSL markers and the desktop Linux browser convention.
	Env map[string]string
	Run PathOpenerRunner
}

func (internals PathOpenerInternals) facts() HostEnvironmentFacts {
	return HostEnvironmentFacts{Platform: internals.Platform, Env: internals.Env, OSRelease: internals.OSRelease}
}

// defaultRunner is the production adapter; tests replace it to observe the
// default path (DSH spies on runNativeCommand / mocks execFile).
var defaultRunner NativeCommandRunner = RunNativeCommand

func (internals PathOpenerInternals) runner() NativeCommandRunner {
	if internals.Run != nil {
		return internals.Run
	}
	return defaultRunner
}

// browserDocuments are documents a browser renders, as opposed to ones an
// editor merely edits.
var browserDocuments = map[string]bool{".html": true, ".htm": true, ".xhtml": true, ".svg": true}

var (
	macPreferredVersions = regexp.MustCompile(`LSHandlerPreferredVersions\s*=\s*\{[^}]*\};`)
	macHTTPSBlock        = regexp.MustCompile(`\{[^{}]*LSHandlerURLScheme\s*=\s*"?https"?;[^{}]*\}`)
	macRoleAll           = regexp.MustCompile(`LSHandlerRoleAll\s*=\s*"?([\w.-]+)"?;`)
)

// macBundleForHTTPS is the macOS bundle registered for `https` — the default
// browser, as LaunchServices records it. The nested version dict is stripped
// first because it carries its own `LSHandlerRoleAll`.
func macBundleForHTTPS(plist string) (string, bool) {
	stripped := macPreferredVersions.ReplaceAllString(plist, "")
	block := macHTTPSBlock.FindString(stripped)
	if block == "" {
		return "", false
	}
	match := macRoleAll.FindStringSubmatch(block)
	if match == nil {
		return "", false
	}
	return match[1], true
}

// openInBrowser opens one browser-renderable document with the default
// browser. It reports true when a browser took it; false when this platform
// cannot name one, or naming it failed — the caller then uses the default
// application.
func openInBrowser(ctx context.Context, path, platform string, run PathOpenerRunner, env map[string]string) (bool, error) {
	if platform == PlatformDarwin {
		result, err := run(ctx, "defaults", []string{"read", "com.apple.LaunchServices/com.apple.launchservices.secure"}, WindowHidden)
		if err != nil {
			// No LaunchServices record (a fresh account never changed a default):
			// the content-type handler is then the system's own choice anyway.
			return false, nil
		}
		bundle, ok := macBundleForHTTPS(result.Stdout)
		if !ok {
			return false, nil
		}
		if _, err := run(ctx, "open", []string{"-b", bundle, path}, WindowHidden); err != nil {
			return false, err
		}
		return true, nil
	}
	if platform == PlatformLinux {
		// $BROWSER is the portable convention; desktop-entry resolution through
		// xdg-settings needs a launcher this package has no business shipping.
		browser := env["BROWSER"]
		if browser == "" {
			return false, nil
		}
		if _, err := run(ctx, browser, []string{path}, WindowHidden); err != nil {
			return false, err
		}
		return true, nil
	}
	// Windows names no browser without reading the UserChoice registry, and
	// its .html association is the browser in the ordinary case.
	return false, nil
}

// pathOpenIntent is the native path-open intent; macOS distinguishes text
// editing from file association.
type pathOpenIntent string

const (
	intentDefault     pathOpenIntent = "default"
	intentAssociation pathOpenIntent = "association"
	intentTextEditor  pathOpenIntent = "text-editor"
)

// explorerTarget encodes one Windows path as the target Explorer can receive
// intact.
//
// Explorer parses its own command line and splits fields at commas and
// equals signs, so a raw path loses everything after the first separator; both
// separators are escaped. Nothing else is: Explorer rejects percent-encoded
// non-ASCII in a file URI, while it resolves the literal characters, so
// non-ASCII stays literal and ASCII escapes stand. A verbatim `\\?\` or
// `\\?\UNC\` prefix reaches Explorer as the ordinary drive or UNC URI; a `\\.\`
// device path keeps the UNC handling.
func explorerTarget(windowsPath string) (string, error) {
	href, err := windowsFileURL(windowsPath)
	if err != nil {
		return "", err
	}
	href = strings.ReplaceAll(href, ",", "%2C")
	return strings.ReplaceAll(href, "=", "%3D"), nil
}

// windowsFileURL is Node's `pathToFileURL(path, { windows: true }).href`
// (Node 24), except that non-ASCII stays literal — DSH decodes those escapes
// back anyway.
func windowsFileURL(path string) (string, error) {
	if strings.HasPrefix(path, `\\`) {
		var rest string
		switch {
		case strings.HasPrefix(path, `\\?\UNC\`):
			rest = path[len(`\\?\UNC\`):]
		case strings.HasPrefix(path, `\\?\`):
			// A verbatim drive path: the parser drops the prefix.
			return "file://" + fileURLPath("/"+path[len(`\\?\`):]), nil
		default:
			rest = path[2:]
		}
		end := strings.IndexByte(rest, '\\')
		if end == -1 {
			return "", fmt.Errorf("The argument 'path' Missing UNC resource path. Received '%s'", path)
		}
		if end == 0 {
			return "", fmt.Errorf("The argument 'path' Empty UNC servername. Received '%s'", path)
		}
		host := strings.ToLower(rest[:end])
		if strings.ContainsAny(host, " #%/:<>?@[\\]^|\t\n\r") {
			return "", errors.New("Invalid URL")
		}
		if host == "localhost" {
			host = ""
		}
		return "file://" + host + fileURLPath(rest[end:]), nil
	}
	resolved := win32Resolve(path)
	// path.resolve strips trailing slashes so Node adds them back, comparing
	// against the hosting platform's separator.
	if last := path[len(path)-1:]; (last == "/" || last == `\`) && resolved[len(resolved)-1] != filepath.Separator {
		resolved += "/"
	}
	return "file://" + fileURLPath("/"+resolved), nil
}

// win32Resolve normalizes an absolute Windows drive path as `path.win32.resolve`
// does: separators become `\`, empty and `.` segments vanish, `..` never climbs
// above the root. Relative inputs are normalized as if rooted (see PARITY.md).
func win32Resolve(path string) string {
	device := ""
	if len(path) >= 2 && path[1] == ':' && isASCIILetter(path[0]) {
		device, path = path[:2], path[2:]
	}
	var parts []string
	for _, segment := range strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '\\' }) {
		switch segment {
		case ".":
		case "..":
			if len(parts) > 0 {
				parts = parts[:len(parts)-1]
			}
		default:
			parts = append(parts, segment)
		}
	}
	return device + `\` + strings.Join(parts, `\`)
}

func isASCIILetter(c byte) bool { return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }

// fileURLPath serializes a `/`-rooted path the way the WHATWG URL parser does
// for a file URL: `\` is a separator, dot segments resolve (never popping a
// leading drive letter), and the path percent-encode set Node applies is
// escaped.
func fileURLPath(path string) string {
	path = strings.ReplaceAll(path, `\`, "/")
	segments := strings.Split(strings.TrimPrefix(path, "/"), "/")
	out := make([]string, 0, len(segments))
	for i, segment := range segments {
		last := i == len(segments)-1
		switch segment {
		case "..":
			if len(out) > 0 && !(len(out) == 1 && isDriveLetter(out[0])) {
				out = out[:len(out)-1]
			}
			if last {
				out = append(out, "")
			}
		case ".":
			if last {
				out = append(out, "")
			}
		default:
			if len(out) == 0 && len(segment) == 2 && isASCIILetter(segment[0]) && segment[1] == '|' {
				segment = segment[:1] + ":"
			}
			out = append(out, encodePathSegment(segment))
		}
	}
	return "/" + strings.Join(out, "/")
}

func isDriveLetter(segment string) bool {
	return len(segment) == 2 && isASCIILetter(segment[0]) && segment[1] == ':'
}

// encodePathSegment escapes the ASCII characters Node's Windows file-URL
// conversion escapes; non-ASCII bytes stay literal.
func encodePathSegment(segment string) string {
	const hex = "0123456789ABCDEF"
	var sb strings.Builder
	for i := 0; i < len(segment); i++ {
		c := segment[i]
		if c < 0x20 || c == 0x7f || strings.IndexByte(" \"#%<>?[]^`{|}~", c) >= 0 {
			sb.WriteByte('%')
			sb.WriteByte(hex[c>>4])
			sb.WriteByte(hex[c&0xf])
			continue
		}
		sb.WriteByte(c)
	}
	return sb.String()
}

// runExplorer hands one target to Explorer, accepting its delegated-handoff
// exit code: Explorer exits 1 after handing the request to the desktop
// process already running. Every other failure still rejects, and
// cancellation wins over a delegate's exit 1.
func runExplorer(ctx context.Context, args []string, run PathOpenerRunner) error {
	// SW_HIDE also hides Explorer's folder window, not just console windows.
	_, err := run(ctx, "explorer.exe", args, WindowVisible)
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return abortCause(ctx)
	}
	// Explorer can exit 1 after delegating to the existing desktop process.
	if code, ok := ErrorCode(err).(int); ok && code == 1 {
		return nil
	}
	return err
}

// openWindowsPath opens one Windows-resolvable path through Explorer; the
// encoded file URI travels as one argv element, never a command string.
func openWindowsPath(ctx context.Context, path string, run PathOpenerRunner) error {
	target, err := explorerTarget(path)
	if err != nil {
		return err
	}
	return runExplorer(ctx, []string{target}, run)
}

// translateWslPath asks `wslpath -w` for the Windows spelling of path.
func translateWslPath(ctx context.Context, path string, run PathOpenerRunner) (string, error) {
	translated, err := run(ctx, "wslpath", []string{"-w", path}, WindowHidden)
	if err != nil {
		return "", err
	}
	if ctx.Err() != nil {
		return "", abortCause(ctx)
	}
	windowsPath := strings.TrimRight(translated.Stdout, "\r\n")
	if windowsPath == "" {
		return "", errors.New("wslpath returned no Windows path")
	}
	return windowsPath, nil
}

// openWslPath translates a WSL path before handing it to the Windows desktop.
func openWslPath(ctx context.Context, path string, run PathOpenerRunner) error {
	windowsPath, err := translateWslPath(ctx, path, run)
	if err != nil {
		return err
	}
	return openWindowsPath(ctx, windowsPath, run)
}

// openNativePathWithIntent dispatches one shell-free platform command for
// the requested open intent.
func openNativePathWithIntent(ctx context.Context, path string, intent pathOpenIntent, internals PathOpenerInternals) error {
	platform := platformOr(internals.Platform)
	run := internals.runner()
	env := envOr(internals.Env)
	wsl := platform == PlatformLinux && IsWsl(internals.facts())

	if !wsl && intent == intentDefault && browserDocuments[strings.ToLower(nodeExtname(path))] {
		opened, err := openInBrowser(ctx, path, platform, run, env)
		if err != nil {
			return err
		}
		if opened {
			return nil
		}
	}

	switch platform {
	case PlatformDarwin:
		args := []string{path}
		if intent == intentTextEditor {
			args = []string{"-t", path}
		}
		_, err := run(ctx, "open", args, WindowHidden)
		return err
	case PlatformWin32:
		return openWindowsPath(ctx, path, run)
	case PlatformLinux:
		if wsl {
			return openWslPath(ctx, path, run)
		}
		_, err := run(ctx, "xdg-open", []string{path}, WindowHidden)
		return err
	}
	return fmt.Errorf("native path opener is unsupported on %s", platform)
}

// CanOpenNativePath reports whether OpenNativePath plausibly reaches a desktop
// on this host.
//
// macOS and Windows always carry a desktop opener; Linux does when it is WSL
// (the Windows desktop takes the path) or a display server is announced. A
// headless or containerised Linux host answers false, which is what lets a
// surface show a path as text instead of offering a button that would spawn
// `xdg-open` into nothing.
func CanOpenNativePath(internals PathOpenerInternals) bool {
	platform := platformOr(internals.Platform)
	if platform == PlatformDarwin || platform == PlatformWin32 {
		return true
	}
	if platform != PlatformLinux {
		return false
	}
	env := envOr(internals.Env)
	return IsWsl(internals.facts()) || env["DISPLAY"] != "" || env["WAYLAND_DISPLAY"] != ""
}

// OpenNativePath opens a filesystem path with the operating system's default
// application, or with the default browser when the path names a document a
// browser renders. The caller owns path resolution; ctx cancellation
// terminates the native command.
func OpenNativePath(ctx context.Context, path string, internals PathOpenerInternals) error {
	return openNativePathWithIntent(ctx, path, intentDefault, internals)
}

// OpenNativeAssociatedPath opens a filesystem path through its file-type
// association, including HTML and SVG.
func OpenNativeAssociatedPath(ctx context.Context, path string, internals PathOpenerInternals) error {
	return openNativePathWithIntent(ctx, path, intentAssociation, internals)
}

// OpenNativeTextFile opens a text document for editing; macOS bypasses the
// file-type association so a YAML association with a browser cannot consume
// the gesture.
func OpenNativeTextFile(ctx context.Context, path string, internals PathOpenerInternals) error {
	return openNativePathWithIntent(ctx, path, intentTextEditor, internals)
}

// NativeFileManager is the file-manager behavior available on the serving
// Host, including WSL's Windows desktop. The empty value is DSH's `null`.
type NativeFileManager string

// Native file managers.
const (
	FileManagerFinder    NativeFileManager = "finder"
	FileManagerExplorer  NativeFileManager = "explorer"
	FileManagerDirectory NativeFileManager = "directory"
)

// NativeFileManagerOf identifies the native file-manager action without
// inspecting the browser's platform (DSH `nativeFileManager`). It returns ""
// on unsupported platforms.
func NativeFileManagerOf(internals PathOpenerInternals) NativeFileManager {
	platform := platformOr(internals.Platform)
	if platform == PlatformDarwin {
		return FileManagerFinder
	}
	if platform == PlatformWin32 || (platform == PlatformLinux && IsWsl(internals.facts())) {
		return FileManagerExplorer
	}
	if platform == PlatformLinux {
		return FileManagerDirectory
	}
	return ""
}

// RevealNativePath reveals a file in Finder or Explorer, or opens its parent
// in the Linux default file manager. Explorer exit 1 is accepted as a
// delegated handoff, not proof of selection.
func RevealNativePath(ctx context.Context, path string, internals PathOpenerInternals) error {
	if ctx.Err() != nil {
		return abortCause(ctx)
	}
	platform := platformOr(internals.Platform)
	run := internals.runner()
	withPlatform := internals
	withPlatform.Platform = platform
	switch NativeFileManagerOf(withPlatform) {
	case FileManagerFinder:
		_, err := run(ctx, "open", []string{"-R", path}, WindowHidden)
		return err
	case FileManagerExplorer:
		windowsPath := path
		if platform == PlatformLinux {
			translated, err := translateWslPath(ctx, path, run)
			if err != nil {
				return err
			}
			windowsPath = translated
		}
		target, err := explorerTarget(windowsPath)
		if err != nil {
			return err
		}
		return runExplorer(ctx, []string{"/select,", target}, run)
	case FileManagerDirectory:
		_, err := run(ctx, "xdg-open", []string{nodeDirname(path)}, WindowHidden)
		return err
	}
	return fmt.Errorf("native file manager is unsupported on %s", platform)
}

// isHostSeparator is the hosting platform's `path.sep` set.
func isHostSeparator(c byte) bool {
	return c == '/' || (runtime.GOOS == "windows" && c == '\\')
}

// nodeExtname is the host `path.extname` (Node's algorithm, ported
// literally): the extension of the last segment, empty for dotfiles.
func nodeExtname(path string) string {
	startDot, startPart, end, preDotState := -1, 0, -1, 0
	matchedSlash := true
	for i := len(path) - 1; i >= 0; i-- {
		c := path[i]
		if isHostSeparator(c) {
			if !matchedSlash {
				startPart = i + 1
				break
			}
			continue
		}
		if end == -1 {
			matchedSlash = false
			end = i + 1
		}
		if c == '.' {
			if startDot == -1 {
				startDot = i
			} else if preDotState != 1 {
				preDotState = 1
			}
		} else if startDot != -1 {
			preDotState = -1
		}
	}
	if startDot == -1 || end == -1 || preDotState == 0 ||
		(preDotState == 1 && startDot == end-1 && startDot == startPart+1) {
		return ""
	}
	return path[startDot:end]
}

// nodeDirname is the host `path.dirname`.
func nodeDirname(path string) string {
	if path == "" {
		return "."
	}
	end := len(path)
	for end > 1 && isHostSeparator(path[end-1]) {
		end--
	}
	i := end - 1
	for i >= 0 && !isHostSeparator(path[i]) {
		i--
	}
	if i < 0 {
		return "."
	}
	if i == 0 {
		return path[:1]
	}
	return path[:i]
}
