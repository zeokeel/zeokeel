// Port of the contract wiring in DSH session-persistence-jsonl/tests/jsonl.spec.ts:
// the shared handle contract runs against both compression modes, with a
// same-root reopen and a physical torn-tail corruptor.

package sessionpersistencejsonl

import (
	"os"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

func newTestBackend(t *testing.T, root string, compression JsonlCompression) persistencetest.ContractBackendInstance {
	t.Helper()
	tracker := NewJsonlBackendTracker(Name)
	persistence, err := NewJsonlSessionPersistence(Config{Root: root, Compression: compression}, tracker, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	return persistencetest.ContractBackendInstance{Persistence: persistence, Dispose: func() {
		if err := tracker.closeAll(); err != nil {
			t.Errorf("dispose: %v", err)
		}
	}}
}

func TestPersistenceContract(t *testing.T) {
	for _, compression := range []JsonlCompression{CompressionNone, CompressionZstd} {
		persistencetest.RunPersistenceContract(t, "jsonl-"+string(compression), func(t *testing.T) persistencetest.ContractBackend {
			root := t.TempDir()
			return persistencetest.ContractBackend{
				ContractBackendInstance: newTestBackend(t, root, compression),
				Reopen:                  func() persistencetest.ContractBackendInstance { return newTestBackend(t, root, compression) },
				CorruptTail: func(id session.SessionID, cwd string) {
					path, err := LogPath(root, cwd, id, compression)
					if err != nil {
						t.Fatal(err)
					}
					file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
					if err != nil {
						t.Fatal(err)
					}
					defer file.Close()
					var tail []byte
					if compression == CompressionZstd {
						frame := CompressZstdFrame([]byte(`{"type":"turn/start","seq":6,"time":9,"data":{"turn":2}}` + "\n"))
						tail = frame[:6]
					} else {
						tail = []byte(`{"type":"turn/start","seq":6,"ti`)
					}
					if _, err := file.Write(tail); err != nil {
						t.Fatal(err)
					}
				},
			}
		})
	}
}
