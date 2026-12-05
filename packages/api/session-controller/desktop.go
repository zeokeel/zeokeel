// Port of DSH packages/api/session-controller/src/index.ts's desktop half:
// `canOpenWorkspacePath`, `workspaceDesktop`, `openWorkspacePath`,
// `workspacePathApplications` and `verifyDesktopPath`.
//
// The native handoffs are `@deepseek-ai/dsh-native-command` (packages/util/
// native-command): the default-application opener, the file-association query,
// the explicit-application opener, the file-manager reveal and the platform
// availability probe. DSH replaces each of them through
// `SessionControllerInternals` in direct unit tests; this port keeps the same
// seams as `desktopHooks`, so the wire behaviour is testable without a
// desktop.

package sessioncontroller

import (
	"context"
	"os"
	"path/filepath"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/fs/fs"
	nativecommand "github.com/zeokeel/zeokeel/packages/util/native-command"
)

// SessionOpenWorkspacePathRequest is DSH `SessionOpenWorkspacePathRequest`.
//
// `action` is `reveal` for a file-manager navigation; `application` names a
// registered application and is ignored for reveal; both are absent when the
// default application opens the path.
type SessionOpenWorkspacePathRequest struct {
	Action      string `json:"action,omitempty"`
	Application string `json:"application,omitempty"`
	// Path is the path after best-effort Session workspace resolution, in Host
	// filesystem syntax.
	Path string `json:"path"`
}

// SessionOpenWorkspacePathValue is DSH `SessionOpenWorkspacePathValue`: the
// opener accepted the path.
type SessionOpenWorkspacePathValue struct {
	Opened bool `json:"opened"`
}

// WorkspacePathApplicationsRequest is the `workspacePathApplications`
// parameter: a file path in Host filesystem syntax.
type WorkspacePathApplicationsRequest struct {
	Path string `json:"path"`
}

// WorkspaceDesktop is DSH `sessionController.workspaceDesktop()`: the serving
// desktop for authenticated file-action routes. DSH exposes it as a service
// method only (the client half's `present-open` route calls it), not as a
// Remote method.
type WorkspaceDesktop struct {
	Name string `json:"name"`
	// Available reports a usable opener on this desktop.
	Available bool `json:"available"`
	// FileManager is `finder`, `explorer`, `directory`, or null.
	FileManager *string `json:"fileManager"`
}

// desktopHooks are DSH `SessionControllerInternals`'s native handoffs plus
// the availability probe.
type desktopHooks struct {
	openPath            func(ctx context.Context, path string) error
	fileApplications    func(ctx context.Context, path string) ([]nativecommand.NativeFileApplication, error)
	openFileApplication func(ctx context.Context, path, application string) error
	revealPath          func(ctx context.Context, path string) error
	canOpenPath         func() bool
	// provider resolves the composed filesystem; a test seam for DSH's
	// `vi.spyOn(ctx.fs, 'processPathFromHostPath')`.
	provider func() (fs.FileSystem, bool)
}

// defaultDesktopHooks binds the hooks to the real native-command adapters.
// `canOpenPath` follows DSH's order: the configured `nativeOpen` wins, then an
// injected opener, then the platform probe.
func defaultDesktopHooks(ctx cordis.Context, options Options) desktopHooks {
	internals := nativecommand.PathOpenerInternals{}
	return desktopHooks{
		openPath: func(ctx context.Context, path string) error {
			return nativecommand.OpenNativeAssociatedPath(ctx, path, internals)
		},
		fileApplications: func(ctx context.Context, path string) ([]nativecommand.NativeFileApplication, error) {
			return nativecommand.NativeFileApplications(ctx, path, internals)
		},
		openFileApplication: func(ctx context.Context, path, application string) error {
			return nativecommand.OpenNativeFileApplication(ctx, path, application, internals)
		},
		revealPath: func(ctx context.Context, path string) error {
			return nativecommand.RevealNativePath(ctx, path, internals)
		},
		canOpenPath: func() bool {
			if options.NativeOpen != nil {
				return *options.NativeOpen
			}
			return nativecommand.CanOpenNativePath(internals)
		},
		provider: func() (fs.FileSystem, bool) {
			provider, ok := ctx.Get(fs.Key)
			if !ok || provider == nil {
				return nil, false
			}
			return provider, true
		},
	}
}

// CanOpenWorkspacePath reports whether this deployment can hand a Session
// workspace path to a native desktop (`session/canOpenWorkspacePath`).
func (c *SessionController) CanOpenWorkspacePath() bool { return c.desktop.canOpenPath() }

// WorkspaceDesktop describes the serving desktop for file-action routes.
func (c *SessionController) WorkspaceDesktop() WorkspaceDesktop {
	manager := nativecommand.NativeFileManagerOf(nativecommand.PathOpenerInternals{})
	desktop := WorkspaceDesktop{Name: hostName(), Available: manager != "" && c.desktop.canOpenPath()}
	if manager != "" {
		value := string(manager)
		desktop.FileManager = &value
	}
	return desktop
}

// OpenWorkspacePath verifies one path through the composed filesystem and
// opens it on the Host desktop.
func (c *SessionController) OpenWorkspacePath(
	inv *gateway.Invocation,
	request SessionOpenWorkspacePathRequest,
) (SessionOpenWorkspacePathValue, error) {
	signal := invocationSignal(inv)
	path, err := c.verifyDesktopPath(request.Path, signal)
	if err != nil {
		return SessionOpenWorkspacePathValue{}, err
	}
	if request.Action == "reveal" {
		err = c.desktop.revealPath(signal, path)
	} else if request.Application != "" {
		err = c.desktop.openFileApplication(signal, path, request.Application)
	} else {
		err = c.desktop.openPath(signal, path)
	}
	if err != nil {
		if signal.Err() != nil {
			return SessionOpenWorkspacePathValue{}, gateway.NewRemoteError("gateway/cancelled",
				"path open was aborted", map[string]any{})
		}
		if remote := gateway.RemoteErrorOf(err); remote != nil {
			return SessionOpenWorkspacePathValue{}, remote
		}
		return SessionOpenWorkspacePathValue{}, gateway.NewRemoteError("gateway/internal",
			"path open failed", map[string]any{})
	}
	return SessionOpenWorkspacePathValue{Opened: true}, nil
}

// WorkspacePathApplications queries the current file handlers on the serving
// desktop without activating an Agent.
func (c *SessionController) WorkspacePathApplications(
	inv *gateway.Invocation,
	request WorkspacePathApplicationsRequest,
) ([]nativecommand.NativeFileApplication, error) {
	if !c.desktop.canOpenPath() {
		return []nativecommand.NativeFileApplication{}, nil
	}
	signal := invocationSignal(inv)
	path, err := c.verifyDesktopPath(request.Path, signal)
	if err != nil {
		return nil, err
	}
	applications, err := c.desktop.fileApplications(signal, path)
	if err != nil {
		if signal.Err() != nil {
			return nil, gateway.NewRemoteError("gateway/cancelled",
				"application query was aborted", map[string]any{})
		}
		if remote := gateway.RemoteErrorOf(err); remote != nil {
			return nil, remote
		}
		return nil, gateway.NewRemoteError("gateway/internal",
			"file application query failed", map[string]any{})
	}
	return applications, nil
}

// verifyDesktopPath is DSH `verifyDesktopPath`: the Host form of the path,
// after the composed filesystem confirms it maps back to the same process
// path.
func (c *SessionController) verifyDesktopPath(path string, signal context.Context) (string, error) {
	if path == "" {
		return "", gateway.NewRemoteError("gateway/bad-request",
			"A non-empty file path is required", map[string]any{})
	}
	if err := aborted(signal); err != nil {
		return "", err
	}
	hostPath, err := filepath.Abs(path)
	if err != nil {
		return "", gateway.NewRemoteError("gateway/bad-request",
			"Path has no verified Host path", map[string]any{})
	}
	provider, ok := c.desktop.provider()
	if !ok {
		return "", gateway.NewRemoteError("gateway/bad-request",
			"Path has no verified Host path", map[string]any{})
	}
	mapped, ok := provider.ProcessPathFromHostPath(hostPath)
	if !ok {
		return "", gateway.NewRemoteError("gateway/bad-request",
			"Path has no verified Host path", map[string]any{})
	}
	target, err := provider.Resolve(signal, mapped, fs.ResolveOptions{})
	if err != nil {
		return "", gateway.NewRemoteError("gateway/bad-request",
			"Path has no verified Host path", map[string]any{})
	}
	if provider.ProcessPath(target) != hostPath {
		return "", gateway.NewRemoteError("gateway/bad-request",
			"Path has no verified Host path", map[string]any{})
	}
	if err := aborted(signal); err != nil {
		return "", err
	}
	return hostPath, nil
}

// hostName is DSH `hostname()`.
func hostName() string {
	name, err := os.Hostname()
	if err != nil || name == "" {
		return ""
	}
	return name
}
