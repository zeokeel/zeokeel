// Port of DSH packages/util/workspace-path/src/file-address.ts.
//
// The `dsh-resource://file/…` address grammar: how a file is named across the
// Sidebar and the resource model, built and parsed without touching a
// filesystem.

package workspacepath

import (
	"regexp"
	"strings"
)

// FileAddressScope is the scope a file address names its file in.
type FileAddressScope string

// File address scopes.
const (
	// ScopeSession: `dsh-resource://file/session/<sessionId>/<path>` names a
	// file by its path, relative to that Session's workspace root or
	// absolute; the Host resolves it against the root it holds for the
	// Session.
	ScopeSession FileAddressScope = "session"
	// ScopeAbsolute: `dsh-resource://file/absolute/<path>` names a file by
	// its absolute path with the leading `/` dropped (Windows
	// `…/absolute/C:/x/y.txt`; a UNC path keeps an empty first segment,
	// `…/absolute//server/share/x.txt`). It carries no Session.
	ScopeAbsolute FileAddressScope = "absolute"
)

// FileAddress is a file resource address, in one of two scopes. Every id and
// path segment is component-encoded, so a name carrying `#`, `?`, or a space
// survives the round trip; `:` stays literal so a drive letter reads as
// written.
type FileAddress struct {
	Scope FileAddressScope `json:"scope"`
	// SessionID is the Session whose Host workspace resolves the path
	// (session scope only).
	SessionID string `json:"sessionId,omitempty"`
	// Path: session scope — absolute or workspace-relative `/`-separated
	// path, empty for the workspace root itself; absolute scope — `/a/b` on
	// POSIX, `C:/a/b` for a Windows drive, `//server/share/a` for UNC.
	Path string `json:"path"`
}

// fileAddressPrefix is the scheme and type every file address opens with.
const fileAddressPrefix = "dsh-resource://file/"

// encodeSegment component-encodes one id or path segment, keeping `:` literal
// for drive letters.
func encodeSegment(segment string) string {
	return strings.ReplaceAll(EncodeURIComponent(segment), "%3A", ":")
}

// encodePath encodes a `/`-separated path segment by segment.
func encodePath(path string) string {
	segments := strings.Split(path, "/")
	for i, segment := range segments {
		segments[i] = encodeSegment(segment)
	}
	return strings.Join(segments, "/")
}

var driveSegment = regexp.MustCompile(`^[A-Za-z]:$`)

var leadingDotSlashes = regexp.MustCompile(`^(?:\./)+`)

// SessionFileAddress builds the address of a file read through one Session.
// Backslashes are normalized to `/`, and leading `./` prefixes are dropped.
func SessionFileAddress(sessionID, path string) string {
	normalized := leadingDotSlashes.ReplaceAllString(strings.ReplaceAll(path, `\`, "/"), "")
	return fileAddressPrefix + "session/" + encodeSegment(sessionID) + "/" + encodePath(normalized)
}

// AbsoluteFileAddress builds the address of a file by its absolute path.
// Backslashes are normalized to `/` and the leading `/` is dropped, except
// that a UNC path (`\\server\share`) keeps one empty first segment.
func AbsoluteFileAddress(path string) string {
	normalized := strings.ReplaceAll(path, `\`, "/")
	unc := strings.HasPrefix(normalized, "//")
	absolute := strings.TrimLeft(normalized, "/")
	prefix := ""
	if unc {
		prefix = "/"
	}
	return fileAddressPrefix + "absolute/" + prefix + encodePath(absolute)
}

func decodeAll(segments []string) ([]string, bool) {
	out := make([]string, len(segments))
	for i, segment := range segments {
		decoded, err := DecodeURIComponent(segment)
		if err != nil {
			return nil, false
		}
		out[i] = decoded
	}
	return out, true
}

// ParseFileAddress reads a file address back into its parts without resolving
// `.` or `..`. Query and fragment suffixes are ignored; encoded path segments
// are decoded. It returns false when the string is not a
// `dsh-resource://file/` URI in a known scope with a path, or a segment is
// not validly encoded.
func ParseFileAddress(address string) (FileAddress, bool) {
	if !strings.HasPrefix(address, fileAddressPrefix) {
		return FileAddress{}, false
	}
	body := address[len(fileAddressPrefix):]
	if end := strings.IndexAny(body, "?#"); end >= 0 {
		body = body[:end]
	}
	parts := strings.Split(body, "/")
	scope, rest := parts[0], parts[1:]
	switch scope {
	case "session":
		if len(rest) == 0 || rest[0] == "" || len(rest) == 1 {
			return FileAddress{}, false
		}
		id, err := DecodeURIComponent(rest[0])
		if err != nil {
			return FileAddress{}, false
		}
		segments, ok := decodeAll(rest[1:])
		if !ok {
			return FileAddress{}, false
		}
		return FileAddress{Scope: ScopeSession, SessionID: id, Path: strings.Join(segments, "/")}, true
	case "absolute":
		// An empty first segment with more behind it is a UNC path's `//`;
		// alone it is no path.
		unc := len(rest) > 1 && rest[0] == ""
		raw := rest
		if unc {
			raw = rest[1:]
		}
		segments, ok := decodeAll(raw)
		if !ok || len(segments) == 0 || segments[0] == "" {
			return FileAddress{}, false
		}
		joined := strings.Join(segments, "/")
		if unc {
			return FileAddress{Scope: ScopeAbsolute, Path: "//" + joined}, true
		}
		if driveSegment.MatchString(segments[0]) {
			return FileAddress{Scope: ScopeAbsolute, Path: joined}, true
		}
		return FileAddress{Scope: ScopeAbsolute, Path: "/" + joined}, true
	}
	return FileAddress{}, false
}
