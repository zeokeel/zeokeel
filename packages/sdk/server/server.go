// Port of DSH packages/sdk/server/src/server.ts.
//
// JSON-RPC methods and notifications for out-of-process harness SDKs. The
// surrounding context owns plugins, persistence, and configured adapters.

package sdkserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	deepseekauth "github.com/zeokeel/zeokeel/packages/account/deepseek-auth"
	attachment "github.com/zeokeel/zeokeel/packages/attachment/attachment"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/fs/fs"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	permissionpresets "github.com/zeokeel/zeokeel/packages/interaction/permission-presets"
	userapproval "github.com/zeokeel/zeokeel/packages/interaction/user-approval"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	llmdeepseek "github.com/zeokeel/zeokeel/packages/llm/llm-deepseek-api-key"
	mcpmanager "github.com/zeokeel/zeokeel/packages/mcp/mcp-manager"
	"github.com/zeokeel/zeokeel/packages/schedule/schedule"
	"github.com/zeokeel/zeokeel/packages/sdk/protocol"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	subagent "github.com/zeokeel/zeokeel/packages/subagent/subagent"
)

// sessionRecord is one SDK-owned Agent plus the live facts the server reports.
type sessionRecord struct {
	handle *coreagent.AgentHandle
	// failure is the latest live failure not superseded by a subsequently
	// committed terminal.
	failure *failureRecord
	// disposal is when the registry dropped this Agent while the server still
	// held its handle, and the first plugin unloading at that time.
	disposal *disposalRecord
}

type failureRecord struct {
	err      error
	atOffset session.SessionLogOffset
}

type disposalRecord struct {
	at     time.Time
	origin string
}

// Options are the deployment-specific status mapping for SDK turn and subagent
// outcomes (DSH HarnessSdkJsonRpcServerOptions).
type Options struct {
	// MaxTokensAsSuccess reports max-token termination as an accepted result
	// instead of an infrastructure error.
	MaxTokensAsSuccess bool
	// Runtime is the runtime state a liveness failure reports; nil makes the
	// failure state no claim about the runtime.
	Runtime RuntimeObservation
	// StartupWaitMs is the longest `initialize` wait, in milliseconds, for
	// startup work that finishes after Loader settlement; 0 skips it.
	StartupWaitMs int
}

// Server is the SDK server over one booted harness context and transport peer.
// Construction subscribes to session, agent, and subagent lifecycle events until
// shutdown; reinitialization is unsupported.
type Server struct {
	ctx       cordis.Context
	transport protocol.Peer
	options   Options

	mu               sync.Mutex
	cwd              string
	provider         string
	model            string
	reasoningEffort  llm.ReasoningEffortID
	maxTokens        *int
	llmFiber         *cordis.Fiber
	authFiber        *cordis.Fiber
	sessions         map[string]*sessionRecord
	sessionCreations map[string]*sessionCreation
	commandTasks     map[*commandTask]struct{}
	queryActivities  map[*QueryActivity]struct{}
	// queryInvocations holds the Slot whose Current flag is true for each
	// Session with a native command executing (DSH's `AsyncLocalStorage`
	// answer to "is this activity the current async operation?").
	queryInvocations  map[string]*queryInvocationSlot
	disposers         []*cordis.Disposer
	shutdownTask      chan struct{}
	shutdownErr       error
	shuttingDown      bool
	unloading         map[*cordis.Fiber]bool
	unloadOrigin      string
	initialized       bool
	approvalRequests  bool
	scheduledSessions map[string]*sessionCreation
	goalLifetime      *cordis.Fiber
	userQuestions     userQuestionsBridge
	lifetime          context.Context
	cancelLifetime    context.CancelCauseFunc
	initOnce          sync.Once
	initDone          chan struct{}

	// Go-only test seams (see PARITY.md, deviation on injected faults). Each is
	// nil in production and stands in for a vitest spy on live internals: the
	// hooks run at the same point in the sequence the DSH spec patches.
	//
	// snapshotOpenHook runs inside the restore path immediately before the
	// persisted history is read (`vi.spyOn(ctx.sessionPersistence, 'open')`).
	snapshotOpenHook func(sessionID string) error
	// resumeAgentHook runs immediately before the agent registry resumes a
	// persisted Session (`vi.spyOn(ctx.agents, 'resume')`).
	resumeAgentHook func(sessionID string) error
	// waitForTreeWorkHook replaces the subagent runtime's descendant join
	// (`vi.spyOn(ctx.subagents, 'waitForTreeWork')`).
	waitForTreeWorkHook func(agent coreagent.Agent) (bool, error)
	// rootOfHook replaces the subagent runtime's ownership lookup
	// (`vi.spyOn(ctx.subagents, 'rootOf')`).
	rootOfHook func(runtime *subagent.Runtime, candidate coreagent.Agent) (coreagent.Agent, error)
	// reminderEnteredHook runs when the `schedule/resolve-agent` listener takes
	// a delivery, before it waits for initialization; it stands in for the
	// spec's ordering fact that the waterfall already entered the listener.
	reminderEnteredHook func(sessionID string)
	// commandExecuteHook replaces the command registry's execute call
	// (`vi.spyOn(ctx.commands, 'execute')`); nil runs the registered executor.
	commandExecuteHook func(signal context.Context, agent coreagent.Agent, line string, submitted []commands.CommandSubmitAttachment) (*commands.CommandExecution, error)
	// sessionCreateHook runs inside the creation window, after the Agent exists
	// and before its record is published; it gates the caller like the
	// `vi.spyOn(ctx.agents, 'create')` wrapper in commands.spec.ts. nil = no
	// gate.
	sessionCreateHook func(sessionID string)
}

// sessionCreation is one in-flight session open.
type sessionCreation struct {
	done   chan struct{}
	record *sessionRecord
	err    error
}

// commandTask is one in-flight native command invocation.
type commandTask struct {
	done      chan struct{}
	execution *commands.CommandExecution
	err       error
}

// NewServer builds the server and subscribes to the lifecycle events it
// reports. Handlers run until Shutdown.
func NewServer(ctx cordis.Context, transport protocol.Peer, options Options) (*Server, error) {
	server := &Server{
		ctx:               ctx,
		transport:         transport,
		options:           options,
		cwd:               processCwd(),
		provider:          "deepseek-official",
		model:             "deepseek-official",
		sessions:          map[string]*sessionRecord{},
		sessionCreations:  map[string]*sessionCreation{},
		commandTasks:      map[*commandTask]struct{}{},
		queryActivities:   map[*QueryActivity]struct{}{},
		queryInvocations:  map[string]*queryInvocationSlot{},
		unloading:         map[*cordis.Fiber]bool{},
		scheduledSessions: map[string]*sessionCreation{},
	}
	server.lifetime, server.cancelLifetime = context.WithCancelCause(context.Background())
	server.initDone = make(chan struct{})
	bridge, err := NewSdkUserQuestionBridge(ctx, transport, func(candidate coreagent.Agent) bool {
		server.mu.Lock()
		defer server.mu.Unlock()
		record := server.sessions[string(candidate.Session().ID())]
		return record != nil && record.handle.Agent == candidate
	})
	if err != nil {
		return nil, err
	}
	server.userQuestions = bridge

	// The goal service is optional: its unload ends goal observations.
	server.goalLifetime = subscribeOptionalGoalUnload(ctx, func() {
		server.mu.Lock()
		activities := make([]*QueryActivity, 0, len(server.queryActivities))
		for activity := range server.queryActivities {
			activities = append(activities, activity)
		}
		server.mu.Unlock()
		for _, activity := range activities {
			activity.GoalUnavailable()
		}
	})

	if err := server.subscribe(); err != nil {
		server.disposeSubscriptions()
		return nil, err
	}
	return server, nil
}

// subscribe installs the lifecycle listeners the protocol reports.
func (s *Server) subscribe() error {
	// approval/request: project an owned agent's approval to the SDK client.
	disposer, err := userapproval.OnRequest(s.ctx, func(c context.Context, request userapproval.ApprovalRequestEvent,
		next func() (userapproval.ApprovalOutcome, error)) (userapproval.ApprovalOutcome, error) {
		s.mu.Lock()
		enabled := s.approvalRequests
		s.mu.Unlock()
		if !enabled {
			return next()
		}
		owned, ownershipErr := s.ownsAgent(request.Agent)
		if ownershipErr != nil {
			// A failed ownership lookup that is not an explicit UNAUTHORIZED
			// refusal must fail closed here instead of falling through to
			// another answerer (DSH rethrows it out of the listener).
			return "", ownershipErr
		}
		if !owned {
			return next()
		}
		params := protocol.ApprovalRequestParams{
			SessionID: string(request.Agent.Session().ID()),
			ToolName:  request.ToolName,
		}
		if request.CallID != "" {
			callID := string(request.CallID)
			params.CallID = &callID
		}
		params.Reason = request.Reason
		signal, stopSignal := s.combinedSignal(request.Signal)
		defer stopSignal()
		raw, err := s.transport.Request(signal, protocol.MethodApprovalRequest, params)
		if err != nil {
			return "", err
		}
		var result protocol.ApprovalRequestResult
		if err := json.Unmarshal(raw, &result); err != nil || (result.Outcome != protocol.ApprovalAllowedOnce &&
			result.Outcome != protocol.ApprovalRejected && result.Outcome != protocol.ApprovalCancelled) {
			return "", errors.New(
				"approval/request response requires an allowed-once, rejected, or cancelled outcome")
		}
		return userapproval.ApprovalOutcome(result.Outcome), nil
	})
	if err != nil {
		return err
	}
	s.disposers = append(s.disposers, disposer)

	// session/event: forward every session-log event, and clear a stale
	// failure once a later turn ends.
	disposer, err = session.OnEvent(s.ctx, func(current *session.Session, event session.SessionEvent) {
		s.mu.Lock()
		record := s.sessions[string(current.ID())]
		if event.Type == session.EventTurnEnd && record != nil && record.handle.Agent.Session() == current &&
			record.failure != nil && session.SessionLogOffset(event.Seq) >= record.failure.atOffset {
			record.failure = nil
		}
		s.mu.Unlock()
		s.transport.Notify(protocol.NotificationSessionEvent, protocol.SessionEventNotification{
			SessionID: string(current.ID()),
			Event:     event,
		})
	})
	if err != nil {
		return err
	}
	s.disposers = append(s.disposers, disposer)

	// agent/error: remember the latest live failure of an owned agent.
	disposer, err = coreagent.OnError(s.ctx, func(payload coreagent.ErrorPayload) error {
		s.mu.Lock()
		record := s.sessions[string(payload.Agent.Session().ID())]
		if record == nil || record.handle.Agent != payload.Agent {
			s.mu.Unlock()
			return nil
		}
		record.failure = &failureRecord{err: payload.Error, atOffset: payload.Agent.Session().Seq()}
		s.mu.Unlock()
		return nil
	})
	if err != nil {
		return err
	}
	s.disposers = append(s.disposers, disposer)

	// agent/disposed: remember when the registry dropped an owned agent.
	disposer, err = coreagent.OnDisposed(s.ctx, func(payload coreagent.DisposedPayload) error {
		s.mu.Lock()
		record := s.sessions[string(payload.Agent.Session().ID())]
		if record != nil && record.handle.Agent == payload.Agent {
			record.disposal = &disposalRecord{at: time.Now(), origin: s.unloadOrigin}
		}
		s.mu.Unlock()
		return nil
	})
	if err != nil {
		return err
	}
	s.disposers = append(s.disposers, disposer)

	// internal/status: track fibers that are unloading, and the first one.
	disposer, err = s.ctx.OnInternalStatus(func(fiber *cordis.Fiber, previous cordis.FiberState) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if fiber.State() == cordis.Unloading {
			if len(s.unloading) == 0 {
				s.unloadOrigin = fiber.Name()
			}
			s.unloading[fiber] = true
		} else if previous == cordis.Unloading {
			delete(s.unloading, fiber)
			if len(s.unloading) == 0 {
				s.unloadOrigin = ""
			}
		}
	})
	if err != nil {
		return err
	}
	s.disposers = append(s.disposers, cordisDisposer(disposer))

	// agent/status: report the whole-agent lifecycle state.
	disposer, err = coreagent.OnStatus(s.ctx, func(payload coreagent.StatusPayload) error {
		s.transport.Notify(protocol.NotificationSessionStatus, protocol.SessionStatusNotification{
			SessionID: string(payload.Agent.Session().ID()),
			Status:    string(payload.Status),
		})
		return nil
	})
	if err != nil {
		return err
	}
	s.disposers = append(s.disposers, disposer)

	// session/created: announce in-runtime subagent children.
	disposer, err = session.OnCreated(s.ctx, func(created *session.Session) error {
		header := created.Header()
		if header.Origin != session.OriginSubagent || header.ParentSession == "" {
			return nil
		}
		s.transport.Notify(protocol.NotificationSubagentStarted, protocol.SubagentStartedNotification{
			ParentSessionID: string(header.ParentSession),
			ChildSessionID:  string(created.ID()),
		})
		return nil
	})
	if err != nil {
		return err
	}
	s.disposers = append(s.disposers, disposer)

	// subagent/end: report in-process child runs only.
	endDisposer, err := subscribeSubagentEnd(s.ctx, func(info subagent.RunEndInfo) {
		// This protocol reports only in-process child sessions. Matching ids or
		// parent lineage alone never establishes locality.
		if !info.Local {
			return
		}
		payload := protocol.SubagentFinishedNotification{
			Provider:        info.Provider,
			AgentID:         string(info.ID),
			ParentSessionID: string(info.ParentSessionID),
			ChildSessionID:  string(info.ID),
			Status:          successStatus(string(info.StopReason), s.options),
			StopReason:      info.StopReason,
		}
		if info.LastAssistantMessage != nil {
			payload.LastAssistantMessage = append([]llm.ContentBlock{}, info.LastAssistantMessage...)
		}
		s.transport.Notify(protocol.NotificationSubagentFinished, payload)
	})
	if err != nil {
		return err
	}
	s.disposers = append(s.disposers, endDisposer)

	// schedule/resolve-agent: a reminder delivery asks for the Session's live
	// Agent. Restore it on demand so a scheduled occurrence can wake a Session
	// this process never opened; the restored Session stays marked so a later
	// session/resume adopts it instead of opening a second Agent.
	disposer, err = s.ctx.OnWaterfallAsyncWithOptions(schedule.EvResolveAgent, cordis.EventOptions{},
		func(_ context.Context, args []cordis.Value, next *cordis.AsyncWaterfallNext) cordis.Value {
			if len(args) == 0 {
				return next.Next()
			}
			sessionID, ok := args[0].(string)
			if !ok {
				return next.Next()
			}
			agent, resolveErr := s.scheduledAgent(sessionID)
			if resolveErr != nil {
				return schedule.NewAgentResolution(nil, resolveErr)
			}
			if agent == nil {
				return next.Next()
			}
			return schedule.NewAgentResolution(agent, nil)
		})
	if err != nil {
		return err
	}
	s.disposers = append(s.disposers, cordisDisposer(disposer))
	return nil
}

// scheduledAgent resolves the live Agent for a reminder delivery, restoring the
// persisted Session when this process has not opened it. It mirrors DSH's
// `schedule/resolve-agent` listener: startup must settle first, a shutting-down
// server rejects the delivery, an in-flight open is shared, and a restoration
// failure leaves no scheduled mark behind.
func (s *Server) scheduledAgent(sessionID string) (coreagent.Agent, error) {
	if hook := s.reminderEnteredHook; hook != nil {
		hook(sessionID)
	}
	select {
	case <-s.initDone:
	case <-s.lifetime.Done():
	}
	if s.isShuttingDown() {
		return nil, errors.New("SDK server is shutting down")
	}
	s.mu.Lock()
	if record := s.sessions[sessionID]; record != nil {
		s.mu.Unlock()
		if err := s.assertLiveAgent(record, sessionID); err != nil {
			return nil, err
		}
		return record.handle.Agent, nil
	}
	if pending := s.sessionCreations[sessionID]; pending != nil {
		s.mu.Unlock()
		<-pending.done
		if pending.err != nil {
			return nil, pending.err
		}
		if pending.record == nil {
			return nil, fmt.Errorf("SDK session creation for %q produced no session", sessionID)
		}
		return pending.record.handle.Agent, nil
	}
	creation := &sessionCreation{done: make(chan struct{})}
	s.sessionCreations[sessionID] = creation
	s.scheduledSessions[sessionID] = creation
	s.mu.Unlock()

	record, err := s.createSession(sessionID, true, nil)
	s.mu.Lock()
	creation.record = record
	creation.err = err
	delete(s.sessionCreations, sessionID)
	if err != nil {
		delete(s.scheduledSessions, sessionID)
	}
	s.mu.Unlock()
	close(creation.done)
	if err != nil {
		return nil, err
	}
	if record == nil {
		return nil, fmt.Errorf("SDK session creation for %q produced no session", sessionID)
	}
	return record.handle.Agent, nil
}

// successStatus maps a stop reason to the deployment's SDK outcome.
func successStatus(reason string, options Options) string {
	if reason == string(subagent.StopCompleted) {
		return protocol.RunStatusOK
	}
	if reason == string(subagent.StopMaxTokens) && options.MaxTokensAsSuccess {
		return protocol.RunStatusOK
	}
	return protocol.RunStatusError
}

// Initialize validates and configures the SDK route, mounting the DeepSeek
// fallback only when unowned, then holds the answer for startup work for at most
// the configured StartupWaitMs.
func (s *Server) Initialize(params protocol.InitializeParams) (protocol.InitializeResult, error) {
	if params.ApprovalRequests != nil && !isBooleanParam(params.ApprovalRequests) {
		return protocol.InitializeResult{}, errors.New("initialize approvalRequests must be a boolean")
	}
	if params.ReasoningEffort != "" && strings.TrimSpace(string(params.ReasoningEffort)) == "" {
		return protocol.InitializeResult{}, errors.New("initialize reasoningEffort must be a non-empty string")
	}
	if params.MaxTokens != nil && *params.MaxTokens <= 0 {
		return protocol.InitializeResult{}, errors.New("initialize maxTokens must be a positive safe integer")
	}
	cwd, err := filepath.Abs(params.CWD)
	if err != nil {
		return protocol.InitializeResult{}, err
	}
	provider := params.Provider
	model := params.Model
	reasoningEffort := params.ReasoningEffort
	if !s.hasAdapterFor(provider) {
		if provider != "deepseek-official" {
			return protocol.InitializeResult{}, fmt.Errorf("no adapter registered for provider %q", provider)
		}
		// The route requires the DeepSeek authentication service; a composition
		// without one gets it with the fallback route.
		if _, ok := cordis.Get(s.ctx, deepseekauth.Key); !ok {
			fiber, err := s.ctx.Plugin(&deepseekauth.Plugin{}, nil)
			if err != nil {
				return protocol.InitializeResult{}, err
			}
			s.mu.Lock()
			s.authFiber = fiber
			s.mu.Unlock()
		}
		fiber, err := s.ctx.Plugin(&llmdeepseek.Plugin{}, nil)
		if err != nil {
			// Without the route nothing here uses the authentication service this
			// call mounted.
			s.mu.Lock()
			mounted := s.authFiber
			s.authFiber = nil
			s.mu.Unlock()
			if mounted != nil {
				_ = mounted.Dispose()
			}
			return protocol.InitializeResult{}, err
		}
		s.mu.Lock()
		s.llmFiber = fiber
		s.mu.Unlock()
	}
	// Adapter presence was read from this service above; a successful fallback
	// mount also requires it.
	runtime, ok := cordis.Get(s.ctx, llm.Key)
	if !ok || runtime == nil {
		return protocol.InitializeResult{}, errors.New("initialize requires the llm service")
	}
	callConfig := llm.LlmCallConfig{Provider: provider, Model: model}
	callConfig.ReasoningEffort = reasoningEffort
	callConfig.MaxTokens = params.MaxTokens
	if _, err := runtime.ResolveCallConfig(context.Background(), callConfig); err != nil {
		return protocol.InitializeResult{}, err
	}
	s.awaitStartup()
	s.mu.Lock()
	s.cwd = cwd
	s.provider = provider
	s.model = model
	s.reasoningEffort = reasoningEffort
	s.maxTokens = params.MaxTokens
	s.approvalRequests = params.ApprovalRequests != nil && *params.ApprovalRequests
	s.mu.Unlock()
	userQuestionsEnabled := params.Capabilities != nil && params.Capabilities.UserQuestions != nil &&
		*params.Capabilities.UserQuestions
	s.userQuestions.SetEnabled(userQuestionsEnabled)
	s.mu.Lock()
	s.initialized = true
	s.mu.Unlock()
	s.initializationDone()
	return protocol.NewInitializeResult(), nil
}

// mcpSettlementHook replaces the MCP manager lookup in awaitStartup; nil keeps
// the production manager.
var mcpSettlementHook struct {
	mu sync.Mutex
	fn func(timeoutMs int) ([]string, error)
}

// setMcpSettlement installs the awaitStartup seam and returns its disposer.
func setMcpSettlement(fn func(timeoutMs int) ([]string, error)) func() {
	mcpSettlementHook.mu.Lock()
	previous := mcpSettlementHook.fn
	mcpSettlementHook.fn = fn
	mcpSettlementHook.mu.Unlock()
	return func() {
		mcpSettlementHook.mu.Lock()
		mcpSettlementHook.fn = previous
		mcpSettlementHook.mu.Unlock()
	}
}

// currentMcpSettlement reads the installed seam.
func currentMcpSettlement() func(timeoutMs int) ([]string, error) {
	mcpSettlementHook.mu.Lock()
	defer mcpSettlementHook.mu.Unlock()
	return mcpSettlementHook.fn
}

// awaitStartup waits, for at most StartupWaitMs, for startup work that finishes
// after Loader settlement, so its results reach the first prompt: MCP manager
// servers in their first connection attempt. An exhausted budget warns about the
// work still pending and returns; that work keeps running.
func (s *Server) awaitStartup() {
	timeoutMs := s.options.StartupWaitMs
	if timeoutMs <= 0 {
		return
	}
	// Go-only test seam: DSH's spec provides a duck-typed `{whenSettled}`
	// service, which the concrete McpServerManager key cannot carry here.
	if hook := currentMcpSettlement(); hook != nil {
		pending, err := hook(timeoutMs)
		if err != nil || len(pending) == 0 {
			return
		}
		s.ctx.Logger().Warn(fmt.Sprintf(
			"sdk-jsonrpc-server: initialize continues after %d ms while MCP servers are still connecting: %s",
			timeoutMs, strings.Join(pending, ", ")), nil)
		return
	}
	manager, ok := cordis.Get(s.ctx, mcpmanager.Key)
	if !ok || manager == nil {
		return
	}
	signal, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()
	pending, err := manager.WhenSettled(signal)
	if err != nil {
		return
	}
	if len(pending) > 0 {
		s.ctx.Logger().Warn(fmt.Sprintf(
			"sdk-jsonrpc-server: initialize continues after %d ms while MCP servers are still connecting: %s",
			timeoutMs, strings.Join(pending, ", ")), nil)
	}
}

// Prompt queues one identified prompt without assigning later activity to it.
// The message records the explicit or sampled canonical zone; an unusable
// sampled zone records none.
func (s *Server) Prompt(params protocol.SessionPromptParams) (protocol.SessionPromptResult, error) {
	if !s.isInitialized() {
		return protocol.SessionPromptResult{}, errors.New("SDK server is not initialized")
	}
	clientTimeZone, err := promptTimeZone(params.TimeZone)
	if err != nil {
		return protocol.SessionPromptResult{}, err
	}
	record, err := s.getOrCreateSession(params.SessionID)
	if err != nil {
		return protocol.SessionPromptResult{}, err
	}
	if err := s.lifetimeErr(); err != nil {
		return protocol.SessionPromptResult{}, err
	}
	// An agent-loop-only reload disposes the loop's agents while this record
	// survives; a retained agent accepts followup() silently, so validate the
	// record against the live registry before delivery.
	if err := s.assertLiveAgent(record, params.SessionID); err != nil {
		return protocol.SessionPromptResult{}, err
	}
	content, err := s.durablePromptContent(params.ContentBlocks)
	if err != nil {
		return protocol.SessionPromptResult{}, err
	}
	if err := s.lifetimeErr(); err != nil {
		return protocol.SessionPromptResult{}, err
	}
	// Attachment admission crosses an async boundary where shutdown or an
	// agent-loop reload may detach the retained handle.
	if err := s.assertLiveAgent(record, params.SessionID); err != nil {
		return protocol.SessionPromptResult{}, err
	}
	message := llm.CreateUserMessage(content, userMessageSource(clientTimeZone))
	if err := record.handle.Agent.Followup(message); err != nil {
		return protocol.SessionPromptResult{}, err
	}
	return protocol.SessionPromptResult{MessageID: string(message.ID)}, nil
}

// userMessageSource builds the prompt's message source: DSH's `sdk-user` variant
// of the `user` source, carrying the canonical user time zone when one was
// reported or sampled. The variant's wire `kind` is `user`; the extra field keeps
// the object verbatim in MessageSource.Raw.
func userMessageSource(clientTimeZone string) llm.MessageSource {
	source := llm.MessageSource{Kind: llm.SourceUser}
	if clientTimeZone == "" {
		return source
	}
	if encoded, err := json.Marshal(struct {
		Kind           string `json:"kind"`
		ClientTimeZone string `json:"clientTimeZone"`
	}{llm.SourceUser, clientTimeZone}); err == nil {
		source.Raw = encoded
	}
	return source
}

// durablePromptContent admits inline encoded images and passes durable blocks
// through verbatim.
func (s *Server) durablePromptContent(blocks []protocol.SdkPromptContentBlock) ([]llm.ContentBlock, error) {
	images := make([]protocol.SdkEncodedImageBlock, 0, len(blocks))
	for _, block := range blocks {
		if block.Encoded != nil {
			images = append(images, *block.Encoded)
		}
	}
	if len(images) == 0 {
		out := make([]llm.ContentBlock, 0, len(blocks))
		for _, block := range blocks {
			out = append(out, block.Block)
		}
		return out, nil
	}
	store, ok := cordis.Get(s.ctx, attachment.Key)
	if !ok || store == nil {
		return nil, errors.New("SDK image prompt requires an attachment store")
	}
	inputs := make([]attachment.EncodedImageAttachment, 0, len(images))
	for _, image := range images {
		inputs = append(inputs, attachment.EncodedImageAttachment{
			Data:      image.Data,
			MediaType: attachment.ImageMediaType(image.MimeType),
			Name:      image.Name,
		})
	}
	refs, err := attachment.AdmitEncodedImages(store, inputs)
	if err != nil {
		return nil, err
	}
	next := 0
	out := make([]llm.ContentBlock, 0, len(blocks))
	for _, block := range blocks {
		if block.Encoded == nil {
			out = append(out, block.Block)
			continue
		}
		ref := refs[next]
		next++
		out = append(out, llm.ImageBlock(ref))
	}
	return out, nil
}

var timeZonePattern = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9_+\-]*)(/[A-Za-z0-9_+\-]+)*$`)

// promptTimeZone resolves the canonical zone recorded on one SDK prompt. An
// explicit zone must canonicalize; an omitted zone samples this process at call
// time.
func promptTimeZone(requested *string) (string, error) {
	if requested != nil {
		canonical := canonicalTimeZone(*requested)
		if canonical == "" {
			return "", fmt.Errorf("timeZone must be UTC or a valid IANA Area/Location name: %s",
				jsonString(*requested))
		}
		return canonical, nil
	}
	return canonicalTimeZone(time.Local.String()), nil
}

// canonicalTimeZone canonicalizes a client-reported zone the way DSH's
// canonicalClientTimeZone does: `UTC` or an IANA Area/Location name; anything
// else is undefined.
func canonicalTimeZone(value string) string {
	// DSH's canonicalClientTimeZone never trims: a padded name is not a zone.
	trimmed := value
	if trimmed == "" {
		return ""
	}
	if strings.EqualFold(trimmed, "UTC") || strings.EqualFold(trimmed, "Etc/UTC") {
		return "UTC"
	}
	if !timeZonePattern.MatchString(trimmed) || strings.Contains(trimmed, "..") {
		return ""
	}
	if _, err := time.LoadLocation(trimmed); err != nil {
		return ""
	}
	return trimmed
}

// queryInvocationSlot is one native command invocation's ownership token:
// Current is true from before `commands.Execute` until it returns (DSH's
// `AsyncLocalStorage` scope), and a newer invocation for the same Session
// clears it so a concurrent sibling cannot claim this one's input.
type queryInvocationSlot struct {
	current atomic.Bool
}

// owns reports whether this slot is still the Session's current invocation.
// It never takes the Server lock: session listeners call it holding the
// observer's lock.
func (slot *queryInvocationSlot) owns() bool { return slot.current.Load() }

// beginQueryInvocation makes slot's invocation the Session's current one and
// retires the previous one.
func (s *Server) beginQueryInvocation(sessionID string) *queryInvocationSlot {
	slot := &queryInvocationSlot{}
	// Mark the slot owned before it becomes visible, so no Session event
	// dispatched by this invocation can observe it as foreign.
	slot.current.Store(true)
	s.mu.Lock()
	previous := s.queryInvocations[sessionID]
	s.queryInvocations[sessionID] = slot
	s.mu.Unlock()
	if previous != nil {
		previous.current.Store(false)
	}
	return slot
}

// endQueryInvocation retires one invocation slot once its execute returns.
func (s *Server) endQueryInvocation(sessionID string, slot *queryInvocationSlot) {
	if slot == nil {
		return
	}
	slot.current.Store(false)
	s.mu.Lock()
	if s.queryInvocations[sessionID] == slot {
		delete(s.queryInvocations, sessionID)
	}
	s.mu.Unlock()
}

// Query dispatches text as a Desktop-style input; native commands own Session
// state changes. Only the prompt branch records the time zone; native commands do
// not, matching Desktop command input.
func (s *Server) Query(params protocol.SessionQueryParams) (protocol.SessionQueryResult, error) {
	if !s.isInitialized() {
		return protocol.SessionQueryResult{}, errors.New("SDK server is not initialized")
	}
	if s.isShuttingDown() {
		return protocol.SessionQueryResult{}, errors.New("SDK server is shutting down")
	}
	if params.TimeZone != nil {
		if _, err := promptTimeZone(params.TimeZone); err != nil {
			return protocol.SessionQueryResult{}, err
		}
	}
	textIndex := -1
	for index, block := range params.ContentBlocks {
		if block.Encoded == nil && block.Block.Type == llm.BlockText {
			textIndex = index
			break
		}
	}
	if textIndex >= 0 && strings.HasPrefix(strings.TrimSpace(params.ContentBlocks[textIndex].Block.Text), "/") {
		if commandsRuntime, ok := cordis.Get(s.ctx, commands.Key); ok && commandsRuntime != nil {
			record, err := s.getOrCreateSession(string(params.SessionID))
			if err != nil {
				return protocol.SessionQueryResult{}, err
			}
			if err := s.lifetimeErr(); err != nil {
				return protocol.SessionQueryResult{}, err
			}
			if err := s.assertLiveAgent(record, string(params.SessionID)); err != nil {
				return protocol.SessionQueryResult{}, err
			}
			line := QueryCommand(params.ContentBlocks[textIndex].Block.Text, commandsRuntime.List(record.handle.Agent))
			if line != "" {
				images, err := QueryCommandImages(params.ContentBlocks, textIndex)
				if err != nil {
					return protocol.SessionQueryResult{}, err
				}
				slot := s.beginQueryInvocation(string(params.SessionID))
				activity, err := NewQueryActivity(s.ctx, record.handle.Agent, s.transport, s.lifetime,
					slot.owns,
					func(current *QueryActivity) {
						s.mu.Lock()
						delete(s.queryActivities, current)
						s.mu.Unlock()
					})
				if err != nil {
					return protocol.SessionQueryResult{}, err
				}
				s.mu.Lock()
				s.queryActivities[activity] = struct{}{}
				s.mu.Unlock()
				submitted := make([]commands.CommandSubmitAttachment, 0, len(images))
				for _, image := range images {
					submitted = append(submitted, commands.CommandSubmitAttachment{
						Type: llm.BlockImage, Data: image.Data,
						MediaType: attachment.ImageMediaType(image.MimeType), Name: image.Name,
					})
				}
				task := &commandTask{done: make(chan struct{})}
				s.mu.Lock()
				s.commandTasks[task] = struct{}{}
				s.mu.Unlock()
				go func() {
					execute := commandsRuntime.Execute
					// Go-only test seam for `vi.spyOn(ctx.commands, 'execute')`:
					// a catalog entry that vanished after resolution reports the
					// unavailable execution.
					if hook := s.commandExecuteHook; hook != nil {
						execute = hook
					}
					execution, err := execute(s.lifetime, record.handle.Agent, line, submitted)
					s.mu.Lock()
					task.execution = execution
					task.err = err
					delete(s.commandTasks, task)
					s.mu.Unlock()
					close(task.done)
				}()
				<-task.done
				s.endQueryInvocation(string(params.SessionID), slot)
				if task.err != nil {
					activity.Close()
					return protocol.SessionQueryResult{}, task.err
				}
				if task.execution == nil {
					activity.Close()
					return protocol.SessionQueryResult{}, errors.New(
						"The selected command is unavailable in this SDK profile")
				}
				activity.Accept(*task.execution)
				return protocol.NewCommandQueryResult(*task.execution), nil
			}
		}
	}
	receipt, err := s.Prompt(protocol.SessionPromptParams{
		SessionID:     string(params.SessionID),
		ContentBlocks: params.ContentBlocks,
		TimeZone:      params.TimeZone,
	})
	if err != nil {
		return protocol.SessionQueryResult{}, err
	}
	return protocol.NewPromptQueryResult(receipt), nil
}

// Resume restores a persisted session and repairs its interrupted final turn
// without sending input. Uses the initialized model route while preserving the
// stored session identity and directory.
func (s *Server) Resume(params protocol.SessionResumeParams) error {
	if !s.isInitialized() {
		return errors.New("SDK server is not initialized")
	}
	if s.isShuttingDown() {
		return errors.New("SDK server is shutting down")
	}
	sessionID := params.SessionID
	s.mu.Lock()
	restoration := s.scheduledSessions[sessionID]
	if restoration != nil && params.PermissionMode != nil {
		s.mu.Unlock()
		return errors.New("cannot override permissions of a session already restored by a reminder; use /permission")
	}
	if restoration != nil {
		delete(s.scheduledSessions, sessionID)
	}
	if restoration == nil {
		if _, exists := s.sessions[sessionID]; exists {
			s.mu.Unlock()
			return fmt.Errorf("SDK session is already open or opening: %s", sessionID)
		}
		if _, exists := s.sessionCreations[sessionID]; exists {
			s.mu.Unlock()
			return fmt.Errorf("SDK session is already open or opening: %s", sessionID)
		}
	}
	s.mu.Unlock()
	if restoration != nil {
		<-restoration.done
		if restoration.err != nil {
			return restoration.err
		}
		return s.assertLiveAgent(restoration.record, sessionID)
	}
	_, err := s.openSession(sessionID, true, params.PermissionMode)
	return err
}

// Wait waits for an existing owned Agent and its managed descendants to finish.
// The response follows all Session notifications emitted during the wait.
func (s *Server) Wait(params protocol.SessionWaitParams) error {
	if !s.isInitialized() {
		return errors.New("SDK server is not initialized")
	}
	s.mu.Lock()
	record := s.sessions[params.SessionID]
	s.mu.Unlock()
	if record == nil {
		return fmt.Errorf("unknown SDK session: %s", params.SessionID)
	}
	agent := record.handle.Agent
	subagents, _ := cordis.Get(s.ctx, subagent.Key)
	for {
		if err := s.assertLiveAgent(record, params.SessionID); err != nil {
			return err
		}
		if err := agent.WhenIdle(context.Background()); err != nil {
			return err
		}
		idleSeq := agent.Session().Seq()
		children := false
		if hook := s.waitForTreeWorkHook; hook != nil {
			var err error
			children, err = hook(agent)
			if err != nil {
				return err
			}
		} else if subagents != nil {
			var err error
			children, err = subagents.WaitForTreeWork(agent)
			if err != nil {
				return err
			}
		}
		if err := s.assertLiveAgent(record, params.SessionID); err != nil {
			return err
		}
		if !children && agent.Status() == coreagent.StatusIdle && agent.Session().Seq() == idleSeq {
			s.mu.Lock()
			failure := record.failure
			s.mu.Unlock()
			if failure != nil {
				return failure.err
			}
			return nil
		}
	}
}

// GetWorkingDirectory reads a Session's effective directory, recovering a
// missing directory to its origin.
func (s *Server) GetWorkingDirectory(params protocol.SessionWorkingDirectoryParams) (protocol.SessionWorkingDirectoryResult, error) {
	agent, err := s.workingDirectoryAgent(params.SessionID)
	if err != nil {
		return protocol.SessionWorkingDirectoryResult{}, err
	}
	service, ok := cordis.Get(s.ctx, workingdirectory.Key)
	if !ok || service == nil {
		return protocol.SessionWorkingDirectoryResult{}, errors.New("workingDirectory service is unavailable")
	}
	cwd, err := service.Ensure(context.Background(), agent)
	if err != nil {
		return protocol.SessionWorkingDirectoryResult{}, err
	}
	return protocol.SessionWorkingDirectoryResult{CWD: cwd}, nil
}

// SetWorkingDirectory changes a Session's directory and queues its
// model-visible transition.
func (s *Server) SetWorkingDirectory(params protocol.SessionWorkingDirectorySetParams) (protocol.SessionWorkingDirectoryResult, error) {
	agent, err := s.workingDirectoryAgent(params.SessionID)
	if err != nil {
		return protocol.SessionWorkingDirectoryResult{}, err
	}
	service, ok := cordis.Get(s.ctx, workingdirectory.Key)
	if !ok || service == nil {
		return protocol.SessionWorkingDirectoryResult{}, errors.New("workingDirectory service is unavailable")
	}
	cwd, err := service.Set(context.Background(), agent, params.Path)
	if err != nil {
		return protocol.SessionWorkingDirectoryResult{}, err
	}
	return protocol.SessionWorkingDirectoryResult{CWD: cwd}, nil
}

func (s *Server) workingDirectoryAgent(sessionID string) (coreagent.Agent, error) {
	if !s.isInitialized() {
		return nil, errors.New("SDK server is not initialized")
	}
	record, err := s.getOrCreateSession(sessionID)
	if err != nil {
		return nil, err
	}
	if err := s.assertLiveAgent(record, sessionID); err != nil {
		return nil, err
	}
	return record.handle.Agent, nil
}

// Shutdown disposes server-owned agents, adapter, and subscriptions to
// quiescence. Managed descendants drain before the root Agent handles and
// adapter are released. The surrounding context remains running.
func (s *Server) Shutdown() error {
	s.mu.Lock()
	if s.shutdownTask != nil {
		done := s.shutdownTask
		s.mu.Unlock()
		<-done
		s.mu.Lock()
		err := s.shutdownErr
		s.mu.Unlock()
		return err
	}
	done := make(chan struct{})
	s.shutdownTask = done
	s.mu.Unlock()
	err := s.performShutdown()
	s.mu.Lock()
	s.shutdownErr = err
	s.mu.Unlock()
	close(done)
	return err
}

func (s *Server) performShutdown() error {
	s.mu.Lock()
	s.shuttingDown = true
	cancelLifetime := s.cancelLifetime
	s.mu.Unlock()
	if cancelLifetime != nil {
		cancelLifetime(errors.New("SDK server is shutting down"))
	}
	s.userQuestions.Close()
	s.initializationDone()

	s.mu.Lock()
	creations := make([]*sessionCreation, 0, len(s.sessionCreations))
	for _, creation := range s.sessionCreations {
		creations = append(creations, creation)
	}
	tasks := make([]*commandTask, 0, len(s.commandTasks))
	for task := range s.commandTasks {
		tasks = append(tasks, task)
	}
	s.mu.Unlock()
	for _, creation := range creations {
		<-creation.done
	}
	for _, task := range tasks {
		<-task.done
	}

	s.mu.Lock()
	s.sessionCreations = map[string]*sessionCreation{}
	s.scheduledSessions = map[string]*sessionCreation{}
	records := make([]*sessionRecord, 0, len(s.sessions))
	for _, record := range s.sessions {
		records = append(records, record)
	}
	s.sessions = map[string]*sessionRecord{}
	s.mu.Unlock()

	var failures []error
	s.disposeSubscriptionsCollect(&failures)
	if subagents, ok := cordis.Get(s.ctx, subagent.Key); ok && subagents != nil {
		agents := make([]coreagent.Agent, 0, len(records))
		for _, record := range records {
			agents = append(agents, record.handle.Agent)
		}
		if err := subagents.DrainDescendants(agents); err != nil {
			failures = append(failures, err)
		}
	}
	if s.goalLifetime != nil {
		_ = s.goalLifetime.Dispose()
		s.goalLifetime = nil
	}
	for _, record := range records {
		if record.handle.Dispose != nil {
			if err := record.handle.Dispose(); err != nil {
				failures = append(failures, err)
			}
		}
	}
	s.mu.Lock()
	llmFiber := s.llmFiber
	authFiber := s.authFiber
	s.llmFiber = nil
	s.authFiber = nil
	s.mu.Unlock()
	// The route requires the authentication service, so the route goes first;
	// its failure does not keep the service.
	if llmFiber != nil {
		if err := llmFiber.Dispose(); err != nil {
			failures = append(failures, err)
		}
	}
	if authFiber != nil {
		if err := authFiber.Dispose(); err != nil {
			failures = append(failures, err)
		}
	}
	if len(failures) == 1 {
		return failures[0]
	}
	if len(failures) > 1 {
		return errors.Join(failures...)
	}
	return nil
}

// HandleRequest dispatches one incoming JSON-RPC request to its typed handler.
// An error becomes a JSON-RPC error response; an unknown method fails.
func (s *Server) HandleRequest(method string, params json.RawMessage) (any, error) {
	switch method {
	case protocol.MethodInitialize:
		// DSH validates these members at the wire boundary before the typed
		// decode, so a present-but-empty or non-string value reports the field
		// error instead of a JSON type error.
		if err := requireOptionalNonEmptyStringMember(params, "reasoningEffort",
			"initialize reasoningEffort must be a non-empty string"); err != nil {
			return nil, err
		}
		if err := requireOptionalBooleanMember(params, "approvalRequests",
			"approvalRequests must be a boolean"); err != nil {
			return nil, err
		}
		var typed protocol.InitializeParams
		if err := decodeParams(params, &typed); err != nil {
			return nil, err
		}
		return s.Initialize(typed)
	case protocol.MethodSessionPrompt:
		if err := requireStringField(params, "timeZone", "session/prompt timeZone must be a string"); err != nil {
			return nil, err
		}
		var typed protocol.SessionPromptParams
		if err := decodeParams(params, &typed); err != nil {
			return nil, err
		}
		if err := rejectUnknownFields(params, "sessionId", "contentBlocks", "timeZone"); err != nil {
			return nil, err
		}
		return s.Prompt(typed)
	case protocol.MethodSessionQuery:
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(params, &fields); err != nil {
			return nil, err
		}
		var sessionID string
		if err := json.Unmarshal(fields["sessionId"], &sessionID); err != nil || sessionID == "" {
			return nil, errors.New(
				"session/query requires a non-empty sessionId and contentBlocks, with an optional timeZone")
		}
		for key := range fields {
			if key != "sessionId" && key != "contentBlocks" && key != "timeZone" {
				return nil, errors.New(
					"session/query requires a non-empty sessionId and contentBlocks, with an optional timeZone")
			}
		}
		if raw, ok := fields["timeZone"]; ok && !isJSONString(raw) {
			return nil, errors.New("session/query timeZone must be a string")
		}
		blocks, err := QueryContent(fields["contentBlocks"])
		if err != nil {
			return nil, err
		}
		query := protocol.SessionQueryParams{SessionID: session.SessionID(sessionID), ContentBlocks: blocks}
		if raw, ok := fields["timeZone"]; ok {
			var zone string
			if err := json.Unmarshal(raw, &zone); err != nil {
				return nil, errors.New("session/query timeZone must be a string")
			}
			query.TimeZone = &zone
		}
		return s.Query(query)
	case protocol.MethodSessionResume:
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(params, &fields); err != nil {
			return nil, err
		}
		var sessionID string
		if err := json.Unmarshal(fields["sessionId"], &sessionID); err != nil || sessionID == "" {
			return nil, errors.New("session/resume requires a non-empty sessionId string")
		}
		for key := range fields {
			if key != "sessionId" && key != "permissionMode" {
				return nil, fmt.Errorf(
					"unknown session/resume parameter %s; expected sessionId and optional permissionMode", jsonString(key))
			}
		}
		resume := protocol.SessionResumeParams{SessionID: sessionID}
		if raw, ok := fields["permissionMode"]; ok {
			var mode string
			if err := json.Unmarshal(raw, &mode); err != nil || mode == "" {
				return nil, errors.New("session/resume permissionMode must be a non-empty string")
			}
			resume.PermissionMode = &mode
		}

		if err := s.Resume(resume); err != nil {
			return nil, err
		}
		return struct{}{}, nil
	case protocol.MethodSessionWait:
		var typed protocol.SessionWaitParams
		if err := decodeParams(params, &typed); err != nil {
			return nil, errors.New("session/wait requires a sessionId string")
		}
		if typed.SessionID == "" {
			return nil, errors.New("session/wait requires a sessionId string")
		}
		if err := s.Wait(typed); err != nil {
			return nil, err
		}
		return struct{}{}, nil
	case protocol.MethodSessionWorkingDirectoryGet:
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(params, &fields); err != nil {
			return nil, errors.New("working-directory requests require a non-empty sessionId")
		}
		var sessionID string
		if err := json.Unmarshal(fields["sessionId"], &sessionID); err != nil || sessionID == "" {
			return nil, errors.New("working-directory requests require a non-empty sessionId")
		}
		return s.GetWorkingDirectory(protocol.SessionWorkingDirectoryParams{SessionID: sessionID})
	case protocol.MethodSessionWorkingDirectorySet:
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(params, &fields); err != nil {
			return nil, errors.New("working-directory requests require a non-empty sessionId")
		}
		var sessionID string
		if err := json.Unmarshal(fields["sessionId"], &sessionID); err != nil || sessionID == "" {
			return nil, errors.New("working-directory requests require a non-empty sessionId")
		}
		var path string
		if raw, ok := fields["path"]; !ok || json.Unmarshal(raw, &path) != nil {
			return nil, errors.New("working-directory set requires a path string")
		}
		return s.SetWorkingDirectory(protocol.SessionWorkingDirectorySetParams{SessionID: sessionID, Path: path})
	case protocol.MethodShutdown:
		if err := s.Shutdown(); err != nil {
			return nil, err
		}
		return struct{}{}, nil
	default:
		return nil, protocol.UnknownMethodError(method)
	}
}

// getOrCreateSession resolves an existing record, joins one being created, or
// opens a new Session.
func (s *Server) getOrCreateSession(sessionID string) (*sessionRecord, error) {
	if s.isShuttingDown() {
		return nil, errors.New("SDK server is shutting down")
	}
	s.mu.Lock()
	delete(s.scheduledSessions, sessionID)
	if existing := s.sessions[sessionID]; existing != nil {
		s.mu.Unlock()
		return existing, nil
	}
	if pending := s.sessionCreations[sessionID]; pending != nil {
		s.mu.Unlock()
		<-pending.done
		return pending.record, pending.err
	}
	s.mu.Unlock()
	return s.openSession(sessionID, false, nil)
}

// openSession registers an in-flight creation and starts it.
func (s *Server) openSession(sessionID string, resume bool, permissionMode *string) (*sessionRecord, error) {
	creation := &sessionCreation{done: make(chan struct{})}
	s.mu.Lock()
	if existing := s.sessionCreations[sessionID]; existing != nil {
		s.mu.Unlock()
		<-existing.done
		return existing.record, existing.err
	}
	s.sessionCreations[sessionID] = creation
	s.mu.Unlock()

	record, err := s.createSession(sessionID, resume, permissionMode)
	s.mu.Lock()
	creation.record = record
	creation.err = err
	delete(s.sessionCreations, sessionID)
	s.mu.Unlock()
	close(creation.done)
	return record, err
}

// createSession creates or resumes the Agent pair for one SDK session id.
func (s *Server) createSession(sessionID string, resume bool, permissionMode *string) (*sessionRecord, error) {
	var permissions *permissionpresets.PermissionPresetService
	if permissionMode != nil {
		service, ok := cordis.Get(s.ctx, permissionpresets.Key)
		if !ok || service == nil {
			return nil, errors.New("session/resume permissionMode requires the permission-presets service")
		}
		permissions = service
		if _, err := permissions.Resolve(*permissionMode); err != nil {
			return nil, err
		}
	}
	if resume {
		// Go-only test seam: the DSH spec spies on `sessionPersistence.open` to
		// prove permission overrides are validated before any history is read.
		if hook := s.snapshotOpenHook; hook != nil {
			if err := hook(sessionID); err != nil {
				return nil, err
			}
		}
		if persistence, ok := cordis.Get(s.ctx, sessionpersistence.Key); ok && persistence != nil {
			snapshot, err := persistence.Stat(context.Background(), session.SessionID(sessionID))
			if err == nil && snapshot != nil && snapshot.Header.Origin == session.OriginSubagent {
				return nil, fmt.Errorf(
					"subagent session %q cannot be resumed directly; resume its root session instead", sessionID)
			}
		}
	}
	registry, ok := cordis.Get(s.ctx, coreagent.Key)
	if !ok || registry == nil {
		return nil, errors.New("SDK server requires the agents service")
	}
	s.mu.Lock()
	agentOptions := &coreagent.AgentOptions{
		Provider:        s.provider,
		Model:           s.model,
		ReasoningEffort: s.reasoningEffort,
		MaxTokens:       s.maxTokens,
	}
	cwd := s.cwd
	s.mu.Unlock()

	// The header records the canonical spelling of the configured directory;
	// see SessionHeader.cwd.
	if filesystem, ok := cordis.Get(s.ctx, fs.Key); ok && filesystem != nil {
		if target, err := filesystem.Resolve(context.Background(), cwd, fs.ResolveOptions{}); err == nil {
			cwd = filesystem.ProcessPath(target)
		}
	}
	setup := func(_ cordis.Context, agent coreagent.Agent) (coreagent.AgentSetupCommit, error) {
		if permissionMode != nil && permissions != nil {
			if err := permissions.Set(agent.Session(), *permissionMode); err != nil {
				return nil, err
			}
		}
		previous := agent.Model().Current()
		selection := coreagent.ModelSelection{
			Provider:        agentOptions.Provider,
			Model:           agentOptions.Model,
			ReasoningEffort: agentOptions.ReasoningEffort,
		}
		if selection.ReasoningEffort == "" && previous != nil &&
			previous.Provider == selection.Provider && previous.Model == selection.Model &&
			previous.ReasoningEffort != "" {
			selection.ReasoningEffort = previous.ReasoningEffort
		}
		if err := agent.Model().Select(selection); err != nil {
			return nil, err
		}
		return nil, nil
	}
	var handle *coreagent.AgentHandle
	var err error
	if resume {
		// Go-only test seam for `vi.spyOn(ctx.agents, 'resume')`: a refused
		// restore must never reach the registry.
		if hook := s.resumeAgentHook; hook != nil {
			if err := hook(sessionID); err != nil {
				return nil, err
			}
		}
		handle, err = registry.Resume(s.ctx, coreagent.ResumeAgentOptions{
			ResumeSessionID: session.SessionID(sessionID),
			AgentOptions:    agentOptions,
			Setup:           setup,
		})
	} else {
		handle, err = registry.Create(s.ctx, coreagent.CreateAgentOptions{
			SessionID:    session.SessionID(sessionID),
			Meta:         &coreagent.CreateAgentMeta{Cwd: cwd},
			AgentOptions: agentOptions,
			Setup:        setup,
		})
	}
	if err != nil {
		return nil, err
	}
	// Go-only test seam for the `vi.spyOn(ctx.agents, 'create')` wrapper in
	// commands.spec.ts: the creation window is the interval between a live
	// Agent and the published record.
	if hook := s.sessionCreateHook; hook != nil {
		hook(sessionID)
	}
	record := &sessionRecord{handle: handle}
	s.mu.Lock()
	s.sessions[sessionID] = record
	s.mu.Unlock()
	return record, nil
}

// ownsAgent resolves live SDK ownership: root lookup failures other than
// SubagentError/UNAUTHORIZED propagate to the caller.
func (s *Server) ownsAgent(candidate coreagent.Agent) (bool, error) {
	registry, ok := cordis.Get(s.ctx, coreagent.Key)
	if !ok || registry == nil {
		return false, nil
	}
	live, ok := registry.Get(candidate.ID())
	if !ok || live != candidate {
		return false, nil
	}
	s.mu.Lock()
	record := s.sessions[string(candidate.Session().ID())]
	s.mu.Unlock()
	if record != nil && record.handle.Agent == candidate {
		return true, nil
	}
	subagents, ok := cordis.Get(s.ctx, subagent.Key)
	if !ok || subagents == nil {
		return false, nil
	}
	var root coreagent.Agent
	var err error
	// Go-only test seam for `vi.spyOn(ctx.subagents, 'rootOf')`: an ownership
	// lookup failure must not fall through to another approval answerer.
	if hook := s.rootOfHook; hook != nil {
		root, err = hook(subagents, candidate)
	} else {
		root, err = subagents.RootOf(candidate)
	}
	if err != nil {
		var failure *subagent.SubagentError
		if errors.As(err, &failure) && failure.Code == subagent.CodeUnauthorized {
			return false, nil
		}
		return false, err
	}
	// A lookup that reports no root establishes no ownership; reading the
	// Session here would panic while the map lock is held (DSH's `rootOf`
	// can never return undefined without throwing).
	if root == nil {
		return false, nil
	}
	s.mu.Lock()
	rootRecord := s.sessions[string(root.Session().ID())]
	s.mu.Unlock()
	if rootRecord == nil || rootRecord.handle.Agent != root {
		return false, nil
	}
	return true, nil
}

// assertLiveAgent rejects a retained record whose Agent left the registry,
// naming what the server observed.
func (s *Server) assertLiveAgent(record *sessionRecord, sessionID string) error {
	registry, ok := cordis.Get(s.ctx, coreagent.Key)
	if ok && registry != nil {
		if live, found := registry.Get(record.handle.Agent.ID()); found && live == record.handle.Agent {
			return nil
		}
	}
	return fmt.Errorf("session agent was disposed outside the server: %s; %s", sessionID, s.disposalContext(record))
}

func (s *Server) disposalContext(record *sessionRecord) string {
	runtime := s.options.Runtime
	if runtime != nil && runtime.Unloading() {
		event := runtime.LastProcessEvent()
		if event == nil {
			return "the runtime is shutting down; no process event was observed before teardown"
		}
		return fmt.Sprintf("the runtime is shutting down; last process event before teardown: %s at %s",
			event.Description, event.At.UTC().Format(time.RFC3339Nano))
	}
	if s.isShuttingDown() {
		return "the SDK server is shutting down"
	}
	// Runtime disposal removes this server's listeners before the Agent leaves,
	// so a record exists only here.
	at := ""
	if record.disposal != nil {
		at = " at " + record.disposal.at.UTC().Format(time.RFC3339Nano)
	}
	running := ""
	if runtime != nil {
		running = " while the runtime keeps running"
	}
	origin := ""
	if record.disposal != nil && record.disposal.origin != "" {
		origin = fmt.Sprintf("; first plugin unloading at that time: %q", record.disposal.origin)
	}
	return "the agent loop was unloaded" + at + running + origin
}

func (s *Server) isInitialized() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.initialized
}

func (s *Server) isShuttingDown() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.shuttingDown
}

func (s *Server) hasAdapterFor(provider string) bool {
	runtime, ok := cordis.Get(s.ctx, llm.Key)
	if !ok || runtime == nil {
		return false
	}
	for _, entry := range runtime.ListProviders() {
		if entry.ID == provider {
			return true
		}
	}
	return false
}

func (s *Server) disposeSubscriptions() {
	s.mu.Lock()
	disposers := s.disposers
	s.disposers = nil
	s.mu.Unlock()
	disposeAll(disposers)
}

func (s *Server) disposeSubscriptionsCollect(failures *[]error) {
	s.mu.Lock()
	disposers := s.disposers
	s.disposers = nil
	s.mu.Unlock()
	for i := len(disposers) - 1; i >= 0; i-- {
		if disposers[i] == nil {
			continue
		}
		func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					*failures = append(*failures, fmt.Errorf("%v", recovered))
				}
			}()
			disposers[i].Dispose()
		}()
	}
}

// decodeParams decodes a JSON-RPC params object into a typed struct.
func decodeParams(params json.RawMessage, out any) error {
	if len(params) == 0 || string(params) == "{}" {
		return nil
	}
	return json.Unmarshal(params, out)
}

// requireStringField rejects a present non-string field.
func requireStringField(params json.RawMessage, field, message string) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(params, &fields); err != nil {
		return err
	}
	if raw, ok := fields[field]; ok && !isJSONString(raw) {
		return errors.New(message)
	}
	return nil
}

// requireOptionalNonEmptyStringMember rejects a present member that is not a
// non-empty JSON string (DSH's initialize reasoningEffort check, which
// distinguishes an explicit "" from an absent member).
func requireOptionalNonEmptyStringMember(params json.RawMessage, field, message string) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(params, &fields); err != nil {
		return err
	}
	raw, ok := fields[field]
	if !ok {
		return nil
	}
	var text string
	if !isJSONString(raw) || json.Unmarshal(raw, &text) != nil || strings.TrimSpace(text) == "" {
		return errors.New(message)
	}
	return nil
}

// requireOptionalBooleanMember checks one optional boolean member on the raw
// wire object before the typed decode, so a present non-boolean reports DSH's
// field error instead of a JSON type error.
func requireOptionalBooleanMember(params json.RawMessage, field, message string) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(params, &fields); err != nil {
		return nil
	}
	raw, ok := fields[field]
	if !ok {
		return nil
	}
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return errors.New(message)
	}
	if _, isBool := decoded.(bool); !isBool {
		return errors.New(message)
	}
	return nil
}

// rejectUnknownFields rejects any member outside allowed.
func rejectUnknownFields(params json.RawMessage, allowed ...string) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(params, &fields); err != nil {
		return err
	}
	for key := range fields {
		known := false
		for _, candidate := range allowed {
			if key == candidate {
				known = true
				break
			}
		}
		if !known {
			return fmt.Errorf("unknown request parameter %s", jsonString(key))
		}
	}
	return nil
}

func isJSONString(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	return strings.HasPrefix(trimmed, "\"")
}

func isBooleanParam(value *bool) bool { return value == nil || *value == true || *value == false }

func jsonString(value string) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		return "\"\""
	}
	return string(encoded)
}

// processCwd is DSH's `process.cwd()`.
func processCwd() string {
	cwd, err := filepath.Abs(".")
	if err != nil {
		return "."
	}
	return cwd
}

// userQuestionsBridge is the interface the server uses to reach the bridge
// (declared here so the zero-value Server stays usable in tests).
type userQuestionsBridge interface {
	Enabled() bool
	SetEnabled(enabled bool)
	Close()
}
