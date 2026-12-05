// Port of DSH packages/session-query/session-log-export/src/markdown.ts.
//
// Pure backend converter for one complete committed Session log. The Session
// Markdown copy Host route uses it, and the package exports it for callers
// that already hold the logical events. The raw log is authoritative:
// compaction surface replacements never remove earlier messages, and
// fork-inherited history appears once. Reasoning, system and developer
// messages, injected non-human context, request headers, and runtime records
// are omitted.

package sessionlogexport

import (
	"bytes"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// untitledSessionMarkdownTitle is the heading used when the log carries no
// title and the Session has no name.
const untitledSessionMarkdownTitle = "Untitled Session"

type segmentKind int

const (
	segmentUser segmentKind = iota
	segmentAssistant
	segmentTool
)

type toolResult struct {
	text    string
	isError bool
	reason  *string
}

// segment is one UserSegment | AssistantEntry | ToolEntry.
type segment struct {
	kind segmentKind
	// text is the user or assistant text.
	text string
	// toolCalls marks an assistant entry carrying tool-call blocks.
	toolCalls bool
	// name / arguments / result describe a tool entry.
	name      string
	arguments string
	result    *toolResult
}

type turn struct {
	segments []*segment
	calls    map[string]*segment
}

// FormatSessionMarkdown renders one complete committed Session log as
// Markdown. It needs no mounted plugin, reads no storage, and does not mutate
// the supplied events. The latest `session/title` event supplies the heading;
// sourcePath ("" = absent) is the backend-resolved artifact path emitted
// verbatim in a fenced text block. The result ends in exactly one newline.
func FormatSessionMarkdown(events []session.SessionEvent, sourcePath string) string {
	var title *string
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Type == "session/title" {
			if text, ok := sf.AsString(member(events[i].Data, "title")); ok {
				title = &text
			}
			break
		}
	}
	sections := []string{"# " + normalizedTitle(title)}
	if sourcePath != "" {
		sections = append(sections, "Session file:\n\n"+fenced(sourcePath, "text", false))
	}
	for _, turn := range collectTurns(events) {
		finalIndex := finalReplyIndex(turn.segments)
		end := len(turn.segments)
		if finalIndex >= 0 {
			end = finalIndex
		}
		var pending []*segment
		for _, segment := range turn.segments[:end] {
			if segment.kind == segmentUser {
				if len(pending) > 0 {
					sections = append(sections, collapsibleSection(pending))
					pending = nil
				}
				sections = append(sections, quote(segment.text))
			} else {
				pending = append(pending, segment)
			}
		}
		if len(pending) > 0 {
			sections = append(sections, collapsibleSection(pending))
		}
		if finalIndex >= 0 {
			if text := closeUnfinishedFence(trimBlankEdgeLines(turn.segments[finalIndex].text)); text != "" {
				sections = append(sections, text)
			}
		}
	}
	return trimEndJS(strings.Join(sections, "\n\n")) + "\n"
}

// isJSWhitespace is JavaScript's `\s` (and String#trim) set.
func isJSWhitespace(r rune) bool { return unicode.IsSpace(r) || r == 0xFEFF }

func trimJS(text string) string    { return strings.TrimFunc(text, isJSWhitespace) }
func trimEndJS(text string) string { return strings.TrimRightFunc(text, isJSWhitespace) }

var lineBreak = regexp.MustCompile(`\r\n?|\n`)

func normalizedTitle(title *string) string {
	line := ""
	if title != nil {
		line = trimJS(lineBreak.ReplaceAllString(*title, " "))
	}
	if line == "" {
		return untitledSessionMarkdownTitle
	}
	return line
}

// member reads obj[key] from a JSON object value (Undefined otherwise).
func member(value sf.Value, key string) sf.Value {
	object, ok := sf.AsObject(value)
	if !ok {
		return sf.Undefined
	}
	return object.At(key)
}

func stringMember(value sf.Value, key string) string {
	text, _ := sf.AsString(member(value, key))
	return text
}

func surfaceAppend(event session.SessionEvent) bool {
	return event.SurfaceOp != nil && event.SurfaceOp.IsAppend()
}

// jsString is JavaScript `String(value)` for the JSON values a log carries.
func jsString(value sf.Value) string {
	switch typed := value.(type) {
	case string:
		return typed
	case float64:
		return sf.FormatNumber(typed)
	case bool:
		return strconv.FormatBool(typed)
	case nil:
		return "null"
	}
	if sf.IsUndefined(value) {
		return "undefined"
	}
	if _, ok := sf.AsArray(value); ok {
		return sf.Stringify(value)
	}
	return "[object Object]"
}

func collectTurns(events []session.SessionEvent) []*turn {
	turns := []*turn{}
	var current *turn
	begin := func() *turn {
		current = &turn{calls: map[string]*segment{}}
		turns = append(turns, current)
		return current
	}
	active := func() *turn {
		if current != nil {
			return current
		}
		return begin()
	}
	for _, event := range events {
		data := event.Data
		switch event.Type {
		case session.EventTurnStart:
			begin()
		case session.EventTurnEnd:
			current = nil
		case session.EventUserMessage:
			if !surfaceAppend(event) || stringMember(member(data, "source"), "kind") != "user" {
				break
			}
			if text := visibleContent(member(data, "content")); text != "" {
				active().segments = append(active().segments, &segment{kind: segmentUser, text: text})
			}
		case session.EventAssistantMessage:
			if !surfaceAppend(event) {
				break
			}
			content := member(member(data, "message"), "content")
			text := visibleContent(content)
			toolCalls := false
			blocks, _ := sf.AsArray(content)
			for _, block := range blocks {
				if stringMember(block, "type") == "tool-call" {
					toolCalls = true
				}
			}
			if trimBlankEdgeLines(text) != "" {
				active().segments = append(active().segments, &segment{kind: segmentAssistant, text: text, toolCalls: toolCalls})
			}
		case session.EventToolCall:
			turn := active()
			entry := &segment{kind: segmentTool, name: jsString(member(data, "name")), arguments: jsString(member(data, "arguments"))}
			turn.segments = append(turn.segments, entry)
			turn.calls[jsString(member(data, "callId"))] = entry
		case session.EventToolResult:
			if !surfaceAppend(event) {
				break
			}
			turn := active()
			message := member(data, "message")
			callID := jsString(member(message, "toolCallId"))
			entry := turn.calls[callID]
			if entry == nil {
				entry = &segment{kind: segmentTool, name: "unknown"}
				turn.segments = append(turn.segments, entry)
				turn.calls[callID] = entry
			}
			result := &toolResult{text: visibleContent(member(message, "content"))}
			result.isError, _ = sf.AsBool(member(message, "isError"))
			if reason, ok := sf.AsString(member(member(data, "error"), "reason")); ok {
				result.reason = &reason
			}
			entry.result = result
		}
	}
	out := turns[:0]
	for _, turn := range turns {
		if len(turn.segments) > 0 {
			out = append(out, turn)
		}
	}
	return out
}

func finalReplyIndex(segments []*segment) int {
	index := len(segments) - 1
	if index >= 0 && segments[index].kind == segmentAssistant && !segments[index].toolCalls {
		return index
	}
	return -1
}

func collapsibleSection(entries []*segment) string {
	summary := "1 previous message"
	if len(entries) != 1 {
		summary = strconv.Itoa(len(entries)) + " previous messages"
	}
	bodies := make([]string, len(entries))
	for i, entry := range entries {
		bodies[i] = renderEntry(entry)
	}
	return "<details><summary>" + summary + "</summary>\n\n" + strings.Join(bodies, "\n\n") + "\n\n</details>"
}

func renderEntry(entry *segment) string {
	if entry.kind == segmentAssistant {
		text := escapeWrapperTagsOutsideFences(closeUnfinishedFence(trimBlankEdgeLines(entry.text)))
		return "**Assistant**\n\n" + text
	}
	heading := "**Tool: `" + escapeWrapperTags(entry.name) + "`**"
	argumentsText := "(no arguments)"
	if entry.arguments != "" {
		argumentsText = fenced(jsonArguments(entry.arguments), "json", true)
	}
	result := entry.result
	resultHeading := "**Result**"
	if result != nil && result.isError {
		resultHeading = "**Result (error)**"
	}
	resultBody := ""
	switch {
	case result == nil:
		resultBody = "(no result recorded)"
	case result.reason != nil && *result.reason != "":
		resultBody = "Error: " + escapeWrapperTags(*result.reason)
		if result.text != "" {
			resultBody += "\n\n" + fenced(result.text, "", true)
		}
	case result.text == "":
		resultBody = "(no output)"
	default:
		resultBody = fenced(result.text, "", true)
	}
	return heading + "\n\n" + argumentsText + "\n\n" + resultHeading + "\n\n" + resultBody
}

func visibleContent(content sf.Value) string {
	blocks, _ := sf.AsArray(content)
	parts := []string{}
	for _, block := range blocks {
		switch stringMember(block, "type") {
		case "text":
			if text := stringMember(block, "text"); text != "" {
				parts = append(parts, text)
			}
		case "image":
			parts = append(parts, imageLabel(member(block, "attachment")))
		case "file":
			parts = append(parts, fileLabel(member(block, "attachment")))
		}
	}
	return strings.Join(parts, "\n\n")
}

var crlf = regexp.MustCompile(`\r\n?`)
var trailingNewlines = regexp.MustCompile(`\n+$`)

func quote(text string) string {
	normalized := trailingNewlines.ReplaceAllString(crlf.ReplaceAllString(text, "\n"), "")
	lines := strings.Split(normalized, "\n")
	for i, line := range lines {
		if line == "" {
			lines[i] = ">"
		} else {
			lines[i] = "> " + line
		}
	}
	return strings.Join(lines, "\n")
}

func imageLabel(ref sf.Value) string {
	return "[Image: " + labelName(member(ref, "name")) + " (" + jsString(member(ref, "width")) + "×" + jsString(member(ref, "height")) + ", " + jsString(member(ref, "bytes")) + " bytes)]"
}

func fileLabel(ref sf.Value) string {
	return "[File: " + labelName(member(ref, "name")) + " (" + jsString(member(ref, "bytes")) + " bytes)]"
}

func labelName(name sf.Value) string {
	normalized := ""
	if text, ok := sf.AsString(name); ok {
		var b strings.Builder
		space := false
		for _, r := range text {
			if isJSWhitespace(r) {
				if !space {
					b.WriteByte(' ')
				}
				space = true
				continue
			}
			space = false
			if r == ']' {
				b.WriteString(`\]`)
			} else {
				b.WriteRune(r)
			}
		}
		normalized = trimJS(b.String())
	}
	if normalized == "" {
		return "attachment"
	}
	return normalized
}

// jsonArguments pretty-prints JSON arguments like JSON.stringify(parsed,
// null, 2), or returns the raw text when it does not parse.
func jsonArguments(argumentsText string) string {
	parsed, err := sf.ParseJSON([]byte(argumentsText))
	if err != nil {
		return argumentsText
	}
	var b bytes.Buffer
	writeIndented(&b, parsed, "")
	return b.String()
}

func writeIndented(b *bytes.Buffer, value sf.Value, indent string) {
	inner := indent + "  "
	if items, ok := sf.AsArray(value); ok {
		if len(items) == 0 {
			b.WriteString("[]")
			return
		}
		b.WriteString("[\n")
		for i, item := range items {
			if i > 0 {
				b.WriteString(",\n")
			}
			b.WriteString(inner)
			writeIndented(b, item, inner)
		}
		b.WriteString("\n" + indent + "]")
		return
	}
	if object, ok := sf.AsObject(value); ok {
		keys := object.Keys()
		if len(keys) == 0 {
			b.WriteString("{}")
			return
		}
		b.WriteString("{\n")
		for i, key := range keys {
			if i > 0 {
				b.WriteString(",\n")
			}
			b.WriteString(inner + sf.Stringify(key) + ": ")
			writeIndented(b, object.At(key), inner)
		}
		b.WriteString("\n" + indent + "}")
		return
	}
	b.WriteString(sf.Stringify(value))
}

func fenced(text, language string, trimTrailing bool) string {
	content := text
	if trimTrailing {
		content = trailingNewlines.ReplaceAllString(text, "")
	}
	longest, run := 0, 0
	for i := 0; i < len(content); i++ {
		if content[i] == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", max(3, longest+1))
	return fence + language + "\n" + content + "\n" + fence
}

type fence struct {
	character byte
	length    int
}

type scannedLine struct {
	text string
	code bool
}

// trimBlankEdgeLines removes only blank edge lines, preserving the first and
// last content line's indentation and interior blank lines.
func trimBlankEdgeLines(text string) string {
	lines := strings.Split(crlf.ReplaceAllString(text, "\n"), "\n")
	start, end := 0, len(lines)
	for start < end && trimJS(lines[start]) == "" {
		start++
	}
	for end > start && trimJS(lines[end-1]) == "" {
		end--
	}
	return strings.Join(lines[start:end], "\n")
}

// scanMarkdown scans fenced and indented code once so wrapper escaping and
// unfinished-fence closure agree on what is code. This is a narrow Markdown
// block heuristic, not a parser.
func scanMarkdown(markdown string) ([]scannedLine, *fence) {
	lines := strings.Split(crlf.ReplaceAllString(markdown, "\n"), "\n")
	scanned := make([]scannedLine, 0, len(lines))
	var open *fence
	indented := false
	for _, line := range lines {
		if open != nil {
			scanned = append(scanned, scannedLine{line, true})
			if closesFence(line, *open) {
				open = nil
			}
			continue
		}
		if opening := openingFence(line); opening != nil {
			open = opening
			indented = false
			scanned = append(scanned, scannedLine{line, true})
			continue
		}
		if strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t") {
			indented = true
			scanned = append(scanned, scannedLine{line, true})
			continue
		}
		blank := trimJS(line) == ""
		scanned = append(scanned, scannedLine{line, indented && blank})
		if !blank {
			indented = false
		}
	}
	return scanned, open
}

// openingFencePattern is /^ {0,3}(`{3,}|~{3,})(.*)$/u (`.` excludes JS line
// terminators).
var openingFencePattern = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})([^\r\n  ]*)$")

func openingFence(line string) *fence {
	match := openingFencePattern.FindStringSubmatch(line)
	if match == nil {
		return nil
	}
	marker, info := match[1], match[2]
	if marker[0] == '`' && strings.Contains(info, "`") {
		return nil
	}
	return &fence{character: marker[0], length: len(marker)}
}

// closesFence is /^ {0,3}C{n,}\s*$/u.
func closesFence(line string, open fence) bool {
	i := 0
	for i < 3 && i < len(line) && line[i] == ' ' {
		i++
	}
	count := 0
	for i < len(line) && line[i] == open.character {
		i++
		count++
	}
	return count >= open.length && strings.TrimLeftFunc(line[i:], isJSWhitespace) == ""
}

// closeUnfinishedFence closes an assistant message that ended inside a code
// fence so the next message or generated details closer cannot be swallowed
// by that block.
func closeUnfinishedFence(markdown string) string {
	_, open := scanMarkdown(markdown)
	if open == nil {
		return markdown
	}
	content := trailingNewlines.ReplaceAllString(markdown, "")
	return content + "\n" + strings.Repeat(string(open.character), open.length)
}

// escapeWrapperTagsOutsideFences keeps arbitrary commentary inside a
// generated details section from closing the wrapper. Fenced and indented
// code keep their exact text.
func escapeWrapperTagsOutsideFences(markdown string) string {
	lines, _ := scanMarkdown(markdown)
	out := make([]string, len(lines))
	for i, line := range lines {
		if line.code {
			out[i] = line.text
		} else {
			out[i] = escapeWrapperTags(line.text)
		}
	}
	return strings.Join(out, "\n")
}

// escapeWrapperTags is text.replace(/<(?=\/?(?:details|summary)(?=[\s/>]))/giu, '&lt;').
func escapeWrapperTags(text string) string {
	if !strings.Contains(text, "<") {
		return text
	}
	var b strings.Builder
	for i := 0; i < len(text); i++ {
		if text[i] == '<' && wrapperTagAt(text[i+1:]) {
			b.WriteString("&lt;")
			continue
		}
		b.WriteByte(text[i])
	}
	return b.String()
}

func wrapperTagAt(rest string) bool {
	rest = strings.TrimPrefix(rest, "/")
	for _, name := range []string{"details", "summary"} {
		after, ok := foldPrefix(rest, name)
		if !ok {
			continue
		}
		r, _ := utf8.DecodeRuneInString(after)
		if after != "" && (isJSWhitespace(r) || r == '/' || r == '>') {
			return true
		}
	}
	return false
}

// foldPrefix matches name case-insensitively (Unicode simple folding, like
// the JS `iu` flags) at the start of text, returning the remainder.
func foldPrefix(text, name string) (string, bool) {
	for _, want := range name {
		if text == "" {
			return "", false
		}
		r, size := utf8.DecodeRuneInString(text)
		if !strings.EqualFold(string(r), string(want)) {
			return "", false
		}
		text = text[size:]
	}
	return text, true
}
