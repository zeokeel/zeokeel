// Port of DSH packages/storage/storage-domain/tests/domain.spec.ts (selected
// cases), run over the real JSON backend plus a fault-injecting wrapper in
// place of DSH's tests/helpers/memory-backend.ts.

package storagedomain

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/storage/storage"
	storagejson "github.com/zeokeel/zeokeel/packages/storage/storage-json"
)

type Item struct {
	Label string  `json:"label"`
	Count float64 `json:"count"`
}

type Settings struct {
	Theme string `json:"theme"`
}

func itemSchema() Schema {
	return SchemaFunc(func(raw json.RawMessage) (any, error) {
		var probe map[string]any
		if err := json.Unmarshal(raw, &probe); err != nil || probe == nil {
			return nil, errors.New("expected object")
		}
		if _, ok := probe["label"].(string); !ok {
			return nil, errors.New("label: expected string")
		}
		if n, ok := probe["count"].(float64); !ok || n != float64(int64(n)) {
			return nil, errors.New("count: expected int")
		}
		return JSONSchema[Item]().Parse(raw)
	})
}

var spec = MustDefineDomain(DomainSpec{
	Name:    "demo",
	Version: 1,
	Global:  &GlobalSpec{Schema: JSONSchema[Settings](func(s Settings) error { return nil }), Initial: Settings{Theme: "plain"}},
	Tables:  []TableSpec{{Name: "items", ValueSchema: itemSchema()}},
})

// faultyBackend wraps a backend; fail makes the next writes fail with err.
type faultyBackend struct {
	inner storage.StorageBackend
	mu    sync.Mutex
	fail  error
	calls map[string]int
}

func (b *faultyBackend) KV() storage.KvFacet { return b }
func (b *faultyBackend) Close() error        { return b.inner.Close() }
func (b *faultyBackend) Open(d storage.KvUnitDescriptor) (storage.KvUnit, error) {
	unit, err := b.inner.KV().Open(d)
	if err != nil {
		return nil, err
	}
	return &faultyUnit{unit, b}, nil
}

func (b *faultyBackend) check(op string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.calls == nil {
		b.calls = map[string]int{}
	}
	b.calls[op]++
	return b.fail
}

type faultyUnit struct {
	storage.KvUnit
	b *faultyBackend
}

func (u *faultyUnit) PutRecord(table, key string, value any) error {
	if err := u.b.check("put"); err != nil {
		return err
	}
	return u.KvUnit.PutRecord(table, key, value)
}

func (u *faultyUnit) DeleteRecord(table, key string) error {
	if err := u.b.check("delete"); err != nil {
		return err
	}
	return u.KvUnit.DeleteRecord(table, key)
}

func (u *faultyUnit) DeleteRecords(table string, keys []string) error {
	if err := u.b.check("deleteMany"); err != nil {
		return err
	}
	return u.KvUnit.DeleteRecords(table, keys)
}

func (u *faultyUnit) SetGlobal(value any) error {
	if err := u.b.check("global"); err != nil {
		return err
	}
	return u.KvUnit.SetGlobal(value)
}

type testHarness struct {
	ctx      cordis.Context
	hub      *storage.Storage
	backend  *faultyBackend
	facility *DomainFacility
	mu       sync.Mutex
	changes  []DomainChanged
}

func newHarness(t *testing.T, root string, config Config) *testHarness {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	if _, err := ctx.Plugin(storage.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	hub, _ := ctx.Get(storage.Key)
	h := &testHarness{ctx: ctx, hub: hub, backend: &faultyBackend{inner: storagejson.NewJSONStorageBackend(root)}}
	if _, err := hub.Backend.Register("memory", h.backend); err != nil {
		t.Fatal(err)
	}
	if config.Backend == "" {
		config.Backend = "memory"
	}
	h.facility = NewDomainFacility(ctx, config)
	if _, err := hub.Mount(FormName, h.facility); err != nil {
		t.Fatal(err)
	}
	ctx.On(EventChanged, func(args []cordis.Value) cordis.EventResult {
		h.mu.Lock()
		h.changes = append(h.changes, args[0].(DomainChanged))
		h.mu.Unlock()
		return cordis.Continue()
	})
	return h
}

func ok(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func table(t *testing.T, d *Domain, name string) *KvTable {
	t.Helper()
	tbl, err := d.Table(name)
	ok(t, err)
	return tbl
}

func TestDefineDomain(t *testing.T) {
	bad := []DomainSpec{
		{Name: "Bad-Name", Version: 1},
		{Name: "ok", Version: -1},
		{Name: "ok", Version: 1, Tables: []TableSpec{{Name: "Bad Table", ValueSchema: itemSchema()}}},
		{Name: "ok", Version: 1, Global: &GlobalSpec{Schema: JSONSchema[*Settings]()}},
		{Name: "ok", Version: 2, CompatibleVersions: []int{2}},
		{Name: "ok", Version: 2, CompatibleVersions: []int{-1}},
		{Name: "ok", Version: 1, InvalidRecords: "zap"},
		{Name: "ok", Version: 1, Layout: "sideways"},
	}
	wants := []string{"must match", "non-negative integer", "table name", "must not accept null", "below version", "compatibleVersions", "invalidRecords", "layout must be"}
	for i, s := range bad {
		if _, err := DefineDomain(s); err == nil || !strings.Contains(err.Error(), wants[i]) {
			t.Fatalf("%d: %v", i, err)
		}
	}
	d := DescriptorOf(MustDefineDomain(DomainSpec{Name: "ok", Version: 2, CompatibleVersions: []int{0, 1}, Layout: storage.LayoutPerRecord}))
	if fmt.Sprint(d.CompatibleVersions) != "[0 1]" || d.Layout != "per-record" {
		t.Fatal(d)
	}
	if DescriptorOf(spec).CompatibleVersions != nil || !DescriptorOf(spec).HasGlobal {
		t.Fatal("projection")
	}
}

func TestOpenAndReadBack(t *testing.T) {
	root := t.TempDir()
	h := newHarness(t, root, Config{})
	domain, err := h.facility.Open(spec)
	ok(t, err)
	items := table(t, domain, "items")
	ok(t, items.Put("a", Item{"first", 1}))
	if _, err := h.facility.Open(spec); !IsCode(err, CodeAlreadyOpen) {
		t.Fatal(err)
	}
	value, found, err := items.Get("a")
	if err != nil || !found || value.(Item) != (Item{"first", 1}) {
		t.Fatal(value, found, err)
	}
	ok(t, domain.Close())
	// Reopen over the same medium validates and decodes the stored records.
	reopened, err := h.facility.Open(spec)
	ok(t, err)
	typed := TypedTable[Item](table(t, reopened, "items"))
	if v, found, _ := typed.Get("a"); !found || v != (Item{"first", 1}) {
		t.Fatal(v)
	}
	if _, err := reopened.Table("nope"); err == nil || !strings.Contains(err.Error(), "declares no table") {
		t.Fatal(err)
	}
	// The JSON document is DSH's shape.
	text, _ := os.ReadFile(filepath.Join(root, "demo.json"))
	if !strings.Contains(string(text), "\"a\": {\n        \"label\": \"first\",\n        \"count\": 1\n      }") {
		t.Fatal(string(text))
	}
}

func TestRoutingAndFacets(t *testing.T) {
	h := newHarness(t, t.TempDir(), Config{Routes: map[string]string{"demo": "nonexistent"}})
	if _, err := h.facility.Open(spec); !storage.IsCode(err, storage.CodeBackendNotFound) {
		t.Fatal(err)
	}
	h.hub.Backend.Register("nokv", noKV{})
	nokv := NewDomainFacility(h.ctx, Config{Backend: "nokv"})
	if _, err := nokv.Open(spec); !IsCode(err, CodeFacetUnsupported) {
		t.Fatal(err)
	}
	routeless := NewDomainFacility(h.ctx, Config{Backend: "memory"})
	if _, err := routeless.Open(spec); err != nil {
		t.Fatal(err)
	}
}

type noKV struct{}

func (noKV) KV() storage.KvFacet { return nil }
func (noKV) Close() error        { return nil }

func TestInvalidRecords(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "demo.json"), []byte(`{"unit":{"name":"demo","version":1},"global":null,"tables":{"items":{"bad":{"label":"x","count":"NaN"}}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, root, Config{})
	_, err := h.facility.Open(spec)
	var domainErr *DomainError
	if !errors.As(err, &domainErr) || domainErr.Code != CodeInvalidRecord || *domainErr.Detail != (InvalidRecordDetail{"items", "bad"}) {
		t.Fatal(err)
	}
	if err.Error() != "domain 'demo': stored record 'bad' in table 'items' does not match its schema" {
		t.Fatal(err)
	}
	// The failed open released the unit and the name.
	ok(t, os.WriteFile(filepath.Join(root, "demo.json"), []byte(`{"unit":{"name":"demo","version":1},"global":{"theme":42},"tables":{}}`), 0o600))
	_, err = h.facility.Open(spec)
	if !errors.As(err, &domainErr) || *domainErr.Detail != (InvalidRecordDetail{}) || !strings.Contains(err.Error(), "stored global") {
		t.Fatal(err)
	}
	ok(t, os.WriteFile(filepath.Join(root, "demo.json"), []byte(`{"unit":{"name":"demo","version":7},"global":null,"tables":{}}`), 0o600))
	if _, err = h.facility.Open(spec); !storage.IsCode(err, storage.CodeVersionMismatch) {
		t.Fatal(err)
	}
}

func TestBackupAndSkip(t *testing.T) {
	root := t.TempDir()
	salvage := MustDefineDomain(DomainSpec{Name: "salvage", Version: 1, Layout: storage.LayoutPerRecord, InvalidRecords: InvalidRecordsBackupAndSkip,
		Tables: []TableSpec{{Name: "items", ValueSchema: itemSchema()}}})
	dir := filepath.Join(root, "salvage", "items")
	ok(t, os.MkdirAll(dir, 0o700))
	ok(t, os.WriteFile(filepath.Join(dir, "bad.json"), []byte(`{"version":1,"record":{"label":"x","count":"NaN"}}`), 0o600))
	ok(t, os.WriteFile(filepath.Join(dir, "good.json"), []byte(`{"version":1,"record":{"label":"y","count":2}}`), 0o600))
	h := newHarness(t, root, Config{})
	domain, err := h.facility.Open(salvage)
	ok(t, err)
	keys, _ := table(t, domain, "items").Keys()
	if strings.Join(keys, ",") != "good" {
		t.Fatal(keys)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 || !strings.HasPrefix(entries[0].Name(), "bad.json.bak.") {
		t.Fatal(entries)
	}
}

func TestWritesEventsAndChain(t *testing.T) {
	h := newHarness(t, t.TempDir(), Config{})
	domain, err := h.facility.Open(spec)
	ok(t, err)
	items := table(t, domain, "items")
	ok(t, items.Put("n", Item{"n", 0}))
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := items.Update("n", func(current any) any {
				item := current.(Item)
				item.Count++
				return item
			})
			ok(t, err)
		}()
	}
	wg.Wait()
	if v, _, _ := items.Get("n"); v.(Item).Count != 20 {
		t.Fatal(v)
	}
	if _, err := items.Update("missing", func(c any) any { return c }); !IsCode(err, CodeMissingKey) {
		t.Fatal(err)
	}
	if existed, err := items.Delete("missing"); existed || err != nil {
		t.Fatal(existed, err)
	}
	ok(t, items.Put("a", Item{"a", 1}))
	ok(t, items.Put("b", Item{"b", 2}))
	before := h.backend.calls["deleteMany"]
	count, err := items.DeleteMany([]string{"a", "b", "missing", "a"})
	if count != 2 || err != nil || h.backend.calls["deleteMany"] != before+1 {
		t.Fatal(count, err)
	}
	global, err := domain.Global()
	ok(t, err)
	if v, _ := global.Get(); v.(Settings).Theme != "plain" {
		t.Fatal(v)
	}
	ok(t, global.Set(Settings{"dark"}))
	if existed, err := items.Delete("n"); !existed || err != nil {
		t.Fatal(existed, err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	var ops []string
	for _, change := range h.changes {
		ops = append(ops, change.Table+":"+change.Key+":"+change.Operation)
	}
	want := "items:n:put," + strings.Repeat("items:n:put,", 20) + "items:a:put,items:b:put,items:a:deleted,items:b:deleted,::put,items:n:deleted"
	if strings.Join(ops, ",") != want {
		t.Fatal(strings.Join(ops, ","))
	}
}

func TestDurabilityFailureLeavesMemory(t *testing.T) {
	h := newHarness(t, t.TempDir(), Config{})
	domain, err := h.facility.Open(spec)
	ok(t, err)
	items := table(t, domain, "items")
	ok(t, items.Put("a", Item{"a", 1}))
	h.changes = nil
	h.backend.fail = errors.New("disk full")
	if err := items.Put("a", Item{"changed", 2}); err == nil {
		t.Fatal("expected failure")
	}
	if n, err := items.DeleteMany([]string{"a"}); err == nil || n != 0 {
		t.Fatal(n, err)
	}
	global, _ := domain.Global()
	if err := global.Set(Settings{"x"}); err == nil {
		t.Fatal("expected failure")
	}
	if v, _, _ := items.Get("a"); v.(Item).Label != "a" {
		t.Fatal(v)
	}
	if v, _ := global.Get(); v.(Settings).Theme != "plain" {
		t.Fatal(v)
	}
	if len(h.changes) != 0 {
		t.Fatal(h.changes)
	}
	// unknown-state quarantines the domain.
	h.backend.fail = storage.NewStorageError(storage.CodeUnknownState, "unknown", nil)
	if _, err := items.DeleteMany([]string{"a"}); !storage.IsCode(err, storage.CodeUnknownState) {
		t.Fatal(err)
	}
	h.backend.fail = nil
	if _, _, err := items.Get("a"); !storage.IsCode(err, storage.CodeUnknownState) {
		t.Fatal(err)
	}
	if err := items.Put("b", Item{"b", 1}); !storage.IsCode(err, storage.CodeUnknownState) {
		t.Fatal(err)
	}
	ok(t, domain.Close())
	if _, _, err := items.Get("a"); !IsCode(err, CodeClosed) {
		t.Fatal(err)
	}
}

func TestCloseLifecycle(t *testing.T) {
	h := newHarness(t, t.TempDir(), Config{})
	domain, err := h.facility.Open(spec)
	ok(t, err)
	items := table(t, domain, "items")
	ok(t, items.Put("a", Item{"a", 1}))
	ok(t, domain.Close())
	ok(t, domain.Close())
	if err := items.Put("b", Item{"b", 1}); !IsCode(err, CodeClosed) {
		t.Fatal(err)
	}
	if _, err := items.Size(); !IsCode(err, CodeClosed) {
		t.Fatal(err)
	}
	if h.facility.Get("demo") != nil {
		t.Fatal("name not freed")
	}
	again, err := h.facility.Open(spec)
	ok(t, err)
	ok(t, h.facility.CloseAll())
	if _, err := table(t, again, "items").Size(); !IsCode(err, CodeClosed) {
		t.Fatal(err)
	}
	bare := MustDefineDomain(DomainSpec{Name: "bare", Version: 1})
	d, err := h.facility.Open(bare)
	ok(t, err)
	if _, err := d.Global(); err == nil || !strings.Contains(err.Error(), "declares no global") {
		t.Fatal(err)
	}
}

func TestThrowingListenerContained(t *testing.T) {
	h := newHarness(t, t.TempDir(), Config{})
	h.ctx.On(EventChanged, func([]cordis.Value) cordis.EventResult { panic("observer failed") })
	domain, err := h.facility.Open(spec)
	ok(t, err)
	ok(t, table(t, domain, "items").Put("a", Item{"a", 1}))
}

func TestPluginWaitsForBackends(t *testing.T) {
	ctx := cordis.Root()
	defer func() { _ = ctx.DisposeAll() }()
	if _, err := ctx.Plugin(storage.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	fiber, err := ctx.Plugin(Plugin{}, map[string]any{"backend": "json"})
	ok(t, err)
	if _, found := ctx.Get(Key); found {
		t.Fatal("mounted before backend")
	}
	backendFiber, err := ctx.Plugin(storagejson.Plugin{}, map[string]any{"root": t.TempDir()})
	ok(t, err)
	waitFor(t, func() bool { _, found := ctx.Get(Key); return found })
	hub, _ := ctx.Get(storage.Key)
	facility, err := Of(hub)
	ok(t, err)
	provided, _ := ctx.Get(Key)
	if facility != provided {
		t.Fatal("form and service differ")
	}
	ok(t, backendFiber.Dispose())
	waitFor(t, func() bool { _, found := ctx.Get(Key); return !found })
	if _, err := Of(hub); !storage.IsCode(err, storage.CodeFormNotMounted) {
		t.Fatal(err)
	}
	ok(t, fiber.Dispose())
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (u *faultyUnit) BackupRecord(table, key string) (string, error) {
	return u.KvUnit.(storage.RecordBackuper).BackupRecord(table, key)
}
