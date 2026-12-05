// Port of DSH session-persistence-jsonl/tests/content-admission.spec.ts: a V2
// generation whose message content carries an unclassified block kind is
// refused whole (no valid prefix is published), while admitted content survives
// a read, the V4 publication and a fresh reopen byte for byte.
//
// The carriers are the same ones DSH lists: a team queued message, compaction
// summary/rawOutput, PTC dispatch content, and assistant stream block-start /
// block-end for both assistant events.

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

const contentAdmissionHead = `{"type":"session","version":2,"id":"content-admission","createdAt":1000,"isSeeded":false,"delegationDepth":0}`

func contentAdmissionPrefix() []string {
	return []string{
		`{"type":"turn/start","data":{"turn":1}}`,
		`{"type":"step/start","data":{"turn":1,"step":1}}`,
		`{"type":"user/message","surfaceOp":"append","data":{"id":"question","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"Keep tool/code-dispatch and tools-code-mode literal. 图片"}]}}`,
	}
}

// contentAdmissionCarrier is one DSH carrier: the rows that store the block and
// where the classified content lands after the V2→V3/V4 conversion.
type contentAdmissionCarrier struct {
	name       string
	path       string
	rows       func(block string) []string
	targetType string
	targetData func(string) string
}

func contentAdmissionCarriers() []contentAdmissionCarrier {
	text := `{"type":"text","text":"Keep tool/code-dispatch and tools-code-mode literal. 图片"}`
	compaction := `{"compactionId":"compact-1","summary":[` + text + `],"rawOutput":[` + text + `],"llmStreamCall":true,"shadowedRange":{"start":2,"end":2},"shadowedSeqs":[2],"shadowedTokenCount":7,"provider":"historical","model":"historical-model"}`
	toolCall := `{"type":"tool-call","id":"root-call","name":"run_code","arguments":"{\"code\":\"return tools.read({})\"}"}`
	dispatch := `{"rootCallId":"root-call","parentCallId":"root-call","subCallId":"read-call","name":"read","arguments":{"file_path":"audit.txt","opaque":{"type":"future-block","seq":2}}}`
	assistant := func(kind string, stream string) string {
		data := `{"turn":1,"step":1,"stream":` + stream
		if kind == "assistant/message" {
			return `{"type":"assistant/message","surfaceOp":"append","data":` + data + `,"message":{"id":"answer","role":"assistant","content":[` + text + `],"source":{"kind":"model","provider":"historical","model":"historical-model"}}}}`
		}
		return `{"type":"assistant/attempt","data":` + data + `}}`
	}
	streamWithFinish := func(blockStart, blockEnd, finish string) string {
		return `[{"type":"chunk","time":1001,"chunk":{"type":"block-start","index":0,"blockType":` + blockStart + `}},` +
			`{"type":"text-chunks","time0":1002,"index":0,"dt":[],"texts":["Keep tool/code-dispatch and tools-code-mode literal. 图片"]},` +
			`{"type":"chunk","time":1003,"chunk":{"type":"block-end","index":0,"block":` + blockEnd + `}},` +
			`{"type":"chunk","time":1004,"chunk":{"type":"finish","reason":` + finish + `}}]`
	}
	carriers := []contentAdmissionCarrier{{
		name: "team queued message",
		path: "data.message.content[0]",
		rows: func(b string) []string {
			return append(contentAdmissionPrefix(),
				`{"type":"team/message/queued","data":{"version":1,"teamId":"team-1","message":{"id":"queued-1","senderId":"lead","senderName":"lead","targetId":"worker","delivery":"quiet","content":[`+b+`]}}}`)
		},
	}}
	for _, field := range []string{"summary", "rawOutput"} {
		field := field
		carriers = append(carriers, contentAdmissionCarrier{
			name: "compaction " + field,
			path: "data." + field + "[0]",
			rows: func(b string) []string {
				return append(contentAdmissionPrefix(),
					`{"type":"step/end","data":{"turn":1,"step":1}}`,
					`{"type":"compaction/start","data":{"compactionId":"compact-1","turn":1}}`,
					`{"type":"compaction/summary","data":`+strings.Replace(compaction, `"`+field+`":[`+text+`]`, `"`+field+`":[`+b+`]`, 1)+`}`)
			},
			targetData: func(b string) string {
				return strings.Replace(
					strings.Replace(compaction, `"`+field+`":[`+text+`]`, `"`+field+`":[`+b+`]`, 1),
					`"shadowedRange":{"start":2,"end":2},"shadowedSeqs":[2]`,
					`"shadowedRange":{"start":3,"end":3},"shadowedSeqs":[3]`, 1)
			},
		})
	}
	carriers = append(carriers, contentAdmissionCarrier{
		name:       "PTC dispatch content",
		path:       "data.content[0]",
		targetType: "tool/ptc-dispatch",
		rows: func(b string) []string {
			return append(contentAdmissionPrefix(),
				`{"type":"assistant/message","surfaceOp":"append","data":{"turn":1,"step":1,"message":{"id":"calling-assistant","role":"assistant","content":[`+toolCall+`],"source":{"kind":"model","provider":"historical","model":"historical-model"}},"stream":[{"type":"tool-call-chunks","time0":1003,"index":0,"id":"root-call","name":"run_code","dt":[],"args":["{\"code\":\"return tools.read({})\"}"]},{"type":"chunk","time":1004,"chunk":{"type":"finish","reason":{"kind":"tool-calls"}}}]}}`,
				`{"type":"tool/call","data":{"turn":1,"step":1,"callId":"root-call","name":"run_code","arguments":"{\"code\":\"return tools.read({})\"}"}}`,
				`{"type":"tool/code-dispatch-start","data":`+dispatch+`}`,
				`{"type":"tool/code-dispatch","data":`+dispatch[:len(dispatch)-1]+`,"isError":false,"content":[`+b+`]}}`)
		},
	})
	for _, eventType := range []string{"assistant/message", "assistant/attempt"} {
		for _, chunkType := range []string{"block-start", "block-end"} {
			eventType, chunkType := eventType, chunkType
			carriers = append(carriers, contentAdmissionCarrier{
				name: eventType + " " + chunkType,
				path: map[string]string{"block-start": "data.stream[0].chunk.blockType", "block-end": "data.stream[2].chunk.block"}[chunkType],
				rows: func(b string) []string {
					blockType := `"text"`
					blockEnd := text
					if chunkType == "block-start" {
						blockType = blockKindOf(b)
					} else {
						blockEnd = b
					}
					finish := `{"kind":"stop"}`
					if eventType == "assistant/attempt" {
						finish = `{"kind":"error","failure":{"message":"provider ended the attempt","code":"SERVER"}}`
					}
					return append(contentAdmissionPrefix(), assistant(eventType, streamWithFinish(blockType, blockEnd, finish)))
				},
			})
		}
	}
	return carriers
}

// blockKindOf reads the block kind of a content-block JSON object.
func blockKindOf(block string) string {
	value, err := sf.ParseJSON([]byte(block))
	if err != nil {
		panic(err)
	}
	return `"` + value.(*sf.Object).At("type").(string) + `"`
}

// contentAdmissionGeneration renders the stored generation of one carrier.
func contentAdmissionGeneration(t *testing.T, rows []string, compression JsonlCompression) []byte {
	t.Helper()
	lines := []string{contentAdmissionHead}
	for seq, row := range rows {
		lines = append(lines, injectTestSeqTime(row, seq, 1001+seq))
	}
	return encodeGeneration(t, compression, lines)
}

// injectTestSeqTime adds a fixture's seq/time after the leading `{`.
func injectTestSeqTime(row string, seq, at int) string {
	return `{"seq":` + itoaTest(seq) + `,"time":` + itoaTest(at) + `,` + row[1:]
}

func TestContentAdmissionRefusesUnknownBlockKinds(t *testing.T) {
	const id = session.SessionID("content-admission")
	unknown := `{"type":"future-block","seq":2,"text":"Do not discard this content."}`
	for _, carrier := range contentAdmissionCarriers() {
		for _, compression := range []JsonlCompression{CompressionNone, CompressionZstd} {
			for _, access := range []sessionpersistence.SessionAccess{sessionpersistence.AccessRead, sessionpersistence.AccessWrite} {
				carrier, compression, access := carrier, compression, access
				t.Run(carrier.name+"/"+string(compression)+"/"+string(access), func(t *testing.T) {
					root := t.TempDir()
					rows := carrier.rows(unknown)
					tail := rows[len(rows)-1]
					original := contentAdmissionGeneration(t, rows, compression)
					path, dir := storeAdmissionGeneration(t, root, id, 2, compression, original)
					before, err := os.Stat(path)
					must(t, err)

					_, err = openAdmissionGeneration(t, root, id, compression, access)
					if err == nil {
						t.Fatalf("access accepted an unclassified content block")
					}
					var unsupported *sessionpersistence.SessionFormatUnsupportedError
					if !errors.As(err, &unsupported) {
						t.Fatalf("open error %v (%T), want SessionFormatUnsupportedError", err, err)
					}
					tailType := jsonTypeOf(t, tail)
					want := "format v2 " + tailType + " at seq " + itoaTest(len(rows)-1) + " " + carrier.path +
						`: cannot safely transform unclassified message content kind "future-block"` +
						`; source v2 artifact remains unchanged (raw log: ` + path + `)`
					if err.Error() != want {
						t.Fatalf("open error\n %q\nwant\n %q", err.Error(), want)
					}
					after, err := os.ReadFile(path)
					must(t, err)
					if !bytes.Equal(after, original) {
						t.Fatalf("access changed the generation")
					}
					info, err := os.Stat(path)
					must(t, err)
					if !os.SameFile(before, info) {
						t.Fatalf("access replaced the generation inode")
					}
					if names := generationNames(t, dir); len(names) != 1 {
						t.Fatalf("a prefix generation was published: %v", names)
					}
				})
			}
		}
	}
}

func TestContentAdmissionPreservesAdmittedContent(t *testing.T) {
	const id = session.SessionID("content-admission")
	text := `{"type":"text","text":"Keep tool/code-dispatch and tools-code-mode literal. 图片"}`
	for _, carrier := range contentAdmissionCarriers() {
		for _, compression := range []JsonlCompression{CompressionNone, CompressionZstd} {
			carrier, compression := carrier, compression
			t.Run(carrier.name+"/"+string(compression), func(t *testing.T) {
				root := t.TempDir()
				rows := carrier.rows(text)
				tail := rows[len(rows)-1]
				original := contentAdmissionGeneration(t, rows, compression)
				path, dir := storeAdmissionGeneration(t, root, id, 2, compression, original)

				events, err := openAdmissionGeneration(t, root, id, compression, sessionpersistence.AccessRead)
				must(t, err)
				wantTypes := []string{"turn/start", "step/start", "system/message"}
				for _, row := range rows[2:] {
					wantTypes = append(wantTypes, canonicalTypeOf(jsonTypeOf(t, row)))
				}
				if got := eventTypes(events); strings.Join(got, ",") != strings.Join(wantTypes, ",") {
					t.Fatalf("restored types %v, want %v", got, wantTypes)
				}
				last := events[len(events)-1]
				wantTailType := carrier.targetType
				if wantTailType == "" {
					wantTailType = canonicalTypeOf(jsonTypeOf(t, tail))
				}
				if last.Type != wantTailType {
					t.Fatalf("tail type %q, want %q", last.Type, wantTailType)
				}
				wantData := jsonDataOf(t, tail)
				if carrier.targetData != nil {
					wantData = carrier.targetData(text)
				}
				gotData, err := sf.MarshalJS(last.Data)
				must(t, err)
				if string(gotData) != wantData {
					t.Fatalf("tail data\n %s\nwant\n %s", gotData, wantData)
				}
				after, err := os.ReadFile(path)
				must(t, err)
				if !bytes.Equal(after, original) {
					t.Fatalf("read changed the generation")
				}
				if names := generationNames(t, dir); len(names) != 1 {
					t.Fatalf("read published a generation: %v", names)
				}

				// A write open publishes the V4 successor; its bytes decode to the
				// same events, and the V2 source keeps its bytes.
				successor, err := GenerationLogPath(root, "", id, session.SessionFormatVersion, compression)
				must(t, err)
				backend := newTestBackend(t, root, compression)
				writer, err := backend.Persistence.Open(bg, id, sessionpersistence.AccessWrite)
				must(t, err)
				reread, err := writer.Read(bg, 0, sessionpersistence.ReadAll)
				must(t, err)
				if !persistencetest.EqualEvents(reread.Events, events) {
					t.Fatalf("write open events differ from the prepared read")
				}
				must(t, writer.Flush(bg))
				must(t, writer.Close())
				backend.Dispose()

				published, err := os.ReadFile(successor)
				must(t, err)
				decoded := published
				if compression == CompressionZstd {
					decoded = decompressAllFrames(t, published)
				}
				decodedTypes := sessionLogTypes(t, decoded)
				if strings.Join(decodedTypes, ",") != strings.Join(wantTypes, ",") {
					t.Fatalf("published types %v, want %v", decodedTypes, wantTypes)
				}
				after, err = os.ReadFile(path)
				must(t, err)
				if !bytes.Equal(after, original) {
					t.Fatalf("publication changed the source")
				}
				if names := generationNames(t, dir); len(names) != 2 {
					t.Fatalf("generations after publication %v", names)
				}

				fresh, err := openAdmissionGeneration(t, root, id, compression, sessionpersistence.AccessRead)
				must(t, err)
				if !persistencetest.EqualEvents(fresh, events) {
					t.Fatalf("fresh reopen events differ from the prepared read")
				}
				returned, err := os.ReadFile(path)
				must(t, err)
				if !bytes.Equal(returned, original) {
					t.Fatalf("fresh reopen changed the source")
				}
				republished, err := os.ReadFile(successor)
				must(t, err)
				if !bytes.Equal(republished, published) {
					t.Fatalf("fresh reopen changed the published generation")
				}
			})
		}
	}
}

// canonicalTypeOf is the current type of a V2 event type.
func canonicalTypeOf(v2Type string) string {
	switch v2Type {
	case "tool/code-dispatch-start":
		return "tool/ptc-dispatch-start"
	case "tool/code-dispatch":
		return "tool/ptc-dispatch"
	default:
		return v2Type
	}
}

func eventTypes(events []session.SessionEvent) []string {
	out := make([]string, len(events))
	for index, event := range events {
		out[index] = event.Type
	}
	return out
}

func jsonTypeOf(t *testing.T, line string) string {
	t.Helper()
	value, err := sf.ParseJSON([]byte(injectTestSeqTime(line, 0, 0)))
	must(t, err)
	text, ok := value.(*sf.Object).At("type").(string)
	if !ok {
		t.Fatalf("event %s has no type", line)
	}
	return text
}

func jsonDataOf(t *testing.T, line string) string {
	t.Helper()
	value, err := sf.ParseJSON([]byte(injectTestSeqTime(line, 0, 0)))
	must(t, err)
	data, err := sf.MarshalJS(value.(*sf.Object).At("data"))
	must(t, err)
	return string(data)
}

// decompressAllFrames decompresses every complete Zstandard frame.
func decompressAllFrames(t *testing.T, data []byte) []byte {
	t.Helper()
	scan, err := ScanZstdFrames(data, 0)
	must(t, err)
	if scan.TornStart >= 0 {
		t.Fatalf("published generation has a torn frame at %d", scan.TornStart)
	}
	var out bytes.Buffer
	for _, frame := range scan.Frames {
		plaintext, err := DecompressZstdFrame(data[frame.Start:frame.End])
		must(t, err)
		out.Write(plaintext)
	}
	return out.Bytes()
}

// sessionLogTypes decodes a published generation and returns its event types.
func sessionLogTypes(t *testing.T, data []byte) []string {
	t.Helper()
	scan, err := ScanLog(data)
	must(t, err)
	return eventTypes(scan.Events)
}
