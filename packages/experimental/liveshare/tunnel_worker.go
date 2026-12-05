// Port of DSH packages/experimental/liveshare/src/host/tunnel-worker.ts.
//
// Owner of the single tunnel worker used by one host process. DSH spawns a Node
// child process and multiplexes every share over Node IPC; Go runs the same
// worker as a supervised goroutine over an in-memory channel (PARITY.md
// deviation 12). The supervision itself — the queue, the registration set, the
// replay after a replacement, and the restart schedule — is DSH's.

package liveshare

import (
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/packages/experimental/liveshare-protocol"
)

// TunnelProcessCommand is the executable and argv DSH starts the worker with.
// The in-process worker uses neither; the value is kept so the caller's
// configuration reads exactly as DSH's does.
type TunnelProcessCommand struct {
	Executable string
	Args       []string
}

// GatewayWorkerCommand resolves the gateway worker entry beside a running host
// module. Go's worker is linked in, so the command names this process and the
// in-process entry.
func GatewayWorkerCommand(moduleURL string) TunnelProcessCommand {
	return TunnelProcessCommand{Executable: "zeokeel", Args: []string{"__liveshare-gateway-worker"}}
}

// TunnelWorkerOptions are the runtime options of one owner-side worker.
type TunnelWorkerOptions struct {
	// Command is the process command DSH would start; unused in process.
	Command TunnelProcessCommand
	// Logger receives worker diagnostics.
	Logger WorkerLogger
}

// tunnelRegistration is the current add identity and latest committed Relay
// intent for one share, retained across worker replacements.
type tunnelRegistration struct {
	spec              *liveshareprotocol.TunnelShareSpec
	registrationToken string
	version           *int64
	connected         bool
}

// TunnelWorker owns one long-lived worker and multiplexes all shares over it.
// The worker starts lazily; commands issued before `ready` are queued.
type TunnelWorker struct {
	options TunnelWorkerOptions
	logger  WorkerLogger

	mu            sync.Mutex
	listeners     map[int]func(liveshareprotocol.TunnelWorkerEvent)
	nextListener  int
	queue         []liveshareprotocol.TunnelWorkerCommand
	requests      map[string]liveshareprotocol.TunnelWorkerEvent
	shares        map[string]bool
	registrations map[string]*tunnelRegistration
	host          *WorkerHostIPC
	done          chan struct{}
	ready         bool
	stopping      bool
	aliveSince    time.Time
	hasAlive      bool
	backoff       RetryBackoff
	restartTimer  *time.Timer
	restartStop   chan struct{}
}

// NewTunnelWorker builds one owner-side worker.
func NewTunnelWorker(options TunnelWorkerOptions) *TunnelWorker {
	logger := options.Logger
	if logger == nil {
		logger = slogWorkerLogger{logger: slog.Default()}
	}
	return &TunnelWorker{options: options, logger: logger, requests: map[string]liveshareprotocol.TunnelWorkerEvent{},
		shares: map[string]bool{}, registrations: map[string]*tunnelRegistration{},
		listeners: map[int]func(liveshareprotocol.TunnelWorkerEvent){}, backoff: InitialRetryBackoff}
}

// Start starts the worker. A worker already running, or a stopping one, is left
// alone.
func (w *TunnelWorker) Start() {
	w.mu.Lock()
	if w.stopping || w.host != nil {
		w.mu.Unlock()
		return
	}
	if w.restartTimer != nil {
		w.restartTimer.Stop()
		w.restartTimer = nil
	}
	if w.restartStop != nil {
		close(w.restartStop)
		w.restartStop = nil
	}
	host := NewWorkerHostIPC()
	done := make(chan struct{})
	w.host = host
	w.done = done
	w.ready = false
	w.mu.Unlock()
	go func() {
		RunGatewayWorker(NewWorkerIPC(host), w.logger)
		close(done)
	}()
	go w.pump(host, done)
}

// pump forwards worker events until the worker exits.
func (w *TunnelWorker) pump(host *WorkerHostIPC, done <-chan struct{}) {
	for {
		select {
		case event, ok := <-host.Events():
			if !ok {
				return
			}
			w.onEvent(host, event)
		case <-done:
			w.onExit("tunnel worker exited code=0 signal=null")
			return
		}
	}
}

// OnEvent subscribes to worker lifecycle events.
func (w *TunnelWorker) OnEvent(listener func(liveshareprotocol.TunnelWorkerEvent)) func() {
	w.mu.Lock()
	id := w.nextListener
	w.nextListener++
	w.listeners[id] = listener
	w.mu.Unlock()
	return func() {
		w.mu.Lock()
		delete(w.listeners, id)
		w.mu.Unlock()
	}
}

// Send queues one command for the worker, starting it when necessary.
func (w *TunnelWorker) Send(command liveshareprotocol.TunnelWorkerCommand) {
	w.mu.Lock()
	if w.stopping {
		w.mu.Unlock()
		return
	}
	if command.Type == "share-rpc-response" {
		request, ok := w.requests[command.Token]
		registration := w.registrations[request.ShareID]
		w.mu.Unlock()
		if !ok || request.ID != command.ID || request.ShareID != command.ShareID ||
			registration == nil || registration.registrationToken != request.RegistrationToken {
			return
		}
		w.mu.Lock()
		delete(w.requests, command.Token)
		ready := w.ready && w.host != nil
		command.RegistrationToken = request.RegistrationToken
		w.mu.Unlock()
		if ready {
			w.sendToWorker(command)
		}
		return
	}
	if command.Type == "add-share" && command.Share != nil {
		w.cancelRequestsLocked(command.Share.ShareID)
		command.RegistrationToken = randomTunnelToken()
		w.shares[command.Share.ShareID] = true
		w.registrations[command.Share.ShareID] = &tunnelRegistration{spec: command.Share,
			registrationToken: command.RegistrationToken}
	} else if command.Type == "remove-share" {
		w.cancelRequestsLocked(command.ShareID)
		delete(w.shares, command.ShareID)
		delete(w.registrations, command.ShareID)
	}
	if w.host == nil {
		w.queue = append(w.queue, command)
		restartPending := w.restartTimer != nil
		w.mu.Unlock()
		if !restartPending {
			w.Start()
		}
		return
	}
	if w.ready {
		w.mu.Unlock()
		w.sendToWorker(command)
		return
	}
	w.queue = append(w.queue, command)
	w.mu.Unlock()
}

// sendToWorker delivers one command to the running worker.
func (w *TunnelWorker) sendToWorker(command liveshareprotocol.TunnelWorkerCommand) {
	w.mu.Lock()
	host := w.host
	w.mu.Unlock()
	if host != nil {
		host.Send(command)
	}
}

// Stop stops accepting shares, cancels a pending restart, sends shutdown, and
// waits for the worker to end.
func (w *TunnelWorker) Stop() {
	w.mu.Lock()
	w.stopping = true
	w.cancelRequestsLocked("")
	w.registrations = map[string]*tunnelRegistration{}
	w.queue = nil
	if w.restartTimer != nil {
		w.restartTimer.Stop()
		w.restartTimer = nil
	}
	if w.restartStop != nil {
		close(w.restartStop)
		w.restartStop = nil
	}
	host := w.host
	done := w.done
	w.mu.Unlock()
	if host == nil {
		return
	}
	host.Send(liveshareprotocol.TunnelWorkerCommand{Type: "shutdown"})
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
	host.Close()
	w.mu.Lock()
	if w.host == host {
		w.host = nil
	}
	w.ready = false
	w.hasAlive = false
	w.shares = map[string]bool{}
	w.queue = nil
	w.mu.Unlock()
}

// onEvent applies one worker event to the registration set and forwards it.
func (w *TunnelWorker) onEvent(host *WorkerHostIPC, event liveshareprotocol.TunnelWorkerEvent) {
	w.mu.Lock()
	if w.stopping || w.host != host {
		w.mu.Unlock()
		return
	}
	if event.Type != "ready" {
		registration := w.registrations[event.ShareID]
		if registration == nil || registration.registrationToken != event.RegistrationToken {
			w.mu.Unlock()
			return
		}
		switch event.Type {
		case "share-access-state":
			if event.State == nil || !registration.connected ||
				(registration.version != nil && *registration.version >= event.State.Version) {
				w.mu.Unlock()
				return
			}
			if registration.spec != nil {
				spec := *registration.spec
				spec.AccessMode = event.State.AccessMode
				spec.AllowedSubjectIDs = event.State.AllowedSubjectIDs
				mode := event.State.SessionMode
				spec.SessionMode = &mode
				// A Relay that states no switch states it off; the tier does not
				// imply a fork grant.
				allowsFork := event.State.AllowsFork != nil && *event.State.AllowsFork
				spec.AllowsFork = &allowsFork
				spec.ExpiresAt = event.State.ExpiresAt
				registration.spec = &spec
			}
			version := event.State.Version
			registration.version = &version
		case "share-rpc-request":
			w.requests[event.Token] = event
		case "share-rpc-cancel":
			request, ok := w.requests[event.Token]
			if !ok || request.ShareID != event.ShareID || request.ID != event.ID ||
				request.RegistrationToken != event.RegistrationToken {
				w.mu.Unlock()
				return
			}
			delete(w.requests, event.Token)
		}
		if event.Type == "share-connected" {
			w.shares[event.ShareID] = true
			registration.connected = true
			registration.version = nil
		} else if event.Type == "share-error" || event.Type == "share-closed" {
			registration.connected = false
			registration.version = nil
			// Socket loss invalidates authority but not the retained intent used
			// by a replacement.
			if event.Type == "share-error" {
				delete(w.shares, event.ShareID)
			}
		}
	}
	listeners := make([]func(liveshareprotocol.TunnelWorkerEvent), 0, len(w.listeners))
	for _, listener := range w.listeners {
		listeners = append(listeners, listener)
	}
	if event.Type == "ready" {
		w.ready = true
		queued := w.queue
		w.queue = nil
		w.mu.Unlock()
		for _, command := range queued {
			if host != nil {
				host.Send(command)
			}
		}
		w.emit(listeners, event)
		return
	}
	w.mu.Unlock()
	w.emit(listeners, event)
}

func (w *TunnelWorker) emit(listeners []func(liveshareprotocol.TunnelWorkerEvent), event liveshareprotocol.TunnelWorkerEvent) {
	for _, listener := range listeners {
		listener(event)
	}
}

// onExit reports a worker that ended and schedules its replacement.
func (w *TunnelWorker) onExit(message string) {
	w.mu.Lock()
	if w.host == nil {
		w.mu.Unlock()
		return
	}
	w.host = nil
	w.ready = false
	if w.hasAlive && time.Since(w.aliveSince) >= RetryStable {
		w.backoff = RetryBackoffSettled()
	}
	w.hasAlive = false
	for _, registration := range w.registrations {
		registration.connected = false
		registration.version = nil
	}
	w.cancelRequestsLocked("")
	if w.stopping {
		w.mu.Unlock()
		return
	}
	w.queue = nil
	type reported struct {
		registrationToken string
		shareID           string
	}
	var pending []reported
	for shareID, registration := range w.registrations {
		pending = append(pending, reported{registration.registrationToken, shareID})
	}
	w.mu.Unlock()
	for _, entry := range pending {
		w.fireEvent(liveshareprotocol.TunnelWorkerEvent{Type: "share-error", RegistrationToken: entry.registrationToken,
			ShareID: entry.shareID, Message: message})
	}
	// A worker carrying no share has nothing to repair, so it stays down until
	// a command arrives.
	if len(pending) > 0 {
		w.scheduleRestart()
	}
}

// scheduleRestart replaces an exited worker after the scheduled delay,
// re-registering the owner's shares.
func (w *TunnelWorker) scheduleRestart() {
	w.mu.Lock()
	if w.stopping || w.host != nil || w.restartTimer != nil {
		w.mu.Unlock()
		return
	}
	delay := w.backoff.DelayMs
	w.backoff = RetryBackoffNext(w.backoff, RestartBackoffMax)
	w.logger.Warn("[liveshare] restarting tunnel worker delayMs=" + strconv.FormatInt(delay.Milliseconds(), 10) +
		" attempt=" + strconv.Itoa(w.backoff.Attempt) + " shares=" + strconv.Itoa(len(w.registrations)))
	stop := make(chan struct{})
	w.restartStop = stop
	w.restartTimer = time.AfterFunc(delay, func() {
		w.mu.Lock()
		if w.stopping || w.host != nil {
			w.mu.Unlock()
			return
		}
		w.restartTimer = nil
		w.restartStop = nil
		w.replayRegistrationsLocked()
		w.mu.Unlock()
		w.Start()
	})
	_ = stop
	w.mu.Unlock()
}

// replayRegistrationsLocked hands every registered share to the process about
// to start, dropping superseded queued adds.
func (w *TunnelWorker) replayRegistrationsLocked() {
	filtered := w.queue[:0]
	for _, command := range w.queue {
		if command.Type == "add-share" {
			continue
		}
		filtered = append(filtered, command)
	}
	w.queue = filtered
	for _, registration := range w.registrations {
		w.queue = append(w.queue, liveshareprotocol.TunnelWorkerCommand{Type: "add-share",
			RegistrationToken: registration.registrationToken, Share: registration.spec})
	}
}

// cancelRequestsLocked drops pending forwarded requests and reports their
// cancellation.
func (w *TunnelWorker) cancelRequestsLocked(shareID string) {
	var cancelled []liveshareprotocol.TunnelWorkerEvent
	for token, request := range w.requests {
		if shareID != "" && request.ShareID != shareID {
			continue
		}
		delete(w.requests, token)
		cancelled = append(cancelled, request)
	}
	for _, request := range cancelled {
		w.fireEvent(liveshareprotocol.TunnelWorkerEvent{Type: "share-rpc-cancel",
			RegistrationToken: request.RegistrationToken, Token: request.Token, ID: request.ID, ShareID: request.ShareID})
	}
}

// fireEvent delivers an event to the listeners outside the worker lock.
func (w *TunnelWorker) fireEvent(event liveshareprotocol.TunnelWorkerEvent) {
	w.mu.Lock()
	listeners := make([]func(liveshareprotocol.TunnelWorkerEvent), 0, len(w.listeners))
	for _, listener := range w.listeners {
		listeners = append(listeners, listener)
	}
	w.mu.Unlock()
	w.emit(listeners, event)
}

// Done reports whether the worker has ended; it is nil before Start.
func (w *TunnelWorker) Done() <-chan struct{} {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.done
}
