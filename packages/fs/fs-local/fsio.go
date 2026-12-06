// Port of DSH packages/fs/fs-local/src/fsio.ts.
//
// Cordis-free local filesystem mechanics. This provider layer returns
// validated UTF-8 text, streams large files, and rejects binary data; line
// windows belong to `dsh-tool-fs`. Writes stage an exclusive owner-only file
// in a private sibling directory and atomically publish it.

package fslocal

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	iofs "io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"unicode/utf8"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
)

const binarySampleBytes = 8192

// Bound one non-abortable read so cancellation is observed between chunks.
const diffBasisReadChunkBytes = 64 * 1024

// streamChunkBytes is Node's default createReadStream highWaterMark.
const streamChunkBytes = 64 * 1024

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

func aborted(ctx context.Context) bool { return ctx != nil && ctx.Err() != nil }

func throwIfAborted(ctx context.Context, verb string) error {
	if aborted(ctx) {
		return dshfs.NewFsError(verb+" aborted", "FS_ABORTED", nil)
	}
	return nil
}

func isFsError(err error) (*dshfs.FsError, bool) {
	var typed *dshfs.FsError
	if errors.As(err, &typed) {
		return typed, true
	}
	return nil, false
}

// FsIoInternals is the test hook that lets specs pin the atomic-write temp
// names, override native boundaries, and observe the staged temp file before
// publication. Nil members use the native behavior.
type FsIoInternals struct {
	// Platform overrides the host platform (`runtime.GOOS` spelled as Node's
	// `process.platform`, e.g. "win32") for native-publication unit coverage.
	Platform string
	// TempDirName overrides the generated private staging-dir name (relative to the target dir).
	TempDirName func(writePath string) string
	// TempName overrides the generated temp-file name (relative to the private staging dir).
	TempName func(writePath string) string
	// CopyFileDacl overrides the Win32 DACL copy boundary.
	CopyFileDacl func(source, destination string) error
	// ReplaceFile overrides the Win32 security-preserving replacement boundary.
	ReplaceFile func(replaced, replacement string) error
	// LinkFile overrides the hard-link no-replace publication boundary.
	LinkFile func(existingPath, newPath string) error
	// InspectPublicationTarget overrides target inspection after guarded publication fails.
	InspectPublicationTarget func(path string) (iofs.FileInfo, error)
	// InspectBeforeMutation observes the final cancellable checkpoint before delete or move commits.
	InspectBeforeMutation func(target LocalTarget) error
	// RemoveFile overrides non-recursive source removal for delete and move failures.
	RemoveFile func(path string) error
	// RemoveStagingDir overrides staging-directory removal for commit-point failure coverage.
	RemoveStagingDir func(stagingDir string) error
	// InspectTemp runs after the temp file is written/synced but before final chmod+publication.
	InspectTemp func(stagingDir, tempPath string) error
	// InspectReadBytesAfterStat runs after raw-read stat preflight and before bounded content I/O.
	InspectReadBytesAfterStat func(target LocalTarget) error
}

// LocalTarget is a resolved local path: the absolute path shown to callers
// (DisplayPath) and its realpath identity (TargetKey, also the I/O path).
type LocalTarget = dshfs.FsTarget

// PathInfo is the result of probing a path: nil when it does not exist.
// Type is `file`, `directory`, or `other`.
type PathInfo struct {
	Version dshfs.FsVersion
	Mode    uint32
	Type    string
	Size    int64
}

// PathLinkInfo is the result of probing a path without following the final
// symlink component; Type may also be `symlink`.
type PathLinkInfo = PathInfo

// LocalDirEntry is one local directory child with a resolved target and
// cheap metadata.
type LocalDirEntry struct {
	Name    string
	Type    string
	Target  LocalTarget
	Version *dshfs.FsVersion
	Size    *int64
}

// hostPlatform is Node's `process.platform` for the running OS.
func hostPlatform() string {
	if runtime.GOOS == "windows" {
		return "win32"
	}
	return runtime.GOOS
}

// ExpandHomePrefix replaces a leading `~` with the host user's home
// directory in a caller-supplied path. `~/` is recognized on every platform
// and `~\` only on Windows; `~user` and later `~` segments stay literal. The
// rest of the spelling is kept so parent traversal still resolves physically.
func ExpandHomePrefix(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") || (runtime.GOOS == "windows" && strings.HasPrefix(path, `~\`)) {
		home, _ := os.UserHomeDir()
		return home + path[1:]
	}
	return path
}

var parentSegment = regexp.MustCompile(`(?:^|[\\/])\.\.(?:[\\/]|$)`)

// LocalDisplayPath anchors a path using native drive semantics and POSIX
// physical parent traversal: the absolute display spelling shared by target
// resolution and no-follow metadata.
func LocalDisplayPath(cwd, path string) string {
	if runtime.GOOS == "windows" {
		return resolvePath(cwd, path)
	}
	absoluteCwd := cwd
	if !filepath.IsAbs(cwd) {
		wd, _ := os.Getwd()
		absoluteCwd = wd + string(filepath.Separator) + cwd
	}
	raw := path
	if !filepath.IsAbs(path) {
		raw = absoluteCwd + string(filepath.Separator) + path
	}
	if parentSegment.MatchString(raw) {
		return raw
	}
	return resolvePath(cwd, path)
}

// resolvePath is Node's `path.resolve(cwd, path)`.
func resolvePath(cwd, path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	if runtime.GOOS == "windows" && filepath.VolumeName(path) != "" {
		// Drive-relative (`C:foo`): resolve against that drive's cwd.
		abs, err := filepath.Abs(path)
		if err == nil {
			return abs
		}
	}
	base, err := filepath.Abs(cwd)
	if err != nil {
		base = filepath.Clean(cwd)
	}
	return filepath.Join(base, path)
}

// nodeDirname is Node's `path.dirname`: lexical, with no normalization of
// `..` segments (filepath.Dir would clean them away).
func nodeDirname(path string) string {
	if runtime.GOOS == "windows" {
		return filepath.Dir(path)
	}
	if path == "" {
		return "."
	}
	hasRoot := path[0] == '/'
	end := -1
	matchedSlash := true
	for i := len(path) - 1; i >= 1; i-- {
		if path[i] == '/' {
			if !matchedSlash {
				end = i
				break
			}
		} else {
			matchedSlash = false
		}
	}
	if end == -1 {
		if hasRoot {
			return "/"
		}
		return "."
	}
	if hasRoot && end == 1 {
		return "//"
	}
	return path[:end]
}

// nodeBasename is Node's `path.basename` (trailing separators ignored).
func nodeBasename(path string) string {
	if runtime.GOOS == "windows" {
		return filepath.Base(path)
	}
	trimmed := strings.TrimRight(path, "/")
	if trimmed == "" {
		return ""
	}
	return trimmed[strings.LastIndexByte(trimmed, '/')+1:]
}

func isENOENT(err error) bool  { return errnoCode(err) == "ENOENT" }
func isENOTDIR(err error) bool { return errnoCode(err) == "ENOTDIR" }
func isEEXIST(err error) bool  { return errnoCode(err) == "EEXIST" }
func isPermissionError(err error) bool {
	code := errnoCode(err)
	return code == "EACCES" || code == "EPERM"
}

// errnoCode is the Node-style errno `code` of a host failure ("" when none).
func errnoCode(err error) string {
	if err == nil {
		return ""
	}
	var coder dshfs.ErrnoCoder
	if errors.As(err, &coder) {
		return coder.ErrnoCode()
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return errnoName(errno)
	}
	switch {
	case errors.Is(err, iofs.ErrNotExist):
		return "ENOENT"
	case errors.Is(err, iofs.ErrExist):
		return "EEXIST"
	case errors.Is(err, iofs.ErrPermission):
		return "EACCES"
	}
	return ""
}

// errnoError carries a Node-style errno code on a Go failure so dsh-fs
// classification sees the same codes Node reports.
type errnoError struct {
	err  error
	code string
}

func (e *errnoError) Error() string     { return e.err.Error() }
func (e *errnoError) Unwrap() error     { return e.err }
func (e *errnoError) ErrnoCode() string { return e.code }

func withErrno(err error) error {
	if err == nil {
		return nil
	}
	if _, ok := isFsError(err); ok {
		return err
	}
	if code := errnoCode(err); code != "" {
		return &errnoError{err: err, code: code}
	}
	return err
}

func fsErrorFromErrno(operation, displayPath string, err error) error {
	return dshfs.FsErrorFromErrno(operation, displayPath, withErrno(err))
}

func readFile(absolutePath, displayPath, verb string, ctx context.Context) ([]byte, error) {
	data, err := os.ReadFile(absolutePath)
	if err != nil {
		if aborted(ctx) {
			return nil, dshfs.NewFsError(verb+" aborted", "FS_ABORTED", nil)
		}
		return nil, fsErrorFromErrno(verb, displayPath, err)
	}
	return data, nil
}

// ResolveLocalTarget resolves a path to its absolute display path and
// realpath identity. For a missing target, it realpaths the nearest existing
// ancestor and appends the missing suffix, preserving identity across
// symlinked ancestors before and after creation. An empty/whitespace-only
// path fails FS_NOT_FOUND.
func ResolveLocalTarget(cwd, path string) (LocalTarget, error) {
	if strings.TrimSpace(path) == "" {
		return LocalTarget{}, dshfs.NewFsError("file_path must be a non-empty string", "FS_NOT_FOUND", nil)
	}
	displayPath := LocalDisplayPath(cwd, path)
	real, err := realpathNative(displayPath)
	if err == nil {
		return LocalTarget{DisplayPath: displayPath, TargetKey: dshfs.FsTargetKey(real)}, nil
	}
	if isENOTDIR(err) {
		return LocalTarget{}, dshfs.NewFsError(fmt.Sprintf("cannot resolve %q: a parent path segment is not a directory", displayPath), "FS_NOT_FOUND", nil)
	}
	if !isENOENT(err) {
		return LocalTarget{}, fsErrorFromErrno("resolve", displayPath, err)
	}
	// File absent: realpath the nearest existing ancestor and re-append the
	// missing suffix, so the key is stable across creation of those dirs.
	missing := []string{nodeBasename(displayPath)}
	ancestor := nodeDirname(displayPath)
	for {
		realAncestor, err := realpathNative(ancestor)
		if err == nil {
			if slices.Contains(missing, "..") {
				return LocalTarget{}, dshfs.NewFsError(fmt.Sprintf("cannot resolve %q: parent traversal crosses a missing directory", displayPath), "FS_NOT_FOUND", nil)
			}
			if runtime.GOOS == "windows" {
				// Windows reports ENOENT for `regular-file/child`: restore the distinction.
				parentInfo, statErr := os.Stat(realAncestor)
				if statErr == nil && !parentInfo.IsDir() {
					return LocalTarget{}, dshfs.NewFsError(fmt.Sprintf("cannot resolve %q: a parent path segment is not a directory", displayPath), "FS_NOT_FOUND", nil)
				}
				if statErr != nil {
					return LocalTarget{}, fsErrorFromErrno("resolve", displayPath, statErr)
				}
			}
			return LocalTarget{DisplayPath: displayPath, TargetKey: dshfs.FsTargetKey(filepath.Join(append([]string{realAncestor}, missing...)...))}, nil
		}
		if !isENOENT(err) {
			return LocalTarget{}, fsErrorFromErrno("resolve", displayPath, err)
		}
		parent := nodeDirname(ancestor)
		if parent == ancestor {
			return LocalTarget{DisplayPath: displayPath, TargetKey: dshfs.FsTargetKey(displayPath)}, nil
		}
		missing = append([]string{nodeBasename(ancestor)}, missing...)
		ancestor = parent
	}
}

func probeStats(absolutePath string, follow bool) (*rawStat, error) {
	info, err := statPath(absolutePath, follow)
	if err != nil {
		// ENOENT and ENOTDIR both mean the target is absent; any other
		// metadata failure is a real permission/IO fault.
		if !isENOENT(err) && !isENOTDIR(err) {
			return nil, fsErrorFromErrno("stat", absolutePath, err)
		}
		return nil, nil
	}
	return info, nil
}

func (s *rawStat) version() dshfs.FsVersion {
	return dshfs.FsVersion(fmt.Sprintf("%d:%d:%d:%d:%d", s.dev, s.ino, s.size, s.mtimeNs, s.ctimeNs))
}

func pathType(s *rawStat) string {
	switch s.kind {
	case kindFile:
		return "file"
	case kindDirectory:
		return "directory"
	}
	return "other"
}

func pathLinkType(s *rawStat) string {
	if s.kind == kindSymlink {
		return "symlink"
	}
	return pathType(s)
}

// Probe probes a path (following symlinks) for its version, mode, type, and
// size; nil when the path — or a parent segment — does not exist.
func Probe(absolutePath string) (*PathInfo, error) {
	info, err := probeStats(absolutePath, true)
	if err != nil || info == nil {
		return nil, err
	}
	return &PathInfo{Version: info.version(), Mode: info.mode & 0o777, Type: pathType(info), Size: info.size}, nil
}

// ProbeNoFollow probes a path without following the final symlink component.
func ProbeNoFollow(absolutePath string) (*PathLinkInfo, error) {
	info, err := probeStats(absolutePath, false)
	if err != nil || info == nil {
		return nil, err
	}
	return &PathLinkInfo{Version: info.version(), Mode: info.mode & 0o777, Type: pathLinkType(info), Size: info.size}, nil
}

// --- Directory listing ---

var (
	collatorMu sync.Mutex
	collator   = collate.New(language.Und)
)

// localeCompare is `String.prototype.localeCompare` (ICU root collation).
func localeCompare(a, b string) int {
	collatorMu.Lock()
	defer collatorMu.Unlock()
	return collator.CompareString(a, b)
}

func resolveListedChildTarget(parent LocalTarget, name string) (LocalTarget, error) {
	identity, err := ResolveLocalTarget(string(parent.TargetKey), name)
	if err != nil {
		return LocalTarget{}, err
	}
	return LocalTarget{DisplayPath: LocalDisplayPath(parent.DisplayPath, name), TargetKey: identity.TargetKey}, nil
}

// ListDirectory lists direct children of a directory in stable name order.
// Each child includes a resolved target plus stat metadata when still
// available; file contents are never read.
func ListDirectory(ctx context.Context, target LocalTarget) ([]LocalDirEntry, error) {
	if err := throwIfAborted(ctx, "list"); err != nil {
		return nil, err
	}
	info, err := Probe(string(target.TargetKey))
	if err != nil {
		return nil, fsErrorFromErrno("list", target.DisplayPath, err)
	}
	if info == nil {
		return nil, dshfs.NewFsError(fmt.Sprintf("cannot list %q: not found", target.DisplayPath), "FS_NOT_FOUND", nil)
	}
	if info.Type != "directory" {
		return nil, dshfs.NewFsError(fmt.Sprintf("cannot list %q: not a directory", target.DisplayPath), "FS_NOT_DIRECTORY", nil)
	}
	entries, err := os.ReadDir(string(target.TargetKey))
	if err != nil {
		return nil, fsErrorFromErrno("list", target.DisplayPath, err)
	}
	if err := throwIfAborted(ctx, "list"); err != nil {
		return nil, err
	}
	names := make([]string, len(entries))
	for i, entry := range entries {
		names[i] = entry.Name()
	}
	slices.SortStableFunc(names, localeCompare)
	result := make([]LocalDirEntry, 0, len(names))
	for _, name := range names {
		if err := throwIfAborted(ctx, "list"); err != nil {
			return nil, err
		}
		childTarget, err := resolveListedChildTarget(target, name)
		var childInfo *PathInfo
		if err == nil {
			childInfo, err = Probe(string(childTarget.TargetKey))
		}
		if err != nil {
			return nil, fsErrorFromErrno("list", LocalDisplayPath(target.DisplayPath, name), err)
		}
		entry := LocalDirEntry{Name: name, Type: "other", Target: childTarget}
		if childInfo != nil {
			entry.Type = childInfo.Type
			version := childInfo.Version
			entry.Version = &version
			if childInfo.Type == "file" {
				size := childInfo.Size
				entry.Size = &size
			}
		}
		result = append(result, entry)
		if err := throwIfAborted(ctx, "list"); err != nil {
			return nil, err
		}
	}
	return result, nil
}

// --- Reading ---

func notTextError(verb, displayPath string) error {
	return dshfs.NewFsError(fmt.Sprintf("cannot %s %q: invalid UTF-8 text", verb, displayPath), "FS_NOT_TEXT", nil)
}

// decodeUTF8 is `new TextDecoder('utf-8', { fatal: true }).decode(buffer)`:
// a leading BOM is consumed and invalid UTF-8 (including encoded
// surrogates) fails.
func decodeUTF8(buffer []byte, verb, displayPath string) (string, error) {
	buffer = bytes.TrimPrefix(buffer, utf8BOM)
	if !utf8.Valid(buffer) {
		return "", notTextError(verb, displayPath)
	}
	return string(buffer), nil
}

func statRegularFile(ctx context.Context, target LocalTarget, verb string) (iofs.FileInfo, error) {
	if err := throwIfAborted(ctx, verb); err != nil {
		return nil, err
	}
	info, err := os.Stat(string(target.TargetKey))
	if err != nil {
		return nil, fsErrorFromErrno(verb, target.DisplayPath, err)
	}
	if !info.Mode().IsRegular() {
		return nil, dshfs.NewFsError(fmt.Sprintf("cannot %s %q: not a regular file", verb, target.DisplayPath), "FS_NOT_REGULAR_FILE", nil)
	}
	return info, nil
}

// ReadWholeText reads a whole regular UTF-8 text file into a single decoded
// string. It rejects non-regular files, invalid UTF-8, and NUL-byte binary
// samples.
func ReadWholeText(ctx context.Context, target LocalTarget) (string, error) {
	if _, err := statRegularFile(ctx, target, "read"); err != nil {
		return "", err
	}
	raw, err := readFile(string(target.TargetKey), target.DisplayPath, "read", ctx)
	if err != nil {
		return "", err
	}
	if err := throwIfAborted(ctx, "read"); err != nil {
		return "", err
	}
	if bytes.IndexByte(raw[:min(len(raw), binarySampleBytes)], 0) >= 0 {
		return "", dshfs.NewFsError(fmt.Sprintf("cannot read %q: binary file", target.DisplayPath), "FS_NOT_TEXT", nil)
	}
	return decodeUTF8(raw, "read", target.DisplayPath)
}

// readStreamError maps a failure while reading an opened stream.
func readStreamError(ctx context.Context, displayPath string, err error) error {
	if _, ok := isFsError(err); ok {
		return err
	}
	if aborted(ctx) {
		return dshfs.NewFsError("read aborted", "FS_ABORTED", nil)
	}
	return fsErrorFromErrno("read", displayPath, err)
}

// ReadWholeBytes reads a whole regular file as raw bytes with no decoding or
// binary rejection. maxBytes bounds the complete content: the stat size
// short-circuits an oversized file before any content I/O, and the read
// takes at most one byte beyond the cap.
func ReadWholeBytes(ctx context.Context, target LocalTarget, maxBytes int64, internals *FsIoInternals) ([]byte, error) {
	info, err := statRegularFile(ctx, target, "read")
	if err != nil {
		return nil, err
	}
	if info.Size() > maxBytes {
		return nil, dshfs.NewFsError(fmt.Sprintf("cannot read %q: %d bytes exceeds the %d-byte limit", target.DisplayPath, info.Size(), maxBytes), "FS_TOO_LARGE", nil)
	}
	if internals != nil && internals.InspectReadBytesAfterStat != nil {
		if err := internals.InspectReadBytesAfterStat(target); err != nil {
			return nil, err
		}
	}
	file, err := os.Open(string(target.TargetKey))
	if err != nil {
		return nil, readStreamError(ctx, target.DisplayPath, err)
	}
	defer file.Close()
	var out bytes.Buffer
	chunk := make([]byte, streamChunkBytes)
	limit := maxBytes + 1
	for {
		if aborted(ctx) {
			return nil, dshfs.NewFsError("read aborted", "FS_ABORTED", nil)
		}
		want := int64(len(chunk))
		if remaining := limit - int64(out.Len()); remaining < want {
			want = remaining
		}
		if want <= 0 {
			break
		}
		n, err := file.Read(chunk[:want])
		out.Write(chunk[:n])
		if int64(out.Len()) > maxBytes {
			return nil, dshfs.NewFsError(fmt.Sprintf("cannot read %q: content exceeds the %d-byte limit", target.DisplayPath, maxBytes), "FS_TOO_LARGE", nil)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, readStreamError(ctx, target.DisplayPath, err)
		}
	}
	return out.Bytes(), nil
}

// ReadByteWindow reads the bytes at `[offset, offset + length)` of a regular
// file with no decoding or binary rejection; a window at or past the end is
// empty.
func ReadByteWindow(ctx context.Context, target LocalTarget, window dshfs.ByteRange) ([]byte, error) {
	if _, err := statRegularFile(ctx, target, "read"); err != nil {
		return nil, err
	}
	if window.Length == 0 {
		return []byte{}, nil
	}
	file, err := os.Open(string(target.TargetKey))
	if err != nil {
		return nil, readStreamError(ctx, target.DisplayPath, err)
	}
	defer file.Close()
	out := make([]byte, 0, min(window.Length, streamChunkBytes))
	chunk := make([]byte, streamChunkBytes)
	position := window.Offset
	end := window.Offset + window.Length
	for position < end {
		if aborted(ctx) {
			return nil, dshfs.NewFsError("read aborted", "FS_ABORTED", nil)
		}
		want := min(int64(len(chunk)), end-position)
		n, err := file.ReadAt(chunk[:want], position)
		out = append(out, chunk[:n]...)
		position += int64(n)
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, readStreamError(ctx, target.DisplayPath, err)
		}
	}
	return out, nil
}

// StreamWholeText streams a whole regular UTF-8 text file as decoded text
// chunks: the same text semantics as ReadWholeText (regular-file check,
// binary/NUL rejection, cross-chunk UTF-8 decoding), without holding the
// whole file in memory. As in DSH (an async generator), nothing is opened
// until iteration starts; failures end the iteration.
func StreamWholeText(ctx context.Context, target LocalTarget) dshfs.TextStream {
	return func(yield func(string, error) bool) {
		if _, err := statRegularFile(ctx, target, "read"); err != nil {
			yield("", err)
			return
		}
		file, err := os.Open(string(target.TargetKey))
		if err != nil {
			yield("", readStreamError(ctx, target.DisplayPath, err))
			return
		}
		defer file.Close()
		decoder := streamDecoder{}
		sampledBytes := 0
		chunk := make([]byte, streamChunkBytes)
		for {
			if aborted(ctx) {
				yield("", dshfs.NewFsError("read aborted", "FS_ABORTED", nil))
				return
			}
			n, readErr := file.Read(chunk)
			if n > 0 {
				data := chunk[:n]
				if sampledBytes < binarySampleBytes {
					sample := data[:min(len(data), binarySampleBytes-sampledBytes)]
					if bytes.IndexByte(sample, 0) >= 0 {
						yield("", dshfs.NewFsError(fmt.Sprintf("cannot read %q: binary file", target.DisplayPath), "FS_NOT_TEXT", nil))
						return
					}
					sampledBytes += len(sample)
				}
				text, ok := decoder.decode(data, false)
				if !ok {
					yield("", notTextError("read", target.DisplayPath))
					return
				}
				if !yield(text, nil) {
					return
				}
			}
			if readErr == io.EOF {
				break
			}
			if readErr != nil {
				yield("", readStreamError(ctx, target.DisplayPath, readErr))
				return
			}
		}
		text, ok := decoder.decode(nil, true)
		if !ok {
			yield("", notTextError("read", target.DisplayPath))
			return
		}
		yield(text, nil)
	}
}

// streamDecoder is a fatal streaming UTF-8 TextDecoder: incomplete trailing
// sequences carry into the next chunk and a leading BOM is consumed.
type streamDecoder struct {
	carry      []byte
	bomChecked bool
}

func (d *streamDecoder) decode(chunk []byte, final bool) (string, bool) {
	data := append(d.carry, chunk...)
	d.carry = nil
	if !d.bomChecked {
		if len(data) < len(utf8BOM) && !final && bytes.HasPrefix(utf8BOM, data) {
			d.carry = data
			return "", true
		}
		d.bomChecked = true
		data = bytes.TrimPrefix(data, utf8BOM)
	}
	if !final {
		// Hold back an incomplete trailing sequence.
		cut := len(data)
		for back := 1; back <= utf8.UTFMax-1 && back <= len(data); back++ {
			b := data[len(data)-back]
			if utf8.RuneStart(b) {
				if !utf8.FullRune(data[len(data)-back:]) {
					cut = len(data) - back
				}
				break
			}
		}
		d.carry = append([]byte(nil), data[cut:]...)
		data = data[:cut]
	}
	if !utf8.Valid(data) {
		return "", false
	}
	return string(data), true
}

// --- Writing ---

func errorMessage(err error) string { return err.Error() }

func removeStagingDirOrThrow(stagingDir string, originalError error, removeStagingDir func(string) error) error {
	if cleanupErr := removeStagingDir(stagingDir); cleanupErr != nil {
		return dshfs.NewFsError(fmt.Sprintf("write failed (%s) and temp cleanup failed (%s)", errorMessage(originalError), errorMessage(cleanupErr)), "FS_NOT_FOUND", originalError)
	}
	return originalError
}

func guardedCreateFailure(err error, absolutePath, displayPath string, inspectPublicationTarget func(string) (iofs.FileInfo, error)) error {
	existing, metadataErr := inspectPublicationTarget(absolutePath)
	if metadataErr != nil {
		existing = nil
		if !isENOENT(metadataErr) && !isENOTDIR(metadataErr) {
			return dshfs.NewFsError(fmt.Sprintf("cannot write %q: %s", displayPath, errorMessage(metadataErr)), "FS_IO_ERROR", metadataErr)
		}
	}
	// Link errno values vary by platform and filesystem. Inspect the target
	// entry after failure so a collision is not confused with missing
	// hard-link support.
	if existing != nil {
		if !existing.Mode().IsRegular() {
			return dshfs.NewFsError(fmt.Sprintf("cannot write %q: not a regular file", displayPath), "FS_NOT_REGULAR_FILE", err)
		}
		return dshfs.NewFsError(fmt.Sprintf("cannot overwrite existing %q without reading it first", displayPath), "FS_NOT_OBSERVED", err)
	}
	if isEEXIST(err) {
		return dshfs.NewFsError(fmt.Sprintf("cannot overwrite existing %q without reading it first", displayPath), "FS_NOT_OBSERVED", err)
	}
	return dshfs.NewFsError(fmt.Sprintf("cannot write %q: %s", displayPath, errorMessage(err)), "FS_IO_ERROR", err)
}

// writeIoError preserves typed failures and defects; it maps host write
// errors for filesystem consumers.
func writeIoError(path string, err error) error {
	if _, ok := isFsError(err); ok {
		return err
	}
	if isPermissionError(err) {
		return dshfs.NewFsError(fmt.Sprintf("cannot write %q: permission denied", path), "FS_PERMISSION_DENIED", withErrno(err))
	}
	if errnoCode(err) != "" {
		return dshfs.NewFsError(fmt.Sprintf("cannot write %q: %s", path, err.Error()), "FS_IO_ERROR", withErrno(err))
	}
	return err
}

// WriteOptions are WriteFileAtomic options.
type WriteOptions struct {
	// DisplayPath names the target in diagnostics (defaults to the absolute path).
	DisplayPath string
	// CreateIfAbsent publishes with a hard-link no-replace primitive, so a
	// concurrent creator's file is preserved and this write is rejected with
	// FS_NOT_OBSERVED.
	CreateIfAbsent bool
	// ExistingDestination states whether Windows must preserve destination
	// security; nil defaults to mode presence.
	ExistingDestination *bool
}

func randomUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// WriteFileAtomic atomically replaces a file through a private, synced
// staging file in the same directory. POSIX protects the staging directory
// and file with 0o700 and 0o600. A new Windows file inherits the destination
// directory's DACL; a replacement copies the existing target's DACL onto the
// empty temp before writing and preserves the target descriptor at
// publication. Host write errors become FsError: permission refusals use
// FS_PERMISSION_DENIED and other I/O uses FS_IO_ERROR. mode nil retains the
// new-file default; ctx is checked before final publication.
func WriteFileAtomic(ctx context.Context, absolutePath string, content []byte, mode *uint32, internals *FsIoInternals, options WriteOptions) (err error) {
	if internals == nil {
		internals = &FsIoInternals{}
	}
	displayPath := options.DisplayPath
	if displayPath == "" {
		displayPath = absolutePath
	}
	existingDestination := mode != nil
	if options.ExistingDestination != nil {
		existingDestination = *options.ExistingDestination
	}
	if err := throwIfAborted(ctx, "write"); err != nil {
		return err
	}
	directory := filepath.Dir(absolutePath)
	if err := os.MkdirAll(directory, 0o777); err != nil {
		return writeIoError(displayPath, err)
	}
	if err := throwIfAborted(ctx, "write"); err != nil {
		return err
	}
	base := filepath.Base(absolutePath)
	stagingDirName := fmt.Sprintf(".%s.%d.%s.tmpdir", base, os.Getpid(), randomUUID())
	if internals.TempDirName != nil {
		stagingDirName = internals.TempDirName(absolutePath)
	}
	stagingDir := filepath.Join(directory, stagingDirName)
	tempName := base + ".tmp"
	if internals.TempName != nil {
		tempName = internals.TempName(absolutePath)
	}
	tempPath := filepath.Join(stagingDir, tempName)
	platform := internals.Platform
	if platform == "" {
		platform = hostPlatform()
	}
	copyFileDacl := internals.CopyFileDacl
	if copyFileDacl == nil {
		copyFileDacl = CopyFileDaclWin32
	}
	replaceFile := internals.ReplaceFile
	if replaceFile == nil {
		replaceFile = ReplaceFileWin32
	}
	linkFile := internals.LinkFile
	if linkFile == nil {
		linkFile = os.Link
	}
	inspectPublicationTarget := internals.InspectPublicationTarget
	if inspectPublicationTarget == nil {
		inspectPublicationTarget = os.Lstat
	}
	removeStagingDir := internals.RemoveStagingDir
	if removeStagingDir == nil {
		removeStagingDir = os.RemoveAll
	}

	var handle *os.File
	stagingCreated := false
	fail := func(cause error) error {
		failure := writeIoError(displayPath, cause)
		if handle != nil {
			if closeErr := handle.Close(); closeErr != nil {
				failure = dshfs.NewFsError(fmt.Sprintf("write failed (%s) and temp close failed (%s)", errorMessage(failure), errorMessage(closeErr)), "FS_NOT_FOUND", failure)
			}
			handle = nil
		}
		if !stagingCreated {
			return failure
		}
		return removeStagingDirOrThrow(stagingDir, failure, removeStagingDir)
	}

	if err := os.Mkdir(stagingDir, 0o700); err != nil {
		return fail(err)
	}
	stagingCreated = true
	// A POSIX-mode call. On Windows it would only clear the read-only attribute
	// (and its failure is not a reason to abandon a write), so the platform is
	// asked first — the same distinction this function already makes for the
	// DACL copy below.
	if err := chmodUnlessWindows(platform, stagingDir, 0o700); err != nil {
		return fail(err)
	}
	handle, err = os.OpenFile(tempPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		handle = nil
		return fail(err)
	}
	if err := chmodUnlessWindows(platform, tempPath, 0o600); err != nil {
		return fail(err)
	}
	if platform == "win32" && existingDestination {
		if err := copyFileDacl(absolutePath, tempPath); err != nil {
			return fail(err)
		}
	}
	if _, err := handle.Write(content); err != nil {
		if aborted(ctx) {
			return fail(dshfs.NewFsError("write aborted", "FS_ABORTED", nil))
		}
		return fail(err)
	}
	if err := handle.Sync(); err != nil {
		return fail(err)
	}
	if internals.InspectTemp != nil {
		if err := internals.InspectTemp(stagingDir, tempPath); err != nil {
			return fail(err)
		}
	}
	if mode != nil {
		if err := chmodUnlessWindows(platform, tempPath, iofs.FileMode(*mode)); err != nil {
			return fail(err)
		}
	}
	if err := handle.Close(); err != nil {
		handle = nil
		return fail(err)
	}
	handle = nil

	if err := throwIfAborted(ctx, "write"); err != nil {
		return fail(err)
	}
	switch {
	case options.CreateIfAbsent:
		if err := linkFile(tempPath, absolutePath); err != nil {
			return fail(guardedCreateFailure(err, absolutePath, displayPath, inspectPublicationTarget))
		}
	case platform == "win32" && existingDestination:
		if err := replaceFile(absolutePath, tempPath); err != nil {
			// If the observed target disappears during staging, the protected
			// DACL already copied to the temp remains authoritative for recreation.
			if !isENOENT(err) {
				return fail(err)
			}
			if err := os.Rename(tempPath, absolutePath); err != nil {
				return fail(err)
			}
		}
	default:
		if err := os.Rename(tempPath, absolutePath); err != nil {
			return fail(err)
		}
	}
	// The target is committed; owner-only staging residue cannot turn that
	// write into a failure.
	_ = removeStagingDir(stagingDir)
	return nil
}

// RemoveFile removes one resolved file without recursive traversal; a
// concurrently substituted directory is refused. Permission failures use
// FS_PERMISSION_DENIED and other failures FS_IO_ERROR.
func RemoveFile(absolutePath, displayPath string, internals *FsIoInternals) error {
	remove := removeRegularFile
	if internals != nil && internals.RemoveFile != nil {
		remove = internals.RemoveFile
	}
	if err := remove(absolutePath); err != nil {
		code := "FS_IO_ERROR"
		if isPermissionError(err) {
			code = "FS_PERMISSION_DENIED"
		}
		return dshfs.NewFsError(fmt.Sprintf("cannot delete %q: %s", displayPath, errorMessage(err)), code, withErrno(err))
	}
	return nil
}

// --- Editing ---

// LineEndings is the line ending style detected before LF normalization:
// `LF` or `CRLF`.
type LineEndings string

// NormalizeLineEndings collapses CRLF to LF — the canonical in-memory form
// every edit/diff basis uses. Lone `\r` bytes are left untouched.
func NormalizeLineEndings(content string) string {
	return strings.ReplaceAll(content, "\r\n", "\n")
}

// utf16Prefix is `raw.slice(0, units)` measured in UTF-16 code units.
func utf16Prefix(raw string, units int) string {
	count := 0
	for index, r := range raw {
		width := 1
		if r >= 0x10000 {
			width = 2
		}
		if count+width > units {
			return raw[:index]
		}
		count += width
	}
	return raw
}

func detectLineEndings(raw string) LineEndings {
	sample := utf16Prefix(raw, 4096)
	crlfCount := strings.Count(sample, "\r\n")
	lfCount := strings.Count(sample, "\n") - crlfCount
	if crlfCount > lfCount {
		return "CRLF"
	}
	return "LF"
}

// RestoreLineEndings converts LF-normalized content back to the line-ending
// style detected at read time, for write-back. `CRLF` re-normalizes first so
// an already-CRLF sequence is never doubled to `\r\r\n`.
func RestoreLineEndings(content string, lineEndings LineEndings) string {
	if lineEndings == "LF" {
		return content
	}
	return strings.ReplaceAll(NormalizeLineEndings(content), "\n", "\r\n")
}

// EditBasis is ReadForEdit's LF-normalized content and the detected style
// to restore on write-back.
type EditBasis struct {
	Content     string
	LineEndings LineEndings
}

// ReadForEdit reads and decodes a file for editing: it rejects binaries and
// returns LF-normalized content plus the original line-ending style.
func ReadForEdit(ctx context.Context, absolutePath, displayPath string) (EditBasis, error) {
	if err := throwIfAborted(ctx, "edit"); err != nil {
		return EditBasis{}, err
	}
	buffer, err := readFile(absolutePath, displayPath, "edit", ctx)
	if err != nil {
		return EditBasis{}, err
	}
	if err := throwIfAborted(ctx, "edit"); err != nil {
		return EditBasis{}, err
	}
	if bytes.IndexByte(buffer, 0) >= 0 {
		return EditBasis{}, dshfs.NewFsError(fmt.Sprintf("cannot edit %q: binary file", displayPath), "FS_NOT_TEXT", nil)
	}
	raw, err := decodeUTF8(buffer, "edit", displayPath)
	if err != nil {
		return EditBasis{}, err
	}
	return EditBasis{Content: NormalizeLineEndings(raw), LineEndings: detectLineEndings(raw)}, nil
}

// ReadTextForDiff is the best-effort overwrite diff basis. Binary, invalid
// UTF-8, a file at/above the byte limit, or a file deleted/made unreadable
// after the caller's preflight returns nil so the write still succeeds. The
// bound is enforced on the opened descriptor. Cancellation still fails
// FS_ABORTED.
func ReadTextForDiff(ctx context.Context, absolutePath string, maxBytes int64) (*string, error) {
	if err := throwIfAborted(ctx, "read"); err != nil {
		return nil, err
	}
	basis, err := readTextForDiff(ctx, absolutePath, maxBytes)
	if err != nil {
		if _, ok := isFsError(err); ok {
			return nil, err
		}
		// A descriptor-phase errno costs only the optional basis.
		if errnoCode(err) != "" {
			return nil, nil
		}
		return nil, err
	}
	return basis, nil
}

func readTextForDiff(ctx context.Context, absolutePath string, maxBytes int64) (*string, error) {
	handle, err := os.Open(absolutePath)
	if err != nil {
		return nil, err
	}
	defer handle.Close()
	if err := throwIfAborted(ctx, "read"); err != nil {
		return nil, err
	}
	info, err := handle.Stat()
	if err != nil {
		return nil, err
	}
	if err := throwIfAborted(ctx, "read"); err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() >= maxBytes {
		return nil, nil
	}
	openedSize := info.Size()
	// One extra byte detects growth after stat.
	buffer := make([]byte, openedSize+1)
	total := 0
	for total < len(buffer) {
		if err := throwIfAborted(ctx, "read"); err != nil {
			return nil, err
		}
		length := min(len(buffer)-total, diffBasisReadChunkBytes)
		n, err := handle.Read(buffer[total : total+length])
		total += n
		if err == io.EOF || n == 0 && err == nil {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	if err := throwIfAborted(ctx, "read"); err != nil {
		return nil, err
	}
	if int64(total) != openedSize {
		return nil, nil
	}
	basis := buffer[:total]
	if bytes.IndexByte(basis, 0) >= 0 {
		return nil, nil
	}
	text, decodeErr := decodeUTF8(basis, "read", absolutePath)
	if decodeErr != nil {
		return nil, nil
	}
	normalized := NormalizeLineEndings(text)
	return &normalized, nil
}

// LiteralEdit is ApplyLiteralEdit's edited LF-normalized content plus how
// many occurrences were replaced.
type LiteralEdit struct {
	Content      string
	Replacements int
}

// ApplyLiteralEdit applies a literal replacement to LF-normalized content.
// Empty or missing search text fails FS_EDIT_NOT_FOUND; multiple matches
// fail FS_AMBIGUOUS_EDIT unless replaceAll is true.
func ApplyLiteralEdit(content, oldString, newString string, replaceAll bool, displayPath string) (LiteralEdit, error) {
	oldNorm := NormalizeLineEndings(oldString)
	if oldNorm == "" {
		return LiteralEdit{}, dshfs.NewFsError("old_string must be a non-empty string", "FS_EDIT_NOT_FOUND", nil)
	}
	newNorm := NormalizeLineEndings(newString)
	replacements := strings.Count(content, oldNorm)
	if replacements == 0 {
		return LiteralEdit{}, dshfs.NewFsError(fmt.Sprintf("old_string was not found in %q", displayPath), "FS_EDIT_NOT_FOUND", nil)
	}
	if !replaceAll && replacements > 1 {
		return LiteralEdit{}, dshfs.NewFsError(fmt.Sprintf("old_string matched %d times in %q; provide a more specific old_string or set replace_all to true", replacements, displayPath), "FS_AMBIGUOUS_EDIT", nil)
	}
	return LiteralEdit{Content: strings.ReplaceAll(content, oldNorm, newNorm), Replacements: replacements}, nil
}

// chmodUnlessWindows applies a POSIX mode where the platform has one.
//
// Windows has no POSIX permission bits: os.Chmod there toggles the read-only
// attribute, so 0o700/0o600/0o400 do not express the intent and their failure
// must not fail an otherwise complete write. The DACL is what carries access on
// Windows, and this file copies it explicitly (CopyFileDaclWin32).
func chmodUnlessWindows(platform, path string, mode iofs.FileMode) error {
	if platform == "win32" || platform == "windows" {
		return nil
	}
	return os.Chmod(path, mode)
}
