// Port of DSH packages/llm/token-meter/src/estimate.ts.
//
// Fixed-density heuristic token pricing shared by the meter service and the
// pure context-breakdown projection, so both surfaces price identical content
// to identical numbers.

package tokenmeter

import (
	"bytes"
	"encoding/json"
	"unicode/utf8"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// CharsPerToken is the fixed text-density estimate used until exact
// tokenization is needed.
const CharsPerToken = 4

// BlockOverhead is the per-block structural overhead for JSON framing and
// type tags.
const BlockOverhead = 4

// RoleOverhead is the role-field framing overhead added to every priced
// message.
const RoleOverhead = 4

// utf16Len is the JS `string.length` (UTF-16 code units).
func utf16Len(text string) int {
	n := 0
	for _, r := range text {
		if r > 0xFFFF {
			n += 2
			continue
		}
		n++
	}
	return n
}

// jsonStringify renders v the way `JSON.stringify` does for these values:
// object member order from the value's marshaler, no HTML escaping and no
// insignificant whitespace.
func jsonStringify(v any) string {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(v); err != nil {
		return ""
	}
	return string(bytes.TrimRight(buffer.Bytes(), "\n"))
}

// ceilDiv4 is `Math.ceil(characters / 4)`.
func ceilDiv4(characters int) int {
	return (characters + CharsPerToken - 1) / CharsPerToken
}

// trimJSWhitespace is `String.prototype.trim` over the ECMAScript
// WhiteSpace + LineTerminator set. Go's TrimSpace agrees on every code point
// except U+FEFF (a JS trim character, ZWNBSP in Go's non-space set).
func trimJSWhitespace(text string) string {
	start, end := 0, len(text)
	for start < end {
		r, size := utf8.DecodeRuneInString(text[start:])
		if !isJSWhitespace(r) {
			break
		}
		start += size
	}
	for end > start {
		r, size := utf8.DecodeLastRuneInString(text[start:end])
		if !isJSWhitespace(r) {
			break
		}
		end -= size
	}
	return text[start:end]
}

func isJSWhitespace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0x00A0, 0x1680, 0x2028, 0x2029, 0x202F, 0x205F, 0x3000, 0xFEFF:
		return true
	}
	return r >= 0x2000 && r <= 0x200A
}

// EstimateStructuralBlock is the structural JSON price of one block outside
// the typed pricing arms: the fixed heuristic for merge-extended blocks and
// for image references, whose request price is route-owned rather than fixed.
func EstimateStructuralBlock(block llm.ContentBlock) int {
	if block.Type == llm.BlockImage {
		reference := block
		reference.Offloaded = false
		return BlockOverhead + ceilDiv4(utf16Len(jsonStringify(reference)))
	}
	return BlockOverhead + ceilDiv4(utf16Len(jsonStringify(block)))
}

// EstimateContent prices content blocks recursively under the fixed density
// heuristic.
func EstimateContent(blocks []llm.ContentBlock) int {
	tokens := 0
	for _, block := range blocks {
		switch block.Type {
		case llm.BlockText, llm.BlockReasoning:
			tokens += ceilDiv4(utf16Len(block.Text)) + BlockOverhead
		case llm.BlockToolCall:
			tokens += ceilDiv4(utf16Len(block.Name)) + ceilDiv4(utf16Len(block.Arguments)) + BlockOverhead
		default:
			tokens += EstimateStructuralBlock(block)
		}
	}
	return tokens
}

// EstimateSystemMessage prices the rendered system prompt: the
// `system/message` surface node's text. Adapters serialize the prompt as a
// plain string, so the price is text density plus blank-line separators and
// role framing with no per-block overhead.
func EstimateSystemMessage(message llm.Message) int {
	characters := 0
	for _, block := range message.Content {
		text := ""
		if block.Type == llm.BlockText {
			text = trimJSWhitespace(block.Text)
		} else {
			text = jsonStringify(block)
		}
		if len(text) == 0 {
			continue
		}
		if characters > 0 {
			characters += 2
		}
		characters += utf16Len(text)
	}
	if characters == 0 {
		return 0
	}
	return ceilDiv4(characters) + RoleOverhead
}

// EstimateMessage heuristically prices one model-visible message.
func EstimateMessage(message llm.Message) int {
	if message.Role == llm.RoleSystem {
		return EstimateSystemMessage(message)
	}
	return EstimateContent(message.Content) + RoleOverhead
}

// EstimateToolsTokens prices the tool-schema part of a canonical request
// envelope — the envelope's only priced field, since the system prompt is a
// surface node.
func EstimateToolsTokens(header *session.EpochHeader) int {
	if header == nil || len(header.Tools) == 0 {
		return 0
	}
	return ceilDiv4(utf16Len(jsonStringify(header.Tools))) + BlockOverhead
}
