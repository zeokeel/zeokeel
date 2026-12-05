// Port of DSH packages/llm/llm/src/assembler.ts.
//
// Incremental chunk-to-message assembler: the single canonical assembly
// algorithm the agent loop uses to build an assistant message from a chunk
// stream while logging the raw chunks for replay fidelity.

package llm

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

type partialBlock struct {
	blockType         ContentBlockType
	text              strings.Builder
	toolCallID        ToolCallID
	hasToolCallID     bool
	toolCallName      string
	hasToolCallName   bool
	toolCallArguments strings.Builder
	// block is set by `block-end` — authoritative, and freezes the partial.
	block *ContentBlock
}

// BlockAssembler incrementally assembles raw StreamChunks into complete
// ContentBlocks and a final assistant Message. Tolerant of delta-only
// protocols; deltas for an index already closed by `block-end` are ignored.
// Not safe for concurrent use.
type BlockAssembler struct {
	partials    map[int]*partialBlock
	order       []int
	usage       *TokenUsage
	finish      *FinishReason
	replayState *ReplayEnvelope
}

// NewBlockAssembler returns an empty assembler.
func NewBlockAssembler() *BlockAssembler {
	return &BlockAssembler{partials: map[int]*partialBlock{}}
}

// Push feeds one chunk into the assembly state. A chunk outside the closed
// StreamChunk union returns DSH's assertNever error.
func (a *BlockAssembler) Push(chunk StreamChunk) error {
	switch chunk.Type {
	case ChunkBlockStart:
		if _, ok := a.partials[chunk.Index]; !ok {
			a.order = append(a.order, chunk.Index)
			a.partials[chunk.Index] = &partialBlock{blockType: chunk.BlockType}
		}
	case ChunkTextDelta, ChunkReasoningDelta:
		blockType := BlockText
		if chunk.Type == ChunkReasoningDelta {
			blockType = BlockReasoning
		}
		partial := a.ensure(chunk.Index, blockType)
		if partial.block == nil {
			partial.text.WriteString(chunk.Text)
		}
	case ChunkToolCallDelta:
		partial := a.ensure(chunk.Index, BlockToolCall)
		if partial.block == nil {
			partial.toolCallID, partial.hasToolCallID = chunk.ID, true
			if chunk.Name != nil && *chunk.Name != "" {
				partial.toolCallName, partial.hasToolCallName = *chunk.Name, true
			}
			partial.toolCallArguments.WriteString(chunk.ArgumentsDelta)
		}
	case ChunkBlockEnd:
		blockType := ""
		if chunk.Block != nil {
			blockType = chunk.Block.Type
		}
		partial := a.ensure(chunk.Index, blockType)
		// First close wins.
		if partial.block == nil && chunk.Block != nil {
			block := *chunk.Block
			partial.block = &block
		}
	case ChunkUsage:
		a.usage = chunk.Usage
	case ChunkFinish:
		a.finish = chunk.Reason
		a.replayState = chunk.ReplayState
	default:
		return fmt.Errorf("unreachable variant in BlockAssembler.push: %s", mustJSON(chunk.Type))
	}
	return nil
}

func (a *BlockAssembler) ensure(index int, blockType ContentBlockType) *partialBlock {
	partial, ok := a.partials[index]
	if !ok {
		partial = &partialBlock{blockType: blockType}
		a.partials[index] = partial
		a.order = append(a.order, index)
	}
	return partial
}

func (a *BlockAssembler) assemble(partial *partialBlock, index int) (ContentBlock, error) {
	if partial.block != nil {
		return *partial.block, nil
	}
	switch partial.blockType {
	case BlockText:
		return TextBlock(partial.text.String()), nil
	case BlockReasoning:
		return ReasoningBlock(partial.text.String()), nil
	case BlockToolCall:
		id := partial.toolCallID
		if !partial.hasToolCallID {
			id = ToolCallID("call-" + strconv.Itoa(index))
		}
		return ToolCallBlock(id, partial.toolCallName, partial.toolCallArguments.String()), nil
	}
	return ContentBlock{}, fmt.Errorf("cannot assemble incomplete block of type %q", partial.blockType)
}

// assembled is the one shared keep/drop decision: max-token truncation drops
// tool calls; emitted blocks and replay metadata derive from it together.
func (a *BlockAssembler) assembled() ([]ContentBlock, *ReplayEnvelope, error) {
	all := make([]ContentBlock, 0, len(a.order))
	for _, index := range a.order {
		block, err := a.assemble(a.partials[index], index)
		if err != nil {
			return nil, nil, err
		}
		all = append(all, block)
	}
	var kept []bool
	blocks := all
	if a.Finish().Kind == FinishMaxTokens {
		kept = make([]bool, len(all))
		blocks = make([]ContentBlock, 0, len(all))
		for i, block := range all {
			kept[i] = block.Type != BlockToolCall
			if kept[i] {
				blocks = append(blocks, block)
			}
		}
	}
	envelope := a.replayState
	if envelope == nil || envelope.Blocks == nil {
		return blocks, envelope, nil
	}
	if len(envelope.Blocks) != len(all) {
		return blocks, nil, nil
	}
	if kept == nil || len(blocks) == len(all) {
		return blocks, envelope, nil
	}
	filtered := []json.RawMessage{}
	for i, entry := range envelope.Blocks {
		if kept[i] {
			filtered = append(filtered, entry)
		}
	}
	return blocks, &ReplayEnvelope{Response: envelope.Response, Blocks: filtered}, nil
}

// Blocks assembles all blocks seen so far, in stream order; max-token
// truncation drops tool calls. An unknown block type never closed by
// `block-end` fails.
func (a *BlockAssembler) Blocks() ([]ContentBlock, error) {
	blocks, _, err := a.assembled()
	return blocks, err
}

// InterruptedBlocks assembles the prefix an interrupted stream can safely
// finalize: closed and open text/reasoning blocks with non-whitespace
// content, in stream order.
func (a *BlockAssembler) InterruptedBlocks() []ContentBlock {
	out := []ContentBlock{}
	for _, index := range a.order {
		partial := a.partials[index]
		blockType := partial.blockType
		if partial.block != nil {
			blockType = partial.block.Type
		}
		if blockType != BlockText && blockType != BlockReasoning {
			continue
		}
		block, err := a.assemble(partial, index)
		if err != nil {
			continue
		}
		if (block.Type == BlockText || block.Type == BlockReasoning) && strings.TrimFunc(block.Text, isJSWhitespace) != "" {
			out = append(out, block)
		}
	}
	return out
}

// Usage is the `usage` chunk's usage; nil until one arrives.
func (a *BlockAssembler) Usage() *TokenUsage { return a.usage }

// Finish is the `finish` chunk's reason; `{kind: stop}` without one.
func (a *BlockAssembler) Finish() FinishReason {
	if a.finish == nil {
		return FinishReason{Kind: FinishStop}
	}
	return *a.finish
}

// ReplayState is the terminal envelope with per-block entries pruned in step
// with Blocks; nil when absent or misaligned.
func (a *BlockAssembler) ReplayState() (*ReplayEnvelope, error) {
	_, replay, err := a.assembled()
	return replay, err
}

// Message builds the assembled assistant message over Blocks.
func (a *BlockAssembler) Message(source AssistantProviderMetadata) (Message, error) {
	blocks, err := a.Blocks()
	if err != nil {
		return Message{}, err
	}
	return CreateAssistantMessage(blocks, source), nil
}

// PartialCount is the number of tracked indices (test observability for the
// DSH property "partials never exceed distinct indices").
func (a *BlockAssembler) PartialCount() int { return len(a.partials) }
