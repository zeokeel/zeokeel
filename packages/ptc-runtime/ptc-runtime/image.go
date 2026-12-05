// Port of DSH packages/ptc-runtime/ptc-runtime/src/image.ts.
//
// Image values carried by program bindings and explicit inspection output.

package ptcruntime

import "github.com/zeokeel/zeokeel/packages/attachment/attachment"

// PtcImage is a stored image readable from the program's execution
// environment. Treat it as immutable.
type PtcImage struct {
	// Path is the absolute attachment file path readable in the execution world.
	Path string `json:"path"`
	// Attachment is the stored image selected when the program inspects this value.
	Attachment attachment.ImageAttachmentRef `json:"attachment"`
}

// NewPtcImage describes one immutable image file in the execution world.
func NewPtcImage(path string, ref attachment.ImageAttachmentRef) *PtcImage {
	return &PtcImage{Path: path, Attachment: ref}
}
