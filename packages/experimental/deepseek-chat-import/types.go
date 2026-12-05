// Port of DSH packages/experimental/deepseek-chat-import/src/types.ts.
//
// Browser-safe wire types of the DeepSeek chat export importer. JSON member
// order follows the DSH object literals that produce each value.

package deepseekchatimport

// CodeOwnerOnly is the Remote error code for a caller that is not the owner
// (details `{}`): only the owner may import.
const CodeOwnerOnly = "deepseekChatImport/owner-only"

// DeepseekChatImportFailureReason is why an import stopped as a whole.
type DeepseekChatImportFailureReason = string

// Failure reasons.
const (
	ReasonTooLarge           DeepseekChatImportFailureReason = "too-large"
	ReasonUnreadableArchive  DeepseekChatImportFailureReason = "unreadable-archive"
	ReasonMissingManifest    DeepseekChatImportFailureReason = "missing-manifest"
	ReasonMissingIndex       DeepseekChatImportFailureReason = "missing-index"
	ReasonUnsupportedVersion DeepseekChatImportFailureReason = "unsupported-version"
	ReasonNoConversations    DeepseekChatImportFailureReason = "no-conversations"
	ReasonWorkspaceNotFound  DeepseekChatImportFailureReason = "workspace-not-found"
	ReasonBusy               DeepseekChatImportFailureReason = "busy"
)

// DeepseekChatImportSkip is one conversation that was not imported.
type DeepseekChatImportSkip struct {
	// ConversationID is the conversation id from the export index, or the
	// entry name when the file could not be parsed.
	ConversationID string `json:"conversationId"`
	// Title is the title from the conversation file when it was parsed,
	// otherwise null.
	Title *string `json:"title"`
	// Reason is the English diagnostic naming the defect.
	Reason string `json:"reason"`
}

// DeepseekChatImportResult is the summary of one completed import.
type DeepseekChatImportResult struct {
	// WorkspaceID is the Workspace that received the imported Sessions.
	WorkspaceID string `json:"workspaceId"`
	// WorkspacePath is the canonical directory of that Workspace, the working
	// directory of every imported Session.
	WorkspacePath string `json:"workspacePath"`
	// SessionIDs are the imported Sessions, newest first by the export index.
	SessionIDs []string `json:"sessionIds"`
	// ConversationCount is the number of conversations the export index lists.
	ConversationCount int `json:"conversationCount"`
	// OmittedByLimit is the number of listed conversations no attempt reached.
	OmittedByLimit int `json:"omittedByLimit"`
	// Skipped are the chosen conversations that could not be imported.
	Skipped []DeepseekChatImportSkip `json:"skipped"`
}

// DeepseekChatImportLimits are the import limits the browser checks before
// uploading (the `deepseekChatImport/limits` result).
type DeepseekChatImportLimits struct {
	// MaxUploadBytes is the largest export archive, in bytes, one upload may
	// carry.
	MaxUploadBytes int `json:"maxUploadBytes"`
}

// DeepseekChatImportError is the failure half of a DeepseekChatImportResponse.
type DeepseekChatImportError struct {
	Reason  DeepseekChatImportFailureReason `json:"reason"`
	Message string                          `json:"message"`
}

// DeepseekChatImportResponse is the final outcome of one upload:
// `{ok: true, value}` or `{ok: false, error}`.
type DeepseekChatImportResponse struct {
	OK    bool                      `json:"ok"`
	Value *DeepseekChatImportResult `json:"value,omitempty"`
	Error *DeepseekChatImportError  `json:"error,omitempty"`
}

// DeepseekChatImportLine is one line of the upload route's
// `application/x-ndjson` answer: progress lines (`type: progress`, Done,
// Total) while Sessions are written, then exactly one outcome line
// (`type: outcome`, Outcome). A response that ends without an outcome line was
// interrupted.
type DeepseekChatImportLine struct {
	Type    string                      `json:"type"`
	Done    *int                        `json:"done,omitempty"`
	Total   *int                        `json:"total,omitempty"`
	Outcome *DeepseekChatImportResponse `json:"outcome,omitempty"`
}

// progressLine builds one progress line.
func progressLine(done, total int) DeepseekChatImportLine {
	return DeepseekChatImportLine{Type: "progress", Done: &done, Total: &total}
}

// outcomeLine builds one failure outcome line.
func outcomeLine(reason DeepseekChatImportFailureReason, message string) DeepseekChatImportLine {
	return DeepseekChatImportLine{Type: "outcome", Outcome: &DeepseekChatImportResponse{
		Error: &DeepseekChatImportError{Reason: reason, Message: message},
	}}
}

// successLine builds the successful outcome line.
func successLine(value DeepseekChatImportResult) DeepseekChatImportLine {
	return DeepseekChatImportLine{Type: "outcome", Outcome: &DeepseekChatImportResponse{OK: true, Value: &value}}
}
