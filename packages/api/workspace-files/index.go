// Port of DSH packages/api/workspace-files/src/index.ts.
//
// Workspace file service: read-only file previews, workspace directory
// listings, workspace-wide name and path search, and the
// filesystem-observation change feed, exposed as `workspaceFiles`.
//
// File reads follow the composed filesystem's read access, including paths
// outside the workspace. The selected Session's workspace root supplies the
// base for relative paths, with the header directory and then the sandbox
// policy root as fallbacks, not a read-containment restriction. Directory
// listings and directory watches are rooted at the workspace: the directory
// resolves inside the root, or the path the filesystem backend resolved
// descends from the root by child names, which admits a link in the workspace
// that resolves outside it. Searches stay inside the root and report
// workspace-relative paths. File-kind checks and configured read caps apply to
// every preview; this service exposes no mutations.
//
// A page is cut from `streamText`, which decodes and rejects non-UTF-8 as it
// goes, so the file is read only up to the first character past the page and
// never held whole in memory; the NUL scan runs on the page itself.

package workspacefiles

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"math"
	"net/url"
	posixpath "path"
	"regexp"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the Cordis service key (`ctx.workspaceFiles`) and Remote
// namespace.
const ServiceName = "workspaceFiles"

// Key resolves the workspace file service.
var Key = cordis.NewServiceKey[*WorkspaceFiles](ServiceName)

// WorkspaceFileScope is the header-derived file resolution context for one
// Session identity.
type WorkspaceFileScope struct {
	// SessionID is the Session identity received on the wire.
	SessionID string
	// WorkspaceRoot is the Session workspace root: for a live Session the root
	// the sandbox policy bounds it by; for a stored one its directory in the
	// projection cache, else its header directory, else the deployment
	// fallback.
	WorkspaceRoot string
}

// ScopeLookup is the `workspaceFileScope` lookup wire declaration (DSH
// TypertLookupMap augmentation).
var ScopeLookup = gateway.LookupDefinition{
	Key: "workspaceFileScope", Parameter: "workspaceFileScope", Wire: "workspaceFileScopeId",
	HostTypeSymbol: "@deepseek-ai/dsh-api-workspace-files#WorkspaceFileScope",
	WireTypeSymbol: "@deepseek-ai/dsh-session/types#SessionId",
}

func init() {
	if err := gateway.DeclareLookup(ScopeLookup); err != nil {
		panic(err)
	}
}

// workspaceFileScopeOf resolves the workspace root a Session's file views and
// directory listings use, without loading its event body or activating an
// Agent. ok false when no live or stored Session has that identity.
func workspaceFileScopeOf(ctx cordis.Context, signal context.Context, sessionID string) (*WorkspaceFileScope, error) {
	policy, _ := ctx.Get(sandboxpolicy.Key)
	if sessions, ok := ctx.Get(session.Key); ok && policy != nil {
		if live, ok := sessions.Get(session.SessionID(sessionID)); ok {
			resolved, err := policy.Resolve(sandboxpolicy.SandboxPolicyRequest{Session: live})
			if err != nil {
				return nil, err
			}
			return &WorkspaceFileScope{SessionID: sessionID, WorkspaceRoot: resolved.WorkspaceRoot}, nil
		}
	}
	persistence, ok := ctx.Get(sessionpersistence.Key)
	if !ok {
		return nil, nil
	}
	snapshot, err := persistence.Stat(signal, session.SessionID(sessionID))
	if err != nil || snapshot == nil {
		return nil, err
	}
	header := snapshot.Header
	if cache, ok := ctx.Get(sessionProjectionCacheKey); ok {
		if cached, ok := cache.CachedWorkingDirectory(header); ok {
			return &WorkspaceFileScope{SessionID: sessionID, WorkspaceRoot: cached}, nil
		}
	}
	if header.Cwd != "" {
		return &WorkspaceFileScope{SessionID: sessionID, WorkspaceRoot: header.Cwd}, nil
	}
	root := ""
	if policy != nil {
		root = policy.WorkspaceRoot
	}
	return &WorkspaceFileScope{SessionID: sessionID, WorkspaceRoot: root}, nil
}

// Config is the deployment caps on one page, one listing, or one search.
type Config struct {
	// MaxBytes is the inclusive byte cap on one page's text and on one byte
	// window.
	MaxBytes int64 `json:"maxBytes"`
	// MaxFileBytes is the inclusive byte cap on a complete-file read.
	MaxFileBytes int64 `json:"maxFileBytes"`
	// MaxLines is the default and largest page size in lines.
	MaxLines int64 `json:"maxLines"`
	// MaxEntries caps returned directory entries.
	MaxEntries int `json:"maxEntries"`
	// Search is the budgets on one search.
	Search SearchLimits `json:"search"`
}

// maxSafeInteger is JS Number.MAX_SAFE_INTEGER.
const maxSafeInteger = 1<<53 - 1

// ConfigSchema is the DSH `WorkspaceFiles.Config` schema.
var ConfigSchema = schemastery.Object(
	schemastery.Field("maxBytes", schemastery.Number().Step(1).Min(1).Default(2*1024*1024)),
	schemastery.Field("maxFileBytes", schemastery.Number().Step(1).Min(1).Max(maxSafeInteger-1).Default(32*1024*1024)),
	schemastery.Field("maxLines", schemastery.Number().Step(1).Min(1).Default(5000)),
	schemastery.Field("maxEntries", schemastery.Number().Step(1).Min(1).Default(2000)),
	schemastery.Field("search", schemastery.Object(
		schemastery.Field("maxResults", schemastery.Number().Step(1).Min(1).Default(512)),
		schemastery.Field("maxEntries", schemastery.Number().Step(1).Min(1).Default(100000)),
		schemastery.Field("graceMs", schemastery.Number().Step(1).Min(1).Max(2147483647).Default(3000)),
		schemastery.Field("timeoutMs", schemastery.Number().Step(1).Min(1).Max(2147483647).Default(30000)),
		schemastery.Field("stderrMaxBytes", schemastery.Number().Step(1).Min(1).Default(65536)),
	)),
)

// page is one page cut from a decoded text stream.
type page struct {
	text  string
	lines int
	eof   bool
}

// nul is the byte text never carries: its presence marks a page as binary.
const nul = "\x00"

func badRequest(message string) error {
	return gateway.NewRemoteError(codeBadRequest, message, map[string]any{})
}

// integerAtLeast refuses anything the wire schema admits as a number but a
// window cannot use: only safe integers index a file.
func integerAtLeast(value float64, min int64, name string) (int64, error) {
	if value != math.Trunc(value) || math.Abs(value) > maxSafeInteger || math.IsNaN(value) || value < float64(min) {
		return 0, badRequest(fmt.Sprintf("%s must be a safe integer of at least %d", name, min))
	}
	return int64(value), nil
}

// cutPage cuts lines offset through offset+limit-1 from decoded chunks,
// stopping at the first character past the page so the rest of the file is
// never read. The page is refused the moment its bytes exceed maxBytes.
func cutPage(chunks iter.Seq2[string, error], offset, limit, maxBytes int64, path string) (page, error) {
	last := offset + limit - 1
	var lines []string
	var current strings.Builder
	var bytes int64
	lineNumber := int64(1)
	admit := func(size int) error {
		bytes += int64(size)
		if bytes > maxBytes {
			return gateway.NewRemoteError(CodeTooLarge,
				fmt.Sprintf("lines %d-%d of %q exceed the %d byte cap", offset, last, path, maxBytes),
				map[string]any{"path": path, "limit": maxBytes})
		}
		return nil
	}
	complete := func() error {
		if len(lines) > 0 {
			if err := admit(1); err != nil {
				return err
			}
		}
		lines = append(lines, current.String())
		current.Reset()
		return nil
	}
	for chunk, err := range chunks {
		if err != nil {
			return page{}, err
		}
		position := 0
		for position < len(chunk) {
			if lineNumber > last {
				return page{text: strings.Join(lines, "\n"), lines: len(lines), eof: false}, nil
			}
			newline := strings.IndexByte(chunk[position:], '\n')
			var segment string
			if newline == -1 {
				segment = chunk[position:]
			} else {
				newline += position
				segment = chunk[position:newline]
			}
			if lineNumber >= offset {
				if err := admit(len(segment)); err != nil {
					return page{}, err
				}
				current.WriteString(segment)
			}
			if newline == -1 {
				break
			}
			if lineNumber >= offset {
				if err := complete(); err != nil {
					return page{}, err
				}
			}
			lineNumber++
			position = newline + 1
		}
	}
	// Only an in-page line can be pending here.
	if current.Len() > 0 {
		if err := complete(); err != nil {
			return page{}, err
		}
	}
	return page{text: strings.Join(lines, "\n"), lines: len(lines), eof: true}, nil
}

// workspacePathOf is the workspace path of target relative to root, derived
// from the two canonical `file:` URIs so the answer is `/`-joined on every
// platform. Empty for the root.
func workspacePathOf(rootURL, targetURL string) string {
	root := strings.TrimRight(urlPathname(rootURL), "/")
	target := urlPathname(targetURL)
	if target == root {
		return ""
	}
	segments := strings.Split(target[min(len(root)+1, len(target)):], "/")
	for i, segment := range segments {
		if decoded, err := url.PathUnescape(segment); err == nil {
			segments[i] = decoded
		}
	}
	return strings.Join(segments, "/")
}

func urlPathname(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	return parsed.EscapedPath()
}

// directoryEntry strips the resolved child target: the wire carries names and
// metadata only.
func directoryEntry(child FsDirEntry) WorkspaceDirectoryEntry {
	return WorkspaceDirectoryEntry{Name: child.Name, Type: child.Type, Size: child.Size}
}

// WorkspaceFiles is the Host Remote file reads and workspace directory
// observations over the composed filesystem.
type WorkspaceFiles struct {
	ctx    cordis.Context
	fs     FileSystem
	config Config
	feed   *WorkspaceChangeFeed
}

// New builds the service over fs in ctx (DSH constructor).
func New(ctx cordis.Context, fs FileSystem, config Config) (*WorkspaceFiles, error) {
	feed, err := NewWorkspaceChangeFeed(ctx, fs)
	if err != nil {
		return nil, err
	}
	return &WorkspaceFiles{ctx: ctx, fs: fs, config: config, feed: feed}, nil
}

// ScopeOf resolves the scope other Host services use to open the same
// `session/<id>/<path>` addresses; nil when no live or stored Session has
// that identity.
func (w *WorkspaceFiles) ScopeOf(signal context.Context, sessionID string) (*WorkspaceFileScope, error) {
	return workspaceFileScopeOf(w.ctx, signal, sessionID)
}

// Read reads one page of lines from a UTF-8 file readable by the filesystem
// backend.
func (w *WorkspaceFiles) Read(signal context.Context, scope *WorkspaceFileScope, path string, window WorkspaceFileRange) (WorkspaceFileText, error) {
	offset, limit, err := w.resolvePage(window)
	if err != nil {
		return WorkspaceFileText{}, err
	}
	target, info, err := w.locateFile(signal, scope, path)
	if err != nil {
		return WorkspaceFileText{}, err
	}
	cut, err := w.cutPage(signal, target, offset, limit, path)
	if err != nil {
		return WorkspaceFileText{}, err
	}
	if strings.Contains(cut.text, nul) {
		return WorkspaceFileText{}, gateway.NewRemoteError(CodeNotText, fmt.Sprintf("%q contains NUL bytes", path), map[string]any{"path": path})
	}
	return WorkspaceFileText{WorkspaceFileStat: w.statOf(target, info), Offset: offset, Text: cut.text, Lines: cut.lines, EOF: cut.eof}, nil
}

// ReadBytes reads a complete regular file or one byte range without text
// decoding.
func (w *WorkspaceFiles) ReadBytes(signal context.Context, scope *WorkspaceFileScope, path string, options WorkspaceByteReadOptions) (WorkspaceFileBytes, error) {
	var hasWindow bool
	var offset, length int64
	if options.Range != nil {
		var err error
		if offset, length, err = w.resolveWindow(*options.Range, path); err != nil {
			return WorkspaceFileBytes{}, err
		}
		hasWindow = true
	}
	resolved := path
	if options.BaseFile != nil {
		var err error
		if resolved, err = w.relativePath(signal, scope, *options.BaseFile, path); err != nil {
			return WorkspaceFileBytes{}, err
		}
	}
	target, info, err := w.locateFile(signal, scope, resolved)
	if err != nil {
		return WorkspaceFileBytes{}, err
	}
	if hasWindow {
		data, err := w.fs.ReadByteRange(signal, target, dshfs.ByteRange{Offset: offset, Length: length})
		if err != nil {
			return WorkspaceFileBytes{}, err
		}
		eof := int64(len(data)) < length
		if info.Size != nil {
			eof = offset+int64(len(data)) >= *info.Size
		}
		return WorkspaceFileBytes{WorkspaceFileStat: w.statOf(target, info), Offset: offset, Data: nonNil(data), EOF: eof}, nil
	}
	limit := w.config.MaxFileBytes
	data, err := w.fs.ReadBytes(signal, target, limit)
	if err != nil {
		if code, ok := dsherror.CodeOf(err); ok && code == "FS_TOO_LARGE" {
			failure := gateway.NewRemoteError(CodeTooLarge, fmt.Sprintf("%q exceeds the %d byte full-file cap", path, limit), map[string]any{"path": path, "limit": limit})
			failure.Cause = err
			return WorkspaceFileBytes{}, failure
		}
		return WorkspaceFileBytes{}, err
	}
	return WorkspaceFileBytes{WorkspaceFileStat: w.statOf(target, info), Offset: 0, Data: nonNil(data), EOF: true}, nil
}

func nonNil(data []byte) gateway.Bytes {
	if data == nil {
		return gateway.Bytes{}
	}
	return gateway.Bytes(data)
}

// Stat reports one regular file's identity, version, and size without its
// content.
func (w *WorkspaceFiles) Stat(signal context.Context, scope *WorkspaceFileScope, path string) (WorkspaceFileStat, error) {
	target, info, err := w.locateFile(signal, scope, path)
	if err != nil {
		return WorkspaceFileStat{}, err
	}
	return w.statOf(target, info), nil
}

// List lists the direct children of one directory of the Session's
// workspace: one that resolves inside the workspace root, or one whose path,
// as the backend spells it before following links, descends from the root by
// child names through a link that resolves outside it.
func (w *WorkspaceFiles) List(signal context.Context, scope *WorkspaceFileScope, path string) (WorkspaceDirectoryListing, error) {
	root, workspaceRoot, entry, err := w.inspect(signal, scope, path)
	if err != nil {
		return WorkspaceDirectoryListing{}, err
	}
	// A final link is listed through the directory it resolves to, matching
	// the child type `listDir` reports for that entry; `read` keeps its own
	// no-follow gate on the final component.
	if entry.Type != "directory" && entry.Type != "symlink" {
		return WorkspaceDirectoryListing{}, gateway.NewRemoteError(CodeNotDirectory, fmt.Sprintf("%q is a %s", path, entry.Type), map[string]any{"path": path, "kind": entry.Type})
	}
	target, workspacePath, err := w.confine(signal, root, workspaceRoot, path)
	if err != nil {
		return WorkspaceDirectoryListing{}, err
	}
	if entry.Type == "symlink" {
		info, err := w.fs.Stat(signal, target)
		if err != nil {
			return WorkspaceDirectoryListing{}, err
		}
		if info == nil || info.Type != "directory" {
			return WorkspaceDirectoryListing{}, gateway.NewRemoteError(CodeNotDirectory, fmt.Sprintf("%q does not resolve to a directory", path), map[string]any{"path": path, "kind": "symlink"})
		}
	}
	children, err := w.fs.ListDir(signal, target)
	if err != nil {
		return WorkspaceDirectoryListing{}, err
	}
	kept := children[:min(len(children), w.config.MaxEntries)]
	entries := make([]WorkspaceDirectoryEntry, 0, len(kept))
	for _, child := range kept {
		entries = append(entries, directoryEntry(child))
	}
	return WorkspaceDirectoryListing{Path: workspacePath, Entries: entries, Truncated: len(children) > w.config.MaxEntries}, nil
}

// Search searches files and their inferred ancestor directories with packaged
// ripgrep. Native ignore rules apply unless disabled; VCS metadata, symlinks
// and empty directories are absent. Within the bounded set of listed files,
// matches sort by depth, then workspace-relative path.
func (w *WorkspaceFiles) Search(signal context.Context, scope *WorkspaceFileScope, request WorkspaceFileSearchRequest) (WorkspaceFileSearchResult, error) {
	query := strings.TrimSpace(request.Query)
	if query == "" {
		return WorkspaceFileSearchResult{}, badRequest("query must not be blank")
	}
	if signal.Err() != nil {
		return WorkspaceFileSearchResult{}, context.Cause(signal)
	}
	workspaceRoot := scope.WorkspaceRoot
	root, err := w.fs.Resolve(signal, workspaceRoot, dshfs.ResolveOptions{})
	if err != nil {
		return WorkspaceFileSearchResult{}, err
	}
	info, err := w.fs.Stat(signal, root)
	if err != nil {
		return WorkspaceFileSearchResult{}, err
	}
	if info == nil {
		return WorkspaceFileSearchResult{}, gateway.NewRemoteError(CodeNotFound, fmt.Sprintf("no entry at %q", workspaceRoot), map[string]any{"path": workspaceRoot})
	}
	if info.Type != "directory" {
		return WorkspaceFileSearchResult{}, gateway.NewRemoteError(CodeNotDirectory, fmt.Sprintf("%q is a %s", workspaceRoot, info.Type), map[string]any{"path": workspaceRoot, "kind": info.Type})
	}
	runtime, ok := w.ctx.Get(subprocess.Key)
	if !ok || runtime == nil {
		return WorkspaceFileSearchResult{}, gateway.NewRemoteError(CodeSearchFailed, "Workspace file search requires a subprocess provider", map[string]any{})
	}
	excluded := request.ExcludedPaths
	if excluded == nil {
		excluded = []string{}
	}
	return SearchWorkspace(runtime, SearchSpec{
		SearchLimits: w.config.Search, Cwd: w.fs.ProcessPath(root), Query: query,
		ExcludedPaths: excluded, IncludeHidden: request.IncludeHidden, RespectGitignore: request.RespectGitignore,
	}, signal)
}

// Changes watches one file or a directory's direct entries in the Session's
// filesystem: `ready` once the target watch is active, then current metadata
// for queued and live invalidations.
func (w *WorkspaceFiles) Changes(signal context.Context, scope *WorkspaceFileScope, path string, yield func(WorkspaceFileWatchFrame) error) error {
	return w.feed.Follow(signal, scope.WorkspaceRoot, path, yield)
}

var uriScheme = regexp.MustCompile(`(?i)^[a-z][a-z\d+.-]*:`)

func (w *WorkspaceFiles) relativePath(signal context.Context, scope *WorkspaceFileScope, baseFile, path string) (string, error) {
	relative := strings.ReplaceAll(path, `\`, "/")
	if relative == "" || strings.HasPrefix(relative, "/") || uriScheme.MatchString(relative) || strings.Contains(relative, nul) {
		return "", badRequest("path must be relative when baseFile is provided")
	}
	target, _, err := w.locateFile(signal, scope, baseFile)
	if err != nil {
		return "", err
	}
	absolute := w.fs.ProcessPath(target)
	if strings.HasPrefix(absolute, "/") {
		return posixpath.Join(posixpath.Dir(absolute), relative), nil
	}
	return win32Resolve(win32Dirname(absolute), relative), nil
}

// resolvePage applies the page defaults and caps here, so the request never
// carries them implicitly.
func (w *WorkspaceFiles) resolvePage(window WorkspaceFileRange) (int64, int64, error) {
	offset, limit := int64(1), w.config.MaxLines
	var err error
	if window.Offset != nil {
		if offset, err = integerAtLeast(*window.Offset, 1, "offset"); err != nil {
			return 0, 0, err
		}
	}
	if window.Limit != nil {
		if limit, err = integerAtLeast(*window.Limit, 1, "limit"); err != nil {
			return 0, 0, err
		}
	}
	if limit > w.config.MaxLines {
		return 0, 0, badRequest(fmt.Sprintf("limit must be at most %d", w.config.MaxLines))
	}
	return offset, limit, nil
}

// resolveWindow applies the byte-window defaults and cap; a window above the
// cap is refused, not shortened.
func (w *WorkspaceFiles) resolveWindow(window WorkspaceByteRange, path string) (int64, int64, error) {
	offset, length := int64(0), w.config.MaxBytes
	var err error
	if window.Offset != nil {
		if offset, err = integerAtLeast(*window.Offset, 0, "offset"); err != nil {
			return 0, 0, err
		}
	}
	if window.Length != nil {
		if length, err = integerAtLeast(*window.Length, 1, "length"); err != nil {
			return 0, 0, err
		}
	}
	if offset+length > maxSafeInteger {
		return 0, 0, badRequest("offset plus length must stay a safe integer")
	}
	if length > w.config.MaxBytes {
		return 0, 0, gateway.NewRemoteError(CodeTooLarge,
			fmt.Sprintf("%d bytes of %q exceed the %d byte cap", length, path, w.config.MaxBytes),
			map[string]any{"path": path, "limit": w.config.MaxBytes})
	}
	return offset, length, nil
}

// inspect inspects the requested path itself before resolution follows its
// final component.
func (w *WorkspaceFiles) inspect(signal context.Context, scope *WorkspaceFileScope, path string) (FsTarget, string, *FsPathInfo, error) {
	if path == "" {
		return FsTarget{}, "", nil, badRequest("path is required")
	}
	workspaceRoot := scope.WorkspaceRoot
	root, err := w.fs.Resolve(signal, workspaceRoot, dshfs.ResolveOptions{})
	if err != nil {
		return FsTarget{}, "", nil, err
	}
	// Gate on the path itself before anything follows it.
	entry, err := w.fs.Lstat(signal, path, dshfs.ResolveOptions{Cwd: workspaceRoot})
	if err != nil {
		return FsTarget{}, "", nil, err
	}
	if entry == nil {
		return FsTarget{}, "", nil, gateway.NewRemoteError(CodeNotFound, fmt.Sprintf("no entry at %q", path), map[string]any{"path": path})
	}
	return root, workspaceRoot, entry, nil
}

// confine resolves an inspected directory path and names it as a workspace
// path: by its resolved position inside the root, else by the backend's
// unresolved spelling's descent from the root.
func (w *WorkspaceFiles) confine(signal context.Context, root FsTarget, workspaceRoot, path string) (FsTarget, string, error) {
	target, err := w.fs.Resolve(signal, path, dshfs.ResolveOptions{Cwd: workspaceRoot})
	if err != nil {
		return FsTarget{}, "", err
	}
	if w.fs.Contains(root, target) {
		return target, workspacePathOf(w.fs.FileURL(root), w.fs.FileURL(target)), nil
	}
	workspacePath, ok := WorkspaceDescent(root.DisplayPath, target.DisplayPath)
	if !ok {
		return FsTarget{}, "", gateway.NewRemoteError(CodeOutsideWorkspace, fmt.Sprintf("%q is outside the workspace", path), map[string]any{"path": path})
	}
	return target, workspacePath, nil
}

// locateFile runs all gates for a regular file, ending in the one stat that
// names its version and size.
func (w *WorkspaceFiles) locateFile(signal context.Context, scope *WorkspaceFileScope, path string) (FsTarget, *FsInfo, error) {
	_, workspaceRoot, entry, err := w.inspect(signal, scope, path)
	if err != nil {
		return FsTarget{}, nil, err
	}
	if entry.Type != "file" {
		return FsTarget{}, nil, gateway.NewRemoteError(CodeNotRegularFile, fmt.Sprintf("%q is a %s", path, entry.Type), map[string]any{"path": path, "kind": entry.Type})
	}
	target, err := w.fs.Resolve(signal, path, dshfs.ResolveOptions{Cwd: workspaceRoot})
	if err != nil {
		return FsTarget{}, nil, err
	}
	info, err := w.fs.Stat(signal, target)
	if err != nil {
		return FsTarget{}, nil, err
	}
	if info == nil {
		return FsTarget{}, nil, gateway.NewRemoteError(CodeNotFound, fmt.Sprintf("no entry at %q", path), map[string]any{"path": path})
	}
	if info.Type != "file" {
		return FsTarget{}, nil, gateway.NewRemoteError(CodeNotRegularFile, fmt.Sprintf("%q is a %s", path, info.Type), map[string]any{"path": path, "kind": info.Type})
	}
	return target, info, nil
}

func (w *WorkspaceFiles) statOf(target FsTarget, info *FsInfo) WorkspaceFileStat {
	return WorkspaceFileStat{AbsolutePath: w.fs.ProcessPath(target), Version: string(info.Version), Bytes: info.Size}
}

// cutPage streams the file as text and cuts the page, classifying the
// backend's non-text refusal.
func (w *WorkspaceFiles) cutPage(signal context.Context, target FsTarget, offset, limit int64, path string) (page, error) {
	chunks, err := w.fs.StreamText(signal, target)
	if err == nil {
		var cut page
		if cut, err = cutPage(chunks, offset, limit, w.config.MaxBytes, path); err == nil {
			return cut, nil
		}
	}
	if isNotTextRefusal(err) {
		failure := gateway.NewRemoteError(CodeNotText, fmt.Sprintf("%q is not UTF-8 text", path), map[string]any{"path": path})
		failure.Cause = err
		return page{}, failure
	}
	return page{}, err
}

// isNotTextRefusal recognizes the backend's non-text refusal by its code
// alone.
func isNotTextRefusal(err error) bool {
	var coded dsherror.Coded
	return errors.As(err, &coded) && coded.ErrorCode() == "FS_NOT_TEXT"
}

// --- Plugin ---

// Plugin mounts the `workspaceFiles` service, its Remote methods and the
// `workspaceFileScope` lookup.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return PackageName }

// Inject implements the DSH `static inject`.
func (*Plugin) Inject() []string {
	return []string{FsServiceName, sandboxpolicy.ServiceName, session.ServiceName, "typert"}
}

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

type pathArgs struct {
	Scope *WorkspaceFileScope `remote:"workspaceFileScope,lookup"`
	Path  string              `remote:"path"`
}

type readArgs struct {
	Scope *WorkspaceFileScope `remote:"workspaceFileScope,lookup"`
	Path  string              `remote:"path"`
	Range WorkspaceFileRange  `remote:"range"`
}

type readBytesArgs struct {
	Scope   *WorkspaceFileScope      `remote:"workspaceFileScope,lookup"`
	Path    string                   `remote:"path"`
	Options WorkspaceByteReadOptions `remote:"options"`
}

type searchArgs struct {
	Scope   *WorkspaceFileScope        `remote:"workspaceFileScope,lookup"`
	Request WorkspaceFileSearchRequest `remote:"request"`
}

// Activate implements cordis.Plugin.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	fs, ok := ctx.Get(fsKey)
	if !ok {
		return fmt.Errorf("workspace-files: the %q service does not implement the workspace-files FileSystem seam", FsServiceName)
	}
	service, err := New(ctx, fs, config)
	if err != nil {
		return err
	}
	if _, err := ctx.Provide(Key, service); err != nil {
		return err
	}
	if _, err := gateway.RegisterLookup(ctx, gateway.LookupProvider{
		Key: ScopeLookup.Key, Resource: "session",
		Resolve: func(signal context.Context, identity any) (any, error) {
			sessionID, ok := wireString(identity)
			if !ok {
				return nil, nil
			}
			scope, err := workspaceFileScopeOf(ctx, signal, sessionID)
			if err != nil || scope == nil {
				return nil, err
			}
			return scope, nil
		},
	}); err != nil {
		return err
	}
	_, err = gateway.Register(ctx, methods...)
	if err != nil {
		return err
	}
	return nil
}

// workspaceFilesOf resolves the service owning one `workspaceFiles` invocation.
// The Gateway already refused the call when the service is absent.
func workspaceFilesOf(inv *gateway.Invocation) *WorkspaceFiles {
	return gateway.MustReceiver[*WorkspaceFiles](inv)
}

// options is the option list every `workspaceFiles` method carries: the Cordis
// key checked (and resolved) at call time, plus the trailing `signal`.
var options = []gateway.Option{gateway.WithService(ServiceName), gateway.WithCancellation()}

// methods is this package's static Remote surface, declared at package load
// (see packages/api/gateway/static.go).
var methods = []gateway.Method{
	gateway.Unary(ServiceName, "read", func(inv *gateway.Invocation, a readArgs) (WorkspaceFileText, error) {
		return workspaceFilesOf(inv).Read(inv.Signal, a.Scope, a.Path, a.Range)
	}, options...),
	gateway.Unary(ServiceName, "readBytes", func(inv *gateway.Invocation, a readBytesArgs) (WorkspaceFileBytes, error) {
		return workspaceFilesOf(inv).ReadBytes(inv.Signal, a.Scope, a.Path, a.Options)
	}, options...),
	gateway.Unary(ServiceName, "stat", func(inv *gateway.Invocation, a pathArgs) (WorkspaceFileStat, error) {
		return workspaceFilesOf(inv).Stat(inv.Signal, a.Scope, a.Path)
	}, options...),
	gateway.Unary(ServiceName, "list", func(inv *gateway.Invocation, a pathArgs) (WorkspaceDirectoryListing, error) {
		return workspaceFilesOf(inv).List(inv.Signal, a.Scope, a.Path)
	}, options...),
	gateway.Unary(ServiceName, "search", func(inv *gateway.Invocation, a searchArgs) (WorkspaceFileSearchResult, error) {
		return workspaceFilesOf(inv).Search(inv.Signal, a.Scope, a.Request)
	}, options...),
	gateway.Stream(ServiceName, "changes", func(inv *gateway.Invocation, a pathArgs, yield func(WorkspaceFileWatchFrame) error) error {
		return workspaceFilesOf(inv).Changes(inv.Signal, a.Scope, a.Path, yield)
	}, options...),
}

func init() { gateway.Declare(PackageName, methods...) }

func wireString(identity any) (string, bool) {
	switch v := identity.(type) {
	case string:
		return v, true
	case json.RawMessage:
		var id string
		if json.Unmarshal(v, &id) == nil {
			return id, true
		}
	}
	return "", false
}

// --- node:path win32 helpers ---

// win32Root is the root prefix of a Windows path: `C:\`, `C:`, a UNC
// `\\server\share\`, or a leading separator.
func win32Root(p string) string {
	if len(p) >= 2 && isLetter(p[0]) && p[1] == ':' {
		if len(p) >= 3 && (p[2] == '\\' || p[2] == '/') {
			return p[:3]
		}
		return p[:2]
	}
	if len(p) >= 2 && (p[0] == '\\' || p[0] == '/') && (p[1] == '\\' || p[1] == '/') {
		parts := win32Separators.Split(p[2:], 3)
		if len(parts) >= 2 {
			return p[:min(len(p), 2+len(parts[0])+1+len(parts[1])+1)]
		}
	}
	if p != "" && (p[0] == '\\' || p[0] == '/') {
		return p[:1]
	}
	return ""
}

// win32Dirname is `win32.dirname(p)`.
func win32Dirname(p string) string {
	root := win32Root(p)
	rest := strings.TrimRight(p[len(root):], `\/`)
	index := strings.LastIndexAny(rest, `\/`)
	if index == -1 {
		if root == "" {
			return "."
		}
		return root
	}
	return root + rest[:index]
}

// win32Resolve is `win32.resolve(dir, relative)` for an absolute dir.
func win32Resolve(dir, relative string) string {
	root := win32Root(dir)
	var names []string
	for _, name := range win32Separators.Split(dir[len(root):]+"\\"+relative, -1) {
		switch name {
		case "", ".":
		case "..":
			if len(names) > 0 {
				names = names[:len(names)-1]
			}
		default:
			names = append(names, name)
		}
	}
	return strings.ReplaceAll(root, "/", "\\") + strings.Join(names, "\\")
}
