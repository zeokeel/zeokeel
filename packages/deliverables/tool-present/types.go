// Port of DSH packages/deliverables/tool-present/src/types.ts: durable file
// deliveries produced by the present tool.

package toolpresent

import "github.com/zeokeel/zeokeel/packages/llm/llm"

// EventPresented is the Session event type of a successful final present
// result, including nested calls.
const EventPresented = "deliverables/presented"

// PresentedFile is a declared filesystem file whose current contents remain
// at its source path.
type PresentedFile struct {
	// Path is the original absolute path or path relative to the Session
	// working directory (after execution: the resolved process path).
	Path string `json:"path"`
	// Description is the optional description supplied by the model (nil = absent).
	Description *string `json:"description,omitempty"`
}

// PresentedData is the `deliverables/presented` event payload.
type PresentedData struct {
	Turn   int             `json:"turn"`
	CallID llm.ToolCallID  `json:"callId"`
	Files  []PresentedFile `json:"files"`
}
