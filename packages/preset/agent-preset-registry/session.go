// Port of DSH packages/preset/agent-preset-registry/src/session.ts: the
// session-log record of which preset a session actually runs.
//
// The creation header names the preset a session STARTED with; a blank
// session may still change preset, recorded by `agent-preset/selected`.
// Reconstruction reads the `agentPreset` Session projection, never the
// header alone.

package agentpresetregistry

import (
	"encoding/json"
	"errors"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// SelectedEventType is the `agent-preset/selected` session event: the
// session's agent preset was chosen after creation, while still blank.
const SelectedEventType = "agent-preset/selected"

// ProjectionKey is the `agentPreset` SessionProjectionMap key: the preset the
// Session runs, or null when the deployment composes none.
const ProjectionKey = "agentPreset"

// SelectedData is the `agent-preset/selected` payload.
type SelectedData struct {
	AgentPreset string `json:"agentPreset"`
}

func decodeAgentPresetState(raw json.RawMessage) (*string, error) {
	var state any
	if err := json.Unmarshal(raw, &state); err != nil {
		return nil, err
	}
	switch v := state.(type) {
	case nil:
		return nil, nil
	case string:
		return &v, nil
	}
	return nil, errors.New("agentPreset: expected a string or null")
}

// AgentPresetProjectionDefinition is the current Session preset, initialized
// from its header and advanced by selection events (state nil = null).
func AgentPresetProjectionDefinition() sessionprojection.ProjectionDefinition[*string] {
	return sessionprojection.ProjectionDefinition[*string]{
		Key:          ProjectionKey,
		StateSchema:  decodeAgentPresetState,
		StateVersion: 1,
		Init: func(header session.SessionHeader, _ session.SessionLogOffset) *string {
			if header.AgentPreset == "" {
				return nil
			}
			value := header.AgentPreset
			return &value
		},
		Apply: func(state *string, event session.SessionEvent) *string {
			if event.Type != SelectedEventType {
				return state
			}
			data, err := session.DecodeData[SelectedData](event)
			if err != nil {
				return state
			}
			return &data.AgentPreset
		},
		Wire: &sessionprojection.Wire[*string]{
			ViewSchema: func(view any) error {
				switch view.(type) {
				case nil, string:
					return nil
				}
				return errors.New("agentPreset: expected a string or null")
			},
			View: func(state *string) any {
				if state == nil {
					return nil
				}
				return *state
			},
		},
	}
}
