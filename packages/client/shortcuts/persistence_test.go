// Port of DSH packages/client/shortcuts/tests/persistence.client.spec.ts.

package shortcuts

import (
	"bytes"
	"encoding/json"
	"errors"
	"log"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
)

type memoryStorage struct {
	mu         sync.Mutex
	raw        *string
	writes     int
	readErrs   []error
	writeHooks []func(string) error
}

func (s *memoryStorage) Read() (*string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.readErrs) > 0 {
		err := s.readErrs[0]
		s.readErrs = s.readErrs[1:]
		return nil, err
	}
	return s.raw, nil
}

func (s *memoryStorage) Write(raw string) error {
	s.mu.Lock()
	s.writes++
	var hook func(string) error
	if len(s.writeHooks) > 0 {
		hook, s.writeHooks = s.writeHooks[0], s.writeHooks[1:]
	}
	s.mu.Unlock()
	if hook != nil {
		return hook(raw)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.raw = &raw
	return nil
}

func (s *memoryStorage) external(raw string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.raw = &raw
}

func (s *memoryStorage) current() *string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.raw
}

type persistenceFixture struct {
	store     *ShortcutPersistence
	storage   *memoryStorage
	mu        sync.Mutex
	published int
	state     ShortcutConfigSnapshot
	panicNext bool
}

func (f *persistenceFixture) snapshot() ShortcutConfigSnapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state
}

func (f *persistenceFixture) publishes() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.published
}

var persistenceBinding = b("KeyJ", ModifierPrimary)

var persistenceDefinitions = []ShortcutDefinition{
	{ID: "test.one", Defaults: map[ShortcutProfile]ShortcutBinding{"desktop:macos": b("KeyB", ModifierPrimary), "desktop:windows": b("KeyB", ModifierPrimary), "desktop:linux": b("KeyB", ModifierPrimary)}},
	{ID: "test.two", Defaults: map[ShortcutProfile]ShortcutBinding{"desktop:macos": b("Comma", ModifierPrimary), "desktop:windows": b("Comma", ModifierPrimary), "desktop:linux": b("Comma", ModifierPrimary)}},
}

var persistenceEdit = ShortcutEdit{Type: EditSet, ID: "test.one", Binding: &persistenceBinding}

func fixture(reread bool) *persistenceFixture {
	f := &persistenceFixture{storage: &memoryStorage{}}
	f.store = NewShortcutPersistence(f.storage, RuntimeDesktop, PlatformWindows, reread, func(snapshot ShortcutConfigSnapshot) {
		f.mu.Lock()
		f.published++
		f.state = snapshot
		boom := f.panicNext
		f.panicNext = false
		f.mu.Unlock()
		if boom {
			panic("subscriber failed")
		}
	})
	f.store.SetDefinitions(persistenceDefinitions)
	return f
}

func mustEdit(t *testing.T, f *persistenceFixture, edit ShortcutEdit, revision ShortcutRevision) ShortcutSaveResult {
	t.Helper()
	result, err := f.store.Edit(edit, revision)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestRejectsUnsupportedWebBinding(t *testing.T) {
	storage := &memoryStorage{}
	store := NewShortcutPersistence(storage, RuntimeWeb, PlatformLinux, false, func(ShortcutConfigSnapshot) {})
	store.SetDefinitions([]ShortcutDefinition{{ID: "test.one", Defaults: map[ShortcutProfile]ShortcutBinding{}}})
	snapshot := store.ReadCurrent()
	result, err := store.Edit(ShortcutEdit{Type: EditSet, ID: "test.one", Binding: ptr(b("KeyB", ModifierControl))}, snapshot.Revision)
	if err != nil || result.Status != SaveConflict || result.Issue != IssueUnsupportedBrowser || !reflect.DeepEqual(result.Conflicts, []ShortcutCommandID{}) {
		t.Fatalf("%#v %v", result, err)
	}
	if storage.writes != 0 {
		t.Fatal("wrote preferences")
	}
}

// publishes a save once and only after durable completion; rejects the competing old revision
func TestPublishesAfterDurableCompletion(t *testing.T) {
	f := fixture(false)
	initial := f.store.ReadCurrent()
	started, release := make(chan struct{}), make(chan struct{})
	f.storage.writeHooks = []func(string) error{func(raw string) error {
		close(started)
		<-release
		f.storage.external(raw)
		return nil
	}}
	first := make(chan ShortcutSaveResult)
	second := make(chan ShortcutSaveResult)
	go func() { r, _ := f.store.Edit(persistenceEdit, initial.Revision); first <- r }()
	<-started
	go func() { r, _ := f.store.Edit(ShortcutEdit{Type: EditResetAll}, initial.Revision); second <- r }()
	before := f.publishes()
	if f.snapshot().Revision != initial.Revision {
		t.Fatal("published before durable completion")
	}
	close(release)
	if r := <-first; r.Status != SaveSaved {
		t.Fatal(r.Status)
	}
	if r := <-second; r.Status != SaveStale {
		t.Fatal(r.Status)
	}
	if f.publishes() != before+1 {
		t.Fatal("published more than once")
	}
	overrides, _ := f.snapshot().Document.Profiles.Get("desktop:windows")
	if got, _ := overrides.Get("test.one"); !reflect.DeepEqual(got, &persistenceBinding) {
		t.Fatal(got)
	}
}

// keeps the previous configuration and revision on write failure, allowing the same draft to retry
func TestWriteFailureRetries(t *testing.T) {
	f := fixture(false)
	initial := f.store.ReadCurrent()
	f.storage.writeHooks = []func(string) error{func(string) error { return errors.New("disk full") }}
	if r := mustEdit(t, f, persistenceEdit, initial.Revision); r.Status != SaveWriteFailed {
		t.Fatal(r.Status)
	}
	if f.snapshot().Revision != initial.Revision || f.storage.current() != nil {
		t.Fatal("state changed on failure")
	}
	if r := mustEdit(t, f, persistenceEdit, initial.Revision); r.Status != SaveSaved {
		t.Fatal(r.Status)
	}
	raw := *f.storage.current()
	want := "{\n  \"schemaVersion\": 2,\n  \"profiles\": {\n    \"desktop:windows\": {\n      \"test.one\": {\n        \"code\": \"KeyJ\",\n        \"modifiers\": [\n          \"primary\"\n        ]\n      }\n    }\n  }\n}\n"
	if raw != want {
		t.Fatalf("raw = %q", raw)
	}
	restarted := fixture(false)
	restarted.storage.external(raw)
	if got := restarted.store.ReadCurrent().Document; !reflect.DeepEqual(got, f.snapshot().Document) {
		t.Fatalf("%#v", got)
	}
}

// retains accepted bindings and original bytes after reading a bad document
func TestRetainsAcceptedAfterBadRead(t *testing.T) {
	for _, raw := range []string{"{broken", `{"schemaVersion":3,"profiles":{}}`} {
		f := fixture(false)
		f.store.ReadCurrent()
		mustEdit(t, f, persistenceEdit, f.snapshot().Revision)
		accepted := f.snapshot().Document
		f.storage.external(raw)
		bad := f.store.ReadCurrent()
		if bad.Status != StatusUnreadable || !reflect.DeepEqual(bad.Document, accepted) {
			t.Fatalf("%s: %#v", raw, bad)
		}
		for _, operation := range []ShortcutEdit{persistenceEdit, {Type: EditResetAll}, {Type: EditReset, ID: "test.one"}} {
			if r := mustEdit(t, f, operation, bad.Revision); r.Status != SaveUnreadable {
				t.Fatal(r.Status)
			}
		}
		if *f.storage.current() != raw {
			t.Fatal("bytes rewritten")
		}
	}
}

// uses defaults on the first bad read and prevents writes until the source becomes readable
func TestFirstBadRead(t *testing.T) {
	f := fixture(false)
	f.storage.readErrs = []error{errors.New("denied")}
	if !f.store.ReadCurrent().UsingDefaults {
		t.Fatal("not using defaults")
	}
	f.storage.readErrs = []error{errors.New("still denied")}
	if f.store.ReadCurrent().Error != SnapshotErrorRead {
		t.Fatal("no read error")
	}
	if r := mustEdit(t, f, ShortcutEdit{Type: EditResetAll}, f.snapshot().Revision); r.Status != SaveUnreadable {
		t.Fatal(r.Status)
	}
	if f.storage.writes != 0 {
		t.Fatal("wrote")
	}
	f.storage.external("{")
	if f.store.ReadCurrent().Error != SnapshotError(DocumentInvalid) {
		t.Fatal("not invalid")
	}
	f.storage.external(`{"schemaVersion":1,"profiles":{}}`)
	if f.store.ReadCurrent().Status != StatusReady {
		t.Fatal("not ready")
	}
}

// rereads before a browser write and requires an explicit review of external updates
func TestRereadBeforeWrite(t *testing.T) {
	f := fixture(true)
	initial := f.store.ReadCurrent()
	f.storage.external(`{"schemaVersion":1,"profiles":{"web:macos":{"sleeping.command":null}}}`)
	if r := mustEdit(t, f, persistenceEdit, initial.Revision); r.Status != SaveStale {
		t.Fatal(r.Status)
	}
	if f.storage.writes != 0 {
		t.Fatal("wrote")
	}
	if r := mustEdit(t, f, persistenceEdit, f.snapshot().Revision); r.Status != SaveSaved {
		t.Fatal(r.Status)
	}
	if got, _ := f.snapshot().Document.Profiles.Get("web:macos"); !reflect.DeepEqual(got, ProfileOverrides{{"sleeping.command", nil}}) {
		t.Fatal(got)
	}
}

// accepts Windows single keys and editing combinations but rejects explicit/default conflicts
func TestWindowsConflicts(t *testing.T) {
	f := fixture(false)
	f.store.ReadCurrent()
	steps := []struct {
		edit ShortcutEdit
		want SaveStatus
	}{
		{ShortcutEdit{Type: EditSet, ID: "test.one", Binding: ptr(b("KeyC", ModifierControl))}, SaveSaved},
		{ShortcutEdit{Type: EditSet, ID: "test.one", Binding: ptr(b("KeyC"))}, SaveSaved},
		{ShortcutEdit{Type: EditSet, ID: "test.one", Binding: ptr(b("Comma", ModifierPrimary))}, SaveConflict},
	}
	for _, step := range steps {
		if r := mustEdit(t, f, step.edit, f.snapshot().Revision); r.Status != step.want {
			t.Fatalf("%v: %s", step.edit, r.Status)
		}
	}
	mustEdit(t, f, persistenceEdit, f.snapshot().Revision)
	if r := mustEdit(t, f, ShortcutEdit{Type: EditSet, ID: "test.two", Binding: &persistenceBinding}, f.snapshot().Revision); !reflect.DeepEqual(r.Conflicts, []ShortcutCommandID{"test.one"}) {
		t.Fatal(r.Conflicts)
	}
	if r := mustEdit(t, f, ShortcutEdit{Type: EditSet, ID: "test.two", Binding: ptr(b("KeyB", ModifierPrimary))}, f.snapshot().Revision); r.Status != SaveSaved {
		t.Fatal(r.Status)
	}
	if r := mustEdit(t, f, ShortcutEdit{Type: EditReset, ID: "test.one"}, f.snapshot().Revision); r.Status != SaveConflict {
		t.Fatal(r.Status)
	}
	if r := mustEdit(t, f, ShortcutEdit{Type: EditResetAll}, f.snapshot().Revision); r.Status != SaveSaved {
		t.Fatal(r.Status)
	}
}

// rejects early/unknown/stale-owner edits and does not publish a late read after disposal
func TestNotReadyAndDisposal(t *testing.T) {
	f := fixture(false)
	if r := mustEdit(t, f, persistenceEdit, f.snapshot().Revision); r.Status != SaveNotReady {
		t.Fatal(r.Status)
	}
	f.store.ReadCurrent()
	if r := mustEdit(t, f, ShortcutEdit{Type: EditSet, ID: "missing.command", Binding: &persistenceBinding}, f.snapshot().Revision); r.Status != SaveNotReady {
		t.Fatal(r.Status)
	}
	f.store.SetDefinitions(nil)
	if r := mustEdit(t, f, persistenceEdit, f.snapshot().Revision); r.Status != SaveNotReady {
		t.Fatal(r.Status)
	}
	f.store.Dispose()
	before := f.publishes()
	f.storage.external("{")
	f.store.ReadCurrent()
	if f.publishes() != before {
		t.Fatal("published after disposal")
	}
}

// continues transactions after a rejected unsupported code and contains subscriber failures
func TestUnsupportedCodeAndSubscriberFailure(t *testing.T) {
	f := fixture(false)
	f.store.ReadCurrent()
	if _, err := f.store.Edit(ShortcutEdit{Type: EditSet, ID: "test.one", Binding: ptr(b("Unidentified", ModifierPrimary))}, f.snapshot().Revision); err == nil || !strings.Contains(err.Error(), "Unsupported") {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)
	f.mu.Lock()
	f.panicNext = true
	f.mu.Unlock()
	result := mustEdit(t, f, persistenceEdit, f.snapshot().Revision)
	if result.Status != SaveSaved {
		t.Fatal(result.Status)
	}
	if !strings.Contains(logs.String(), "Shortcut configuration subscriber failed:") {
		t.Fatal(logs.String())
	}
	if got := f.store.ReadCurrent().Document; !reflect.DeepEqual(got, result.Snapshot.Document) {
		t.Fatal(got)
	}
}

func TestSnapshotWireShape(t *testing.T) {
	snapshot := InitialShortcutConfig()
	encoded, _ := json.Marshal(snapshot)
	want := `{"revision":"` + string(snapshot.Revision) + `","sequence":0,"document":{"schemaVersion":1,"profiles":{}},"status":"loading","error":null,"usingDefaults":true}`
	if string(encoded) != want {
		t.Fatal(string(encoded))
	}
	menu, _ := json.Marshal(DesktopShortcutInput{Revision: "r", Kind: InputMenu, CommandID: "a.b"})
	if string(menu) != `{"revision":"r","kind":"menu","commandId":"a.b"}` {
		t.Fatal(string(menu))
	}
	key, _ := json.Marshal(DesktopShortcutInput{Revision: "r", Kind: InputKeyboard, FrameName: "", Code: "KeyA"})
	if string(key) != `{"revision":"r","kind":"keyboard","frameName":"","code":"KeyA","control":false,"alt":false,"shift":false,"meta":false,"repeat":false}` {
		t.Fatal(string(key))
	}
}
