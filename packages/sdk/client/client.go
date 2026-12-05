// Port of DSH packages/sdk/client/src/client.ts.
//
// Low-level JSON-RPC client for a DeepSeek Harness SDK runtime subprocess. Client
// owns the child process: it spawns the runtime, speaks the SDK wire protocol
// over the child's stdio, fans server notifications out to subscriptions, and
// tears the child down to quiescence through a private EOF → SIGTERM → SIGKILL
// ladder.

package sdkclient

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/sdk/protocol"
)

// stderrTailLimit is the retained stderr line count used to diagnose an
// unexpected runtime death (DSH STDERR_TAIL_LIMIT).
const stderrTailLimit = 400

// streamSettleMs is the grace for the runtime's stdio streams to settle after
// its exit edge.
const streamSettleMs = 100

// TransportClosedError reports that the runtime subprocess is gone or unusable:
// it exited, its stdio closed, or it was never launchable. The message carries
// the exit code and a stderr tail when available.
type TransportClosedError struct{ Message string }

// Error implements error.
func (e *TransportClosedError) Error() string { return e.Message }

// IsTransportClosed reports whether err is a TransportClosedError anywhere in its
// chain.
func IsTransportClosed(err error) bool {
	var target *TransportClosedError
	return errors.As(err, &target)
}

// RequestTimeoutError reports that a request exceeded the request timeout.
type RequestTimeoutError struct{ Message string }

// Error implements error.
func (e *RequestTimeoutError) Error() string { return e.Message }

// SdkProtocolError reports that the runtime answered outside its documented
// protocol.
type SdkProtocolError struct{ Message string }

// Error implements error.
func (e *SdkProtocolError) Error() string { return e.Message }

// NotificationSubscription is one client-side notification stream returned by
// Subscribe. Next awaits the next matching notification; TryNext drains one
// already-delivered notification; Close detaches from the client.
type NotificationSubscription struct {
	owner  *Client
	id     string
	filter NotificationFilter

	mu      sync.Mutex
	queue   []Notification
	waiters []*notificationWaiter
	failure error
	closed  bool
}

type notificationWaiter struct {
	ch chan notificationOutcome
}

type notificationOutcome struct {
	notification Notification
	err          error
}

// Next awaits the next matching notification. After the runtime died it drains
// what was already delivered and then fails; after Close it fails immediately
// (the queue is dropped).
func (s *NotificationSubscription) Next(ctx context.Context) (Notification, error) {
	s.mu.Lock()
	if len(s.queue) > 0 {
		notification := s.queue[0]
		s.queue = s.queue[1:]
		s.mu.Unlock()
		return notification, nil
	}
	if s.failure != nil {
		failure := s.failure
		s.mu.Unlock()
		return Notification{}, failure
	}
	waiter := &notificationWaiter{ch: make(chan notificationOutcome, 1)}
	s.waiters = append(s.waiters, waiter)
	s.mu.Unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case outcome := <-waiter.ch:
		return outcome.notification, outcome.err
	case <-ctx.Done():
		s.mu.Lock()
		for index, pending := range s.waiters {
			if pending == waiter {
				s.waiters = append(s.waiters[:index], s.waiters[index+1:]...)
				break
			}
		}
		s.mu.Unlock()
		return Notification{}, context.Cause(ctx)
	}
}

// TryNext drains one already-delivered notification without waiting.
func (s *NotificationSubscription) TryNext() (Notification, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.queue) == 0 {
		return Notification{}, false
	}
	notification := s.queue[0]
	s.queue = s.queue[1:]
	return notification, true
}

// Close detaches from the client; queued items drop and pending waits fail.
func (s *NotificationSubscription) Close() {
	if s.owner != nil {
		s.owner.unsubscribe(s.id)
	}
	s.mu.Lock()
	queue := s.queue
	s.queue = nil
	closed := s.closed
	s.closed = true
	s.mu.Unlock()
	_ = queue
	if !closed && s.failure == nil {
		s.fail(&TransportClosedError{Message: "notification subscription closed"})
	}
}

// fail rejects pending and future waits (delivery stops; the first failure
// wins). Already-queued notifications remain drainable.
func (s *NotificationSubscription) fail(err error) {
	s.mu.Lock()
	if s.failure == nil {
		s.failure = err
	}
	failure := s.failure
	waiters := s.waiters
	s.waiters = nil
	s.mu.Unlock()
	for _, waiter := range waiters {
		waiter.ch <- notificationOutcome{err: failure}
	}
}

// push delivers one notification to a waiter or the queue when the filter
// matches. A panicking filter fails only this subscription.
func (s *NotificationSubscription) push(notification Notification) {
	matches, err := func() (matches bool, err error) {
		defer func() {
			if recovered := recover(); recovered != nil {
				err = fmt.Errorf("%v", recovered)
			}
		}()
		if s.filter == nil {
			return true, nil
		}
		return s.filter(notification), nil
	}()
	if err != nil {
		if s.owner != nil {
			s.owner.unsubscribe(s.id)
		}
		s.fail(err)
		return
	}
	if !matches {
		return
	}
	s.mu.Lock()
	if len(s.waiters) > 0 {
		waiter := s.waiters[0]
		s.waiters = s.waiters[1:]
		s.mu.Unlock()
		waiter.ch <- notificationOutcome{notification: notification}
		return
	}
	if s.failure == nil && !s.closed {
		s.queue = append(s.queue, notification)
	}
	s.mu.Unlock()
}

// processState tracks one spawned runtime process for the dispose ladder.
type processState struct {
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	exited   atomic.Bool
	exitedCh chan struct{}
	errorCh  chan error
}

// hasExited reports whether the child already produced an exit edge.
func (s *processState) hasExited() bool { return s.exited.Load() }

func isWindows() bool { return runtime.GOOS == "windows" }

// terminateSignal is SIGTERM on POSIX; Windows maps every signal to
// TerminateProcess, so the ladder skips straight to forced termination there.
func terminateSignal() os.Signal {
	if isWindows() {
		return os.Kill
	}
	return syscallSIGTERM()
}

// Client is the JSON-RPC client for the runtime over subprocess stdio. The
// subprocess starts lazily on Start and is owned by this instance until Close,
// which requests protocol `shutdown` and then walks the EOF → SIGTERM → SIGKILL
// dispose ladder to quiescence. There is no wire-level cancel: a timed-out
// request stays running server-side until the runtime is closed.
type Client struct {
	options Options
	runtime RuntimeProcessOptions

	mu             sync.Mutex
	state          *processState
	transport      *protocol.LineTransport
	stderrTail     []string
	stderrBuf      strings.Builder
	subscriptions  map[string]*NotificationSubscription
	sessionParents map[string]string
	serial         int
	exitCode       *int
	spawnErr       error
	streamsSettled chan struct{}
	closeTask      chan struct{}
	closeErr       error
	userQuestions  map[string]context.CancelCauseFunc
	userQuestionFn OnUserQuestion
	requestHandler func(ctx context.Context, method string, params json.RawMessage) (any, error)
}

// NewClient builds a client for the given public options.
func NewClient(options Options) *Client {
	return newClient(options, ResolveDshLaunch(options, processCwd()))
}

// NewClientWithRuntime builds a client over an explicit runtime process
// specification (DSH's package-local fake-runtime constructor).
func NewClientWithRuntime(options Options, runtimeOptions RuntimeProcessOptions) *Client {
	return newClient(options, runtimeOptions)
}

func newClient(options Options, runtimeOptions RuntimeProcessOptions) *Client {
	return &Client{
		options:        options,
		runtime:        runtimeOptions,
		subscriptions:  map[string]*NotificationSubscription{},
		sessionParents: map[string]string{},
		userQuestions:  map[string]context.CancelCauseFunc{},
	}
}

// Start spawns the runtime subprocess and starts reading frames. Idempotent
// while the process is live; fails reuse after Close.
func (c *Client) Start() error {
	c.mu.Lock()
	if c.closeTask != nil {
		c.mu.Unlock()
		return &TransportClosedError{Message: "DeepSeek Harness runtime client is closed"}
	}
	if c.state != nil {
		c.mu.Unlock()
		return nil
	}
	c.userQuestionFn = c.options.OnUserQuestion
	c.streamsSettled = make(chan struct{})
	c.mu.Unlock()

	cmd := exec.Command(c.runtime.Command, c.runtime.Args...)
	cmd.Dir = c.runtime.Cwd
	if c.runtime.Environment != nil {
		cmd.Env = c.runtime.Environment()
	}
	// Own the output pipes instead of cmd.StdoutPipe/StderrPipe: cmd.Wait
	// closes those read ends as soon as the child exits, so a fast exit loses
	// unread output ("file already closed"). Node keeps draining a child's
	// streams after 'exit'; here the readers run to EOF and close their ends.
	stdout, stdoutWriter, err := os.Pipe()
	if err != nil {
		return err
	}
	stderr, stderrWriter, err := os.Pipe()
	if err != nil {
		_ = stdout.Close()
		_ = stdoutWriter.Close()
		return err
	}
	cmd.Stdout, cmd.Stderr = stdoutWriter, stderrWriter
	stdin, err := cmd.StdinPipe()
	if err != nil {
		for _, file := range []*os.File{stdout, stdoutWriter, stderr, stderrWriter} {
			_ = file.Close()
		}
		return err
	}
	state := &processState{cmd: cmd, stdin: stdin, exitedCh: make(chan struct{}), errorCh: make(chan error, 1)}
	startErr := cmd.Start()
	// The child holds its own copies of the write ends.
	_ = stdoutWriter.Close()
	_ = stderrWriter.Close()
	if err := startErr; err != nil {
		_ = stdout.Close()
		_ = stderr.Close()
		c.mu.Lock()
		c.spawnErr = err
		c.mu.Unlock()
		return &TransportClosedError{Message: c.closedError("DeepSeek Harness runtime failed to start").Message}
	}
	c.mu.Lock()
	c.state = state
	c.mu.Unlock()

	// Retained stderr lines diagnose an unexpected runtime death. The
	// streams settle only once this reader has drained to EOF, so a death
	// report carries the final (possibly unterminated) line — the ordering
	// cmd.Wait gave before the pipes were owned here.
	stderrDrained := make(chan struct{})
	go func() {
		defer close(stderrDrained)
		defer stderr.Close()
		reader := bufio.NewReader(stderr)
		for {
			line, readErr := reader.ReadString('\n')
			if line != "" {
				c.mu.Lock()
				c.stderrBuf.WriteString(line)
				buffer := c.stderrBuf.String()
				if newline := strings.LastIndex(buffer, "\n"); newline >= 0 {
					c.appendStderrLocked(strings.Split(buffer[:newline], "\n"))
					c.stderrBuf.Reset()
					c.stderrBuf.WriteString(buffer[newline+1:])
				}
				c.mu.Unlock()
			}
			if readErr != nil {
				c.mu.Lock()
				if c.stderrBuf.Len() > 0 {
					c.appendStderrLocked([]string{c.stderrBuf.String()})
					c.stderrBuf.Reset()
				}
				c.mu.Unlock()
				return
			}
		}
	}()

	go func() {
		waitErr := cmd.Wait()
		code := cmd.ProcessState.ExitCode()
		c.mu.Lock()
		state.exited.Store(true)
		c.exitCode = &code
		if waitErr != nil {
			select {
			case state.errorCh <- nil:
			default:
			}
		}
		close(state.exitedCh)
		settled := c.streamsSettled
		c.mu.Unlock()
		if settled != nil {
			// settleStreams bounds this wait if a descendant keeps stderr open.
			go func() { <-stderrDrained; close(settled) }()
		}
		c.failSubscriptions(c.closedError("DeepSeek Harness runtime exited"))
	}()

	transport := protocol.NewLineTransport(closeAtEndOfInput{stdout}, stdin)
	transport.OnRequest(func(method string, params json.RawMessage) (any, error) {
		return c.handleRuntimeRequest(method, params)
	})
	transport.OnNotification(func(method string, params json.RawMessage) {
		c.handleRuntimeNotification(method, params)
	})
	transport.Start()
	c.mu.Lock()
	c.transport = transport
	c.mu.Unlock()
	return nil
}

// handleRuntimeRequest answers a runtime-to-client request.
func (c *Client) handleRuntimeRequest(method string, params json.RawMessage) (any, error) {
	if method != protocol.MethodUserQuestionAsk {
		c.mu.Lock()
		handler := c.requestHandler
		c.mu.Unlock()
		if handler != nil {
			return handler(context.Background(), method, params)
		}
		return nil, &SdkProtocolError{Message: "unknown runtime request: " + method}
	}
	c.mu.Lock()
	userQuestionHandler := c.userQuestionFn
	c.mu.Unlock()
	if userQuestionHandler == nil {
		return nil, &SdkProtocolError{Message: "user-question/ask requires an onUserQuestion callback"}
	}
	if !isUserQuestionRequest(params) {
		return nil, &SdkProtocolError{Message: "user-question/ask requires requestId, sessionId, and questions"}
	}
	var request protocol.SdkUserQuestionRequest
	if err := json.Unmarshal(params, &request); err != nil {
		return nil, &SdkProtocolError{Message: "user-question/ask requires requestId, sessionId, and questions"}
	}
	c.mu.Lock()
	if _, duplicate := c.userQuestions[request.RequestID]; duplicate {
		c.mu.Unlock()
		return nil, &SdkProtocolError{Message: "duplicate user-question requestId"}
	}
	signal, cancel := context.WithCancelCause(context.Background())
	c.userQuestions[request.RequestID] = cancel
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.userQuestions, request.RequestID)
		c.mu.Unlock()
		cancel(nil)
	}()
	result, err := userQuestionHandler(signal, request)
	if err != nil {
		return nil, err
	}
	return result, nil
}

// handleRuntimeNotification forwards one runtime notification.
func (c *Client) handleRuntimeNotification(method string, params json.RawMessage) {
	if method == protocol.NotificationUserQuestionCancelled {
		var cancelled protocol.SdkUserQuestionCancelled
		if json.Unmarshal(params, &cancelled) == nil && cancelled.RequestID != "" {
			c.mu.Lock()
			cancel := c.userQuestions[cancelled.RequestID]
			c.mu.Unlock()
			if cancel != nil {
				cancel(errors.New("SDK runtime cancelled the user question"))
			}
		}
	}
	c.dispatchNotification(Notification{Method: method, Params: params})
}

// OnRequest installs the additional-request handler; native questions retain
// their OnUserQuestion callback.
func (c *Client) OnRequest(handler func(ctx context.Context, method string, params json.RawMessage) (any, error)) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closeTask != nil {
		return &TransportClosedError{Message: "DeepSeek Harness runtime client is closed; create a new client to install a request handler"}
	}
	if c.transport == nil {
		return &TransportClosedError{Message: "start the SDK client before installing a request handler"}
	}
	c.requestHandler = handler
	return nil
}

// Initialize starts the runtime if needed, then performs the process-wide
// handshake.
func (c *Client) Initialize(params protocol.InitializeParams) (protocol.InitializeResult, error) {
	if err := c.Start(); err != nil {
		return protocol.InitializeResult{}, err
	}
	c.mu.Lock()
	hasQuestionHandler := c.userQuestionFn != nil
	c.mu.Unlock()
	if hasQuestionHandler {
		enabled := true
		if params.Capabilities == nil {
			params.Capabilities = &protocol.SdkCapabilities{}
		}
		params.Capabilities.UserQuestions = &enabled
	}
	timeout := c.runtime.InitializeTimeoutMs
	raw, err := c.Request(context.Background(), protocol.MethodInitialize, params, &timeout)
	if err != nil {
		return protocol.InitializeResult{}, err
	}
	var result protocol.InitializeResult
	if err := json.Unmarshal(raw, &result); err != nil || result.ServerInfo.Name == "" || result.ServerInfo.Version == "" {
		return protocol.InitializeResult{}, &SdkProtocolError{
			Message: "initialize returned no server identity: " + string(raw)}
	}
	return result, nil
}

// Prompt queues one prompt without native command routing and returns its
// durable inbox identity.
func (c *Client) Prompt(sessionID string, blocks []protocol.SdkPromptContentBlock, timeZone string) (string, error) {
	params := protocol.SessionPromptParams{SessionID: sessionID, ContentBlocks: blocks}
	if timeZone != "" {
		params.TimeZone = &timeZone
	}
	raw, err := c.Request(context.Background(), protocol.MethodSessionPrompt, params, nil)
	if err != nil {
		return "", err
	}
	var result protocol.SessionPromptResult
	if err := json.Unmarshal(raw, &result); err != nil || result.MessageID == "" {
		return "", &SdkProtocolError{Message: "session/prompt returned no message id: " + string(raw)}
	}
	return result.MessageID, nil
}

// ResumeSession restores persisted history without sending a prompt.
func (c *Client) ResumeSession(sessionID string, permissionMode string) error {
	params := protocol.SessionResumeParams{SessionID: sessionID}
	if permissionMode != "" {
		params.PermissionMode = &permissionMode
	}
	_, err := c.Request(context.Background(), protocol.MethodSessionResume, params, nil)
	return err
}

// GetWorkingDirectory reads a Session's effective working directory, recovering
// it if missing.
func (c *Client) GetWorkingDirectory(sessionID string) (string, error) {
	return c.workingDirectoryRequest(protocol.MethodSessionWorkingDirectoryGet,
		protocol.SessionWorkingDirectoryParams{SessionID: sessionID})
}

// SetWorkingDirectory changes a Session's effective directory without changing
// its origin.
func (c *Client) SetWorkingDirectory(sessionID, path string) (string, error) {
	return c.workingDirectoryRequest(protocol.MethodSessionWorkingDirectorySet,
		protocol.SessionWorkingDirectorySetParams{SessionID: sessionID, Path: path})
}

func (c *Client) workingDirectoryRequest(method string, params any) (string, error) {
	raw, err := c.Request(context.Background(), method, params, nil)
	if err != nil {
		return "", err
	}
	var result protocol.SessionWorkingDirectoryResult
	if err := json.Unmarshal(raw, &result); err != nil || result.CWD == "" {
		return "", &SdkProtocolError{Message: method + " returned no working directory: " + string(raw)}
	}
	return result.CWD, nil
}

// Request sends one JSON-RPC request and awaits its result. timeoutMs overrides
// the configured per-request timeout (nil = use the option; 0 = unbounded).
func (c *Client) Request(ctx context.Context, method string, params any, timeoutMs *int) (json.RawMessage, error) {
	if err := c.Start(); err != nil {
		return nil, err
	}
	c.mu.Lock()
	exitCode := c.exitCode
	spawnErr := c.spawnErr
	transport := c.transport
	c.mu.Unlock()
	// A dead runtime cannot answer; fail with process context instead of writing
	// into a destroyed pipe and hanging until the timeout.
	if exitCode != nil || spawnErr != nil {
		c.settleStreams()
		return nil, c.closedError("DeepSeek Harness runtime is not running")
	}
	if transport == nil {
		return nil, &TransportClosedError{Message: "DeepSeek Harness runtime is not running"}
	}
	timeout := c.runtime.RequestTimeoutMs
	if timeoutMs != nil {
		timeout = *timeoutMs
	}
	if params == nil {
		params = struct{}{}
	}
	if timeout <= 0 {
		return transport.Request(ctx, method, params)
	}
	// The timeout is an abandonment: the transport drops its pending entry, so
	// repeated bounded requests against a hung method retain no per-call state
	// (the server-side work still runs to close).
	abandon, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	timer := time.AfterFunc(time.Duration(timeout)*time.Millisecond, func() {
		stderr := ""
		c.mu.Lock()
		if len(c.stderrTail) > 0 {
			stderr = "; stderr tail:\n" + strings.Join(c.stderrTail, "\n")
		}
		c.mu.Unlock()
		cancel(&RequestTimeoutError{Message: fmt.Sprintf("%s timed out after %dms waiting for %s%s",
			method, timeout, c.runtime.Description, stderr)})
	})
	defer timer.Stop()
	raw, err := transport.Request(abandon, method, params)
	if err != nil {
		var response *protocol.ResponseError
		var timeoutErr *RequestTimeoutError
		if errors.As(err, &response) || errors.As(err, &timeoutErr) {
			return nil, err
		}
		// Transport-level failures gain process context: exit code + stderr tail.
		c.settleStreams()
		return nil, c.closedError(err.Error())
	}
	return raw, nil
}

// Subscribe subscribes to server notifications. filter nil means every
// notification. After Close or runtime death the handle is born failed.
func (c *Client) Subscribe(filter NotificationFilter) *NotificationSubscription {
	c.mu.Lock()
	if c.closeTask != nil || c.exitCode != nil || c.spawnErr != nil {
		id := strconv.Itoa(c.serial)
		c.serial++
		c.mu.Unlock()
		subscription := &NotificationSubscription{id: id, failure: c.closedError("DeepSeek Harness runtime closed")}
		return subscription
	}
	id := strconv.Itoa(c.serial)
	c.serial++
	subscription := &NotificationSubscription{owner: c, id: id, filter: filter}
	c.subscriptions[id] = subscription
	c.mu.Unlock()
	return subscription
}

// SubscribeSessionTree subscribes to one session and the descendants discovered
// from `subagent.started` lineage edges.
func (c *Client) SubscribeSessionTree(sessionID string) *NotificationSubscription {
	return c.Subscribe(func(notification Notification) bool {
		params := decodeParamsObject(notification.Params)
		if notification.Method == protocol.NotificationSubagentStarted ||
			notification.Method == protocol.NotificationSubagentFinished {
			if parentID, ok := params["parentSessionId"].(string); ok && c.isDescendantOf(parentID, sessionID) {
				return true
			}
			childID, _ := params["childSessionId"].(string)
			return childID == sessionID
		}
		relatedID, ok := params["sessionId"].(string)
		return ok && c.isDescendantOf(relatedID, sessionID)
	})
}

func (c *Client) unsubscribe(id string) {
	c.mu.Lock()
	delete(c.subscriptions, id)
	c.mu.Unlock()
}

// Close shuts the runtime down and reaps it: a best-effort protocol `shutdown`
// bounded by ShutdownTimeoutMs, then the stdin-EOF → SIGTERM → SIGKILL ladder
// until the process actually exited. Idempotent.
func (c *Client) Close() error {
	c.mu.Lock()
	if c.closeTask != nil {
		done := c.closeTask
		c.mu.Unlock()
		<-done
		c.mu.Lock()
		err := c.closeErr
		c.mu.Unlock()
		return err
	}
	done := make(chan struct{})
	c.closeTask = done
	c.mu.Unlock()
	err := c.performClose()
	c.mu.Lock()
	c.closeErr = err
	c.mu.Unlock()
	close(done)
	return err
}

func (c *Client) performClose() error {
	c.abortUserQuestions(&TransportClosedError{Message: "SDK client is closing"})
	c.mu.Lock()
	state := c.state
	c.mu.Unlock()
	if state == nil {
		return nil
	}
	shutdownTimeout := c.runtime.ShutdownTimeoutMs
	if shutdownTimeout == 0 {
		shutdownTimeout = 1_000
	}
	if _, err := c.Request(context.Background(), protocol.MethodShutdown, nil, &shutdownTimeout); err != nil {
		// Diagnostic only: the dispose ladder below is the authoritative teardown
		// for a runtime that cannot answer shutdown anymore.
		c.mu.Lock()
		c.appendStderrLocked([]string{"shutdown request failed: " + err.Error()})
		c.mu.Unlock()
	}
	eofGrace := c.runtime.DisposeEOFGraceMs
	if eofGrace == 0 {
		eofGrace = 6_000
	}
	grace := c.runtime.DisposeGraceMs
	if grace == 0 {
		grace = 3_000
	}
	disposeErr := DisposeRuntimeProcess(state, eofGrace, grace)
	c.mu.Lock()
	transport := c.transport
	c.mu.Unlock()
	if transport != nil {
		transport.Close()
	}
	c.failSubscriptions(c.closedError("DeepSeek Harness runtime closed"))
	return disposeErr
}

func (c *Client) dispatchNotification(notification Notification) {
	c.recordSessionRelationship(notification)
	c.mu.Lock()
	subscriptions := make([]*NotificationSubscription, 0, len(c.subscriptions))
	for _, subscription := range c.subscriptions {
		subscriptions = append(subscriptions, subscription)
	}
	c.mu.Unlock()
	for _, subscription := range subscriptions {
		subscription.push(notification)
	}
}

func (c *Client) recordSessionRelationship(notification Notification) {
	if notification.Method != protocol.NotificationSubagentStarted {
		return
	}
	params := decodeParamsObject(notification.Params)
	parentID, _ := params["parentSessionId"].(string)
	childID, _ := params["childSessionId"].(string)
	if parentID != "" && childID != "" && parentID != childID {
		c.mu.Lock()
		c.sessionParents[childID] = parentID
		c.mu.Unlock()
	}
}

func (c *Client) isDescendantOf(sessionID, rootSessionID string) bool {
	visited := map[string]bool{}
	current := sessionID
	for !visited[current] {
		if current == rootSessionID {
			return true
		}
		visited[current] = true
		c.mu.Lock()
		parent, ok := c.sessionParents[current]
		c.mu.Unlock()
		if !ok {
			return false
		}
		current = parent
	}
	return false
}

func (c *Client) failSubscriptions(err error) {
	c.abortUserQuestions(err)
	c.mu.Lock()
	subscriptions := make([]*NotificationSubscription, 0, len(c.subscriptions))
	for _, subscription := range c.subscriptions {
		subscriptions = append(subscriptions, subscription)
	}
	c.mu.Unlock()
	for _, subscription := range subscriptions {
		subscription.fail(err)
	}
}

func (c *Client) abortUserQuestions(err error) {
	c.mu.Lock()
	cancels := make([]context.CancelCauseFunc, 0, len(c.userQuestions))
	for _, cancel := range c.userQuestions {
		cancels = append(cancels, cancel)
	}
	c.mu.Unlock()
	for _, cancel := range cancels {
		cancel(err)
	}
}

func (c *Client) appendStderrLocked(lines []string) {
	for _, line := range lines {
		if line == "" {
			continue
		}
		c.stderrTail = append(c.stderrTail, line)
	}
	if len(c.stderrTail) > stderrTailLimit {
		c.stderrTail = c.stderrTail[len(c.stderrTail)-stderrTailLimit:]
	}
}

// settleStreams waits a bounded time for the runtime's stdio to settle.
func (c *Client) settleStreams() {
	c.mu.Lock()
	settled := c.streamsSettled
	c.mu.Unlock()
	if settled == nil {
		return
	}
	timer := time.NewTimer(streamSettleMs * time.Millisecond)
	defer timer.Stop()
	select {
	case <-settled:
	case <-timer.C:
	}
}

func (c *Client) closedError(reason string) *TransportClosedError {
	parts := []string{c.runtime.Description + ": " + reason}
	c.mu.Lock()
	if c.spawnErr != nil {
		parts = append(parts, "spawn error: "+c.spawnErr.Error())
	}
	if c.exitCode != nil {
		parts = append(parts, "exit code: "+strconv.Itoa(*c.exitCode))
	}
	if len(c.stderrTail) > 0 {
		parts = append(parts, "stderr tail:\n"+strings.Join(c.stderrTail, "\n"))
	}
	c.mu.Unlock()
	return &TransportClosedError{Message: strings.Join(parts, "\n")}
}

// decodeParamsObject reads a JSON object into a map (nil on failure).
func decodeParamsObject(raw json.RawMessage) map[string]any {
	var params map[string]any
	if len(raw) == 0 || json.Unmarshal(raw, &params) != nil {
		return map[string]any{}
	}
	return params
}

// isUserQuestionRequest checks the question envelope before handing runtime input
// to application code.
func isUserQuestionRequest(raw json.RawMessage) bool {
	var request struct {
		RequestID json.RawMessage `json:"requestId"`
		SessionID json.RawMessage `json:"sessionId"`
		Questions json.RawMessage `json:"questions"`
	}
	if err := json.Unmarshal(raw, &request); err != nil {
		return false
	}
	var requestID, sessionID string
	if json.Unmarshal(request.RequestID, &requestID) != nil || requestID == "" ||
		json.Unmarshal(request.SessionID, &sessionID) != nil {
		return false
	}
	var questions []json.RawMessage
	if json.Unmarshal(request.Questions, &questions) != nil || len(questions) == 0 {
		return false
	}
	for _, question := range questions {
		var shape struct {
			ID       json.RawMessage `json:"id"`
			Question json.RawMessage `json:"question"`
		}
		if json.Unmarshal(question, &shape) != nil {
			return false
		}
		var id, text string
		if json.Unmarshal(shape.ID, &id) != nil || json.Unmarshal(shape.Question, &text) != nil {
			return false
		}
	}
	return true
}

// spawnProcess starts a runtime process and returns its tracked state without a
// client (the dispose ladder is driven directly by tests and by Close).
func spawnProcess(executable string, options RuntimeProcessOptions) (*processState, error) {
	cmd := exec.Command(executable, options.Args...)
	cmd.Dir = options.Cwd
	if options.Environment != nil {
		cmd.Env = options.Environment()
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	state := &processState{cmd: cmd, stdin: stdin, exitedCh: make(chan struct{}), errorCh: make(chan error, 1)}
	go func() {
		_ = cmd.Wait()
		state.exited.Store(true)
		close(state.exitedCh)
	}()
	return state, nil
}

// processCwd is the caller's working directory.
func processCwd() string {
	cwd, err := os.Getwd()
	if err != nil {
		return "."
	}
	return cwd
}

// sessionEvent validates the provider-read fields of one wire session event
// (DSH validatedSessionEvent).
func validatedSessionEvent(raw json.RawMessage) (session.SessionEvent, error) {
	var probe struct {
		Type json.RawMessage `json:"type"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil || len(probe.Type) == 0 {
		return session.SessionEvent{}, &SdkProtocolError{Message: "session.event carried no event envelope: " + string(raw)}
	}
	var eventType string
	if json.Unmarshal(probe.Type, &eventType) != nil || eventType == "" {
		return session.SessionEvent{}, &SdkProtocolError{Message: "session.event carried no event envelope: " + string(raw)}
	}
	switch eventType {
	case session.EventAssistantMessage:
		var data struct {
			Message struct {
				Content []struct {
					Type json.RawMessage `json:"type"`
				} `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(probe.Data, &data) != nil {
			return session.SessionEvent{}, &SdkProtocolError{
				Message: "assistant/message event carried malformed content: " + string(raw)}
		}
		for _, block := range data.Message.Content {
			var blockType string
			if json.Unmarshal(block.Type, &blockType) != nil || blockType == "" {
				return session.SessionEvent{}, &SdkProtocolError{
					Message: "assistant/message event carried malformed content: " + string(raw)}
			}
		}
	case session.EventTurnEnd:
		if len(probe.Data) == 0 {
			return session.SessionEvent{}, &SdkProtocolError{Message: "turn/end event carried malformed data: " + string(raw)}
		}
		var data struct {
			Reason struct {
				Kind   json.RawMessage `json:"kind"`
				Reason struct {
					Kind   string `json:"kind"`
					Reason string `json:"reason"`
				} `json:"reason"`
			} `json:"reason"`
		}
		if json.Unmarshal(probe.Data, &data) != nil {
			return session.SessionEvent{}, &SdkProtocolError{Message: "turn/end event carried malformed data: " + string(raw)}
		}
		var kind string
		if json.Unmarshal(data.Reason.Kind, &kind) != nil || kind == "" {
			return session.SessionEvent{}, &SdkProtocolError{
				Message: "turn/end carried no reason envelope: " + string(raw)}
		}
		if kind == "aborted" {
			switch data.Reason.Reason.Kind {
			case "user", "parent", "disposed", "legacy":
			case "hook":
				if data.Reason.Reason.Reason == "" {
					return session.SessionEvent{}, &SdkProtocolError{
						Message: "turn/end carried a malformed hook abort reason: " + string(raw)}
				}
			default:
				return session.SessionEvent{}, &SdkProtocolError{
					Message: "turn/end carried an unknown abort reason: " + string(raw)}
			}
		}
	}
	var event session.SessionEvent
	if err := json.Unmarshal(raw, &event); err != nil {
		return session.SessionEvent{}, &SdkProtocolError{Message: "session.event carried no event envelope: " + string(raw)}
	}
	return event, nil
}

// closeAtEndOfInput closes a pipe read end once its reader observes EOF or a
// read error, since the transport's read loop owns it until then.
type closeAtEndOfInput struct{ file *os.File }

func (r closeAtEndOfInput) Read(buffer []byte) (int, error) {
	count, err := r.file.Read(buffer)
	if err != nil {
		_ = r.file.Close()
	}
	return count, err
}
