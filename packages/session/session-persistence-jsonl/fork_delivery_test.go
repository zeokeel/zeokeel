// Port of DSH session-persistence-jsonl/tests/fork-delivery.spec.ts: a fork's
// history keeps the parent's delivery marker ownership without requiring the
// parent artifact, and a delivery marker that names another Session or points
// past its marker refuses both accesses without touching the file.

package sessionpersistencejsonl

import (
	"bytes"
	"os"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

type forkDeliveryFixture struct {
	store       *session.SessionStore
	persistence *JsonlSessionPersistence
	root        string
}

func newForkDeliveryFixture(t *testing.T, compression JsonlCompression) *forkDeliveryFixture {
	t.Helper()
	root := t.TempDir()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	if _, err := ctx.Plugin(session.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Plugin(Plugin{}, map[string]any{"root": root, "compression": string(compression)}); err != nil {
		t.Fatal(err)
	}
	store, ok := ctx.Get(session.Key)
	if !ok {
		t.Fatal("sessions service missing")
	}
	persistence, ok := ctx.Get(sessionpersistence.Key)
	if !ok {
		t.Fatal("sessionPersistence service missing")
	}
	return &forkDeliveryFixture{store: store, persistence: persistence.(*JsonlSessionPersistence), root: root}
}

// delivered marks a Session as delivered through its first turn.
func delivered(t *testing.T, sess *session.Session) {
	t.Helper()
	start, err := sess.Append("turn/start", map[string]any{"turn": 1}, nil)
	must(t, err)
	_, err = sess.Append("turn/end", map[string]any{"turn": 1, "reason": map[string]any{"kind": "completed"}}, nil)
	must(t, err)
	_, err = sess.Append("session-log-deepseek/delivery-accepted", map[string]any{
		"sessionId": string(sess.ID()), "sessionFormatVersion": 4, "throughSeq": float64(start.ToObject().At("seq").(float64)),
	}, nil)
	must(t, err)
}

// persist writes the Session's current history as its JSONL generation.
func (f *forkDeliveryFixture) persist(t *testing.T, sess *session.Session) (string, []byte) {
	t.Helper()
	cut := sess.InheritedEventCount()
	handle, err := f.persistence.Create(bg, sess.Header(), &sessionpersistence.SessionPersistenceCreateOptions{InheritedEventCount: &cut})
	must(t, err)
	must(t, handle.Append(bg, sess.SnapshotEvents(0, -1)))
	must(t, handle.Close())
	path, err := GenerationLogPath(f.root, "", sess.ID(), session.SessionFormatVersion, f.persistence.compression)
	must(t, err)
	bytes, err := os.ReadFile(path)
	must(t, err)
	return path, bytes
}

func TestForkDeliveryRestoresForkHistory(t *testing.T) {
	for _, compression := range []JsonlCompression{CompressionNone, CompressionZstd} {
		for _, kind := range []string{"ordinary", "nested", "subagent", "legacy"} {
			t.Run(string(compression)+"-"+kind, func(t *testing.T) {
				f := newForkDeliveryFixture(t, compression)
				source, err := f.store.Create(cordis.Root(), "source", nil)
				must(t, err)
				delivered(t, source)
				ordinary, err := f.store.Fork(cordis.Root(), source, nil, "ordinary")
				must(t, err)
				var child *session.Session
				switch kind {
				case "ordinary":
					child = ordinary
				case "nested":
					child, err = f.store.Fork(cordis.Root(), ordinary, nil, "nested")
					must(t, err)
				default:
					cut := session.SessionLogOffset(source.Seq())
					meta := &session.SessionHeaderMeta{ParentSession: source.ID(), IsSeeded: true}
					if kind == "subagent" {
						meta.Origin = session.OriginSubagent
					}
					child, err = f.store.Create(cordis.Root(), session.SessionID(kind), &session.CreateSessionOptions{
						Seed:                source.SnapshotEvents(0, -1),
						InheritedEventCount: &cut,
						Meta:                meta,
					})
					must(t, err)
				}
				path, stored := f.persist(t, child)
				for _, access := range []sessionpersistence.SessionAccess{sessionpersistence.AccessRead, sessionpersistence.AccessWrite} {
					handle, err := f.persistence.Open(bg, child.ID(), access)
					must(t, err)
					read, err := handle.Read(bg, 0, sessionpersistence.ReadAll)
					must(t, err)
					restored, err := session.RestoreSession(child.ID(), read.Events, handle.Header(), handle.InheritedEventCount(), session.SeedSharedFrozen, nil)
					must(t, err)
					if !persistencetest.EqualEvents(restored.SnapshotEvents(0, -1), child.SnapshotEvents(0, -1)) {
						t.Fatal("restored history differs from the fork")
					}
					if restored.InheritedEventCount() != child.InheritedEventCount() {
						t.Fatalf("restored cut %d, want %d", restored.InheritedEventCount(), child.InheritedEventCount())
					}
					wantParent := session.SessionID("")
					if kind == "subagent" || kind == "legacy" {
						wantParent = source.ID()
					}
					if restored.Header().ParentSession != wantParent {
						t.Fatalf("restored parent %q, want %q", restored.Header().ParentSession, wantParent)
					}
					must(t, handle.Close())
					if current, _ := os.ReadFile(path); !bytes.Equal(current, stored) {
						t.Fatalf("%s access changed the generation", access)
					}
				}
			})
		}
	}
}

func TestForkDeliveryRefusesInvalidMarkers(t *testing.T) {
	for _, compression := range []JsonlCompression{CompressionNone, CompressionZstd} {
		for _, damage := range []string{"foreign-own", "invalid-through", "inherited-through"} {
			t.Run(string(compression)+"-"+damage, func(t *testing.T) {
				f := newForkDeliveryFixture(t, compression)
				source, err := f.store.Create(cordis.Root(), "source", nil)
				must(t, err)
				delivered(t, source)
				target := source
				if damage != "inherited-through" {
					target, err = f.store.Fork(cordis.Root(), source, nil, "child")
					must(t, err)
				}
				sessionID := string(target.ID())
				through := float64(target.Seq())
				if damage == "foreign-own" {
					sessionID = string(source.ID())
					through = 0
				}
				_, err = target.Append("session-log-deepseek/delivery-accepted", map[string]any{
					"sessionId": sessionID, "sessionFormatVersion": 4, "throughSeq": through,
				}, nil)
				must(t, err)
				child := target
				if damage == "inherited-through" {
					child, err = f.store.Fork(cordis.Root(), source, nil, "")
					must(t, err)
				}
				path, stored := f.persist(t, child)
				for _, access := range []sessionpersistence.SessionAccess{sessionpersistence.AccessRead, sessionpersistence.AccessWrite} {
					_, err := f.persistence.Open(bg, child.ID(), access)
					want := "wrong Session"
					if damage != "foreign-own" {
						want = "throughSeq must precede"
					}
					if err == nil || !strings.Contains(err.Error(), want) {
						t.Fatalf("%s open: %v", access, err)
					}
					if current, _ := os.ReadFile(path); !bytes.Equal(current, stored) {
						t.Fatalf("%s access changed the generation", access)
					}
				}
			})
		}
	}
}
