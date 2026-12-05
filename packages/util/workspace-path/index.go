// Port of DSH packages/util/workspace-path/src/index.ts.
//
// Browser-safe Workspace path and display helpers (also used by the Host).

package workspacepath

import (
	"net/url"
	"regexp"
	"strings"
)

var windowsDrivePrefix = regexp.MustCompile(`^[A-Za-z]:[/\\]`)

// isWindowsStylePath reports whether a path uses a Windows drive or UNC prefix.
func isWindowsStylePath(value string) bool {
	return windowsDrivePrefix.MatchString(value) || strings.HasPrefix(value, `\\`)
}

// IsAbsoluteWorkspacePath reports whether a path is absolute in either
// spelling the Host accepts: POSIX (`/a/b`) or Windows drive or UNC.
func IsAbsoluteWorkspacePath(path string) bool {
	return strings.HasPrefix(path, "/") || isWindowsStylePath(path)
}

var (
	trailingSeparators = regexp.MustCompile(`[/\\]+$`)
	leadingDotSeps     = regexp.MustCompile(`^(?:\.?[/\\])+`)
	trailingSlashes    = regexp.MustCompile(`/+$`)
)

// ResolveWorkspacePath resolves a Workspace-relative path into the
// Host-facing spelling used by path operations. cwd is the Session Workspace
// root ("" when unknown); leading `./` segments are dropped when joining. It
// returns an absolute path when a Workspace root is available, otherwise the
// original path.
func ResolveWorkspacePath(cwd, path string) string {
	if IsAbsoluteWorkspacePath(path) || cwd == "" {
		return path
	}
	separator := "/"
	if isWindowsStylePath(cwd) && strings.Contains(cwd, `\`) {
		separator = `\`
	}
	base := trailingSeparators.ReplaceAllString(cwd, "")
	relative := leadingDotSeps.ReplaceAllString(path, "")
	return base + separator + relative
}

// AbbreviateHomePath abbreviates a POSIX home directory for display: `~` or
// `~/…` for the POSIX home and its descendants, otherwise path. home "" skips
// abbreviation.
func AbbreviateHomePath(path, home string) string {
	if home == "" || isWindowsStylePath(path) || isWindowsStylePath(home) {
		return path
	}
	root := trailingSlashes.ReplaceAllString(home, "")
	if root == "" || root == "/" {
		return path
	}
	if trailingSlashes.ReplaceAllString(path, "") == root {
		return "~"
	}
	if strings.HasPrefix(path, root+"/") {
		return "~" + path[len(root):]
	}
	return path
}

func lastSeparator(s string) int {
	return max(strings.LastIndex(s, "/"), strings.LastIndex(s, `\`))
}

// WorkspaceTitleOf reads the final non-empty segment of a Workspace path for
// display, or "" for a separator-only path. Workspace-label surfaces use this
// helper instead of deriving another basename.
func WorkspaceTitleOf(path string) string {
	trimmed := trailingSeparators.ReplaceAllString(path, "")
	return trimmed[lastSeparator(trimmed)+1:]
}

// PathParts is a path split for display.
type PathParts struct {
	Directory string `json:"directory"`
	Name      string `json:"name"`
}

// PathPartsOf splits a path for display: the directories through their last
// separator, and the final segment after it. Both `/` and `\` separate;
// trailing separators are dropped first, so a directory path names its own
// last segment. A path with no separator, or a separator-only path, is all
// name.
func PathPartsOf(path string) PathParts {
	trimmed := trailingSeparators.ReplaceAllString(path, "")
	if trimmed == "" {
		return PathParts{Directory: "", Name: path}
	}
	cut := lastSeparator(trimmed) + 1
	return PathParts{Directory: trimmed[:cut], Name: trimmed[cut:]}
}

// FileAddressFor is the address of a file as a caller holds its path. The
// address carries the absolute path whenever one is known, so it names the
// same file after the Session's directory moves: an absolute path is kept,
// and a relative path is joined to cwd. A relative path without cwd stays
// relative, and the Host resolves it against the Session's directory at each
// read.
func FileAddressFor(sessionID, cwd, path string) string {
	return SessionFileAddress(sessionID, ResolveWorkspacePath(cwd, path))
}

// RelativizeToCwd strips the workspace root from a workspace-rooted absolute
// path (display only); cwd "" leaves the path unchanged.
func RelativizeToCwd(text, cwd string) string {
	if cwd == "" {
		return text
	}
	root := trailingSeparators.ReplaceAllString(cwd, "")
	if strings.HasPrefix(text, root+"/") || strings.HasPrefix(text, root+`\`) {
		return text[len(root)+1:]
	}
	return text
}

var (
	httpBase      = regexp.MustCompile(`^https?:`)
	uncPrefix     = regexp.MustCompile(`^[/\\]{2}`)
	controlInPath = regexp.MustCompile("[\u0000-\u001f\u007f]")
)

// FileMediaURL addresses a decoded absolute file path through the
// authenticated file route. base is the HTTP(S) application base, including
// its deployment prefix, or `dsh-app://app/`; URL escapes in authored
// Markdown must already be decoded. It returns false for unsupported
// transports and non-absolute paths.
func FileMediaURL(base, path string) (string, bool) {
	if (!httpBase.MatchString(base) && !strings.HasPrefix(base, "dsh-app://app/")) || !IsAbsoluteWorkspacePath(path) ||
		uncPrefix.MatchString(path) || controlInPath.MatchString(path) {
		return "", false
	}
	baseURL, err := url.Parse(base)
	if err != nil {
		return "", false
	}
	ref, err := url.Parse("api/file?path=" + EncodeURIComponent(path))
	if err != nil {
		return "", false
	}
	return baseURL.ResolveReference(ref).String(), true
}
