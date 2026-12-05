// Port of DSH packages/experimental/liveshare/src/owner-gateway/worker.ts.
//
// Owner-side gateway worker: one worker multiplexes every share over the IPC
// channel to the owner host. DSH runs it as a separate Node process started by
// host/tunnel-worker.ts; a Go host is one process, so the same worker runs as a
// goroutine and the channel is an in-memory one (see PARITY.md deviation 12).
// Every frame, command, event, retry schedule, and refusal is the one DSH's
// worker uses, so a fake Relay cannot tell the two apart.

package liveshare

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/zeokeel/zeokeel/packages/experimental/liveshare-protocol"
)

// gatewayHeartbeatInterval is how often one share's Relay socket is pinged.
const gatewayHeartbeatInterval = 25 * time.Second

// gatewayMaxMissedPongs is the number of consecutive unanswered heartbeats
// tolerated before this worker drops its own Relay socket.
const gatewayMaxMissedPongs = 2

// WorkerLogger is the diagnostic sink the gateway worker writes to; DSH uses
// `console.warn`/`console.log`.
type WorkerLogger interface {
	Warn(msg string, args ...any)
	Info(msg string, args ...any)
	Error(msg string, args ...any)
}

// slogWorkerLogger adapts slog to the worker's two levels.
type slogWorkerLogger struct{ logger *slog.Logger }

func (l slogWorkerLogger) Warn(msg string, args ...any)  { l.logger.Warn(msg, args...) }
func (l slogWorkerLogger) Info(msg string, args ...any)  { l.logger.Info(msg, args...) }
func (l slogWorkerLogger) Error(msg string, args ...any) { l.logger.Error(msg, args...) }

// defaultWorkerLogger is used when the caller supplies none.
var defaultWorkerLogger WorkerLogger = slogWorkerLogger{logger: slog.Default()}

// WorkerIPC is the host-to-worker and worker-to-host channel (DSH's Node IPC).
type WorkerIPC interface {
	// Recv yields the next host command; ok is false when the host is gone.
	Recv() (liveshareprotocol.TunnelWorkerCommand, bool)
	// Send delivers one event to the host; an error means the host is gone.
	Send(event liveshareprotocol.TunnelWorkerEvent) error
	// Disconnected is closed when the host connection ended.
	Disconnected() <-chan struct{}
}

// gatewayConnection is one open Relay socket and the registration it carries.
type gatewayConnection struct {
	conn              *websocket.Conn
	registrationToken string
}

// ReadyState is `WebSocket.OPEN` while the socket is usable.
func (c *gatewayConnection) ReadyState() int {
	if c == nil || c.conn == nil {
		return 3
	}
	return 1
}

// Send writes one text frame.
func (c *gatewayConnection) Send(data string) error {
	if c == nil || c.conn == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return c.conn.Write(ctx, websocket.MessageText, []byte(data))
}

// gatewayState is one share's worker-side lifecycle.
type gatewayState struct {
	mu                sync.Mutex
	shareID           string
	registrationToken string
	// spec is the latest owner intent or committed Relay snapshot, used by the
	// next handshake.
	spec          *liveshareprotocol.TunnelShareSpec
	accessVersion *int64
	gateway       *gatewayConnection
	cancelDial    context.CancelFunc
	heartbeatStop chan struct{}
	retryStop     chan struct{}
	retry         RetryBackoff
	transient     int
	deadlineStop  chan struct{}
	openedAt      time.Time
	hasOpened     bool
	stopped       bool
}

// ownerGatewayWorker is one running gateway worker.
type ownerGatewayWorker struct {
	ipc     WorkerIPC
	logger  WorkerLogger
	pending *PendingRpc[*gatewayConnection]

	mu     sync.Mutex
	shares map[string]*gatewayState
}

// RunGatewayWorker runs one owner worker until the host disconnects or sends
// shutdown; DSH's `runGatewayWorker` (the process exits there).
func RunGatewayWorker(ipc WorkerIPC, logger WorkerLogger) {
	if ipc == nil {
		return
	}
	if logger == nil {
		logger = defaultWorkerLogger
	}
	worker := &ownerGatewayWorker{ipc: ipc, logger: logger, pending: NewPendingRpc[*gatewayConnection](),
		shares: map[string]*gatewayState{}}
	worker.notify(liveshareprotocol.TunnelWorkerEvent{Type: "ready"})
	for {
		select {
		case <-ipc.Disconnected():
			worker.logger.Warn("[liveshare] worker lost its host connection shares=" + strconv.Itoa(worker.shareCount()))
			worker.shutdownAll()
			return
		default:
		}
		command, ok := ipc.Recv()
		if !ok {
			worker.logger.Warn("[liveshare] worker lost its host connection shares=" + strconv.Itoa(worker.shareCount()))
			worker.shutdownAll()
			return
		}
		worker.handleCommand(command)
		if command.Type == "shutdown" {
			return
		}
	}
}

func (w *ownerGatewayWorker) shareCount() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.shares)
}

func (w *ownerGatewayWorker) notify(event liveshareprotocol.TunnelWorkerEvent) {
	if err := w.ipc.Send(event); err != nil {
		w.logger.Warn("[liveshare] worker cannot reach its host type=" + event.Type)
	}
}

func (w *ownerGatewayWorker) handleCommand(command liveshareprotocol.TunnelWorkerCommand) {
	switch command.Type {
	case "share-rpc-response":
		owner := w.gatewayOf(command.ShareID)
		if owner == nil || owner.registrationToken != command.RegistrationToken {
			return
		}
		request, ok := w.pending.Take(command.Token, command.ShareID, command.ID)
		if !ok {
			w.logger.Warn("[liveshare] worker dropped late read response relayId=" + strconv.FormatInt(command.ID, 10))
			return
		}
		gateway := request.Owner
		if gateway != nil && gateway.ReadyState() == 1 {
			observed := liveshareprotocol.ViewerRequestFieldsOf(command.Body)
			w.logger.Info("[liveshare] worker read answered share=" + request.ShareID + " relayId=" +
				strconv.FormatInt(command.ID, 10) + " op=" + observed.Op + " streamId=" + observed.StreamID +
				" status=" + strconv.Itoa(command.Status) + " elapsedMs=" +
				strconv.FormatInt(time.Since(request.Since).Milliseconds(), 10))
			frame := &liveshareprotocol.ShareRpcResFrame{ID: command.ID, Status: command.Status}
			if command.HasBody {
				frame.Body, frame.HasBody = command.Body, true
			}
			_ = liveshareprotocol.SendFrame(gateway, frame)
		} else {
			w.logger.Warn("[liveshare] worker cannot deliver read response share=" + request.ShareID +
				" relayId=" + strconv.FormatInt(command.ID, 10) + " — gateway is not connected")
		}
	case "add-share":
		if command.Share == nil {
			return
		}
		w.addShare(command.Share, command.RegistrationToken)
	case "remove-share":
		w.logger.Warn("[liveshare] worker dropping one share by owner command share=" + command.ShareID)
		w.removeShare(command.ShareID)
	case "shutdown":
		// Every share closes with code 1000 here, which is what an owner-side
		// `client-closed` batch of gateway closes in the Relay log means.
		w.logger.Warn("[liveshare] worker shutting down command=shutdown shares=" + strconv.Itoa(w.shareCount()))
		w.shutdownAll()
	}
}

func (w *ownerGatewayWorker) gatewayOf(shareID string) *gatewayConnection {
	w.mu.Lock()
	state := w.shares[shareID]
	w.mu.Unlock()
	if state == nil {
		return nil
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	return state.gateway
}

func (w *ownerGatewayWorker) shutdownAll() {
	w.mu.Lock()
	shareIDs := make([]string, 0, len(w.shares))
	for shareID := range w.shares {
		shareIDs = append(shareIDs, shareID)
	}
	w.mu.Unlock()
	for _, shareID := range shareIDs {
		w.removeShare(shareID)
	}
}

func (w *ownerGatewayWorker) addShare(spec *liveshareprotocol.TunnelShareSpec, registrationToken string) {
	w.mu.Lock()
	existing := w.shares[spec.ShareID]
	w.mu.Unlock()
	if existing != nil {
		existing.mu.Lock()
		sameToken := existing.registrationToken == registrationToken
		existing.mu.Unlock()
		if sameToken {
			return
		}
	}
	w.removeShare(spec.ShareID)
	state := &gatewayState{shareID: spec.ShareID, registrationToken: registrationToken, spec: spec,
		retry: InitialRetryBackoff}
	w.mu.Lock()
	w.shares[spec.ShareID] = state
	w.mu.Unlock()
	w.connectShare(state)
}

func (w *ownerGatewayWorker) removeShare(shareID string) {
	w.mu.Lock()
	state := w.shares[shareID]
	delete(w.shares, shareID)
	w.mu.Unlock()
	if state == nil {
		return
	}
	state.mu.Lock()
	state.stopped = true
	if state.retryStop != nil {
		close(state.retryStop)
		state.retryStop = nil
	}
	if state.deadlineStop != nil {
		close(state.deadlineStop)
		state.deadlineStop = nil
	}
	if state.heartbeatStop != nil {
		close(state.heartbeatStop)
		state.heartbeatStop = nil
	}
	if state.cancelDial != nil {
		state.cancelDial()
		state.cancelDial = nil
	}
	gateway := state.gateway
	state.gateway = nil
	state.mu.Unlock()
	if gateway != nil {
		w.clearPendingRpc(gateway)
		if gateway.conn != nil {
			_ = gateway.conn.Close(websocket.StatusNormalClosure, "share removed")
		}
	}
}

func (w *ownerGatewayWorker) stopReconnect(state *gatewayState, message string) {
	shareID := state.shareID
	token := state.registrationToken
	w.removeShare(shareID)
	w.logger.Warn("[liveshare] worker stopped share=" + shareID + " " + message)
	w.notify(liveshareprotocol.TunnelWorkerEvent{Type: "share-error", RegistrationToken: token, ShareID: shareID,
		Message: message, ReconnectStopped: true})
}

// connectShare opens one share's Relay socket and supervises it.
func (w *ownerGatewayWorker) connectShare(state *gatewayState) {
	state.mu.Lock()
	spec := state.spec
	stopped := state.stopped
	state.mu.Unlock()
	if stopped || spec == nil {
		return
	}
	registration, err := RegistrationURL(spec)
	if err != nil {
		w.stopReconnect(state, "invalid relay registration: "+err.Error())
		return
	}
	header := http.Header{}
	header.Set("authorization", "Bearer "+spec.GatewayToken)
	if spec.OwnerCredential != nil && *spec.OwnerCredential != "" {
		header.Set("x-liveshare-owner-credential", *spec.OwnerCredential)
	}
	dialCtx, cancelDial := context.WithCancel(context.Background())
	conn, response, dialErr := websocket.Dial(dialCtx, registration.String(), &websocket.DialOptions{HTTPHeader: header})
	handshakeStatus := 0
	answered := false
	if response != nil {
		handshakeStatus = response.StatusCode
		answered = response.StatusCode != http.StatusSwitchingProtocols
	}
	state.mu.Lock()
	if state.stopped {
		state.mu.Unlock()
		cancelDial()
		if conn != nil {
			_ = conn.Close(websocket.StatusNormalClosure, "share removed")
		}
		return
	}
	state.cancelDial = cancelDial
	state.mu.Unlock()
	if dialErr != nil {
		detail := dialErr.Error()
		if answered {
			if refusal, refused := RelayRefusal(handshakeStatus, true); refused {
				detail = refusal
			} else {
				detail = "relay answered registration status=" + strconv.Itoa(handshakeStatus)
			}
		}
		w.logger.Warn("[liveshare] worker gateway error share=" + state.shareID + " reason=gateway-error " + detail)
		w.notify(liveshareprotocol.TunnelWorkerEvent{Type: "share-error", RegistrationToken: state.registrationToken,
			ShareID: state.shareID, Message: detail})
		cancelDial()
		w.closedShare(state, handshakeStatus, answered, "gateway-error "+detail)
		return
	}
	connection := &gatewayConnection{conn: conn, registrationToken: state.registrationToken}
	state.mu.Lock()
	state.gateway = connection
	if state.deadlineStop == nil {
		deadlineStop := make(chan struct{})
		state.deadlineStop = deadlineStop
		go w.armReconnectDeadline(state, deadlineStop)
	}
	state.mu.Unlock()

	// The Relay admitted this share, so the failures before it belong to a
	// sequence that ended.
	state.mu.Lock()
	state.transient = 0
	if state.deadlineStop != nil {
		close(state.deadlineStop)
		state.deadlineStop = nil
	}
	state.openedAt = time.Now()
	state.hasOpened = true
	heartbeatStop := make(chan struct{})
	state.heartbeatStop = heartbeatStop
	state.mu.Unlock()
	w.notify(liveshareprotocol.TunnelWorkerEvent{Type: "share-connected", RegistrationToken: state.registrationToken,
		ShareID: state.shareID})

	go w.heartbeat(state, connection, heartbeatStop)
	go w.readLoop(state, connection, handshakeStatus, answered)
}

// armReconnectDeadline stops automatic reconnection after the transient window.
func (w *ownerGatewayWorker) armReconnectDeadline(state *gatewayState, stop <-chan struct{}) {
	timer := time.NewTimer(RelayTransientWindow)
	defer timer.Stop()
	select {
	case <-timer.C:
		state.mu.Lock()
		stopped := state.stopped
		state.mu.Unlock()
		if !stopped {
			w.stopReconnect(state, "automatic reconnect deadline reached")
		}
	case <-stop:
	}
}

// heartbeat pings the Relay socket, tolerating one busy loop but not two.
func (w *ownerGatewayWorker) heartbeat(state *gatewayState, connection *gatewayConnection, stop <-chan struct{}) {
	ticker := time.NewTicker(gatewayHeartbeatInterval)
	defer ticker.Stop()
	var mu sync.Mutex
	awaitingPong := false
	missed := 0
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			if connection.ReadyState() != 1 {
				return
			}
			mu.Lock()
			if awaitingPong {
				missed++
				if missed >= gatewayMaxMissedPongs {
					mu.Unlock()
					w.logger.Warn("[liveshare] worker heartbeat timeout share=" + state.shareID +
						" missedPongs=" + strconv.Itoa(missed))
					if connection.conn != nil {
						_ = connection.conn.CloseNow()
					}
					return
				}
				reported := missed
				mu.Unlock()
				w.logger.Warn("[liveshare] worker heartbeat missed share=" + state.shareID +
					" missedPongs=" + strconv.Itoa(reported))
				continue
			}
			awaitingPong = true
			mu.Unlock()
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), gatewayHeartbeatInterval)
				defer cancel()
				if err := connection.conn.Ping(ctx); err != nil {
					return
				}
				mu.Lock()
				awaitingPong = false
				missed = 0
				mu.Unlock()
			}()
		}
	}
}

// readLoop reads Relay frames until the socket closes.
func (w *ownerGatewayWorker) readLoop(state *gatewayState, connection *gatewayConnection, handshakeStatus int, answered bool) {
	closeReason := "unknown"
	for {
		ctx := context.Background()
		kind, data, err := connection.conn.Read(ctx)
		if err != nil {
			closeReason = "socket closed"
			break
		}
		if kind != websocket.MessageText {
			continue
		}
		text := liveshareprotocol.RawText(data)
		frame, ok := liveshareprotocol.ParseRelayFrame(text)
		if ok {
			state.mu.Lock()
			current := state.gateway == connection && !state.stopped
			state.mu.Unlock()
			if current {
				w.handleGatewayFrame(state, connection, frame)
			}
			continue
		}
		// A frame this build cannot serve is answered rather than dropped:
		// silence leaves the Relay holding the read until its own budget
		// expires.
		refusal, hasRefusal := liveshareprotocol.UnsupportedFrameRefusal(text)
		detail := "frame=unanswerable"
		if hasRefusal {
			detail = fmt.Sprintf("frame=status=%d relayId=%d", refusal.Status, refusal.ID)
		}
		w.logger.Warn("[liveshare] worker refused one relay frame share=" + state.shareID + " " + detail)
		if hasRefusal {
			state.mu.Lock()
			current := state.gateway == connection && !state.stopped
			state.mu.Unlock()
			if current {
				_ = liveshareprotocol.SendFrame(connection, refusal)
			}
		}
	}
	w.clearPendingRpc(connection)
	state.mu.Lock()
	if state.gateway != connection {
		state.mu.Unlock()
		return
	}
	state.gateway = nil
	state.accessVersion = nil
	stopped := state.stopped
	if state.heartbeatStop != nil {
		close(state.heartbeatStop)
		state.heartbeatStop = nil
	}
	if state.cancelDial != nil {
		state.cancelDial()
		state.cancelDial = nil
	}
	state.mu.Unlock()
	if stopped {
		return
	}
	w.logger.Warn("[liveshare] worker gateway closed share=" + state.shareID + " reason=" + closeReason)
	w.closedShare(state, handshakeStatus, answered, closeReason)
}

// closedShare applies the reconnect schedule after one socket ended.
func (w *ownerGatewayWorker) closedShare(state *gatewayState, handshakeStatus int, answered bool, closeReason string) {
	if refusal, refused := RelayRefusal(handshakeStatus, answered); refused {
		w.stopReconnect(state, refusal)
		return
	}
	state.mu.Lock()
	if stopped := state.stopped; stopped {
		state.mu.Unlock()
		return
	}
	if answered || !state.hasOpened {
		state.transient++
		if state.transient >= RelayTransientAttemptLimit {
			last := closeReason
			if answered {
				last = "relay answered registration status=" + strconv.Itoa(handshakeStatus)
			}
			state.mu.Unlock()
			w.stopReconnect(state, "automatic reconnect attempts exhausted: "+last)
			return
		}
	}
	if state.hasOpened && time.Since(state.openedAt) >= RetryStable {
		state.retry = RetryBackoffSettled()
	}
	state.hasOpened = false
	delay := state.retry.DelayMs
	state.retry = RetryBackoffNext(state.retry, RetryBackoffMax)
	retryStop := make(chan struct{})
	state.retryStop = retryStop
	shareID := state.shareID
	registrationToken := state.registrationToken
	state.mu.Unlock()
	w.notify(liveshareprotocol.TunnelWorkerEvent{Type: "share-closed", RegistrationToken: registrationToken, ShareID: shareID})
	go func() {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-timer.C:
			state.mu.Lock()
			stopped := state.stopped
			state.mu.Unlock()
			if !stopped {
				w.connectShare(state)
			}
		case <-retryStop:
		}
	}()
}

func (w *ownerGatewayWorker) handleGatewayFrame(state *gatewayState, connection *gatewayConnection, frame liveshareprotocol.RelayFrame) {
	shareID := state.shareID
	switch value := frame.(type) {
	case *liveshareprotocol.ShareAccessStateFrame:
		state.mu.Lock()
		if state.accessVersion != nil && *state.accessVersion >= value.Version {
			state.mu.Unlock()
			return
		}
		if state.spec != nil {
			spec := *state.spec
			spec.AccessMode = value.AccessMode
			spec.AllowedSubjectIDs = value.AllowedSubjectIDs
			mode := value.SessionMode
			spec.SessionMode = &mode
			allowsFork := value.AllowsFork != nil && *value.AllowsFork
			spec.AllowsFork = &allowsFork
			spec.ExpiresAt = value.ExpiresAt
			state.spec = &spec
		}
		version := value.Version
		state.accessVersion = &version
		state.mu.Unlock()
		w.notify(liveshareprotocol.TunnelWorkerEvent{Type: "share-access-state", RegistrationToken: state.registrationToken,
			ShareID: shareID, State: value})
	case *liveshareprotocol.ShareRpcFrame:
		if previous, ok := w.pending.Cancel(connection, value.ID); ok {
			w.notifyCancellation(previous)
		}
		request, err := w.pending.Add(shareID, value.ID, connection)
		if err != nil {
			w.logger.Warn("[liveshare] worker refused duplicate relay read share=" + shareID +
				" relayId=" + strconv.FormatInt(value.ID, 10))
			return
		}
		observed := liveshareprotocol.ViewerRequestFieldsOf(value.Body)
		w.logger.Info("[liveshare] worker read received share=" + shareID + " relayId=" +
			strconv.FormatInt(value.ID, 10) + " op=" + observed.Op + " streamId=" + observed.StreamID)
		w.notify(liveshareprotocol.TunnelWorkerEvent{Type: "share-rpc-request", RegistrationToken: connection.registrationToken,
			Token: request.Token, ID: value.ID, ShareID: shareID, Body: value.Body, Actor: value.Actor})
	case *liveshareprotocol.ShareRpcCancelFrame:
		if request, ok := w.pending.Cancel(connection, value.ID); ok {
			w.notifyCancellation(request)
		}
	}
}

func (w *ownerGatewayWorker) clearPendingRpc(connection *gatewayConnection) {
	for _, request := range w.pending.Clear(connection) {
		w.notifyCancellation(request)
	}
}

func (w *ownerGatewayWorker) notifyCancellation(request PendingRequest[*gatewayConnection]) {
	w.notify(liveshareprotocol.TunnelWorkerEvent{Type: "share-rpc-cancel", RegistrationToken: request.Owner.registrationToken,
		Token: request.Token, ShareID: request.ShareID, ID: request.ID})
}

// WorkerHostIPC is the host side of the in-process worker channel.
type WorkerHostIPC struct {
	commands  chan liveshareprotocol.TunnelWorkerCommand
	events    chan liveshareprotocol.TunnelWorkerEvent
	closed    chan struct{}
	closeOnce sync.Once
}

// NewWorkerHostIPC builds the host half of one worker channel.
func NewWorkerHostIPC() *WorkerHostIPC {
	return &WorkerHostIPC{commands: make(chan liveshareprotocol.TunnelWorkerCommand, 64),
		events: make(chan liveshareprotocol.TunnelWorkerEvent, 256), closed: make(chan struct{})}
}

// NewWorkerIPC builds the worker half bound to host.
func NewWorkerIPC(host *WorkerHostIPC) WorkerIPC { return workerIPC{host: host} }

// Send queues one command for the worker (DSH `child.send`).
func (h *WorkerHostIPC) Send(command liveshareprotocol.TunnelWorkerCommand) {
	select {
	case h.commands <- command:
	case <-h.closed:
	}
}

// Events is the stream of worker events (DSH `child.on('message')`).
func (h *WorkerHostIPC) Events() <-chan liveshareprotocol.TunnelWorkerEvent { return h.events }

// Close ends the host connection: the worker observes the disconnect and exits.
func (h *WorkerHostIPC) Close() {
	h.closeOnce.Do(func() {
		close(h.closed)
		close(h.events)
	})
}

// workerIPC is the worker's view of one host channel.
type workerIPC struct{ host *WorkerHostIPC }

// Recv yields the next host command.
func (w workerIPC) Recv() (liveshareprotocol.TunnelWorkerCommand, bool) {
	select {
	case command, ok := <-w.host.commands:
		return command, ok
	case <-w.host.closed:
		return liveshareprotocol.TunnelWorkerCommand{}, false
	}
}

// Send delivers one event to the host.
func (w workerIPC) Send(event liveshareprotocol.TunnelWorkerEvent) error {
	select {
	case w.host.events <- event:
		return nil
	case <-w.host.closed:
		return errors.New("liveshare: worker lost its host connection")
	}
}

// Disconnected is closed when the host connection ended.
func (w workerIPC) Disconnected() <-chan struct{} { return w.host.closed }

// WorkerEventValue converts one event to the JSON value DSH sends over IPC, so
// the host parses every event through the same validating boundary.
func WorkerEventValue(event liveshareprotocol.TunnelWorkerEvent) (any, bool) {
	encoded, err := json.Marshal(event)
	if err != nil {
		return nil, false
	}
	var value any
	if err := json.Unmarshal(encoded, &value); err != nil {
		return nil, false
	}
	return value, true
}
