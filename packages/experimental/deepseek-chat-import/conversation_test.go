// Port of DSH packages/experimental/deepseek-chat-import/tests/conversation.host.spec.ts.

package deepseekchatimport

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/core/session"
)

var testBase = time.Date(2026, 11, 11, 2, 0, 0, 0, time.UTC).UnixMilli()

// at is `new Date(BASE + ms).toISOString()`.
func at(ms int64) string {
	return time.UnixMilli(testBase + ms).UTC().Format("2006-01-02T15:04:05.000Z")
}

type obj = map[string]any

type messageOptions struct {
	status string
	time   *int64
}

// msg builds one export message; parent 0 is null.
func msg(id, parent int64, role string, fragments []obj, options ...messageOptions) obj {
	option := messageOptions{}
	if len(options) > 0 {
		option = options[0]
	}
	status := option.status
	if status == "" {
		status = "FINISHED"
	}
	stamp := id * 1000
	if option.time != nil {
		stamp = *option.time
	}
	var parentID any
	if parent != 0 {
		parentID = parent
	}
	if fragments == nil {
		fragments = []obj{}
	}
	return obj{"id": id, "parent_id": parentID, "role": role, "status": status, "inserted_at": at(stamp), "fragments": fragments}
}

func timed(ms int64) messageOptions { return messageOptions{time: &ms} }

func status(value string) messageOptions { return messageOptions{status: value} }

func ask(content string) obj    { return obj{"type": "REQUEST", "content": content} }
func answer(content string) obj { return obj{"type": "RESPONSE", "content": content} }
func think(content string, elapsed ...float64) obj {
	var value any
	if len(elapsed) > 0 {
		value = elapsed[0]
	}
	return obj{"type": "THINK", "content": content, "elapsed_secs": value}
}

func frags(items ...obj) []obj { return items }

func conversationOf(messages []obj, title ...any) obj {
	var value any = "Original title"
	if len(title) > 0 {
		value = title[0]
	}
	if messages == nil {
		messages = []obj{}
	}
	return obj{"id": "conversation-1", "title": value, "inserted_at": at(0), "messages": messages}
}

func with(base obj, key string, value any) obj {
	copied := obj{}
	for k, v := range base {
		copied[k] = v
	}
	copied[key] = value
	return copied
}

// exportFile validates one fixture the way the importer reads a file.
func exportFile(t *testing.T, fixture obj) *ExportSessionFile {
	t.Helper()
	encoded, err := json.Marshal(fixture)
	if err != nil {
		t.Fatal(err)
	}
	value, ok := parseJSON(encoded)
	if !ok {
		t.Fatalf("fixture is not JSON: %s", encoded)
	}
	file, issues := parseSessionFile(value)
	if file == nil {
		t.Fatalf("fixture is invalid: %v", issues)
	}
	return file
}

func counter() func() string {
	next := 0
	return func() string {
		next++
		return fmt.Sprintf("id-%d", next)
	}
}

func convertFixture(t *testing.T, fixture obj, images map[string]attachment.ImageAttachmentRef) (*ConvertedConversation, error) {
	t.Helper()
	return ConvertConversation(exportFile(t, fixture), ConvertConversationOptions{CreateID: counter(), MaxTitleBytes: 80, Images: images})
}

func mustConvert(t *testing.T, fixture obj, images ...map[string]attachment.ImageAttachmentRef) *ConvertedConversation {
	t.Helper()
	var stored map[string]attachment.ImageAttachmentRef
	if len(images) > 0 {
		stored = images[0]
	}
	converted, err := convertFixture(t, fixture, stored)
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	return converted
}

// jsonOf is the plain JSON shape of a value, for structural comparison.
func jsonOf(t *testing.T, value any) any {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var decoded any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded
}

func expectJSON(t *testing.T, got any, want string) {
	t.Helper()
	var expected any
	if err := json.Unmarshal([]byte(want), &expected); err != nil {
		t.Fatalf("bad expectation %s: %v", want, err)
	}
	if actual := jsonOf(t, got); !reflect.DeepEqual(actual, expected) {
		encoded, _ := json.Marshal(actual)
		t.Fatalf("got  %s\nwant %s", encoded, want)
	}
}

func eventObjects(t *testing.T, events []session.SessionEvent) []obj {
	t.Helper()
	var decoded []obj
	encoded, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded
}

func eventsText(t *testing.T, events []session.SessionEvent) string {
	t.Helper()
	encoded, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

// history validates through the same seed checks as a live Session and
// projects model history.
func history(t *testing.T, events []session.SessionEvent) []obj {
	t.Helper()
	id := session.SessionID("imported")
	createdAt := int64(0)
	if len(events) > 0 {
		createdAt = events[0].Time
	}
	header := session.SessionHeader{Version: session.SessionFormatVersion, ID: id, CreatedAt: createdAt, Cwd: "/tmp/imported", IsSeeded: false}
	live, err := session.NewSession(id, events, &header, nil, nil)
	if err != nil {
		t.Fatalf("Session.create: %v", err)
	}
	messages, err := live.DeriveMessages()
	if err != nil {
		t.Fatal(err)
	}
	projected := []obj{}
	for _, message := range messages {
		projected = append(projected, obj{"role": message.Role, "content": jsonOf(t, message.Content)})
	}
	return projected
}

func roles(items []obj) []string {
	out := []string{}
	for _, item := range items {
		out = append(out, item["role"].(string))
	}
	return out
}

func eventTypes(events []session.SessionEvent) []string {
	out := []string{}
	for _, event := range events {
		out = append(out, event.Type)
	}
	return out
}

func ofType(t *testing.T, events []session.SessionEvent, kind string) []obj {
	t.Helper()
	out := []obj{}
	for _, event := range eventObjects(t, events) {
		if event["type"] == kind {
			out = append(out, event)
		}
	}
	return out
}

func dataOf(items []obj) []obj {
	out := []obj{}
	for _, item := range items {
		out = append(out, item["data"].(obj))
	}
	return out
}

func turnEnds(t *testing.T, events []session.SessionEvent) []any {
	t.Helper()
	out := []any{}
	for _, data := range dataOf(ofType(t, events, "turn/end")) {
		out = append(out, data["reason"])
	}
	return out
}

func resultText(content any) string {
	blocks, _ := content.([]any)
	if len(blocks) == 0 {
		return ""
	}
	block, _ := blocks[0].(obj)
	if block["type"] != "text" {
		return ""
	}
	text, _ := block["text"].(string)
	return text
}

func syntheticFile(fileID, name string, bytes int64) obj {
	digest := sha256.Sum256([]byte("deepseek-chat-export:" + fileID))
	return obj{"attachmentId": "sha256:" + hex.EncodeToString(digest[:]), "name": name, "bytes": bytes}
}

func contains(list []string, item string) bool {
	for _, value := range list {
		if value == item {
			return true
		}
	}
	return false
}

func expectErrorText(t *testing.T, err error, message string) {
	t.Helper()
	if err == nil || err.Error() != message {
		t.Fatalf("error = %v, want %q", err, message)
	}
}

func selectIDs(t *testing.T, fixture obj) []int64 {
	t.Helper()
	chain, err := SelectBranch(exportFile(t, fixture))
	if err != nil {
		t.Fatalf("selectBranch: %v", err)
	}
	ids := []int64{}
	for _, message := range chain {
		ids = append(ids, message.ID)
	}
	return ids
}

func selectError(t *testing.T, fixture obj) error {
	t.Helper()
	_, err := SelectBranch(exportFile(t, fixture))
	return err
}

func TestSelectBranch(t *testing.T) {
	t.Run("follows the greatest message id when current_message_id is absent", func(t *testing.T) {
		messages := []obj{
			msg(1, 0, "USER", frags(ask("q1"))),
			msg(2, 1, "ASSISTANT", frags(answer("a1"))),
			msg(3, 2, "USER", frags(ask("q2"))),
			msg(4, 3, "ASSISTANT", frags(answer("a2")), timed(99_000)),
			msg(5, 2, "USER", frags(ask("q2 edited"))),
			msg(6, 5, "ASSISTANT", frags(answer("a2 edited"))),
		}
		if ids := selectIDs(t, conversationOf(messages)); !reflect.DeepEqual(ids, []int64{1, 2, 5, 6}) {
			t.Fatalf("ids = %v", ids)
		}
		reversed := []obj{}
		for index := len(messages) - 1; index >= 0; index-- {
			reversed = append(reversed, messages[index])
		}
		if ids := selectIDs(t, conversationOf(reversed)); !reflect.DeepEqual(ids, []int64{1, 2, 5, 6}) {
			t.Fatalf("reversed ids = %v", ids)
		}
	})

	t.Run("follows current_message_id into another branch and falls back when it names nothing", func(t *testing.T) {
		file := conversationOf([]obj{
			msg(1, 0, "USER", frags(ask("q1"))),
			msg(2, 1, "ASSISTANT", frags(answer("a1"))),
			msg(3, 2, "USER", frags(ask("q2"))),
			msg(4, 3, "ASSISTANT", frags(answer("a2"))),
			msg(5, 2, "USER", frags(ask("q2 edited"))),
			msg(6, 5, "ASSISTANT", frags(answer("a2 edited"))),
		})
		for _, item := range []struct {
			current any
			want    []int64
		}{{4, []int64{1, 2, 3, 4}}, {2, []int64{1, 2}}, {nil, []int64{1, 2, 5, 6}}, {99, []int64{1, 2, 5, 6}}} {
			if ids := selectIDs(t, with(file, "current_message_id", item.current)); !reflect.DeepEqual(ids, item.want) {
				t.Fatalf("current %v: ids = %v", item.current, ids)
			}
		}
	})

	t.Run("rejects trees it cannot linearize", func(t *testing.T) {
		err := selectError(t, conversationOf(nil))
		var conversation *ExportConversationError
		if !errors.As(err, &conversation) || conversation.Message != "conversation has no messages" {
			t.Fatalf("error = %#v", err)
		}
		expectErrorText(t, selectError(t, conversationOf([]obj{msg(1, 0, "USER", nil), msg(1, 0, "USER", nil)})), "duplicate message id 1")
		expectErrorText(t, selectError(t, with(conversationOf([]obj{msg(2, 7, "USER", nil)}), "current_message_id", 2)), "message parent 7 does not exist")
		cycle := conversationOf([]obj{msg(1, 2, "USER", nil), msg(2, 1, "ASSISTANT", nil)})
		expectErrorText(t, selectError(t, cycle), "message 2 is part of a parent cycle")
		expectErrorText(t, selectError(t, with(cycle, "current_message_id", 1)), "message 1 is part of a parent cycle")
	})
}

func TestMessageTime(t *testing.T) {
	t.Run("reads RFC 3339 timestamps with any fractional precision", func(t *testing.T) {
		message := ExportMessage{ID: 1, Role: "USER", Status: "FINISHED", InsertedAt: "2026-11-11T02:33:23Z"}
		if value, err := MessageTime(message); err != nil || value != time.Date(2026, 11, 11, 2, 33, 23, 0, time.UTC).UnixMilli() {
			t.Fatalf("time = %d %v", value, err)
		}
		message.InsertedAt = "2026-11-11T02:33:23.123456789Z"
		if value, err := MessageTime(message); err != nil || value != time.Date(2026, 11, 11, 2, 33, 23, 123_000_000, time.UTC).UnixMilli() {
			t.Fatalf("time = %d %v", value, err)
		}
		message.InsertedAt = "yesterday"
		_, err := MessageTime(message)
		expectErrorText(t, err, "message 1 has an invalid inserted_at")
	})
}

func TestConvertConversation(t *testing.T) {
	t.Run("maps questions, reasoning, and answers to completed turns with the original title and times", func(t *testing.T) {
		converted := mustConvert(t, conversationOf([]obj{
			msg(1, 0, "USER", frags(ask("What is 2 + 2?")), timed(1_000)),
			// The export stamps a reply a few milliseconds before its question.
			msg(2, 1, "ASSISTANT", frags(think("Add them.", 1.5), answer("4")), timed(995)),
			msg(3, 2, "USER", frags(ask("And 3 + 3?")), timed(5_000)),
			msg(4, 3, "ASSISTANT", frags(answer("6")), timed(5_000)),
		}))
		if converted.Title == nil || *converted.Title != "Original title" {
			t.Fatalf("title = %v", converted.Title)
		}
		if converted.CreatedAt != testBase+1_000 {
			t.Fatalf("createdAt = %d", converted.CreatedAt)
		}
		expectJSON(t, eventTypes(converted.Events), `["turn/start","step/start","system/message","user/message","assistant/message","step/end","turn/end","session/title",
			"turn/start","step/start","user/message","assistant/message","step/end","turn/end"]`)
		times := []int64{}
		for index, event := range converted.Events {
			if int(event.Seq) != index {
				t.Fatalf("seq %d at %d", event.Seq, index)
			}
			times = append(times, event.Time-testBase)
		}
		if !reflect.DeepEqual(times, []int64{1_000, 1_000, 1_000, 1_000, 2_500, 2_500, 2_500, 2_500, 5_000, 5_000, 5_000, 5_000, 5_000, 5_000}) {
			t.Fatalf("times = %v", times)
		}
		// An empty system head holds surface node 0 and adds nothing to model history.
		head := eventObjects(t, converted.Events)[2]
		if head["type"] != "system/message" || head["surfaceOp"] != "append" {
			t.Fatalf("head = %v", head)
		}
		data := head["data"].(obj)
		message := data["message"].(obj)
		delete(message, "id")
		expectJSON(t, data, `{"turn":1,"step":1,"message":{"role":"system","content":[],"source":{"kind":"system-prompt"}}}`)
		expectJSON(t, dataOf(ofType(t, converted.Events, "session/title"))[0], `{"title":"Original title","messageSeqs":[],"source":{"kind":"user"}}`)
		expectJSON(t, turnEnds(t, converted.Events), `[{"kind":"completed"},{"kind":"completed"}]`)
		assistant := dataOf(ofType(t, converted.Events, "assistant/message"))[0]
		if assistant["turn"] != 1.0 || assistant["step"] != 1.0 || len(assistant["stream"].([]any)) != 0 {
			t.Fatalf("assistant = %v", assistant)
		}
		expectJSON(t, assistant["message"].(obj)["source"], `{"kind":"model","provider":"deepseek-chat-export","model":"deepseek-chat-export"}`)
		expectJSON(t, history(t, converted.Events), `[
			{"role":"user","content":[{"type":"text","text":"What is 2 + 2?"}]},
			{"role":"assistant","content":[{"type":"reasoning","text":"Add them."},{"type":"text","text":"4"}]},
			{"role":"user","content":[{"type":"text","text":"And 3 + 3?"}]},
			{"role":"assistant","content":[{"type":"text","text":"6"}]}]`)
	})

	t.Run("ignores empty text and fragments that do not belong to the message role", func(t *testing.T) {
		converted := mustConvert(t, conversationOf([]obj{
			msg(1, 0, "USER", frags(think("stray"), ask("q"))),
			msg(2, 1, "ASSISTANT", frags(think(""), ask("stray request"), obj{"type": "FILE", "files": []any{}}, answer(""), answer("a"))),
		}))
		expectJSON(t, history(t, converted.Events), `[{"role":"user","content":[{"type":"text","text":"q"}]},{"role":"assistant","content":[{"type":"text","text":"a"}]}]`)
	})

	t.Run("omits the title event for a missing or blank title", func(t *testing.T) {
		turn := []obj{msg(1, 0, "USER", frags(ask("q"))), msg(2, 1, "ASSISTANT", frags(answer("a")))}
		if contains(eventTypes(mustConvert(t, conversationOf(turn, nil)).Events), "session/title") {
			t.Fatal("null title wrote a title event")
		}
		if title := mustConvert(t, conversationOf(turn, "  ")).Title; title != nil {
			t.Fatalf("title = %q", *title)
		}
		if contains(eventTypes(mustConvert(t, conversationOf(turn, "\n\t ")).Events), "session/title") {
			t.Fatal("blank title wrote a title event")
		}
	})

	t.Run("collapses whitespace in the title and truncates it to the UTF-8 byte limit", func(t *testing.T) {
		turn := []obj{msg(1, 0, "USER", frags(ask("q"))), msg(2, 1, "ASSISTANT", frags(answer("a")))}
		converted := mustConvert(t, conversationOf(turn, "  Trip\n\nplan\tfor "+strings.Repeat("汉", 40)+"  "))
		// 'Trip plan for ' is 14 bytes; each Han character is 3 bytes, so 22 fit in the remaining 66.
		want := "Trip plan for " + strings.Repeat("汉", 22)
		if converted.Title == nil || *converted.Title != want {
			t.Fatalf("title = %v", converted.Title)
		}
		if title := dataOf(ofType(t, converted.Events, "session/title"))[0]["title"]; title != want {
			t.Fatalf("event title = %v", title)
		}
	})

	t.Run("writes one empty text block for a user message without content, in the first turn and later", func(t *testing.T) {
		converted := mustConvert(t, conversationOf([]obj{
			msg(1, 0, "USER", frags(ask("  "))),
			msg(2, 1, "ASSISTANT", frags(answer("a1"))),
			msg(3, 2, "USER", frags(obj{"type": "FILE", "files": []any{}})),
			msg(4, 3, "ASSISTANT", frags(answer("a2"))),
			msg(5, 4, "USER", nil),
			msg(6, 5, "ASSISTANT", frags(answer("a3"))),
		}))
		// Seed validation and the model-history projection accept the empty block.
		expectJSON(t, history(t, converted.Events), `[
			{"role":"user","content":[{"type":"text","text":""}]},
			{"role":"assistant","content":[{"type":"text","text":"a1"}]},
			{"role":"user","content":[{"type":"text","text":""}]},
			{"role":"assistant","content":[{"type":"text","text":"a2"}]},
			{"role":"user","content":[{"type":"text","text":""}]},
			{"role":"assistant","content":[{"type":"text","text":"a3"}]}]`)
		if strings.Contains(eventsText(t, converted.Events), "[empty message]") {
			t.Fatal("an empty message placeholder was written")
		}
	})

	t.Run("replays searches and opened pages as web tool steps split at later reasoning", func(t *testing.T) {
		converted := mustConvert(t, conversationOf([]obj{
			msg(1, 0, "USER", frags(ask("Find a bus route"))),
			msg(2, 1, "ASSISTANT", frags(
				think("Search first.", 1),
				obj{
					"type": "TOOL_SEARCH", "queries": []any{"bus route", " "},
					"results": []any{
						obj{"url": "https://a.example/route", "title": "Route A", "snippet": "Take bus 1", "published_at": "2025-11-24T16:00:00.000Z", "site_name": "A"},
						obj{"url": "https://b.example/", "title": nil, "snippet": "", "published_at": nil, "site_name": nil},
					},
				},
				think("Open the best results.", 2),
				obj{"type": "TOOL_OPEN", "status": "FINISHED", "url": "https://a.example/route", "title": "Route A", "published_at": nil},
				obj{"type": "TOOL_OPEN", "status": "FAILED", "url": "https://c.example/", "title": nil, "published_at": nil},
				obj{"type": "TOOL_OPEN", "status": "WIP", "url": "https://d.example/", "title": nil, "published_at": nil},
				think("Pages loaded.", 3),
				obj{"type": "TOOL_OPEN", "status": "FINISHED", "url": nil, "title": nil, "published_at": nil},
				obj{"type": "TOOL_SEARCH", "queries": []any{" "}, "results": []any{}},
				think("Summarize."),
				answer("Take bus 1."),
			)),
		}))
		expectJSON(t, eventTypes(converted.Events), `["turn/start","step/start","system/message","user/message",
			"assistant/message","tool/call","tool/result","step/end",
			"step/start","assistant/message","tool/call","tool/call","tool/result","tool/result","step/end",
			"step/start","assistant/message","step/end","turn/end","session/title"]`)
		assistants := dataOf(ofType(t, converted.Events, "assistant/message"))
		steps := []any{}
		for _, data := range assistants {
			steps = append(steps, data["step"])
		}
		expectJSON(t, steps, `[1,2,3]`)
		// The address-less open and the blank-query search replay as nothing.
		expectJSON(t, assistants[2]["message"].(obj)["content"], `[{"type":"reasoning","text":"Pages loaded."},{"type":"reasoning","text":"Summarize."},{"type":"text","text":"Take bus 1."}]`)
		calls := ofType(t, converted.Events, "tool/call")
		pairs := [][]any{}
		callIDs := []any{}
		for _, call := range calls {
			data := call["data"].(obj)
			pairs = append(pairs, []any{data["name"], data["arguments"]})
			callIDs = append(callIDs, data["callId"])
		}
		expectJSON(t, pairs, `[["web_search","{\"queries\":[\"bus route\"]}"],["web_fetch","{\"url\":\"https://a.example/route\"}"],["web_fetch","{\"url\":\"https://c.example/\"}"]]`)
		blockIDs := []any{}
		for _, data := range assistants {
			for _, block := range data["message"].(obj)["content"].([]any) {
				if block.(obj)["type"] == "tool-call" {
					blockIDs = append(blockIDs, block.(obj)["id"])
				}
			}
		}
		if !reflect.DeepEqual(blockIDs, callIDs) {
			t.Fatalf("block ids %v, call ids %v", blockIDs, callIDs)
		}
		results := ofType(t, converted.Events, "tool/result")
		for index, result := range results {
			if !reflect.DeepEqual(result["sourceEventSeqs"], []any{calls[index]["seq"]}) {
				t.Fatalf("result %d sources %v", index, result["sourceEventSeqs"])
			}
			message := result["data"].(obj)["message"].(obj)
			if message["toolCallId"] != callIDs[index] || message["isError"] != (index == 2) {
				t.Fatalf("result %d = %v", index, message)
			}
		}
		expectJSON(t, results[0]["data"].(obj)["meta"], `{"sources":[
			{"url":"https://a.example/route","title":"Route A","snippet":"Take bus 1","publishedAt":"2025-11-24T16:00:00.000Z"},
			{"url":"https://b.example/"}],"truncated":false}`)
		if text := resultText(results[0]["data"].(obj)["message"].(obj)["content"]); !strings.Contains(text, "- [Route A](https://a.example/route) — Take bus 1") {
			t.Fatalf("search text = %q", text)
		}
		expectJSON(t, results[1]["data"].(obj)["meta"], `{"url":"https://a.example/route","statusCode":200,"truncated":false}`)
		if text := resultText(results[1]["data"].(obj)["message"].(obj)["content"]); !strings.Contains(text, "Route A\n\nThe page content is not included in the DeepSeek chat export.") {
			t.Fatalf("fetch text = %q", text)
		}
		if _, ok := results[2]["data"].(obj)["meta"]; ok {
			t.Fatal("a failed open has meta")
		}
		expectJSON(t, results[2]["data"].(obj)["message"].(obj)["content"], `[{"type":"text","text":"Error: the page could not be opened."}]`)
		distinct := []int64{}
		for index, event := range converted.Events {
			if index == 0 || event.Time != converted.Events[index-1].Time {
				distinct = append(distinct, event.Time-testBase)
			}
		}
		if !reflect.DeepEqual(distinct, []int64{1_000, 3_000, 5_000, 8_000}) {
			t.Fatalf("times = %v", distinct)
		}
		expectJSON(t, roles(history(t, converted.Events)), `["user","assistant","tool","assistant","tool","tool","assistant"]`)
	})

	t.Run("splits steps at a stage_id change and keeps one stage in one step", func(t *testing.T) {
		converted := mustConvert(t, conversationOf([]obj{
			msg(1, 0, "USER", frags(ask("q"))),
			msg(2, 1, "ASSISTANT", frags(
				think("Search first.", 1),
				obj{"type": "TOOL_SEARCH", "queries": []any{"bus"}, "results": []any{}, "status": "FINISHED", "stage_id": 1},
				obj{"type": "TOOL_OPEN", "status": "FINISHED", "url": "https://a.example/", "title": nil, "stage_id": 2},
				obj{"type": "TOOL_OPEN", "status": "FINISHED", "url": "https://b.example/", "title": nil, "stage_id": 2},
				obj{"type": "TOOL_FIND", "status": "NO_RESULT", "pattern": "invoice", "stage_id": 3},
				answer("done"),
			)),
		}))
		assistants := dataOf(ofType(t, converted.Events, "assistant/message"))
		summary := [][]string{}
		steps := []any{}
		for _, data := range assistants {
			steps = append(steps, data["step"])
			line := []string{}
			for _, raw := range data["message"].(obj)["content"].([]any) {
				block := raw.(obj)
				switch block["type"] {
				case "tool-call":
					line = append(line, fmt.Sprintf("%s %s", block["name"], block["arguments"]))
				case "text":
					line = append(line, block["text"].(string))
				default:
					line = append(line, block["type"].(string))
				}
			}
			summary = append(summary, line)
		}
		expectJSON(t, steps, `[1,2,3]`)
		expectJSON(t, summary, `[["reasoning","web_search {\"queries\":[\"bus\"]}"],
			["web_fetch {\"url\":\"https://a.example/\"}","web_fetch {\"url\":\"https://b.example/\"}"],
			["done"]]`)
		calls := [][]any{}
		for _, data := range dataOf(ofType(t, converted.Events, "tool/call")) {
			calls = append(calls, []any{data["step"], data["name"]})
		}
		expectJSON(t, calls, `[[1,"web_search"],[2,"web_fetch"],[2,"web_fetch"]]`)
		expectJSON(t, roles(history(t, converted.Events)), `["user","assistant","tool","assistant","tool","tool","assistant"]`)
	})

	t.Run("keeps a step holding only text open until the next staged call joins it", func(t *testing.T) {
		converted := mustConvert(t, conversationOf([]obj{
			msg(1, 0, "USER", frags(ask("q"))),
			msg(2, 1, "ASSISTANT", frags(
				think("Read the link first.", 1),
				obj{"type": "READ_LINK", "results": []any{obj{"url": "https://a.example/bus", "title": "Bus lines", "signature": "secret"}}},
				obj{"type": "TOOL_SEARCH", "queries": []any{"bus"}, "results": []any{}, "status": "FINISHED", "stage_id": 2},
				obj{"type": "TOOL_OPEN", "status": "FINISHED", "url": "https://a.example/bus", "title": "Bus lines", "stage_id": 3},
				answer("Take bus 1."),
			)),
		}))
		assistants := dataOf(ofType(t, converted.Events, "assistant/message"))
		steps := []any{}
		for _, data := range assistants {
			steps = append(steps, data["step"])
		}
		expectJSON(t, steps, `[1,2,3]`)
		first := assistants[0]["message"].(obj)["content"].([]any)
		expectJSON(t, first[:2], `[{"type":"reasoning","text":"Read the link first."},{"type":"text","text":"[Bus lines](https://a.example/bus)"}]`)
		if len(first) != 3 || first[2].(obj)["type"] != "tool-call" || first[2].(obj)["name"] != "web_search" {
			t.Fatalf("first step = %v", first)
		}
		second := assistants[1]["message"].(obj)["content"].([]any)
		if len(second) != 1 || second[0].(obj)["name"] != "web_fetch" {
			t.Fatalf("second step = %v", second)
		}
		// A call-less step that is not last would put two assistant messages in a row.
		expectJSON(t, roles(history(t, converted.Events)), `["user","assistant","tool","assistant","tool","assistant"]`)
	})

	t.Run("replays a failed search as an error, skips an unfinished one, and defaults a missing status to finished", func(t *testing.T) {
		converted := mustConvert(t, conversationOf([]obj{
			msg(1, 0, "USER", frags(ask("q"))),
			msg(2, 1, "ASSISTANT", frags(
				obj{"type": "TOOL_SEARCH", "queries": []any{"worked"}, "results": []any{}, "status": "FINISHED"},
				obj{"type": "TOOL_SEARCH", "queries": []any{"broken"}, "results": []any{}, "status": "FAILED"},
				obj{"type": "TOOL_SEARCH", "queries": []any{"unfinished"}, "results": []any{}, "status": "WIP"},
				obj{"type": "TOOL_SEARCH", "queries": []any{"legacy"}, "results": []any{}},
				answer("a"),
			)),
		}))
		arguments := []any{}
		for _, data := range dataOf(ofType(t, converted.Events, "tool/call")) {
			arguments = append(arguments, data["arguments"])
		}
		expectJSON(t, arguments, `["{\"queries\":[\"worked\"]}","{\"queries\":[\"broken\"]}","{\"queries\":[\"legacy\"]}"]`)
		results := dataOf(ofType(t, converted.Events, "tool/result"))
		errorsSeen := []any{}
		for _, result := range results {
			errorsSeen = append(errorsSeen, result["message"].(obj)["isError"])
		}
		expectJSON(t, errorsSeen, `[false,true,false]`)
		if text := resultText(results[1]["message"].(obj)["content"]); text != "Error: the export records this search as failed." {
			t.Fatalf("failed text = %q", text)
		}
		if _, ok := results[1]["meta"]; ok {
			t.Fatal("a failed search has meta")
		}
		expectJSON(t, turnEnds(t, converted.Events), `[{"kind":"completed"}]`)
	})

	t.Run("replays nothing for notices the website shows outside the reply and writes read links as Markdown", func(t *testing.T) {
		converted := mustConvert(t, conversationOf([]obj{
			msg(1, 0, "USER", frags(ask("q"))),
			msg(2, 1, "ASSISTANT", frags(
				think("Read the links."),
				obj{"type": "PARTIAL_FILE_READ", "ratio": 58.7599211387782},
				obj{"type": "TIP", "content": "Expert reading links are unavailable.", "style": "INFO"},
				obj{"type": "TIP", "content": ""},
				obj{"type": "TOOL_FIND", "status": "FINISHED"},
				obj{"type": "TOOL_FIND", "status": "NO_RESULT", "pattern": "invoice", "stage_id": 1},
				obj{"type": "READ_LINK", "results": []any{
					obj{"url": "https://example.com/a", "title": "Page A", "signature": "secret"},
					obj{"url": "https://example.com/b", "title": nil},
					obj{"url": "  ", "title": "Titled"},
					obj{"url": nil, "title": nil},
				}},
				obj{"type": "READ_LINK", "results": []any{obj{"url": nil, "title": nil}}},
				obj{"type": "READ_LINK", "results": []any{}},
				obj{"type": "CONTENT_RISK", "content": "AI-generated", "style": "WARNING"},
				answer("done"),
			)),
		}))
		if contains(eventTypes(converted.Events), "tool/call") {
			t.Fatal("a notice replayed as a tool call")
		}
		// Each record keeps its own text block; one line per result named by url or title.
		expectJSON(t, history(t, converted.Events)[1]["content"], `[{"type":"reasoning","text":"Read the links."},
			{"type":"text","text":"[Page A](https://example.com/a)\n[https://example.com/b](https://example.com/b)\nTitled"},
			{"type":"text","text":"done"}]`)
		if regexp.MustCompile(`\[(?:partial read|tip|find in page|link):`).MatchString(eventsText(t, converted.Events)) {
			t.Fatal("a notice placeholder was written")
		}
	})

	t.Run("writes nothing for a reply holding only records the website shows outside the reply", func(t *testing.T) {
		converted := mustConvert(t, conversationOf([]obj{
			msg(1, 0, "USER", frags(ask("q"))),
			msg(2, 1, "ASSISTANT", frags(
				obj{"type": "PARTIAL_FILE_READ", "ratio": 100},
				obj{"type": "TIP", "content": "notice"},
				obj{"type": "TOOL_FIND", "status": "FINISHED", "pattern": "x"},
				obj{"type": "READ_LINK", "results": []any{obj{"url": "", "title": ""}}},
			)),
		}))
		if contains(eventTypes(converted.Events), "assistant/message") {
			t.Fatal("an assistant message was written")
		}
		expectJSON(t, turnEnds(t, converted.Events), `[{"kind":"error","error":{"code":"DEEPSEEK_EXPORT_EMPTY_REPLY","message":"The original reply has no importable content."}}]`)
	})

	t.Run("replays nothing for an image search or an opened page without an address", func(t *testing.T) {
		converted := mustConvert(t, conversationOf([]obj{
			msg(1, 0, "USER", frags(ask("What is this?"))),
			msg(2, 1, "ASSISTANT", frags(
				think("Search by image.", 1),
				obj{"type": "TOOL_IMAGE_SEARCH", "status": "FINISHED", "stage_id": 1, "results": []any{
					obj{"title": "Scarlet macaw", "source_page_url": "https://a.example/macaw", "snippet": "A large red parrot", "site_name": nil, "published_at": nil},
				}},
				think("Open the best page.", 2),
				obj{"type": "TOOL_OPEN", "status": "FINISHED", "url": "https://a.example/macaw", "title": "Scarlet macaw", "stage_id": 2},
				// The exporter writes one all-null open beside the real opens of a stage.
				obj{"type": "TOOL_OPEN", "status": "FINISHED", "url": nil, "title": nil, "snippet": nil, "site_name": nil, "published_at": nil, "stage_id": 2, "group_id": 1},
				obj{"type": "TOOL_OPEN", "status": "FAILED", "url": "", "title": nil, "stage_id": 2},
				obj{"type": "TOOL_IMAGE_SEARCH", "status": "FAILED", "results": []any{}, "stage_id": 3},
				obj{"type": "TOOL_IMAGE_SEARCH", "status": "WIP", "results": []any{}, "stage_id": 3},
				obj{"type": "TOOL_IMAGE_SEARCH", "status": "FINISHED", "results": []any{obj{"title": "legacy result"}}},
				answer("A scarlet macaw."),
			)),
		}))
		calls := [][]any{}
		for _, data := range dataOf(ofType(t, converted.Events, "tool/call")) {
			calls = append(calls, []any{data["step"], data["name"], data["arguments"]})
		}
		expectJSON(t, calls, `[[1,"web_fetch","{\"url\":\"https://a.example/macaw\"}"]]`)
		// The reasoning before the page open joins its step: the image search opened none of its own.
		projected := history(t, converted.Events)
		expectJSON(t, roles(projected), `["user","assistant","tool","assistant"]`)
		content := projected[1]["content"].([]any)
		expectJSON(t, content[:2], `[{"type":"reasoning","text":"Search by image."},{"type":"reasoning","text":"Open the best page."}]`)
		if len(content) != 3 || content[2].(obj)["type"] != "tool-call" || content[2].(obj)["name"] != "web_fetch" {
			t.Fatalf("content = %v", content)
		}
		expectJSON(t, projected[3]["content"], `[{"type":"text","text":"A scarlet macaw."}]`)
		expectJSON(t, turnEnds(t, converted.Events), `[{"kind":"completed"}]`)
	})

	t.Run("opens a fetch call without a title and searches without results", func(t *testing.T) {
		converted := mustConvert(t, conversationOf([]obj{
			msg(1, 0, "USER", frags(ask("q"))),
			msg(2, 1, "ASSISTANT", frags(
				obj{"type": "TOOL_SEARCH", "queries": []any{"nothing"}, "results": []any{}},
				obj{"type": "TOOL_OPEN", "status": "FINISHED", "url": "https://e.example/"},
			)),
		}))
		results := dataOf(ofType(t, converted.Events, "tool/result"))
		if text := resultText(results[0]["message"].(obj)["content"]); !strings.Contains(text, "No results found.") {
			t.Fatalf("search text = %q", text)
		}
		fetched := resultText(results[1]["message"].(obj)["content"])
		if !strings.Contains(fetched, "https://e.example/") || strings.Contains(fetched, "undefined") {
			t.Fatalf("fetch text = %q", fetched)
		}
		expectJSON(t, turnEnds(t, converted.Events), `[{"kind":"completed"}]`)
	})

	t.Run("keeps the question but excludes failed and templated replies from model history", func(t *testing.T) {
		converted := mustConvert(t, conversationOf([]obj{
			msg(1, 0, "USER", frags(ask("q1"))),
			msg(2, 1, "ASSISTANT", frags(answer("broken")), status("FAILED")),
			msg(3, 2, "USER", frags(ask("q2"))),
			msg(4, 3, "ASSISTANT", frags(think("partial"), answer("half")), status("INCOMPLETE")),
			msg(5, 4, "USER", frags(ask("q3"))),
			msg(6, 5, "ASSISTANT", frags(obj{"type": "TEMPLATE_RESPONSE", "content": "The server is busy. Please try again later."})),
			msg(7, 6, "USER", frags(ask("q4"))),
			msg(8, 7, "ASSISTANT", frags(obj{"type": "READ_LINK", "results": []any{obj{"signature": "secret"}}}, obj{"type": "CONTENT_RISK", "content": "AI-generated", "style": "WARNING"})),
			msg(9, 8, "USER", frags(ask("q5"))),
		}))
		if contains(eventTypes(converted.Events), "assistant/message") {
			t.Fatal("an excluded reply was written")
		}
		expectJSON(t, turnEnds(t, converted.Events), `[
			{"kind":"error","error":{"code":"DEEPSEEK_EXPORT_FAILED","message":"The original reply ended with status \"FAILED\" and is excluded from the model context."}},
			{"kind":"error","error":{"code":"DEEPSEEK_EXPORT_INCOMPLETE","message":"The original reply ended with status \"INCOMPLETE\" and is excluded from the model context."}},
			{"kind":"error","error":{"code":"DEEPSEEK_EXPORT_TEMPLATE_RESPONSE","message":"The server is busy. Please try again later."}},
			{"kind":"error","error":{"code":"DEEPSEEK_EXPORT_EMPTY_REPLY","message":"The original reply has no importable content."}},
			{"kind":"error","error":{"code":"DEEPSEEK_EXPORT_NO_REPLY","message":"The export contains no reply to this message."}}]`)
		expectJSON(t, history(t, converted.Events), `[
			{"role":"user","content":[{"type":"text","text":"q1"}]},{"role":"user","content":[{"type":"text","text":"q2"}]},
			{"role":"user","content":[{"type":"text","text":"q3"}]},{"role":"user","content":[{"type":"text","text":"q4"}]},
			{"role":"user","content":[{"type":"text","text":"q5"}]}]`)
	})

	t.Run("maps an unrecognized status to one fixed code and names it only in the message", func(t *testing.T) {
		converted := mustConvert(t, conversationOf([]obj{
			msg(1, 0, "USER", frags(ask("q"))),
			msg(2, 1, "ASSISTANT", frags(answer("a")), status("constructor")),
		}))
		expectJSON(t, turnEnds(t, converted.Events), `[{"kind":"error","error":{"code":"DEEPSEEK_EXPORT_UNFINISHED_REPLY",
			"message":"The original reply ended with status \"constructor\" and is excluded from the model context."}}]`)
	})

	t.Run("leaves out a question together with its reply withdrawn by content filtering", func(t *testing.T) {
		converted := mustConvert(t, conversationOf([]obj{
			msg(1, 0, "USER", frags(ask("withdrawn first"))),
			msg(2, 1, "ASSISTANT", frags(answer("withdrawn text")), status("CONTENT_FILTER")),
			msg(3, 2, "USER", frags(ask("q2"))),
			msg(4, 3, "ASSISTANT", frags(answer("a2"))),
			msg(5, 4, "USER", frags(ask("withdrawn later"))),
			msg(6, 5, "ASSISTANT", frags(answer("withdrawn again")), status("CONTENT_FILTER")),
			msg(7, 6, "USER", frags(ask("q4"))),
			msg(8, 7, "ASSISTANT", frags(answer("a4"))),
		}))
		if strings.Contains(eventsText(t, converted.Events), "withdrawn") {
			t.Fatal("a withdrawn question was written")
		}
		turns := []any{}
		for _, data := range dataOf(ofType(t, converted.Events, "turn/start")) {
			turns = append(turns, data["turn"])
		}
		expectJSON(t, turns, `[1,2]`)
		expectJSON(t, turnEnds(t, converted.Events), `[{"kind":"completed"},{"kind":"completed"}]`)
		if converted.CreatedAt != testBase+3000 {
			t.Fatalf("createdAt = %d", converted.CreatedAt)
		}
		texts := []string{}
		for _, item := range history(t, converted.Events) {
			texts = append(texts, resultText(item["content"]))
		}
		expectJSON(t, texts, `["q2","a2","q4","a4"]`)
		_, err := convertFixture(t, conversationOf([]obj{
			msg(1, 0, "USER", frags(ask("q"))),
			msg(2, 1, "ASSISTANT", frags(answer("a")), status("CONTENT_FILTER")),
		}), nil)
		var conversation *ExportConversationError
		if !errors.As(err, &conversation) || conversation.Message != "every question of the conversation was withdrawn by content filtering" {
			t.Fatalf("error = %#v", err)
		}
	})

	t.Run("writes synthetic file cards for files whose bytes are not stored and image blocks for saved images", func(t *testing.T) {
		fileList := []any{
			obj{"id": "img-1", "file_name": "chart.png", "file_size": 10, "token_usage": 5, "inserted_at": at(0), "export_path": "chat_sessions/c_files/img-1-chart.png", "is_image": true, "width": 2, "height": 2},
			obj{"id": "img-2", "file_name": "lost.png", "file_size": 12, "token_usage": 5, "inserted_at": at(0), "export_path": nil, "is_image": true, "width": 2, "height": 2},
			obj{"id": "doc-1", "file_name": "report.pdf", "file_size": 2048, "token_usage": 5, "inserted_at": at(0), "export_path": nil, "is_image": false, "width": nil, "height": nil},
		}
		files := obj{"type": "FILE", "files": fileList}
		file := conversationOf([]obj{msg(1, 0, "USER", frags(files, ask("Explain these"))), msg(2, 1, "ASSISTANT", frags(answer("ok")))})
		lost := syntheticFile("img-2", "lost.png", 12)
		report := syntheticFile("doc-1", "report.pdf", 2048)
		digest := sha256.Sum256([]byte("deepseek-chat-export:doc-1"))
		if report["attachmentId"] != "sha256:"+hex.EncodeToString(digest[:]) {
			t.Fatalf("report id = %v", report["attachmentId"])
		}
		// Without a stored image every file is a card; the ids are deterministic in the export file ids.
		expectJSON(t, history(t, mustConvert(t, file).Events)[0], string(mustJSON(t, obj{"role": "user", "content": []any{
			obj{"type": "file", "attachment": syntheticFile("img-1", "chart.png", 10)},
			obj{"type": "file", "attachment": lost},
			obj{"type": "file", "attachment": report},
			obj{"type": "text", "text": "Explain these"},
		}})))
		name := "chart.png"
		image := attachment.ImageAttachmentRef{
			AttachmentID: attachment.AttachmentID("sha256:" + strings.Repeat("a", 64)), MediaType: attachment.MediaPNG, Bytes: 10, Width: 2, Height: 2, Name: &name,
		}
		// A stored image replaces its card; a stored reference under a non-image id is ignored.
		expectJSON(t, history(t, mustConvert(t, file, map[string]attachment.ImageAttachmentRef{"img-1": image, "doc-1": image}).Events)[0],
			string(mustJSON(t, obj{"role": "user", "content": []any{
				obj{"type": "image", "attachment": image},
				obj{"type": "file", "attachment": lost},
				obj{"type": "file", "attachment": report},
				obj{"type": "text", "text": "Explain these"},
			}})))
		imageOnly := conversationOf([]obj{msg(1, 0, "USER", frags(obj{"type": "FILE", "files": []any{fileList[0]}}))})
		expectJSON(t, history(t, mustConvert(t, imageOnly, map[string]attachment.ImageAttachmentRef{"img-1": image}).Events)[0]["content"],
			string(mustJSON(t, []any{obj{"type": "image", "attachment": image}})))
		cardOnly := conversationOf([]obj{msg(1, 0, "USER", frags(obj{"type": "FILE", "files": []any{fileList[2]}}))})
		expectJSON(t, history(t, mustConvert(t, cardOnly).Events)[0]["content"], string(mustJSON(t, []any{obj{"type": "file", "attachment": report}})))
	})

	t.Run("names a synthetic file card by the sanitized leaf name and defaults a missing size to zero", func(t *testing.T) {
		fileEntry := func(id, name string, size ...int) obj {
			item := obj{"id": id, "file_name": name, "is_image": false, "export_path": nil}
			if len(size) > 0 {
				item["file_size"] = size[0]
			}
			return item
		}
		converted := mustConvert(t, conversationOf([]obj{msg(1, 0, "USER", frags(obj{"type": "FILE", "files": []any{
			fileEntry("old-1", "legacy.txt"), fileEntry("path-1", `C:\Users\me\Desktop\notes.md`, 7),
			fileEntry("ctl-1", "bad\u0000name.csv", 3), fileEntry("blank-1", " \u001f ", 1),
		}}))}))
		refs := []any{}
		for _, block := range history(t, converted.Events)[0]["content"].([]any) {
			if block.(obj)["type"] == "file" {
				refs = append(refs, block.(obj)["attachment"])
			}
		}
		expectJSON(t, refs, string(mustJSON(t, []any{
			syntheticFile("old-1", "legacy.txt", 0), syntheticFile("path-1", "notes.md", 7),
			syntheticFile("ctl-1", "badname.csv", 3), syntheticFile("blank-1", "file", 1),
		})))
	})

	t.Run("drops a reply without a preceding question and requires at least one question", func(t *testing.T) {
		converted := mustConvert(t, conversationOf([]obj{
			msg(1, 0, "ASSISTANT", frags(answer("greeting"))),
			msg(2, 1, "USER", frags(ask("q"))),
			msg(3, 2, "ASSISTANT", frags(answer("a"))),
		}))
		contents := []any{}
		for _, item := range history(t, converted.Events) {
			contents = append(contents, item["content"])
		}
		expectJSON(t, contents, `[[{"type":"text","text":"q"}],[{"type":"text","text":"a"}]]`)
		_, err := convertFixture(t, conversationOf([]obj{msg(1, 0, "ASSISTANT", frags(answer("alone")))}), nil)
		var conversation *ExportConversationError
		if !errors.As(err, &conversation) || conversation.Message != "conversation has no user message" {
			t.Fatalf("error = %#v", err)
		}
	})

	t.Run("rejects a malformed mapped fragment and an invalid message time", func(t *testing.T) {
		_, err := convertFixture(t, conversationOf([]obj{msg(1, 0, "USER", frags(obj{"type": "REQUEST", "content": 42}))}), nil)
		expectErrorText(t, err, "message 1 fragment 0 (REQUEST) is malformed")
		_, err = convertFixture(t, conversationOf([]obj{with(msg(1, 0, "USER", frags(ask("q"))), "inserted_at", "never")}), nil)
		expectErrorText(t, err, "message 1 has an invalid inserted_at")
	})
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}
