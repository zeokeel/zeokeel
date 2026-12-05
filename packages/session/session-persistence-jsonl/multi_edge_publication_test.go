// Port of DSH session-persistence-jsonl/tests/multi-edge-publication.spec.ts:
// one durable publication composes several historical edges at once — chunk
// collapse (V0/V1 packed rows), system prompt changes (request/header) and
// reference remapping (compaction shadowing, command source seqs, title message
// seqs) — and publishes only the current generation. A source that drifts after
// preparation refuses the stale publication and re-prepares, and a late prompt
// outside an open step refuses every access without publishing the earlier
// edges.

package sessionpersistencejsonl

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

const multiEdgeID = session.SessionID("multi-edge-seeded")

// multiEdgeHeader is DSH's seeded header: the seed length makes the migration
// mark the restored header as seeded.
func multiEdgeHeader(version int) string {
	return fmt.Sprintf(`{"type":"session","version":%d,"id":"multi-edge-seeded","createdAt":1,"parentSession":"parent","delegationDepth":0,"seedLength":11}`, version)
}

func multiEdgeMessage(role, text string) string {
	source := `{"kind":"user"}`
	if role != "user" {
		source = `{"kind":"model","provider":"mock","model":"mock"}`
	}
	return fmt.Sprintf(`{"id":%q,"role":%q,"content":[{"type":"text","text":%q}],"source":%s}`, text, role, text, source)
}

// multiEdgeRows is DSH's historicalRows(): a sealed seed turn whose assistant
// message is packed into three text chunks plus a finish chunk, then a second
// turn that changes the system prompt, shadows the seed exchange and remaps the
// command and title references.
func multiEdgeRows() []string {
	request := func(seq int, system string) string {
		return fmt.Sprintf(`{"type":"request/header","seq":%d,"time":%d,"data":{"header":{"config":{"provider":"mock","model":"mock"},"system":%q},"reason":"change"}}`, seq, 100+seq, system)
	}
	return []string{
		`{"type":"turn/start","seq":0,"time":100,"data":{"turn":1}}`,
		`{"type":"step/start","seq":1,"time":101,"data":{"turn":1,"step":1}}`,
		`{"type":"user/message","seq":2,"time":102,"data":` + multiEdgeMessage("user", "question") + `,"surfaceOp":"append"}`,
		request(3, "seed prompt"),
		`{"type":"text-chunks","seq0":4,"time0":104,"data":{"turn":1,"step":1,"index":0,"dt":[1,1],"texts":["he","l","lo"]}}`,
		`{"type":"assistant/chunk","seq":7,"time":107,"data":{"turn":1,"step":1,"chunk":{"type":"finish","reason":{"kind":"stop"}}}}`,
		`{"type":"assistant/message","seq":8,"time":108,"data":{"turn":1,"step":1,"message":` + multiEdgeMessage("assistant", "hello") + `},"surfaceOp":"append","sourceEventSeqs":[[4,7]]}`,
		`{"type":"step/end","seq":9,"time":109,"data":{"turn":1,"step":1}}`,
		`{"type":"turn/end","seq":10,"time":110,"data":{"turn":1,"reason":{"kind":"completed"}}}`,
		`{"type":"session/end-seed","seq":11,"time":111,"data":{}}`,
		`{"type":"turn/start","seq":12,"time":112,"data":{"turn":2}}`,
		`{"type":"step/start","seq":13,"time":113,"data":{"turn":2,"step":1}}`,
		`{"type":"user/message","seq":14,"time":114,"data":` + multiEdgeMessage("user", "follow-up") + `,"surfaceOp":"append"}`,
		request(15, "changed prompt"),
		`{"type":"compaction/prune","seq":16,"time":116,"data":{"shadowedRange":{"start":2,"end":8},"shadowedSeqs":[2,8],"shadowedTokenCount":20}}`,
		`{"type":"user/message","seq":17,"time":117,"data":` + multiEdgeMessage("user", "summary") + `,"surfaceOp":{"op":"replace","start":2,"end":8},"sourceEventSeqs":[2,8]}`,
		`{"type":"command/run","seq":18,"time":118,"data":{"commandId":"command","name":"test","source":{"kind":"user"}}}`,
		`{"type":"command/done","seq":19,"time":119,"data":{"commandId":"command","kind":"success","sourceEventSeq":17}}`,
		`{"type":"session/title","seq":20,"time":120,"data":{"title":"title","messageSeqs":[2,14],"source":{"kind":"fallback"}}}`,
		request(21, "changed prompt"),
		`{"type":"step/end","seq":22,"time":122,"data":{"turn":2,"step":1}}`,
		`{"type":"turn/end","seq":23,"time":123,"data":{"turn":2,"reason":{"kind":"completed"}}}`,
	}
}

// multiEdgeRefusedRows is DSH's refused fixture: the closing step/end is
// replaced by a prompt header outside an open step.
func multiEdgeRefusedRows() []string {
	rows := multiEdgeRows()
	return append(rows[:len(rows)-1],
		`{"type":"request/header","seq":23,"time":123,"data":{"header":{"config":{"provider":"mock","model":"mock"},"system":"outside step"},"reason":"change"}}`)
}

func seedMultiEdge(t *testing.T, root string, version int, compression JsonlCompression, rows []string) (string, []byte) {
	t.Helper()
	path, err := GenerationLogPath(root, "", multiEdgeID, version, compression)
	must(t, err)
	must(t, os.MkdirAll(filepath.Dir(path), 0o700))
	source := encodeGeneration(t, compression, append([]string{multiEdgeHeader(version)}, rows...))
	must(t, os.WriteFile(path, source, 0o600))
	return path, source
}

// readGenerationRows decodes a published generation back into its JSON rows.
func readGenerationRows(t *testing.T, path string, compression JsonlCompression) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	must(t, err)
	plain := data
	if compression == CompressionZstd {
		scan, err := ScanZstdFrames(data, 0)
		must(t, err)
		var decoded bytes.Buffer
		for _, frame := range scan.Frames {
			chunk, err := DecompressZstdFrame(data[frame.Start:frame.End])
			must(t, err)
			decoded.Write(chunk)
		}
		plain = decoded.Bytes()
	}
	lines := strings.Split(strings.TrimSuffix(string(plain), "\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return nil
	}
	return lines
}

// multiEdgeVisible renders DSH's `{role, content}` projection of one message.
func multiEdgeVisible(message llm.Message) string {
	parts := make([]string, len(message.Content))
	for index, block := range message.Content {
		parts[index] = string(block.Type) + ":" + block.Text
	}
	return message.Role + "[" + strings.Join(parts, ";") + "]"
}

func multiEdgeMessages(t *testing.T, events []session.SessionEvent, header session.SessionHeader, upto int) []string {
	t.Helper()
	restored, err := session.RestoreSession(multiEdgeID, events[:upto], header, 0, session.SeedSharedFrozen, nil)
	must(t, err)
	messages, err := restored.DeriveMessages()
	must(t, err)
	out := make([]string, 0, len(messages))
	for _, message := range messages {
		out = append(out, multiEdgeVisible(message))
	}
	return out
}

type multiEdgeReadResult struct {
	header  session.SessionHeader
	events  []session.SessionEvent
	cut     session.SessionLogOffset
	handle  *JsonlSessionHandle
	readErr error
}

func multiEdgeRead(t *testing.T, persistence *JsonlSessionPersistence, access sessionpersistence.SessionAccess) multiEdgeReadResult {
	t.Helper()
	handle, err := persistence.Open(bg, multiEdgeID, access)
	must(t, err)
	reader := handle.(*JsonlSessionHandle)
	read, err := handle.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	must(t, handle.Close())
	return multiEdgeReadResult{header: reader.header, events: read.Events, cut: reader.InheritedEventCount()}
}

// assertMultiEdgeMigration pins DSH's assertMigrated() facts.
func assertMultiEdgeMigration(t *testing.T, result multiEdgeReadResult) {
	t.Helper()
	header, events, cut := result.header, result.events, result.cut
	if header.Version != session.SessionFormatVersion || header.ID != multiEdgeID || header.CreatedAt != 1 ||
		header.ParentSession != "parent" || !header.IsSeeded {
		t.Fatalf("migrated header %+v", header)
	}
	if len(events) != 23 {
		t.Fatalf("migrated %d events", len(events))
	}
	for index, event := range events {
		if event.ToObject().At("seq") != float64(index) {
			t.Fatalf("event %d has seq %v", index, event.ToObject().At("seq"))
		}
	}

	// The packed assistant chunks collapse into one assistant/message at seq 6
	// whose stream keeps the original chunk times.
	var assistants []string
	for _, event := range events {
		object := event.ToObject()
		if strings.HasPrefix(object.At("type").(string), "assistant/") {
			assistants = append(assistants, sf.Stringify(object))
		}
	}
	if len(assistants) != 1 {
		t.Fatalf("assistant rows %v", assistants)
	}
	for _, fragment := range []string{
		`"type":"assistant/message"`, `"seq":6`, `"time":108`, `"surfaceOp":"append"`,
		`"message":{"id":"hello","role":"assistant","content":[{"type":"text","text":"hello"}],"source":{"kind":"model","provider":"mock","model":"mock"}}`,
		`"stream":[{"type":"text-chunks","time0":104,"index":0,"dt":[1,1],"texts":["he","l","lo"]},{"type":"chunk","time":107,"chunk":{"type":"finish","reason":{"kind":"stop"}}}]`,
	} {
		if !strings.Contains(assistants[0], fragment) {
			t.Fatalf("assistant row %s misses %s", assistants[0], fragment)
		}
	}

	// Every system prompt change becomes a replacement of the previous one.
	type systemRow struct {
		seq        int
		surfaceOp  string
		contentLen int
		prompt     string
	}
	var systems []systemRow
	for _, event := range events {
		object := event.ToObject()
		if object.At("type") != "system/message" {
			continue
		}
		data, _ := sf.AsObject(object.At("data"))
		message, _ := sf.AsObject(data.At("message"))
		content, _ := sf.AsArray(message.At("content"))
		row := systemRow{seq: int(object.At("seq").(float64)), surfaceOp: sf.Stringify(object.At("surfaceOp")), contentLen: len(content)}
		if len(content) == 1 {
			block, _ := sf.AsObject(content[0])
			row.prompt, _ = block.At("text").(string)
		}
		systems = append(systems, row)
	}
	wantSystems := []systemRow{
		{seq: 2, surfaceOp: `"append"`, contentLen: 0},
		{seq: 4, surfaceOp: `{"op":"replace","startSeq":2,"endSeq":2}`, contentLen: 1, prompt: "seed prompt"},
		{seq: 13, surfaceOp: `{"op":"replace","startSeq":4,"endSeq":4}`, contentLen: 1, prompt: "changed prompt"},
	}
	if len(systems) != len(wantSystems) {
		t.Fatalf("system rows %+v", systems)
	}
	for index := range wantSystems {
		if systems[index] != wantSystems[index] {
			t.Fatalf("system row %d = %+v, want %+v", index, systems[index], wantSystems[index])
		}
	}

	// The shadowed range, the command source and the title references shift by
	// the collapsed rows.
	prune := sf.Stringify(events[15].ToObject())
	if !strings.Contains(prune, `"type":"compaction/prune"`) || !strings.Contains(prune, `"shadowedRange":{"start":3,"end":6}`) ||
		!strings.Contains(prune, `"shadowedSeqs":[3,6]`) {
		t.Fatalf("prune row %s", prune)
	}
	summary := sf.Stringify(events[16].ToObject())
	if !strings.Contains(summary, `"surfaceOp":{"op":"replace","startSeq":3,"endSeq":6}`) ||
		!strings.Contains(summary, `"sourceEventSeqs":[3,6]`) {
		t.Fatalf("summary row %s", summary)
	}
	if done := sf.Stringify(events[18].ToObject()); !strings.Contains(done, `"sourceEventSeq":16`) {
		t.Fatalf("command/done %s", done)
	}
	if title := sf.Stringify(events[19].ToObject()); !strings.Contains(title, `"messageSeqs":[3,12]`) {
		t.Fatalf("title %s", title)
	}

	if cut != 9 {
		t.Fatalf("inherited cut %d", cut)
	}
	if endSeed := sf.Stringify(events[9].ToObject()); !strings.Contains(endSeed, `"type":"session/end-seed"`) ||
		!strings.Contains(endSeed, `"inherited":true`) {
		t.Fatalf("seed end marker %s", endSeed)
	}

	// The three prompts see the seed system, then the changed system, then the
	// summary replacement.
	want := [][]string{
		{"system[text:seed prompt]", "user[text:question]"},
		{"system[text:changed prompt]", "user[text:question]", "assistant[text:hello]", "user[text:follow-up]"},
		{"system[text:changed prompt]", "user[text:summary]", "user[text:follow-up]"},
	}
	var requestSeqs []int
	for _, event := range events {
		if event.ToObject().At("type") == "request/header" {
			requestSeqs = append(requestSeqs, int(event.ToObject().At("seq").(float64)))
		}
	}
	if len(requestSeqs) != 3 {
		t.Fatalf("prompt rows %v", requestSeqs)
	}
	for index, seq := range requestSeqs {
		if got := multiEdgeMessages(t, events, header, seq+1); !slices.Equal(got, want[index]) {
			t.Fatalf("prompt %d (seq %d) messages %v, want %v", index, seq, got, want[index])
		}
	}
	if got := multiEdgeMessages(t, events, header, len(events)); !slices.Equal(got, want[2]) {
		t.Fatalf("final messages %v", got)
	}

	// The seeded handle owns everything from the cut and appends its own end
	// marker on the first live write; the restored session reports the cut.
	restored, err := session.RestoreSession(multiEdgeID, events, header, cut, session.SeedSharedFrozen, nil)
	must(t, err)
	if restored.InheritedEventCount() != cut {
		t.Fatalf("restored cut %d", restored.InheritedEventCount())
	}
	for index, event := range restored.OwnEvents() {
		if int(event.ToObject().At("seq").(float64)) != int(cut)+index {
			t.Fatalf("own event %d at seq %v", index, event.ToObject().At("seq"))
		}
	}
	own := restored.OwnEvents()
	if len(own) != len(events)-int(cut)+1 {
		t.Fatalf("own events %d", len(own))
	}
	if marker := own[len(own)-1].ToObject(); marker.At("type") != "session/end-seed" ||
		marker.At("seq") != float64(len(events)) || len(sf.Stringify(marker.At("data"))) != 2 {
		t.Fatalf("own seed marker %s", sf.Stringify(marker))
	}
}

func TestMultiEdgePublicationPublishesOnlyTheCurrentGeneration(t *testing.T) {
	for _, version := range []int{0, 1} {
		for _, compression := range []JsonlCompression{CompressionNone, CompressionZstd} {
			t.Run(fmt.Sprintf("v%d-%s", version, compression), func(t *testing.T) {
				root := t.TempDir()
				path, source := seedMultiEdge(t, root, version, compression, multiEdgeRows())
				dir := filepath.Dir(path)
				backend := newTestBackend(t, root, compression)
				persistence := backend.Persistence.(*JsonlSessionPersistence)

				prepared := multiEdgeRead(t, persistence, sessionpersistence.AccessRead)
				assertMultiEdgeMigration(t, prepared)
				must(t, persistence.Flush(bg))
				if current, _ := os.ReadFile(path); !bytes.Equal(current, source) {
					t.Fatal("read changed the historical generation")
				}
				if names := generationNames(t, dir); !slices.Equal(names, []string{filepath.Base(path)}) {
					t.Fatalf("read published %v", names)
				}

				written := multiEdgeRead(t, persistence, sessionpersistence.AccessWrite)
				assertMultiEdgeMigration(t, written)
				if !persistencetest.EqualEvents(written.events, prepared.events) || written.cut != prepared.cut {
					t.Fatal("write open differs from the prepared read")
				}
				backend.Dispose()

				successor := filepath.Join(dir, logName(session.SessionFormatVersion, compression))
				names := generationNames(t, dir)
				want := []string{filepath.Base(path), filepath.Base(successor)}
				slices.Sort(names)
				slices.Sort(want)
				if !slices.Equal(names, want) {
					t.Fatalf("published files %v", names)
				}
				published := readGenerationRows(t, successor, compression)
				if len(published) != 1+len(prepared.events) {
					t.Fatalf("published %d rows", len(published))
				}
				headerValue, err := sf.ParseJSON([]byte(published[0]))
				must(t, err)
				wantHeader := sf.NewObject("type", "session", "version", float64(4), "id", "multi-edge-seeded",
					"createdAt", float64(1), "parentSession", "parent", "delegationDepth", float64(0), "isSeeded", true)
				if !sf.DeepEqual(headerValue, wantHeader) {
					t.Fatalf("published header %s", published[0])
				}
				for index, event := range prepared.events {
					if published[index+1] != sf.Stringify(event.ToObject()) {
						t.Fatalf("published row %d: %s", index, published[index+1])
					}
				}
				if current, _ := os.ReadFile(path); !bytes.Equal(current, source) {
					t.Fatal("write open changed the historical generation")
				}
				publishedBytes, _ := os.ReadFile(successor)

				// An independent instance reads the published V4 natively and does
				// not repeat the composition.
				reopened := newTestBackend(t, root, compression)
				defer reopened.Dispose()
				reopenedPersistence := reopened.Persistence.(*JsonlSessionPersistence)
				native := multiEdgeRead(t, reopenedPersistence, sessionpersistence.AccessRead)
				assertMultiEdgeMigration(t, native)
				if !persistencetest.EqualEvents(native.events, prepared.events) || native.cut != prepared.cut {
					t.Fatal("the published generation reads differently")
				}
				repeated := multiEdgeRead(t, reopenedPersistence, sessionpersistence.AccessWrite)
				if !persistencetest.EqualEvents(repeated.events, prepared.events) || repeated.cut != prepared.cut {
					t.Fatal("the published write open reads differently")
				}
				must(t, reopenedPersistence.Flush(bg))
				if again, _ := os.ReadFile(successor); !bytes.Equal(again, publishedBytes) {
					t.Fatal("reopening changed the published generation")
				}
				if current, _ := os.ReadFile(path); !bytes.Equal(current, source) {
					t.Fatal("reopening changed the historical generation")
				}
			})
		}
	}
}

func TestMultiEdgePublicationRepreparesAfterSourceDrift(t *testing.T) {
	for _, version := range []int{0, 1} {
		for _, compression := range []JsonlCompression{CompressionNone, CompressionZstd} {
			t.Run(fmt.Sprintf("v%d-%s", version, compression), func(t *testing.T) {
				root := t.TempDir()
				path, source := seedMultiEdge(t, root, version, compression, multiEdgeRows())
				dir := filepath.Dir(path)
				backend := newTestBackend(t, root, compression)
				persistence := backend.Persistence.(*JsonlSessionPersistence)

				prepared := multiEdgeRead(t, persistence, sessionpersistence.AccessRead)
				assertMultiEdgeMigration(t, prepared)
				stored := persistence.memoGet(multiEdgeID)
				if stored == nil || stored.status != "prepared" || stored.publication == nil {
					t.Fatalf("no prepared plan: %+v", stored)
				}

				// A provider append lands after the identity the preparation
				// captured. The prepared plan must refuse to publish rather than
				// write the outdated history.
				tail := `{"type":"feedback/record","seq":24,"time":124,"data":{"text":"arrived after preparation"}}`
				appended := encodeGeneration(t, compression, []string{tail})
				file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
				must(t, err)
				_, err = file.Write(appended)
				must(t, err)
				must(t, file.Close())
				changed, _ := os.ReadFile(path)
				if !bytes.Equal(changed, append(append([]byte{}, source...), appended...)) {
					t.Fatal("the append fixture did not extend the generation")
				}
				if _, err := stored.publication.Publish(); err == nil || !strings.Contains(err.Error(), "changed") {
					t.Fatalf("stale publication: %v", err)
				}
				if names := generationNames(t, dir); !slices.Equal(names, []string{filepath.Base(path)}) {
					t.Fatalf("refused publication wrote %v", names)
				}
				if current, _ := os.ReadFile(path); !bytes.Equal(current, changed) {
					t.Fatal("the refused publication changed the source")
				}

				// The retry re-prepares the populated history and includes the
				// appended tail as the next seq.
				persistence.memoDelete(multiEdgeID)
				retried := multiEdgeRead(t, persistence, sessionpersistence.AccessWrite)
				if retried.cut != prepared.cut || len(retried.events) != len(prepared.events)+1 {
					t.Fatalf("retried cut %d events %d", retried.cut, len(retried.events))
				}
				last := retried.events[len(retried.events)-1].ToObject()
				if last.At("type") != "feedback/record" || last.At("seq") != float64(23) {
					t.Fatalf("retried tail %s", sf.Stringify(last))
				}
				if !persistencetest.EqualEvents(retried.events[:len(prepared.events)], prepared.events) {
					t.Fatal("retried events differ from the prepared ones")
				}
				successor := filepath.Join(dir, logName(session.SessionFormatVersion, compression))
				published := readGenerationRows(t, successor, compression)
				if len(published) != 1+len(retried.events) {
					t.Fatalf("published %d rows", len(published))
				}
				if published[len(published)-1] != sf.Stringify(last) {
					t.Fatalf("published tail %s", published[len(published)-1])
				}
				names := generationNames(t, dir)
				want := []string{filepath.Base(path), filepath.Base(successor)}
				slices.Sort(names)
				slices.Sort(want)
				if !slices.Equal(names, want) {
					t.Fatalf("retried files %v", names)
				}
				backend.Dispose()

				reopened := newTestBackend(t, root, compression)
				defer reopened.Dispose()
				native := multiEdgeRead(t, reopened.Persistence.(*JsonlSessionPersistence), sessionpersistence.AccessRead)
				if native.cut != prepared.cut || !persistencetest.EqualEvents(native.events, retried.events) {
					t.Fatal("the retried generation reads differently")
				}
				if current, _ := os.ReadFile(path); !bytes.Equal(current, changed) {
					t.Fatal("reopening changed the source")
				}
			})
		}
	}
}

func TestMultiEdgePublicationRefusesALatePromptOutsideAStep(t *testing.T) {
	for _, version := range []int{0, 1} {
		for _, compression := range []JsonlCompression{CompressionNone, CompressionZstd} {
			t.Run(fmt.Sprintf("v%d-%s", version, compression), func(t *testing.T) {
				root := t.TempDir()
				path, source := seedMultiEdge(t, root, version, compression, multiEdgeRefusedRows())
				dir := filepath.Dir(path)
				backend := newTestBackend(t, root, compression)
				defer backend.Dispose()
				persistence := backend.Persistence.(*JsonlSessionPersistence)
				for _, access := range []sessionpersistence.SessionAccess{
					sessionpersistence.AccessRead, sessionpersistence.AccessWrite,
					sessionpersistence.AccessRead, sessionpersistence.AccessWrite,
				} {
					_, err := persistence.Open(bg, multiEdgeID, access)
					var unsupported *sessionpersistence.SessionFormatUnsupportedError
					if err == nil || !errors.As(err, &unsupported) || !strings.Contains(err.Error(), "outside an open step") {
						t.Fatalf("%s open: %v", access, err)
					}
					must(t, persistence.Flush(bg))
					if current, _ := os.ReadFile(path); !bytes.Equal(current, source) {
						t.Fatal("refusal changed the generation")
					}
					if names := generationNames(t, dir); !slices.Equal(names, []string{filepath.Base(path)}) {
						t.Fatalf("refusal published %v", names)
					}
				}
			})
		}
	}
}
