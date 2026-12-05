// Port of DSH packages/context/session-reference/src/projection.ts.
//
// Current-surface projection and byte-bounded rendering.

package sessionreference

import (
	"fmt"

	"github.com/zeokeel/zeokeel/packages/compaction/compaction"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	outputretention "github.com/zeokeel/zeokeel/packages/util/output-retention"
)

// ReferencedSessionData is the snapshot data serialized inside the untrusted
// prompt (field order as DSH).
type ReferencedSessionData struct {
	SessionID          string                       `json:"sessionId"`
	Label              string                       `json:"label"`
	Cwd                *string                      `json:"cwd"`
	CapturedThroughSeq *session.SessionSeq          `json:"capturedThroughSeq"`
	Conversation       []ReferencedConversationItem `json:"conversation"`
}

// ReferenceRetentionStats are the retention facts stored beside the durable
// context.
type ReferenceRetentionStats struct {
	Compacted        bool `json:"compacted"`
	OriginalMessages int  `json:"originalMessages"`
	RetainedMessages int  `json:"retainedMessages"`
	OmittedMessages  int  `json:"omittedMessages"`
	OmittedBytes     int  `json:"omittedBytes"`
	Truncated        bool `json:"truncated"`
}

// projectedItem is one conversation item plus its retention bookkeeping.
type projectedItem struct {
	ReferencedConversationItem
	checkpoint   bool
	originalText string
	omittedBytes int
}

// projectSessionConversation projects current user/assistant conversation
// while excluding tools, reasoning, and injected context.
func projectSessionConversation(snapshot *sessionquery.SessionSurfaceSnapshot) ([]projectedItem, error) {
	conversation := []projectedItem{}
	for _, event := range snapshot.Events {
		switch event.Type {
		case session.EventUserMessage:
			message, err := session.DecodeData[llm.Message](event)
			if err != nil {
				return nil, err
			}
			checkpoint := compaction.IsCompactCheckpointSource(message.Source)
			if !checkpoint && message.Source.Kind != llm.SourceUser {
				continue
			}
			text := llm.ExtractTextContent(message.Content, llm.ExtractTextOptions{Separator: "\n"})
			if text != "" {
				conversation = append(conversation, projectedItem{
					ReferencedConversationItem: ReferencedConversationItem{Role: "user", Text: text},
					checkpoint:                 checkpoint, originalText: text,
				})
			}
		case session.EventAssistantMessage:
			message, err := session.DecodeData[llm.Message](event)
			if err != nil {
				return nil, err
			}
			text := llm.ExtractTextContent(message.Content, llm.ExtractTextOptions{Separator: "\n"})
			if text != "" {
				conversation = append(conversation, projectedItem{
					ReferencedConversationItem: ReferencedConversationItem{Role: "assistant", Text: text},
					originalText:               text,
				})
			}
		case session.EventDeveloperMessage, session.EventSystemMessage, session.EventToolResult:
			// Excluded from the referenced surface.
		default:
			return nil, fmt.Errorf("unreachable variant in session-reference surface event: %q", event.Type)
		}
	}
	return conversation, nil
}

// RetainedReference is the full projection, the retained preview, and the
// retention stats of one source.
type RetainedReference struct {
	Data     ReferencedSessionData   `json:"data"`
	FullData ReferencedSessionData   `json:"fullData"`
	Stats    ReferenceRetentionStats `json:"stats"`
}

// RetainReferencedSession fits one projected snapshot into an exact rendered
// JSON-object byte cap. ok false means the fixed data cannot fit.
func RetainReferencedSession(snapshot *sessionquery.SessionSurfaceSnapshot, label string, maxBytes int) (RetainedReference, bool, error) {
	original, err := projectSessionConversation(snapshot)
	if err != nil {
		return RetainedReference{}, false, err
	}
	retained := make([]projectedItem, len(original))
	copy(retained, original)
	omittedMessages := 0
	droppedOmittedBytes := 0
	data := func() ReferencedSessionData {
		conversation := make([]ReferencedConversationItem, len(retained))
		for i, item := range retained {
			conversation[i] = ReferencedConversationItem{Role: item.Role, Text: item.Text}
		}
		var cwd *string
		if snapshot.Session.Cwd != "" {
			value := snapshot.Session.Cwd
			cwd = &value
		}
		return ReferencedSessionData{
			SessionID:          string(snapshot.Session.ID),
			Label:              label,
			Cwd:                cwd,
			CapturedThroughSeq: snapshot.CapturedThroughSeq,
			Conversation:       conversation,
		}
	}
	fullData := data()
	size := func() (int, error) {
		encoded, err := StringifyTagSafeJSON(data())
		if err != nil {
			return 0, err
		}
		return len(encoded), nil
	}

	for {
		current, err := size()
		if err != nil {
			return RetainedReference{}, false, err
		}
		if current <= maxBytes {
			break
		}
		newestIndex := len(retained) - 1
		dropIndex := -1
		for index, item := range retained {
			if !item.checkpoint && index != newestIndex {
				dropIndex = index
				break
			}
		}
		if dropIndex < 0 {
			break
		}
		removed := retained[dropIndex]
		retained = append(retained[:dropIndex], retained[dropIndex+1:]...)
		omittedMessages++
		droppedOmittedBytes += len(removed.originalText)
	}

	for {
		current, err := size()
		if err != nil {
			return RetainedReference{}, false, err
		}
		if current <= maxBytes {
			break
		}
		longestIndex, longestBytes := -1, 0
		for index, item := range retained {
			if bytes := len(item.Text); bytes > longestBytes {
				longestBytes, longestIndex = bytes, index
			}
		}
		if longestIndex < 0 || longestBytes == 0 {
			return RetainedReference{}, false, nil
		}
		overflow := current - maxBytes
		target := longestBytes - overflow
		if target < 0 {
			target = 0
		}
		item := retained[longestIndex]
		shortened, err := truncateWithNotice(item.originalText, target)
		if err != nil {
			return RetainedReference{}, false, err
		}
		if shortened.text == retained[longestIndex].Text {
			return RetainedReference{}, false, nil
		}
		retained[longestIndex] = item
		retained[longestIndex].Text = shortened.text
		retained[longestIndex].omittedBytes = shortened.omittedBytes
	}

	compacted := false
	for _, item := range original {
		if item.checkpoint {
			compacted = true
			break
		}
	}
	retainedOmittedBytes := 0
	for _, item := range retained {
		retainedOmittedBytes += item.omittedBytes
	}
	omittedBytes := retainedOmittedBytes + droppedOmittedBytes
	return RetainedReference{
		Data:     data(),
		FullData: fullData,
		Stats: ReferenceRetentionStats{
			Compacted:        compacted,
			OriginalMessages: len(original),
			RetainedMessages: len(retained),
			OmittedMessages:  omittedMessages,
			OmittedBytes:     omittedBytes,
			Truncated:        omittedMessages > 0 || omittedBytes > 0,
		},
	}, true, nil
}

// truncateWithNotice keeps a head/tail split of text that fits maxOutputBytes
// including the omission notice.
func truncateWithNotice(text string, maxOutputBytes int) (struct {
	text         string
	omittedBytes int
}, error) {
	if len(text) <= maxOutputBytes {
		return struct {
			text         string
			omittedBytes int
		}{text: text}, nil
	}
	best := struct {
		text         string
		omittedBytes int
	}{text: "", omittedBytes: len(text)}
	low, high := 0, maxOutputBytes
	for low <= high {
		retainedBytes := (low + high) / 2
		headBytes := (retainedBytes + 1) / 2
		tailBytes := retainedBytes / 2
		retainer, err := outputretention.NewTextRetainer(outputretention.TextRetentionStrategy{
			Kind: outputretention.TextHeadTail, HeadBytes: headBytes, TailBytes: tailBytes,
		})
		if err != nil {
			return best, err
		}
		retainer.PushString(text)
		result := retainer.Finish()
		if result.OmittedBytes.Kind != outputretention.OmittedExact {
			return best, fmt.Errorf("session-reference retention did not report exact omitted bytes")
		}
		omitted := result.OmittedBytes.Count
		candidate := fmt.Sprintf("%s\n[… omitted %d UTF-8 bytes …]", result.Text, omitted)
		if len(candidate) <= maxOutputBytes {
			best = struct {
				text         string
				omittedBytes int
			}{text: candidate, omittedBytes: omitted}
			low = retainedBytes + 1
		} else {
			high = retainedBytes - 1
		}
	}
	return best, nil
}
