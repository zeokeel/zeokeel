// Port of DSH packages/core/tool-registry-ptc/src/program-images.ts.
//
// Program images for tool values that reference their result images through
// `{ type: 'image', attachment }` entries, such as admitted MCP image blocks.

package toolregistryptc

import (
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
)

// SubstituteProgramImages replaces each image entry whose attachment is one
// of the finalized result images. Entries naming another attachment stay
// JSON. value is the canonical tool value decoded to Go JSON shapes (it is
// not modified); images are the image blocks of the finalized result
// content; image creates the program value for one finalized reference, or
// returns nil when the program cannot read it. The result is ok only when
// every finalized image was substituted.
func SubstituteProgramImages(value any, images []llm.ContentBlock, image func(ref llm.ImageAttachmentRef) *ptcruntime.PtcImage) (ptcruntime.PtcJsonValue, bool) {
	refs := map[string]llm.ImageAttachmentRef{}
	for _, block := range images {
		if block.Image != nil {
			refs[string(block.Image.AttachmentID)] = *block.Image
		}
	}
	substituted := map[string]bool{}
	unreadable := map[string]bool{}
	result := mapImageEntries(value, func(attachmentID string) ptcruntime.PtcJsonValue {
		ref, ok := refs[attachmentID]
		if !ok {
			return nil
		}
		programImage := image(ref)
		if programImage == nil {
			unreadable[attachmentID] = true
			return nil
		}
		substituted[attachmentID] = true
		return programImage
	})
	if len(unreadable) == 0 && len(substituted) == len(refs) {
		return result, true
	}
	return nil, false
}

func mapImageEntries(value any, replace func(attachmentID string) ptcruntime.PtcJsonValue) any {
	switch typed := value.(type) {
	case []any:
		items := make([]any, len(typed))
		for index, item := range typed {
			items[index] = mapImageEntries(item, replace)
		}
		return items
	case map[string]any:
		if typed["type"] == "image" {
			if attachment, ok := typed["attachment"].(map[string]any); ok {
				if id, ok := attachment["attachmentId"].(string); ok {
					if replaced := replace(id); replaced != nil {
						return replaced
					}
				}
			}
		}
		mapped := make(map[string]any, len(typed))
		for key, item := range typed {
			mapped[key] = mapImageEntries(item, replace)
		}
		return mapped
	}
	return value
}
