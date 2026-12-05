// Port of DSH packages/terminal/terminal-bash/tests/sanitize.spec.ts.

package terminalbash

import (
	"strings"
	"testing"
)

func chunk(text string, prompt bool) SanitizedChunk {
	return SanitizedChunk{Text: text, Prompt: prompt}
}

func chunkTail(text string, prompt bool, tail string) SanitizedChunk {
	return SanitizedChunk{Text: text, Prompt: prompt, PromptTail: tail, HasPromptTail: true}
}

func expectPush(t *testing.T, s *TerminalSanitizer, input string, want SanitizedChunk) {
	t.Helper()
	if got := s.Push(input); got != want {
		t.Fatalf("Push(%q) = %#v, want %#v", input, got, want)
	}
}

func expectFlush(t *testing.T, s *TerminalSanitizer, want string) {
	t.Helper()
	if got := s.Flush(); got != want {
		t.Fatalf("Flush() = %q, want %q", got, want)
	}
}

func TestSanitizerRemovesSplitCSIAndOwnedPromptMarkers(t *testing.T) {
	s := NewTerminalSanitizer(64)
	expectPush(t, s, "red\x1b[3", chunk("red", false))
	expectPush(t, s, "1m text\x1b[0m\r\n", chunk(" text\n", false))
	expectPush(t, s, "\x1b]133;", chunk("", false))
	expectPush(t, s, "D;0\x07dsh> ", chunkTail("dsh> ", true, "dsh> "))
}

func TestSanitizerDropsUnrelatedOSCShortEscapesBELAndTrailingEscape(t *testing.T) {
	s := NewTerminalSanitizer(64)
	expectPush(t, s, "a\x1b]0;title\x1b\\b\x1b7c\x07", chunk("abc", false))
	expectPush(t, s, "tail\x1b", chunk("tail", false))
	expectFlush(t, s, "")
	expectFlush(t, s, "")
	expectPush(t, s, "\x1b]0;one\x07middle\x1b\\", chunk("middle", false))
	expectPush(t, s, "\x1b]0;one\x1b\\middle\x07", chunk("middle", false))
	expectPush(t, s, "\x1b]0;title\x1b\\", chunk("", false))
}

func TestNormalizeTerminalText(t *testing.T) {
	if got := NormalizeTerminalText("a\r\nb\rc\x07"); got != "a\nb\nc" {
		t.Fatalf("got %q", got)
	}
}

func TestSanitizerCarriesTrailingCR(t *testing.T) {
	s := NewTerminalSanitizer(64)
	expectPush(t, s, "a\r", chunk("a", false))
	expectPush(t, s, "\nb", chunk("\nb", false))
	expectPush(t, s, "\r", chunk("", false))
	expectFlush(t, s, "\n")
}

func TestSanitizerReportsPromptTextInLaterChunk(t *testing.T) {
	s := NewTerminalSanitizer(64)
	expectPush(t, s, "\x1b]133;D;0\x07", chunkTail("", true, ""))
	expectPush(t, s, "dsh> ", chunkTail("dsh> ", false, "dsh> "))
}

func TestSanitizerBoundsUnterminatedControlSequences(t *testing.T) {
	x16 := strings.Repeat("x", 16)
	oscBel := NewTerminalSanitizer(8)
	expectPush(t, oscBel, "\x1b]0;"+x16, chunk("", false))
	expectPush(t, oscBel, "more\x07tail", chunk("tail", false))

	oscSt := NewTerminalSanitizer(8)
	oscSt.Push("\x1b]0;" + x16)
	expectPush(t, oscSt, "more\x1b", chunk("", false))
	expectPush(t, oscSt, "\\tail", chunk("tail", false))

	oscDirectSt := NewTerminalSanitizer(8)
	oscDirectSt.Push("\x1b]0;" + x16)
	expectPush(t, oscDirectSt, "more\x1b\\tail", chunk("tail", false))

	oscFalseSt := NewTerminalSanitizer(8)
	oscFalseSt.Push("\x1b]0;" + x16)
	oscFalseSt.Push("\x1b")
	expectPush(t, oscFalseSt, "more", chunk("", false))
	expectPush(t, oscFalseSt, "\x07tail", chunk("tail", false))

	nonTerminating := NewTerminalSanitizer(8)
	nonTerminating.Push("\x1b]0;" + x16)
	expectPush(t, nonTerminating, "more\x1bxmore\x07tail", chunk("tail", false))

	csi := NewTerminalSanitizer(8)
	expectPush(t, csi, "\x1b["+strings.Repeat("1", 16), chunk("", false))
	expectPush(t, csi, "123", chunk("", false))
	expectPush(t, csi, "mtext", chunk("text", false))

	flushed := NewTerminalSanitizer(8)
	flushed.Push("\x1b]0;" + x16)
	expectFlush(t, flushed, "")
	expectPush(t, flushed, "text", chunk("text", false))
}
