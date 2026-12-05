// Port of DSH packages/api/session-controller/tests/session-open-workspace-path.host.spec.ts.
//
// The desktop Remote methods over the composed Host: capability reporting,
// Host path verification through the composed filesystem, and the three
// native handoffs (default application, registered application, file-manager
// reveal).

package sessioncontroller

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/fs/fs"
	nativecommand "github.com/zeokeel/zeokeel/packages/util/native-command"
)

// mappedFileSystem is a filesystem whose Host mapping and process path a test
// overrides (DSH spies on `ctx.fs`).
type mappedFileSystem struct {
	fs.FileSystem
	mapped func(string) (string, bool)
	path   func(fs.FsTarget) string
}

func (m *mappedFileSystem) ProcessPathFromHostPath(hostPath string) (string, bool) {
	if m.mapped != nil {
		return m.mapped(hostPath)
	}
	return m.FileSystem.ProcessPathFromHostPath(hostPath)
}

func (m *mappedFileSystem) ProcessPath(target fs.FsTarget) string {
	if m.path != nil {
		return m.path(target)
	}
	return m.FileSystem.ProcessPath(target)
}

// desktopHost is the fixture with the desktop hooks replaced.
type desktopHost struct {
	*testHost
	opened          []string
	revealed        []string
	applied         []string
	queried         []string
	applications    []nativecommand.NativeFileApplication
	openErr         error
	queryErr        error
	canOpen         *bool
	capabilityCalls int
}

// newDesktopHost composes the fixture and installs recording hooks.
func newDesktopHost(t *testing.T, options Options) *desktopHost {
	t.Helper()
	h := &desktopHost{testHost: newTestHost(t, options)}
	inner := h.controller.desktop.provider
	configured := h.controller.desktop.canOpenPath
	h.controller.desktop = desktopHooks{
		openPath: func(_ context.Context, path string) error {
			h.opened = append(h.opened, path)
			return h.openErr
		},
		revealPath: func(_ context.Context, path string) error {
			h.revealed = append(h.revealed, path)
			return h.openErr
		},
		openFileApplication: func(_ context.Context, path, application string) error {
			h.applied = append(h.applied, path+"|"+application)
			return h.openErr
		},
		fileApplications: func(_ context.Context, path string) ([]nativecommand.NativeFileApplication, error) {
			h.queried = append(h.queried, path)
			return h.applications, h.queryErr
		},
		canOpenPath: func() bool {
			h.capabilityCalls++
			if h.canOpen != nil {
				return *h.canOpen
			}
			return configured()
		},
		provider: inner,
	}
	return h
}

// testSignal is a background Remote signal.
func testSignal() context.Context { return context.Background() }

func TestCanOpenWorkspacePathReportsTheCapabilityWithoutASession(t *testing.T) {
	unavailable := false
	h := newDesktopHost(t, Options{NativeOpen: &unavailable, ListWorkSliceMs: DefaultListWorkSliceMs})
	if h.controller.CanOpenWorkspacePath() {
		t.Fatal("configured nativeOpen=false must report no opener")
	}
	if len(h.agents.List()) != 0 {
		t.Fatal("capability reporting must not activate an Agent")
	}
}

func TestCanOpenWorkspacePathFollowsConfigInjectedOpenerAndProbe(t *testing.T) {
	unavailable := false
	configured := newDesktopHost(t, Options{NativeOpen: &unavailable, ListWorkSliceMs: DefaultListWorkSliceMs})
	if configured.controller.CanOpenWorkspacePath() {
		t.Fatal("nativeOpen=false must win over the platform probe")
	}
	// DSH: an injected opener alone makes the deployment available.
	platform := nativecommand.CanOpenNativePath(nativecommand.PathOpenerInternals{})
	injected := newDesktopHost(t, Options{ListWorkSliceMs: DefaultListWorkSliceMs})
	if got := injected.controller.CanOpenWorkspacePath(); got != platform {
		t.Fatalf("probe answer = %v, want %v", got, platform)
	}
}

func TestOpenWorkspacePathHandsTheHostPathToTheOpenerUnchanged(t *testing.T) {
	h := newDesktopHost(t, Options{ListWorkSliceMs: DefaultListWorkSliceMs})
	value, err := h.controller.OpenWorkspacePath(&gateway.Invocation{Signal: testSignal()},
		SessionOpenWorkspacePathRequest{Path: "/workspace/project/src/a.ts"})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if !value.Opened {
		t.Fatal("open must confirm the handoff")
	}
	want, _ := filepath.Abs("/workspace/project/src/a.ts")
	if len(h.opened) != 1 || h.opened[0] != want {
		t.Fatalf("opened = %v, want [%s]", h.opened, want)
	}
	if len(h.agents.List()) != 0 {
		t.Fatal("opening a path must not activate an Agent")
	}
}

func TestOpenWorkspacePathNormalizesRelativeAndAbsolutePaths(t *testing.T) {
	h := newDesktopHost(t, Options{ListWorkSliceMs: DefaultListWorkSliceMs})
	if _, err := h.controller.OpenWorkspacePath(&gateway.Invocation{Signal: testSignal()},
		SessionOpenWorkspacePathRequest{Path: "/workspace/result.html"}); err != nil {
		t.Fatalf("absolute: %v", err)
	}
	if _, err := h.controller.OpenWorkspacePath(&gateway.Invocation{Signal: testSignal()},
		SessionOpenWorkspacePathRequest{Path: "result.html"}); err != nil {
		t.Fatalf("relative: %v", err)
	}
	relative, _ := filepath.Abs("result.html")
	absolute, _ := filepath.Abs("/workspace/result.html")
	if len(h.opened) != 2 || h.opened[0] != absolute || h.opened[1] != relative {
		t.Fatalf("opened = %v", h.opened)
	}
}

func TestOpenWorkspacePathRejectsAnEmptyPathBeforeOpening(t *testing.T) {
	h := newDesktopHost(t, Options{ListWorkSliceMs: DefaultListWorkSliceMs})
	_, err := h.controller.OpenWorkspacePath(&gateway.Invocation{Signal: testSignal()},
		SessionOpenWorkspacePathRequest{Path: ""})
	remote := gateway.RemoteErrorOf(err)
	if remote == nil || remote.Code != "gateway/bad-request" {
		t.Fatalf("err = %v, want gateway/bad-request", err)
	}
	if len(h.opened) != 0 {
		t.Fatal("an empty path must not reach the opener")
	}
}

func TestOpenWorkspacePathPreservesFailureAndCancellation(t *testing.T) {
	h := newDesktopHost(t, Options{ListWorkSliceMs: DefaultListWorkSliceMs})
	h.openErr = errors.New("Command failed: powershell.exe -EncodedCommand private-script-text")
	_, err := h.controller.OpenWorkspacePath(&gateway.Invocation{Signal: testSignal()},
		SessionOpenWorkspacePathRequest{Path: "result.html"})
	remote := gateway.RemoteErrorOf(err)
	if remote == nil || remote.Code != "gateway/internal" || remote.Message != "path open failed" {
		t.Fatalf("err = %v, want gateway/internal path open failed", err)
	}
	if strings.Contains(err.Error(), "private-script-text") {
		t.Fatal("the browser must not receive the native command text")
	}

	aborted, cancel := context.WithCancelCause(context.Background())
	cancel(gateway.NewRemoteError("gateway/cancelled", "path open was aborted", map[string]any{}))
	_, err = h.controller.OpenWorkspacePath(&gateway.Invocation{Signal: aborted},
		SessionOpenWorkspacePathRequest{Path: "result.html"})
	remote = gateway.RemoteErrorOf(err)
	if remote == nil || remote.Code != "gateway/cancelled" {
		t.Fatalf("err = %v, want gateway/cancelled", err)
	}
}

func TestOpenWorkspacePathRevealsSeparatelyFromTheDefaultApplication(t *testing.T) {
	h := newDesktopHost(t, Options{ListWorkSliceMs: DefaultListWorkSliceMs})
	if _, err := h.controller.OpenWorkspacePath(&gateway.Invocation{Signal: testSignal()},
		SessionOpenWorkspacePathRequest{Path: "/workspace/report.txt", Action: "reveal"}); err != nil {
		t.Fatalf("reveal: %v", err)
	}
	want, _ := filepath.Abs("/workspace/report.txt")
	if len(h.revealed) != 1 || h.revealed[0] != want {
		t.Fatalf("revealed = %v", h.revealed)
	}
	if len(h.opened) != 0 {
		t.Fatal("reveal must not use the default-application opener")
	}
}

func TestWorkspaceDesktopReportsTheHostMetadata(t *testing.T) {
	h := newDesktopHost(t, Options{ListWorkSliceMs: DefaultListWorkSliceMs})
	desktop := h.controller.WorkspaceDesktop()
	if desktop.Name == "" {
		t.Fatal("workspaceDesktop must name the Host")
	}
	manager := nativecommand.NativeFileManagerOf(nativecommand.PathOpenerInternals{})
	// Available follows the opener capability; the manager name follows the
	// platform, so a headless Linux reports `directory` while unavailable.
	if desktop.Available != h.controller.CanOpenWorkspacePath() {
		t.Fatalf("desktop = %+v, capability = %v", desktop, h.controller.CanOpenWorkspacePath())
	}
	if manager == "" {
		if desktop.FileManager != nil {
			t.Fatalf("unsupported desktop = %+v", desktop)
		}
		return
	}
	if desktop.FileManager == nil || *desktop.FileManager != string(manager) {
		t.Fatalf("desktop = %+v", desktop)
	}
}

func TestWorkspacePathApplicationsUsesTheSameVerificationAsOpening(t *testing.T) {
	h := newDesktopHost(t, Options{ListWorkSliceMs: DefaultListWorkSliceMs})
	available := true
	h.canOpen = &available
	icon := "data:image/png;base64,AAAA"
	h.applications = []nativecommand.NativeFileApplication{
		{ID: "/Applications/Music.app", Name: "Music", Default: true, Icon: &icon},
	}
	value, err := h.controller.WorkspacePathApplications(&gateway.Invocation{Signal: testSignal()},
		WorkspacePathApplicationsRequest{Path: "/file.mp3"})
	if err != nil {
		t.Fatalf("applications: %v", err)
	}
	if len(value) != 1 || value[0].ID != "/Applications/Music.app" || !value[0].Default {
		t.Fatalf("applications = %+v", value)
	}
	if _, err := h.controller.OpenWorkspacePath(&gateway.Invocation{Signal: testSignal()},
		SessionOpenWorkspacePathRequest{Path: "/file.mp3", Application: value[0].ID}); err != nil {
		t.Fatalf("open with application: %v", err)
	}
	if len(h.applied) != 1 || !strings.HasSuffix(h.applied[0], "|/Applications/Music.app") {
		t.Fatalf("applied = %v", h.applied)
	}
}

func TestDesktopPathsWithoutAVerifiedHostMappingAreRejected(t *testing.T) {
	h := newDesktopHost(t, Options{ListWorkSliceMs: DefaultListWorkSliceMs})
	inner := h.controller.desktop.provider
	h.controller.desktop.provider = func() (fs.FileSystem, bool) {
		provider, ok := inner()
		if !ok {
			return nil, false
		}
		return &mappedFileSystem{FileSystem: provider, mapped: func(string) (string, bool) { return "", false }}, true
	}
	_, err := h.controller.OpenWorkspacePath(&gateway.Invocation{Signal: testSignal()},
		SessionOpenWorkspacePathRequest{Path: "/remote/report.html"})
	remote := gateway.RemoteErrorOf(err)
	if remote == nil || remote.Code != "gateway/bad-request" || remote.Message != "Path has no verified Host path" {
		t.Fatalf("err = %v, want the verified-Host-path refusal", err)
	}
	available := true
	h.canOpen = &available
	_, err = h.controller.WorkspacePathApplications(&gateway.Invocation{Signal: testSignal()},
		WorkspacePathApplicationsRequest{Path: "/remote/report.html"})
	if remote := gateway.RemoteErrorOf(err); remote == nil || remote.Code != "gateway/bad-request" {
		t.Fatalf("err = %v, want gateway/bad-request", err)
	}
	if len(h.opened) != 0 || len(h.queried) != 0 {
		t.Fatal("an unmapped path must not reach the desktop")
	}
}

func TestDesktopPathsThatResolveElsewhereAreRejected(t *testing.T) {
	h := newDesktopHost(t, Options{ListWorkSliceMs: DefaultListWorkSliceMs})
	inner := h.controller.desktop.provider
	h.controller.desktop.provider = func() (fs.FileSystem, bool) {
		provider, ok := inner()
		if !ok {
			return nil, false
		}
		return &mappedFileSystem{FileSystem: provider,
			path: func(fs.FsTarget) string { return "/different/report.html" }}, true
	}
	_, err := h.controller.OpenWorkspacePath(&gateway.Invocation{Signal: testSignal()},
		SessionOpenWorkspacePathRequest{Path: "/report.html"})
	if remote := gateway.RemoteErrorOf(err); remote == nil || remote.Code != "gateway/bad-request" {
		t.Fatalf("err = %v, want gateway/bad-request", err)
	}
	if len(h.opened) != 0 {
		t.Fatal("a path resolving elsewhere must not reach the opener")
	}
}

func TestUnavailableDesktopSkipsQueriesAndRejectsAnEmptyQueryPath(t *testing.T) {
	unavailable := false
	h := newDesktopHost(t, Options{NativeOpen: &unavailable, ListWorkSliceMs: DefaultListWorkSliceMs})
	value, err := h.controller.WorkspacePathApplications(&gateway.Invocation{Signal: testSignal()},
		WorkspacePathApplicationsRequest{Path: "/file.mp3"})
	if err != nil || len(value) != 0 {
		t.Fatalf("value = %+v err = %v, want the empty list", value, err)
	}
	if len(h.queried) != 0 {
		t.Fatal("an unavailable desktop must not be queried")
	}
	available := true
	h.canOpen = &available
	_, err = h.controller.WorkspacePathApplications(&gateway.Invocation{Signal: testSignal()},
		WorkspacePathApplicationsRequest{Path: ""})
	if remote := gateway.RemoteErrorOf(err); remote == nil || remote.Code != "gateway/bad-request" {
		t.Fatalf("err = %v, want gateway/bad-request", err)
	}
	if len(h.queried) != 0 {
		t.Fatal("an empty path must not be queried")
	}
}

func TestApplicationQueryFailuresAndCancellationAreBounded(t *testing.T) {
	h := newDesktopHost(t, Options{ListWorkSliceMs: DefaultListWorkSliceMs})
	available := true
	h.canOpen = &available
	h.queryErr = errors.New("Command failed: osascript -e private-script-text")
	_, err := h.controller.WorkspacePathApplications(&gateway.Invocation{Signal: testSignal()},
		WorkspacePathApplicationsRequest{Path: "/file.mp3"})
	remote := gateway.RemoteErrorOf(err)
	if remote == nil || remote.Code != "gateway/internal" || remote.Message != "file application query failed" {
		t.Fatalf("err = %v, want gateway/internal file application query failed", err)
	}
	if strings.Contains(err.Error(), "private-script-text") {
		t.Fatal("the browser must not receive the native command text")
	}

	lifetime, cancel := context.WithCancelCause(context.Background())
	cancel(gateway.NewRemoteError("gateway/cancelled", "application query was aborted", map[string]any{}))
	_, err = h.controller.WorkspacePathApplications(&gateway.Invocation{Signal: lifetime},
		WorkspacePathApplicationsRequest{Path: "/file.mp3"})
	if remote := gateway.RemoteErrorOf(err); remote == nil || remote.Code != "gateway/cancelled" {
		t.Fatalf("err = %v, want gateway/cancelled", err)
	}
}
