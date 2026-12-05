// Port of DSH session-persistence-jsonl/tests/v2-ptc-migration.spec.ts and
// tests/v2-system-migration.spec.ts: a real V2 generation is published as the
// current one without touching the V2 bytes, and the provider-neutral message
// content (IDs, roles, replays, image context) and the synthetic system head /
// remapped local references survive the conversion and a fresh reopen.
//
// The packages that own each conversion rule (session-format-v2-to-v3,
// -v3-to-v4) test the rule itself; these cases pin what the persistence backend
// shows a reader for a stored V2 generation.

package sessionpersistencejsonl

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

const ptcV2Header = `{"type":"session","version":2,"id":"tools-code-mode:session","createdAt":1000,"isSeeded":false,"delegationDepth":0}`

// ptcV2Rows is DSH's releasedV2Events: literal V2 rows that keep the
// tools-code-mode and tool/code-dispatch vocabulary in their text and payloads.
func ptcV2Rows() []string {
	userMessage := `{"id":"tools-code-mode:user","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"Keep tools-code-mode and tool/code-dispatch in this text. 图片"}]}`
	titleMessage := `{"id":"tools-code-mode:title-input","role":"user","source":{"kind":"plugin","plugin":"dsh-session-title-llm"},"content":[{"type":"text","text":"Generate the session title from this JSON array of human messages:\n[{\"seq\":2,\"text\":\"Keep tools-code-mode and tool/code-dispatch in this text. 图片\"}]"}]}`
	toolCall := `{"type":"tool-call","id":"tools-code-mode:root-call","name":"run_code","arguments":"{\"code\":\"return tools.read_image(input)\",\"literal\":\"tools-code-mode\"}"}`
	replayState := `{"response":{"id":"tools-code-mode:response","opaque":"tool/code-dispatch"},"blocks":[{"signature":"tools-code-mode:signature"}]}`
	assistantMessage := `{"id":"tools-code-mode:assistant","role":"assistant","content":[` + toolCall + `],"source":{"kind":"model","provider":"historical","model":"historical-model","replayState":` + replayState + `}}`
	toolMessage := `{"id":"tools-code-mode:result","role":"user","source":{"kind":"tool","callId":"tools-code-mode:root-call"},"content":[{"type":"tool-result","toolCallId":"tools-code-mode:root-call","isError":false,"content":[{"type":"text","text":"tools-code-mode: image attached; tool/code-dispatch"}]}]}`
	imageContent := `[{"type":"text","text":"Image from tools-code-mode:child-call (tool/code-dispatch)"},{"type":"image","attachment":{"attachmentId":"tools-code-mode:image","mediaType":"image/png","bytes":68,"width":1,"height":1,"name":"tools-code-mode.png","originalDimensions":{"width":2,"height":2}}}]`
	imageMessage := `{"id":"tools-code-mode:root-call:image-context","role":"user","source":{"kind":"plugin","plugin":"tools-code-mode","form":"notice","summary":"Image from tools-code-mode"},"content":` + imageContent + `}`
	dispatch := `{"rootCallId":"tools-code-mode:root-call","parentCallId":"tools-code-mode:root-call","subCallId":"tools-code-mode:child-call","name":"read_image","arguments":{"path":"tools-code-mode.png","literal":"tool/code-dispatch-start"}}`
	rows := []string{
		`{"type":"turn/start","data":{"turn":1}}`,
		`{"type":"step/start","data":{"turn":1,"step":1}}`,
		`{"type":"user/message","surfaceOp":"append","data":` + userMessage + `}`,
		`{"type":"assistant/message","surfaceOp":"append","data":{"turn":1,"step":1,"message":` + assistantMessage + `,"stream":[{"type":"tool-call-chunks","time0":1004,"index":0,"id":"tools-code-mode:root-call","name":"run_code","dt":[],"args":["{\"code\":\"return tools.read_image(input)\",\"literal\":\"tools-code-mode\"}"]},{"type":"chunk","time":1005,"chunk":{"type":"finish","reason":{"kind":"tool-calls"},"replayState":` + replayState + `}}]}}`,
		`{"type":"tool/call","data":{"turn":1,"step":1,"callId":"tools-code-mode:root-call","name":"run_code","arguments":"{\"code\":\"return tools.read_image(input)\",\"literal\":\"tools-code-mode\"}"}}`,
		`{"type":"tool/code-dispatch-start","data":` + dispatch + `}`,
		`{"type":"tool/code-dispatch","data":` + dispatch[:len(dispatch)-1] + `,"isError":false,"content":` + imageContent + `}}`,
		`{"type":"tool/result","surfaceOp":"append","data":{"turn":1,"step":1,"message":` + toolMessage + `}}`,
		`{"type":"agent/inbox/spliced","data":{"target":"next-step","start":0,"removedCount":0,"inserted":[` + imageMessage + `]}}`,
		`{"type":"user/message","surfaceOp":"append","data":` + imageMessage + `}`,
		`{"type":"session/title-llm-request","data":{"titleProvider":"tools-code-mode:title","messageSeqs":[2],"route":{"provider":"historical","model":"historical-model"},"system":"Keep tools-code-mode literal.","maxTokens":32,"messages":[` + titleMessage + `]}}`,
		`{"type":"step/end","data":{"turn":1,"step":1}}`,
		`{"type":"turn/end","data":{"turn":1,"reason":{"kind":"completed"}}}`,
	}
	for index := range rows {
		rows[index] = injectTestSeqTime(rows[index], index, 1001+index)
	}
	return rows
}

// TestV2PTCMigrationPreservesMessageIdentity is DSH's "publishes the current
// generation without changing V2 bytes and preserves restored IDs, roles,
// content, and replay state".
func TestV2PTCMigrationPreservesMessageIdentity(t *testing.T) {
	const id = session.SessionID("tools-code-mode:session")
	root := t.TempDir()
	source := encodeGeneration(t, CompressionNone, append([]string{ptcV2Header}, ptcV2Rows()...))
	path, dir := storeAdmissionGeneration(t, root, id, 2, CompressionNone, source)
	before, err := os.Stat(path)
	must(t, err)
	successor := dir + "/" + logName(session.SessionFormatVersion, CompressionNone)

	// A read prepares the current generation without publishing it.
	events, err := openAdmissionGeneration(t, root, id, CompressionNone, sessionpersistence.AccessRead)
	must(t, err)
	wantTypes := []string{
		"turn/start", "step/start", "system/message", "user/message", "assistant/message", "tool/call",
		"tool/ptc-dispatch-start", "tool/ptc-dispatch", "tool/result", "agent/inbox/spliced",
		"user/message", "session/title-llm-request", "step/end", "turn/end",
	}
	if got := eventTypes(events); strings.Join(got, ",") != strings.Join(wantTypes, ",") {
		t.Fatalf("prepared types %v, want %v", got, wantTypes)
	}
	// The synthetic system head is appended at seq 2 and every later event moved
	// by one.
	for index, event := range events {
		want := index
		if index >= 3 {
			want = index
		}
		if event.Seq != session.SessionSeq(want) {
			t.Fatalf("event %d has seq %d, want %d", index, event.Seq, want)
		}
	}
	assertSourceUntouched(t, path, source, before)
	if names := generationNames(t, dir); len(names) != 1 {
		t.Fatalf("read published a generation: %v", names)
	}

	// A write open publishes the current generation.
	backend := newTestBackend(t, root, CompressionNone)
	writer, err := backend.Persistence.Open(bg, id, sessionpersistence.AccessWrite)
	must(t, err)
	must(t, writer.Flush(bg))
	must(t, writer.Close())
	backend.Dispose()

	published, err := os.ReadFile(successor)
	must(t, err)
	scan, err := ScanLog(published)
	must(t, err)
	if !persistencetest.EqualEvents(scan.Events, events) {
		t.Fatalf("published events differ from the prepared read")
	}
	assertSourceUntouched(t, path, source, before)

	// Provider-neutral content: IDs, roles, tool conversion, PTC image source
	// and the replay state survive; only the historical plugin namespace moves
	// to the current one.
	byType := map[string]int{}
	for index, event := range events {
		byType[event.Type] = index
	}
	toolResult := events[byType["tool/result"]]
	message := objectAt(t, toolResult.Data, "message")
	if text(t, message, "id") != "tools-code-mode:result" || text(t, message, "role") != "tool" {
		t.Fatalf("tool result message %v", mustJSON(t, message))
	}
	if text(t, objectAt(t, message, "source"), "kind") != "tool" {
		t.Fatalf("tool result source %v", mustJSON(t, message))
	}
	var imageContext *session.SessionEvent
	for index := range events {
		if strings.Contains(mustJSON(t, events[index].Data), `"attachmentId":"tools-code-mode:image"`) {
			imageContext = &events[index]
		}
	}
	if imageContext == nil {
		t.Fatalf("image context message missing")
	}
	if got := text(t, objectAt(t, imageContext.Data, "source"), "kind"); got != "ptc-mode" {
		t.Fatalf("image context source kind %q, want ptc-mode", got)
	}
	titleRequest := events[byType["session/title-llm-request"]]
	titleMessages := arrayAt(t, titleRequest.Data, "messages")
	if len(titleMessages) != 1 {
		t.Fatalf("title request messages %v", mustJSON(t, titleRequest.Data))
	}
	if got := text(t, recordOf(t, titleMessages[0]), "source"); got != `{"kind":"dsh-session-title-llm"}` {
		t.Fatalf("title request source %s, want the current plugin namespace", got)
	}
	if got := mustJSON(t, recordOf(t, titleRequest.Data).At("messageSeqs")); got != "[3]" {
		t.Fatalf("messageSeqs %s, want [3] after the inserted system head", got)
	}
	assistant := events[byType["assistant/message"]]
	assistantSource := objectAt(t, objectAt(t, assistant.Data, "message"), "source")
	if !strings.Contains(mustJSON(t, assistantSource), `"replayState":{"response":{"id":"tools-code-mode:response","opaque":"tool/code-dispatch"},"blocks":[{"signature":"tools-code-mode:signature"}]}`) {
		t.Fatalf("assistant replay state lost: %s", mustJSON(t, assistantSource))
	}

	// A fresh reopen sees the published generation, not the V2 source.
	fresh, err := openAdmissionGeneration(t, root, id, CompressionNone, sessionpersistence.AccessRead)
	must(t, err)
	if !persistencetest.EqualEvents(fresh, events) {
		t.Fatalf("fresh reopen differs from the published events")
	}
	assertSourceUntouched(t, path, source, before)
	again, err := os.ReadFile(successor)
	must(t, err)
	if !bytes.Equal(again, published) {
		t.Fatalf("fresh reopen changed the published generation")
	}
	if names := generationNames(t, dir); len(names) != 2 {
		t.Fatalf("generations after publication %v", names)
	}
}

const systemV2Header = `{"type":"session","version":2,"id":"v2-system-migration","createdAt":1,"isSeeded":false,"delegationDepth":0}`

func systemV2Request(system *string, reason string) string {
	body := `{"header":{"config":{"provider":"mock","model":"mock"}`
	if system != nil {
		body += `,"system":"` + *system + `"`
	}
	return `{"type":"request/header","data":` + body + `},"reason":"` + reason + `"}}`
}

func systemV2User(text string) string {
	return `{"type":"user/message","surfaceOp":"append","data":{"id":"` + text + `","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"` + text + `"}]}}`
}

// TestV2SystemMigrationPreparesPromptsReadOnly is DSH's "prepares prompts and
// clear (%j) read-only, then publishes the current generation without replacing
// V2": each historical system prompt becomes a system/message replacement that
// chains to its predecessor, and a cleared prompt empties the head again.
func TestV2SystemMigrationPreparesPromptsReadOnly(t *testing.T) {
	const id = session.SessionID("v2-system-migration")
	for _, clear := range []*string{nil, ptrTo("")} {
		name := "undefined"
		if clear != nil {
			name = "empty"
		}
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			rows := []string{
				`{"type":"turn/start","data":{"turn":1}}`,
				`{"type":"step/start","data":{"turn":1,"step":1}}`,
				systemV2User("question"),
				systemV2Request(ptrTo("initial"), "change"),
				systemV2Request(ptrTo("changed"), "change"),
				systemV2Request(clear, "change"),
				`{"type":"step/end","data":{"turn":1,"step":1}}`,
				`{"type":"turn/end","data":{"turn":1,"reason":{"kind":"completed"}}}`,
			}
			for index := range rows {
				rows[index] = injectTestSeqTime(rows[index], index, 10+index)
			}
			source := encodeGeneration(t, CompressionNone, append([]string{systemV2Header}, rows...))
			path, dir := storeAdmissionGeneration(t, root, id, 2, CompressionNone, source)
			before, err := os.Stat(path)
			must(t, err)

			events, err := openAdmissionGeneration(t, root, id, CompressionNone, sessionpersistence.AccessRead)
			must(t, err)
			seqs := make([]int, len(events))
			for index, event := range events {
				seqs[index] = int(event.Seq)
			}
			for index, seq := range seqs {
				if seq != index {
					t.Fatalf("event %d has seq %d, want %d", index, seq, index)
				}
			}
			var systems []session.SessionEvent
			for _, event := range events {
				if event.Type == "system/message" {
					systems = append(systems, event)
				}
			}
			if len(systems) != 4 {
				t.Fatalf("system messages %d, want 4", len(systems))
			}
			// The empty head, then one replacement per historical prompt, each
			// pointing at its immediate predecessor.
			wantOps := []struct {
				seq         session.SessionSeq
				appendOp    bool
				start, end  session.SessionSeq
				contentKind string
			}{
				{2, true, 0, 0, ""},
				{4, false, 2, 2, `{"type":"text","text":"initial"}`},
				{6, false, 4, 4, `{"type":"text","text":"changed"}`},
				{8, false, 6, 6, ""},
			}
			for index, want := range wantOps {
				event := systems[index]
				if event.Seq != want.seq {
					t.Fatalf("system message %d seq %d, want %d", index, event.Seq, want.seq)
				}
				if want.appendOp {
					if event.SurfaceOp == nil || event.SurfaceOp.Replace || event.SurfaceOp.StartSeq != 0 {
						t.Fatalf("system message %d surface op %+v, want append", index, event.SurfaceOp)
					}
				} else {
					if event.SurfaceOp == nil || event.SurfaceOp.StartSeq != want.start || event.SurfaceOp.EndSeq != want.end {
						t.Fatalf("system message %d surface op %+v, want replace %d..%d", index, event.SurfaceOp, want.start, want.end)
					}
					if len(event.SourceEventSeqs) != 1 || event.SourceEventSeqs[0] != want.start {
						t.Fatalf("system message %d source event seqs %v, want [%d]", index, event.SourceEventSeqs, want.start)
					}
				}
				content := mustJSON(t, objectAt(t, event.Data, "message").At("content"))
				if content != "["+want.contentKind+"]" && content != "[]" {
					t.Fatalf("system message %d content %s", index, content)
				}
			}
			assertSourceUntouched(t, path, source, before)

			// A write open publishes; the V2 source keeps its bytes and inode.
			backend := newTestBackend(t, root, CompressionNone)
			writer, err := backend.Persistence.Open(bg, id, sessionpersistence.AccessWrite)
			must(t, err)
			must(t, writer.Close())
			backend.Dispose()
			assertSourceUntouched(t, path, source, before)
			if names := generationNames(t, dir); len(names) != 2 {
				t.Fatalf("generations after publication %v", names)
			}
			fresh, err := openAdmissionGeneration(t, root, id, CompressionNone, sessionpersistence.AccessRead)
			must(t, err)
			if !persistencetest.EqualEvents(fresh, events) {
				t.Fatalf("fresh reopen differs from the prepared events")
			}
		})
	}
}

// TestV2SystemMigrationRemapsLocalReferences is DSH's "remaps local references
// and keeps the inherited cut stable through publication": the inserted system
// head moves every local reference by one, including the seeded cut.
func TestV2SystemMigrationRemapsLocalReferences(t *testing.T) {
	const id = session.SessionID("v2-system-migration")
	root := t.TempDir()
	seededHeader := `{"type":"session","version":2,"id":"v2-system-migration","createdAt":1,"isSeeded":true,"parentSession":"parent","delegationDepth":0}`
	rows := []string{
		`{"type":"turn/start","data":{"turn":1}}`,
		`{"type":"step/start","data":{"turn":1,"step":1}}`,
		systemV2User("a"),
		systemV2Request(ptrTo("seed prompt"), "change"),
		systemV2User("b"),
		`{"type":"compaction/prune","data":{"shadowedRange":{"start":2,"end":4},"shadowedSeqs":[2,4],"shadowedTokenCount":20}}`,
		`{"type":"user/message","surfaceOp":{"op":"replace","start":2,"end":4},"sourceEventSeqs":[2,4],"data":{"id":"summary","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"summary"}]}}`,
		`{"type":"command/run","data":{"commandId":"command","name":"test","source":{"kind":"user"}}}`,
		`{"type":"command/done","data":{"commandId":"command","kind":"success","sourceEventSeq":6}}`,
		`{"type":"session/title","data":{"title":"title","messageSeqs":[2,4],"source":{"kind":"fallback"}}}`,
		`{"type":"step/end","data":{"turn":1,"step":1}}`,
		`{"type":"turn/end","data":{"turn":1,"reason":{"kind":"completed"}}}`,
		`{"type":"session/end-seed","data":{"inherited":true}}`,
	}
	for index := range rows {
		rows[index] = injectTestSeqTime(rows[index], index, 10+index)
	}
	source := encodeGeneration(t, CompressionNone, append([]string{seededHeader}, rows...))
	path, _ := storeAdmissionGeneration(t, root, id, 2, CompressionNone, source)
	before, err := os.Stat(path)
	must(t, err)

	events, err := openAdmissionGeneration(t, root, id, CompressionNone, sessionpersistence.AccessRead)
	must(t, err)
	if end := events[len(events)-1]; end.Type != "session/end-seed" {
		t.Fatalf("last event %q, want the seeded cut", end.Type)
	}
	// Every local reference shifted by one for the inserted system head.
	for _, event := range events {
		switch event.Type {
		case "compaction/prune":
			if got := mustJSON(t, event.Data); !strings.Contains(got, `"shadowedRange":{"start":3,"end":6},"shadowedSeqs":[3,6]`) {
				t.Fatalf("compaction references %s", got)
			}
		case "command/done":
			if got := mustJSON(t, event.Data); !strings.Contains(got, `"sourceEventSeq":8`) {
				t.Fatalf("command done reference %s", got)
			}
		case "session/title":
			if got := mustJSON(t, event.Data); !strings.Contains(got, `"messageSeqs":[3,6]`) {
				t.Fatalf("title references %s", got)
			}
		}
	}
	assertSourceUntouched(t, path, source, before)
}

// TestV2SystemMigrationRefusesAPreStepSurface is DSH's "refuses unsupported
// pre-step V2 during open without falling back to V1".
func TestV2SystemMigrationRefusesAPreStepSurface(t *testing.T) {
	const id = session.SessionID("v2-system-migration")
	for _, access := range []sessionpersistence.SessionAccess{sessionpersistence.AccessRead, sessionpersistence.AccessWrite} {
		t.Run(string(access), func(t *testing.T) {
			root := t.TempDir()
			rows := []string{
				`{"type":"turn/start","data":{"turn":1}}`,
				systemV2User("too early"),
				`{"type":"step/start","data":{"turn":1,"step":1}}`,
				systemV2Request(ptrTo("cannot reorder"), "change"),
			}
			for index := range rows {
				rows[index] = injectTestSeqTime(rows[index], index, 10+index)
			}
			source := encodeGeneration(t, CompressionNone, append([]string{systemV2Header}, rows...))
			path, dir := storeAdmissionGeneration(t, root, id, 2, CompressionNone, source)
			before, err := os.Stat(path)
			must(t, err)
			lower := encodeGeneration(t, CompressionNone, []string{`{"type":"session","version":1,"id":"v2-system-migration","createdAt":1,"delegationDepth":0}`})
			lowerPath, _ := storeAdmissionGeneration(t, root, id, 1, CompressionNone, lower)
			lowerBefore, err := os.Stat(lowerPath)
			must(t, err)

			_, err = openAdmissionGeneration(t, root, id, CompressionNone, access)
			if err == nil || !strings.Contains(err.Error(), "before first step") {
				t.Fatalf("open error %v, want the pre-step refusal", err)
			}
			var unsupported *sessionpersistence.SessionFormatUnsupportedError
			if !errors.As(err, &unsupported) {
				t.Fatalf("open error %v (%T), want SessionFormatUnsupportedError", err, err)
			}
			assertSourceUntouched(t, path, source, before)
			lowerAfter, err := os.ReadFile(lowerPath)
			must(t, err)
			if !bytes.Equal(lowerAfter, lower) {
				t.Fatalf("V1 fallback generation changed")
			}
			info, err := os.Stat(lowerPath)
			must(t, err)
			if !os.SameFile(lowerBefore, info) {
				t.Fatalf("V1 fallback generation was replaced")
			}
			names := []string{}
			for _, name := range generationNames(t, dir) {
				if strings.HasSuffix(name, ".jsonl") {
					names = append(names, name)
				}
			}
			if strings.Join(names, ",") != "session.v1.jsonl,session.v2.jsonl" {
				t.Fatalf("generations %v, want the V1 and V2 sources only", names)
			}
		})
	}
}

// assertSourceUntouched checks that a source generation kept its bytes and inode.
func assertSourceUntouched(t *testing.T, path string, source []byte, before os.FileInfo) {
	t.Helper()
	after, err := os.ReadFile(path)
	must(t, err)
	if !bytes.Equal(after, source) {
		t.Fatalf("source generation changed")
	}
	info, err := os.Stat(path)
	must(t, err)
	if !os.SameFile(before, info) {
		t.Fatalf("source generation was replaced")
	}
}

func ptrTo(value string) *string { return &value }

// objectAt reads an object member, failing the case when it is absent.
func objectAt(t *testing.T, value sf.Value, key string) *sf.Object {
	t.Helper()
	object, ok := value.(*sf.Object)
	if !ok {
		t.Fatalf("value %v is not an object", value)
	}
	member, ok := object.At(key).(*sf.Object)
	if !ok {
		t.Fatalf("member %q of %s is not an object", key, mustJSON(t, object))
	}
	return member
}

// recordOf reads a record out of an array member position.
func recordOf(t *testing.T, value sf.Value) *sf.Object {
	t.Helper()
	object, ok := value.(*sf.Object)
	if !ok {
		t.Fatalf("value %v is not an object", value)
	}
	return object
}

// arrayAt reads an array member.
func arrayAt(t *testing.T, value sf.Value, key string) []sf.Value {
	t.Helper()
	object, ok := value.(*sf.Object)
	if !ok {
		t.Fatalf("value %v is not an object", value)
	}
	array, ok := object.At(key).([]sf.Value)
	if !ok {
		t.Fatalf("member %q of %s is not an array", key, mustJSON(t, object))
	}
	return array
}

// text reads a scalar member as text; a non-string member renders as JSON.
func text(t *testing.T, value sf.Value, key string) string {
	t.Helper()
	object, ok := value.(*sf.Object)
	if !ok {
		return mustJSON(t, value)
	}
	member := object.At(key)
	if s, ok := member.(string); ok {
		return s
	}
	if sf.IsUndefined(member) {
		return ""
	}
	return mustJSON(t, member)
}

func mustJSON(t *testing.T, value sf.Value) string {
	t.Helper()
	encoded, err := sf.MarshalJS(value)
	must(t, err)
	return string(encoded)
}
