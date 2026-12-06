// Port of DSH packages/api/session-controller/src/commands.ts.
//
// Session commands whose activation policy is explicit at each Remote method:
// create, selectModel, rename, fork, prompt, attachment, updateQueue and
// cancel. Every one of them may resume a cold Session through
// ApiSessionAgentController first.

package sessioncontroller

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/client/file-upload"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	agentdefaultmodel "github.com/zeokeel/zeokeel/packages/core/agent-default-model"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	sessiontitle "github.com/zeokeel/zeokeel/packages/session/session-title"
	"github.com/zeokeel/zeokeel/packages/workspace/workspace"
)

// SessionRequestID is the client-minted prompt identity (DSH
// `SessionRequestId`).
type SessionRequestID = string

// Prompt content part types (DSH `PromptContentPart['type']`).
const (
	PromptPartText  = attachment.PartText
	PromptPartImage = attachment.PartImage
	PromptPartFile  = attachment.PartFile
)

// PromptContentPart is one browser-submitted prompt part: text, an encoded
// image, or a staged file receipt.
type PromptContentPart struct {
	Type      string                    `json:"type"`
	Text      string                    `json:"text,omitempty"`
	MediaType attachment.ImageMediaType `json:"mediaType,omitempty"`
	Data      string                    `json:"data,omitempty"`
	Name      *string                   `json:"name,omitempty"`
	ReceiptID string                    `json:"receiptId,omitempty"`
}

// QueueActionKinds are the `QueueAction` variants.
const (
	QueueActionEdit   = "edit"
	QueueActionRemove = "remove"
	QueueActionSteer  = "steer"
)

// QueueAction is one client-requested mutation of a still-pending queue item.
type QueueAction struct {
	// Kind is edit, remove or steer.
	Kind string `json:"kind"`
	// Content is the replacement text-only content of an edit.
	Content []QueueEditText `json:"content,omitempty"`
}

// QueueEditText is one text block of an edit replacement.
type QueueEditText struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// HasPromptContent reports whether prompt content carries non-whitespace text
// or an attachment (DSH `hasPromptContent`).
func HasPromptContent(content []PromptContentPart) bool {
	for _, part := range content {
		if part.Type != PromptPartText || len(trimSpace(part.Text)) > 0 {
			return true
		}
	}
	return false
}

// ValidatePromptContent reports a part type the prompt vocabulary does not
// have. HasPromptContent treats every non-text part as content, so an unknown
// type passes the emptiness check and reaches the admission stage, which used
// to index an image-reference list that only image parts fill (a panic, not an
// error). Rejecting the type here keeps that out of the pipeline.
func ValidatePromptContent(content []PromptContentPart) error {
	for _, part := range content {
		switch part.Type {
		case PromptPartText, PromptPartImage, PromptPartFile:
		default:
			return fmt.Errorf("unknown prompt content type %q", part.Type)
		}
	}
	return nil
}

// Prompt delivery modes. DSH's descriptor declares
// `"mode":{"type":"string","enum":["queue","steer"]}` inside the prompt
// parameter's strict codec, so the wire rejects anything else before the
// command runs.
const (
	PromptModeQueue = "queue"
	PromptModeSteer = "steer"
)

// ValidatePromptRequest applies the prompt parameter's strict descriptor to a
// decoded request.
//
// DSH enforces this at the gateway boundary (`codec.create().parse(value)`),
// where `mode` is required and limited to the enum above. Decoding alone
// cannot express either rule, so a client typo used to be accepted and then
// silently fell through to a followup delivery — a different semantic from the
// steering it asked for, with no error.
func ValidatePromptRequest(request SessionPromptRequest) error {
	switch request.Mode {
	case PromptModeQueue, PromptModeSteer:
	default:
		if request.Mode == "" {
			return fmt.Errorf("prompt mode is required; use %q or %q", PromptModeQueue, PromptModeSteer)
		}
		return fmt.Errorf("prompt mode %q is not %q or %q", request.Mode, PromptModeQueue, PromptModeSteer)
	}
	return ValidatePromptContent(request.Content)
}

// SessionCommandController implements the Session business commands delegated
// by the Session Controller Remote service.
type SessionCommandController struct {
	ctx        cordis.Context
	agents     *ApiSessionAgentController
	defaultCwd string

	continuation *sp.ProjectionHandle[*continuationState]

	mu       sync.Mutex
	receipts map[*session.Session]*promptReceipts

	// createAgent creates one fork child through the Agent registry;
	// nil = the composed registry. Tests substitute it to observe or fail the
	// creation (PARITY: the Go seam for DSH's
	// `vi.spyOn(ctx.agents, 'create')` in fork-source.host.spec.ts).
	createAgent func(cordis.Context, agent.CreateAgentOptions) (*agent.AgentHandle, error)

	// workspaces lists the Workspace candidates a forked child attaches to;
	// nil = the composed workspace service. Tests substitute it to control the
	// attachment choice (PARITY: DSH's `workspaceRegistry` provide fixture in
	// session-fork.host.spec.ts).
	workspaces func() ([]workspace.Workspace, error)

	// modelInfo resolves one model's request metadata; nil = the composed
	// `llm` runtime (PARITY: the Go seam for DSH's
	// `vi.spyOn(ctx.llm, 'resolveModelInfo')` in
	// commands-upload-file.host.spec.ts).
	modelInfo func(provider, model string) (llm.LlmResolvedModelInfo, error)

	// admitPrompt admits one prompt's encoded images through the attachment
	// store; nil = attachment.AdmitPromptContent (PARITY: the Go seam for
	// DSH's `vi.spyOn(ctx.attachments, 'admitPromptContent')` in the same
	// spec, whose concurrency cases hold one admission open).
	admitPrompt func(attachment.AttachmentStore, []attachment.AttachmentAdmissionPart) ([]llm.ContentBlock, error)

	// saveDefaultSelection saves an accepted selection as the deployment
	// default; nil = the composed `agentDefaultModel` service (PARITY: the Go
	// seam for DSH's `saveDefaultModelSelection` test-remote hook in
	// session-models.host.spec.ts, which scripts a blocked or failing save).
	saveDefaultSelection func(agent.ModelSelection) error

	// workspaceTarget resolves the Workspace (and its archived set) one create
	// names; nil = the composed workspace registry. The concrete Go registry
	// cannot be substituted for, so tests that script placement use this seam
	// (PARITY: DSH's `workspaceRegistry` provide fixture in
	// session-presets.host.spec.ts).
	workspaceTarget func(id string) (apiSessionWorkspaceTarget, bool)
}

// apiSessionWorkspaceTarget is one create's Workspace placement: the target
// Workspace plus the Session identities archived out of it.
type apiSessionWorkspaceTarget struct {
	Workspace workspace.Workspace
	Archived  []session.SessionID
}

// promptReceipts are first-insertion facts cached per exact Session; the log
// remains the recovery source.
type promptReceipts struct {
	offset   session.SessionLogOffset
	messages map[llm.MessageID]bool
	requests map[SessionRequestID]bool
}

// continuationState is the `conversationContinuation` projection state.
type continuationState struct {
	Admitted      bool                `json:"admitted"`
	FailedAttempt bool                `json:"failedAttempt"`
	Ending        *session.SessionSeq `json:"ending"`
}

// Continuation projection facts.
const (
	// ProjectionKeyConversationContinuation is the empty-prompt eligibility
	// projection.
	ProjectionKeyConversationContinuation sp.ProjectionKey = "conversationContinuation"
	continuationStateVersion                               = 4
)

// continuableFailures are the failure codes an explicit manual retry accepts.
var continuableFailures = map[string]bool{
	"RATE_LIMIT": true, "SERVER": true, "TIMEOUT": true, "TRANSPORT": true,
	"EMPTY_RESPONSE": true, "STREAM_CLOSED": true, "INVALID_TOOL_ARGUMENTS": true,
}

var emptyContinuation = &continuationState{}

// ContinuationProjectionDefinition is the constant-size continuation
// eligibility fold (DSH `continuationProjectionDefinition`).
var ContinuationProjectionDefinition = sp.ProjectionDefinition[*continuationState]{
	Key:         ProjectionKeyConversationContinuation,
	StateSchema: decodeContinuationState,
	Init: func(session.SessionHeader, session.SessionLogOffset) *continuationState {
		return emptyContinuation
	},
	Apply: applyContinuation,
	Wire: &sp.Wire[*continuationState]{
		ViewSchema: validateContinuation,
		View: func(state *continuationState) any {
			if state.Ending == nil {
				return nil
			}
			return *state.Ending
		},
	},
	StateVersion: continuationStateVersion,
}

// decodeContinuationState is the zod state schema: admitted and failedAttempt
// booleans plus a non-negative integral ending or null.
func decodeContinuationState(raw json.RawMessage) (*continuationState, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return nil, errors.New("invalid conversationContinuation state")
	}
	var state continuationState
	admitted, hasAdmitted := fields["admitted"]
	failed, hasFailed := fields["failedAttempt"]
	ending, hasEnding := fields["ending"]
	if !hasAdmitted || !hasFailed || !hasEnding ||
		json.Unmarshal(admitted, &state.Admitted) != nil ||
		json.Unmarshal(failed, &state.FailedAttempt) != nil {
		return nil, errors.New("invalid conversationContinuation state")
	}
	if string(ending) != "null" {
		var value float64
		if json.Unmarshal(ending, &value) != nil || value < 0 {
			return nil, errors.New("invalid conversationContinuation state")
		}
		seq := session.SessionSeq(value)
		state.Ending = &seq
	}
	return &state, nil
}

func validateContinuation(view any) error {
	// The zod view schema is a union of a non-negative integer and null; the
	// wire view is the ending seq value (a pointer is accepted too so callers
	// that forward the state's pointer are not rejected).
	switch view.(type) {
	case nil, session.SessionSeq, *session.SessionSeq:
		return nil
	}
	return fmt.Errorf("invalid conversationContinuation view")
}

// applyContinuation advances the continuation fold without retaining history.
func applyContinuation(state *continuationState, event session.SessionEvent) *continuationState {
	switch event.Type {
	case session.EventTurnStart:
		return emptyContinuation
	case session.EventStepStart, session.EventAssistantMessage:
		if state.FailedAttempt {
			return &continuationState{Admitted: state.Admitted}
		}
		return state
	case session.EventUserMessage:
		if state.Admitted {
			return state
		}
		op, err := surfaceOpKind(event)
		if err != nil || op != "append" {
			return state
		}
		var data struct {
			Source struct {
				Kind string `json:"kind"`
			} `json:"source"`
			Content []json.RawMessage `json:"content"`
		}
		if value, err := session.DecodeData[marshalableUserMessage](event); err != nil {
			return state
		} else {
			data.Source.Kind = value.Source.Kind
			data.Content = value.Content
		}
		userText := data.Source.Kind == "user" && len(data.Content) > 0
		retryEmpty := data.Source.Kind == "retry" && len(data.Content) == 0
		if !userText && !retryEmpty {
			return state
		}
		return &continuationState{Admitted: true}
	case session.EventAssistantAttempt:
		if state.FailedAttempt {
			return state
		}
		return &continuationState{Admitted: state.Admitted, FailedAttempt: true}
	case session.EventTurnEnd:
		var data struct {
			Reason struct {
				Kind  string `json:"kind"`
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			} `json:"reason"`
		}
		if value, err := session.DecodeData[turnEndPayload](event); err != nil {
			return state
		} else {
			data = value
		}
		ending := data.Reason.Kind == "error" && continuableFailures[data.Reason.Error.Code] &&
			state.Admitted && state.FailedAttempt
		if !ending {
			return emptyContinuation
		}
		seq := event.Seq
		return &continuationState{Ending: &seq}
	}
	return state
}

// surfaceOpKind reads a `surfaceOp` of `append` as "append"; an absent or
// replacement op is not an append.
func surfaceOpKind(event session.SessionEvent) (string, error) {
	if event.SurfaceOp == nil {
		return "", nil
	}
	encoded, err := json.Marshal(event.SurfaceOp)
	if err != nil {
		return "", err
	}
	if string(encoded) == `"append"` {
		return "append", nil
	}
	return "", nil
}

// NewSessionCommandController builds the command owner. Initialize must run
// before any command (DSH `initialize`).
func NewSessionCommandController(
	ctx cordis.Context,
	agents *ApiSessionAgentController,
	defaultCwd string,
) *SessionCommandController {
	return &SessionCommandController{
		ctx: ctx, agents: agents, defaultCwd: defaultCwd,
		receipts: map[*session.Session]*promptReceipts{},
	}
}

// Initialize registers the continuation projection.
func (c *SessionCommandController) Initialize() error {
	handle, err := sp.Register(c.ctx, ContinuationProjectionDefinition)
	if err != nil {
		return err
	}
	c.continuation = handle
	return nil
}

// Create creates one ordinary Session for a new conversation, reusing the
// named blank Session while it is an unarchived member of the requested
// Workspace.
func (c *SessionCommandController) Create(request SessionCreateRequest) (SessionCreateValue, error) {
	if request.WorkspaceID != "" && request.Cwd != nil {
		return SessionCreateValue{}, gateway.NewRemoteError(
			"gateway/bad-request", "session.create accepts workspaceId or cwd, not both", map[string]any{})
	}
	var target workspace.Workspace
	var registry *workspace.WorkspaceRegistry
	var archived []session.SessionID
	if request.WorkspaceID != "" {
		if c.workspaceTarget != nil {
			resolved, ok := c.workspaceTarget(request.WorkspaceID)
			if !ok {
				return SessionCreateValue{}, gateway.NewRemoteError(
					"workspace/not-found", fmt.Sprintf("workspace %q not found", request.WorkspaceID),
					map[string]any{"workspaceId": request.WorkspaceID})
			}
			target = resolved.Workspace
			archived = resolved.Archived
		} else {
			if service, ok := cordis.Get(c.ctx, workspace.Key); ok && service != nil {
				registry = service
			}
			if registry == nil {
				return SessionCreateValue{}, gateway.NewRemoteError(
					"workspace/not-found", fmt.Sprintf("workspace %q not found", request.WorkspaceID),
					map[string]any{"workspaceId": request.WorkspaceID})
			}
			found, ok := registry.Get(workspace.WorkspaceID(request.WorkspaceID))
			if !ok {
				return SessionCreateValue{}, gateway.NewRemoteError(
					"workspace/not-found", fmt.Sprintf("workspace %q not found", request.WorkspaceID),
					map[string]any{"workspaceId": request.WorkspaceID})
			}
			target = found
			archived = registry.ArchivedSessionIDs()
		}
	}
	cwd := c.defaultCwd
	if target != nil {
		cwd = target.Path()
	} else if request.Cwd != nil {
		cwd = *request.Cwd
	}
	reusable := func(sessionID session.SessionID) bool {
		for _, hidden := range archived {
			if hidden == sessionID {
				return false
			}
		}
		if target == nil {
			return true
		}
		for _, member := range target.SessionIDs() {
			if member == sessionID {
				return true
			}
		}
		return false
	}
	created, err := c.agents.CreateSession(ApiSessionCreateRequest{
		SessionID:   request.SessionID,
		Cwd:         cwd,
		AgentPreset: request.AgentPreset,
		Reusable:    reusable,
	})
	if err != nil {
		return SessionCreateValue{}, rejectCreation(err)
	}
	sessionID := created.Agent.ID()
	if target != nil {
		if err := target.AttachSession(sessionID); err != nil {
			return SessionCreateValue{}, gateway.NewRemoteError(
				"session/workspace-attach-failed",
				fmt.Sprintf("session %q was created but could not attach to workspace %q: %v",
					sessionID, target.ID(), err),
				map[string]any{"sessionId": string(sessionID), "workspaceId": string(target.ID())})
		}
	}
	return SessionCreateValue{SessionID: sessionID, AgentPreset: created.AgentPreset}, nil
}

// SelectModel validates and records one Session model selection; the default
// is saved in the background.
func (c *SessionCommandController) SelectModel(request SessionSelectModelRequest) (SessionSelectModelValue, error) {
	live, err := c.resolveAgent(request.SessionID)
	if err != nil {
		return SessionSelectModelValue{}, err
	}
	var result SessionSelectModelValue
	err = c.agents.SerializeImageAdmission(live, func() error {
		selected := agent.ModelSelection{
			Provider:        request.Provider,
			Model:           request.Model,
			ReasoningEffort: llm.ReasoningEffortID(request.ReasoningEffort),
		}
		if err := c.requireModel(selected.Provider, selected.Model); err != nil {
			if remote := gateway.RemoteErrorOf(err); remote != nil {
				return err
			}
			return gateway.NewRemoteError("session/model-unavailable", errorText(err),
				map[string]any{"provider": request.Provider, "model": request.Model})
		}
		runtime, ok := cordis.Get(c.ctx, llm.Key)
		if !ok || runtime == nil {
			return gateway.NewRemoteError("session/model-unavailable", "the llm service is unavailable",
				map[string]any{"provider": request.Provider, "model": request.Model})
		}
		// DSH validates the request controls, including the reasoning effort,
		// against the exact route (`llm.resolveCallConfig(selected)`).
		if _, err := runtime.ResolveCallConfig(context.Background(), llm.LlmCallConfig{
			Provider: selected.Provider, Model: selected.Model,
			LlmCallControls: llm.LlmCallControls{ReasoningEffort: selected.ReasoningEffort},
		}); err != nil {
			if remote := gateway.RemoteErrorOf(err); remote != nil {
				return err
			}
			return gateway.NewRemoteError("session/model-unavailable", errorText(err),
				map[string]any{"provider": request.Provider, "model": request.Model})
		}
		if err := live.Model().Select(selected); err != nil {
			return gateway.NewRemoteError("session/model-unavailable", errorText(err),
				map[string]any{"provider": request.Provider, "model": request.Model})
		}
		if save := c.defaultSaver(); save != nil {
			go func() {
				if err := save(selected); err != nil {
					c.ctx.Logger().Warn(fmt.Sprintf(
						"session-controller: model selection changed for the Session but the default was not saved: %v",
						err), nil)
				}
			}()
		}
		result = SessionSelectModelValue{Selected: selectionWire(selected)}
		return nil
	})
	if err != nil {
		return SessionSelectModelValue{}, err
	}
	return result, nil
}

// defaultSaver is the deployment-default writer of an accepted selection
// (nil = no default-model service and no scripted saver).
func (c *SessionCommandController) defaultSaver() func(agent.ModelSelection) error {
	if c.saveDefaultSelection != nil {
		return c.saveDefaultSelection
	}
	defaults, ok := cordis.Get(c.ctx, agentdefaultmodel.Key)
	if !ok || defaults == nil {
		return nil
	}
	return defaults.SaveSelection
}

// Rename normalizes and appends a user-owned Session title.
func (c *SessionCommandController) Rename(request SessionRenameRequest) (SessionRenameValue, error) {
	live, err := c.resolveAgent(request.SessionID)
	if err != nil {
		return SessionRenameValue{}, err
	}
	titles, ok := cordis.Get(c.ctx, sessiontitle.Key)
	if !ok || titles == nil {
		return SessionRenameValue{}, gateway.NewRemoteError(
			"gateway/internal", "renaming is unavailable: this deployment mounts no session-title service", map[string]any{})
	}
	accepted, err := titles.Rename(live.Session(), request.Title)
	if err != nil {
		var invalid *sessiontitle.SessionTitleInvalidError
		if errors.As(err, &invalid) {
			return SessionRenameValue{}, gateway.NewRemoteError("session/title-invalid", invalid.Error(),
				map[string]any{"sessionId": string(request.SessionID)})
		}
		return SessionRenameValue{}, gateway.NewRemoteError(
			"gateway/internal", fmt.Sprintf("failed to rename session %q: %v", request.SessionID, err), map[string]any{})
	}
	return SessionRenameValue{Title: accepted.Title, Seq: int(accepted.EventSeq)}, nil
}

// Fork creates a new ordinary Session from an exact event prefix.
func (c *SessionCommandController) Fork(request SessionForkRequest) (SessionForkValue, error) {
	var atSeq *session.SessionSeq
	if request.AtSeq != nil {
		if *request.AtSeq < 0 || *request.AtSeq > session.MaxSafeInteger {
			return SessionForkValue{}, gateway.NewRemoteError(
				"gateway/bad-request", "atSeq must be a non-negative safe integer", map[string]any{})
		}
		seq := session.SessionSeq(*request.AtSeq)
		atSeq = &seq
	}
	if request.Origin != "" && request.Origin != string(session.OriginSide) {
		return SessionForkValue{}, gateway.NewRemoteError("gateway/bad-request", `origin must be "side"`, map[string]any{})
	}
	sessions := sessionsOf(c.ctx)
	_, attached := sessions.Get(request.SessionID)
	if request.AllowMigration != nil && !*request.AllowMigration && !attached {
		if persistence, ok := cordis.Get(c.ctx, sessionpersistence.Key); ok && persistence != nil {
			stored, statErr := persistence.Stat(context.Background(), request.SessionID)
			if statErr != nil {
				// DSH awaits the preflight stat without a catch: a storage
				// failure aborts the fork instead of being read again by the
				// observation.
				return SessionForkValue{}, gateway.NewRemoteError("gateway/internal", statErr.Error(), map[string]any{})
			}
			if stored != nil && stored.FormatStatus == sessionpersistence.FormatMigrationRequired {
				if _, stillAttached := sessions.Get(request.SessionID); !stillAttached {
					return SessionForkValue{}, gateway.NewRemoteError(
						"session/migration-required", "Open the source Session to complete migration before forking",
						map[string]any{"sessionId": string(request.SessionID)})
				}
			}
		}
	}
	query, ok := cordis.Get(c.ctx, sessionquery.Key)
	if !ok || query == nil {
		return SessionForkValue{}, gateway.NewRemoteError("gateway/internal",
			fmt.Sprintf("fork source unavailable for session %q: sessionQuery is unavailable", request.SessionID),
			map[string]any{})
	}
	observed, err := query.ObserveSession(request.SessionID, sessionquery.SessionObservationOptions{
		ProjectionMode: sessionquery.ProjectionModeAll,
	})
	if err != nil {
		if sessionquery.QueryErrorCode(err) == sessionquery.CodeSessionNotFound {
			return SessionForkValue{}, gateway.NewRemoteError("session/not-found",
				fmt.Sprintf("session %q not found", request.SessionID), map[string]any{"sessionId": string(request.SessionID)})
		}
		return SessionForkValue{}, gateway.NewRemoteError("gateway/internal",
			fmt.Sprintf("fork source unavailable for session %q: %v", request.SessionID, err), map[string]any{})
	}
	defer observed.Dispose()
	sourceOrigin := observed.Header.Origin
	if request.Origin == string(session.OriginSide) && sourceOrigin == session.OriginSubagent {
		return SessionForkValue{}, gateway.NewRemoteError(
			"gateway/bad-request", "a subagent Session cannot be the source of a side conversation", map[string]any{})
	}
	boundary := atSeq
	if boundary == nil {
		boundary = latestCompletedPrefixBoundary(observed.Events())
	}
	if boundary == nil || len(observed.Events()) <= int(*boundary) || observed.Events()[int(*boundary)].Seq != *boundary {
		last := "none"
		if events := observed.Events(); len(events) > 0 {
			last = fmt.Sprint(events[len(events)-1].Seq)
		}
		// An omitted anchor has no requested seq to quote; only an explicit
		// one names a missing event (DSH builds this message only in the
		// explicit branch).
		message := fmt.Sprintf("session %q has no completed turn to fork from", request.SessionID)
		if request.AtSeq != nil {
			message = fmt.Sprintf("event %d does not exist in session %q (last seq: %s)",
				*request.AtSeq, request.SessionID, last)
		}
		return SessionForkValue{}, gateway.NewRemoteError("session/fork-unavailable", message,
			map[string]any{"sessionId": string(request.SessionID)})
	}
	seed := BuildForkSeed(observed.Events(), *boundary)
	// The parent prefix the child shares: the observed stored count when one is
	// known, else the whole inherited boundary.
	endSeq := session.SessionLogOffset(int(*boundary) + 1)
	if observed.PersistedEventCount != nil {
		endSeq = session.SessionLogOffset(minInt(int(*boundary)+1, int(*observed.PersistedEventCount)))
	}
	var targetWorkspace workspace.Workspace
	if lister, ok := c.workspaceLister(); ok {
		targetWorkspace, err = c.forkWorkspace(lister, observed.Header)
		if err != nil {
			return SessionForkValue{}, gateway.NewRemoteError("gateway/internal",
				fmt.Sprintf("failed to resolve fork workspace for session %q: %v", request.SessionID, err), map[string]any{})
		}
	}
	childID := session.SessionID("session-" + newUUID())
	preset, err := c.agents.PresetForObservation(observed)
	if err != nil {
		return SessionForkValue{}, gateway.NewRemoteError("gateway/internal",
			fmt.Sprintf("failed to fork session %q: %v", request.SessionID, err), map[string]any{})
	}
	composition, err := c.agents.ComposeAgent(preset)
	if err != nil {
		return SessionForkValue{}, err
	}
	registry, ok := cordis.Get(c.ctx, agent.Key)
	if !ok || registry == nil {
		return SessionForkValue{}, gateway.NewRemoteError("gateway/internal", "the agents service is unavailable", map[string]any{})
	}
	defaults, _ := cordis.Get(c.ctx, agentdefaultmodel.Key)
	var selection agent.ModelSelection
	if defaults != nil {
		selection = defaults.CurrentSelection()
	}
	meta := &agent.CreateAgentMeta{
		Cwd:         observed.Header.Cwd,
		IsSeeded:    true,
		AgentPreset: composition.agentPreset,
	}
	if request.Origin == string(session.OriginSide) {
		meta.Origin = session.OriginSide
		meta.ParentSession = request.SessionID
	}
	inherited := session.SessionLogOffset(*boundary + 1)
	if _, err := c.createForkChild(c.ctx, registry, agent.CreateAgentOptions{
		SessionID:           childID,
		Seed:                seed,
		ParentSource:        &agent.ParentSource{SessionID: request.SessionID, EndSeq: endSeq},
		InheritedEventCount: &inherited,
		Meta:                meta,
		AgentOptions:        &agent.AgentOptions{Provider: selection.Provider, Model: selection.Model},
		Setup:               composition.setup,
	}); err != nil {
		return SessionForkValue{}, gateway.NewRemoteError("gateway/internal",
			fmt.Sprintf("failed to fork session %q: %v", request.SessionID, err), map[string]any{})
	}
	if targetWorkspace != nil {
		if err := targetWorkspace.AttachSession(childID); err != nil {
			return SessionForkValue{}, gateway.NewRemoteError("session/workspace-attach-failed",
				fmt.Sprintf("session %q was forked but could not attach to workspace %q: %v",
					childID, targetWorkspace.ID(), err),
				map[string]any{"sessionId": string(childID), "workspaceId": string(targetWorkspace.ID())})
		}
	}
	return SessionForkValue{SessionID: childID}, nil
}

// Prompt admits one prompt after Agent and attachment validation.
func (c *SessionCommandController) Prompt(request SessionPromptRequest, source llm.MessageSource) (SessionPromptValue, error) {
	live, err := c.resolveAgent(request.SessionID)
	if err != nil {
		return SessionPromptValue{}, err
	}
	if c.hasPromptRequest(live.Session(), request.RequestID) {
		return SessionPromptValue{Accepted: true}, nil
	}
	if len(request.Content) == 0 {
		result, err := live.RunMaintenance(func(context.Context) (any, error) {
			inbox := live.Inbox()
			if inbox == nil {
				return nil, gateway.NewRemoteError("session/agent-busy", "generation continuation is unavailable",
					map[string]any{"reason": "NO_CONTINUABLE_FAILURE_OR_PENDING_INPUT"})
			}
			ending := c.continuationEnding(live.Session())
			hasUserNextStep := false
			for _, message := range inbox.NextStep() {
				if message.Source.Kind == llm.SourceUser {
					hasUserNextStep = true
					break
				}
			}
			if request.Mode != "queue" || ending == nil || len(inbox.NextTurn()) > 0 || hasUserNextStep {
				return nil, gateway.NewRemoteError("session/agent-busy", "generation continuation is unavailable",
					map[string]any{"reason": "NO_CONTINUABLE_FAILURE_OR_PENDING_INPUT"})
			}
			if err := live.Followup(llm.CreateUserMessage(nil, source)); err != nil {
				return nil, err
			}
			return SessionPromptValue{Accepted: true}, nil
		})
		if err != nil {
			if remote := gateway.RemoteErrorOf(err); remote != nil {
				return SessionPromptValue{}, err
			}
			reason := fmt.Sprint(err)
			return SessionPromptValue{}, gateway.NewRemoteError("session/agent-busy",
				"generation continuation was not accepted: "+reason, map[string]any{"reason": reason})
		}
		value, _ := result.(SessionPromptValue)
		return value, nil
	}
	admission, receiptIDs, err := c.resolvePromptFileReceipts(live, request.Content)
	if err != nil {
		return SessionPromptValue{}, err
	}
	hasImage := false
	for _, part := range admission {
		if part.Type == attachment.PartImage {
			hasImage = true
			break
		}
	}
	admit := func() (SessionPromptValue, error) {
		if c.hasPromptRequest(live.Session(), request.RequestID) {
			return SessionPromptValue{Accepted: true}, nil
		}
		if hasImage {
			current := live.Model().Current()
			if current != nil {
				info, checked, err := c.modelInfoFor(current.Provider, current.Model)
				if err != nil {
					if remote := gateway.RemoteErrorOf(err); remote != nil {
						return SessionPromptValue{}, err
					}
					reason := fmt.Sprint(err)
					return SessionPromptValue{}, gateway.NewRemoteError("session/agent-busy",
						"prompt rejected: "+reason, map[string]any{"reason": reason})
				}
				if checked && info.InputModalities != nil && !containsString(info.InputModalities, "image") {
					return SessionPromptValue{}, gateway.NewRemoteError(
						"session/attachment-invalid",
						fmt.Sprintf("Model %q does not support image input.", current.Model),
						map[string]any{"reason": "MODEL_DOES_NOT_SUPPORT_IMAGES"})
				}
			}
		}
		store, ok := cordis.Get(c.ctx, attachment.Key)
		if !ok || store == nil {
			return SessionPromptValue{}, gateway.NewRemoteError("gateway/internal",
				"the attachments service is unavailable", map[string]any{})
		}
		content, err := c.admitContent(store, admission)
		if err != nil {
			// A RemoteError from the attachment provider keeps its own code
			// (DSH's admit catch checks `remoteErrorOf` before AttachmentError).
			if remote := gateway.RemoteErrorOf(err); remote != nil {
				return SessionPromptValue{}, err
			}
			var attachmentError *attachment.AttachmentError
			if errors.As(err, &attachmentError) {
				return SessionPromptValue{}, gateway.NewRemoteError("session/attachment-invalid",
					attachmentError.Error(), map[string]any{"reason": attachmentError.Code})
			}
			reason := fmt.Sprint(err)
			return SessionPromptValue{}, gateway.NewRemoteError("session/agent-busy",
				"prompt rejected: "+reason, map[string]any{"reason": reason})
		}
		if c.hasPromptRequest(live.Session(), request.RequestID) {
			return SessionPromptValue{Accepted: true}, nil
		}
		message := llm.CreateUserMessage(content, source)
		if registry, ok := cordis.Get(c.ctx, agent.Key); ok && registry != nil {
			if current, found := registry.Get(live.ID()); !found || current != live {
				return SessionPromptValue{}, gateway.NewRemoteError("session/not-found",
					fmt.Sprintf("session %q was disposed during prompt admission", live.ID()),
					map[string]any{"sessionId": string(live.ID())})
			}
		}
		uploads, _ := cordis.Get(c.ctx, fileupload.Key)
		var binding *fileupload.PromptFileBinding
		if uploads != nil {
			bound, err := uploads.BindPrompt(live, toUploadReceipts(receiptIDs), request.RequestID)
			if err != nil {
				// A receipt retired while admission was in flight is the
				// caller's correction to make, exactly as DSH lets the
				// binding's own failure escape the admission try-block.
				return SessionPromptValue{}, err
			}
			binding = bound
			// DSH's `using` disposes the binding on every exit: Commit only
			// settles a successful delivery, so a refused one restores the
			// receipts' previous owners.
			defer binding.Dispose()
		}
		var sendErr error
		if request.Mode == "steer" {
			sendErr = live.Steer(message)
		} else {
			sendErr = live.Followup(message)
		}
		if sendErr != nil {
			return SessionPromptValue{}, sendErr
		}
		if binding != nil {
			binding.Commit()
		}
		return SessionPromptValue{Accepted: true}, nil
	}
	if hasImage {
		var result SessionPromptValue
		err := c.agents.SerializeImageAdmission(live, func() error {
			value, err := admit()
			result = value
			return err
		})
		if err != nil {
			if c.hasPromptRequest(live.Session(), request.RequestID) {
				return SessionPromptValue{Accepted: true}, nil
			}
			if remote := gateway.RemoteErrorOf(err); remote != nil {
				return SessionPromptValue{}, err
			}
			reason := fmt.Sprint(err)
			return SessionPromptValue{}, gateway.NewRemoteError("session/agent-busy",
				"prompt rejected: "+reason, map[string]any{"reason": reason})
		}
		return result, nil
	}
	result, err := admit()
	if err != nil {
		if c.hasPromptRequest(live.Session(), request.RequestID) {
			return SessionPromptValue{Accepted: true}, nil
		}
		if remote := gateway.RemoteErrorOf(err); remote != nil {
			return SessionPromptValue{}, err
		}
		reason := fmt.Sprint(err)
		return SessionPromptValue{}, gateway.NewRemoteError("session/agent-busy",
			"prompt rejected: "+reason, map[string]any{"reason": reason})
	}
	return result, nil
}

// Attachment reads one durable image using the supplied reference without
// consulting Session history.
func (c *SessionCommandController) Attachment(request SessionAttachmentRequest) (SessionAttachmentValue, error) {
	store, ok := cordis.Get(c.ctx, attachment.Key)
	if !ok || store == nil {
		return SessionAttachmentValue{}, gateway.NewRemoteError(
			"gateway/internal", "Unable to read image attachment.", map[string]any{})
	}
	stored, err := store.ReadImage(context.Background(), request.Attachment)
	if err != nil {
		var attachmentError *attachment.AttachmentError
		if errors.As(err, &attachmentError) {
			return SessionAttachmentValue{}, gateway.NewRemoteError("session/attachment-invalid",
				attachmentError.Error(), map[string]any{"reason": attachmentError.Code})
		}
		return SessionAttachmentValue{}, gateway.NewRemoteError(
			"gateway/internal", "Unable to read image attachment.", map[string]any{})
	}
	return SessionAttachmentValue{
		Attachment: stored.Ref,
		Data:       base64.StdEncoding.EncodeToString(stored.Data),
	}, nil
}

// UpdateQueue mutates one pending Inbox occurrence, restoring an ordinary cold
// Agent when needed.
func (c *SessionCommandController) UpdateQueue(request SessionUpdateQueueRequest) (SessionUpdateQueueValue, error) {
	if request.Action.Kind == QueueActionEdit {
		for _, block := range request.Action.Content {
			if block.Type != "text" {
				return SessionUpdateQueueValue{}, gateway.NewRemoteError("session/attachment-invalid",
					"queue edits accept text content only", map[string]any{"reason": "QUEUE_EDIT_NON_TEXT"})
			}
		}
		parts := make([]PromptContentPart, 0, len(request.Action.Content))
		for _, block := range request.Action.Content {
			parts = append(parts, PromptContentPart{Type: PromptPartText, Text: block.Text})
		}
		if !HasPromptContent(parts) {
			return SessionUpdateQueueValue{}, gateway.NewRemoteError(
				"gateway/bad-request", "queue edit content must include non-whitespace text", map[string]any{})
		}
	}
	var live agent.Agent
	registry, _ := cordis.Get(c.ctx, agent.Key)
	if registry != nil {
		if found, ok := registry.Get(request.SessionID); ok {
			live = found
		}
	}
	if live == nil {
		found, err := c.resolveAgent(request.SessionID)
		if err != nil {
			if remote := gateway.RemoteErrorOf(err); remote != nil && remote.Code == "session/not-found" {
				return SessionUpdateQueueValue{}, gateway.NewRemoteError("session/queue-item-not-found",
					"queued item is no longer pending", map[string]any{"itemId": string(request.ItemID)})
			}
			return SessionUpdateQueueValue{}, err
		}
		live = found
	}
	if HasApiSessionSubagentOwner(live.Session().Header()) {
		subagent, err := c.subagentIdentity(live.Session())
		if err != nil {
			return SessionUpdateQueueValue{}, err
		}
		if subagent == nil || subagent.Mode != "continuable" || !live.Session().IsOwnSeq(subagent.Seq) {
			return SessionUpdateQueueValue{}, apiSessionSubagentOwnershipError(request.SessionID)
		}
	}
	inbox := live.Inbox()
	var target string
	var message *llm.Message
	for i, pending := range inbox.NextTurn() {
		if pending.ID == request.ItemID {
			message, target = &inbox.NextTurn()[i], "next-turn"
			copied := inbox.NextTurn()[i]
			message = &copied
			break
		}
	}
	if message == nil {
		for i, pending := range inbox.NextStep() {
			if pending.ID == request.ItemID {
				copied := inbox.NextStep()[i]
				message, target = &copied, "next-step"
				break
			}
		}
	}
	if message == nil {
		return SessionUpdateQueueValue{}, gateway.NewRemoteError("session/queue-item-not-found",
			"queued item is no longer pending", map[string]any{"itemId": string(request.ItemID)})
	}
	if request.Action.Kind == QueueActionSteer && (target != "next-turn" || live.Status() != agent.StatusRunning) {
		return SessionUpdateQueueValue{}, gateway.NewRemoteError("session/steer-unavailable",
			"current turn no longer accepts steering", map[string]any{"itemId": string(request.ItemID)})
	}
	switch request.Action.Kind {
	case QueueActionEdit:
		replacement := llm.FreezeMessage(*message)
		replacement.Content = make([]llm.ContentBlock, 0, len(request.Action.Content))
		for _, block := range request.Action.Content {
			replacement.Content = append(replacement.Content, llm.TextBlock(block.Text))
		}
		if _, err := inbox.Replace(request.ItemID, replacement); err != nil {
			return SessionUpdateQueueValue{}, err
		}
	case QueueActionRemove:
		if _, err := inbox.Remove(request.ItemID); err != nil {
			return SessionUpdateQueueValue{}, err
		}
		source := sourceOfMessage(*message)
		if source.Kind == llm.SourceUser && source.RPCID != "" {
			if uploads, ok := cordis.Get(c.ctx, fileupload.Key); ok && uploads != nil {
				uploads.RetirePrompt(live, source.RPCID)
			}
		}
	case QueueActionSteer:
		if _, err := inbox.Remove(request.ItemID); err != nil {
			return SessionUpdateQueueValue{}, err
		}
		if err := live.Steer(*message); err != nil {
			return SessionUpdateQueueValue{}, err
		}
	default:
		return SessionUpdateQueueValue{}, gateway.NewRemoteError(
			"gateway/bad-request", fmt.Sprintf("unknown queue action %q", request.Action.Kind), map[string]any{})
	}
	return SessionUpdateQueueValue{Accepted: true}, nil
}

// Cancel cancels one live ordinary Agent while retaining pending inbox work.
func (c *SessionCommandController) Cancel(request SessionCancelRequest) (SessionCancelValue, error) {
	registry, ok := cordis.Get(c.ctx, agent.Key)
	if !ok || registry == nil {
		return SessionCancelValue{}, gateway.NewRemoteError("session/not-found",
			fmt.Sprintf("session %q not found (not attached)", request.SessionID),
			map[string]any{"sessionId": string(request.SessionID)})
	}
	live, found := registry.Get(request.SessionID)
	if !found {
		return SessionCancelValue{}, gateway.NewRemoteError("session/not-found",
			fmt.Sprintf("session %q not found (not attached)", request.SessionID),
			map[string]any{"sessionId": string(request.SessionID)})
	}
	if HasApiSessionSubagentOwner(live.Session().Header()) {
		return SessionCancelValue{}, apiSessionSubagentOwnershipError(request.SessionID)
	}
	if err := live.Cancel(session.AgentCancelCause{Kind: "user"}, &agent.CancelOptions{KeepInbox: true}); err != nil {
		return SessionCancelValue{}, err
	}
	return SessionCancelValue{Accepted: true}, nil
}

// modelInfoFor resolves one model's request metadata: the substituted seam
// when a test replaced it, otherwise the composed `llm` runtime. ok=false when
// neither is composed, which skips modality validation as before.
func (c *SessionCommandController) modelInfoFor(provider, model string) (llm.LlmResolvedModelInfo, bool, error) {
	if c.modelInfo != nil {
		info, err := c.modelInfo(provider, model)
		return info, true, err
	}
	runtime, ok := cordis.Get(c.ctx, llm.Key)
	if !ok || runtime == nil {
		return llm.LlmResolvedModelInfo{}, false, nil
	}
	info, err := runtime.ResolveModelInfo(context.Background(), provider, model)
	return info, true, err
}

// admitContent admits one prompt's images: the substituted seam when a test
// replaced it, otherwise the attachment store's own admission.
func (c *SessionCommandController) admitContent(
	store attachment.AttachmentStore, parts []attachment.AttachmentAdmissionPart,
) ([]llm.ContentBlock, error) {
	if c.admitPrompt != nil {
		return c.admitPrompt(store, parts)
	}
	return admissionToBlocks(store, parts)
}

// resolveAgent resolves one ordinary Session to its live Agent.
func (c *SessionCommandController) resolveAgent(sessionID session.SessionID) (agent.Agent, error) {
	found := c.agents.ResolveAgent(sessionID)
	if found.Error != nil {
		return nil, found.Error
	}
	return found.Agent, nil
}

// hasPromptRequest recovers first input acceptance from unseen log entries.
func (c *SessionCommandController) hasPromptRequest(s *session.Session, requestID SessionRequestID) bool {
	c.mu.Lock()
	receipts, ok := c.receipts[s]
	if !ok {
		receipts = &promptReceipts{messages: map[llm.MessageID]bool{}, requests: map[SessionRequestID]bool{}}
		c.receipts[s] = receipts
	}
	c.mu.Unlock()
	if receipts.offset != s.Seq() {
		for _, event := range s.SnapshotEvents(receipts.offset, -1) {
			if event.Type != agent.EventInboxSpliced && event.Type != session.EventUserMessage {
				continue
			}
			var messages []llm.Message
			switch event.Type {
			case agent.EventInboxSpliced:
				spliced, err := session.DecodeData[agent.InboxSplicedData](event)
				if err != nil {
					continue
				}
				messages = spliced.Inserted
			default:
				message, err := session.DecodeData[llm.Message](event)
				if err != nil {
					continue
				}
				messages = []llm.Message{message}
			}
			for _, message := range messages {
				if receipts.messages[message.ID] {
					continue
				}
				receipts.messages[message.ID] = true
				// A copied input is not a new request in the child, even if
				// later reinserted there.
				if int(event.Seq) < int(s.InheritedEventCount()) {
					continue
				}
				source := sourceOfMessage(message)
				if source.Kind == llm.SourceUser || source.Kind == "retry" {
					if source.RPCID != "" {
						receipts.requests[source.RPCID] = true
					}
				}
			}
		}
		receipts.offset = s.Seq()
	}
	return receipts.requests[requestID]
}

func (c *SessionCommandController) continuationEnding(s *session.Session) *session.SessionSeq {
	projections, ok := cordis.Get(c.ctx, sp.Key)
	if !ok || projections == nil {
		return nil
	}
	state, found := projections.StateOf(s, ProjectionKeyConversationContinuation)
	if !found {
		return nil
	}
	if value, ok := state.(*continuationState); ok {
		return value.Ending
	}
	return nil
}

func (c *SessionCommandController) requireModel(provider, model string) error {
	runtime, ok := cordis.Get(c.ctx, llm.Key)
	if !ok || runtime == nil {
		return gateway.NewRemoteError("session/model-unavailable",
			"Select an available model before sending a message.",
			map[string]any{"provider": provider, "model": model})
	}
	available, err := runtime.IsModelInCatalog(provider, model)
	if err != nil {
		return gateway.NewRemoteError("session/model-unavailable", errorText(err),
			map[string]any{"provider": provider, "model": model})
	}
	if !available {
		return gateway.NewRemoteError("session/model-unavailable",
			"Select an available model before sending a message.",
			map[string]any{"provider": provider, "model": model})
	}
	return nil
}

// resolvePromptFileReceipts replaces each file part with the file or image its
// staged receipt names.
func (c *SessionCommandController) resolvePromptFileReceipts(
	live agent.Agent,
	content []PromptContentPart,
) ([]attachment.AttachmentAdmissionPart, []string, error) {
	uploads, _ := cordis.Get(c.ctx, fileupload.Key)
	receiptIDs := make([]string, 0, len(content))
	seen := map[string]bool{}
	resolved := make([]attachment.AttachmentAdmissionPart, 0, len(content))
	for _, part := range content {
		admission := attachment.AttachmentAdmissionPart{
			Type: part.Type, Text: part.Text, MediaType: part.MediaType, Data: part.Data, Name: part.Name,
		}
		if part.Type == attachment.PartFile {
			var staged fileupload.StagedAttachment
			found := false
			if uploads != nil {
				staged, found = uploads.Resolve(live, fileupload.FileUploadReceiptID(part.ReceiptID))
			}
			if !found {
				return nil, nil, gateway.NewRemoteError("session/attachment-invalid",
					"File was not uploaded for this session.", map[string]any{"reason": "FILE_NOT_STAGED"})
			}
			admission = stagedAttachmentPart(staged)
			if !seen[part.ReceiptID] {
				seen[part.ReceiptID] = true
				receiptIDs = append(receiptIDs, part.ReceiptID)
			}
		}
		resolved = append(resolved, admission)
	}
	return resolved, receiptIDs, nil
}

// subagentIdentity reads the `subagent` projection identity of a Session.
type subagentIdentity struct {
	Mode string
	Seq  session.SessionSeq
}

func (c *SessionCommandController) subagentIdentity(s *session.Session) (*subagentIdentity, error) {
	projections, ok := cordis.Get(c.ctx, sp.Key)
	if !ok || projections == nil {
		return nil, nil
	}
	state, found := projections.StateOf(s, "subagent")
	if !found {
		return nil, nil
	}
	value, ok := state.(map[string]any)
	if !ok {
		return nil, nil
	}
	identity := &subagentIdentity{}
	if mode, ok := value["mode"].(string); ok {
		identity.Mode = mode
	}
	if seq, ok := value["seq"].(float64); ok {
		identity.Seq = session.SessionSeq(seq)
	}
	return identity, nil
}

// workspaceLister is the subscription a fork uses to find the child's
// Workspace: the substituted seam or the composed workspace service.
func (c *SessionCommandController) workspaceLister() (workspaceListerPort, bool) {
	if c.workspaces != nil {
		return workspaceListerFunc(c.workspaces), true
	}
	registry, ok := cordis.Get(c.ctx, workspace.Key)
	if !ok || registry == nil {
		return nil, false
	}
	return registry, true
}

// workspaceListerPort is the one Workspace-registry operation a fork needs.
type workspaceListerPort interface {
	List() ([]workspace.Workspace, error)
}

// workspaceListerFunc adapts a function to workspaceListerPort.
type workspaceListerFunc func() ([]workspace.Workspace, error)

// List implements workspaceListerPort.
func (f workspaceListerFunc) List() ([]workspace.Workspace, error) { return f() }

// forkWorkspace finds the Workspace a forked child belongs with.
func (c *SessionCommandController) forkWorkspace(
	registry workspaceListerPort,
	source session.SessionHeader,
) (workspace.Workspace, error) {
	workspaces, err := registry.List()
	if err != nil {
		return nil, err
	}
	for _, candidate := range workspaces {
		for _, member := range candidate.SessionIDs() {
			if member == source.ID {
				return candidate, nil
			}
		}
	}
	// A subagent or side child that is not attached itself belongs with its
	// creator's Workspace.
	if source.ParentSession == "" {
		return nil, nil
	}
	query, ok := cordis.Get(c.ctx, sessionquery.Key)
	if !ok || query == nil {
		return nil, nil
	}
	lineage, err := query.TraceSession(context.Background(), source.ID)
	if err != nil {
		return nil, nil
	}
	for _, ancestor := range lineage.Ancestors {
		for _, candidate := range workspaces {
			for _, member := range candidate.SessionIDs() {
				if member == ancestor.Header.ID {
					return candidate, nil
				}
			}
		}
	}
	return nil, nil
}

// createForkChild creates the fork child through the creation seam, defaulting
// to the Agent registry the caller resolved.
func (c *SessionCommandController) createForkChild(
	owner cordis.Context,
	registry *agent.AgentRegistry,
	options agent.CreateAgentOptions,
) (*agent.AgentHandle, error) {
	if c.createAgent != nil {
		return c.createAgent(owner, options)
	}
	return registry.Create(owner, options)
}

// rejectCreation maps one creation failure to its stable Remote error.
func rejectCreation(err error) error {
	if remote := gateway.RemoteErrorOf(err); remote != nil {
		return err
	}
	var presetConflict *ApiSessionPresetConflict
	if errors.As(err, &presetConflict) {
		id := string(presetConflict.SessionID)
		return gateway.NewRemoteError("agent-preset/conflict", presetConflict.Error(), map[string]any{
			"sessionId": id, "requestedPreset": presetConflict.RequestedPreset,
		})
	}
	var cwdConflict *ApiSessionCwdConflict
	if errors.As(err, &cwdConflict) {
		details := map[string]any{
			"sessionId": string(cwdConflict.SessionID), "requestedCwd": cwdConflict.RequestedCwd,
		}
		if cwdConflict.ExistingCwd != "" {
			details["existingCwd"] = cwdConflict.ExistingCwd
		}
		return gateway.NewRemoteError("session/conflict", cwdConflict.Error(), details)
	}
	var ownership *ApiSessionSubagentOwnership
	if errors.As(err, &ownership) {
		return apiSessionSubagentOwnershipError(ownership.SessionID)
	}
	return gateway.NewRemoteError("gateway/internal", "failed to create session: "+fmt.Sprint(err), map[string]any{})
}

// BuildForkSeed copies an inclusive event prefix, marks its inherited cut,
// and closes its open tail with forked results and step/turn endings
// (DSH `buildForkSeed`).
func BuildForkSeed(events []session.SessionEvent, boundary session.SessionSeq) []session.SessionEvent {
	prefix := make([]session.SessionEvent, 0, int(boundary)+2)
	prefix = append(prefix, events[:int(boundary)+1]...)
	prefix = append(prefix, session.SessionEvent{
		Type: "session/end-seed",
		Seq:  boundary + 1,
		Time: events[int(boundary)].Time,
		Data: json.RawMessage(`{"inherited":true}`),
	})
	return append(prefix, session.OpenTurnClosers(prefix, session.CloseForked)...)
}

// latestCompletedPrefixBoundary resolves the omitted-`atSeq` default to the
// latest completed-turn prefix, including standalone events before the next
// turn begins.
func latestCompletedPrefixBoundary(events []session.SessionEvent) *session.SessionSeq {
	last := -1
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Type == session.EventTurnEnd {
			last = i
			break
		}
	}
	if last < 0 {
		return nil
	}
	boundary := events[last].Seq
	for _, next := range events[last+1:] {
		if next.Type == session.EventTurnStart {
			break
		}
		if next.Type == session.EventUserMessage {
			if op, err := surfaceOpKind(next); err == nil && op == "append" {
				break
			}
		}
		if next.Type == agent.EventInboxSpliced {
			break
		}
		boundary = next.Seq
	}
	return &boundary
}

// minInt returns the smaller of two ints.
func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// containsString reports whether values contains want.
func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
