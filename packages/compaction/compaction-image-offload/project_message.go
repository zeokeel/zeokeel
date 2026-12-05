// Port of DSH packages/compaction/compaction-image-offload/src/project-message.ts.
//
// Immutable application of the image occurrences recorded by image/offload.

package compactionimageoffload

import (
	"fmt"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// OffloadMessageImages projects the selected image occurrences (nonempty,
// strictly increasing depth-first indexes) to offloaded blocks. It returns a
// new message with the same identity; the input is not modified. It fails
// when a selected occurrence is missing or already offloaded.
func OffloadMessageImages(message llm.Message, indexes []int) (llm.Message, error) {
	imageIndex, selected := 0, 0
	var next []llm.ContentBlock
	for index, block := range message.Content {
		projected, changed := block, false
		if block.Type == llm.BlockImage {
			if selected < len(indexes) && imageIndex == indexes[selected] {
				if block.Offloaded {
					return llm.Message{}, fmt.Errorf("image/offload: image index %d is already offloaded", imageIndex)
				}
				projected.Offloaded, changed = true, true
				selected++
			}
			imageIndex++
		}
		if changed && next == nil {
			next = append(make([]llm.ContentBlock, 0, len(message.Content)), message.Content[:index]...)
		}
		if next != nil {
			next = append(next, projected)
		}
	}
	if selected != len(indexes) {
		return llm.Message{}, fmt.Errorf("image/offload: image index %d does not exist", indexes[selected])
	}
	out := message
	if next != nil {
		out.Content = next
	}
	return out, nil
}
