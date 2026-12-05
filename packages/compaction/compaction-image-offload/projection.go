// Port of DSH packages/compaction/compaction-image-offload/src/projection.ts.
//
// Durable image selection declaration and pure replay definition.

package compactionimageoffload

import (
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// EventImageOffload permanently omits selected input-image occurrences from
// subsequent model requests. Targets name unique current user/message or
// tool/result nodes; message nodes and identities remain unchanged.
const EventImageOffload = "image/offload"

// ImageOffloadTarget is the exact input-image occurrences selected by one
// durable offload decision.
type ImageOffloadTarget struct {
	// Seq is the current message-producing event containing these occurrences.
	Seq session.SessionSeq `json:"seq"`
	// ImageIndexes are zero-based depth-first image indexes within the
	// immutable message.
	ImageIndexes []int `json:"imageIndexes"`
}

// ImageOffloadData is the `image/offload` payload.
type ImageOffloadData struct {
	Targets []ImageOffloadTarget `json:"targets"`
}

// isIndex reports whether a durable occurrence index or sequence is canonical.
func isIndex(value sf.Value) (int, bool) {
	n, ok := value.(float64)
	if !ok || !sf.IsSafeInteger(value) || n < 0 || (n == 0 && math.Signbit(n)) {
		return 0, false
	}
	return int(n), true
}

// ImageOffloadProjection is the atomic validation and reconstruction shared
// by live sessions and detached replay.
var ImageOffloadProjection = &session.SessionMessageProjection{
	Type: EventImageOffload,
	Project: func(event session.SessionEvent, context session.SessionMessageProjectionContext) (map[session.SessionSeq]llm.Message, error) {
		data, ok := sf.AsObject(event.Data)
		var targets []sf.Value
		if ok {
			targets, ok = sf.AsArray(data.At("targets"))
		}
		if !ok || data.Len() != 1 || len(targets) == 0 {
			return nil, errors.New("image/offload: data must contain a nonempty targets array")
		}
		messages := map[session.SessionSeq]llm.Message{}
		for _, value := range targets {
			target, ok := sf.AsObject(value)
			var rawIndexes []sf.Value
			var rawSeq int
			if ok {
				rawIndexes, ok = sf.AsArray(target.At("imageIndexes"))
			}
			if ok {
				rawSeq, ok = isIndex(target.At("seq"))
			}
			if !ok || target.Len() != 2 || len(rawIndexes) == 0 {
				return nil, errors.New("image/offload: each target must contain a seq and nonempty imageIndexes")
			}
			seq := session.SessionSeq(rawSeq)
			if _, dup := messages[seq]; dup {
				return nil, fmt.Errorf("image/offload: duplicate target seq %d", seq)
			}
			if !slices.Contains(context.Nodes, seq) {
				return nil, fmt.Errorf("image/offload: target seq %d is not a current surface node", seq)
			}
			offset := int(seq) - int(context.BaseSeq)
			var source *session.SessionEvent
			if offset >= 0 && offset < len(context.Events) {
				source = &context.Events[offset]
			}
			if source == nil || (source.Type != session.EventUserMessage && source.Type != session.EventToolResult) {
				return nil, fmt.Errorf("image/offload: target seq %d must be user/message or tool/result", seq)
			}
			indexes := make([]int, 0, len(rawIndexes))
			previous := -1
			for _, raw := range rawIndexes {
				index, ok := isIndex(raw)
				if !ok || index <= previous {
					return nil, errors.New("image/offload: imageIndexes must be strictly increasing non-negative safe integers")
				}
				previous = index
				indexes = append(indexes, index)
			}
			message := session.DeriveEventMessage(*source, context.Messages)
			if message == nil {
				return nil, fmt.Errorf("image/offload: target seq %d must be user/message or tool/result", seq)
			}
			projected, err := OffloadMessageImages(*message, indexes)
			if err != nil {
				return nil, err
			}
			messages[seq] = projected
		}
		return messages, nil
	},
}
