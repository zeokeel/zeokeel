// Port of DSH packages/session-query/session-query/src/list-metadata.ts:
// the session-list metadata projection definition registered by
// SessionQueryEngine.

package sessionquery

import (
	"encoding/json"
	"errors"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

type userMessageSource struct {
	Source struct {
		Kind string `json:"kind"`
	} `json:"source"`
}

// applySessionListMetadata advances blankness and human-prompt recency
// without retaining history; an unchanged fold keeps the same state pointer.
func applySessionListMetadata(state *SessionListMetadata, event session.SessionEvent) *SessionListMetadata {
	blank := state.Blank && event.Type != session.EventTurnStart
	lastPromptAt := state.LastPromptAt
	if event.Type == session.EventUserMessage {
		if data, err := session.DecodeData[userMessageSource](event); err == nil && data.Source.Kind == "user" {
			at := event.Time
			lastPromptAt = &at
		}
	}
	sameTime := (lastPromptAt == nil && state.LastPromptAt == nil) ||
		(lastPromptAt != nil && state.LastPromptAt != nil && *lastPromptAt == *state.LastPromptAt)
	if blank == state.Blank && sameTime {
		return state
	}
	return &SessionListMetadata{Blank: blank, LastPromptAt: lastPromptAt}
}

// decodeListMetadata is the zod state schema: `blank` a boolean and
// `lastPromptAt` a number or null, both required.
func decodeListMetadata(raw json.RawMessage) (*SessionListMetadata, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return nil, errors.New("invalid sessionListMetadata state")
	}
	var state SessionListMetadata
	blank, hasBlank := fields["blank"]
	last, hasLast := fields["lastPromptAt"]
	if !hasBlank || !hasLast || json.Unmarshal(blank, &state.Blank) != nil {
		return nil, errors.New("invalid sessionListMetadata state")
	}
	if string(last) != "null" {
		var at float64
		if json.Unmarshal(last, &at) != nil {
			return nil, errors.New("invalid sessionListMetadata state")
		}
		value := int64(at)
		state.LastPromptAt = &value
	}
	return &state, nil
}

func validListMetadata(view any) error {
	if _, ok := view.(*SessionListMetadata); ok {
		return nil
	}
	return NewSessionQueryError("invalid sessionListMetadata view", CodeCorruptSession, nil)
}

// SessionListMetadataDefinition is blankness and the latest human-prompt
// time folded per Session; persisted at state version 1.
var SessionListMetadataDefinition = sp.ProjectionDefinition[*SessionListMetadata]{
	Key:         "sessionListMetadata",
	StateSchema: decodeListMetadata,
	Init: func(session.SessionHeader, session.SessionLogOffset) *SessionListMetadata {
		return &SessionListMetadata{Blank: true}
	},
	Apply: applySessionListMetadata,
	Wire: &sp.Wire[*SessionListMetadata]{
		ViewSchema: validListMetadata,
		View:       func(state *SessionListMetadata) any { return state },
	},
	StateVersion: 1,
}
