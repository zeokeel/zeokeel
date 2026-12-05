// Port of DSH packages/spill/spill-policy/src/retention.ts.
//
// Ordered head/tail retention of text and indivisible images.

package spillpolicy

import (
	"unicode/utf16"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// RetainedContent is the retained ends and the exact quantities excluded from
// their original sequence.
type RetainedContent struct {
	// Head and Tail are the retained ends in model-visible order.
	Head []llm.ContentBlock
	Tail []llm.ContentBlock
	// OmittedBytes is the UTF-8 text bytes dropped from the middle.
	OmittedBytes int
	// OmittedImages is the number of whole images dropped.
	OmittedImages int
}

// isRetainableBlock reports a text or image block (DSH RetainableBlock).
func isRetainableBlock(block llm.ContentBlock) bool {
	return block.Type == llm.BlockText || block.Type == llm.BlockImage
}

// retainable reports whether every block can be retained (DSH `retainable`).
func retainable(content []llm.ContentBlock) bool {
	for _, block := range content {
		if !isRetainableBlock(block) {
			return false
		}
	}
	return true
}

// textSlice cuts a text at a UTF-16 index, preserving a code point when the
// budget falls between surrogates.
func textSlice(units []uint16, length int, tail bool) []uint16 {
	cut := length
	if tail {
		cut = len(units) - length
	}
	if cut < 0 {
		cut = 0
	}
	if cut > len(units) {
		cut = len(units)
	}
	previous, current := uint16(0), uint16(0)
	if cut-1 >= 0 && cut-1 < len(units) {
		previous = units[cut-1]
	}
	if cut >= 0 && cut < len(units) {
		current = units[cut]
	}
	if previous >= 0xd800 && previous <= 0xdbff && current >= 0xdc00 && current <= 0xdfff {
		if tail {
			cut++
		} else {
			cut--
		}
	}
	if cut < 0 {
		cut = 0
	}
	if cut > len(units) {
		cut = len(units)
	}
	if tail {
		return units[cut:]
	}
	return units[:cut]
}

// fitText finds the largest contiguous text end fitting a monotonic token
// estimate.
func fitText(text string, budget int, tail bool, price func(llm.ContentBlock) int) string {
	units := utf16.Encode([]rune(text))
	low, high := 0, len(units)
	for low < high {
		middle := (low + high + 1) / 2
		candidate := textSlice(units, middle, tail)
		if len(candidate) == 0 || price(llm.TextBlock(string(utf16.Decode(candidate)))) <= budget {
			low = middle
		} else {
			high = middle - 1
		}
	}
	return string(utf16.Decode(textSlice(units, low, tail)))
}

// RetainContent retains contiguous ends without moving or partially retaining
// an image. Each end receives half the content budget; unused space at an
// indivisible image stays unused. price must be monotonic in retained length.
func RetainContent(content []llm.ContentBlock, budget int, price func(llm.ContentBlock) int) RetainedContent {
	head := []llm.ContentBlock{}
	tail := []llm.ContentBlock{}
	first := 0
	last := len(content) - 1
	headCharacters := 0
	remaining := (budget + 1) / 2
	for first <= last {
		block := content[first]
		cost := price(block)
		if cost <= remaining {
			head = append(head, block)
			remaining -= cost
			first++
			continue
		}
		if block.Type == llm.BlockText {
			text := fitText(block.Text, remaining, false, price)
			headCharacters = len(utf16.Encode([]rune(text)))
			if len(text) > 0 {
				head = append(head, llm.TextBlock(text))
			}
		}
		break
	}
	remaining = budget / 2
	for last >= first {
		original := content[last]
		block := original
		if last == first && original.Type == llm.BlockText {
			units := utf16.Encode([]rune(original.Text))
			start := headCharacters
			if start > len(units) {
				start = len(units)
			}
			block = llm.TextBlock(string(utf16.Decode(units[start:])))
		}
		cost := price(block)
		if cost <= remaining {
			tail = append(tail, block)
			remaining -= cost
			last--
			continue
		}
		if block.Type == llm.BlockText {
			text := fitText(block.Text, remaining, true, price)
			if len(text) > 0 {
				tail = append(tail, llm.TextBlock(text))
			}
		}
		break
	}
	// DSH reverses the accumulated tail in place.
	for left, right := 0, len(tail)-1; left < right; left, right = left+1, right-1 {
		tail[left], tail[right] = tail[right], tail[left]
	}
	bytesOf := func(blocks []llm.ContentBlock) int {
		total := 0
		for _, block := range blocks {
			if block.Type == llm.BlockText {
				total += len(block.Text)
			}
		}
		return total
	}
	imagesOf := func(blocks []llm.ContentBlock) int {
		count := 0
		for _, block := range blocks {
			if block.Type == llm.BlockImage {
				count++
			}
		}
		return count
	}
	return RetainedContent{
		Head:          head,
		Tail:          tail,
		OmittedBytes:  bytesOf(content) - bytesOf(head) - bytesOf(tail),
		OmittedImages: imagesOf(content) - imagesOf(head) - imagesOf(tail),
	}
}
