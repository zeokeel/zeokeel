// Port of DSH packages/session/session-title/src/normalize.ts: title text
// normalization and UTF-8-safe truncation.

package sessiontitle

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	// csiSequence is control-sequence-introducer escapes such as SGR color codes.
	csiSequence = regexp.MustCompile(`(?:\x{1B}\[|\x{9B})[0-?]*[ -/]*[@-~]`)
	// escSequence is the remaining two-byte ESC control sequences.
	escSequence = regexp.MustCompile(`\x{1B}[@-_]`)
	// controlCharacter is non-whitespace C0/C1 control characters.
	controlCharacter = regexp.MustCompile(`[\x{0}-\x{8}\x{B}\x{C}\x{E}-\x{1F}\x{7F}-\x{9F}]`)
	// directionalControl is directional and invisible controls that can make
	// a displayed title deceptive.
	directionalControl = regexp.MustCompile(`[\x{200B}\x{200E}\x{200F}\x{202A}-\x{202E}\x{2060}-\x{2064}\x{2066}-\x{206F}\x{FEFF}]`)
)

// stripOSC removes operating-system-command escape sequences, including
// unterminated tails: (ESC ] | U+009D) up to BEL, ESC \, or the end (DSH's
// lookahead regex, which RE2 cannot express).
func stripOSC(input string) string {
	if !strings.ContainsRune(input, 0x1B) && !strings.ContainsRune(input, 0x9D) {
		return input
	}
	var out strings.Builder
	for i := 0; i < len(input); {
		start := -1
		if strings.HasPrefix(input[i:], "\x1b]") {
			start = i + 2
		} else if strings.HasPrefix(input[i:], "\u009d") {
			start = i + len("\u009d")
		}
		if start < 0 {
			_, size := utf8.DecodeRuneInString(input[i:])
			out.WriteString(input[i : i+size])
			i += size
			continue
		}
		j := start
		for j < len(input) {
			if input[j] == 0x07 {
				j++
				break
			}
			if strings.HasPrefix(input[j:], "\x1b\\") {
				j += 2
				break
			}
			_, size := utf8.DecodeRuneInString(input[j:])
			j += size
		}
		i = j
	}
	return out.String()
}

// isJSWhitespace is JavaScript's `\s` (and String#trim) set.
func isJSWhitespace(r rune) bool { return unicode.IsSpace(r) || r == 0xFEFF }

// collapseWhitespace is `.replace(/\s+/gu, ' ').trim()`.
func collapseWhitespace(input string) string {
	var b strings.Builder
	space := false
	for _, r := range input {
		if isJSWhitespace(r) {
			space = true
			continue
		}
		if space && b.Len() > 0 {
			b.WriteByte(' ')
		}
		space = false
		b.WriteRune(r)
	}
	return b.String()
}

// cleanTitleText removes controls and produces one trimmed,
// whitespace-normalized line.
func cleanTitleText(input string) string {
	text := stripOSC(input)
	text = csiSequence.ReplaceAllString(text, "")
	text = escSequence.ReplaceAllString(text, "")
	text = controlCharacter.ReplaceAllString(text, "")
	text = directionalControl.ReplaceAllString(text, "")
	return collapseWhitespace(text)
}

func positiveInteger(name string, value int) error {
	if value <= 0 {
		return fmt.Errorf("%s must be a positive integer", name)
	}
	return nil
}

// TruncateTitleUtf8 truncates a string to a UTF-8 byte budget without
// splitting a Unicode code point. maxBytes must be positive.
func TruncateTitleUtf8(input string, maxBytes int) (string, error) {
	if err := positiveInteger("maxBytes", maxBytes); err != nil {
		return "", err
	}
	if len(input) <= maxBytes {
		return input, nil
	}
	used := 0
	for i, r := range input {
		size := utf8.RuneLen(r)
		if size < 0 {
			size = 3
		}
		if used+size > maxBytes {
			return input[:i], nil
		}
		used += size
	}
	return input, nil
}

func trimEnd(input string) string { return strings.TrimRightFunc(input, isJSWhitespace) }

// NormalizeSessionTitle normalizes one accepted session title and enforces
// its UTF-8 byte budget; the result is a terminal-safe one-line title,
// possibly empty after sanitization.
func NormalizeSessionTitle(input string, maxBytes int) (string, error) {
	truncated, err := TruncateTitleUtf8(cleanTitleText(input), maxBytes)
	if err != nil {
		return "", err
	}
	return trimEnd(truncated), nil
}

// FallbackSessionTitle derives the deterministic first-prompt fallback: the
// normalized leading words within both limits.
func FallbackSessionTitle(input string, maxWords, maxBytes int) (string, error) {
	if err := positiveInteger("maxWords", maxWords); err != nil {
		return "", err
	}
	words := []string{}
	for _, word := range strings.Split(cleanTitleText(input), " ") {
		if word != "" && len(words) < maxWords {
			words = append(words, word)
		}
	}
	truncated, err := TruncateTitleUtf8(strings.Join(words, " "), maxBytes)
	if err != nil {
		return "", err
	}
	return trimEnd(truncated), nil
}

// visibleLength is normalizeSessionTitle(text, MAX_SAFE_INTEGER).length.
func visibleLength(text string) int { return len(cleanTitleText(text)) }
