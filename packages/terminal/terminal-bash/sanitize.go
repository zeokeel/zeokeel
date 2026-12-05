// Port of DSH packages/terminal/terminal-bash/src/sanitize.ts.
//
// Streaming terminal-control sanitizer for the line-oriented first release.

package terminalbash

import "strings"

// PROMPT_MARKER_PREFIX is the OSC marker emitted by the controlled bash
// before each prompt.
const PROMPT_MARKER_PREFIX = "133;D;"

// CONTROLLED_PROMPT is the exact printable prompt emitted after the private
// marker.
const CONTROLLED_PROMPT = "dsh> "

// SanitizedChunk is one sanitized chunk plus whether it contained the owned
// prompt marker.
type SanitizedChunk struct {
	Text   string
	Prompt bool
	// PromptTail is the printable text after the latest owned marker in this
	// chunk; HasPromptTail false is DSH `undefined`.
	PromptTail    string
	HasPromptTail bool
}

// TerminalSanitizer removes CSI/OSC/short escape sequences while preserving
// split-sequence carry. Full terminal emulation is deliberately deferred;
// ordinary line output and the private prompt marker are the supported
// contract.
type TerminalSanitizer struct {
	maxPendingBytes        int
	pending                string
	discardMode            string // "", "osc", "csi"
	discardOscEscape       bool
	trailingCarriageReturn bool
	trackingPromptTail     bool
}

// NewTerminalSanitizer bounds pending escape bytes at maxPendingBytes.
func NewTerminalSanitizer(maxPendingBytes int) *TerminalSanitizer {
	return &TerminalSanitizer{maxPendingBytes: maxPendingBytes}
}

// Push consumes one decoded terminal data chunk.
func (s *TerminalSanitizer) Push(chunk string) SanitizedChunk {
	s.pending += s.discardPrefix(chunk)
	var text, promptTail strings.Builder
	prompt := false
	includePromptTail := s.trackingPromptTail
	appendText := func(value string) {
		text.WriteString(value)
		if s.trackingPromptTail {
			promptTail.WriteString(value)
		}
	}
	pending := s.pending
	index := 0
	for index < len(pending) {
		escape := strings.IndexByte(pending[index:], 0x1b)
		if escape < 0 {
			appendText(pending[index:])
			index = len(pending)
			break
		}
		escape += index
		appendText(pending[index:escape])
		if escape+1 >= len(pending) {
			index = escape
			break
		}
		kind := pending[escape+1]
		if kind == ']' {
			bel := indexFrom(pending, "\x07", escape+2)
			stringTerminator := indexFrom(pending, "\x1b\\", escape+2)
			end := -1
			switch {
			case bel >= 0 && stringTerminator >= 0:
				end = min(bel+1, stringTerminator+2)
			case bel >= 0:
				end = bel + 1
			case stringTerminator >= 0:
				end = stringTerminator + 2
			}
			if end < 0 {
				index = escape
				break
			}
			terminatorBytes := 2
			if pending[end-1] == 0x07 {
				terminatorBytes = 1
			}
			content := pending[escape+2 : end-terminatorBytes]
			if strings.HasPrefix(content, PROMPT_MARKER_PREFIX) {
				prompt = true
				s.trackingPromptTail = true
				includePromptTail = true
				promptTail.Reset()
			}
			index = end
			continue
		}
		if kind == '[' {
			end := escape + 2
			for end < len(pending) {
				code := pending[end]
				if code >= 0x40 && code <= 0x7e {
					break
				}
				end++
			}
			if end >= len(pending) {
				index = escape
				break
			}
			index = end + 1
			continue
		}
		// Two-byte escape family (save/restore cursor and similar).
		index = escape + 2
	}
	s.pending = pending[min(index, len(pending)):]
	s.enforcePendingBound()
	out := SanitizedChunk{Text: s.normalizeText(text.String()), Prompt: prompt}
	if includePromptTail {
		out.PromptTail, out.HasPromptTail = promptTail.String(), true
	}
	return out
}

func indexFrom(s, sub string, from int) int {
	if from > len(s) {
		return -1
	}
	i := strings.Index(s[from:], sub)
	if i < 0 {
		return -1
	}
	return i + from
}

// Flush returns a trailing printable fragment when the PTY exits; incomplete
// escapes are discarded.
func (s *TerminalSanitizer) Flush() string {
	text := s.pending
	if strings.HasPrefix(text, "\x1b") {
		text = ""
	}
	s.pending = ""
	s.discardMode = ""
	s.discardOscEscape = false
	s.trackingPromptTail = false
	normalized := s.normalizeText(text)
	if !s.trailingCarriageReturn {
		return normalized
	}
	s.trailingCarriageReturn = false
	return normalized + "\n"
}

func (s *TerminalSanitizer) normalizeText(text string) string {
	complete := text
	if s.trailingCarriageReturn {
		complete = "\r" + text
	}
	s.trailingCarriageReturn = false
	if strings.HasSuffix(complete, "\r") {
		complete = complete[:len(complete)-1]
		s.trailingCarriageReturn = true
	}
	return NormalizeTerminalText(complete)
}

func (s *TerminalSanitizer) enforcePendingBound() {
	if len(s.pending) <= s.maxPendingBytes {
		return
	}
	if len(s.pending) > 1 && s.pending[1] == ']' {
		s.discardMode = "osc"
	} else {
		s.discardMode = "csi"
	}
	s.pending = ""
}

func (s *TerminalSanitizer) discardPrefix(chunk string) string {
	if s.discardMode == "" {
		return chunk
	}
	if s.discardMode == "csi" {
		for index := 0; index < len(chunk); index++ {
			code := chunk[index]
			if code >= 0x40 && code <= 0x7e {
				s.discardMode = ""
				return chunk[index+1:]
			}
		}
		return ""
	}
	index := 0
	if s.discardOscEscape {
		s.discardOscEscape = false
		if strings.HasPrefix(chunk, "\\") {
			s.discardMode = ""
			return chunk[1:]
		}
	}
	for index < len(chunk) {
		if chunk[index] == 0x07 {
			s.discardMode = ""
			return chunk[index+1:]
		}
		if chunk[index] == 0x1b {
			if index+1 < len(chunk) && chunk[index+1] == '\\' {
				s.discardMode = ""
				return chunk[index+2:]
			}
			if index+1 == len(chunk) {
				s.discardOscEscape = true
			}
		}
		index++
	}
	return ""
}

// NormalizeTerminalText normalizes CRLF and standalone carriage returns for
// line-oriented rendering and removes BEL.
func NormalizeTerminalText(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	return strings.ReplaceAll(text, "\x07", "")
}
