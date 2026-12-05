// Port of DSH packages/ssh/fs-ssh/src/index.ts.
//
// Filesystem provider preserving remote identities and helper-owned atomic
// mutations: every operation is one request to the paired SSH helper, whose
// typed filesystem failures keep their codes.

package fsssh

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"path"
	"slices"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	fspatch "github.com/zeokeel/zeokeel/packages/fs/fs-patch"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	"github.com/zeokeel/zeokeel/packages/ssh/ssh"
)

// Name is the Cordis plugin name (DSH: the SshFileSystem class).
const Name = "SshFileSystem"

// Connection is the `ctx.ssh` surface this provider uses; *ssh.SshConnection
// implements it (Go seam for DSH's test doubles of the `ssh` service).
type Connection interface {
	Request(ctx context.Context, method string, params any, wait bool) (json.RawMessage, error)
}

// PolicySource is the `ctx.sandboxPolicy` surface this provider uses.
type PolicySource interface {
	// DefaultMode is `sandboxPolicy.defaultMode`.
	DefaultMode() sandbox.SandboxMode
	// Resolve is `sandboxPolicy.resolve()` with no request.
	Resolve() (sandbox.SandboxExecutionPolicy, error)
}

type servicePolicy struct {
	service *sandboxpolicy.SandboxPolicyService
}

func (p servicePolicy) DefaultMode() sandbox.SandboxMode { return p.service.DefaultMode }

func (p servicePolicy) Resolve() (sandbox.SandboxExecutionPolicy, error) {
	return p.service.Resolve(sandboxpolicy.SandboxPolicyRequest{})
}

// SshFileSystem is the remote filesystem paired with the SSH subprocess and
// sandbox providers.
type SshFileSystem struct {
	dshfs.BaseFileSystem
	ssh    Connection
	policy PolicySource
}

var _ dshfs.FileSystem = (*SshFileSystem)(nil)

// NewSshFileSystem builds the provider over a connection and policy source.
func NewSshFileSystem(connection Connection, policy PolicySource) *SshFileSystem {
	return &SshFileSystem{ssh: connection, policy: policy}
}

// SandboxMode is the deployment default mode.
func (f *SshFileSystem) SandboxMode() sandbox.SandboxMode { return f.policy.DefaultMode() }

// Resolve sends the caller's spelling to the remote resolver.
func (f *SshFileSystem) Resolve(ctx context.Context, path string, opts dshfs.ResolveOptions) (dshfs.FsTarget, error) {
	return call(ctx, f, "fs.resolve", pathParams(path, opts), ssh.ParseTarget)
}

func pathParams(path string, opts dshfs.ResolveOptions) map[string]any {
	params := map[string]any{"path": path}
	if opts.Cwd != "" {
		params["cwd"] = opts.Cwd
	}
	return params
}

// ProcessPath is the remote canonical path.
func (f *SshFileSystem) ProcessPath(target dshfs.FsTarget) string { return string(target.TargetKey) }

// FileURL is `pathToFileURL(processPath(target)).href` for a POSIX path.
func (f *SshFileSystem) FileURL(target dshfs.FsTarget) string {
	return posixFileURL(f.ProcessPath(target))
}

// Contains compares POSIX canonical identities.
func (f *SshFileSystem) Contains(parent, child dshfs.FsTarget) bool {
	rel := posixRelative(f.ProcessPath(parent), f.ProcessPath(child))
	return rel == "" || (!strings.HasPrefix(rel, "../") && rel != ".." && !strings.HasPrefix(rel, "/"))
}

// Stat returns nil when the remote target is missing.
func (f *SshFileSystem) Stat(ctx context.Context, target dshfs.FsTarget) (*dshfs.FsInfo, error) {
	return call(ctx, f, "fs.stat", map[string]any{"target": target}, parseInfo)
}

// Lstat returns nil when the remote path is missing.
func (f *SshFileSystem) Lstat(ctx context.Context, path string, opts dshfs.ResolveOptions) (*dshfs.FsPathInfo, error) {
	return call(ctx, f, "fs.lstat", pathParams(path, opts), parsePathInfo)
}

// ReadText reads remote UTF-8 text.
func (f *SshFileSystem) ReadText(ctx context.Context, target dshfs.FsTarget) (string, error) {
	return call(ctx, f, "fs.readText", map[string]any{"target": target}, ssh.String)
}

// StreamText pulls a remote text iterator; an unfinished iterator is closed
// remotely (best effort) when the consumer stops, fails, or is cancelled.
func (f *SshFileSystem) StreamText(ctx context.Context, target dshfs.FsTarget) (dshfs.TextStream, error) {
	id, err := call(ctx, f, "fs.stream", map[string]any{"target": target}, parseTextStreamID)
	if err != nil {
		return nil, err
	}
	return func(yield func(string, error) bool) {
		ended := false
		defer func() {
			if !ended {
				_, _ = call(nil, f, "fs.streamClose", map[string]any{"id": id}, parseNull)
			}
		}()
		for !ended {
			if ctx != nil && ctx.Err() != nil {
				yield("", context.Cause(ctx))
				return
			}
			next, err := call(ctx, f, "fs.next", map[string]any{"id": id}, parseTextChunk)
			if err != nil {
				yield("", err)
				return
			}
			ended = next.Done
			if len(next.Value) > 0 && !yield(next.Value, nil) {
				return
			}
		}
	}, nil
}

// ReadBytes reads the whole remote file within the caller's limit.
func (f *SshFileSystem) ReadBytes(ctx context.Context, target dshfs.FsTarget, maxBytes int64) ([]byte, error) {
	return call(ctx, f, "fs.readBytes", map[string]any{"target": target, "maxBytes": maxBytes}, parseBase64)
}

// ReadByteRange reads one remote byte window.
func (f *SshFileSystem) ReadByteRange(ctx context.Context, target dshfs.FsTarget, window dshfs.ByteRange) ([]byte, error) {
	return call(ctx, f, "fs.readRange", map[string]any{"target": target, "offset": window.Offset, "length": window.Length}, parseBase64)
}

// ListDir lists remote direct children.
func (f *SshFileSystem) ListDir(ctx context.Context, target dshfs.FsTarget) ([]dshfs.FsDirEntry, error) {
	return call(ctx, f, "fs.list", map[string]any{"target": target}, parseEntries)
}

func (f *SshFileSystem) resolvePolicy(selected *sandbox.SandboxExecutionPolicy) (sandbox.SandboxExecutionPolicy, error) {
	if selected != nil {
		return *selected, nil
	}
	return f.policy.Resolve()
}

func versionGuard(expected *dshfs.FsVersion) any {
	if expected == nil {
		return nil
	}
	return map[string]any{"version": *expected}
}

func withOptional(params map[string]any, key string, value any) map[string]any {
	switch v := value.(type) {
	case nil:
	case *dshfs.FsWriteIntent:
		if v != nil {
			params[key] = v
		}
	default:
		params[key] = v
	}
	return params
}

// WriteText writes remotely under the explicit or deployment policy.
func (f *SshFileSystem) WriteText(ctx context.Context, target dshfs.FsTarget, content string, expected *dshfs.FsWriteIntent, sandboxPolicy *sandbox.SandboxExecutionPolicy) (dshfs.FsWriteOutcome, error) {
	policy, err := f.resolvePolicy(sandboxPolicy)
	if err != nil {
		return dshfs.FsWriteOutcome{}, err
	}
	params := withOptional(map[string]any{"target": target, "content": content, "policy": policy}, "expected", expected)
	return call(ctx, f, "fs.write", params, parseWriteResult)
}

// WriteBytes refuses payloads above MAX_BYTE_WRITE_BYTES before encoding:
// an oversized payload would otherwise fail at the transport frame as
// FS_IO_ERROR.
func (f *SshFileSystem) WriteBytes(ctx context.Context, target dshfs.FsTarget, data []byte, expected *dshfs.FsWriteIntent, sandboxPolicy *sandbox.SandboxExecutionPolicy) (dshfs.FsWriteBytesOutcome, error) {
	if len(data) > ssh.MAX_BYTE_WRITE_BYTES {
		return dshfs.FsWriteBytesOutcome{}, dshfs.NewFsError("SSH byte write exceeds the 8 MiB limit", "FS_TOO_LARGE", nil)
	}
	policy, err := f.resolvePolicy(sandboxPolicy)
	if err != nil {
		return dshfs.FsWriteBytesOutcome{}, err
	}
	content := base64.StdEncoding.EncodeToString(data)
	params := withOptional(map[string]any{"target": target, "data": content, "policy": policy}, "expected", expected)
	return call(ctx, f, "fs.writeBytes", params, parseWriteBytesResult)
}

// EditText edits remotely under the explicit or deployment policy.
func (f *SshFileSystem) EditText(ctx context.Context, target dshfs.FsTarget, edit dshfs.FsEditRequest, expected *dshfs.FsVersion, sandboxPolicy *sandbox.SandboxExecutionPolicy) (dshfs.FsEditOutcome, error) {
	policy, err := f.resolvePolicy(sandboxPolicy)
	if err != nil {
		return dshfs.FsEditOutcome{}, err
	}
	params := withOptional(map[string]any{"target": target, "edit": edit, "policy": policy}, "expected", versionGuard(expected))
	return call(ctx, f, "fs.edit", params, parseEditResult)
}

// PatchText patches remotely under the explicit or deployment policy.
func (f *SshFileSystem) PatchText(ctx context.Context, target dshfs.FsTarget, hunks []fspatch.PatchHunk, expected *dshfs.FsVersion, sandboxPolicy *sandbox.SandboxExecutionPolicy) (dshfs.FsEditOutcome, error) {
	policy, err := f.resolvePolicy(sandboxPolicy)
	if err != nil {
		return dshfs.FsEditOutcome{}, err
	}
	if hunks == nil {
		hunks = []fspatch.PatchHunk{}
	}
	params := withOptional(map[string]any{"target": target, "hunks": hunks, "policy": policy}, "expected", versionGuard(expected))
	return call(ctx, f, "fs.patch", params, parseEditResult)
}

// DeleteFile deletes remotely under the explicit or deployment policy.
func (f *SshFileSystem) DeleteFile(ctx context.Context, target dshfs.FsTarget, expected *dshfs.FsVersion, sandboxPolicy *sandbox.SandboxExecutionPolicy) (dshfs.FsDeleteOutcome, error) {
	policy, err := f.resolvePolicy(sandboxPolicy)
	if err != nil {
		return dshfs.FsDeleteOutcome{}, err
	}
	params := withOptional(map[string]any{"target": target, "policy": policy}, "expected", versionGuard(expected))
	return call(ctx, f, "fs.delete", params, parseDeleteResult)
}

// MoveFile moves remotely under the explicit or deployment policy.
func (f *SshFileSystem) MoveFile(ctx context.Context, source, destination dshfs.FsTarget, options dshfs.MoveOptions, sandboxPolicy *sandbox.SandboxExecutionPolicy) (dshfs.FsMoveOutcome, error) {
	policy, err := f.resolvePolicy(sandboxPolicy)
	if err != nil {
		return dshfs.FsMoveOutcome{}, err
	}
	wire := map[string]any{}
	if options.Hunks != nil {
		wire["hunks"] = options.Hunks
	}
	withOptional(wire, "expectedSource", versionGuard(options.ExpectedSource))
	withOptional(wire, "expectedDestination", options.ExpectedDestination)
	params := map[string]any{"source": source, "destination": destination, "options": wire, "policy": policy}
	return call(ctx, f, "fs.move", params, parseMoveResult)
}

// call sends one helper request; known remote filesystem codes survive,
// everything else becomes FS_ABORTED (cancelled caller) or FS_IO_ERROR.
func call[T any](ctx context.Context, f *SshFileSystem, method string, params any, schema ssh.Schema[T]) (T, error) {
	var zero T
	raw, err := f.ssh.Request(ctx, method, params, false)
	if err == nil {
		var value T
		if value, err = schema(raw); err == nil {
			return value, nil
		}
	}
	var remote *ssh.RemoteOperationError
	if errors.As(err, &remote) && remote.Code != "" && slices.Contains(dshfs.FS_ERROR_CODES, remote.Code) {
		return zero, dshfs.NewFsError(remote.Message, remote.Code, err)
	}
	code := "FS_IO_ERROR"
	if ctx != nil && ctx.Err() != nil {
		code = "FS_ABORTED"
	}
	return zero, dshfs.NewFsError(err.Error(), code, err)
}

// posixRelative is `posix.relative(from, to)` for absolute paths.
func posixRelative(from, to string) string {
	from, to = path.Clean("/"+from), path.Clean("/"+to)
	if from == to {
		return ""
	}
	fromParts := strings.Split(strings.TrimPrefix(from, "/"), "/")
	toParts := strings.Split(strings.TrimPrefix(to, "/"), "/")
	if from == "/" {
		fromParts = nil
	}
	if to == "/" {
		toParts = nil
	}
	common := 0
	for common < len(fromParts) && common < len(toParts) && fromParts[common] == toParts[common] {
		common++
	}
	parts := make([]string, 0, len(fromParts)-common+len(toParts)-common)
	for range fromParts[common:] {
		parts = append(parts, "..")
	}
	parts = append(parts, toParts[common:]...)
	return strings.Join(parts, "/")
}

// posixFileURL is Node's POSIX `pathToFileURL(path).href`: the resolved
// path percent-encoded with the WHATWG path set plus `%`, `\`, newline,
// carriage return and tab. The SSH client is always POSIX, so the host
// platform's path flavor never applies.
func posixFileURL(value string) string {
	trailing := strings.HasSuffix(value, "/")
	resolved := path.Clean("/" + value)
	if trailing && !strings.HasSuffix(resolved, "/") {
		resolved += "/"
	}
	const hex = "0123456789ABCDEF"
	var out strings.Builder
	out.WriteString("file://")
	for i := 0; i < len(resolved); i++ {
		c := resolved[i]
		encode := c <= 0x20 || c >= 0x7F
		switch c {
		case '"', '#', '%', '<', '>', '?', '`', '{', '}', '\\':
			encode = true
		}
		if encode {
			out.WriteByte('%')
			out.WriteByte(hex[c>>4])
			out.WriteByte(hex[c&0x0F])
			continue
		}
		out.WriteByte(c)
	}
	return out.String()
}

// Plugin is the Loader row `@deepseek-ai/dsh-fs-ssh`: it provides `ctx.fs`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject is DSH `static inject = ['ssh', 'sandboxPolicy']`.
func (*Plugin) Inject() []string { return []string{ssh.ServiceName, sandboxpolicy.ServiceName} }

// Activate provides `ctx.fs` over the injected connection and policy.
func (*Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	connection, err := ctx.Require(ssh.Key)
	if err != nil {
		return err
	}
	policy, err := ctx.Require(sandboxpolicy.Key)
	if err != nil {
		return err
	}
	_, err = ctx.Provide(dshfs.Key, dshfs.FileSystem(NewSshFileSystem(connection, servicePolicy{policy})))
	return err
}
