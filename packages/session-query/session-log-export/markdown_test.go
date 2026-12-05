// Port of DSH packages/session-query/session-log-export/tests/markdown.host.spec.ts.

package sessionlogexport

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
)

func ev(t *testing.T, raw string) session.SessionEvent {
	t.Helper()
	var event session.SessionEvent
	if err := json.Unmarshal([]byte(raw), &event); err != nil {
		t.Fatalf("%v: %s", err, raw)
	}
	return event
}

func js(value any) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

type fixtures struct{ t *testing.T }

func (f fixtures) title(seq int, title string) session.SessionEvent {
	return ev(f.t, fmt.Sprintf(`{"type":"session/title","seq":%d,"time":%d,"data":{"title":%s,"messageSeqs":[],"source":{"kind":"fallback"}}}`, seq, seq, js(title)))
}

func (f fixtures) start(seq, turn int) session.SessionEvent {
	return ev(f.t, fmt.Sprintf(`{"type":"turn/start","seq":%d,"time":%d,"data":{"turn":%d}}`, seq, seq, turn))
}

func (f fixtures) end(seq, turn int) session.SessionEvent {
	return ev(f.t, fmt.Sprintf(`{"type":"turn/end","seq":%d,"time":%d,"data":{"turn":%d,"reason":{"kind":"completed"}}}`, seq, seq, turn))
}

func (f fixtures) userBlocksOp(seq int, content, source, op string) session.SessionEvent {
	return ev(f.t, fmt.Sprintf(`{"type":"user/message","seq":%d,"time":%d,"data":{"role":"user","id":"user-%d","source":%s,"content":%s},"surfaceOp":%s}`, seq, seq, seq, source, content, op))
}

func (f fixtures) user(seq int, text string) session.SessionEvent {
	return f.userBlocks(seq, `[`+textBlock(text)+`]`)
}

func (f fixtures) injected(seq int, text, op string) session.SessionEvent {
	return f.userBlocksOp(seq, `[`+textBlock(text)+`]`, `{"kind":"model","provider":"test","model":"test"}`, op)
}

func (f fixtures) userBlocks(seq int, content string) session.SessionEvent {
	return f.userBlocksOp(seq, content, `{"kind":"user"}`, `"append"`)
}

func (f fixtures) assistantOp(seq int, content, op string) session.SessionEvent {
	return ev(f.t, fmt.Sprintf(`{"type":"assistant/message","seq":%d,"time":%d,"data":{"turn":1,"step":1,"message":{"role":"assistant","id":"assistant-%d","source":{"kind":"model","provider":"test","model":"test"},"content":%s},"stream":[]},"surfaceOp":%s}`, seq, seq, seq, content, op))
}

func (f fixtures) assistant(seq int, blocks ...string) session.SessionEvent {
	return f.assistantOp(seq, "["+strings.Join(blocks, ",")+"]", `"append"`)
}

func (f fixtures) toolCall(seq int, id, name, arguments string) session.SessionEvent {
	return ev(f.t, fmt.Sprintf(`{"type":"tool/call","seq":%d,"time":%d,"data":{"turn":1,"step":1,"callId":%s,"name":%s,"arguments":%s}}`, seq, seq, js(id), js(name), js(arguments)))
}

func (f fixtures) toolResultOp(seq int, id, content string, isError bool, reason, op string) session.SessionEvent {
	flag := ""
	if isError {
		flag = `,"isError":true`
	}
	failure := ""
	if reason != "" {
		failure = fmt.Sprintf(`,"error":{"name":"ToolError","code":"TOOL_FAILED","reason":%s}`, js(reason))
	}
	return ev(f.t, fmt.Sprintf(`{"type":"tool/result","seq":%d,"time":%d,"data":{"turn":1,"step":1,"message":{"role":"tool","id":"result-%d","source":{"kind":"tool","callId":%s},"toolCallId":%s,"content":%s%s}%s},"surfaceOp":%s}`,
		seq, seq, seq, js(id), js(id), content, flag, failure, op))
}

func (f fixtures) toolResult(seq int, id string, blocks ...string) session.SessionEvent {
	return f.toolResultOp(seq, id, "["+strings.Join(blocks, ",")+"]", false, "", `"append"`)
}

func textBlock(value string) string { return `{"type":"text","text":` + js(value) + `}` }

func replaceOp(start, end int) string {
	return fmt.Sprintf(`{"op":"replace","startSeq":%d,"endSeq":%d}`, start, end)
}

func render(f fixtures, title string, events ...session.SessionEvent) string {
	return FormatSessionMarkdown(append([]session.SessionEvent{f.title(0, title)}, events...), "")
}

func expectContains(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Fatalf("missing %q in:\n%s", part, text)
		}
	}
}

func expectMissing(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if strings.Contains(text, part) {
			t.Fatalf("unexpected %q in:\n%s", part, text)
		}
	}
}

func count(text, pattern string) int {
	return len(regexp.MustCompile(pattern).FindAllStringIndex(text, -1))
}

func TestMarkdownLatestTitleAndUntitled(t *testing.T) {
	f := fixtures{t}
	events := []session.SessionEvent{f.title(0, "Old title"), f.start(1, 1), f.user(2, "Question"), f.title(3, "Latest title"), f.assistant(4, textBlock("Answer")), f.end(5, 1)}
	markdown := FormatSessionMarkdown(events, "")
	expectContains(t, markdown, "# Latest title")
	expectMissing(t, markdown, "# Old title")
	blank := []session.SessionEvent{f.title(0, "   "), f.start(1, 1), f.user(2, "Question"), f.end(3, 1)}
	if got := FormatSessionMarkdown(blank, ""); got != "# Untitled Session\n\n> Question\n" {
		t.Fatal(got)
	}
	if got := FormatSessionMarkdown(nil, ""); got != "# Untitled Session\n" {
		t.Fatal(got)
	}
}

func TestMarkdownSourcePath(t *testing.T) {
	f := fixtures{t}
	events := []session.SessionEvent{f.title(0, "Source path"), f.start(1, 1), f.user(2, "Question"), f.assistant(3, textBlock("Answer")), f.end(4, 1)}
	sourcePath := "/tmp/Session files/```\nsecond"
	want := strings.Join([]string{"# Source path", "", "Session file:", "", "````text", sourcePath, "````", "", "> Question", "", "Answer", ""}, "\n")
	if got := FormatSessionMarkdown(events, sourcePath); got != want {
		t.Fatal(got)
	}
	if got := FormatSessionMarkdown(events, ""); got != "# Source path\n\n> Question\n\nAnswer\n" {
		t.Fatal(got)
	}
	if len(events) != 5 {
		t.Fatal("mutated")
	}
}

func TestMarkdownChronologyAcrossInheritanceAndCompaction(t *testing.T) {
	f := fixtures{t}
	markdown := render(f, "Chronology",
		f.start(1, 1), f.user(2, "Original question"), f.assistant(3, textBlock("Original working note")),
		f.toolCall(4, "call-1", "read", `{"file_path":"a.md"}`), f.toolResult(5, "call-1", textBlock("alpha")),
		f.assistant(6, textBlock("Original answer")), f.end(7, 1),
		ev(t, `{"type":"session/end-seed","seq":8,"time":8,"data":{}}`),
		f.injected(9, "COMPACTED SUMMARY TEXT", replaceOp(2, 6)),
		f.start(10, 2), f.user(11, "Follow-up question"), f.assistant(12, textBlock("Second answer")), f.end(13, 2),
	)
	expectContains(t, markdown, "> Original question", "Original working note", "Original answer", "> Follow-up question", "Second answer")
	expectMissing(t, markdown, "COMPACTED SUMMARY TEXT")
	if strings.Index(markdown, "Original answer") > strings.Index(markdown, "Second answer") || count(markdown, "Original answer") != 1 ||
		!strings.HasSuffix(markdown, "\n") || strings.HasSuffix(markdown, "\n\n") {
		t.Fatal(markdown)
	}
}

func TestMarkdownTurnLayout(t *testing.T) {
	f := fixtures{t}
	markdown := render(f, "Turn layout",
		f.start(1, 1), f.user(2, "Please inspect"), f.assistant(3, textBlock("I will inspect.")),
		f.toolCall(4, "call-1", "bash", `{"command":"echo hi"}`), f.toolResult(5, "call-1", textBlock("hi\n")),
		f.assistant(6, textBlock("Done.")), f.end(7, 1))
	want := strings.Join([]string{
		"# Turn layout", "", "> Please inspect", "", "<details><summary>2 previous messages</summary>", "",
		"**Assistant**", "", "I will inspect.", "", "**Tool: `bash`**", "", "```json", "{", `  "command": "echo hi"`, "}", "```", "",
		"**Result**", "", "```", "hi", "```", "", "</details>", "", "Done.", "",
	}, "\n")
	if markdown != want {
		t.Fatalf("%q", markdown)
	}
}

func TestMarkdownSteeringOrder(t *testing.T) {
	f := fixtures{t}
	markdown := render(f, "Steering order",
		f.start(1, 1), f.user(2, "Start the task"), f.assistant(3, textBlock("Working before steering")),
		f.toolCall(4, "call-1", "bash", `{"command":"first"}`), f.toolResult(5, "call-1", textBlock("first result")),
		f.user(6, "Steer to the second path"), f.assistant(7, textBlock("Working after steering")),
		f.toolCall(8, "call-2", "bash", `{"command":"second"}`), f.toolResult(9, "call-2", textBlock("second result")),
		f.assistant(10, textBlock("Final answer")), f.end(11, 1))
	order := []string{"Working before steering", "first result", "> Steer to the second path", "Working after steering", "second result", "Final answer"}
	previous := -1
	for _, part := range order {
		index := strings.Index(markdown, part)
		if index <= previous {
			t.Fatalf("%s out of order:\n%s", part, markdown)
		}
		previous = index
	}
	if count(markdown, `<details>`) != 2 || count(markdown, `<details><summary>2 previous messages</summary>`) != 2 {
		t.Fatal(markdown)
	}
}

func TestMarkdownAuthoredFinal(t *testing.T) {
	f := fixtures{t}
	authored := strings.Join([]string{"Before", "", "<details>", "<summary>Authored</summary>", "", "```html", "<summary>code</summary>", "```", "", "</details>", "", "After"}, "\n")
	markdown := render(f, "Authored final", f.start(1, 1), f.user(2, "Show details"), f.assistant(3, textBlock(authored)), f.end(4, 1))
	expectContains(t, markdown, authored)
	expectMissing(t, markdown, "&lt;")
	if !strings.HasSuffix(markdown, authored+"\n") {
		t.Fatal(markdown)
	}
}

func TestMarkdownIgnoresReplacements(t *testing.T) {
	f := fixtures{t}
	markdown := render(f, "Replacements",
		f.start(1, 1), f.user(2, "Original prompt"), f.assistant(3, textBlock("Original commentary")),
		f.toolCall(4, "call-1", "bash", `{"command":"original"}`), f.toolResult(5, "call-1", textBlock("original full output")),
		f.assistant(6, textBlock("Original final")), f.end(7, 1),
		f.assistantOp(8, "["+textBlock("REPLACEMENT ASSISTANT")+"]", replaceOp(3, 6)),
		f.toolResultOp(9, "call-1", "["+textBlock("REPLACEMENT TOOL OUTPUT")+"]", false, "", replaceOp(5, 5)),
		f.userBlocksOp(10, "["+textBlock("REPLACEMENT USER")+"]", `{"kind":"user"}`, replaceOp(2, 2)),
	)
	expectContains(t, markdown, "> Original prompt", "Original commentary", "original full output", "Original final")
	expectMissing(t, markdown, "REPLACEMENT ASSISTANT", "REPLACEMENT TOOL OUTPUT", "REPLACEMENT USER", "**Tool: `unknown`**")
	if count(markdown, "original full output") != 1 || count(markdown, "<details>") != 1 {
		t.Fatal(markdown)
	}
}

func TestMarkdownNoEmptyAssistant(t *testing.T) {
	f := fixtures{t}
	if got := render(f, "Whitespace", f.start(1, 1), f.user(2, "Question"), f.assistant(3, textBlock("   \n\t")), f.assistant(4, textBlock("Answer")), f.end(5, 1)); got != "# Whitespace\n\n> Question\n\nAnswer\n" {
		t.Fatalf("%q", got)
	}
}

func TestMarkdownIndentation(t *testing.T) {
	f := fixtures{t}
	markdown := render(f, "Indented code", f.start(1, 1), f.user(2, "Show code"),
		f.assistant(3, textBlock("    <details>\n    <summary>literal code</summary>")),
		f.assistant(4, textBlock("\tif (ready) {\n\t  run()\n\t}")), f.end(5, 1))
	expectContains(t, markdown, "**Assistant**\n\n    <details>\n    <summary>literal code</summary>", "\tif (ready) {\n\t  run()\n\t}")
	expectMissing(t, markdown, "&lt;details>")
	if !strings.HasSuffix(markdown, "\t}\n") {
		t.Fatal(markdown)
	}
}

func TestMarkdownClosesUnfinishedCommentaryFences(t *testing.T) {
	f := fixtures{t}
	for _, c := range []struct{ title, first, after, want string }{
		{"Backtick fence", "Before\n\n```ts\nconst x = 1", "After backtick", "const x = 1\n```\n\n</details>\n\nAfter backtick"},
		{"Tilde fence", "~~~js\nconst y = 2", "After tilde", "const y = 2\n~~~\n\n</details>\n\nAfter tilde"},
		{"Longer fence", "````md\nlonger fence", "After longer", "longer fence\n````\n\n</details>\n\nAfter longer"},
	} {
		markdown := render(f, c.title, f.start(1, 1), f.user(2, "Question"), f.assistant(3, textBlock(c.first)), f.assistant(4, textBlock(c.after)), f.end(5, 1))
		expectContains(t, markdown, c.want)
	}
}

func TestMarkdownInvalidBacktickInfo(t *testing.T) {
	f := fixtures{t}
	markdown := render(f, "Invalid fence", f.start(1, 1), f.user(2, "Question"), f.assistant(3, textBlock("```bad`info\nstill prose")), f.assistant(4, textBlock("After invalid")), f.end(5, 1))
	expectContains(t, markdown, "```bad`info\nstill prose", "still prose\n\n</details>\n\nAfter invalid")
	if count(markdown, "```") != 1 {
		t.Fatal(markdown)
	}
}

func TestMarkdownClosesUnfinishedFinalFence(t *testing.T) {
	f := fixtures{t}
	markdown := render(f, "Final fence", f.start(1, 1), f.user(2, "First question"), f.assistant(3, textBlock("```sh\necho hi")), f.end(4, 1),
		f.start(5, 2), f.user(6, "Second question"), f.end(7, 2))
	expectContains(t, markdown, "echo hi\n```\n\n> Second question")
}

func TestMarkdownBlankEdgeLines(t *testing.T) {
	f := fixtures{t}
	if got := render(f, "Edge blanks", f.start(1, 1), f.user(2, "Question"), f.assistant(3, textBlock("\n    first\n\n    second\n\n")), f.end(4, 1)); got != "# Edge blanks\n\n> Question\n\n    first\n\n    second\n" {
		t.Fatalf("%q", got)
	}
}

func TestMarkdownEscaping(t *testing.T) {
	f := fixtures{t}
	markdown := render(f, "Escaping", f.start(1, 1), f.user(2, "Run it"),
		f.assistant(3, textBlock("Before\n\n</details>\n\n```md\n</details>\n```\n\n```bad`info")),
		f.toolCall(4, "call-1", "</summary>", `{"value":"`+"````"+`"}`),
		f.toolResult(5, "call-1", textBlock("`````\n</details>")),
		f.assistant(6, textBlock("Finished")), f.end(7, 1))
	expectContains(t, markdown, "&lt;/details>", "```md\n</details>\n```", "`````json", "``````", "**Tool: `&lt;/summary>`**")
	if !strings.HasSuffix(markdown, "</details>\n\nFinished\n") {
		t.Fatal(markdown)
	}
	// Go-only: Unicode case folding like the JS `iu` flags (U+017F folds to s).
	if got := escapeWrapperTags("<DETAILS> <ſummary/> <detailsx> <details"); got != "&lt;DETAILS> &lt;ſummary/> <detailsx> <details" {
		t.Fatal(got)
	}
}

func TestMarkdownAttachmentsAndHiddenInput(t *testing.T) {
	f := fixtures{t}
	attachments := `[` + textBlock("See the attachments.") +
		`,{"type":"image","attachment":{"attachmentId":"img-secret-1","mediaType":"image/png","bytes":123,"width":640,"height":480,"name":"diagram.png"}}` +
		`,{"type":"file","attachment":{"attachmentId":"file-secret-1","name":"notes.txt","bytes":42}}]`
	markdown := render(f, "Hidden input", f.start(1, 1),
		ev(t, `{"type":"system/message","seq":2,"time":2,"data":{"turn":1,"step":1,"message":{"role":"system","id":"system-1","source":{"kind":"system-prompt"},"content":[`+textBlock("SYSTEM ONLY")+`]}},"surfaceOp":"append"}`),
		f.userBlocks(3, attachments),
		f.injected(4, "SECRET INJECTED", `"append"`),
		f.assistant(5, `{"type":"reasoning","text":"REASONING ONLY"}`, textBlock("Visible answer")),
		f.end(6, 1))
	expectContains(t, markdown, "> See the attachments.", "> [Image: diagram.png (640×480, 123 bytes)]", "> [File: notes.txt (42 bytes)]", "Visible answer")
	expectMissing(t, markdown, "img-secret-1", "file-secret-1", "SECRET INJECTED", "SYSTEM ONLY", "REASONING ONLY")
}

func TestMarkdownHeadingOnly(t *testing.T) {
	f := fixtures{t}
	if got := render(f, "One\nTwo"); got != "# One Two\n" {
		t.Fatal(got)
	}
	if got := render(f, "  "); got != "# Untitled Session\n" {
		t.Fatal(got)
	}
}

func TestMarkdownToolOnlyAndIncomplete(t *testing.T) {
	f := fixtures{t}
	markdown := render(f, "Incomplete", f.start(1, 1), f.user(2, "Run the tool"),
		f.assistant(3, `{"type":"tool-call","id":"call-1","name":"bash","arguments":"{}"}`),
		f.toolCall(4, "call-1", "bash", "{}"),
		f.toolResultOp(5, "call-1", "["+textBlock("done")+"]", true, "exit 1", `"append"`),
		f.start(6, 2), f.user(7, "Another"), f.toolCall(8, "call-2", "read", `{"file_path":"b.md"}`),
		f.toolResult(9, "call-2", `{"type":"image","attachment":{"attachmentId":"result-image","mediaType":"image/png","bytes":10,"width":1,"height":2}}`),
		f.toolCall(10, "call-3", "bash", "{}"))
	expectContains(t, markdown, "<details><summary>1 previous message</summary>", "**Result (error)**", "Error: exit 1", "[Image: attachment (1×2, 10 bytes)]", "(no result recorded)")
	expectMissing(t, markdown, "<details><summary>0 previous messages</summary>")
}

func TestMarkdownEdgeContent(t *testing.T) {
	f := fixtures{t}
	markdown := render(f, "Edge content",
		f.assistant(1, textBlock("No turn marker")), f.start(2, 1), f.user(3, "Only question"), f.end(4, 1),
		f.start(5, 2), f.userBlocks(6, `[`+textBlock("")+`,{"type":"tool-call","id":"user-tool","name":"read","arguments":"{}"}]`),
		f.assistant(7, textBlock(""), `{"type":"image","attachment":{"attachmentId":"assistant-image","mediaType":"image/png","bytes":8,"width":2,"height":3}}`,
			`{"type":"file","attachment":{"attachmentId":"assistant-file","name":"a.txt","bytes":4}}`),
		f.end(8, 2), f.start(9, 3), f.user(10, "Tools"), f.toolCall(11, "call-1", "bash", "not-json"),
		f.toolResult(12, "call-1", textBlock(""), `{"type":"file","attachment":{"attachmentId":"result-file","name":"b.txt","bytes":5}}`),
		f.toolCall(13, "call-2", "bash", "{}"),
		f.toolResultOp(14, "call-2", "[]", true, "boom", `"append"`),
		f.toolCall(15, "call-3", "bash", "{}"), f.toolResult(16, "call-3"),
		f.assistant(17, textBlock("Final")), f.end(18, 3))
	expectContains(t, markdown, "No turn marker", "> Only question", "[Image: attachment (2×3, 8 bytes)]", "[File: a.txt (4 bytes)]", "[File: b.txt (5 bytes)]", "not-json", "Error: boom", "(no output)", "Final")
}

func TestMarkdownOrphanToolResult(t *testing.T) {
	f := fixtures{t}
	markdown := render(f, "Orphan", f.start(1, 1), f.user(2, "Question"), f.toolResult(3, "missing-call", textBlock("orphan output")), f.assistant(4, textBlock("Answer")), f.end(5, 1))
	expectContains(t, markdown, "**Tool: `unknown`**", "orphan output", "<details><summary>1 previous message</summary>")
}

// Go-only: JSON.stringify(parsed, null, 2) shape, key order kept.
func TestJSONArgumentsIndent(t *testing.T) {
	if got := jsonArguments(`{"b":[1,{"c":[]}],"a":{},"s":"<x>"}`); got != "{\n  \"b\": [\n    1,\n    {\n      \"c\": []\n    }\n  ],\n  \"a\": {},\n  \"s\": \"<x>\"\n}" {
		t.Fatal(got)
	}
}
