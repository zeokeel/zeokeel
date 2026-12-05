// Port of DSH packages/core/agent/src/model-selection.ts.
//
// Agent-owned model selection, its durable projection, and scoped switch
// notices.

package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// ModelSelectionProjectionKey is the `modelSelection` projection key.
const ModelSelectionProjectionKey = "modelSelection"

// ModelSelectionProjectionState is the durable model-selection state for one
// Session. An effort the adapter defaulted on a recorded request is omitted,
// so later requests resolve the default again instead of pinning it.
type ModelSelectionProjectionState struct {
	// LastUsed is the selection used by the latest recorded model request.
	LastUsed *ModelSelection `json:"lastUsed"`
	// Pending is a later recorded selection not yet used by a matching model
	// request.
	Pending *ModelSelection `json:"pending"`
}

// toSelection builds a detached selection, omitting an absent effort.
func toSelection(provider, model string, effort llm.ReasoningEffortID) *ModelSelection {
	return &ModelSelection{Provider: provider, Model: model, ReasoningEffort: effort}
}

// sameRoute compares provider and model without comparing reasoning effort.
func sameRoute(left, right *ModelSelection) bool {
	return left.Provider == right.Provider && left.Model == right.Model
}

// sameModelSelection compares complete selections, treating absent effort as
// its own value.
func sameModelSelection(left, right *ModelSelection) bool {
	return left == right || (left != nil && right != nil && sameRoute(left, right) && left.ReasoningEffort == right.ReasoningEffort)
}

// selectionOfHeader is the selection a recorded request used, omitting an
// effort the adapter defaulted.
func selectionOfHeader(header session.EpochHeader) *ModelSelection {
	effort := header.Config.ReasoningEffort
	if header.AdapterDefaults != nil && header.AdapterDefaults.ReasoningEffort {
		effort = ""
	}
	return toSelection(header.Config.Provider, header.Config.Model, effort)
}

func validateSelection(selection *ModelSelection) error {
	if selection == nil {
		return nil
	}
	if selection.Provider == "" || selection.Model == "" {
		return errors.New("modelSelection: provider and model must be non-empty strings")
	}
	return nil
}

// decodeModelSelectionState is the zod state schema: two nullable
// selections; a present reasoningEffort must be non-empty.
func decodeModelSelectionState(raw json.RawMessage) (*ModelSelectionProjectionState, error) {
	var shape struct {
		LastUsed json.RawMessage `json:"lastUsed"`
		Pending  json.RawMessage `json:"pending"`
	}
	if err := json.Unmarshal(raw, &shape); err != nil {
		return nil, err
	}
	state := &ModelSelectionProjectionState{}
	for _, field := range []struct {
		raw    json.RawMessage
		target **ModelSelection
	}{{shape.LastUsed, &state.LastUsed}, {shape.Pending, &state.Pending}} {
		if len(field.raw) == 0 {
			return nil, errors.New("modelSelection: missing selection field")
		}
		if string(field.raw) == "null" {
			continue
		}
		var members map[string]json.RawMessage
		if err := json.Unmarshal(field.raw, &members); err != nil {
			return nil, err
		}
		if effort, ok := members["reasoningEffort"]; ok && string(effort) == `""` {
			return nil, errors.New("modelSelection: reasoningEffort must be non-empty")
		}
		var selection ModelSelection
		if err := json.Unmarshal(field.raw, &selection); err != nil {
			return nil, err
		}
		if err := validateSelection(&selection); err != nil {
			return nil, err
		}
		*field.target = &selection
	}
	return state, nil
}

// ModelSelectionProjectionDefinition is the Session selection fold
// (stateVersion 3): recorded selections become the pending choice, and each
// request header retires a matching one. The wire view is
// {lastUsed, next: pending ?? lastUsed}.
func ModelSelectionProjectionDefinition() sessionprojection.ProjectionDefinition[*ModelSelectionProjectionState] {
	return sessionprojection.ProjectionDefinition[*ModelSelectionProjectionState]{
		Key:          ModelSelectionProjectionKey,
		StateVersion: 3,
		StateSchema:  decodeModelSelectionState,
		Init: func(session.SessionHeader, session.SessionLogOffset) *ModelSelectionProjectionState {
			return &ModelSelectionProjectionState{}
		},
		Apply: func(state *ModelSelectionProjectionState, event session.SessionEvent) *ModelSelectionProjectionState {
			if event.Type == EventModelSelection {
				data, err := session.DecodeData[ModelSelection](event)
				if err != nil {
					return state
				}
				if sameModelSelection(state.Pending, &data) {
					return state
				}
				return &ModelSelectionProjectionState{LastUsed: state.LastUsed, Pending: &data}
			}
			if event.Type != session.EventRequestHeader {
				return state
			}
			data, err := session.DecodeData[session.RequestHeaderData](event)
			if err != nil {
				return state
			}
			lastUsed := selectionOfHeader(data.Header)
			pending := state.Pending
			if sameModelSelection(state.Pending, lastUsed) {
				pending = nil
			}
			if sameModelSelection(state.LastUsed, lastUsed) && pending == state.Pending {
				return state
			}
			return &ModelSelectionProjectionState{LastUsed: lastUsed, Pending: pending}
		},
		Wire: &sessionprojection.Wire[*ModelSelectionProjectionState]{
			ViewSchema: func(view any) error {
				projection, ok := view.(ModelSelectionProjection)
				if !ok {
					return errors.New("modelSelection: invalid view")
				}
				if err := validateSelection(projection.LastUsed); err != nil {
					return err
				}
				return validateSelection(projection.Next)
			},
			View: func(state *ModelSelectionProjectionState) any {
				next := state.Pending
				if next == nil {
					next = state.LastUsed
				}
				return ModelSelectionProjection{LastUsed: state.LastUsed, Next: next}
			},
		},
	}
}

// AgentModel reads and records one Agent's model choices without resolving
// adapter defaults.
type AgentModel struct {
	readState func() *ModelSelectionProjectionState
	session   *session.Session
	options   *AgentOptions
}

// NewAgentModel builds the model access over the driver-owned reader of this
// Session's selection projection, the Session receiving durable selections,
// and the live route fallback used until a selection or request is recorded.
func NewAgentModel(readState func() *ModelSelectionProjectionState, s *session.Session, options *AgentOptions) *AgentModel {
	if options == nil {
		options = &AgentOptions{}
	}
	return &AgentModel{readState: readState, session: s, options: options}
}

// Current implements Model.
func (m *AgentModel) Current() *ModelSelection {
	if recorded := m.recordedSelection(); recorded != nil {
		detached := *recorded
		return &detached
	}
	if m.options.Provider != "" && m.options.Model != "" {
		return toSelection(m.options.Provider, m.options.Model, m.options.ReasoningEffort)
	}
	return nil
}

// Select implements Model.
func (m *AgentModel) Select(selection ModelSelection) error {
	if sameModelSelection(m.recordedSelection(), &selection) {
		return nil
	}
	_, err := m.session.Append(EventModelSelection, *toSelection(selection.Provider, selection.Model, selection.ReasoningEffort), nil)
	return err
}

func (m *AgentModel) recordedSelection() *ModelSelection {
	state := m.readState()
	if state == nil {
		return nil
	}
	if state.Pending != nil {
		return state.Pending
	}
	return state.LastUsed
}

// SourceModelSelection is the `model-selection` MessageSource kind
// (`{ kind: 'model-selection' } & ContextFormed`).
const SourceModelSelection = "model-selection"

func routeLabel(route, other ModelSelection) string {
	if route.Provider == other.Provider {
		return route.Model
	}
	return route.Provider + "/" + route.Model
}

func modelSwitchNotice(previous, selected ModelSelection) llm.Message {
	from := routeLabel(previous, selected)
	to := routeLabel(selected, previous)
	var source bytes.Buffer
	encoder := json.NewEncoder(&source)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(struct {
		Kind    string `json:"kind"`
		Form    string `json:"form"`
		Summary string `json:"summary"`
	}{SourceModelSelection, llm.ContextFormNotice, llm.BoundContextSummary(from + " → " + to)})
	return llm.CreateUserMessage(
		[]llm.ContentBlock{llm.TextBlock("[model changed: assistant turns above this point were generated by " + from + "; the session continues with " + to + "]")},
		llm.MessageSource{Kind: SourceModelSelection, Raw: bytes.TrimSpace(source.Bytes())},
	)
}

// sourceForm reads a context-formed source's `form` ("" when absent).
func sourceForm(source llm.MessageSource) string {
	if source.Raw == nil {
		return ""
	}
	var shape struct {
		Form *string `json:"form"`
	}
	if json.Unmarshal(source.Raw, &shape) != nil || shape.Form == nil {
		return ""
	}
	return *shape.Form
}

// InstallModelSelection adds a model-switch notice when the step's fixed
// route differs from the last request header. The notice follows the step's
// input and precedes any context snapshot, so it stays adjacent to the
// history it describes. Effort-only changes and empty no-request decisions
// add no notice; a failure before header persistence repeats it on the next
// step. Install in the selected Agent's unpublished setup scope. It returns
// the disposer of the scoped pre-step listener.
func InstallModelSelection(agentCtx cordis.Context) (*cordis.Disposer, error) {
	return OnPreStepPrepend(agentCtx, func(c context.Context, payload PreStepPayload, next func() (PreStepDecision, error)) (PreStepDecision, error) {
		decision, err := next()
		if err != nil || decision.Kind == DecisionReject || c.Err() != nil {
			return decision, err
		}
		// The loop skips an empty first step and an emptied offered continuation.
		if len(decision.Messages) == 0 && (payload.Step == 1 || len(payload.Messages) > 0) {
			return decision, nil
		}
		header := payload.Agent.Session().RequestHeader()
		if header == nil {
			return decision, nil
		}
		previous := ModelSelection{Provider: header.Config.Provider, Model: header.Config.Model}
		selected := payload.ModelSelection
		if selected.Provider == previous.Provider && selected.Model == previous.Model {
			return decision, nil
		}
		admitted := decision.Messages
		// Context snapshots (runtime, time, tmux) trail the input; the notice goes before the first one.
		at := len(admitted)
		for i, message := range admitted {
			if sourceForm(message.Source) == llm.ContextFormSnapshot {
				at = i
				break
			}
		}
		messages := make([]llm.Message, 0, len(admitted)+1)
		messages = append(messages, admitted[:at]...)
		messages = append(messages, modelSwitchNotice(previous, selected))
		messages = append(messages, admitted[at:]...)
		decision.Messages = messages
		return decision, nil
	})
}
