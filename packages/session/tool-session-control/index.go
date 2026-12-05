// Port of DSH packages/session/tool-session-control/src/index.ts.
//
// Model-authored messages to ordinary Web Sessions with runtime-owned sender
// attribution.

package toolsessioncontrol

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	sessioncontroller "github.com/zeokeel/zeokeel/packages/api/session-controller"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
	"github.com/zeokeel/zeokeel/packages/workspace/workspace"
)

// Name is the Cordis plugin name.
const Name = "tool-session-control"

// Inject is DSH `inject = ['tools', 'sessionController', 'workspaceRegistry']`.
var Inject = []string{tools.ServiceName, sessioncontroller.ServiceName, workspace.ServiceName}

// ToolName is the model-facing tool name.
const ToolName = "session_send_message"

// SessionMessageErrorCode is a failure callers distinguish without parsing a
// display message.
type SessionMessageErrorCode = string

// The SessionMessageError codes.
const (
	// CodeSelf is a message addressed to the calling Session.
	CodeSelf SessionMessageErrorCode = "SESSION_MESSAGE_SELF"
	// CodeArchived is a message addressed to an archived Session.
	CodeArchived SessionMessageErrorCode = "SESSION_MESSAGE_ARCHIVED"
	// CodeSubagentOwned is a target owned by subagent routing instead of the
	// Web controller.
	CodeSubagentOwned SessionMessageErrorCode = "SESSION_MESSAGE_SUBAGENT_OWNED"
)

// AsyncSessionControllerErrorCode is the controller's subagent-ownership code.
const asyncSessionSubagentOwnedCode = "session/agent-busy"

// SessionMessageError is a rejection before the target inbox accepted the
// message; a retry repeats no accepted delivery.
type SessionMessageError struct {
	*dsherror.HarnessError
}

// Unwrap exposes the HarnessError so errors.As finds both layers.
func (e *SessionMessageError) Unwrap() error { return e.HarnessError }

// NewSessionMessageError builds a SessionMessageError.
func NewSessionMessageError(message string, code SessionMessageErrorCode, cause error) *SessionMessageError {
	return &SessionMessageError{dsherror.Named("SessionMessageError", message, code, cause)}
}

// SessionController is the subset of `ctx.sessionController` this tool uses
// (DSH `ApiSessionAgentController.resolveAgent`).
type SessionController interface {
	// ResolveAgent resolves or resumes one ordinary Session for a Host API
	// caller; Error is the stable Session-domain failure.
	ResolveAgent(id session.SessionID) sessioncontroller.ApiSessionAgentResult
}

// WorkspaceRegistry is the subset of `ctx.workspaceRegistry` this tool uses.
type WorkspaceRegistry interface {
	// ArchivedSessionIDs lists the Sessions currently archived.
	ArchivedSessionIDs() []session.SessionID
}

// SendArgs are the `session_send_message` arguments.
type SendArgs struct {
	SessionID string `json:"session_id"`
	Message   string `json:"message"`
}

// SendValue is the canonical output.
type SendValue struct {
	MessageID string `json:"message_id"`
}

// untilAborted stops waiting on shared work at cancellation; the operation
// itself keeps its owner. An error is the caller's cancellation cause.
func untilAborted[Value any](signal context.Context, operation func() Value) (Value, error) {
	var zero Value
	if signal == nil {
		return operation(), nil
	}
	if signal.Err() != nil {
		return zero, context.Cause(signal)
	}
	done := make(chan Value, 1)
	go func() { done <- operation() }()
	select {
	case value := <-done:
		return value, nil
	case <-signal.Done():
		return zero, context.Cause(signal)
	}
}

// agentMessageSource builds durable attribution for one relayed Session
// message (DSH's inline `{ kind: 'agent-message', form: 'relay',
// senderSessionId }` source).
func agentMessageSource(senderID session.SessionID) llm.MessageSource {
	encoded, err := json.Marshal(struct {
		Kind            string `json:"kind"`
		Form            string `json:"form"`
		SenderSessionID string `json:"senderSessionId"`
	}{Kind: "agent-message", Form: llm.ContextFormRelay, SenderSessionID: string(senderID)})
	if err != nil {
		encoded = []byte(`{"kind":"agent-message","form":"relay","senderSessionId":""}`)
	}
	return llm.MessageSource{Kind: "agent-message", Raw: json.RawMessage(encoded)}
}

// bindings are the two services the tool needs. A real composition resolves
// them by their DSH names; the suite passes the spec's fakes to apply()
// directly.
type bindings struct {
	controller SessionController
	registry   WorkspaceRegistry
}

// Plugin is the `tool-session-control` Loader row.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements cordis.PluginInject.
func (*Plugin) Inject() []string { return Inject }

// Activate registers `session_send_message` for a Web composition.
func (*Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	raw, ok := ctx.GetNamed(sessioncontroller.ServiceName)
	if !ok {
		return fmt.Errorf("tool-session-control: %s service is unavailable", sessioncontroller.ServiceName)
	}
	controller, ok := raw.(SessionController)
	if !ok {
		return fmt.Errorf("tool-session-control: %s does not expose resolveAgent", sessioncontroller.ServiceName)
	}
	raw, ok = ctx.GetNamed(workspace.ServiceName)
	if !ok {
		return fmt.Errorf("tool-session-control: %s service is unavailable", workspace.ServiceName)
	}
	registry, ok := raw.(WorkspaceRegistry)
	if !ok {
		return fmt.Errorf("tool-session-control: %s does not list archived Sessions", workspace.ServiceName)
	}
	return apply(ctx, bindings{controller: controller, registry: registry})
}

// apply registers the tool over resolved bindings.
func apply(ctx cordis.Context, bound bindings) error {
	service, ok := cordis.Get(ctx, tools.Key)
	if !ok {
		return errors.New("tool-session-control: tools service is unavailable")
	}
	assertUnarchived := func(id session.SessionID) error {
		for _, archived := range bound.registry.ArchivedSessionIDs() {
			if archived == id {
				return NewSessionMessageError(
					fmt.Sprintf("session %q is archived; unarchive it before sending a message", id),
					CodeArchived, nil)
			}
		}
		return nil
	}
	definition, err := tools.DefineTool(tools.DefineToolOptions[SendArgs, SendValue]{
		Name: ToolName,
		Description: "Send a message to an independent session. Use this tool only when the user explicitly asks you " +
			"to send a message to another session.",
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("session_id", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "The target session ID."}),
			tools.Prop("message", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "Nonblank message to deliver."}),
		},
		Output: tools.DefineToolOutput[SendArgs, SendValue]{
			Schema: tools.ValueSchemaSpec{
				Type: "object", AdditionalProperties: tools.Closed,
				Properties: tools.ParameterSchemaSpec{
					tools.Prop("message_id", tools.ValueSchemaSpec{Type: "string", Required: true}),
				},
			},
			Render: func(_ SendArgs, value SendValue) []llm.ContentBlock {
				encoded, err := json.Marshal(value)
				if err != nil {
					encoded = []byte(`{}`)
				}
				return []llm.ContentBlock{llm.TextBlock(string(encoded))}
			},
		},
		PresentCall: func(args SendArgs) tools.ToolCallView {
			return tools.GenericCallView{
				Title:    "Send message",
				Kind:     tools.KindOther,
				RawInput: args.SessionID,
				Content:  []llm.ContentBlock{llm.TextBlock(args.Message)},
			}
		},
		Execute: func(args SendArgs, exec *tools.ToolExecution) (SendValue, error) {
			caller := exec.Agent
			if caller == nil {
				return SendValue{}, tools.NewToolContextUnavailableError("session_send_message requires a calling agent", nil)
			}
			if strings.TrimSpace(args.Message) == "" {
				return SendValue{}, tools.NewToolArgsError([]string{"message must contain non-whitespace text"})
			}
			id := session.SessionID(args.SessionID)
			if id == caller.ID() {
				return SendValue{}, NewSessionMessageError("session_send_message requires another session", CodeSelf, nil)
			}
			if err := assertUnarchived(id); err != nil {
				return SendValue{}, err
			}
			// The controller shares one restoration among its callers and owns
			// the restored Agent.
			found, err := untilAborted(exec.Signal, func() sessioncontroller.ApiSessionAgentResult {
				return bound.controller.ResolveAgent(id)
			})
			if err != nil {
				return SendValue{}, err
			}
			if found.Error != nil {
				if found.Error.Code != asyncSessionSubagentOwnedCode {
					// DSH rethrows the RemoteError and the registry records its
					// code; protocol.RemoteError has no ErrorCode, so the Go port
					// wraps it in a HarnessError carrying the same name and code
					// with the RemoteError as its cause.
					return SendValue{}, dsherror.Named("RemoteError", found.Error.Message, found.Error.Code, found.Error)
				}
				return SendValue{}, NewSessionMessageError(
					fmt.Sprintf("session %q is not available to session_send_message", id),
					CodeSubagentOwned, found.Error)
			}
			if exec.Signal != nil && exec.Signal.Err() != nil {
				return SendValue{}, context.Cause(exec.Signal)
			}
			if err := assertUnarchived(id); err != nil {
				return SendValue{}, err
			}
			// The source is the agent-message kind dsh-subagent declares. The
			// prefix differs from send_message, whose `Agent <name>` senders
			// resolve only inside the recipient's subagent tree.
			message := llm.CreateUserMessage([]llm.ContentBlock{
				llm.TextBlock("Session " + string(caller.ID()) + " sent a message: "),
				llm.TextBlock(args.Message),
			}, agentMessageSource(caller.ID()))
			if found.Agent == nil {
				return SendValue{}, tools.NewToolContextUnavailableError("session_send_message requires a resolved agent", nil)
			}
			if err := found.Agent.Steer(message); err != nil {
				return SendValue{}, err
			}
			return SendValue{MessageID: string(message.ID)}, nil
		},
	})
	if err != nil {
		return err
	}
	_, err = service.Register(ctx, definition)
	return err
}
