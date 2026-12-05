// Port of DSH packages/compaction/compaction-image-offload/src/image-offload.ts.
//
// Select and log permanent image omissions in current model-request order.

package compactionimageoffload

import (
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// OffloadOldestImages records one decision omitting the oldest retained
// input-image occurrences of sourceEventSeqs (input message events in the
// failed request's order). Assistant nodes carry model output and are
// excluded. Image indexes count every occurrence, including previously
// offloaded ones, within each message. It reports whether any occurrence
// remained to offload.
func OffloadOldestImages(s *session.Session, sourceEventSeqs []session.SessionSeq, count int) (bool, error) {
	targets := []ImageOffloadTarget{}
	for _, seq := range sourceEventSeqs {
		if count == 0 {
			break
		}
		event, ok := s.EventAt(seq)
		if !ok || (event.Type != session.EventUserMessage && event.Type != session.EventToolResult) {
			continue
		}
		message, err := s.DeriveEventMessage(event)
		if err != nil {
			return false, err
		}
		if message == nil {
			continue
		}
		imageIndexes := []int{}
		imageIndex := 0
		for _, block := range message.Content {
			if count == 0 {
				break
			}
			if block.Type == llm.BlockImage {
				if !block.Offloaded {
					imageIndexes = append(imageIndexes, imageIndex)
					count--
				}
				imageIndex++
			}
		}
		if len(imageIndexes) > 0 {
			targets = append(targets, ImageOffloadTarget{Seq: seq, ImageIndexes: imageIndexes})
		}
	}
	if len(targets) == 0 {
		return false, nil
	}
	if _, err := s.Append(EventImageOffload, ImageOffloadData{Targets: targets}, nil); err != nil {
		return false, err
	}
	return true, nil
}
