// Port of DSH packages/util/file-drag/src/index.ts.
//
// File export naming, browser transfer token type, and native byte-or-resource
// requests.

package filedrag

import (
	"context"
	"regexp"
	"strings"
	"unicode/utf8"
)

// FileDragTokenType is the browser transfer token type; original bytes stay
// with the application owner.
const FileDragTokenType = "application/x-dsh-file"

// FileDragHandle is an opaque preparation identity, minted and resolved only
// by the desktop main process.
type FileDragHandle string

// FileDragRequestID is a caller-minted identity for cancelling a native
// preparation before it returns a handle.
type FileDragRequestID string

// DragFileName is the caller-supplied export naming, shared by Web and
// Desktop. Empty strings stand for DSH's absent fields.
type DragFileName struct {
	Name            string `json:"name,omitempty"`
	MediaType       string `json:"mediaType"`
	OutputExtension string `json:"outputExtension,omitempty"`
}

// DesktopFileSourceKind selects how native preparation obtains the bytes.
type DesktopFileSourceKind string

// Desktop file source kinds.
const (
	SourceBytes    DesktopFileSourceKind = "bytes"
	SourceResource DesktopFileSourceKind = "resource"
)

// DesktopFileSource is what native preparation copies (bytes) or asks the
// Host to authorize borrowing (a resource address).
type DesktopFileSource struct {
	DragFileName
	Kind DesktopFileSourceKind `json:"kind"`
	// Bytes is set for SourceBytes.
	Bytes []byte `json:"bytes,omitempty"`
	// Address, Sha256 and Size describe a SourceResource.
	Address string `json:"address,omitempty"`
	Sha256  string `json:"sha256,omitempty"`
	Size    *int64 `json:"size,omitempty"`
}

// DesktopFileDrag is the native file-drag operations; no request accepts a
// raw renderer filesystem path.
type DesktopFileDrag interface {
	// Prepare returns a handle, or ok=false when the resource needs a byte
	// copy.
	Prepare(ctx context.Context, source DesktopFileSource, requestID FileDragRequestID) (handle FileDragHandle, ok bool, err error)
	// Cancel cancels unfinished preparation and releases its unused resources.
	Cancel(requestID FileDragRequestID)
	// Start reports whether the OS accepted the drag.
	Start(ctx context.Context, handle FileDragHandle) (bool, error)
	// Release releases unused preparation; OS-delivered temporary files
	// receive a bounded read grace period.
	Release(handle FileDragHandle)
}

var (
	unsafeNameChars    = regexp.MustCompile(`[<>:"/\\|?*\x00-\x1f]`)
	edgeDotsAndSpaces  = regexp.MustCompile(`^[. ]+|[. ]+$`)
	leadingDot         = regexp.MustCompile(`^\.`)
	nonExtensionChars  = regexp.MustCompile(`(?i)[^a-z\d_-]`)
	reservedDeviceName = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[1-9¹²³]|lpt[1-9¹²³])(?:\.|$)`)
)

// truncateUTF8 keeps whole characters of value up to budget UTF-8 bytes.
func truncateUTF8(value string, budget int) string {
	end := 0
	for end < len(value) {
		_, size := utf8.DecodeRuneInString(value[end:])
		if size > budget {
			break
		}
		budget -= size
		end += size
	}
	return value[:end]
}

// ResolveDragFileName resolves one platform-safe export filename. An explicit
// suffix wins; compatible suffixes survive. A known conflicting suffix is
// replaced from MIME; unknown MIME never rejects a supplied name. The result is
// bounded to 255 UTF-8 bytes without cutting off its (≤ 32-byte) extension.
func ResolveDragFileName(request DragFileName) string {
	name := request.Name
	if name == "" {
		name = "file"
	}
	clean := edgeDotsAndSpaces.ReplaceAllString(unsafeNameChars.ReplaceAllString(name, "_"), "")
	if clean == "" {
		clean = "file"
	}
	dot := strings.LastIndex(clean, ".")
	suffix := ""
	if dot >= 0 {
		suffix = clean[dot+1:]
	}
	declared, _, _ := strings.Cut(request.MediaType, ";")
	declared = strings.ToLower(strings.TrimSpace(declared))
	preferred, hasPreferred := mimeGetExtension(declared)
	explicit := nonExtensionChars.ReplaceAllString(leadingDot.ReplaceAllString(request.OutputExtension, ""), "")
	compatible := mimeGetAllExtensions(declared)[strings.ToLower(suffix)]
	extension := explicit
	if extension == "" {
		if suffix == "" || (hasPreferred && !compatible) {
			extension = preferred
		} else {
			extension = suffix
		}
	}
	if extension != "" {
		if dot >= 0 {
			clean = clean[:dot]
		}
		clean += "." + extension
	}
	if reservedDeviceName.MatchString(clean) {
		clean = "_" + clean
	}
	finalDot := strings.LastIndex(clean, ".")
	tail, base := "", clean
	if finalDot >= 0 {
		tail, base = clean[finalDot:], clean[:finalDot]
	}
	extensionTail := truncateUTF8(tail, 32)
	return truncateUTF8(base, 255-len(extensionTail)) + extensionTail
}
