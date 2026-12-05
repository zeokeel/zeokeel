// Port of DSH packages/experimental/read-aloud/src/message.ts.
//
// Windowed reads of one assistant message from a stored Session log.

package readaloud

import (
	"context"
	"strings"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
)

// window is the number of events read per storage call while searching for a
// message.
const window = 256

// StoredReply is an assistant message's visible text and where its event
// sits in the log.
type StoredReply struct {
	Seq int
	// Markdown is the message's text blocks joined in order, as the copy
	// action copies them.
	Markdown string
}

func member(value sf.Value, key string) sf.Value {
	object, ok := sf.AsObject(value)
	if !ok {
		return sf.Undefined
	}
	return object.At(key)
}

func replyIn(events []session.SessionEvent, messageID string) *StoredReply {
	for _, event := range events {
		message := member(event.Data, "message")
		if id, _ := sf.AsString(member(message, "id")); event.Type != session.EventAssistantMessage || id != messageID {
			continue
		}
		var markdown strings.Builder
		content, _ := sf.AsArray(member(message, "content"))
		for _, block := range content {
			if kind, _ := sf.AsString(member(block, "type")); kind == "text" {
				text, _ := sf.AsString(member(block, "text"))
				markdown.WriteString(text)
			}
		}
		return &StoredReply{Seq: int(event.Seq), Markdown: markdown.String()}
	}
	return nil
}

// FindReply finds an assistant message by identity. With a known log length
// (non-nil) the search runs from the newest window backward, because the
// reply being read is usually near the end; otherwise it runs forward until a
// short window ends the log. It returns nil when the log holds no assistant
// message with that identity.
func FindReply(signal context.Context, handle sessionpersistence.SessionHandle, messageID string, length *int) (*StoredReply, error) {
	read := func(offset, count int) ([]session.SessionEvent, error) {
		if signal.Err() != nil {
			return nil, context.Cause(signal)
		}
		result, err := handle.Read(signal, offset, count)
		if err != nil {
			return nil, err
		}
		return result.Events, nil
	}
	if length != nil {
		for stop := *length; stop > 0; stop -= window {
			from := max(0, stop-window)
			events, err := read(from, stop-from)
			if err != nil {
				return nil, err
			}
			if found := replyIn(events, messageID); found != nil {
				return found, nil
			}
		}
		return nil, nil
	}
	for from := 0; ; from += window {
		events, err := read(from, window)
		if err != nil {
			return nil, err
		}
		found := replyIn(events, messageID)
		if found != nil || len(events) < window {
			return found, nil
		}
	}
}

// ReplyAt reads the assistant message stored at one sequence number; nil when
// that event is not the named assistant message.
func ReplyAt(signal context.Context, handle sessionpersistence.SessionHandle, messageID string, seq int) (*StoredReply, error) {
	if signal.Err() != nil {
		return nil, context.Cause(signal)
	}
	result, err := handle.Read(signal, seq, 1)
	if err != nil {
		return nil, err
	}
	return replyIn(result.Events, messageID), nil
}
