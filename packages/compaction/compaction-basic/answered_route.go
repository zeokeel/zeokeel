// Port of DSH packages/compaction/compaction-basic/src/answered-route.ts.
//
// Host-only Session projection of the route that produced the latest assistant
// message.

package compactionbasic

import (
	"encoding/json"
	"errors"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// KeyAnsweredRoute is the projection key.
const KeyAnsweredRoute = "compactionAnsweredRoute"

// AnsweredRoute is the provider/model pair recorded on the latest assistant
// message; nil before the first one.
type AnsweredRoute struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

// answeredRouteSchema validates a persisted answered-route row (strict object
// or null).
func answeredRouteSchema(raw json.RawMessage) (*AnsweredRoute, error) {
	if string(raw) == "null" {
		return nil, nil
	}
	fields, err := strictObject(raw, "provider", "model")
	if err != nil {
		return nil, err
	}
	route := &AnsweredRoute{}
	if err := json.Unmarshal(fields["provider"], &route.Provider); err != nil {
		return nil, errors.New("provider must be a string")
	}
	if err := json.Unmarshal(fields["model"], &route.Model); err != nil {
		return nil, errors.New("model must be a string")
	}
	return route, nil
}

// strictObject decodes raw into its members and rejects any other member.
func strictObject(raw json.RawMessage, keys ...string) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	allowed := map[string]bool{}
	for _, key := range keys {
		allowed[key] = true
	}
	for key := range fields {
		if !allowed[key] {
			return nil, errors.New("unrecognized key " + key)
		}
	}
	for _, key := range keys {
		if _, ok := fields[key]; !ok {
			return nil, errors.New(key + " is required")
		}
	}
	return fields, nil
}

// AnsweredRouteProjectionDefinition folds every `assistant/message` source. A
// request that ends without an assistant message leaves the state unchanged.
var AnsweredRouteProjectionDefinition = sp.ProjectionDefinition[*AnsweredRoute]{
	Key:          KeyAnsweredRoute,
	StateVersion: 1,
	StateSchema:  answeredRouteSchema,
	Init:         func(session.SessionHeader, session.SessionLogOffset) *AnsweredRoute { return nil },
	Apply: func(state *AnsweredRoute, event session.SessionEvent) *AnsweredRoute {
		if event.Type != session.EventAssistantMessage {
			return state
		}
		data, err := session.DecodeData[session.AssistantMessageData](event)
		if err != nil {
			return state
		}
		provider, model := data.Message.Source.Provider, data.Message.Source.Model
		if state != nil && state.Provider == provider && state.Model == model {
			return state
		}
		return &AnsweredRoute{Provider: provider, Model: model}
	},
}
