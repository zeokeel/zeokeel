// Port of DSH packages/session/session-turn-outline/src/projection.ts.
//
// A pure fold of `turn/start` boundaries, first human prompts, and final
// assistant responses into the whole-log turn outline. Previews are
// space-joined text blocks, collapsed whitespace, with an ellipsis when
// clipped; lengths count UTF-16 code units as DSH does.

package sessionturnoutline

import (
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf16"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// PromptPreviewLimit is the prompt budget: one rail-card line.
const PromptPreviewLimit = 50

// ResponsePreviewLimit is the response budget: three rail-card lines.
const ResponsePreviewLimit = 120

func units(text string) []uint16 { return utf16.Encode([]rune(text)) }

func fromUnits(u []uint16) string { return string(utf16.Decode(u)) }

func unitLen(text string) int { return len(units(text)) }

// isJSWhitespace is JavaScript's `\s` (and String#trim) set.
func isJSWhitespace(r rune) bool { return unicode.IsSpace(r) || r == 0xFEFF }

func collapse(text string) string {
	var b strings.Builder
	space := false
	for _, r := range text {
		if isJSWhitespace(r) {
			space = true
			continue
		}
		if space && b.Len() > 0 {
			b.WriteByte(' ')
		}
		space = false
		b.WriteRune(r)
	}
	return b.String()
}

// preview space-joins text blocks, collapses whitespace, and caps at limit
// with a trailing ellipsis when clipped.
func preview(content []llm.ContentBlock, limit int) string {
	text := ""
	unread := false
	for _, block := range content {
		if block.Type != "text" {
			continue
		}
		if unitLen(text) >= limit*2 {
			unread = true
			break
		}
		// Per-block bound: a single multi-megabyte block must not be
		// concatenated (and normalized) whole for a preview this short.
		blockUnits := units(block.Text)
		clipped := len(blockUnits) > limit*2
		chunk := block.Text
		if clipped {
			chunk = fromUnits(blockUnits[:limit*2])
		}
		if text == "" {
			text = chunk
		} else {
			text += " " + chunk
		}
		if clipped {
			unread = true
			break
		}
	}
	normalized := collapse(text)
	if u := units(normalized); len(u) > limit-1 {
		return strings.TrimRightFunc(fromUnits(u[:limit-1]), isJSWhitespace) + "…"
	}
	if unread {
		return normalized + "…"
	}
	return normalized
}

func validateEntries(turns []TurnOutlineEntry) error {
	previous := -1
	for _, entry := range turns {
		if entry.Turn < 0 || entry.Seq < 0 || unitLen(entry.Prompt) > PromptPreviewLimit || unitLen(entry.Response) > ResponsePreviewLimit {
			return errors.New("invalid turn outline entry")
		}
		if entry.Turn <= previous {
			return errors.New("turn outline entries must be strictly increasing by turn")
		}
		previous = entry.Turn
	}
	return nil
}

var emptyOutline = &TurnOutlineState{Turns: []TurnOutlineEntry{}, Draft: ""}

type userMessageData struct {
	Content []llm.ContentBlock `json:"content"`
	Source  struct {
		Kind string `json:"kind"`
	} `json:"source"`
}

func applyOutline(state *TurnOutlineState, event session.SessionEvent) *TurnOutlineState {
	switch event.Type {
	case session.EventTurnStart:
		data, err := session.DecodeData[session.TurnStartData](event)
		if err != nil {
			return state
		}
		// Order guard: a boundary that does not advance the turn number keeps the outline sorted.
		if n := len(state.Turns); n > 0 && data.Turn <= state.Turns[n-1].Turn {
			return state
		}
		turns := append(slices.Clone(state.Turns), TurnOutlineEntry{Turn: data.Turn, Seq: event.Seq})
		return &TurnOutlineState{Turns: turns, Draft: ""}
	case session.EventUserMessage:
		// Only the newest turn can still be waiting for its opening human prompt.
		data, err := session.DecodeData[userMessageData](event)
		if err != nil || data.Source.Kind != "user" {
			return state
		}
		n := len(state.Turns)
		if n == 0 || state.Turns[n-1].Prompt != "" {
			return state
		}
		prompt := preview(data.Content, PromptPreviewLimit)
		if prompt == "" {
			return state
		}
		turns := slices.Clone(state.Turns)
		turns[n-1].Prompt = prompt
		return &TurnOutlineState{Turns: turns, Draft: state.Draft}
	case session.EventAssistantMessage:
		// Newest text-bearing message wins; the buffer commits at turn/end.
		data, err := session.DecodeData[session.AssistantMessageData](event)
		if err != nil {
			return state
		}
		draft := preview(data.Message.Content, ResponsePreviewLimit)
		if draft == "" || draft == state.Draft {
			return state
		}
		return &TurnOutlineState{Turns: state.Turns, Draft: draft}
	case session.EventTurnEnd:
		if state.Draft == "" {
			return state
		}
		n := len(state.Turns)
		if n == 0 || state.Turns[n-1].Response == state.Draft {
			return &TurnOutlineState{Turns: state.Turns, Draft: ""}
		}
		turns := slices.Clone(state.Turns)
		turns[n-1].Response = state.Draft
		return &TurnOutlineState{Turns: turns, Draft: ""}
	}
	return state
}

// TurnOutlineProjectionDefinition is the `turnOutline` unit registered on
// `sessionProjections`.
var TurnOutlineProjectionDefinition = sp.ProjectionDefinition[*TurnOutlineState]{
	Key:          "turnOutline",
	StateVersion: 2,
	StateSchema: sp.DecodeJSONState(func(state *TurnOutlineState) error {
		if state == nil || state.Turns == nil || unitLen(state.Draft) > ResponsePreviewLimit {
			return errors.New("invalid turnOutline state")
		}
		return validateEntries(state.Turns)
	}),
	Init:  func(session.SessionHeader, session.SessionLogOffset) *TurnOutlineState { return emptyOutline },
	Apply: applyOutline,
	Wire: &sp.Wire[*TurnOutlineState]{
		ViewSchema: func(view any) error {
			turns, ok := view.([]TurnOutlineEntry)
			if !ok {
				return errors.New("invalid turnOutline view")
			}
			return validateEntries(turns)
		},
		View:      func(state *TurnOutlineState) any { return state.Turns },
		NoSummary: true,
	},
}
