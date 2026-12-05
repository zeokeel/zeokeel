// Port of DSH packages/feedback/message-feedback/src/types.ts.
//
// Public request, value, and failure vocabulary for per-message feedback.

package messagefeedback

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/zeokeel/zeokeel/packages/core/session"
	commandfeedback "github.com/zeokeel/zeokeel/packages/feedback/command-feedback"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// MessageFeedbackVersion is the opaque compare-and-set token for one exact
// feedback item revision.
type MessageFeedbackVersion string

// MessageFeedbackRating is the human's overall judgment of one assistant message.
type MessageFeedbackRating string

// Ratings.
const (
	RatingPositive MessageFeedbackRating = "positive"
	RatingNegative MessageFeedbackRating = "negative"
)

// UnmarshalJSON accepts only the literal union (strict Remote codec).
func (r *MessageFeedbackRating) UnmarshalJSON(data []byte) error {
	var value string
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	if value != string(RatingPositive) && value != string(RatingNegative) {
		return fmt.Errorf("invalid feedback rating %q", value)
	}
	*r = MessageFeedbackRating(value)
	return nil
}

// Session events (log-only; never enter model history).
const (
	// EventMessagePut is a material creation or edit.
	EventMessagePut = "feedback/message-put"
	// EventMessageDelete is a material deletion; earlier ratings and notes
	// remain in the log.
	EventMessageDelete = "feedback/message-delete"
)

// EventCommitted is the `feedback/committed` parallel event: a durable cold
// feedback mutation, observed without publishing a live Session. Its single
// argument is a borrowed sessionpersistence.SessionInspection.
const EventCommitted = "feedback/committed"

// MessageFeedbackItem is one current feedback value and its opaque mutation
// token, in DSH field order.
type MessageFeedbackItem struct {
	// MessageID is the stable identity of the assistant message.
	MessageID llm.MessageID `json:"messageId"`
	// Rating is the overall positive or negative judgment.
	Rating MessageFeedbackRating `json:"rating"`
	// Note is the optional explanation, preserved verbatim.
	Note *string `json:"note,omitempty"`
	// Category is the category the human filed the judgment under.
	Category *commandfeedback.FeedbackCategory `json:"category,omitempty"`
	// Version is replaced by every material create or update.
	Version MessageFeedbackVersion `json:"version"`
	// CreatedAt is the Host-assigned creation time (Unix ms).
	CreatedAt int64 `json:"createdAt"`
	// UpdatedAt is the Host-assigned time of the most recent material update.
	UpdatedAt int64 `json:"updatedAt"`
}

// MessageFeedbackPut is the `feedback/message-put` payload.
type MessageFeedbackPut struct {
	SessionID session.SessionID   `json:"sessionId"`
	Item      MessageFeedbackItem `json:"item"`
}

// MessageFeedbackDelete is the `feedback/message-delete` payload.
type MessageFeedbackDelete struct {
	SessionID session.SessionID `json:"sessionId"`
	MessageID llm.MessageID     `json:"messageId"`
}

// MessageFeedbackListRequest reads all feedback of one persisted Session.
type MessageFeedbackListRequest struct {
	SessionID session.SessionID `json:"sessionId"`
}

// MessageFeedbackListValue is the current feedback of one Session, in
// first-creation order.
type MessageFeedbackListValue struct {
	Items []MessageFeedbackItem `json:"items"`
}

// MessageFeedbackPutRequest creates or replaces feedback for one assistant
// message.
type MessageFeedbackPutRequest struct {
	SessionID session.SessionID                 `json:"sessionId"`
	MessageID llm.MessageID                     `json:"messageId"`
	Rating    MessageFeedbackRating             `json:"rating"`
	Note      *string                           `json:"note,omitempty"`
	Category  *commandfeedback.FeedbackCategory `json:"category,omitempty"`
	// IfVersion is the observed item version, nil (JSON null) to require
	// that no item exists.
	IfVersion *MessageFeedbackVersion `json:"ifVersion"`
}

// UnmarshalJSON enforces the required members of the strict codec
// (`ifVersion` must be present, possibly null).
func (r *MessageFeedbackPutRequest) UnmarshalJSON(data []byte) error {
	type plain MessageFeedbackPutRequest
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	for _, key := range []string{"sessionId", "messageId", "rating", "ifVersion"} {
		if _, ok := fields[key]; !ok {
			return fmt.Errorf("messageFeedback.put: %s is required", key)
		}
	}
	return json.Unmarshal(data, (*plain)(r))
}

// MessageFeedbackDeleteRequest deletes feedback for one message after
// observing its current version.
type MessageFeedbackDeleteRequest struct {
	SessionID session.SessionID      `json:"sessionId"`
	MessageID llm.MessageID          `json:"messageId"`
	IfVersion MessageFeedbackVersion `json:"ifVersion"`
}

// MessageFeedbackDeleteValue is the idempotent deletion acknowledgement.
type MessageFeedbackDeleteValue struct {
	// Absent is always true.
	Absent bool `json:"absent"`
}

// Failure codes.
const (
	CodeSessionNotFound = "session-not-found"
	CodeTargetNotFound  = "target-not-found"
	CodeVersionConflict = "version-conflict"
	CodeNoteBlank       = "note-blank"
	CodeNoteTooLarge    = "note-too-large"
)

// MessageFeedbackFailure is one stable business failure (DSH
// `MessageFeedbackFailure` union, discriminated by Code). Only the members of
// Code's variant are serialized.
type MessageFeedbackFailure struct {
	Code      string
	SessionID session.SessionID
	MessageID llm.MessageID
	// Current is the authoritative current item of a version conflict (nil = null).
	Current     *MessageFeedbackItem
	MaxBytes    int
	ActualBytes int
}

// MarshalJSON writes the variant's members in DSH order.
func (f MessageFeedbackFailure) MarshalJSON() ([]byte, error) {
	switch f.Code {
	case CodeSessionNotFound:
		return json.Marshal(struct {
			Code      string            `json:"code"`
			SessionID session.SessionID `json:"sessionId"`
		}{f.Code, f.SessionID})
	case CodeTargetNotFound:
		return json.Marshal(struct {
			Code      string            `json:"code"`
			SessionID session.SessionID `json:"sessionId"`
			MessageID llm.MessageID     `json:"messageId"`
		}{f.Code, f.SessionID, f.MessageID})
	case CodeVersionConflict:
		return json.Marshal(struct {
			Code    string               `json:"code"`
			Current *MessageFeedbackItem `json:"current"`
		}{f.Code, f.Current})
	case CodeNoteBlank:
		return json.Marshal(struct {
			Code string `json:"code"`
		}{f.Code})
	case CodeNoteTooLarge:
		return json.Marshal(struct {
			Code        string `json:"code"`
			MaxBytes    int    `json:"maxBytes"`
			ActualBytes int    `json:"actualBytes"`
		}{f.Code, f.MaxBytes, f.ActualBytes})
	}
	return nil, errors.New("message-feedback: unknown failure code " + f.Code)
}

// MessageFeedbackResult is `{ok: true, value}` or `{ok: false, error}`.
type MessageFeedbackResult[T any] struct {
	OK    bool                    `json:"ok"`
	Value *T                      `json:"value,omitempty"`
	Error *MessageFeedbackFailure `json:"error,omitempty"`
}

// MessageFeedbackListResult is the `list` result.
type MessageFeedbackListResult = MessageFeedbackResult[MessageFeedbackListValue]

// MessageFeedbackPutResult is the `put` result.
type MessageFeedbackPutResult = MessageFeedbackResult[MessageFeedbackItem]

// MessageFeedbackDeleteResult is the `delete` result.
type MessageFeedbackDeleteResult = MessageFeedbackResult[MessageFeedbackDeleteValue]

func success[T any](value T) MessageFeedbackResult[T] {
	return MessageFeedbackResult[T]{OK: true, Value: &value}
}

func rejected[T any](failure MessageFeedbackFailure) MessageFeedbackResult[T] {
	return MessageFeedbackResult[T]{Error: &failure}
}
