// Port of DSH session-persistence-jsonl/tests/migration-refusal.spec.ts:
// durable EOF refusals preserve historical generations, never fall back from
// the selected generation, and never publish a successor; a native artifact's
// structural corruption is classified as corruption rather than format
// unsupported.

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
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

const refusalQuestion = `{"id":"question","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"Read the saved migration audit."}]}`

// releasedPrefix is a released V3 prefix whose system message still carries
// plugin attribution (current V4 producers write source kind system-prompt).
var releasedV3Prefix = []string{
	`{"type":"turn/start","data":{"turn":1}}`,
	`{"type":"step/start","data":{"turn":1,"step":1}}`,
	`{"type":"system/message","surfaceOp":"append","data":{"turn":1,"step":1,"message":{"id":"native-system","role":"system","source":{"kind":"plugin","plugin":"@deepseek-ai/dsh-system-prompt"},"content":[{"type":"text","text":"Inspect the durable audit."}]}}}`,
	`{"type":"user/message","data":` + refusalQuestion + `,"surfaceOp":"append"}`,
	`{"type":"request/header","data":{"header":{"config":{"provider":"historical","model":"historical-model"}},"reason":"initial"}}`,
}

var nativeV4Prefix = []string{
	`{"type":"turn/start","data":{"turn":1}}`,
	`{"type":"step/start","data":{"turn":1,"step":1}}`,
	`{"type":"system/message","surfaceOp":"append","data":{"turn":1,"step":1,"message":{"id":"native-system","role":"system","source":{"kind":"system-prompt"},"content":[{"type":"text","text":"Inspect the durable audit."}]}}}`,
	`{"type":"user/message","data":` + refusalQuestion + `,"surfaceOp":"append"}`,
	`{"type":"request/header","data":{"header":{"config":{"provider":"historical","model":"historical-model"}},"reason":"initial"}}`,
}

// storeGeneration lays out one stored generation: a header line, every row
// but the last, then the final row in its own complete frame (never a torn
// compressed suffix).
func storeGeneration(t *testing.T, root string, version int, compression JsonlCompression, rows []string) string {
	t.Helper()
	path, err := GenerationLogPath(root, "", "migration-refusal", version, compression)
	must(t, err)
	encode := func(seq int, row string) []byte {
		return []byte(fmt.Sprintf("{\"seq\":%d,\"time\":%d,%s\n", seq, 1001+seq, row[1:]))
	}
	header := []byte(fmt.Sprintf(`{"type":"session","version":%d,"id":"migration-refusal","createdAt":1000,"isSeeded":false,"delegationDepth":0}`, version) + "\n")
	var body []byte
	for seq, row := range rows {
		body = append(body, encode(seq, row)...)
	}
	var last []byte
	if len(rows) > 0 {
		last = encode(len(rows)-1, rows[len(rows)-1])
		body = body[:len(body)-len(last)]
	}
	chunks := [][]byte{header, body, last}
	var data []byte
	if compression == CompressionNone {
		data = slices.Concat(chunks...)
	} else {
		for _, chunk := range chunks {
			if len(chunk) > 0 {
				data = append(data, CompressZstdFrame(chunk)...)
			}
		}
	}
	must(t, os.MkdirAll(filepath.Dir(path), 0o700))
	must(t, os.WriteFile(path, data, 0o600))
	return path
}

// expectUnsupportedOpen requires every access to refuse with DSH's message and
// location, leaving the source generation byte-identical and unpublished.
func expectUnsupportedOpen(t *testing.T, backend persistencetest.ContractBackendInstance, path, message string) {
	t.Helper()
	original := identityOf(t, path)
	for _, access := range []sessionpersistence.SessionAccess{sessionpersistence.AccessRead, sessionpersistence.AccessWrite} {
		_, err := backend.Persistence.Open(bg, "migration-refusal", access)
		if err == nil {
			t.Fatalf("%s open succeeded", access)
		}
		var unsupported *sessionpersistence.SessionFormatUnsupportedError
		if !errors.As(err, &unsupported) {
			t.Fatalf("%s open: %T %v", access, err, err)
		}
		if !strings.Contains(err.Error(), message) || !strings.Contains(err.Error(), "raw log: "+path) {
			t.Fatalf("%s message %q lacks %q", access, err.Error(), message)
		}
		if unsupported.Location == nil || unsupported.Location.Kind != "jsonl" || unsupported.Location.Path != path {
			t.Fatalf("%s location %+v", access, unsupported.Location)
		}
		if after := identityOf(t, path); !bytes.Equal(after.bytes, original.bytes) || after.modUTC != original.modUTC {
			t.Fatalf("%s changed the source generation", access)
		}
	}
	// Only the source generation remains (plus the release's lock file).
	if after := generationFiles(t, filepath.Dir(path)); len(after) != 1 {
		t.Fatalf("generations %v", after)
	}
}

func TestMigrationRefusalV3WatermarkClaimingV4(t *testing.T) {
	for _, compression := range []JsonlCompression{CompressionNone, CompressionZstd} {
		t.Run(string(compression), func(t *testing.T) {
			root := t.TempDir()
			marker := `{"type":"session-log-deepseek/delivery-accepted","data":{"sessionId":"migration-refusal","throughSeq":0,"sessionFormatVersion":4}}`
			path := storeGeneration(t, root, 3, compression, append(slices.Clone(releasedV3Prefix), marker))
			backend := newTestBackend(t, root, compression)
			defer backend.Dispose()
			expectUnsupportedOpen(t, backend, path, "format v3 delivery marker claims target format v4; source v3 artifact remains unchanged")
		})
	}
}

func TestMigrationRefusalUnknownRequiredV3Type(t *testing.T) {
	root := t.TempDir()
	row := fmt.Sprintf(`{"type":"developer/message","surfaceOp":"append","data":{"turn":1,"step":1,"message":{"id":"invalid-v3","role":"developer","source":{"kind":"tool-registry"},"content":[]}}}`)
	path := storeGeneration(t, root, 3, CompressionNone, append(slices.Clone(releasedV3Prefix), row))
	backend := newTestBackend(t, root, CompressionNone)
	defer backend.Dispose()
	expectUnsupportedOpen(t, backend, path,
		fmt.Sprintf(`format v3 contains unknown event type "developer/message" at seq %d`, len(releasedV3Prefix)))
}

func TestMigrationRefusalOwnV3DeferLoadingToolDefinition(t *testing.T) {
	root := t.TempDir()
	request := `{"type":"request/header","data":{"header":{"config":{"provider":"historical","model":"historical-model"},"tools":[{"name":"example","description":"Saved tool definition.","parameters":{"type":"object"},"deferLoading":false}]},"reason":"change"}}`
	path := storeGeneration(t, root, 3, CompressionNone, append(slices.Clone(releasedV3Prefix), request))
	backend := newTestBackend(t, root, CompressionNone)
	defer backend.Dispose()
	expectUnsupportedOpen(t, backend, path,
		fmt.Sprintf("format v3 request/header at seq %d.header.tools[0] contains deferLoading, which is only defined in V4", len(releasedV3Prefix)))
}

func TestMigrationRefusalV3NestedToolResult(t *testing.T) {
	root := t.TempDir()
	rows := append(slices.Clone(releasedV3Prefix),
		`{"type":"assistant/message","surfaceOp":"append","data":{"turn":1,"step":1,"stream":[],"message":{"id":"assistant","role":"assistant","source":{"kind":"model","provider":"historical","model":"historical-model"},"content":[{"type":"tool-call","id":"outer-call","name":"example","arguments":"{}"}]}}}`,
		`{"type":"tool/call","data":{"turn":1,"step":1,"callId":"outer-call","name":"example","arguments":"{}"}}`,
		`{"type":"tool/result","surfaceOp":"append","data":{"turn":1,"step":1,"message":{"id":"result","role":"user","source":{"kind":"tool","callId":"outer-call"},"content":[{"type":"tool-result","toolCallId":"outer-call","isError":false,"content":[{"type":"tool-result","toolCallId":"nested-call","isError":true,"content":[{"type":"text","text":"inner failure"}]}]}]}}}`,
	)
	path := storeGeneration(t, root, 3, CompressionNone, rows)
	backend := newTestBackend(t, root, CompressionNone)
	defer backend.Dispose()
	expectUnsupportedOpen(t, backend, path, "contains a nested tool-result unsupported by this converter")
}

func TestMigrationRefusalV3WatermarkClaimingV5IsRetained(t *testing.T) {
	root := t.TempDir()
	marker := `{"type":"session-log-deepseek/delivery-accepted","data":{"sessionId":"migration-refusal","throughSeq":0,"sessionFormatVersion":5}}`
	path := storeGeneration(t, root, 3, CompressionNone, append(slices.Clone(releasedV3Prefix), marker))
	original := identityOf(t, path)
	backend := newTestBackend(t, root, CompressionNone)
	defer backend.Dispose()
	reader, err := backend.Persistence.Open(bg, "migration-refusal", sessionpersistence.AccessRead)
	must(t, err)
	defer reader.Close()
	read, err := reader.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	last := read.Events[len(read.Events)-1].ToObject()
	if last.At("type") != "session-log-deepseek/delivery-accepted" {
		t.Fatalf("watermark retained: %s", last.At("type"))
	}
	if after := identityOf(t, path); !bytes.Equal(after.bytes, original.bytes) {
		t.Fatal("read changed the source generation")
	}
}

func TestMigrationRefusalNativeOrphanToolResultIsCorruption(t *testing.T) {
	root := t.TempDir()
	rows := append(slices.Clone(nativeV4Prefix),
		`{"type":"tool/result","surfaceOp":"append","data":{"turn":1,"step":1,"message":{"id":"orphan","role":"tool","toolCallId":"missing","source":{"kind":"tool","callId":"missing"},"content":[{"type":"text","text":"orphan result"}]}}}`,
	)
	path := storeGeneration(t, root, session.SessionFormatVersion, CompressionNone, rows)
	original := identityOf(t, path)
	backend := newTestBackend(t, root, CompressionNone)
	defer backend.Dispose()
	for _, access := range []sessionpersistence.SessionAccess{sessionpersistence.AccessRead, sessionpersistence.AccessWrite} {
		_, err := backend.Persistence.Open(bg, "migration-refusal", access)
		var corruption *sessionpersistence.SessionPersistenceCorruptionError
		if !errors.As(err, &corruption) {
			t.Fatalf("%s open: %T %v", access, err, err)
		}
		if !strings.Contains(err.Error(), "advertised tool lifecycle") {
			t.Fatalf("%s message %q", access, err.Error())
		}
		if after := identityOf(t, path); !bytes.Equal(after.bytes, original.bytes) {
			t.Fatalf("%s changed the source generation", access)
		}
	}
	if after := generationFiles(t, filepath.Dir(path)); len(after) != 1 {
		t.Fatalf("generations %v", after)
	}
}
