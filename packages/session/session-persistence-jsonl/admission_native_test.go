// Port of three more DSH admission specs:
//   - tests/native-source-admission.spec.ts: a producer-owned queued message
//     source kind is validated before any handle is exposed, even when the
//     event is marked ignorable, while an unknown external source keeps its JSON
//     metadata verbatim;
//   - tests/native-developer-admission.spec.ts: developer/message relationships
//     (open step, historical header binding, name-only tool additions) are
//     enforced by native JSONL reads before stored data is exposed;
//   - tests/system-rebuild-admission.spec.ts: deferred system replacements
//     survive native reads under the released step rules, and every interrupted
//     cleanup prefix is accepted while a replacement outside its step is not.
//
// Each case writes the generation on disk and drives a real read/write open
// through the mounted plugin, as the specs do.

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

// expectEventLines decodes stored event envelopes into expected events.
func expectEventLines(t *testing.T, lines ...string) []session.SessionEvent {
	t.Helper()
	out := make([]session.SessionEvent, 0, len(lines))
	for _, line := range lines {
		value, err := sf.ParseJSON([]byte(line))
		must(t, err)
		event, err := session.EventFromValue(value)
		must(t, err)
		out = append(out, event)
	}
	return out
}

// openAdmissionGeneration opens the stored generation for one access and runs
// read once for a read access, mirroring the specs' `open(...).then(handle =>
// handle.read())` shape.
func openAdmissionGeneration(t *testing.T, root string, id session.SessionID, compression JsonlCompression, access sessionpersistence.SessionAccess) ([]session.SessionEvent, error) {
	t.Helper()
	backend := newTestBackend(t, root, compression)
	defer backend.Dispose()
	handle, err := backend.Persistence.Open(bg, id, access)
	if err != nil {
		return nil, err
	}
	defer func() { _ = handle.Close() }()
	if access == sessionpersistence.AccessRead {
		result, err := handle.Read(bg, 0, sessionpersistence.ReadAll)
		if err != nil {
			return nil, err
		}
		return result.Events, nil
	}
	return nil, nil
}

// TestNativeSourceAdmissionRefusesMalformedQueuedSource is DSH's "refuses
// malformed queued source %s before exposing a handle": a producer-owned source
// kind is never accepted from disk, with or without the ignorable marker.
func TestNativeSourceAdmissionRefusesMalformedQueuedSource(t *testing.T) {
	const id = session.SessionID("native-source-admission")
	sources := []string{`null`, `{}`, `[]`, `{"kind":""}`, `{"kind":1}`}
	for _, compression := range []JsonlCompression{CompressionNone, CompressionZstd} {
		for _, access := range []sessionpersistence.SessionAccess{sessionpersistence.AccessRead, sessionpersistence.AccessWrite} {
			for _, source := range sources {
				t.Run(string(compression)+"/"+string(access)+"/"+source, func(t *testing.T) {
					root := t.TempDir()
					for _, ignorable := range []bool{false, true} {
						header := `{"type":"session","version":4,"id":"native-source-admission","createdAt":1,"delegationDepth":0,"isSeeded":false}`
						marker := ""
						if ignorable {
							marker = `,"ignorable":true`
						}
						event := `{"type":"agent/inbox/spliced","seq":0,"time":1` + marker + `,"data":{"target":"next-turn","start":0,"inserted":[{"id":"input","role":"user","source":` + source + `,"content":[{"type":"text","text":"queued"}]}]}}`
						original := encodeGeneration(t, compression, []string{header, event})
						path, dir := storeAdmissionGeneration(t, root, id, 4, compression, original)

						_, err := openAdmissionGeneration(t, root, id, compression, access)
						if err == nil {
							t.Fatalf("ignorable=%t accepted a malformed queued source", ignorable)
						}
						var corrupt *sessionpersistence.SessionPersistenceCorruptionError
						if !errors.As(err, &corrupt) {
							t.Fatalf("open error %v (%T), want SessionPersistenceCorruptionError", err, err)
						}
						if !strings.Contains(err.Error(), "producer-owned source kind") {
							t.Fatalf("open error %q, want the producer-owned-source wording", err.Error())
						}
						after, err := os.ReadFile(path)
						must(t, err)
						if !bytes.Equal(after, original) {
							t.Fatalf("access changed the generation")
						}
						if names := generationNames(t, dir); len(names) != 1 {
							t.Fatalf("access published beside the source: %v", names)
						}
					}
				})
			}
		}
	}
}

// TestNativeSourceAdmissionPreservesExternalAttribution is DSH's "preserves
// external attribution and own JSON metadata without a producer installed" and
// "leaves unknown ignorable queued payloads opaque".
func TestNativeSourceAdmissionPreservesExternalAttribution(t *testing.T) {
	const id = session.SessionID("native-source-admission")
	for _, compression := range []JsonlCompression{CompressionNone, CompressionZstd} {
		for _, tc := range []struct {
			name  string
			event string
		}{
			{
				name:  "external attribution",
				event: `{"type":"agent/inbox/spliced","seq":0,"time":1,"data":{"target":"next-turn","start":0,"inserted":[{"id":"input","role":"user","source":{"kind":"external-producer","__proto__":{"retain":true},"metadata":{"count":1}},"content":[{"type":"text","text":"queued"}]}]}}`,
			},
			{
				name:  "unknown ignorable payload",
				event: `{"type":"external/inbox","seq":0,"time":1,"ignorable":true,"data":{"inserted":[{"id":"input","role":"user","source":null,"content":[]}]}}`,
			},
		} {
			t.Run(string(compression)+"/"+tc.name, func(t *testing.T) {
				root := t.TempDir()
				header := `{"type":"session","version":4,"id":"native-source-admission","createdAt":1,"delegationDepth":0,"isSeeded":false}`
				original := encodeGeneration(t, compression, []string{header, tc.event})
				path, _ := storeAdmissionGeneration(t, root, id, 4, compression, original)

				for _, access := range []sessionpersistence.SessionAccess{sessionpersistence.AccessRead, sessionpersistence.AccessWrite} {
					events, err := openAdmissionGeneration(t, root, id, compression, access)
					must(t, err)
					if access != sessionpersistence.AccessRead {
						continue
					}
					want := expectEventLines(t, tc.event)
					if !persistencetest.EqualEvents(events, want) {
						t.Fatalf("%s access read %v, want %v", access, events, want)
					}
					data, err := sf.MarshalJS(events[0].Data)
					must(t, err)
					if tc.name == "external attribution" {
						for _, member := range []string{`"kind":"external-producer"`, `"__proto__":{"retain":true}`, `"metadata":{"count":1}`} {
							if !strings.Contains(string(data), member) {
								t.Fatalf("retained payload %s lost %s", data, member)
							}
						}
					}
				}
				after, err := os.ReadFile(path)
				must(t, err)
				if !bytes.Equal(after, original) {
					t.Fatalf("access changed the generation")
				}
			})
		}
	}
}

// developerGenerationLines lays out DSH's native-developer-admission history:
// a turn with a system head, its request/header, and one developer event.
func developerGenerationLines(developer string, corruptPrefix bool) []string {
	lines := []string{
		`{"type":"session","version":4,"id":"native-developer-admission","createdAt":1,"delegationDepth":0,"isSeeded":false}`,
		`{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`,
		`{"type":"step/start","seq":1,"time":2,"data":{"turn":1,"step":1}}`,
		`{"type":"system/message","seq":2,"time":3,"surfaceOp":"append","data":{"turn":1,"step":1,"message":{"id":"system","role":"system","source":{"kind":"system-prompt"},"content":[{"type":"text","text":"System"}]}}}`,
		`{"type":"request/header","seq":3,"time":4,"data":{"reason":"initial","header":{"config":{"provider":"test","model":"test"},"tools":[{"name":"search","description":"Historical","parameters":{}}]}}}`,
	}
	if corruptPrefix {
		lines = append(lines, `{invalid json}`)
	}
	return append(lines, developer)
}

// TestNativeDeveloperAdmissionPreservesValidDeveloperEvents is DSH's "preserves
// an empty developer node and additional metadata on a valid open step" and
// "reads name-only additions bound to their historical header".
func TestNativeDeveloperAdmissionPreservesValidDeveloperEvents(t *testing.T) {
	const id = session.SessionID("native-developer-admission")
	base := func(content string, extra ...string) string {
		ignorable := ""
		for _, member := range extra {
			ignorable = member
		}
		return `{"type":"developer/message","seq":4,"time":5` + ignorable + `,"surfaceOp":"append","data":{"turn":1,"step":1,"message":{"id":"developer","role":"developer","source":{"kind":"tool-registry"},"content":` + content + `,"extra":{"retained":true}}}}`
	}
	cases := []struct {
		name  string
		event string
	}{
		{"empty developer node", base(`[]`)},
		{"empty developer node ignorable", base(`[]`, `,"ignorable":true`)},
		{
			"name-only additions",
			`{"type":"developer/message","seq":4,"time":5,"surfaceOp":"append","data":{"turn":1,"step":1,"headerSeq":3,"message":{"id":"developer","role":"developer","source":{"kind":"tool-registry"},"content":[{"type":"tool-removal","toolName":"old"},{"type":"tool-addition","toolName":"search"}],"extra":{"retained":true}}}}`,
		},
	}
	for _, compression := range []JsonlCompression{CompressionNone, CompressionZstd} {
		for _, access := range []sessionpersistence.SessionAccess{sessionpersistence.AccessRead, sessionpersistence.AccessWrite} {
			for _, tc := range cases {
				t.Run(string(compression)+"/"+string(access)+"/"+tc.name, func(t *testing.T) {
					root := t.TempDir()
					original := encodeGeneration(t, compression, developerGenerationLines(tc.event, false))
					path, _ := storeAdmissionGeneration(t, root, id, 4, compression, original)

					events, err := openAdmissionGeneration(t, root, id, compression, access)
					must(t, err)
					if access == sessionpersistence.AccessRead {
						want := expectEventLines(t, developerGenerationLines(tc.event, false)[1:]...)
						if !persistencetest.EqualEvents(events, want) {
							t.Fatalf("read events %v, want %v", events, want)
						}
					}
					after, err := os.ReadFile(path)
					must(t, err)
					if !bytes.Equal(after, original) {
						t.Fatalf("access changed the generation")
					}
				})
			}
		}
	}
}

// TestNativeDeveloperAdmissionRefusesInvalidBindings is DSH's "refuses invalid
// historical schema binding" and "refuses malformed known ignorable developer
// data even after a corrupt row".
func TestNativeDeveloperAdmissionRefusesInvalidBindings(t *testing.T) {
	const id = session.SessionID("native-developer-admission")
	addition := func(headerSeq int, toolName string) string {
		return `{"type":"developer/message","seq":4,"time":5,"surfaceOp":"append","data":{"turn":1,"step":1,"headerSeq":` + itoaTest(headerSeq) + `,"message":{"id":"developer","role":"developer","source":{"kind":"tool-registry"},"content":[{"type":"tool-addition","toolName":"` + toolName + `"}]}}}`
	}
	cases := []struct {
		name  string
		event string
		want  string
	}{
		{"headerSeq 0", addition(0, "search"), "earlier request/header"},
		{"headerSeq 4", addition(4, "search"), "must name an earlier event"},
		{"absent tool", addition(3, "absent"), "exactly one tool"},
		{
			"inline definition",
			`{"type":"developer/message","seq":4,"time":5,"ignorable":true,"surfaceOp":"append","data":{"turn":1,"step":1,"message":{"id":"developer","role":"developer","source":{"kind":"tool-registry"},"content":[{"type":"tool-addition","toolName":"search","tool":null}]}}}`,
			"omit inline tool definitions",
		},
	}
	for _, compression := range []JsonlCompression{CompressionNone, CompressionZstd} {
		for _, access := range []sessionpersistence.SessionAccess{sessionpersistence.AccessRead, sessionpersistence.AccessWrite} {
			for _, tc := range cases {
				t.Run(string(compression)+"/"+string(access)+"/"+tc.name, func(t *testing.T) {
					root := t.TempDir()
					original := encodeGeneration(t, compression, developerGenerationLines(tc.event, tc.name == "inline definition"))
					path, dir := storeAdmissionGeneration(t, root, id, 4, compression, original)

					_, err := openAdmissionGeneration(t, root, id, compression, access)
					if err == nil || !strings.Contains(err.Error(), tc.want) {
						t.Fatalf("open error %v, want %q", err, tc.want)
					}
					after, err := os.ReadFile(path)
					must(t, err)
					if !bytes.Equal(after, original) {
						t.Fatalf("access changed the generation")
					}
					if names := generationNames(t, dir); len(names) != 1 {
						t.Fatalf("access published beside the source: %v", names)
					}
				})
			}
		}
	}
}

// TestNativeDeveloperAdmissionRefusesOutOfPlaceDeveloperEvents is DSH's "refuses
// a developer event with $name without rewriting the generation".
func TestNativeDeveloperAdmissionRefusesOutOfPlaceDeveloperEvents(t *testing.T) {
	const id = session.SessionID("native-developer-admission")
	cases := []struct {
		name  string
		event string
		want  string
	}{
		{
			"mismatched step",
			`{"type":"developer/message","seq":4,"time":5,"surfaceOp":"append","data":{"turn":1,"step":2,"message":{"id":"developer","role":"developer","source":{"kind":"tool-registry"},"content":[]}}}`,
			"open turn and step",
		},
		{
			"protected system head",
			`{"type":"developer/message","seq":4,"time":5,"surfaceOp":{"op":"replace","startSeq":2,"endSeq":2},"sourceEventSeqs":[2],"data":{"turn":1,"step":1,"message":{"id":"developer","role":"developer","source":{"kind":"tool-registry"},"content":[]}}}`,
			"protected system head",
		},
	}
	for _, compression := range []JsonlCompression{CompressionNone, CompressionZstd} {
		for _, access := range []sessionpersistence.SessionAccess{sessionpersistence.AccessRead, sessionpersistence.AccessWrite} {
			for _, tc := range cases {
				t.Run(string(compression)+"/"+string(access)+"/"+tc.name, func(t *testing.T) {
					root := t.TempDir()
					original := encodeGeneration(t, compression, developerGenerationLines(tc.event, false))
					path, dir := storeAdmissionGeneration(t, root, id, 4, compression, original)

					_, err := openAdmissionGeneration(t, root, id, compression, access)
					if err == nil || !strings.Contains(err.Error(), tc.want) {
						t.Fatalf("open error %v, want %q", err, tc.want)
					}
					var corrupt *sessionpersistence.SessionPersistenceCorruptionError
					if !errors.As(err, &corrupt) {
						t.Fatalf("open error %v (%T), want SessionPersistenceCorruptionError", err, err)
					}
					after, err := os.ReadFile(path)
					must(t, err)
					if !bytes.Equal(after, original) {
						t.Fatalf("access changed the generation")
					}
					if names := generationNames(t, dir); len(names) != 1 {
						t.Fatalf("access published beside the source: %v", names)
					}
				})
			}
		}
	}
}

// systemRebuildHistory is DSH's system-rebuild-admission history: deferred
// system replacements (step 3) rewriting the step-2 head and the step-3
// retirements, behind a compaction checkpoint.
func systemRebuildHistory() []string {
	return []string{
		`{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`,
		`{"type":"step/start","seq":1,"time":2,"data":{"turn":1,"step":1}}`,
		`{"type":"system/message","seq":2,"time":3,"surfaceOp":"append","data":{"turn":1,"step":1,"message":{"id":"A0","role":"system","content":[{"type":"text","text":"A applies"}],"source":{"kind":"system-prompt","sections":[{"name":"A","order":0,"state":"active","contentIndex":0}]}}}}`,
		`{"type":"user/message","seq":3,"time":4,"surfaceOp":"append","data":{"id":"old input","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"old input"}]}}`,
		`{"type":"step/end","seq":4,"time":5,"data":{"turn":1,"step":1}}`,
		`{"type":"turn/end","seq":5,"time":6,"data":{"turn":1,"reason":{"kind":"completed"}}}`,
		`{"type":"turn/start","seq":6,"time":7,"data":{"turn":2}}`,
		`{"type":"step/start","seq":7,"time":8,"data":{"turn":2,"step":1}}`,
		`{"type":"system/message","seq":8,"time":9,"surfaceOp":"append","data":{"turn":2,"step":1,"message":{"id":"A1","role":"system","content":[{"type":"text","text":"A changes"}],"source":{"kind":"system-prompt","sections":[{"name":"A","order":0,"state":"active","contentIndex":0}]}}}}`,
		`{"type":"system/message","seq":9,"time":10,"surfaceOp":"append","data":{"turn":2,"step":1,"message":{"id":"retire-A","role":"system","content":[{"type":"text","text":"A retired"}],"source":{"kind":"system-prompt","sections":[{"name":"A","order":0,"state":"retired","noticeIndex":[0]}]}}}}`,
		`{"type":"user/message","seq":10,"time":11,"surfaceOp":"append","data":{"id":"retained tail","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"retained tail"}]}}`,
		`{"type":"step/end","seq":11,"time":12,"data":{"turn":2,"step":1}}`,
		`{"type":"turn/end","seq":12,"time":13,"data":{"turn":2,"reason":{"kind":"completed"}}}`,
		`{"type":"compaction/start","seq":13,"time":14,"data":{"compactionId":"compact","turn":null}}`,
		`{"type":"compaction/summary","seq":14,"time":15,"data":{"compactionId":"compact","summary":[{"type":"text","text":"summary"}],"shadowedRange":{"start":3,"end":3},"shadowedSeqs":[3],"shadowedTokenCount":10,"provider":"test","model":"test"}}`,
		`{"type":"user/message","seq":15,"time":16,"surfaceOp":{"op":"replace","startSeq":3,"endSeq":3},"sourceEventSeqs":[3,13,14],"data":{"id":"summary","role":"user","source":{"kind":"compact-checkpoint","compactionId":"compact"},"content":[{"type":"text","text":"summary"}]}}`,
		`{"type":"compaction/end","seq":16,"time":17,"data":{"compactionId":"compact","turn":null}}`,
		`{"type":"turn/start","seq":17,"time":18,"data":{"turn":3}}`,
		`{"type":"step/start","seq":18,"time":19,"data":{"turn":3,"step":1}}`,
		`{"type":"system/message","seq":19,"time":20,"surfaceOp":{"op":"replace","startSeq":8,"endSeq":8},"sourceEventSeqs":[8],"data":{"turn":3,"step":1,"message":{"id":"clear-update","role":"system","content":[],"source":{"kind":"system-prompt","reset":true,"sections":[]}}}}`,
		`{"type":"system/message","seq":20,"time":21,"surfaceOp":{"op":"replace","startSeq":9,"endSeq":9},"sourceEventSeqs":[9],"data":{"turn":3,"step":1,"message":{"id":"clear-retirement","role":"system","content":[],"source":{"kind":"system-prompt","reset":true,"sections":[]}}}}`,
		`{"type":"system/message","seq":21,"time":22,"surfaceOp":{"op":"replace","startSeq":2,"endSeq":2},"sourceEventSeqs":[2],"data":{"turn":3,"step":1,"message":{"id":"rebuilt","role":"system","content":[],"source":{"kind":"system-prompt","reset":true,"sections":[]}}}}`,
		`{"type":"step/end","seq":22,"time":23,"data":{"turn":3,"step":1}}`,
		`{"type":"turn/end","seq":23,"time":24,"data":{"turn":3,"reason":{"kind":"completed"}}}`,
	}
}

// TestSystemRebuildAdmissionReopensDeferredReplacements is DSH's "reopens
// individual system replacements under the released step rules".
func TestSystemRebuildAdmissionReopensDeferredReplacements(t *testing.T) {
	const id = session.SessionID("native-system-rebuild")
	history := systemRebuildHistory()
	for _, compression := range []JsonlCompression{CompressionNone, CompressionZstd} {
		for _, access := range []sessionpersistence.SessionAccess{sessionpersistence.AccessRead, sessionpersistence.AccessWrite} {
			t.Run(string(compression)+"/"+string(access), func(t *testing.T) {
				root := t.TempDir()
				lines := append([]string{`{"type":"session","version":4,"id":"native-system-rebuild","createdAt":1,"delegationDepth":0,"isSeeded":false}`}, history...)
				original := encodeGeneration(t, compression, lines)
				path, _ := storeAdmissionGeneration(t, root, id, 4, compression, original)

				events, err := openAdmissionGeneration(t, root, id, compression, access)
				must(t, err)
				if access == sessionpersistence.AccessRead {
					want := expectEventLines(t, history...)
					if !persistencetest.EqualEvents(events, want) {
						t.Fatalf("read events %d, want the stored %d", len(events), len(want))
					}
				}
				after, err := os.ReadFile(path)
				must(t, err)
				if !bytes.Equal(after, original) {
					t.Fatalf("access changed the generation")
				}
			})
		}
	}
}

// TestSystemRebuildAdmissionAcceptsInterruptedPrefixes is DSH's "accepts every
// interrupted cleanup prefix and rejects a replacement outside its step": each
// truncation of the history opens, while a cleanup replacement moved out of its
// step is refused.
func TestSystemRebuildAdmissionAcceptsInterruptedPrefixes(t *testing.T) {
	const id = session.SessionID("native-system-rebuild")
	history := systemRebuildHistory()
	for end := 19; end <= len(history); end++ {
		root := t.TempDir()
		lines := append([]string{`{"type":"session","version":4,"id":"native-system-rebuild","createdAt":1,"delegationDepth":0,"isSeeded":false}`}, history[:end]...)
		storeAdmissionGeneration(t, root, id, 4, CompressionNone, encodeGeneration(t, CompressionNone, lines))
		if _, err := openAdmissionGeneration(t, root, id, CompressionNone, sessionpersistence.AccessRead); err != nil {
			t.Fatalf("prefix of %d events refused: %v", end, err)
		}
	}

	// The step-3 replacement of seq 19 is moved before its step opened.
	idle := append(append([]string{}, history[:17]...),
		`{"type":"system/message","seq":17,"time":18,"surfaceOp":{"op":"replace","startSeq":8,"endSeq":8},"sourceEventSeqs":[8],"data":{"turn":3,"step":1,"message":{"id":"clear-update","role":"system","content":[],"source":{"kind":"system-prompt","reset":true,"sections":[]}}}}`)
	for _, compression := range []JsonlCompression{CompressionNone, CompressionZstd} {
		for _, access := range []sessionpersistence.SessionAccess{sessionpersistence.AccessRead, sessionpersistence.AccessWrite} {
			t.Run(string(compression)+"/"+string(access), func(t *testing.T) {
				root := t.TempDir()
				lines := append([]string{`{"type":"session","version":4,"id":"native-system-rebuild","createdAt":1,"delegationDepth":0,"isSeeded":false}`}, idle...)
				original := encodeGeneration(t, compression, lines)
				path, _ := storeAdmissionGeneration(t, root, id, 4, compression, original)

				_, err := openAdmissionGeneration(t, root, id, compression, access)
				if err == nil || !strings.Contains(err.Error(), "open turn and step") {
					t.Fatalf("open error %v, want the open-turn-and-step refusal", err)
				}
				after, err := os.ReadFile(path)
				must(t, err)
				if !bytes.Equal(after, original) {
					t.Fatalf("access changed the generation")
				}
			})
		}
	}
}
