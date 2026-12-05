// Port of two admission specs: DSH
// session-persistence-jsonl/tests/current-event-admission.spec.ts (unknown
// required current-format metadata at EOF must be refused without truncating a
// provider append; ignorable obsolete tool kinds survive scanning and append)
// and tests/retired-content-admission.spec.ts (a released tool-result wrapper
// is refused before migration publication, for V3 as unsupported and for V4 as
// corruption, leaving the only generation byte-identical; an unknown ignorable
// payload keeps its opaque identity instead of being interpreted).
//
// Both write the generation on disk and drive real opens, as the specs do.

package sessionpersistencejsonl

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

// storeGeneration writes bytes as one generation of id and returns its path
// and directory.
func storeAdmissionGeneration(t *testing.T, root string, id session.SessionID, version int, compression JsonlCompression, bytes []byte) (string, string) {
	t.Helper()
	path, err := GenerationLogPath(root, "", id, version, compression)
	must(t, err)
	must(t, os.MkdirAll(filepath.Dir(path), 0o700))
	must(t, os.WriteFile(path, bytes, 0o600))
	return path, filepath.Dir(path)
}

// generationNames lists the directory ignoring the lease file.
func generationNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	must(t, err)
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.Name() == LeaseFilename {
			continue
		}
		out = append(out, entry.Name())
	}
	return out
}

// encodeGeneration renders header + rows for the given compression.
func encodeGeneration(t *testing.T, compression JsonlCompression, lines []string) []byte {
	t.Helper()
	var out bytes.Buffer
	if compression == CompressionNone {
		for _, line := range lines {
			out.WriteString(line)
			out.WriteByte('\n')
		}
		return out.Bytes()
	}
	for _, line := range lines {
		out.Write(CompressZstdFrame([]byte(line + "\n")))
	}
	return out.Bytes()
}

// TestCurrentEventAdmissionRefusesUnknownRequiredMetadata is DSH's
// "refuses unknown required metadata %j without truncating a provider append":
// an unknown type carrying append/sourceEventSeqs metadata must be refused by
// both accesses, and the generation must keep its exact bytes and inode.
func TestCurrentEventAdmissionRefusesUnknownRequiredMetadata(t *testing.T) {
	for _, metadata := range []string{`"surfaceOp":"append"`, `"sourceEventSeqs":[]`} {
		t.Run(metadata, func(t *testing.T) {
			const id = session.SessionID("current-admission")
			root := t.TempDir()
			header := `{"type":"session","version":4,"id":"current-admission","createdAt":1000,"isSeeded":false,"delegationDepth":0}`
			event := `{"type":"future/required","seq":0,"time":1,"data":{},` + metadata + `}`
			original := encodeGeneration(t, CompressionNone, []string{header, event})
			path, _ := storeAdmissionGeneration(t, root, id, 4, CompressionNone, original)
			before, err := os.Stat(path)
			must(t, err)

			for _, access := range []sessionpersistence.SessionAccess{sessionpersistence.AccessRead, sessionpersistence.AccessWrite} {
				backend := newTestBackend(t, root, CompressionNone)
				handle, err := backend.Persistence.Open(bg, id, access)
				if err == nil {
					if access == sessionpersistence.AccessRead {
						_, err = handle.Read(bg, 0, sessionpersistence.ReadAll)
					} else {
						err = handle.Append(bg, []session.SessionEvent{
							{Type: "turn/start", Seq: 1, Time: 2, Data: map[string]any{"turn": 1}},
						})
					}
					_ = handle.Close()
				}
				backend.Dispose()
				if err == nil || !strings.Contains(err.Error(), "unknown to this harness and not marked ignorable") {
					t.Fatalf("%s access error: %v", access, err)
				}
				after, err := os.ReadFile(path)
				must(t, err)
				if !bytes.Equal(after, original) {
					t.Fatalf("%s access changed the generation", access)
				}
				info, err := os.Stat(path)
				must(t, err)
				if !os.SameFile(before, info) {
					t.Fatalf("%s access replaced the generation inode", access)
				}
			}
		})
	}
}

// TestCurrentEventAdmissionRetainsIgnorableObsoleteToolKinds is DSH's
// "retains ignorable tool/code-dispatch* through scanning and a provider
// append": the obsolete kinds are ignored but preserved byte for byte, and a
// later append keeps them.
func TestCurrentEventAdmissionRetainsIgnorableObsoleteToolKinds(t *testing.T) {
	for _, eventType := range []string{"tool/code-dispatch-start", "tool/code-dispatch"} {
		t.Run(eventType, func(t *testing.T) {
			const id = session.SessionID("current-admission")
			root := t.TempDir()
			header := `{"type":"session","version":4,"id":"current-admission","createdAt":1000,"isSeeded":false,"delegationDepth":0}`
			start := `{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`
			event := `{"type":"` + eventType + `","seq":1,"time":2,"data":{"rootCallId":"root","parentCallId":"root","subCallId":"child","name":"read","arguments":{}},"ignorable":true}`
			original := encodeGeneration(t, CompressionNone, []string{header, start, event})
			path, _ := storeAdmissionGeneration(t, root, id, 4, CompressionNone, original)

			backend := newTestBackend(t, root, CompressionNone)
			defer backend.Dispose()
			writer, err := backend.Persistence.Open(bg, id, sessionpersistence.AccessWrite)
			must(t, err)
			read, err := writer.Read(bg, 0, sessionpersistence.ReadAll)
			must(t, err)
			if len(read.Events) != 2 {
				t.Fatalf("events %v", persistencetest.Seqs(read.Events))
			}
			if string(read.Events[1].Type) != eventType {
				t.Fatalf("retained type %q", read.Events[1].Type)
			}
			must(t, writer.Append(bg, []session.SessionEvent{
				{Type: "turn/end", Seq: 2, Time: 3, Data: map[string]any{"turn": 1, "reason": map[string]any{"kind": "completed"}}},
			}))
			must(t, writer.Close())

			after, err := os.ReadFile(path)
			must(t, err)
			if !bytes.HasPrefix(after, original) {
				t.Fatalf("the retained obsolete event was rewritten: %q", after)
			}
		})
	}
}

// TestRetiredContentRefusesReleasedToolResultWrapper is DSH's
// "refuses V$version content with corruptPrefix=$corruptPrefix and preserves
// the only generation": V3 is an unsupported-format refusal and V4 (with or
// without a corrupt prefix) a corruption refusal, both naming the released
// wrapper, and neither touches the artifact.
func TestRetiredContentRefusesReleasedToolResultWrapper(t *testing.T) {
	wrapper := `{"type":"tool-result","toolCallId":"retired-call","content":[{"type":"text","text":"result"}]}`
	event := `{"type":"user/message","seq":0,"time":1,"surfaceOp":"append","data":{"id":"user","role":"user","source":{"kind":"user"},"content":[` + wrapper + `]}}`
	for _, compression := range []JsonlCompression{CompressionNone, CompressionZstd} {
		for _, tc := range []struct {
			version       int
			corruptPrefix bool
		}{{3, false}, {4, false}, {4, true}} {
			name := strings.Join([]string{
				string(compression), "v" + itoaTest(tc.version), "corrupt=" + boolText(tc.corruptPrefix),
			}, "-")
			t.Run(name, func(t *testing.T) {
				const id = session.SessionID("retired-content-admission")
				root := t.TempDir()
				header := `{"type":"session","version":` + itoaTest(tc.version) + `,"id":"retired-content-admission","createdAt":1,"delegationDepth":0,"isSeeded":false}`
				lines := []string{header}
				if tc.corruptPrefix {
					lines = append(lines, `{invalid json}`)
				}
				lines = append(lines, event)
				original := encodeGeneration(t, compression, lines)
				path, dir := storeAdmissionGeneration(t, root, id, tc.version, compression, original)
				names := generationNames(t, dir)

				for _, access := range []sessionpersistence.SessionAccess{sessionpersistence.AccessRead, sessionpersistence.AccessWrite} {
					backend := newTestBackend(t, root, compression)
					handle, err := backend.Persistence.Open(bg, id, access)
					if err == nil {
						_ = handle.Close()
					}
					backend.Dispose()
					if err == nil {
						t.Fatalf("%s access accepted a released tool-result wrapper", access)
					}
					if !strings.Contains(err.Error(), "released tool-result wrapper") {
						t.Fatalf("%s access error %v, want the released-wrapper wording", access, err)
					}
					if tc.version == 3 {
						var unsupported *sessionpersistence.SessionFormatUnsupportedError
						if !errors.As(err, &unsupported) {
							t.Fatalf("V3 wrapper refusal %v, want SessionFormatUnsupportedError", err)
						}
					} else {
						var corrupt *sessionpersistence.SessionPersistenceCorruptionError
						if !errors.As(err, &corrupt) {
							t.Fatalf("V4 wrapper refusal %v, want SessionPersistenceCorruptionError", err)
						}
					}
					after, err := os.ReadFile(path)
					must(t, err)
					if !bytes.Equal(after, original) {
						t.Fatalf("%s access changed the generation", access)
					}
					if now := generationNames(t, dir); len(now) != len(names) {
						t.Fatalf("%s access published a generation: %v -> %v", access, names, now)
					}
				}
			})
		}
	}
}

// TestRetiredContentPreservesUnknownIgnorablePayload is DSH's "preserves an
// unknown ignorable V$version payload without interpreting its content": the
// opaque record survives the read as an event of its kind, and the generation
// keeps its bytes. For V3 the migration renames the type to plugin:future/…;
// V4 keeps it verbatim.
func TestRetiredContentPreservesUnknownIgnorablePayload(t *testing.T) {
	for _, version := range []int{3, 4} {
		t.Run("v"+itoaTest(version), func(t *testing.T) {
			const id = session.SessionID("retired-content-admission")
			root := t.TempDir()
			header := `{"type":"session","version":` + itoaTest(version) + `,"id":"retired-content-admission","createdAt":1,"delegationDepth":0,"isSeeded":false}`
			event := `{"type":"future/opaque","seq":0,"time":1,"ignorable":true,"data":{"id":"user","role":"user","source":{"kind":"user"},"content":[]}}`
			original := encodeGeneration(t, CompressionNone, []string{header, event})
			path, _ := storeAdmissionGeneration(t, root, id, version, CompressionNone, original)

			backend := newTestBackend(t, root, CompressionNone)
			defer backend.Dispose()
			// A read prepares without publishing; a write open publishes V4
			// beside the V3 source, which must keep its bytes.
			handle, err := backend.Persistence.Open(bg, id, sessionpersistence.AccessRead)
			must(t, err)
			result, err := handle.Read(bg, 0, sessionpersistence.ReadAll)
			must(t, err)
			must(t, handle.Close())
			if len(result.Events) != 1 {
				t.Fatalf("events %v", persistencetest.Seqs(result.Events))
			}
			want := "future/opaque"
			if version == 3 {
				want = "plugin:future/opaque"
			}
			if got := string(result.Events[0].Type); got != want {
				t.Fatalf("retained type %q, want %q", got, want)
			}
			after, err := os.ReadFile(path)
			must(t, err)
			if !bytes.Equal(after, original) {
				t.Fatalf("read changed the generation")
			}
		})
	}
}

func itoaTest(value int) string { return itoa(value) }

func boolText(value bool) string {
	if value {
		return "true"
	}
	return "false"
}
