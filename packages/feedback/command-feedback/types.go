// Port of DSH packages/feedback/command-feedback/src/types.ts.

package commandfeedback

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/zeokeel/zeokeel/packages/core/session"
)

// FeedbackCategory is one of the fixed feedback categories; the ids are
// durable log vocabulary.
type FeedbackCategory string

// UnmarshalJSON accepts only the fixed taxonomy (the strict Remote codec's
// literal union).
func (c *FeedbackCategory) UnmarshalJSON(data []byte) error {
	var value string
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	if !slices.Contains(FEEDBACK_CATEGORIES, FeedbackCategory(value)) {
		return fmt.Errorf("invalid feedback category %q", value)
	}
	*c = FeedbackCategory(value)
	return nil
}

// EventRecord is the `feedback/record` Session event: one recorded human
// remark, log-only, never entering model context or derived history.
const EventRecord = "feedback/record"

// FeedbackRecord is one recorded human remark about a Session. Both members
// are optional: a submission with neither still records that the human
// asked for the Session to be reviewed.
type FeedbackRecord struct {
	// Text is the free-text remark with surrounding whitespace removed;
	// never empty when present.
	Text *string `json:"text,omitempty"`
	// Category is the category the human filed the remark under.
	Category *FeedbackCategory `json:"category,omitempty"`
}

// SessionFeedbackRecordRequest records one Session-level remark through the
// Host Remote.
type SessionFeedbackRecordRequest struct {
	// SessionID is the live Session the remark describes.
	SessionID session.SessionID `json:"sessionId"`
	// Text is the free-text remark; blank text is recorded as absent.
	Text *string `json:"text,omitempty"`
	// Category is the category the human filed the remark under.
	Category *FeedbackCategory `json:"category,omitempty"`
}

// SessionFeedbackRecordValue is the stable postcondition of a recorded remark.
type SessionFeedbackRecordValue struct {
	// Recorded is always true: the remark is appended to the Session log.
	Recorded bool `json:"recorded"`
}

// SessionFeedbackSessionNotFound says no live Session carries the id.
type SessionFeedbackSessionNotFound struct {
	Code      string            `json:"code"`
	SessionID session.SessionID `json:"sessionId"`
}

// SessionFeedbackRecordResult is the `sessionFeedback.record` result:
// `{ok: true, value}` or `{ok: false, error}`.
type SessionFeedbackRecordResult struct {
	OK    bool                            `json:"ok"`
	Value *SessionFeedbackRecordValue     `json:"value,omitempty"`
	Error *SessionFeedbackSessionNotFound `json:"error,omitempty"`
}
