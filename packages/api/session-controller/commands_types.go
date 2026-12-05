// Port of the command-surface subset of DSH
// packages/api/session-controller/src/types.ts: the request and result
// vocabulary of `session/create`, `selectModel`, `rename`, `fork`, `prompt`,
// `attachment`, `updateQueue`, `cancel`, `search` and
// `initializeDefaultModel`.

package sessioncontroller

import (
	"encoding/json"
	"strings"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/client/file-upload"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// SessionCreateRequest asks for a Session for a new conversation.
type SessionCreateRequest struct {
	// WorkspaceID is the Workspace the Session joins; exclusive with Cwd.
	WorkspaceID string `json:"workspaceId,omitempty"`
	// Cwd is the directory the Session owns when no Workspace is named.
	Cwd *string `json:"cwd,omitempty"`
	// SessionID is the blank Session to reuse, or the identity of a new
	// Session when none is stored under it.
	SessionID session.SessionID `json:"sessionId,omitempty"`
	// AgentPreset replaces a reused Session's recorded preset ("" = the
	// configured default).
	AgentPreset string `json:"agentPreset,omitempty"`
}

// SessionCreateValue is the Session creation response.
type SessionCreateValue struct {
	// SessionID is the created or reused Session, which may differ from the
	// requested one.
	SessionID session.SessionID `json:"sessionId"`
	// AgentPreset is the preset the Session runs, when a roster is composed.
	AgentPreset string `json:"agentPreset,omitempty"`
}

// SessionSelectModelRequest is one Session model-selection request.
type SessionSelectModelRequest struct {
	SessionID       session.SessionID `json:"sessionId"`
	Provider        string            `json:"provider"`
	Model           string            `json:"model"`
	ReasoningEffort string            `json:"reasoningEffort,omitempty"`
}

// SessionSelectModelValue is the accepted model selection.
type SessionSelectModelValue struct {
	Selected ModelSelection `json:"selected"`
}

// SessionRenameRequest is one Session rename request.
type SessionRenameRequest struct {
	SessionID session.SessionID `json:"sessionId"`
	Title     string            `json:"title"`
}

// SessionRenameValue is the normalized title and the durable event position
// that committed it.
type SessionRenameValue struct {
	Title string `json:"title"`
	Seq   int    `json:"seq"`
}

// SessionForkRequest forks one cold-readable exact event prefix.
type SessionForkRequest struct {
	SessionID session.SessionID `json:"sessionId"`
	// AtSeq is the exact inclusive source event seq; nil selects the latest
	// completed-turn prefix.
	AtSeq *int `json:"atSeq,omitempty"`
	// AllowMigration false asks the Host to check for required migration
	// before forking (nil = true).
	AllowMigration *bool `json:"allowMigration,omitempty"`
	// Origin is the durable classification of the child (`side` or "").
	Origin string `json:"origin,omitempty"`
}

// SessionForkValue is the identity of a newly forked Session.
type SessionForkValue struct {
	SessionID session.SessionID `json:"sessionId"`
}

// SessionPromptRequest is one prompt admission request.
type SessionPromptRequest struct {
	// RequestID is the client-minted identity persisted on the accepted inbox
	// input, including empty continuation.
	RequestID string            `json:"requestId"`
	SessionID session.SessionID `json:"sessionId"`
	// Mode is `queue` or `steer`.
	Mode string `json:"mode"`
	// Content is non-whitespace text or attachments; an empty array continues
	// an eligible failed idle Session.
	Content []PromptContentPart `json:"content"`
	// ClientTimeZone is the optional validated IANA zone name ("" = absent).
	ClientTimeZone string `json:"clientTimeZone,omitempty"`
}

// SessionPromptValue acknowledges that the Agent accepted the prompt.
type SessionPromptValue struct {
	Accepted bool `json:"accepted"`
}

// SessionAttachmentRequest reads one durable image.
type SessionAttachmentRequest struct {
	SessionID  session.SessionID             `json:"sessionId"`
	Attachment attachment.ImageAttachmentRef `json:"attachment"`
}

// SessionAttachmentValue is the durable reference and base64-encoded bytes.
type SessionAttachmentValue struct {
	// Attachment is the supplied reference after verification.
	Attachment attachment.ImageAttachmentRef `json:"attachment"`
	// Data is the canonical base64 encoding of the bytes.
	Data string `json:"data"`
}

// SessionUpdateQueueRequest mutates one still-pending queue occurrence.
type SessionUpdateQueueRequest struct {
	SessionID session.SessionID `json:"sessionId"`
	ItemID    llm.MessageID     `json:"itemId"`
	Action    QueueAction       `json:"action"`
}

// SessionUpdateQueueValue acknowledges that the mutation was applied.
type SessionUpdateQueueValue struct {
	Accepted bool `json:"accepted"`
}

// SessionCancelRequest cancels one active Agent turn.
type SessionCancelRequest struct {
	SessionID session.SessionID `json:"sessionId"`
}

// SessionCancelValue acknowledges that cancellation was requested.
type SessionCancelValue struct {
	Accepted bool `json:"accepted"`
}

// SessionSearchRequest is one literal message-content query.
type SessionSearchRequest struct {
	Query string `json:"query"`
}

// SessionSearchItem is one Session-content search result.
type SessionSearchItem struct {
	SessionID session.SessionID `json:"sessionId"`
	Snippet   string            `json:"snippet"`
}

// SessionSearchValue is the bounded search result.
type SessionSearchValue struct {
	Items   []SessionSearchItem `json:"items"`
	HasMore bool                `json:"hasMore"`
}

// SessionStateRequest addresses one passive state read or subscription.
type SessionStateRequest struct {
	SessionID session.SessionID `json:"sessionId"`
}

// SessionWaitRequest is the wait bounds and output window of one wait.
type SessionWaitRequest struct {
	SessionID session.SessionID `json:"sessionId"`
	// TimeoutMs is the wait bound; nil uses the fixed 30-second default.
	TimeoutMs *int `json:"timeoutMs,omitempty"`
	// AfterSeq is the exclusive output cursor (nil = -1).
	AfterSeq *int `json:"afterSeq,omitempty"`
	// MaxMessages is the positive assistant-record limit (nil = the history
	// budget).
	MaxMessages *int `json:"maxMessages,omitempty"`
}

// SessionQueuedItem is one pending live-Agent inbox item.
type SessionQueuedItem struct {
	ID        llm.MessageID `json:"id"`
	Placement string        `json:"placement"`
	RPCID     string        `json:"rpcId,omitempty"`
	Content   []any         `json:"content"`
}

// SessionPendingInput classifies pending forwarded Remote events.
type SessionPendingInput string

// Pending input kinds.
const (
	PendingApproval SessionPendingInput = "approval"
	PendingQuestion SessionPendingInput = "question"
	PendingOther    SessionPendingInput = "other"
)

// SessionState is one passive Session state sample.
type SessionState struct {
	Cursor       int                   `json:"cursor"`
	Active       bool                  `json:"active"`
	Running      bool                  `json:"running"`
	Queue        []SessionQueuedItem   `json:"queue"`
	PendingInput []SessionPendingInput `json:"pendingInput"`
}

// SessionWaitValue is one stopping condition with its state and output.
type SessionWaitValue struct {
	Reason string            `json:"reason"`
	State  SessionState      `json:"state"`
	Output SessionWaitOutput `json:"output"`
}

// trimSpace is JS `String.prototype.trim()`'s whitespace class.
func trimSpace(text string) string { return strings.TrimSpace(text) }

// selectionWire projects an Agent selection onto the wire type.
func selectionWire(selection agent.ModelSelection) ModelSelection {
	return ModelSelection{
		Provider: selection.Provider, Model: selection.Model,
		ReasoningEffort: string(selection.ReasoningEffort),
	}
}

// stagedAttachmentPart converts one resolved upload receipt to its admission
// part.
func stagedAttachmentPart(staged fileupload.StagedAttachment) attachment.AttachmentAdmissionPart {
	if staged.Image != nil {
		return attachment.AttachmentAdmissionPart{
			Type: attachment.PartImage, Image: staged.Image, EncodedBytes: staged.EncodedBytes,
		}
	}
	if staged.File != nil {
		return attachment.AttachmentAdmissionPart{Type: attachment.PartFile, File: staged.File}
	}
	return attachment.AttachmentAdmissionPart{Type: attachment.PartFile}
}

// admissionToBlocks admits one Host prompt and converts it to message content.
func admissionToBlocks(store attachment.AttachmentStore, parts []attachment.AttachmentAdmissionPart) ([]llm.ContentBlock, error) {
	admitted, err := attachment.AdmitPromptContent(store, parts)
	if err != nil {
		return nil, err
	}
	blocks := make([]llm.ContentBlock, 0, len(admitted))
	for _, part := range admitted {
		switch part.Type {
		case attachment.PartText:
			blocks = append(blocks, llm.TextBlock(part.Text))
		case attachment.PartImage:
			if part.Image != nil {
				blocks = append(blocks, llm.ImageBlock(*part.Image))
			}
		case attachment.PartFile:
			if part.File != nil {
				blocks = append(blocks, llm.FileBlock(*part.File))
			}
		}
	}
	return blocks, nil
}

// toUploadReceipts converts staged receipt ids to their upload identity.
func toUploadReceipts(receiptIDs []string) []fileupload.FileUploadReceiptID {
	out := make([]fileupload.FileUploadReceiptID, len(receiptIDs))
	for i, id := range receiptIDs {
		out[i] = fileupload.FileUploadReceiptID(id)
	}
	return out
}

// userMessageSource builds the durable message source of one prompt: the
// caller kind, its rpc identity, and the optional validated zone and
// principal, in DSH's literal member order.
func buildUserMessageSource(kind, rpcID, clientTimeZone string, principal *principalWire) llm.MessageSource {
	w := newObjectWriter()
	w.field("kind", kind)
	w.field("rpcId", rpcID)
	if clientTimeZone != "" {
		w.field("clientTimeZone", clientTimeZone)
	}
	if principal != nil {
		w.raw("principal", mustMarshalJSON(principal))
	}
	encoded, _ := w.bytes()
	return llm.MessageSource{Kind: kind, Raw: encoded}
}

// principalWire is one caller identity as the message source records it.
type principalWire struct {
	Kind string `json:"kind"`
}

// sourceOfMessage reads a durable message's source fields.
func sourceOfMessage(message llm.Message) llmSource {
	var decoded llmSource
	if message.Source.Raw != nil {
		_ = json.Unmarshal(message.Source.Raw, &decoded)
	}
	if decoded.Kind == "" {
		decoded.Kind = message.Source.Kind
	}
	return decoded
}

// marshalableUserMessage is the subset of a durable user message the
// continuation fold reads.
type marshalableUserMessage struct {
	Source  llmSource         `json:"source"`
	Content []json.RawMessage `json:"content"`
}

// turnEndPayload is the subset of a durable `turn/end` payload the
// continuation fold reads.
type turnEndPayload struct {
	Reason struct {
		Kind  string `json:"kind"`
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	} `json:"reason"`
}
