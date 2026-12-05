// Go-only (no DSH file): the services this package reads from but does not
// own. `ctx.fs` is the ported dsh-fs service (aliases below) and
// `ctx.sandboxPolicy` the ported sandbox-policy (`sandboxpolicy.Key`). DSH
// types the optional `ctx.sessionProjectionCache` through
// `@deepseek-ai/dsh-session-projection-cache`, not ported yet: the interface
// lists exactly the member this package calls, under the DSH service name
// (PARITY.md).

package workspacefiles

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
)

// The `ctx.fs` vocabulary is dsh-fs's (packages/fs/fs).
type (
	// FsTarget is a path resolved by a backend into a stable identity.
	FsTarget = dshfs.FsTarget
	// FsInfo is what FileSystem.Stat returns.
	FsInfo = dshfs.FsInfo
	// FsPathInfo is FileSystem.Lstat's result.
	FsPathInfo = dshfs.FsPathInfo
	// FsDirEntry is one direct child returned by FileSystem.ListDir.
	FsDirEntry = dshfs.FsDirEntry
	// FileSystem is the `ctx.fs` service.
	FileSystem = dshfs.FileSystem
)

// SessionProjectionCache is the optional `ctx.sessionProjectionCache` member
// this package uses: `cachedSnapshot(header, ['workingDirectory'])?.values.workingDirectory`.
type SessionProjectionCache interface {
	CachedWorkingDirectory(header session.SessionHeader) (directory string, ok bool)
}

// Service names of the seams, verbatim from DSH.
const (
	FsServiceName                     = dshfs.ServiceName
	SessionProjectionCacheServiceName = "sessionProjectionCache"
	// EventFsObserved is the instrumented observation event (`fs/observed`):
	// args (FsTarget, observation).
	EventFsObserved = dshfs.EventObserved
)

// Consumer-side keys: the kernel type-asserts the provided value against the
// interface, so any owner value implementing it is accepted.
var (
	fsKey                     = dshfs.Key
	sessionProjectionCacheKey = cordis.NewServiceKey[SessionProjectionCache](SessionProjectionCacheServiceName)
)
