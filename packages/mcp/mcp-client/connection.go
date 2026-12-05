// Port of DSH packages/mcp/mcp-client/src/connection.ts: the connection
// supervisor that owns the MCP client/transport generations for one plugin
// instance, keeps the harness tool registry in sync with the live generation,
// and restarts the server with bounded exponential backoff.
//
// One outage shares one attempt budget (maxAttempts consecutive failed
// attempts, delays doubling from initialDelayMs up to maxDelayMs). A connection
// that stays up past the stability window closes the outage.

package mcpclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	credentials "github.com/zeokeel/zeokeel/packages/credentials/credentials"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

// SessionExpired is what requests still awaiting an answer report when the
// client closes a connection whose session the server no longer knows.
const SessionExpired = "MCP server session expired; this call returned no result and may not have run. A new call may succeed after the client reconnects. State the server kept for the expired session may be lost."

// ResolvedReconnectPolicy is the fully resolved reconnect policy captured at
// plugin load.
type ResolvedReconnectPolicy struct {
	Enabled        bool
	InitialDelayMs float64
	MaxDelayMs     float64
	MaxAttempts    int
}

// ResolveReconnectPolicy is the one explicit resolve step from raw reconnect
// config to the policy the supervisor runs.
func ResolveReconnectPolicy(config *ReconnectConfig, path string) (ResolvedReconnectPolicy, error) {
	policy := ResolvedReconnectPolicy{
		Enabled: true, InitialDelayMs: DefaultReconnectInitialDelayMs,
		MaxDelayMs: DefaultReconnectMaxDelayMs, MaxAttempts: DefaultReconnectMaxAttempts,
	}
	if config != nil {
		if config.Enabled != nil {
			policy.Enabled = *config.Enabled
		}
		if config.InitialDelayMs != nil {
			policy.InitialDelayMs = *config.InitialDelayMs
		}
		if config.MaxDelayMs != nil {
			policy.MaxDelayMs = *config.MaxDelayMs
		}
		if config.MaxAttempts != nil {
			// DSH keeps fractional input and refuses it below.
			policy.MaxAttempts = int(*config.MaxAttempts)
		}
	}
	if config != nil {
		if config.InitialDelayMs != nil && !validDelay(*config.InitialDelayMs) {
			return policy, fmt.Errorf("%s.initialDelayMs must be a positive finite number no greater than %d", path, timeout.MaxTimerDelayMs)
		}
		if config.MaxDelayMs != nil && !validDelay(*config.MaxDelayMs) {
			return policy, fmt.Errorf("%s.maxDelayMs must be a positive finite number no greater than %d", path, timeout.MaxTimerDelayMs)
		}
		if config.MaxAttempts != nil {
			value := *config.MaxAttempts
			if value != float64(int(value)) || value < 1 {
				return policy, fmt.Errorf("%s.maxAttempts must be a positive integer", path)
			}
		}
	}
	if policy.InitialDelayMs > policy.MaxDelayMs {
		return policy, fmt.Errorf("%s.initialDelayMs must be less than or equal to maxDelayMs", path)
	}
	return policy, nil
}

func validDelay(value float64) bool {
	return value > 0 && value <= float64(timeout.MaxTimerDelayMs)
}

// ConnectionOutcome is the result of the initial connection attempt.
type ConnectionOutcome struct {
	// Err is the initial connection or tool-sync failure, if any.
	Err error
}

// ConnectionHandle is one plugin instance's supervised connection.
type ConnectionHandle struct {
	// Ready settles when the first connection attempt completes or the
	// instance is disposed.
	Ready func(ctx context.Context) ConnectionOutcome
	// Instructions reads the last successfully connected server's attributed
	// instructions.
	Instructions func() string
	// Resources is resource access through the current generation.
	Resources func(ctx context.Context, request ResourceRequest, exec *resourceExec) (any, error)
	// Dispose stops reconnection, cancels owned work, and unregisters tools.
	Dispose func() error
}

// ResourceRequest is one supported resource operation.
type ResourceRequest struct {
	Method string
	Cursor string
	URI    string
}

// Resource operations.
const (
	ResourceList          = "resources/list"
	ResourceTemplatesList = "resources/templates/list"
	ResourceRead          = "resources/read"
)

// resourceExec is the caller identity and cancellation of one resource
// operation.
type resourceExec struct {
	Agent  any
	Signal context.Context
}

// generation is one supervised generation.
type generationRecord struct {
	wire        *McpGeneration
	connectedAt *time.Time
	// expired marks a generation whose session the server no longer knows; it
	// stays current until the reconnect delay closes it.
	expired bool
}

// supervisor is the state of one instance's connection.
type supervisor struct {
	ctx     cordis.Context
	config  Config
	policy  ResolvedReconnectPolicy
	status  *McpStatusCell
	oauth   *McpOAuthCredentials
	binding *McpTemplateBinding
	label   string

	mu             sync.Mutex
	disposed       bool
	current        *generationRecord
	disposers      ToolDisposers
	sends          map[string]McpToolSend
	instructions   string
	failedAttempts int
	closureFailure *McpCloseResult
	readyOnce      sync.Once
	ready          chan ConnectionOutcome
	lifetime       context.Context
	stopLifetime   context.CancelFunc
	timer          *time.Timer
	timerGen       uint64
	settling       sync.WaitGroup
	replacementCh  chan map[string]McpToolSend
	loader         *McpToolLoader
	syncMu         sync.Mutex
	credentialMu   sync.Mutex
	credentialRun  bool
}

// StartConnection starts the supervised connection for one MCP server.
func StartConnection(ctx cordis.Context, config Config, policy ResolvedReconnectPolicy, status *McpStatusCell, oauth *McpOAuthCredentials, binding *McpTemplateBinding) (*ConnectionHandle, error) {
	lifetime, stop := context.WithCancel(context.Background())
	supervisor := &supervisor{
		ctx: ctx, config: config, policy: policy, status: status, oauth: oauth, binding: binding,
		label: "mcp-client(" + config.ServerName + ")", disposers: ToolDisposers{}, sends: map[string]McpToolSend{},
		ready: make(chan ConnectionOutcome, 1), lifetime: lifetime, stopLifetime: stop,
		replacementCh: make(chan map[string]McpToolSend, 1),
	}
	if config.ToolLoading == ToolLoadingOnDemand {
		supervisor.loader = NewMcpToolLoader(ctx, config.ServerName, config.CatalogDescriptionMaxLength, status)
	}
	supervisor.listenCredentialChanges()
	go supervisor.connectGeneration(0)
	return &ConnectionHandle{
		Ready: func(ctx context.Context) ConnectionOutcome {
			select {
			case outcome := <-supervisor.readyChannel():
				return outcome
			case <-ctx.Done():
				return ConnectionOutcome{Err: ctx.Err()}
			}
		},
		Instructions: supervisor.currentInstructions,
		Resources:    supervisor.resourceRequest,
		Dispose:      supervisor.dispose,
	}, nil
}

func (s *supervisor) readyChannel() chan ConnectionOutcome { return s.ready }

func (s *supervisor) resolveReady(outcome ConnectionOutcome) {
	select {
	case s.ready <- outcome:
	default:
	}
}

func (s *supervisor) listenCredentialChanges() {
	if len(s.binding.Refs) > 0 {
		if _, err := s.ctx.On(credentials.EventReferenceUpdated, func(args []cordis.Value) cordis.EventResult {
			if len(args) > 0 {
				if ref, ok := args[0].(string); ok && s.binding.Refs[ref] {
					s.requestCredentialRefresh()
				}
			}
			return cordis.Continue()
		}); err != nil {
			s.ctx.Logger().Warn(s.label+": credential listener is unavailable: "+DescribeError(err), nil)
		}
	}
	if s.oauth != nil {
		if _, err := s.ctx.On(credentials.EventRecordUpdated, func(args []cordis.Value) cordis.EventResult {
			if len(args) > 0 {
				if key, ok := args[0].(string); ok && key == string(s.oauth.Key) {
					s.requestCredentialRefresh()
				}
			}
			return cordis.Continue()
		}); err != nil {
			s.ctx.Logger().Warn(s.label+": credential listener is unavailable: "+DescribeError(err), nil)
		}
	}
}

// requestCredentialRefresh reconnects with freshly resolved credentials when a
// referenced credential record changed.
func (s *supervisor) requestCredentialRefresh() {
	s.credentialMu.Lock()
	if s.credentialRun {
		s.credentialMu.Unlock()
		return
	}
	s.credentialRun = true
	s.credentialMu.Unlock()
	go func() {
		defer func() {
			s.credentialMu.Lock()
			s.credentialRun = false
			s.credentialMu.Unlock()
		}()
		if s.isStopped() {
			return
		}
		s.stopTimer()
		s.mu.Lock()
		record := s.current
		s.current = nil
		s.mu.Unlock()
		if record != nil {
			s.closeRecord(record, nil)
		}
		s.clearTools()
		if s.isStopped() {
			return
		}
		s.mu.Lock()
		s.failedAttempts = 0
		s.mu.Unlock()
		s.connectGeneration(0)
	}()
}

func (s *supervisor) isStopped() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.disposed || s.closureFailure != nil
}

func (s *supervisor) currentInstructions() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.instructions
}

func (s *supervisor) stopTimer() {
	s.mu.Lock()
	timer := s.timer
	s.timer = nil
	s.timerGen++
	s.mu.Unlock()
	if timer != nil {
		timer.Stop()
	}
}

func (s *supervisor) clearTools() {
	s.mu.Lock()
	disposers := s.disposers
	s.disposers = ToolDisposers{}
	s.sends = map[string]McpToolSend{}
	s.instructions = ""
	s.mu.Unlock()
	for _, dispose := range disposers {
		func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					s.ctx.Logger().Error(s.label+": tool cleanup failed", nil)
				}
			}()
			dispose()
		}()
	}
}

// closeRecord closes one generation and records its cleanup result.
func (s *supervisor) closeRecord(record *generationRecord, reason error) bool {
	result := record.wire.Close(reason)
	s.mu.Lock()
	if !result.CloseConfirmed || result.CleanupError != "" {
		if s.closureFailure == nil {
			s.closureFailure = &result
		}
	}
	closure := result
	if s.closureFailure != nil {
		closure = *s.closureFailure
	}
	s.status.RecordClosure(closure)
	disposed := s.disposed
	failure := s.closureFailure
	s.mu.Unlock()
	if failure != nil && !disposed {
		err := NewMcpLocalError("MCP connection cleanup is incomplete: "+failure.CleanupError, CodeConnectionClosed, nil)
		s.status.Update(McpConnectionStatus{State: StateFailed, Reason: FailedUnclosedGeneration, LastError: err.Error()})
		s.resolveReady(ConnectionOutcome{Err: err})
	}
	return failure == nil
}

// connectGeneration runs one connection attempt.
func (s *supervisor) connectGeneration(attempt int) {
	if s.isStopped() {
		return
	}
	client := NewClient(ClientName, ClientVersion)
	client.SetOnNotification(func(method string, _ json.RawMessage) {
		if method == "notifications/tools/list_changed" {
			go s.refreshTools()
		}
	})
	record := &generationRecord{wire: NewMcpGeneration(client, s.lifetime, s.config.CloseTimeoutMs, func(err error) string {
		return s.diagnostic(err, "cleanup")
	})}
	s.mu.Lock()
	if s.disposed {
		s.mu.Unlock()
		return
	}
	s.current = record
	s.mu.Unlock()
	s.status.Opened()
	s.status.Update(McpConnectionStatus{State: StateConnecting, Attempt: attempt})
	client.SetOnClose(func() {
		s.mu.Lock()
		connected := record.connectedAt != nil
		s.mu.Unlock()
		if connected {
			s.lost(record, "connection closed")
		}
	})
	client.SetOnError(func(err error) {
		s.mu.Lock()
		connected := record.connectedAt != nil
		s.mu.Unlock()
		if !connected {
			return
		}
		if SessionRejected(err) {
			// The generation stays open for the reconnect delay: each request the
			// server refuses receives its own rejection, and a request the server
			// accepted can still return its result.
			s.mu.Lock()
			if s.current != record || record.expired {
				s.mu.Unlock()
				return
			}
			record.expired = true
			s.mu.Unlock()
			s.scheduleReconnect("server session expired", record.connectedAt, record)
			return
		}
		if EventStreamRefused(err) {
			return
		}
		if s.oauth != nil {
			if failure, ok := OAuthFailure(err); ok {
				s.authorizationFailed(record, failure)
			}
		}
	})

	startedAt := time.Now()
	remaining := func() *float64 {
		if s.config.StartupTimeoutMs == nil {
			return nil
		}
		left := *s.config.StartupTimeoutMs - float64(time.Since(startedAt).Milliseconds())
		return &left
	}
	resolved, err := s.resolveBinding(record)
	if err != nil {
		s.startupFailure(record, err)
		return
	}
	var transportBinding *OAuthTransport
	if s.oauth != nil && resolved.OAuth != nil {
		grant, err := s.oauth.Read(s.lifetime, resolved.URL)
		if err != nil {
			s.startupFailure(record, err)
			return
		}
		s.binding.Remember(grant.Tokens.AccessToken)
		transportBinding = s.oauth.Transport(grant, s.lifetime, record.wire.fetchFor(resolved))
		// The authorization header carries the token the grant currently holds.
		resolved.Headers["Authorization"] = "Bearer " + grant.Tokens.AccessToken
	}
	if err := record.wire.Connect(resolved, remaining()); err != nil {
		s.startupFailure(record, err)
		return
	}
	_ = transportBinding
	s.mu.Lock()
	current := s.current == record
	s.mu.Unlock()
	if !current {
		return
	}
	text := trimTrailingSpace(record.wire.Client.Instructions())
	instructions := ""
	if text != "" {
		instructions = "### MCP server: " + s.config.ServerName + "\n\n" + text
	}
	maxBytes := s.config.MaxInstructionBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxInstructionBytes
	}
	if float64(len(instructions)) > maxBytes {
		s.startupFailure(record, NewMcpLocalError(fmt.Sprintf("%s: server instructions exceed maxInstructionBytes (%d)", s.label, int(maxBytes)), CodeInstructionsTooLarge, nil))
		return
	}
	if err := s.syncTools(record, &instructions); err != nil {
		if IsMcpToolRegistrationError(err) {
			s.lost(record, s.diagnostic(err, "tool synchronization"))
			return
		}
		s.startupFailure(record, err)
		return
	}
	s.mu.Lock()
	if s.current != record {
		s.mu.Unlock()
		return
	}
	now := time.Now()
	record.connectedAt = &now
	s.instructions = instructions
	toolCount := len(s.disposers)
	failed := s.failedAttempts
	s.mu.Unlock()
	if s.loader != nil {
		toolCount = s.loader.Size()
	}
	s.status.Update(McpConnectionStatus{State: StateConnected, ToolCount: toolCount, ConnectedAt: float64(now.UnixMilli())})
	s.resolveReady(ConnectionOutcome{})
	if failed > 0 {
		s.ctx.Logger().Info(fmt.Sprintf("%s: reconnected and re-synced tools (attempt %d/%d)", s.label, failed, s.policy.MaxAttempts), nil)
	}
}

// startupFailure closes a failed attempt and applies the retry or
// credential-wait policy.
func (s *supervisor) startupFailure(record *generationRecord, err error) {
	s.mu.Lock()
	if s.current != record {
		s.mu.Unlock()
		return
	}
	s.current = nil
	redacting := s.binding.Redacting()
	s.mu.Unlock()
	confirmed := s.closeRecord(record, nil)
	reported := err
	if redacting {
		reported = NewMcpLocalError(s.diagnostic(err, "startup"), CodeRequestFailed, nil)
	}
	s.resolveReady(ConnectionOutcome{Err: reported})
	s.mu.Lock()
	disposed := s.disposed
	s.mu.Unlock()
	if disposed || !confirmed {
		return
	}
	if IsMissingTemplateValue(err) {
		s.status.Update(McpConnectionStatus{State: StateWaitingCredentials, LastError: s.diagnostic(err, "credential resolution")})
		return
	}
	if s.oauth != nil {
		if failure, ok := OAuthFailure(err); ok {
			s.clearTools()
			s.status.Update(McpConnectionStatus{State: StateWaitingAuthorization, Reason: failure.Reason, LastError: failure.Error()})
			return
		}
	}
	s.ctx.Logger().Warn(s.label+": connection attempt failed: "+s.diagnostic(err, "startup"), nil)
	s.scheduleReconnect(s.diagnostic(err, "startup"), nil, nil)
}

// authorizationFailed stops retrying and waits for an explicit authorization.
func (s *supervisor) authorizationFailed(record *generationRecord, failure *McpAuthorizationRequired) {
	s.mu.Lock()
	if s.current != record || s.disposed {
		s.mu.Unlock()
		return
	}
	s.current = nil
	s.mu.Unlock()
	s.stopTimer()
	s.clearTools()
	s.closeRecord(record, failure)
	s.resolveReady(ConnectionOutcome{Err: failure})
	s.mu.Lock()
	disposed := s.disposed
	s.mu.Unlock()
	if !disposed {
		s.status.Update(McpConnectionStatus{State: StateWaitingAuthorization, Reason: failure.Reason, LastError: failure.Error()})
	}
}

// lost handles a connection that dropped after it was up.
func (s *supervisor) lost(record *generationRecord, message string) {
	s.mu.Lock()
	if s.current != record || s.disposed {
		s.mu.Unlock()
		return
	}
	s.current = nil
	connectedAt := record.connectedAt
	s.mu.Unlock()
	confirmed := s.closeRecord(record, nil)
	s.resolveReady(ConnectionOutcome{Err: errors.New(message)})
	if confirmed {
		s.scheduleReconnect(message, connectedAt, nil)
	}
}

// scheduleReconnect applies the bounded exponential backoff.
func (s *supervisor) scheduleReconnect(message string, connectedAt *time.Time, expired *generationRecord) {
	s.mu.Lock()
	if s.disposed || s.closureFailure != nil {
		s.mu.Unlock()
		return
	}
	if !s.policy.Enabled {
		s.mu.Unlock()
		s.status.Update(McpConnectionStatus{State: StateFailed, Reason: FailedReconnectDisabled, LastError: message})
		if connectedAt != nil {
			s.ctx.Logger().Error(s.label+": connection lost and reconnect is disabled — registered tools will fail until an HMR reload or Host restart", nil)
		} else {
			s.ctx.Logger().Error(s.label+": connection failed and reconnect is disabled — no tools were registered; reload the plugin or restart the Host to connect", nil)
		}
		return
	}
	if connectedAt != nil && float64(time.Since(*connectedAt).Milliseconds()) >= s.policy.MaxDelayMs {
		s.failedAttempts = 0
	}
	s.failedAttempts++
	attempt := s.failedAttempts
	if attempt > s.policy.MaxAttempts {
		s.mu.Unlock()
		s.clearTools()
		s.status.Update(McpConnectionStatus{State: StateFailed, Reason: FailedGaveUp, LastError: message})
		s.ctx.Logger().Error(fmt.Sprintf("%s: giving up after %d consecutive failed reconnect attempts — tools unregistered; reload the plugin or restart the Host to reconnect", s.label, s.policy.MaxAttempts), nil)
		return
	}
	delay := s.policy.InitialDelayMs
	for index := 1; index < attempt; index++ {
		delay *= 2
		if delay >= s.policy.MaxDelayMs {
			delay = s.policy.MaxDelayMs
			break
		}
	}
	if delay > s.policy.MaxDelayMs {
		delay = s.policy.MaxDelayMs
	}
	nextRetry := float64(time.Now().UnixMilli()) + delay
	action := "connection failed; retrying"
	if connectedAt != nil {
		action = "connection lost; reconnecting"
	}
	s.ctx.Logger().Warn(fmt.Sprintf("%s: %s in %dms (attempt %d/%d)", s.label, action, int(delay), attempt, s.policy.MaxAttempts), nil)
	s.status.Update(McpConnectionStatus{State: StateReconnecting, Attempt: attempt, MaxAttempts: s.policy.MaxAttempts,
		NextRetryAt: nextRetry, LastError: message})
	generationID := s.timerGen
	s.timer = time.AfterFunc(durationFromMs(delay), func() {
		s.mu.Lock()
		if s.timerGen != generationID || s.disposed {
			s.mu.Unlock()
			return
		}
		s.timer = nil
		s.mu.Unlock()
		if expired != nil {
			s.closeRecord(expired, NewMcpLocalError(SessionExpired, CodeConnectionClosed, nil))
		}
		s.connectGeneration(attempt)
	})
	s.mu.Unlock()
}

// resolveBinding resolves the transport templates and the OAuth grant.
func (s *supervisor) resolveBinding(record *generationRecord) (Config, error) {
	return RunValue(record.wire, func(ctx context.Context) (Config, error) {
		return s.binding.Resolve(ctx)
	}, nil)
}

func (s *supervisor) diagnostic(err error, operation string) string {
	return s.binding.Diagnostic(err, operation)
}

// syncTools rebuilds the generation's tool registrations.
func (s *supervisor) syncTools(record *generationRecord, instructions *string) error {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	s.mu.Lock()
	current := s.current == record
	previous := s.disposers
	s.mu.Unlock()
	if !current {
		return nil
	}
	recovery := &McpCallRecovery{
		Refusal: func(err error) *McpSessionRefusal {
			s.mu.Lock()
			expired := record.expired
			s.mu.Unlock()
			if !expired || !SessionRejected(err) {
				return nil
			}
			return NewMcpSessionRefusal(func(ctx context.Context) (map[string]McpToolSend, error) {
				select {
				case sends := <-s.replacementCh:
					return sends, nil
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			})
		},
		Publish: func(sends map[string]McpToolSend) {
			s.mu.Lock()
			s.sends = sends
			s.mu.Unlock()
		},
	}
	options := ToolBridgeOptions{
		ServerName:        s.config.ServerName,
		ToolCallTimeoutMs: s.config.ToolCallTimeoutMs,
		Signal:            record.wire.Ctx,
		Registrar:         s.status,
		Recovery:          recovery,
		Loader:            s.loader,
	}
	if s.binding.Redacting() {
		options.Redact = s.binding.Redact
	}
	var disposers ToolDisposers
	err := record.wire.Run(func(ctx context.Context) error {
		result, err := SyncTools(ctx, record.wire.Client, s.ctx, options, previous, func() bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.current == record
		})
		if err == nil {
			disposers = result
		}
		return err
	}, nil)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if s.current != record {
		s.mu.Unlock()
		for _, dispose := range disposers {
			dispose()
		}
		return nil
	}
	s.disposers = disposers
	sends := s.sends
	s.mu.Unlock()
	// A call refused for the expired session waits for exactly this publication.
	if sends != nil {
		select {
		case s.replacementCh <- sends:
		default:
		}
	}
	return nil
}

// refreshTools re-syncs after a `notifications/tools/list_changed`.
func (s *supervisor) refreshTools() {
	s.mu.Lock()
	record := s.current
	if record == nil || record.connectedAt == nil || s.disposed {
		s.mu.Unlock()
		return
	}
	connectedAt := *record.connectedAt
	s.mu.Unlock()
	s.ctx.Logger().Info(s.label+": tool list changed, re-syncing", nil)
	instructions := s.currentInstructions()
	if err := s.syncTools(record, &instructions); err != nil {
		if IsMcpToolRegistrationError(err) {
			s.lost(record, s.diagnostic(err, "tool synchronization"))
			return
		}
		s.ctx.Logger().Error(s.label+": tool re-sync failed: "+s.diagnostic(err, "tool synchronization"), nil)
		return
	}
	s.mu.Lock()
	if s.current != record || s.disposed {
		s.mu.Unlock()
		return
	}
	toolCount := len(s.disposers)
	if s.loader != nil {
		toolCount = s.loader.Size()
	}
	s.mu.Unlock()
	s.status.Update(McpConnectionStatus{State: StateConnected, ToolCount: toolCount, ConnectedAt: float64(connectedAt.UnixMilli())})
}

// resourceRequest runs one resource operation through the current generation.
func (s *supervisor) resourceRequest(ctx context.Context, request ResourceRequest, exec *resourceExec) (any, error) {
	s.mu.Lock()
	record := s.current
	if record == nil || record.connectedAt == nil {
		s.mu.Unlock()
		return nil, NewMcpToolError(s.label+": server is disconnected", CodeServerUnavailable, nil)
	}
	redact := s.binding.Redacting()
	s.mu.Unlock()
	operation := func(opCtx context.Context) (any, error) {
		callCtx, cancel := context.WithTimeout(opCtx, durationFromMs(s.config.ToolCallTimeoutMs))
		defer cancel()
		client := record.wire.Client
		capabilities := client.ServerCapabilities()
		switch request.Method {
		case ResourceList:
			if capabilities.Resources == nil {
				return map[string]any{"resources": []any{}}, nil
			}
			return client.ListResources(callCtx, request.Cursor)
		case ResourceTemplatesList:
			if capabilities.Resources == nil {
				return map[string]any{"resourceTemplates": []any{}}, nil
			}
			return client.ListResourceTemplates(callCtx, request.Cursor)
		case ResourceRead:
			return client.ReadResource(callCtx, request.URI)
		}
		return nil, NewMcpToolError("MCP "+request.Method+" is not supported", CodeRequestFailed, nil)
	}
	value, err := RunValue(record.wire, operation, nil)
	if err != nil {
		var redactFn func(string) string
		if redact {
			redactFn = s.binding.Redact
		}
		return nil, McpRequestError(err, request.Method, redactFn)
	}
	return value, nil
}

// dispose stops reconnection, cancels owned work, and unregisters tools.
func (s *supervisor) dispose() error {
	s.mu.Lock()
	if s.disposed {
		s.mu.Unlock()
		return nil
	}
	s.disposed = true
	record := s.current
	s.current = nil
	s.mu.Unlock()
	s.resolveReady(ConnectionOutcome{Err: errors.New("MCP client disposed")})
	s.stopLifetime()
	s.stopTimer()
	if record != nil {
		s.closeRecord(record, nil)
	}
	s.clearTools()
	s.mu.Lock()
	result := s.status.Closure()
	if s.closureFailure != nil {
		result = *s.closureFailure
	}
	s.mu.Unlock()
	s.status.RecordClosure(result)
	s.status.Update(McpConnectionStatus{State: StateClosed, Result: &result})
	if !result.CloseConfirmed || result.CleanupError != "" {
		s.ctx.Logger().Error(s.label+": cleanup incomplete", nil)
	}
	return nil
}

// trimTrailingSpace removes trailing whitespace (JS trimEnd).
func trimTrailingSpace(value string) string {
	for len(value) > 0 {
		last := value[len(value)-1]
		if last == ' ' || last == '\t' || last == '\n' || last == '\r' {
			value = value[:len(value)-1]
			continue
		}
		break
	}
	return value
}
