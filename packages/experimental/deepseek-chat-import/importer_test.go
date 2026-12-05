// Port of DSH packages/experimental/deepseek-chat-import/tests/importer.host.spec.ts.

package deepseekchatimport

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/core/session"
)

var testLimits = ImportLimits{MaxSessions: 1000, MaxEntryBytes: 64 * 1024, MaxTitleBytes: 80}

// chat is a two-message conversation whose reply, the newest leaf, is
// stamped leafAt ms after BASE.
func chat(id string, leafAt int64, options ...any) obj {
	var title any = "title " + id
	reply := "FINISHED"
	if len(options) > 0 {
		title = options[0]
	}
	if len(options) > 1 {
		reply = options[1].(string)
	}
	return obj{
		"id": id, "title": title, "inserted_at": at(0),
		"messages": []obj{
			{"id": 1, "parent_id": nil, "role": "USER", "status": "FINISHED", "inserted_at": at(leafAt - 10), "fragments": []obj{{"type": "REQUEST", "content": "question " + id}}},
			{"id": 2, "parent_id": 1, "role": "ASSISTANT", "status": reply, "inserted_at": at(leafAt), "fragments": []obj{{"type": "RESPONSE", "content": "answer " + id}}},
		},
	}
}

// indexRow is one `chat_session_index.json` row; the import selects by
// `updated_at`, then `inserted_at`, then id.
func indexRow(id string, updatedAt int64, insertedAt ...int64) obj {
	inserted := updatedAt
	if len(insertedAt) > 0 {
		inserted = insertedAt[0]
	}
	return obj{"id": id, "title": "title " + id, "pinned": false, "inserted_at": at(inserted), "updated_at": at(updatedAt), "message_count": 2}
}

// leafTime is the update time of one fixture conversation: the inserted_at
// of its last message.
func leafTime(t *testing.T, file obj) int64 {
	t.Helper()
	messages := file["messages"].([]obj)
	stamp := file["inserted_at"].(string)
	if len(messages) > 0 {
		stamp = messages[len(messages)-1]["inserted_at"].(string)
	}
	parsed, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil {
		t.Fatal(err)
	}
	return parsed.UnixMilli() - testBase
}

func jsonText(t *testing.T, value any) string { return string(mustJSON(t, value)) }

// entries is an ordered fflate `Zippable`: set replaces a member in place or
// appends it, like an object literal spread.
type entries []zipEntry

func (e entries) set(name string, data any) entries {
	var item zipEntry
	switch value := data.(type) {
	case string:
		item = textEntry(name, value)
	case []byte:
		item = entry(name, value)
	}
	out := append(entries{}, e...)
	if index := entryIndex(out, name); index >= 0 {
		out[index] = item
		return out
	}
	return append(out, item)
}

type exportOptions struct {
	index []obj
	extra entries
}

func exportEntries(t *testing.T, conversations []obj, options ...exportOptions) entries {
	t.Helper()
	option := exportOptions{}
	if len(options) > 0 {
		option = options[0]
	}
	index := option.index
	if index == nil {
		index = []obj{}
		for _, file := range conversations {
			index = append(index, indexRow(file["id"].(string), leafTime(t, file)))
		}
	}
	out := entries{}.set("manifest.json", `{"export_format_version":3}`).set("chat_session_index.json", jsonText(t, index))
	for _, file := range conversations {
		out = out.set("chat_sessions/"+file["id"].(string)+".json", jsonText(t, file))
	}
	for _, item := range option.extra {
		out = out.set(item.name, item.data)
	}
	return out
}

func zipOf(t *testing.T, items entries) []byte { return zipSync(t, items...) }

type storedSession struct {
	header  session.SessionHeader
	events  []session.SessionEvent
	flushed bool
	closed  bool
}

type fakeWriter struct {
	record *storedSession
	append func([]session.SessionEvent) error
	close  func()
}

func (w *fakeWriter) Append(_ context.Context, events []session.SessionEvent) error {
	if w.append != nil {
		return w.append(events)
	}
	w.record.events = append(w.record.events, events...)
	return nil
}

func (w *fakeWriter) Flush(context.Context) error {
	if w.record != nil {
		w.record.flushed = true
	}
	return nil
}

func (w *fakeWriter) Close() error {
	if w.close != nil {
		w.close()
	}
	if w.record != nil {
		w.record.closed = true
	}
	return nil
}

type persistenceFunc func(ctx context.Context, header session.SessionHeader) (SessionWriter, error)

func (f persistenceFunc) Create(ctx context.Context, header session.SessionHeader) (SessionWriter, error) {
	return f(ctx, header)
}

type importHarness struct {
	t         *testing.T
	deps      DeepseekChatImportDependencies
	root      string
	stored    []*storedSession
	attached  []string
	snapshots []string
	warnings  []string
	progress  [][2]int
}

func newHarness(t *testing.T, overrides ...func(*importHarness)) *importHarness {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := &importHarness{t: t, root: root, stored: []*storedSession{}, attached: []string{}, snapshots: []string{}, warnings: []string{}}
	next := 0
	h.deps = DeepseekChatImportDependencies{
		Persistence: persistenceFunc(func(_ context.Context, header session.SessionHeader) (SessionWriter, error) {
			record := &storedSession{header: header}
			h.stored = append(h.stored, record)
			return &fakeWriter{record: record}, nil
		}),
		ProjectionCache: func(header session.SessionHeader, _ []session.SessionEvent) error {
			h.snapshots = append(h.snapshots, string(header.ID))
			return nil
		},
		WorkspaceRegistered: func(string) bool { return true },
		CreateID: func() string {
			next++
			return fmt.Sprintf("id-%d", next)
		},
		Warn: func(message string) { h.warnings = append(h.warnings, message) },
	}
	for _, override := range overrides {
		override(h)
	}
	return h
}

func (h *importHarness) workspace() DeepseekChatImportWorkspace {
	return DeepseekChatImportWorkspace{ID: "workspace-1", Path: h.root, AttachSession: func(id session.SessionID) error {
		h.attached = append(h.attached, string(id))
		return nil
	}}
}

type runOptions struct {
	limits    func(*ImportLimits)
	ctx       context.Context
	workspace *DeepseekChatImportWorkspace
}

func (h *importHarness) run(archive []byte, options ...runOptions) (*DeepseekChatImportResult, error) {
	option := runOptions{}
	if len(options) > 0 {
		option = options[0]
	}
	limits := testLimits
	if option.limits != nil {
		option.limits(&limits)
	}
	ctx := option.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	target := h.workspace()
	if option.workspace != nil {
		target = *option.workspace
	}
	return ImportDeepseekChatExport(ctx, h.deps, DeepseekChatImportRequest{
		Archive: archive, Workspace: target, Limits: limits,
		OnProgress: func(done, total int) { h.progress = append(h.progress, [2]int{done, total}) },
	})
}

func (h *importHarness) mustRun(archive []byte, options ...runOptions) *DeepseekChatImportResult {
	h.t.Helper()
	result, err := h.run(archive, options...)
	if err != nil {
		h.t.Fatalf("import: %v", err)
	}
	return result
}

func maxSessions(count int) func(*ImportLimits) {
	return func(limits *ImportLimits) { limits.MaxSessions = count }
}

func (h *importHarness) titles() []any {
	out := []any{}
	for _, record := range h.stored {
		var title any
		for _, event := range eventObjects(h.t, record.events) {
			if event["type"] == "session/title" {
				title = event["data"].(obj)["title"]
			}
		}
		out = append(out, title)
	}
	return out
}

func (h *importHarness) ids() []string {
	out := []string{}
	for _, record := range h.stored {
		out = append(out, string(record.header.ID))
	}
	return out
}

func expectSkipped(t *testing.T, result *DeepseekChatImportResult, want string) {
	t.Helper()
	expectJSON(t, result.Skipped, want)
}

func expectWarningsFromSkipped(t *testing.T, h *importHarness, result *DeepseekChatImportResult) {
	t.Helper()
	want := []string{}
	for _, item := range result.Skipped {
		want = append(want, fmt.Sprintf("deepseek-chat-import: conversation %s was not imported: %s", item.ConversationID, item.Reason))
	}
	if !reflect.DeepEqual(h.warnings, want) {
		t.Fatalf("warnings = %q, want %q", h.warnings, want)
	}
}

func expectReason(t *testing.T, err error, reason string, message ...string) {
	t.Helper()
	var source *ExportSourceError
	if !errors.As(err, &source) || source.Reason != reason || (len(message) > 0 && source.Message != message[0]) {
		t.Fatalf("error = %#v, want reason %s %v", err, reason, message)
	}
}

func abortedContext(cause error) context.Context {
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(cause)
	return ctx
}

func TestImportDeepseekChatExport(t *testing.T) {
	t.Run("imports the conversations the index selects in update order and reports progress", func(t *testing.T) {
		h := newHarness(t)
		result := h.mustRun(zipOf(t, exportEntries(t, []obj{
			chat("oldest", 1_000), chat("newest", 9_000), chat("middle", 5_000), chat("tie-b", 3_000), chat("tie-a", 3_000),
		})), runOptions{limits: maxSessions(4)})
		// The index orders by updated_at; equal times fall back to inserted_at and then to id.
		// The pass writes in archive order: newest, middle, tie-b, tie-a.
		expectJSON(t, h.titles(), `["title newest","title middle","title tie-b","title tie-a"]`)
		ids := h.ids()
		// sessionIds reports the imported Sessions newest first, whatever the write order was.
		expectJSON(t, result, jsonText(t, obj{
			"workspaceId": "workspace-1", "workspacePath": h.root,
			"sessionIds": []string{ids[0], ids[1], ids[3], ids[2]}, "conversationCount": 5, "omittedByLimit": 1, "skipped": []any{},
		}))
		if !reflect.DeepEqual(h.progress, [][2]int{{0, 4}, {1, 4}, {2, 4}, {3, 4}, {4, 4}}) {
			t.Fatalf("progress = %v", h.progress)
		}
		if !reflect.DeepEqual(h.attached, ids) || !reflect.DeepEqual(h.snapshots, ids) || len(h.warnings) != 0 {
			t.Fatalf("attached %v snapshots %v warnings %v", h.attached, h.snapshots, h.warnings)
		}
		for _, record := range h.stored {
			want := session.SessionHeader{Version: session.SessionFormatVersion, ID: record.header.ID, CreatedAt: record.events[0].Time, Cwd: h.root, IsSeeded: false}
			if !reflect.DeepEqual(record.header, want) {
				t.Fatalf("header = %+v", record.header)
			}
			if !record.flushed || !record.closed {
				t.Fatalf("record flushed %v closed %v", record.flushed, record.closed)
			}
			if contains(eventTypes(record.events), "session/end-seed") {
				t.Fatal("an end-seed marker was written")
			}
		}
		if h.stored[0].header.CreatedAt != testBase+8_990 {
			t.Fatalf("createdAt = %d", h.stored[0].header.CreatedAt)
		}
	})

	t.Run("orders index rows by update time, then insertion time, then id", func(t *testing.T) {
		h := newHarness(t)
		result := h.mustRun(zipOf(t, exportEntries(t, []obj{chat("a", 1), chat("b", 2), chat("c", 3), chat("d", 4)}, exportOptions{
			index: []obj{indexRow("a", 5_000, 1_000), indexRow("b", 5_000, 3_000), indexRow("c", 5_000, 3_000), indexRow("d", 5_000, 3_000)},
		})), runOptions{limits: maxSessions(2)})
		expectJSON(t, h.titles(), `["title b","title c"]`)
		if result.ConversationCount != 4 || result.OmittedByLimit != 2 {
			t.Fatalf("result = %+v", result)
		}
	})

	t.Run("imports a conversation the index selects without parsing the ones it does not", func(t *testing.T) {
		h := newHarness(t)
		result := h.mustRun(zipOf(t, exportEntries(t, []obj{chat("chosen", 2_000)}, exportOptions{
			extra: entries{}.set("chat_sessions/other.json", "{not json"),
		})))
		expectJSON(t, h.titles(), `["title chosen"]`)
		if len(h.warnings) != 0 || result.ConversationCount != 1 || result.OmittedByLimit != 0 || len(result.Skipped) != 0 {
			t.Fatalf("result = %+v warnings %v", result, h.warnings)
		}
	})

	t.Run("imports a 2026-11-12 archive by its current message, stages, and notice records", func(t *testing.T) {
		file := obj{
			"id": "new-format", "title": "New format", "current_message_id": 4, "inserted_at": at(0),
			"messages": []obj{
				{"id": 1, "parent_id": nil, "role": "USER", "status": "FINISHED", "inserted_at": at(10), "fragments": []obj{{"type": "REQUEST", "content": "question"}}},
				{"id": 2, "parent_id": 1, "role": "ASSISTANT", "status": "FINISHED", "inserted_at": at(12), "fragments": []obj{
					{"type": "THINK", "content": "Search first.", "elapsed_secs": 1},
					{"type": "TOOL_SEARCH", "queries": []any{"bus"}, "status": "FINISHED", "stage_id": 1,
						"results": []any{obj{"url": "https://a.example/", "title": "A", "snippet": "s", "published_at": nil, "site_name": "A"}}},
					{"type": "TOOL_SEARCH", "queries": []any{"broken"}, "results": []any{}, "status": "FAILED", "stage_id": 2},
					{"type": "TOOL_SEARCH", "queries": []any{"unfinished"}, "results": []any{}, "status": "WIP", "stage_id": 3},
					{"type": "TOOL_OPEN", "status": "FINISHED", "url": nil, "title": nil, "snippet": nil, "site_name": nil, "published_at": nil, "stage_id": 2, "group_id": 1},
					{"type": "READ_LINK", "results": []any{obj{"url": "https://example.com/link", "title": "Linked page", "signature": "secret"}}},
				}},
				{"id": 3, "parent_id": 2, "role": "USER", "status": "FINISHED", "inserted_at": at(20), "fragments": []obj{{"type": "REQUEST", "content": "second question"}}},
				{"id": 4, "parent_id": 3, "role": "ASSISTANT", "status": "FINISHED", "inserted_at": at(22), "fragments": []obj{
					{"type": "TIP", "content": "Expert reading links are unavailable.", "style": "INFO"},
					{"type": "TOOL_IMAGE_SEARCH", "status": "FINISHED", "stage_id": 1,
						"results": []any{obj{"title": "one", "source_page_url": "https://x.example/", "snippet": "s", "site_name": nil, "published_at": nil}}},
					{"type": "PARTIAL_FILE_READ", "ratio": 58.7599211387782},
					{"type": "TOOL_FIND", "status": "NO_RESULT", "pattern": "invoice", "stage_id": 2},
					{"type": "RESPONSE", "content": "second answer"},
				}},
				{"id": 5, "parent_id": 2, "role": "USER", "status": "FINISHED", "inserted_at": at(30), "fragments": []obj{{"type": "REQUEST", "content": "abandoned question"}}},
				{"id": 6, "parent_id": 5, "role": "ASSISTANT", "status": "FINISHED", "inserted_at": at(32), "fragments": []obj{{"type": "RESPONSE", "content": "abandoned answer"}}},
			},
		}
		h := newHarness(t)
		result := h.mustRun(zipOf(t, exportEntries(t, []obj{file}, exportOptions{index: []obj{indexRow("new-format", 22)}})))
		if len(h.stored) != 1 || len(h.warnings) != 0 || len(result.Skipped) != 0 || result.ConversationCount != 1 || result.OmittedByLimit != 0 ||
			!reflect.DeepEqual(result.SessionIDs, []string{string(h.stored[0].header.ID)}) {
			t.Fatalf("result = %+v warnings %v", result, h.warnings)
		}
		events := h.stored[0].events
		expectJSON(t, eventTypes(events), `["turn/start","step/start","system/message","user/message",
			"assistant/message","tool/call","tool/result","step/end",
			"step/start","assistant/message","tool/call","tool/result","step/end",
			"step/start","assistant/message","step/end","turn/end","session/title",
			"turn/start","step/start","user/message",
			"assistant/message","step/end","turn/end"]`)
		steps, summary := []any{}, [][]string{}
		for _, data := range dataOf(ofType(t, events, "assistant/message")) {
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
		expectJSON(t, steps, `[1,2,3,1]`)
		expectJSON(t, summary, `[["reasoning","web_search {\"queries\":[\"bus\"]}"],["web_search {\"queries\":[\"broken\"]}"],["[Linked page](https://example.com/link)"],["second answer"]]`)
		calls := [][]any{}
		for _, data := range dataOf(ofType(t, events, "tool/call")) {
			calls = append(calls, []any{data["step"], data["arguments"]})
		}
		expectJSON(t, calls, `[[1,"{\"queries\":[\"bus\"]}"],[2,"{\"queries\":[\"broken\"]}"]]`)
		results := dataOf(ofType(t, events, "tool/result"))
		expectJSON(t, []any{results[0]["message"].(obj)["isError"], results[1]["message"].(obj)["isError"]}, `[false,true]`)
		expectJSON(t, results[1]["message"].(obj)["content"], `[{"type":"text","text":"Error: the export records this search as failed."}]`)
		asked := []string{}
		for _, data := range dataOf(ofType(t, events, "user/message")) {
			for _, block := range data["content"].([]any) {
				if block.(obj)["type"] == "text" {
					asked = append(asked, block.(obj)["text"].(string))
				}
			}
		}
		expectJSON(t, asked, `["question","second question"]`)
	})

	t.Run("pulls the next older indexed conversation when a chosen conversation fails conversion", func(t *testing.T) {
		h := newHarness(t)
		result := h.mustRun(zipOf(t, exportEntries(t, []obj{
			chat("newest", 9_000, "Withdrawn", "CONTENT_FILTER"), chat("middle", 8_000), chat("older", 7_000),
		})), runOptions{limits: maxSessions(2)})
		expectJSON(t, h.titles(), `["title middle","title older"]`)
		expectSkipped(t, result, `[{"conversationId":"newest","title":"Withdrawn","reason":"every question of the conversation was withdrawn by content filtering"}]`)
		if result.ConversationCount != 3 || result.OmittedByLimit != 0 || !reflect.DeepEqual(result.SessionIDs, h.ids()) {
			t.Fatalf("result = %+v", result)
		}
		expectWarningsFromSkipped(t, h, result)
	})

	t.Run("reports chosen conversations the archive does not carry and replaces them", func(t *testing.T) {
		h := newHarness(t)
		result := h.mustRun(zipOf(t, exportEntries(t, nil, exportOptions{
			index: []obj{indexRow("missing-newest", 9_000), indexRow("missing-older", 8_000)},
		})), runOptions{limits: maxSessions(1)})
		if len(h.stored) != 0 {
			t.Fatalf("stored %d", len(h.stored))
		}
		expectJSON(t, result, jsonText(t, obj{
			"workspaceId": "workspace-1", "workspacePath": h.root, "sessionIds": []any{}, "conversationCount": 2, "omittedByLimit": 0,
			"skipped": []obj{
				{"conversationId": "missing-newest", "title": nil, "reason": "the export has no file for this conversation"},
				{"conversationId": "missing-older", "title": nil, "reason": "chat_sessions/missing-older.json is not in the export"},
			},
		}))
		expectWarningsFromSkipped(t, h, result)
	})

	t.Run("reports an oversized chosen conversation and pulls the next older one, ignoring the entries it did not choose", func(t *testing.T) {
		h := newHarness(t)
		result := h.mustRun(zipOf(t, exportEntries(t, []obj{chat("older", 8_000)}, exportOptions{
			index: []obj{indexRow("bomb", 9_000), indexRow("older", 8_000), indexRow("ignored-bomb", 7_000)},
			extra: entries{}.set("chat_sessions/bomb.json", make([]byte, testLimits.MaxEntryBytes+1)).
				set("chat_sessions/ignored-bomb.json", make([]byte, testLimits.MaxEntryBytes+1)),
		})), runOptions{limits: maxSessions(1)})
		expectJSON(t, h.titles(), `["title older"]`)
		expectSkipped(t, result, jsonText(t, []obj{{"conversationId": "bomb", "title": nil,
			"reason": fmt.Sprintf("chat_sessions/bomb.json declares %d uncompressed bytes, more than the %d-byte entry limit", testLimits.MaxEntryBytes+1, testLimits.MaxEntryBytes)}}))
		if result.ConversationCount != 3 || result.OmittedByLimit != 1 {
			t.Fatalf("result = %+v", result)
		}
	})

	t.Run("does not import a conversation twice when the index repeats a row", func(t *testing.T) {
		h := newHarness(t)
		result := h.mustRun(zipOf(t, exportEntries(t, []obj{chat("once", 1_000)}, exportOptions{index: []obj{indexRow("once", 1_000), indexRow("once", 900)}})))
		expectJSON(t, h.titles(), `["title once"]`)
		if result.ConversationCount != 1 || result.OmittedByLimit != 0 || len(result.Skipped) != 0 {
			t.Fatalf("result = %+v", result)
		}
	})

	t.Run("reports a Session that was stored but not added to the workspace and continues", func(t *testing.T) {
		h := newHarness(t)
		target := h.workspace()
		calls := 0
		attach := target.AttachSession
		target.AttachSession = func(id session.SessionID) error {
			calls++
			if calls == 1 {
				return errors.New("ledger write failed")
			}
			return attach(id)
		}
		result := h.mustRun(zipOf(t, exportEntries(t, []obj{chat("first", 1_000), chat("second", 2_000)})), runOptions{workspace: &target})
		expectSkipped(t, result, jsonText(t, []obj{{"conversationId": "first", "title": "title first",
			"reason": fmt.Sprintf("stored as Session %s but not added to the workspace: ledger write failed", h.stored[0].header.ID)}}))
		if !reflect.DeepEqual(result.SessionIDs, []string{string(h.stored[1].header.ID)}) {
			t.Fatalf("sessionIds = %v", result.SessionIDs)
		}
	})

	t.Run("stops with workspace-not-found when the workspace is removed during the import", func(t *testing.T) {
		registered := true
		removed := newHarness(t, func(h *importHarness) { h.deps.WorkspaceRegistered = func(string) bool { return registered } })
		archive := zipOf(t, exportEntries(t, []obj{chat("first", 1_000), chat("second", 2_000)}))
		target := removed.workspace()
		attach := target.AttachSession
		target.AttachSession = func(id session.SessionID) error {
			registered = false
			return attach(id)
		}
		_, err := removed.run(archive, runOptions{workspace: &target})
		expectReason(t, err, ReasonWorkspaceNotFound, "workspace workspace-1 was removed during the import")
		if len(removed.stored) != 1 {
			t.Fatalf("stored %d", len(removed.stored))
		}
		gone := newHarness(t)
		deleted := gone.workspace()
		deleted.Path = filepath.Join(gone.root, "deleted")
		_, err = gone.run(archive, runOptions{workspace: &deleted})
		expectReason(t, err, ReasonWorkspaceNotFound)
		if len(gone.stored) != 0 {
			t.Fatalf("stored %d", len(gone.stored))
		}
	})

	t.Run("continues after a storage failure and closes the handle", func(t *testing.T) {
		closes := 0
		h := newHarness(t, func(h *importHarness) {
			h.deps.Persistence = persistenceFunc(func(context.Context, session.SessionHeader) (SessionWriter, error) {
				return &fakeWriter{append: func([]session.SessionEvent) error { return errors.New("append failed") }, close: func() { closes++ }}, nil
			})
			h.deps.Warn = func(string) {}
		})
		result := h.mustRun(zipOf(t, exportEntries(t, []obj{chat("only", 1_000)})))
		if len(result.SessionIDs) != 0 {
			t.Fatalf("sessionIds = %v", result.SessionIDs)
		}
		expectSkipped(t, result, `[{"conversationId":"only","title":"title only","reason":"append failed"}]`)
		if closes != 1 {
			t.Fatalf("close called %d times", closes)
		}
	})

	t.Run("writes without a projection cache and normalizes titles", func(t *testing.T) {
		h := newHarness(t, func(h *importHarness) { h.deps.ProjectionCache = nil })
		h.mustRun(zipOf(t, exportEntries(t, []obj{chat("untitled", 1_000, nil), chat("long", 2_000, "Line one\nline two "+strings.Repeat("x", 100))})),
			runOptions{limits: func(limits *ImportLimits) { limits.MaxTitleBytes = 20 }})
		expectJSON(t, h.titles(), `[null,"Line one line two xx"]`)
	})

	t.Run("rejects archives it cannot import before writing anything", func(t *testing.T) {
		h := newHarness(t)
		base := exportEntries(t, []obj{chat("a", 1)})
		run := func(archive []byte, options ...runOptions) error {
			_, err := h.run(archive, options...)
			return err
		}
		expectReason(t, run(zipOf(t, entries{}.set("chat_sessions/a.json", jsonText(t, chat("a", 1))))), ReasonMissingManifest)
		expectReason(t, run(zipOf(t, base.set("chat_session_index.json", "[]")), runOptions{limits: maxSessions(1)}),
			ReasonNoConversations, "the export contains no importable conversation")
		expectReason(t, run(zipOf(t, base.set("chat_session_index.json", "not json"))), ReasonMissingIndex)
		expectReason(t, run(zipOf(t, base.set("chat_session_index.json", jsonText(t, []obj{{"id": "a", "inserted_at": "soon", "updated_at": "soon"}})))), ReasonMissingIndex)
		expectReason(t, run(zipOf(t, base.set("chat_session_index.json", make([]byte, testLimits.MaxEntryBytes+1)))), ReasonTooLarge)
		expectReason(t, run(damagedZip(t, base.set("chat_session_index.json", ""), "chat_session_index.json")),
			ReasonMissingIndex, "chat_session_index.json cannot be decompressed")
		expectReason(t, run(zipOf(t, base.set("manifest.json", `{"export_format_version":2}`))), ReasonUnsupportedVersion)
		expectReason(t, run(zipOf(t, base.set("manifest.json", "not json"))), ReasonUnsupportedVersion)
		expectReason(t, run(zipOf(t, base.set("manifest.json", make([]byte, testLimits.MaxEntryBytes+1)))), ReasonTooLarge)
		expectReason(t, run(damagedZip(t, base.set("manifest.json", ""), "manifest.json")), ReasonUnreadableArchive, "manifest.json cannot be decompressed")
		expectReason(t, run([]byte("not a zip")), ReasonUnreadableArchive)
		if len(h.stored) != 0 {
			t.Fatalf("stored %d", len(h.stored))
		}
	})

	t.Run("stops at cancellation and keeps the Sessions already written", func(t *testing.T) {
		h := newHarness(t)
		archive := zipOf(t, exportEntries(t, []obj{chat("first", 1_000), chat("second", 2_000)}))
		ctx, cancel := context.WithCancelCause(context.Background())
		target := h.workspace()
		attach := target.AttachSession
		target.AttachSession = func(id session.SessionID) error {
			cancel(errors.New("closed"))
			return attach(id)
		}
		if _, err := h.run(archive, runOptions{ctx: ctx, workspace: &target}); err == nil || err.Error() != "closed" {
			t.Fatalf("error = %v", err)
		}
		if len(h.stored) != 1 {
			t.Fatalf("stored %d", len(h.stored))
		}
		restart, abortRestart := context.WithCancelCause(context.Background())
		failing := newHarness(t, func(h *importHarness) {
			h.deps.Persistence = persistenceFunc(func(context.Context, session.SessionHeader) (SessionWriter, error) {
				abortRestart(errors.New("aborted write"))
				return nil, errors.New("write failed")
			})
		})
		if _, err := failing.run(archive, runOptions{ctx: restart}); err == nil || err.Error() != "aborted write" {
			t.Fatalf("error = %v", err)
		}
		if len(failing.attached) != 0 {
			t.Fatalf("attached %v", failing.attached)
		}
		if _, err := h.run(archive, runOptions{ctx: abortedContext(errors.New("before start"))}); err == nil || err.Error() != "before start" {
			t.Fatalf("error = %v", err)
		}
		listing, abortListing := context.WithCancelCause(context.Background())
		reading := newHarness(t, func(h *importHarness) { h.deps.Warn = func(string) { abortListing(errors.New("during the pass")) } })
		_, err := reading.run(zipOf(t, exportEntries(t, nil, exportOptions{
			index: []obj{indexRow("broken", 1)}, extra: entries{}.set("chat_sessions/broken.json", "{"),
		})), runOptions{ctx: listing})
		if err == nil || err.Error() != "during the pass" {
			t.Fatalf("error = %v", err)
		}
	})

	t.Run("reports a replacement conversation that also fails conversion", func(t *testing.T) {
		h := newHarness(t)
		result := h.mustRun(zipOf(t, exportEntries(t, []obj{
			chat("newest", 9_000, "Withdrawn", "CONTENT_FILTER"),
			chat("middle", 8_000, "Withdrawn too", "CONTENT_FILTER"),
			chat("older", 7_000),
		})), runOptions{limits: maxSessions(1)})
		expectJSON(t, h.titles(), `["title older"]`)
		ids := []string{}
		for _, item := range result.Skipped {
			ids = append(ids, item.ConversationID)
		}
		if !reflect.DeepEqual(ids, []string{"newest", "middle"}) || result.ConversationCount != 3 || result.OmittedByLimit != 0 {
			t.Fatalf("result = %+v", result)
		}
	})

	t.Run("reports a chosen conversation file with an unknown shape", func(t *testing.T) {
		h := newHarness(t)
		result := h.mustRun(zipOf(t, exportEntries(t, nil, exportOptions{
			index: []obj{indexRow("wrong-shape", 1_000)},
			extra: entries{}.set("chat_sessions/wrong-shape.json", `{"id":"wrong-shape"}`),
		})))
		if len(h.stored) != 0 || len(result.Skipped) != 1 || result.Skipped[0].ConversationID != "wrong-shape" || result.Skipped[0].Title != nil {
			t.Fatalf("result = %+v", result)
		}
		if !regexp.MustCompile(`^invalid conversation file: .+; .+`).MatchString(result.Skipped[0].Reason) {
			t.Fatalf("reason = %q", result.Skipped[0].Reason)
		}
	})

	t.Run("reports a non-Error storage rejection", func(t *testing.T) {
		// Go has no non-Error rejection; the reason is the error text either way.
		h := newHarness(t, func(h *importHarness) {
			h.deps.Persistence = persistenceFunc(func(context.Context, session.SessionHeader) (SessionWriter, error) { return nil, errors.New("quota") })
			h.deps.Warn = func(string) {}
		})
		result := h.mustRun(zipOf(t, exportEntries(t, []obj{chat("only", 1_000)})))
		expectSkipped(t, result, `[{"conversationId":"only","title":"title only","reason":"quota"}]`)
	})
}

type fileSpec struct {
	id, name string
	path     any
	notImage bool
}

func withFiles(id string, files []fileSpec) obj {
	file := chat(id, 1_000)
	list := []any{}
	for _, item := range files {
		list = append(list, obj{"id": item.id, "file_name": item.name, "file_size": 3, "token_usage": 1, "inserted_at": at(0),
			"export_path": item.path, "is_image": !item.notImage, "width": 1, "height": 1})
	}
	messages := file["messages"].([]obj)
	messages[0] = with(messages[0], "fragments", []obj{{"type": "FILE", "files": list}, {"type": "REQUEST", "content": "Explain"}})
	return file
}

func userContent(t *testing.T, record *storedSession) any {
	t.Helper()
	for _, event := range eventObjects(t, record.events) {
		if event["type"] == "user/message" {
			return event["data"].(obj)["content"]
		}
	}
	return nil
}

// uuid is a UUID file id, which the export puts before the file name in an
// image entry.
func uuid(value int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", value) }

func ref(name string) attachment.ImageAttachmentRef {
	label := name
	return attachment.ImageAttachmentRef{
		AttachmentID: attachment.AttachmentID("sha256:" + name + strings.Repeat("0", max(0, 64-len(name)))),
		MediaType:    attachment.MediaPNG, Bytes: 3, Width: 1, Height: 1, Name: &label,
	}
}

func card(id, name string) obj {
	digest := sha256.Sum256([]byte("deepseek-chat-export:" + id))
	return obj{"type": "file", "attachment": obj{"attachmentId": "sha256:" + hex.EncodeToString(digest[:]), "name": name, "bytes": 3}}
}

func imageBlock(name string) obj { return obj{"type": "image", "attachment": ref(name)} }

func explain() obj { return obj{"type": "text", "text": "Explain"} }

type savedImage struct {
	name      string
	mediaType string
	data      []byte
}

type fakeImageStore struct {
	calls []savedImage
	save  func(attachment.SaveImageAttachment) (attachment.ImageAttachmentRef, error)
}

func (s *fakeImageStore) SaveImage(input attachment.SaveImageAttachment) (attachment.ImageAttachmentRef, error) {
	name := "unnamed"
	if input.Name != nil {
		name = *input.Name
	}
	s.calls = append(s.calls, savedImage{name: name, mediaType: string(input.MediaType), data: append([]byte{}, input.Data...)})
	if s.save != nil {
		return s.save(input)
	}
	return ref(name), nil
}

func (s *fakeImageStore) names() []string {
	out := []string{}
	for _, call := range s.calls {
		out = append(out, call.name)
	}
	return out
}

func withImages(store *fakeImageStore) func(*importHarness) {
	return func(h *importHarness) { h.deps.Attachments = store }
}

func expectWarnings(t *testing.T, h *importHarness, want ...string) {
	t.Helper()
	if want == nil {
		want = []string{}
	}
	if !reflect.DeepEqual(h.warnings, want) {
		t.Fatalf("warnings = %q\nwant %q", h.warnings, want)
	}
}

func TestImageAttachments(t *testing.T) {
	bombMessage := func(path string) string {
		return fmt.Sprintf("%s declares %d uncompressed bytes, more than the %d-byte entry limit", path, testLimits.MaxEntryBytes+1, testLimits.MaxEntryBytes)
	}

	t.Run("reports a conversation with an image when adding it to the workspace fails", func(t *testing.T) {
		path := "chat_sessions/pictured_files/" + uuid(1) + "_chart.png"
		conversation := withFiles("pictured", []fileSpec{{id: uuid(1), name: "chart.png", path: path}})
		store := &fakeImageStore{}
		h := newHarness(t, withImages(store))
		target := h.workspace()
		target.AttachSession = func(session.SessionID) error { return errors.New("ledger write failed") }
		result := h.mustRun(zipOf(t, exportEntries(t, []obj{conversation}, exportOptions{extra: entries{}.set(path, []byte{1})})), runOptions{workspace: &target})
		if len(h.stored) != 1 || len(result.SessionIDs) != 0 {
			t.Fatalf("stored %d result %+v", len(h.stored), result)
		}
		expectSkipped(t, result, jsonText(t, []obj{{"conversationId": "pictured", "title": "title pictured",
			"reason": fmt.Sprintf("stored as Session %s but not added to the workspace: ledger write failed", h.stored[0].header.ID)}}))
	})

	t.Run("stores images whose archive entries precede their conversation", func(t *testing.T) {
		first := "chat_sessions/pictures_files/" + uuid(1) + "_chart.png"
		second := "chat_sessions/pictures_files/" + uuid(2) + "_plan.png"
		never := "chat_sessions/pictures_files/" + uuid(3) + "_never.png"
		conversation := withFiles("pictures", []fileSpec{
			{id: uuid(1), name: "chart.png", path: first},
			{id: uuid(2), name: "plan.png", path: second},
			{id: uuid(3), name: "never.png", path: never},
			{id: uuid(4), name: "report.pdf", path: nil, notImage: true},
		})
		store := &fakeImageStore{}
		h := newHarness(t, withImages(store))
		// The image pass runs before any conversion, so an archive that puts the
		// images first still attaches them.
		result := h.mustRun(zipOf(t, entries{}.
			set("manifest.json", `{"export_format_version":3}`).
			set("chat_session_index.json", jsonText(t, []obj{indexRow("pictures", 1_000)})).
			set(first, []byte{1, 2, 3}).
			set(second, []byte{4, 5}).
			set("chat_sessions/pictures.json", jsonText(t, conversation))))
		if len(result.Skipped) != 0 {
			t.Fatalf("skipped %+v", result.Skipped)
		}
		expectJSON(t, h.titles(), `["title pictures"]`)
		if !reflect.DeepEqual(store.calls, []savedImage{{"chart.png", "image/png", []byte{1, 2, 3}}, {"plan.png", "image/png", []byte{4, 5}}}) {
			t.Fatalf("saved %+v", store.calls)
		}
		expectJSON(t, userContent(t, h.stored[0]), jsonText(t, []any{imageBlock("chart.png"), imageBlock("plan.png"), card(uuid(3), "never.png"), card(uuid(4), "report.pdf"), explain()}))
		expectWarnings(t, h, "deepseek-chat-import: image "+never+" is not stored: not in the export")
	})

	t.Run("imports a pictured question answered by an image search and opened pages", func(t *testing.T) {
		// The 2026-11-12 exporter's structure for a question that carried one image:
		// the FILE fragment names the image entry, the reply searches by image,
		// opens the landing pages, and writes one all-null open as a stage marker.
		id := "macaw"
		path := "chat_sessions/" + id + "_files/" + uuid(1) + "_image.png"
		file := obj{
			"id": id, "title": "Scarlet macaw", "inserted_at": at(0), "current_message_id": 2,
			"messages": []obj{
				{"id": 1, "parent_id": nil, "role": "USER", "status": "FINISHED", "inserted_at": at(10), "fragments": []obj{
					{"type": "FILE", "files": []any{obj{"id": uuid(1), "file_name": "image.png", "file_size": 5, "token_usage": 194, "inserted_at": at(9),
						"export_path": path, "is_image": true, "width": 317, "height": 269}}},
					{"type": "REQUEST", "content": "What is this?"},
				}},
				{"id": 2, "parent_id": 1, "role": "ASSISTANT", "status": "FINISHED", "inserted_at": at(20), "fragments": []obj{
					{"type": "THINK", "content": "Search by image first.", "elapsed_secs": 0.9},
					{"type": "TOOL_IMAGE_SEARCH", "status": "FINISHED", "results": []any{
						obj{"title": "Cuban amazon", "source_page_url": "http://a.example/baike", "snippet": "A parrot.", "site_name": nil, "published_at": nil},
						obj{"title": "Portrait of a macaw", "source_page_url": "https://b.example/macaw", "snippet": "Colorful feathers", "site_name": "B", "published_at": nil},
					}},
					{"type": "THINK", "content": "Open two pages.", "elapsed_secs": 1.5},
					{"type": "TOOL_OPEN", "status": "FINISHED", "url": "https://b.example/macaw", "title": "Portrait of a macaw", "snippet": "Colorful", "site_name": "B", "published_at": nil},
					{"type": "TOOL_OPEN", "status": "FINISHED", "url": "http://c.example/scarlet", "title": "Scarlet macaw photos", "snippet": "", "site_name": nil, "published_at": nil},
					{"type": "TOOL_OPEN", "status": "FINISHED", "url": nil, "title": nil, "snippet": nil, "site_name": nil, "published_at": nil, "stage_id": 2, "group_id": 1},
					{"type": "THINK", "content": "Both point to a scarlet macaw.", "elapsed_secs": 0.8},
					{"type": "RESPONSE", "content": "A scarlet macaw (*Ara macao*)."},
				}},
			},
		}
		store := &fakeImageStore{}
		h := newHarness(t, withImages(store))
		result := h.mustRun(zipOf(t, entries{}.
			set("manifest.json", `{"export_format_version":3}`).
			set("user.json", `{"id":"u"}`).
			set("chat_sessions/"+id+".json", jsonText(t, file)).
			set("chat_session_index.json", jsonText(t, []obj{indexRow(id, 20)})).
			set(path, []byte{137, 80, 78, 71, 13})))
		if len(result.Skipped) != 0 || len(h.warnings) != 0 {
			t.Fatalf("result %+v warnings %v", result, h.warnings)
		}
		if !reflect.DeepEqual(store.calls, []savedImage{{"image.png", "image/png", []byte{137, 80, 78, 71, 13}}}) {
			t.Fatalf("saved %+v", store.calls)
		}
		events := h.stored[0].events
		expectJSON(t, userContent(t, h.stored[0]), jsonText(t, []any{imageBlock("image.png"), obj{"type": "text", "text": "What is this?"}}))
		calls := [][]any{}
		for _, data := range dataOf(ofType(t, events, "tool/call")) {
			calls = append(calls, []any{data["step"], data["name"], data["arguments"]})
		}
		// The image search and the all-null open replay as nothing.
		expectJSON(t, calls, `[[1,"web_fetch","{\"url\":\"https://b.example/macaw\"}"],[1,"web_fetch","{\"url\":\"http://c.example/scarlet\"}"]]`)
		results := dataOf(ofType(t, events, "tool/result"))
		expectJSON(t, []any{results[0]["message"].(obj)["isError"], results[1]["message"].(obj)["isError"]}, `[false,false]`)
		expectJSON(t, results[0]["meta"], `{"url":"https://b.example/macaw","statusCode":200,"truncated":false}`)
		reasoning, texts := []string{}, []string{}
		for _, data := range dataOf(ofType(t, events, "assistant/message")) {
			for _, raw := range data["message"].(obj)["content"].([]any) {
				block := raw.(obj)
				switch block["type"] {
				case "reasoning":
					reasoning = append(reasoning, block["text"].(string))
				case "text":
					texts = append(texts, block["text"].(string))
				}
			}
		}
		expectJSON(t, reasoning, `["Search by image first.","Open two pages.","Both point to a scarlet macaw."]`)
		// Nothing of the reply is left as bracketed notice text.
		expectJSON(t, texts, `["A scarlet macaw (*Ara macao*)."]`)
		expectJSON(t, turnEnds(t, events), `[{"kind":"completed"}]`)
	})

	t.Run("strips the legacy file-id separator from an image name", func(t *testing.T) {
		path := "chat_sessions/pictured_files/" + uuid(1) + "-chart.png"
		conversation := withFiles("pictured", []fileSpec{{id: uuid(1), name: "chart.png", path: path}})
		store := &fakeImageStore{}
		h := newHarness(t, withImages(store))
		h.mustRun(zipOf(t, exportEntries(t, []obj{conversation}, exportOptions{extra: entries{}.set(path, []byte{1})})))
		if !reflect.DeepEqual(store.names(), []string{"chart.png"}) {
			t.Fatalf("names %v", store.names())
		}
		expectJSON(t, userContent(t, h.stored[0]), jsonText(t, []any{imageBlock("chart.png"), explain()}))
	})

	t.Run("writes synthetic file cards without an attachment service", func(t *testing.T) {
		path := "chat_sessions/pictured_files/" + uuid(1) + "_chart.png"
		conversation := withFiles("pictured", []fileSpec{{id: uuid(1), name: "chart.png", path: path}})
		h := newHarness(t)
		result := h.mustRun(zipOf(t, exportEntries(t, []obj{conversation}, exportOptions{extra: entries{}.set(path, []byte{1})})))
		if len(result.Skipped) != 0 {
			t.Fatalf("skipped %+v", result.Skipped)
		}
		expectJSON(t, userContent(t, h.stored[0]), jsonText(t, []any{card(uuid(1), "chart.png"), explain()}))
		expectWarnings(t, h)
	})

	t.Run("writes synthetic file cards for images the export lacks or refuses to inflate", func(t *testing.T) {
		gone := "chat_sessions/missing_files/" + uuid(1) + "_gone.png"
		bomb := "chat_sessions/missing_files/" + uuid(2) + "_oversized-bomb.png"
		conversation := withFiles("missing", []fileSpec{{id: uuid(1), name: "gone.png", path: gone}, {id: uuid(2), name: "bomb.png", path: bomb}})
		store := &fakeImageStore{}
		h := newHarness(t, withImages(store))
		h.mustRun(zipOf(t, exportEntries(t, []obj{conversation}, exportOptions{extra: entries{}.set(bomb, make([]byte, testLimits.MaxEntryBytes+1))})))
		if len(store.calls) != 0 {
			t.Fatalf("saved %+v", store.calls)
		}
		expectJSON(t, userContent(t, h.stored[0]), jsonText(t, []any{card(uuid(1), "gone.png"), card(uuid(2), "bomb.png"), explain()}))
		expectWarnings(t, h,
			"deepseek-chat-import: image "+gone+" is not stored: not in the export",
			"deepseek-chat-import: image "+bomb+" is not stored: "+bombMessage(bomb))
	})

	t.Run("writes synthetic file cards for unsupported image types and images the store rejects", func(t *testing.T) {
		bitmap := "chat_sessions/mixed_files/" + uuid(1) + "_bitmap-old.bmp"
		rejected := "chat_sessions/mixed_files/" + uuid(2) + "_rejected-huge.JPG"
		conversation := withFiles("mixed", []fileSpec{{id: uuid(1), name: "old.bmp", path: bitmap}, {id: uuid(2), name: "huge.JPG", path: rejected}})
		store := &fakeImageStore{save: func(attachment.SaveImageAttachment) (attachment.ImageAttachmentRef, error) {
			return attachment.ImageAttachmentRef{}, errors.New("image too large")
		}}
		h := newHarness(t, withImages(store))
		h.mustRun(zipOf(t, exportEntries(t, []obj{conversation}, exportOptions{extra: entries{}.set(bitmap, []byte{4}).set(rejected, []byte{5})})))
		if len(store.calls) != 1 {
			t.Fatalf("saved %+v", store.calls)
		}
		expectJSON(t, userContent(t, h.stored[0]), jsonText(t, []any{card(uuid(1), "old.bmp"), card(uuid(2), "huge.JPG"), explain()}))
		expectWarnings(t, h,
			"deepseek-chat-import: image "+bitmap+" is not stored: unsupported image type",
			"deepseek-chat-import: image "+rejected+" is not stored: image too large")
	})

	t.Run("stores every image entry of a selected conversation and skips an unselected one", func(t *testing.T) {
		plainStray := "chat_sessions/plain_files/" + uuid(1) + "_plain-stray.png"
		stray := "chat_sessions/pictures_files/" + uuid(2) + "_stray.png"
		chart := "chat_sessions/pictures_files/" + uuid(3) + "_chart.png"
		other := "chat_sessions/other_files/" + uuid(4) + "_other.png"
		otherBomb := "chat_sessions/other_files/" + uuid(5) + "_bomb.png"
		plain := chat("plain", 2_000)
		pictures := withFiles("pictures", []fileSpec{{id: uuid(3), name: "chart.png", path: chart}})
		store := &fakeImageStore{}
		h := newHarness(t, withImages(store))
		result := h.mustRun(zipOf(t, exportEntries(t, []obj{plain, pictures}, exportOptions{
			index: []obj{indexRow("plain", 2_000), indexRow("pictures", 1_000)},
			extra: entries{}.set(plainStray, []byte{1}).set(stray, []byte{2}).set(chart, []byte{3}).set(other, []byte{4}).
				set(otherBomb, make([]byte, testLimits.MaxEntryBytes+1)).set("chat_sessions/other.json", jsonText(t, chat("other", 3_000))),
		})))
		if !reflect.DeepEqual(store.names(), []string{"plain-stray.png", "stray.png", "chart.png"}) {
			t.Fatalf("names %v", store.names())
		}
		if len(result.Skipped) != 0 {
			t.Fatalf("skipped %+v", result.Skipped)
		}
		expectWarnings(t, h)
	})

	t.Run("stores images for a conversation pulled in after a failure", func(t *testing.T) {
		saved := "chat_sessions/replacement_files/" + uuid(1) + "_chart.png"
		gone := "chat_sessions/replacement_files/" + uuid(2) + "_gone.png"
		bomb := "chat_sessions/replacement_files/" + uuid(3) + "_oversized-bomb.png"
		bitmap := "chat_sessions/replacement_files/" + uuid(4) + "_bitmap-old.bmp"
		rejected := "chat_sessions/replacement_files/" + uuid(5) + "_huge.JPG"
		replacement := withFiles("replacement", []fileSpec{
			{id: uuid(1), name: "chart.png", path: saved},
			{id: uuid(2), name: "gone.png", path: gone},
			{id: uuid(3), name: "bomb.png", path: bomb},
			{id: uuid(4), name: "old.bmp", path: bitmap},
			{id: uuid(5), name: "huge.JPG", path: rejected},
			{id: uuid(6), name: "report.pdf", path: nil, notImage: true},
		})
		store := &fakeImageStore{}
		store.save = func(input attachment.SaveImageAttachment) (attachment.ImageAttachmentRef, error) {
			if *input.Name == "huge.JPG" {
				return attachment.ImageAttachmentRef{}, errors.New("image too large")
			}
			return ref(*input.Name), nil
		}
		h := newHarness(t, withImages(store))
		result := h.mustRun(zipOf(t, exportEntries(t, []obj{replacement}, exportOptions{
			index: []obj{indexRow("withdrawn", 9_000), indexRow("replacement", 8_000)},
			extra: entries{}.set("chat_sessions/withdrawn.json", jsonText(t, chat("withdrawn", 9_000, "Withdrawn", "CONTENT_FILTER"))).
				set(saved, []byte{1, 2, 3}).set(bomb, make([]byte, testLimits.MaxEntryBytes+1)).set(bitmap, []byte{4}).set(rejected, []byte{5}),
		})), runOptions{limits: maxSessions(1)})
		if len(result.Skipped) != 1 || result.Skipped[0].ConversationID != "withdrawn" {
			t.Fatalf("skipped %+v", result.Skipped)
		}
		if !reflect.DeepEqual(store.names(), []string{"chart.png", "huge.JPG"}) {
			t.Fatalf("names %v", store.names())
		}
		expectJSON(t, userContent(t, h.stored[0]), jsonText(t, []any{
			imageBlock("chart.png"), card(uuid(2), "gone.png"), card(uuid(3), "bomb.png"), card(uuid(4), "old.bmp"), card(uuid(5), "huge.JPG"), card(uuid(6), "report.pdf"), explain(),
		}))
		expectWarnings(t, h,
			"deepseek-chat-import: conversation withdrawn was not imported: every question of the conversation was withdrawn by content filtering",
			"deepseek-chat-import: image "+gone+" is not stored: not in the export",
			"deepseek-chat-import: image "+bomb+" is not stored: "+bombMessage(bomb),
			"deepseek-chat-import: image "+bitmap+" is not stored: unsupported image type",
			"deepseek-chat-import: image "+rejected+" is not stored: image too large")
	})

	t.Run("does not re-scan the central directory for images", func(t *testing.T) {
		reads := []string{}
		original := openArchive
		openArchive = func(ctx context.Context, data []byte, limit int64) (ExportArchive, error) {
			archive, err := original(ctx, data, limit)
			if err != nil {
				return nil, err
			}
			return &recordingArchive{ExportArchive: archive, reads: &reads}, nil
		}
		t.Cleanup(func() { openArchive = original })
		type image struct{ path, id, name string }
		images := []image{}
		specs := []fileSpec{}
		extra := entries{}
		for index := 0; index < 8; index++ {
			item := image{fmt.Sprintf("chat_sessions/many_files/%s_chart-%d.png", uuid(index+1), index), uuid(index + 1), fmt.Sprintf("chart-%d.png", index)}
			images = append(images, item)
			specs = append(specs, fileSpec{id: item.id, name: item.name, path: item.path})
			extra = extra.set(item.path, []byte{byte(index)})
		}
		for index := 0; index < 300; index++ {
			extra = extra.set(fmt.Sprintf("chat_sessions/filler-%d.json", index), `{"id":"filler"}`)
		}
		store := &fakeImageStore{}
		h := newHarness(t, withImages(store))
		h.mustRun(zipOf(t, exportEntries(t, []obj{withFiles("many", specs)}, exportOptions{extra: extra})))
		if len(h.stored) != 1 || len(store.calls) != 8 {
			t.Fatalf("stored %d saved %d", len(h.stored), len(store.calls))
		}
		// Only the manifest and the index are read by name: the images arrive in
		// the streaming image pass.
		if !reflect.DeepEqual(reads, []string{"manifest.json", "chat_session_index.json"}) {
			t.Fatalf("reads %v", reads)
		}
	})

	t.Run("keeps the replacement chain going when a candidate tree is invalid", func(t *testing.T) {
		missingParent := obj{
			"id": "missing-parent", "title": "Missing parent", "inserted_at": at(0),
			"messages": []obj{{"id": 2, "parent_id": 1, "role": "USER", "status": "FINISHED", "inserted_at": at(1),
				"fragments": []obj{{"type": "REQUEST", "content": "orphan"}}}},
		}
		store := &fakeImageStore{}
		h := newHarness(t, withImages(store))
		// The image plan of a replacement conversation walks the same tree, so a
		// missing parent must fail that conversation, not the whole import.
		result := h.mustRun(zipOf(t, exportEntries(t, []obj{chat("valid", 7_000)}, exportOptions{
			index: []obj{indexRow("corrupt", 9_000), indexRow("missing-parent", 8_000), indexRow("valid", 7_000)},
			extra: entries{}.set("chat_sessions/corrupt.json", "{not json").set("chat_sessions/missing-parent.json", jsonText(t, missingParent)),
		})), runOptions{limits: maxSessions(1)})
		expectJSON(t, h.titles(), `["title valid"]`)
		ids := []string{}
		for _, item := range result.Skipped {
			ids = append(ids, item.ConversationID)
		}
		if !reflect.DeepEqual(ids, []string{"corrupt", "missing-parent"}) || result.Skipped[1].Reason != "message parent 1 does not exist" ||
			result.ConversationCount != 3 || result.OmittedByLimit != 0 {
			t.Fatalf("result = %+v", result)
		}
	})
}

// recordingArchive records every by-name read (DSH mocks `openExportArchive`).
type recordingArchive struct {
	ExportArchive
	reads *[]string
}

func (a *recordingArchive) Read(ctx context.Context, name string) ([]byte, bool, error) {
	*a.reads = append(*a.reads, name)
	return a.ExportArchive.Read(ctx, name)
}
