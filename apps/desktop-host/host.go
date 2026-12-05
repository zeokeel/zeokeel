// Port of DSH apps/desktop-host/src/index.ts.
//
// DSH's Desktop Host is a private Node-mode child process: Electron hands it
// the startup credential over `child_process` IPC, it launches the Desktop
// profile's Web Host, answers `ready {url, injections}`, and carries the
// file-drag, quit-inspection, update-admission, platform-session, and
// plugin-operation diagnostics requests that only a desktop shell needs.
//
// ZeoKeel's Host runs in the same process as the shell (PLAN.md §2.1), so the
// child-process channel becomes this Go API: Start boots the Web Host, Handle
// dispatches one decoded request, and every module above is installed on the
// booted tree. Stop disposes the tree once.
//
// Deviation (PARITY.md): there is no separate Desktop profile, so the shell
// boots the shipped `web` profile; the Desktop login is therefore not a Loader
// row but the `host-authentication-desktop` plugin mounted in-process with the
// credential this Host received on the private channel (credential.go). With
// Options.Credential the shell authenticates with `dsh-desktop-session`; without
// it the launcher token remains the fallback (and `zeokeel web` is unchanged).

package desktophost

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	cli "github.com/zeokeel/zeokeel/apps/cli"
	deepseekaccount "github.com/zeokeel/zeokeel/packages/account/deepseek-account"
	workspacefiles "github.com/zeokeel/zeokeel/packages/api/workspace-files"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/fs/fs"
	authenticationdesktop "github.com/zeokeel/zeokeel/packages/host/authentication-desktop"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
)

// Options are the process facts a Desktop Host starts from.
type Options struct {
	// Args are the Host's own arguments (DSH argv[5:]; the shell passes none).
	Args []string
	// Home overrides the Harness home (default: ZEOKEEL_HOME, then
	// ~/.zeokeel).
	Home string
	// Credential is the Desktop login the shell owns. When set, the Host
	// waits for its one-time delivery before it boots, mounts the
	// `host-authentication-desktop` verifier with the received secret, and
	// answers a desktop Cookie the shell presents on every forwarded request
	// (DSH's private parent channel). The launcher token is then neither
	// needed nor published.
	Credential *DesktopCredential
	// Stderr receives diagnostics; nil discards them.
	Stderr io.Writer
	// LookupEnv reads the environment; nil uses os.LookupEnv.
	LookupEnv func(string) (string, bool)
	// OnPluginOperation receives bounded plugin-management diagnostics.
	OnPluginOperation func(PluginOperationRecord)
	// OnPlatformSession receives the current Platform credential, or nil when
	// it is cleared.
	OnPlatformSession func(*deepseekaccount.PlatformSession)
}

// Host is a booted Desktop Host.
type Host struct {
	options Options
	session *cli.WebSession

	inspectQuit func(context.Context) (DesktopQuitInspection, error)
	updateTasks func(context.Context, string) (bool, error)

	// receipt is the accepted Desktop credential delivery; cookie is the
	// Cookie header the shell presents, in credential mode only.
	receipt *SecretReceipt
	cookie  string

	mu      sync.Mutex
	drags   map[int64]context.CancelFunc
	closed  bool
	running bool
}

// Start boots the Web Host the desktop window loads.
//
// It matches the reference launch arguments (`--no-open --host 127.0.0.1
// --port 0`) so the listener is loopback-only on an OS-assigned port.
//
// With Options.Credential the Desktop login replaces the launcher token: the
// credential must be delivered before the profile boots, and the Host then
// authenticates its own shell with it (`host-authentication-desktop`), exactly
// as DSH's desktop-host admits `dsh-desktop-session` before publishing `ready`.
func Start(options Options) (*Host, error) {
	host := &Host{options: options, drags: map[int64]context.CancelFunc{}, running: true}
	if options.Credential != nil {
		if err := host.acceptCredential(); err != nil {
			return nil, err
		}
	}
	args := append([]string{"--no-open", "--host", "127.0.0.1", "--port", "0"}, options.Args...)
	session, err := cli.StartWeb(cli.WebOptions{
		Args:      args,
		Home:      options.Home,
		Stderr:    options.Stderr,
		LookupEnv: options.LookupEnv,
	})
	if err != nil {
		host.releaseCredential()
		return nil, err
	}
	host.session = session
	if err := host.install(); err != nil {
		_ = session.Dispose()
		host.releaseCredential()
		return nil, err
	}
	if host.receipt != nil {
		if err := host.installDesktopAuthentication(); err != nil {
			_ = session.Dispose()
			host.releaseCredential()
			return nil, err
		}
	}
	return host, nil
}

// credentialTimeout bounds the wait for the shell's one-time delivery. The
// shell delivers before it calls Start, so the bound only reports a caller
// that forgot to deliver instead of hanging the window forever.
const credentialTimeout = 30 * time.Second

// acceptCredential installs the receipt on the private channel and waits for
// the platform to deliver the credential (DSH `receiveDesktopSecret` +
// `await authentication.secret`, before the profile boots).
func (h *Host) acceptCredential() error {
	credential := h.options.Credential
	receipt := ReceiveSecret(credential.Channel())
	ctx, cancel := context.WithTimeout(context.Background(), credentialTimeout)
	defer cancel()
	if _, err := receipt.Wait(ctx); err != nil {
		receipt.Dispose()
		return err
	}
	h.receipt = receipt
	return nil
}

// installDesktopAuthentication mounts the Desktop verifier with the received
// credential and proves it accepts that credential, which is the Host-side
// admission DSH performs before it publishes `ready`.
func (h *Host) installDesktopAuthentication() error {
	ctx := h.session.App.Ctx
	credential := h.options.Credential
	// The verifier reads the credential at activation exactly as DSH's row
	// does with `readSecret: () => secret`; the value never reaches a config
	// file, a log line, or the page.
	if _, err := ctx.Plugin(authenticationdesktop.Plugin{}, authenticationdesktop.Config{
		ReadSecret: credential.Secret,
	}); err != nil {
		return err
	}
	service, err := cordis.Require(ctx, connection.Key)
	if err != nil {
		return err
	}
	server, _ := ctx.Get(webserver.Key)
	authority := "127.0.0.1"
	if server != nil && server.Host() != "" {
		authority = server.Host()
	}
	admission := service.Admit(&connection.ConnectionTrustRequest{
		Headers: http.Header{"Host": {authority}, "Cookie": {credential.Cookie()}},
		Method:  http.MethodGet,
	})
	if admission.Peer == nil {
		return errors.New("desktop host: the Desktop authentication provider did not accept its startup credential")
	}
	h.cookie = credential.Cookie()
	return nil
}

// releaseCredential drops the accepted credential: the receipt stops listening
// and the channel ends, so a pending or later delivery cannot revive it.
func (h *Host) releaseCredential() {
	if h.receipt != nil {
		h.receipt.Dispose()
		h.receipt = nil
	}
	h.cookie = ""
	if h.options.Credential != nil {
		h.options.Credential.channel.Close()
	}
}

// DesktopCookie is the Cookie header the shell presents to the Host in
// credential mode (`dsh-desktop-session=<secret>`), or "" when the Host boots
// without a Desktop credential.
func (h *Host) DesktopCookie() string {
	if h == nil {
		return ""
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return ""
	}
	return h.cookie
}

// install wires the desktop-side capabilities onto the booted tree.
func (h *Host) install() error {
	ctx := h.session.App.Ctx
	inspect, err := InstallDesktopQuitInspection(ctx)
	if err != nil {
		return err
	}
	h.inspectQuit = inspect
	control, err := InstallDesktopUpdateTaskControl(ctx)
	if err != nil {
		return err
	}
	h.updateTasks = control
	if h.options.OnPluginOperation != nil {
		receive := h.options.OnPluginOperation
		if err := InstallOperationDiagnostics(ctx, func(record PluginOperationRecord) error {
			receive(record)
			return nil
		}, 32, NewRunID()); err != nil {
			return err
		}
	}
	if h.options.OnPlatformSession != nil {
		if err := InstallPlatformSessionPublisher(ctx, h.options.OnPlatformSession); err != nil {
			return err
		}
	}
	return nil
}

// URL is the loopback entry URL the window loads.
//
// Without a Desktop credential it is the launcher URL, token included, exactly
// as `zeokeel web` prints it. With one, the token is not part of the shell's
// path at all, so the Host answers the bare base URL.
func (h *Host) URL() string {
	if h == nil || h.session == nil {
		return ""
	}
	if h.DesktopCookie() != "" {
		return h.session.Info.BaseURL
	}
	return h.session.Info.LoginURL
}

// Origin is the loopback origin without the launch token.
func (h *Host) Origin() string {
	if h == nil || h.session == nil {
		return ""
	}
	return h.session.Info.Origin
}

// Session is the booted profile this Host owns (nil before Start or after
// Stop). The shell and its tests use it to reach the same services the Host
// installed; it is not part of the wire protocol.
func (h *Host) Session() *cli.WebSession {
	if h == nil {
		return nil
	}
	return h.session
}

// InspectQuit answers whether quitting now would interrupt work, or what an
// armed reminder still holds.
func (h *Host) InspectQuit(ctx context.Context) (DesktopQuitInspection, error) {
	if h == nil || h.closed {
		return DesktopQuitInspection{}, errors.New("desktop quit: Host is stopping")
	}
	if h.inspectQuit == nil {
		return DesktopQuitInspection{}, errors.New("desktop quit: task services are unavailable")
	}
	return h.inspectQuit(ctx)
}

// UpdateTasks inspects, locks, or unlocks update admission.
func (h *Host) UpdateTasks(ctx context.Context, action string) (bool, error) {
	if h == nil || h.closed {
		return true, errors.New("desktop update: Host is stopping")
	}
	if h.updateTasks == nil {
		return true, errors.New("desktop update: task services are unavailable")
	}
	return h.updateTasks(ctx, action)
}

// DragResource authorizes one dragged file and returns the shell-facing
// answer; the shell treats any failure as an unavailable resource.
func (h *Host) DragResource(ctx context.Context, requestID int64, address string) *LocalDragResource {
	if h == nil || h.closed || h.session == nil {
		return nil
	}
	readCtx, cancel := context.WithCancel(ctx)
	h.mu.Lock()
	h.drags[requestID] = cancel
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.drags, requestID)
		h.mu.Unlock()
		cancel()
	}()
	fileSystem, hasFS := h.session.App.Ctx.Get(fs.Key)
	workspaceFileService, hasWorkspaceFiles := h.session.App.Ctx.Get(workspacefiles.Key)
	if !hasFS || !hasWorkspaceFiles {
		return nil
	}
	resource, err := ResolveLocalDragResource(fileSystem, workspaceFileService, address, readCtx)
	if err != nil {
		if h.options.Stderr != nil {
			fmt.Fprintf(h.options.Stderr, "desktop host: file drag: %s\n", err)
		}
		return nil
	}
	return resource
}

// CancelDrag aborts one in-flight drag authorization.
func (h *Host) CancelDrag(requestID int64) {
	h.mu.Lock()
	cancel := h.drags[requestID]
	h.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// Handle dispatches one decoded shell request and returns the reply object
// (one of the Reply types) or nil for requests the shell answers itself.
func (h *Host) Handle(ctx context.Context, data []byte) (any, error) {
	request, err := ParseRequest(data)
	if err != nil {
		return nil, err
	}
	switch request.Kind {
	case MessageFileDragResource:
		resource := h.DragResource(ctx, request.RequestID, request.Address)
		reply := &LocalDragResourceReply{Type: MessageFileDragResource, RequestID: request.RequestID, Resource: resource}
		if resource == nil {
			reply.Error = "File drag resource unavailable"
		}
		return reply, nil
	case MessageFileDragCancel:
		h.CancelDrag(request.RequestID)
		return nil, nil
	case MessageQuitInspection:
		inspection, err := h.InspectQuit(ctx)
		if err != nil {
			// The shell treats an unknown state as interruptible work and asks
			// before quitting.
			return &QuitInspectionReply{Type: MessageQuitInspection, RequestID: request.RequestID,
				ActiveTasks: true, ScheduledTasks: false, Error: err.Error()}, nil
		}
		return &QuitInspectionReply{Type: MessageQuitInspection, RequestID: request.RequestID,
			ActiveTasks: inspection.ActiveTasks, ScheduledTasks: inspection.ScheduledTasks}, nil
	case MessageUpdateTasks:
		active, err := h.UpdateTasks(ctx, request.Action)
		if err != nil {
			return &UpdateTasksReply{Type: MessageUpdateTasks, RequestID: request.RequestID,
				Active: true, Error: err.Error()}, nil
		}
		return &UpdateTasksReply{Type: MessageUpdateTasks, RequestID: request.RequestID, Active: active}, nil
	case MessageShutdown:
		return nil, h.Stop()
	case MessageDesktopAuth:
		// The credential travels on the private channel before startup
		// (credential.go); a request message cannot carry it a second time.
		return nil, errors.New("desktop-host: the desktop credential is read on the private channel at startup")
	case MessageSharedTexture:
		return nil, ErrSharedTextureUnavailable
	}
	return nil, ErrRequestInvalid
}

// Running reports whether the tree is still booted.
func (h *Host) Running() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.running && !h.closed
}

// Stop shuts the tree down once (DSH `stop`).
func (h *Host) Stop() error {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil
	}
	h.closed = true
	h.running = false
	for id, cancel := range h.drags {
		cancel()
		delete(h.drags, id)
	}
	h.mu.Unlock()
	// The credential is dropped with the tree: the receipt stops listening, an
	// undelivered message can never arrive, and the shell's Cookie stops
	// working because the verifier is disposed with the profile.
	h.releaseCredential()
	if h.session == nil {
		return nil
	}
	return h.session.Dispose()
}

// Dispose is Stop under the io.Closer shape.
func (h *Host) Dispose() error { return h.Stop() }

// NewRunID returns a fresh Host-lifetime identity (DSH `randomUUID()`): a
// version 4 UUID in canonical lower-case form.
func NewRunID() RunID {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		// crypto/rand does not fail on supported platforms; a zero id would
		// only lose diagnostic correlation, never credentials.
		return "00000000-0000-4000-8000-000000000000"
	}
	value[6] = (value[6] & 0x0f) | 0x40
	value[8] = (value[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", value[0:4], value[4:6], value[6:8], value[8:10], value[10:16])
}
