// Port of DSH packages/util/native-command/src/file-applications.ts.
//
// Native file associations queried from the desktop that owns the path.

package nativecommand

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"
)

// macApplications is the JXA AppKit query, verbatim from DSH. AppKit runs
// inside the system JXA host; paths arrive as argv, never executable source.
const macApplications = `
ObjC.import('AppKit');
function run(argv) {
  var workspace = $.NSWorkspace.sharedWorkspace;
  var file = $.NSURL.fileURLWithPath(argv[0]);
  var preferred = workspace.URLForApplicationToOpenURL(file);
  var preferredPath = preferred.isNil() ? null : ObjC.unwrap(preferred.path);
  var urls = workspace.URLsForApplicationsToOpenURL(file);
  var apps = [];
  for (var i = 0; i < urls.count; i++) {
    var url = urls.objectAtIndex(i);
    var path = ObjC.unwrap(url.path);
    var image = null;
    if (argv[1] === 'icons') {
      var icon = workspace.iconForFile(path);
      var thumbnail = $.NSImage.alloc.initWithSize($.NSMakeSize(32, 32));
      thumbnail.lockFocus;
      icon.drawInRectFromRectOperationFraction($.NSMakeRect(0, 0, 32, 32), $.NSZeroRect, $.NSCompositingOperationSourceOver, 1);
      thumbnail.unlockFocus;
      var bitmap = $.NSBitmapImageRep.imageRepWithData(thumbnail.TIFFRepresentation);
      var png = bitmap.representationUsingTypeProperties($.NSBitmapImageFileTypePNG, $({}));
      image = png.isNil() ? null : 'data:image/png;base64,' + ObjC.unwrap(png.base64EncodedStringWithOptions(0));
    }
    var bundle = $.NSBundle.bundleWithURL(url);
    var bundleId = bundle.isNil() || bundle.bundleIdentifier.isNil() ? null : ObjC.unwrap(bundle.bundleIdentifier);
    var version = bundle.isNil() ? null : bundle.objectForInfoDictionaryKey('CFBundleShortVersionString');
    apps.push({
      id: path,
      name: ObjC.unwrap($.NSFileManager.defaultManager.displayNameAtPath(path)),
      default: path === preferredPath,
      icon: image,
      bundle: bundleId,
      version: version === null || version.isNil() ? null : String(ObjC.unwrap(version))
    });
  }
  return JSON.stringify(apps);
}`

// NativeFileApplications lists registered handlers in OS preference order,
// including the current default and application icons. path is a verified
// absolute local file path; ctx is propagated to the OS query. On macOS,
// copies sharing a bundle identifier and display name collapse to one entry;
// the list is empty when the platform has no association query.
func NativeFileApplications(ctx context.Context, path string, internals PathOpenerInternals) ([]NativeFileApplication, error) {
	return queryFileApplications(ctx, path, internals, true)
}

// queryFileApplications queries handler metadata; display queries render
// macOS icons and collapse duplicate copies, launch validation keeps every
// registered copy.
func queryFileApplications(ctx context.Context, path string, internals PathOpenerInternals, display bool) ([]NativeFileApplication, error) {
	if ctx.Err() != nil {
		return nil, abortCause(ctx)
	}
	platform, targetPath, err := desktopTarget(ctx, path, internals)
	if err != nil {
		return nil, err
	}
	run := internals.runner()
	switch platform {
	case PlatformLinux:
		return linuxFileApplications(ctx, path, run, envOr(internals.Env))
	case PlatformDarwin:
		mode := "handlers"
		if display {
			mode = "icons"
		}
		result, err := run(ctx, "osascript", []string{"-l", "JavaScript", "-e", macApplications, targetPath, mode}, WindowHidden)
		if err != nil {
			return nil, err
		}
		var decoded any
		if err := json.Unmarshal([]byte(result.Stdout), &decoded); err != nil {
			return nil, err
		}
		applications, err := parseMacApplications(decoded)
		if err != nil {
			return nil, err
		}
		if display {
			return dedupeMacApplications(applications), nil
		}
		out := make([]NativeFileApplication, len(applications))
		for i, application := range applications {
			out[i] = application.NativeFileApplication
		}
		return out, nil
	case PlatformWin32:
		stdout, err := windowsFileApplications(ctx, targetPath, nil, run)
		if err != nil {
			return nil, err
		}
		var decoded any
		if err := json.Unmarshal([]byte(stdout), &decoded); err != nil {
			return nil, err
		}
		return ParseNativeFileApplications(decoded)
	}
	return []NativeFileApplication{}, nil
}

// macApplication is one validated macOS handler with the grouping metadata
// the display query strips. Empty Bundle/Version are DSH's null.
type macApplication struct {
	NativeFileApplication
	bundle  string
	version string
}

// parseMacApplications validates every entry of the decoded macOS query
// output, base fields and grouping metadata alike.
func parseMacApplications(value any) ([]macApplication, error) {
	entries, ok := value.([]any)
	if !ok {
		return nil, errors.New("Invalid native application list")
	}
	applications := make([]macApplication, 0, len(entries))
	for _, entry := range entries {
		object, ok := entry.(map[string]any)
		if !ok {
			return nil, errors.New("Invalid native application entry")
		}
		bundle, err := macField(object["bundle"])
		if err != nil {
			return nil, err
		}
		version, err := macField(object["version"])
		if err != nil {
			return nil, err
		}
		base, err := parseNativeFileApplication(entry)
		if err != nil {
			return nil, err
		}
		applications = append(applications, macApplication{NativeFileApplication: base, bundle: bundle, version: version})
	}
	return applications, nil
}

// macField validates one optional string field of a macOS entry; missing
// fields, null, and empty strings read as null ("").
func macField(field any) (string, error) {
	if field == nil {
		return "", nil
	}
	text, ok := field.(string)
	if !ok {
		return "", errors.New("Invalid native application entry")
	}
	return text, nil
}

// dedupeMacApplications collapses duplicate registrations of the same
// application for display. Self-updating apps leave extra copies on disk and
// LaunchServices registers every one. Finder shows one entry per app and
// splits only deliberate side-by-side installs, which carry distinct display
// names; matching that, copies sharing a bundle identifier and display name
// collapse to the system default, else the highest version, at the group's
// first position. Launch validation bypasses this collapse.
func dedupeMacApplications(applications []macApplication) []NativeFileApplication {
	order := []macApplication{}
	groups := map[string]int{}
	for _, app := range applications {
		if app.bundle == "" {
			order = append(order, app)
			continue
		}
		key := app.bundle + "\x00" + app.Name
		index, ok := groups[key]
		if !ok {
			groups[key] = len(order)
			order = append(order, app)
			continue
		}
		held := order[index]
		if held.Default {
			continue
		}
		if app.Default || compareVersions(app.version, held.version) > 0 {
			order[index] = app
		}
	}
	out := make([]NativeFileApplication, len(order))
	for i, app := range order {
		out[i] = app.NativeFileApplication
	}
	return out
}

// compareVersions orders two dotted version strings numerically;
// non-numeric segments count as 0, and a missing version sorts lowest.
func compareVersions(left, right string) float64 {
	if left == "" || right == "" {
		switch {
		case left == right:
			return 0
		case left == "":
			return -1
		default:
			return 1
		}
	}
	a := strings.Split(left, ".")
	b := strings.Split(right, ".")
	for i := 0; i < max(len(a), len(b)); i++ {
		difference := versionSegment(a, i) - versionSegment(b, i)
		if difference != 0 {
			return difference
		}
	}
	return 0
}

// versionSegment is `Number(segments[i]) || 0`.
func versionSegment(segments []string, i int) float64 {
	if i >= len(segments) {
		return 0
	}
	value := jsNumber(segments[i])
	if math.IsNaN(value) {
		return 0
	}
	return value
}

// jsNumber is JavaScript `Number(text)` for the forms a version segment can
// take: trimmed decimal or 0x/0o/0b integers, `Infinity`, empty → 0, else NaN.
func jsNumber(text string) float64 {
	text = jsTrim(text)
	if text == "" {
		return 0
	}
	if len(text) > 2 && text[0] == '0' {
		base := 0
		switch text[1] {
		case 'x', 'X':
			base = 16
		case 'o', 'O':
			base = 8
		case 'b', 'B':
			base = 2
		}
		if base != 0 {
			value, err := strconv.ParseUint(text[2:], base, 64)
			if err != nil || strings.Contains(text[2:], "_") {
				return math.NaN()
			}
			return float64(value)
		}
	}
	switch text {
	case "Infinity", "+Infinity":
		return math.Inf(1)
	case "-Infinity":
		return math.Inf(-1)
	}
	for _, c := range text {
		if !strings.ContainsRune("0123456789+-.eE", c) {
			return math.NaN()
		}
	}
	value, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return math.NaN()
	}
	return value
}

// OpenNativeFileApplication opens a file in a currently registered handler;
// stale or arbitrary application identifiers are rejected. Validation checks
// the complete registered list, so macOS copies collapsed out of the display
// list stay openable.
func OpenNativeFileApplication(ctx context.Context, path, application string, internals PathOpenerInternals) error {
	platform, targetPath, err := desktopTarget(ctx, path, internals)
	if err != nil {
		return err
	}
	run := internals.runner()
	if platform == PlatformWin32 {
		_, err := windowsFileApplications(ctx, targetPath, &application, run)
		return err
	}
	apps, err := queryFileApplications(ctx, path, internals, false)
	if err != nil {
		return err
	}
	registered := false
	for _, app := range apps {
		if app.ID == application {
			registered = true
			break
		}
	}
	if !registered {
		return errors.New("Application is not registered for this file")
	}
	if platform == PlatformLinux {
		_, err = run(ctx, "gio", []string{"launch", application, path}, WindowHidden)
	} else {
		_, err = run(ctx, "open", []string{"-a", application, path}, WindowHidden)
	}
	return err
}

// desktopTarget resolves the desktop that owns the file, including Windows
// applications reached from WSL.
func desktopTarget(ctx context.Context, path string, internals PathOpenerInternals) (string, string, error) {
	if ctx.Err() != nil {
		return "", "", abortCause(ctx)
	}
	platform := platformOr(internals.Platform)
	if platform == PlatformLinux && NativeFileManagerOf(internals) == FileManagerExplorer {
		windowsPath, err := translateWslPath(ctx, path, internals.runner())
		if err != nil {
			return "", "", err
		}
		return PlatformWin32, windowsPath, nil
	}
	return platform, path, nil
}
