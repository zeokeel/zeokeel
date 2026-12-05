// Port of DSH packages/llm/token-meter/src/surface-fold.ts.
//
// Positional pricing for measurement: each retained node keeps its identity,
// heuristic price, and the attachment details route pricing replaces. The
// fold is a plan/commit pair: PlanSurfaceTokens runs every fallible step
// read-only and CommitSurfaceTokens mutates in place, so an error leaves the
// caller's state untouched and the same malformed event fails identically on
// every retry.

package tokenmeter

import (
	"fmt"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// MeterSurfaceNode is one priced surface node with the image occurrences
// route pricing replaces.
type MeterSurfaceNode struct {
	// Seq is the durable sequence number of the surface event.
	Seq session.SessionSeq
	// HeuristicTokens is the fixed-heuristic price of the node's exact message.
	HeuristicTokens int
	// ImageStructuralTokens is the structural JSON price replaced when the
	// routed request projects images.
	ImageStructuralTokens int
	// FileStructuralTokens is the structural JSON price replaced when request
	// assembly projects files to text.
	FileStructuralTokens int
	// Images are the durable image blocks in message order, `offloaded` marks
	// included; empty for image-free nodes.
	Images []llm.ContentBlock
	// Files are the durable file occurrences in message order; empty for
	// file-free nodes.
	Files []llm.FileAttachmentRef
}

// SurfaceTokenTarget is the commit position: an append, or the inclusive
// replaced index range.
type SurfaceTokenTarget struct {
	// Append reports an append (StartIdx/EndIdx unused).
	Append bool
	// StartIdx and EndIdx are the inclusive replaced index range.
	StartIdx int
	EndIdx   int
}

// SurfaceTokenPlan is one validated surface transition that has not mutated
// the priced surface yet.
type SurfaceTokenPlan struct {
	// Tokens is the heuristic price of the event's own message; 0 when it
	// derives none.
	Tokens int
	// DeltaTokens is the signed change in the surface total: Tokens minus
	// anything shadowed.
	DeltaTokens int
	// Node is the priced node the commit inserts for this event.
	Node MeterSurfaceNode
	// Target is the commit position.
	Target SurfaceTokenTarget
}

// analyzeNode builds one priced node from a surface event's derived message.
func analyzeNode(seq session.SessionSeq, message *llm.Message) MeterSurfaceNode {
	if message == nil {
		return MeterSurfaceNode{Seq: seq}
	}
	node := MeterSurfaceNode{Seq: seq, HeuristicTokens: EstimateMessage(*message)}
	for _, block := range message.Content {
		switch block.Type {
		case llm.BlockImage:
			node.Images = append(node.Images, block)
			node.ImageStructuralTokens += EstimateStructuralBlock(block)
		case llm.BlockFile:
			node.Files = append(node.Files, *block.File)
			node.FileStructuralTokens += EstimateStructuralBlock(block)
		}
	}
	return node
}

// PlanSurfaceTokens validates and prices one surface event without mutating
// the surface. An error reports DSH's message for a replacement whose range
// is absent from nodes.
func PlanSurfaceTokens(nodes []MeterSurfaceNode, event session.SessionEvent) (SurfaceTokenPlan, error) {
	node := analyzeNode(event.Seq, session.DeriveEventMessage(event, nil))
	tokens := node.HeuristicTokens
	op := event.SurfaceOp
	if op == nil || !op.Replace {
		return SurfaceTokenPlan{Tokens: tokens, DeltaTokens: tokens, Node: node, Target: SurfaceTokenTarget{Append: true}}, nil
	}
	startIdx := indexOfSeq(nodes, op.StartSeq)
	endIdx := indexOfSeq(nodes, op.EndSeq)
	if startIdx == -1 || endIdx == -1 || startIdx > endIdx {
		return SurfaceTokenPlan{}, fmt.Errorf(
			"token surface: replace at seq %d has invalid current range %d-%d", event.Seq, op.StartSeq, op.EndSeq,
		)
	}
	removed := 0
	for _, candidate := range nodes[startIdx : endIdx+1] {
		removed += candidate.HeuristicTokens
	}
	return SurfaceTokenPlan{
		Tokens:      tokens,
		DeltaTokens: tokens - removed,
		Node:        node,
		Target:      SurfaceTokenTarget{StartIdx: startIdx, EndIdx: endIdx},
	}, nil
}

// CommitSurfaceTokens applies one validated plan to the priced surface in
// place; infallible, so it cannot leave a half-applied surface behind.
func CommitSurfaceTokens(nodes []MeterSurfaceNode, plan SurfaceTokenPlan) []MeterSurfaceNode {
	if plan.Target.Append {
		return append(nodes, plan.Node)
	}
	out := make([]MeterSurfaceNode, 0, len(nodes)-(plan.Target.EndIdx-plan.Target.StartIdx+1)+1)
	out = append(out, nodes[:plan.Target.StartIdx]...)
	out = append(out, plan.Node)
	out = append(out, nodes[plan.Target.EndIdx+1:]...)
	return out
}

func indexOfSeq(nodes []MeterSurfaceNode, seq session.SessionSeq) int {
	for index, node := range nodes {
		if node.Seq == seq {
			return index
		}
	}
	return -1
}
