// Port of DSH packages/acp/acp/src/session.ts.
//
// One standard ACP session's Agent, configuration, prompt, update, and teardown
// lifecycle.

package acp

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/fs/fs"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	subagent "github.com/zeokeel/zeokeel/packages/subagent/subagent"
)

// AcpSessionBuildOptions are the inputs shared by fresh and resumed ACP session
// construction.
type AcpSessionBuildOptions struct {
	// Cwd is the workspace requested by the client.
	Cwd string
	// McpServers are the standard MCP server declarations to mount.
	McpServers []MCPServer
	// AgentOptions is the configured provider/model route.
	AgentOptions *coreagent.AgentOptions
	// Signal cancels construction.
	Signal context.Context
	// Notify delivers one ordered protocol update.
	Notify func(update SessionNotification) error
}

// CreateAcpSessionOptions are the fresh-session inputs.
type CreateAcpSessionOptions struct {
	AcpSessionBuildOptions
	// SessionID is the fresh session identity.
	SessionID session.SessionID
}

// ResumeAcpSessionOptions are the persisted-session inputs.
type ResumeAcpSessionOptions struct {
	AcpSessionBuildOptions
	// SessionID is the persisted identity to continue.
	SessionID session.SessionID
}

// SessionNotification is one ACP `session/update` notification.
type SessionNotification struct {
	SessionID string        `json:"sessionId"`
	Update    SessionUpdate `json:"update"`
}

// inflightPrompt is the single prompt admitted on one ACP session at a time.
type inflightPrompt struct {
	result  chan promptOutcome
	settled bool

	messageID     string
	messageQueued bool
	turn          int
	hasTurn       bool
	endReason     *session.TurnEndReason
	agentError    error
	outputError   error

	admission         context.Context
	cancelAdmission   context.CancelCauseFunc
	admissionDone     chan struct{}
	finishAdmission   sync.Once
	cancellationDone  chan struct{}
	resolveOnce       sync.Once
	cancelStartedIdle bool
	settlementStarted bool
}

// AcpSession is the per-session ACP module. It owns the unpublished Agent
// composition, model configuration view, one-prompt admission slot, ordered
// standard updates, and memoized quiescent teardown.
type AcpSession struct {
	ctx      cordis.Context
	agent    coreagent.Agent
	notify   func(update SessionNotification) error
	model    *AcpModelControl
	handle   *coreagent.AgentHandle
	output   *outputQueue
	mu       sync.Mutex
	inflight *inflightPrompt
	closing  chan struct{}
	closeErr error
}

// NewAcpSessionFromHandle wraps a created or resumed agent handle.
func NewAcpSessionFromHandle(
	ctx cordis.Context,
	handle *coreagent.AgentHandle,
	notify func(update SessionNotification) error,
) (*AcpSession, error) {
	runtime, ok := cordis.Get(ctx, llm.Key)
	if !ok || runtime == nil {
		return nil, errors.New("ACP session requires the llm service")
	}
	return &AcpSession{
		ctx:    ctx,
		agent:  handle.Agent,
		handle: handle,
		notify: notify,
		model:  NewAcpModelControl(runtime, handle.Agent.Model()),
		output: newOutputQueue(),
	}, nil
}

// CreateAcpSession composes a fresh Agent and all requested MCP clients before
// publication.
func CreateAcpSession(ctx cordis.Context, options CreateAcpSessionOptions) (*AcpSession, error) {
	registry, ok := cordis.Get(ctx, coreagent.Key)
	if !ok || registry == nil {
		return nil, errors.New("ACP session requires the agents service")
	}
	// The header records the canonical spelling of the workspace; see
	// SessionHeader.cwd.
	cwd := options.Cwd
	if filesystem, ok := cordis.Get(ctx, fs.Key); ok && filesystem != nil {
		if target, err := filesystem.Resolve(options.Signal, cwd, fs.ResolveOptions{}); err == nil {
			cwd = filesystem.ProcessPath(target)
		}
	}
	handle, err := registry.Create(ctx, coreagent.CreateAgentOptions{
		SessionID:    options.SessionID,
		Meta:         &coreagent.CreateAgentMeta{Cwd: cwd},
		AgentOptions: options.AgentOptions,
		Signal:       options.Signal,
		Setup:        composeAgent(options.AcpSessionBuildOptions),
	})
	if err != nil {
		return nil, err
	}
	return NewAcpSessionFromHandle(ctx, handle, options.Notify)
}

// ResumeAcpSession restores a persisted Agent and composes the request's fresh
// MCP connections.
func ResumeAcpSession(ctx cordis.Context, options ResumeAcpSessionOptions) (*AcpSession, error) {
	registry, ok := cordis.Get(ctx, coreagent.Key)
	if !ok || registry == nil {
		return nil, errors.New("ACP session requires the agents service")
	}
	handle, err := registry.Resume(ctx, coreagent.ResumeAgentOptions{
		ResumeSessionID: options.SessionID,
		AgentOptions:    options.AgentOptions,
		Signal:          options.Signal,
		Setup:           composeAgent(options.AcpSessionBuildOptions),
	})
	if err != nil {
		return nil, err
	}
	return NewAcpSessionFromHandle(ctx, handle, options.Notify)
}

// composeAgent installs switch notices and mounts the requested MCP clients in
// the unpublished Agent scope.
func composeAgent(options AcpSessionBuildOptions) coreagent.AgentSetup {
	return func(agentCtx cordis.Context, agent coreagent.Agent) (coreagent.AgentSetupCommit, error) {
		if _, err := coreagent.InstallModelSelection(agentCtx); err != nil {
			return nil, err
		}
		if err := MountACPMCPServers(agentCtx, options.McpServers, options.Cwd); err != nil {
			return nil, err
		}
		return nil, nil
	}
}

// Agent is the exact top-level Agent owned by this ACP session.
func (s *AcpSession) Agent() coreagent.Agent { return s.agent }

// Owns reports whether this module owns an exact Agent reference.
func (s *AcpSession) Owns(candidate coreagent.Agent) bool { return s.agent == candidate }

// OwnsSession reports whether this module owns an exact Session reference.
func (s *AcpSession) OwnsSession(candidate *session.Session) bool {
	return s.agent.Session() == candidate
}

// ConfigOptions returns the complete standard model configuration state.
func (s *AcpSession) ConfigOptions(signal context.Context) ([]SessionConfigOption, error) {
	if err := s.assertActive(); err != nil {
		return nil, err
	}
	return s.model.Options(signal)
}

// SetConfig applies one standard configuration option from the next model step.
func (s *AcpSession) SetConfig(configID string, value any, signal context.Context) ([]SessionConfigOption, error) {
	if err := s.assertActive(); err != nil {
		return nil, err
	}
	return s.model.Set(configID, value, signal)
}

// TopologyChanged resolves topology state off-chain, then serializes its
// notification without blocking execution updates.
func (s *AcpSession) TopologyChanged() {
	if s.isClosing() {
		return
	}
	go func() {
		options, err := s.model.Options(context.Background())
		if err != nil {
			s.warnFailure("acp: config-option update failed: ", err)
			return
		}
		if s.isClosing() {
			return
		}
		s.output.push(func() error {
			return s.notify(SessionNotification{
				SessionID: string(s.agent.Session().ID()),
				Update: SessionUpdate{
					SessionUpdate: UpdateConfigOption, ConfigOptions: options,
				},
			})
		})
	}()
}

// Prompt admits one prompt and settles after the root, descendants, and updates
// finish.
func (s *AcpSession) Prompt(params PromptRequest, imageEnabled bool, requestSignal context.Context) (PromptResponse, error) {
	if err := s.assertActive(); err != nil {
		return PromptResponse{}, err
	}
	s.mu.Lock()
	if s.inflight != nil {
		s.mu.Unlock()
		return PromptResponse{}, invalidParams("a prompt is already in flight for this session")
	}
	admission, cancelAdmission := context.WithCancelCause(context.Background())
	inflight := &inflightPrompt{
		result:           make(chan promptOutcome, 1),
		admission:        admission,
		cancelAdmission:  cancelAdmission,
		admissionDone:    make(chan struct{}),
		cancellationDone: make(chan struct{}),
	}
	s.inflight = inflight
	s.mu.Unlock()

	if requestSignal == nil {
		requestSignal = context.Background()
	}
	stopAbort := context.AfterFunc(requestSignal, func() {
		// The request signal belongs to this prompt only: a late abort must never
		// cancel a prompt that started after this one settled.
		s.cancelPromptOf(inflight, "ACP prompt request cancelled")
	})
	defer stopAbort()
	// AfterFunc fires asynchronously, so an already-aborted request must cancel
	// here before admission can queue content the caller no longer wants.
	if requestSignal.Err() != nil {
		s.cancelPromptOf(inflight, "ACP prompt request cancelled")
	}

	var admissionFailure error
	promptSelection := s.agent.Model().Current()
	func() {
		defer inflight.finishAdmission.Do(func() { close(inflight.admissionDone) })
		if !s.agentLive() {
			admissionFailure = internalError("prompt was not queued: the agent was disposed outside the bridge")
			return
		}
		content, err := AdmitACPPrompt(s.ctx, promptSelection, params.Prompt, imageEnabled, inflight.admission)
		if err != nil {
			admissionFailure = err
			return
		}
		if cause := context.Cause(inflight.admission); cause != nil {
			admissionFailure = cause
			return
		}
		if !s.agentLive() {
			admissionFailure = internalError("prompt was not queued: the agent was disposed outside the bridge")
			return
		}
		message := llm.CreateUserMessage(content, llm.MessageSource{Kind: llm.SourceUser})
		inflight.messageID = string(message.ID)
		inflight.messageQueued = true
		if err := s.agent.Followup(message); err != nil {
			inflight.messageQueued = false
			admissionFailure = err
		}
	}()

	if context.Cause(inflight.admission) != nil {
		s.settleAfterQuiescence(inflight)
		return promptSettlement(<-inflight.result)
	}
	if admissionFailure != nil {
		s.mu.Lock()
		s.inflight = nil
		s.mu.Unlock()
		if contentError, ok := asContentError(admissionFailure); ok {
			if contentError.Kind == ContentInvalid {
				return PromptResponse{}, invalidParams(contentError.Message)
			}
			return PromptResponse{}, internalError(contentError.Message)
		}
		return PromptResponse{}, internalError("prompt was not queued: " + admissionFailure.Error())
	}
	s.settleAfterQuiescence(inflight)
	return promptSettlement(<-inflight.result)
}

// promptOutcome is one prompt settlement: a stop reason or a wire failure.
type promptOutcome struct {
	reason StopReason
	err    error
}

// promptSettlement renders one settlement as a PromptResponse.
func promptSettlement(outcome promptOutcome) (PromptResponse, error) {
	if outcome.err != nil {
		return PromptResponse{}, outcome.err
	}
	return PromptResponse{StopReason: outcome.reason}, nil
}

// Cancel cancels the active prompt, or autonomous work when no ACP prompt
// exists.
func (s *AcpSession) Cancel() {
	s.mu.Lock()
	hasInflight := s.inflight != nil
	s.mu.Unlock()
	s.cancelPrompt("ACP prompt cancelled")
	if !hasInflight {
		_ = s.agent.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
	}
}

// OnSessionEvent processes one durable event and enqueues its standard ACP
// projections.
func (s *AcpSession) OnSessionEvent(current *session.Session, event session.SessionEvent) {
	s.mu.Lock()
	inflight := s.inflight
	if event.Type == "turn/start" && inflight != nil && inflight.hasTurn {
		var data session.TurnStartData
		if event.DecodeData(&data) == nil {
			inflight.turn = data.Turn
			inflight.endReason = nil
		}
	}
	s.mu.Unlock()
	switch event.Type {
	case session.EventAssistantMessage:
		var data session.AssistantMessageData
		_ = event.DecodeData(&data)
		s.mu.Lock()
		var owner *inflightPrompt
		if inflight != nil && inflight.hasTurn && inflight.turn == data.Turn {
			owner = inflight
		}
		s.mu.Unlock()
		s.output.push(func() error {
			updates, err := AssistantUpdates(s.ctx, current, event)
			if err != nil {
				s.warnFailure("acp: assistant output conversion failed: ", err)
				if owner != nil {
					s.mu.Lock()
					if owner.outputError == nil {
						owner.outputError = err
					}
					s.mu.Unlock()
				}
				return err
			}
			for _, update := range updates {
				if err := s.notify(SessionNotification{
					SessionID: string(s.agent.Session().ID()), Update: update,
				}); err != nil {
					return err
				}
			}
			return nil
		})
	case "tool/call":
		s.output.push(func() error {
			update, err := ToolCallUpdate(event)
			if err != nil {
				s.warnFailure("acp: tool-call update delivery failed: ", err)
				return err
			}
			return s.notify(SessionNotification{SessionID: string(s.agent.Session().ID()), Update: update})
		})
	case "tool/result":
		s.output.push(func() error {
			update, err := ToolResultUpdate(s.ctx, event)
			if err != nil {
				s.warnFailure("acp: tool-result update delivery failed: ", err)
				return err
			}
			return s.notify(SessionNotification{SessionID: string(s.agent.Session().ID()), Update: update})
		})
	}
	s.mu.Lock()
	if inflight != nil && event.Type == "turn/end" && inflight.hasTurn {
		var data session.TurnEndData
		if event.DecodeData(&data) == nil && inflight.turn == data.Turn {
			reason := data.Reason
			inflight.endReason = &reason
			inflight.agentError = nil
		}
	}
	s.mu.Unlock()
}

// OnInboxClaimed correlates an accepted user message with its Agent turn.
func (s *AcpSession) OnInboxClaimed(message llm.Message, turn int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inflight != nil && s.inflight.messageID == string(message.ID) {
		s.inflight.turn = turn
		s.inflight.hasTurn = true
	}
}

// OnAgentError correlates an Agent interval failure with the active ACP prompt.
func (s *AcpSession) OnAgentError(err error) {
	s.mu.Lock()
	inflight := s.inflight
	if inflight == nil || !inflight.messageQueued {
		s.mu.Unlock()
		return
	}
	// A later committed turn/end supersedes this live failure.
	inflight.agentError = errors.New(err.Error())
	s.mu.Unlock()
	s.settleAfterQuiescence(inflight)
}

// OnAgentStatus completes cancelled activity without following a later root
// driver.
func (s *AcpSession) OnAgentStatus(status coreagent.AgentStatus) {
	s.mu.Lock()
	inflight := s.inflight
	if inflight == nil || !inflight.messageQueued || context.Cause(inflight.admission) == nil {
		s.mu.Unlock()
		return
	}
	// Maintenance remains publicly idle; its next running transition belongs to
	// work released after the maintenance task finished.
	if status == coreagent.StatusIdle || inflight.cancelStartedIdle {
		s.mu.Unlock()
		s.resolveCancellation(inflight)
		return
	}
	s.mu.Unlock()
}

// DrainUpdates awaits every update queued before this call.
func (s *AcpSession) DrainUpdates() { s.output.wait() }

// Close cancels, drains, flushes, and disposes this session once.
func (s *AcpSession) Close(detail string) error {
	s.mu.Lock()
	if s.closing != nil {
		done := s.closing
		s.mu.Unlock()
		<-done
		s.mu.Lock()
		err := s.closeErr
		s.mu.Unlock()
		return err
	}
	done := make(chan struct{})
	s.closing = done
	s.mu.Unlock()

	failures := []error{}
	inflight := s.inflight
	s.cancelPrompt(detail)
	if inflight == nil || !inflight.messageQueued {
		_ = s.agent.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
	}
	if inflight != nil {
		<-inflight.admissionDone
	}
	if err := s.agent.WhenIdle(context.Background()); err != nil {
		failures = append(failures, fmt.Errorf("ACP session activity drain failed: %w", err))
	}
	s.output.wait()
	if subagents, ok := cordis.Get(s.ctx, subagent.Key); ok && subagents != nil {
		if err := subagents.DrainDescendants([]coreagent.Agent{s.agent}); err != nil {
			failures = append(failures, fmt.Errorf("subagent teardown failed: %w", err))
		}
	}
	if persistence, ok := cordis.Get(s.ctx, sessionpersistence.Key); ok && persistence != nil {
		if err := persistence.Flush(context.Background()); err != nil {
			failures = append(failures, fmt.Errorf("ACP session persistence flush failed: %w", err))
		}
	}
	if s.handle != nil && s.handle.Dispose != nil {
		if err := s.handle.Dispose(); err != nil {
			failures = append(failures, err)
		}
	}
	var err error
	switch len(failures) {
	case 0:
	case 1:
		err = failures[0]
	default:
		err = errors.Join(failures...)
	}
	s.mu.Lock()
	s.closeErr = err
	s.mu.Unlock()
	close(done)
	return err
}

func (s *AcpSession) assertActive() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing != nil {
		return invalidParams("session is closing: " + string(s.agent.Session().ID()))
	}
	return nil
}

func (s *AcpSession) isClosing() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closing != nil
}

func (s *AcpSession) agentLive() bool {
	registry, ok := cordis.Get(s.ctx, coreagent.Key)
	if !ok || registry == nil {
		return false
	}
	live, found := registry.Get(s.agent.ID())
	return found && live == s.agent
}

func (s *AcpSession) cancelPrompt(detail string) {
	s.mu.Lock()
	inflight := s.inflight
	s.mu.Unlock()
	s.cancelPromptOf(inflight, detail)
}

// cancelPromptOf cancels one exact admitted prompt. It is a no-op once that
// prompt has settled, so a request signal that fires late cannot touch the next
// prompt.
func (s *AcpSession) cancelPromptOf(inflight *inflightPrompt, detail string) {
	if inflight == nil {
		return
	}
	s.mu.Lock()
	if s.inflight != inflight {
		s.mu.Unlock()
		return
	}
	firstCancellation := context.Cause(inflight.admission) == nil
	if firstCancellation {
		inflight.cancelStartedIdle = s.agent.Status() == coreagent.StatusIdle
	}
	s.mu.Unlock()
	inflight.cancelAdmission(errors.New(detail))
	s.settleAfterQuiescence(inflight)
	if !inflight.messageQueued {
		s.resolveCancellation(inflight)
		return
	}
	_ = s.agent.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
	if firstCancellation {
		go func() {
			if err := s.agent.WhenIdle(context.Background()); err == nil {
				s.resolveCancellation(inflight)
			}
		}()
	}
}

// resolveCancellation closes the cancellation-done channel once.
func (s *AcpSession) resolveCancellation(inflight *inflightPrompt) {
	// The synchronous already-aborted path and the request signal's AfterFunc
	// can both get here at once; a select-then-close would race.
	inflight.resolveOnce.Do(func() { close(inflight.cancellationDone) })
}

func (s *AcpSession) settleAfterQuiescence(inflight *inflightPrompt) {
	s.mu.Lock()
	if inflight.settlementStarted {
		s.mu.Unlock()
		return
	}
	inflight.settlementStarted = true
	s.mu.Unlock()
	go func() {
		<-inflight.admissionDone
		if inflight.messageQueued {
			subagents, _ := cordis.Get(s.ctx, subagent.Key)
			for {
				if context.Cause(inflight.admission) != nil {
					break
				}
				_ = s.agent.WhenIdle(context.Background())
				if context.Cause(inflight.admission) != nil {
					break
				}
				idleSeq := s.agent.Session().Seq()
				children := false
				if subagents != nil {
					children, _ = subagents.WaitForTreeWork(s.agent)
				}
				if context.Cause(inflight.admission) != nil {
					break
				}
				if children || s.agent.Status() != coreagent.StatusIdle || s.agent.Session().Seq() != idleSeq {
					continue
				}
				s.output.wait()
				if context.Cause(inflight.admission) == nil &&
					s.agent.Status() == coreagent.StatusIdle && s.agent.Session().Seq() == idleSeq {
					break
				}
			}
			if context.Cause(inflight.admission) != nil {
				<-inflight.cancellationDone
			}
		}
		s.mu.Lock()
		if s.inflight != inflight {
			s.mu.Unlock()
			return
		}
		s.inflight = nil
		s.mu.Unlock()
		if context.Cause(inflight.admission) != nil {
			inflight.result <- promptOutcome{reason: StopCancelled}
			return
		}
		if inflight.outputError != nil {
			inflight.result <- promptOutcome{err: internalError("assistant output delivery failed: " + inflight.outputError.Error())}
			return
		}
		if inflight.agentError != nil {
			inflight.result <- promptOutcome{err: internalError("turn failed: " + inflight.agentError.Error())}
			return
		}
		end := inflight.endReason
		if end == nil {
			inflight.result <- promptOutcome{reason: StopCancelled}
			return
		}
		if end.Kind == "error" {
			detail := "turn failed"
			if end.Error != nil {
				detail = "turn failed: " + end.Error.Message
			}
			inflight.result <- promptOutcome{err: internalError(detail)}
			return
		}
		inflight.result <- promptOutcome{reason: TurnEndToStopReason(*end)}
	}()
}

// warn logs one bridge-level failure the way DSH's `ctx.logger.warn` does.
func (s *AcpSession) warn(message string) {
	if logger := s.ctx.Logger(); logger != nil {
		logger.Warn(message, nil)
	}
}

// warnFailure logs one contained failure with DSH's `errorChain` rendering.
func (s *AcpSession) warnFailure(prefix string, err error) {
	s.warn(prefix + llm.ErrorChain(err))
}

// outputQueue serializes ordered protocol deliveries.
type outputQueue struct {
	mu   sync.Mutex
	cond *sync.Cond
	tail int
	done int
}

func newOutputQueue() *outputQueue {
	queue := &outputQueue{}
	queue.cond = sync.NewCond(&queue.mu)
	return queue
}

// push runs delivery after every earlier one, containing transport-only failure
// in the caller.
func (q *outputQueue) push(deliver func() error) {
	q.mu.Lock()
	slot := q.tail
	q.tail++
	q.mu.Unlock()
	go func() {
		for {
			q.mu.Lock()
			if q.done == slot {
				q.mu.Unlock()
				break
			}
			q.cond.Wait()
			q.mu.Unlock()
		}
		defer func() {
			q.mu.Lock()
			q.done++
			q.cond.Broadcast()
			q.mu.Unlock()
		}()
		_ = deliver()
	}()
}

// wait blocks until every queued delivery finished.
func (q *outputQueue) wait() {
	q.mu.Lock()
	for q.done < q.tail {
		q.cond.Wait()
	}
	q.mu.Unlock()
}

// PromptRequest is one ACP `session/prompt` request.
type PromptRequest struct {
	SessionID string            `json:"sessionId"`
	Prompt    []ACPContentBlock `json:"prompt"`
	Meta      jsonRaw           `json:"_meta,omitempty"`
}

// PromptResponse is the ACP prompt response.
type PromptResponse struct {
	StopReason StopReason `json:"stopReason"`
}

// jsonRaw is an opaque JSON member.
type jsonRaw = any

// invalidParams is the standard insufficient-parameter wire error.
func invalidParams(detail string) error {
	return &requestError{Code: codeInvalidParams, Message: detail}
}

// internalError is the standard internal-failure wire error.
func internalError(detail string) error {
	return &requestError{Code: codeInternalError, Message: detail}
}

// requestError is one JSON-RPC error with ACP's code mapping.
type requestError struct {
	Code    int
	Message string
}

// Error implements error.
func (e *requestError) Error() string { return e.Message }

// sameDirectory compares existing directories by physical identity and missing
// paths lexically.
func sameDirectory(left, right string) bool {
	if left == "" {
		return false
	}
	realLeft, errLeft := filepath.EvalSymlinks(left)
	realRight, errRight := filepath.EvalSymlinks(right)
	if errLeft == nil && errRight == nil {
		return realLeft == realRight
	}
	absoluteLeft, errLeft := filepath.Abs(left)
	absoluteRight, errRight := filepath.Abs(right)
	if errLeft != nil || errRight != nil {
		return false
	}
	return absoluteLeft == absoluteRight
}
