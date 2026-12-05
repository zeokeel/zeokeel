// Port of DSH session-persistence-jsonl/tests/catalog-migration.spec.ts: the
// subagent-child catalog a historical parent publication needs is collected
// from the children's own artifacts, with physical witnesses so a child that
// changed (or appeared/disappeared) since preparation refuses the publication,
// and every unrelated or damaged log stays isolated.

package sessionpersistencejsonl

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
)

type catalogFixture struct {
	t           *testing.T
	root        string
	persistence *JsonlSessionPersistence
	warnings    []string
	dispose     func()
}

func newCatalogFixture(t *testing.T, compression JsonlCompression) *catalogFixture {
	t.Helper()
	root := t.TempDir()
	tracker := NewJsonlBackendTracker(Name)
	fixture := &catalogFixture{t: t, root: root}
	persistence, err := NewJsonlSessionPersistence(Config{Root: root, Compression: compression}, tracker,
		func(message string) { fixture.warnings = append(fixture.warnings, message) })
	must(t, err)
	fixture.persistence = persistence
	fixture.dispose = func() {
		if err := tracker.closeAll(); err != nil {
			t.Errorf("dispose: %v", err)
		}
	}
	t.Cleanup(fixture.dispose)
	return fixture
}

// catalogHeader is DSH's parent/child header template.
func catalogHeader(id string, version int, child bool) string {
	createdAt := 1
	depth := 0
	extra := ""
	if child {
		createdAt = 2
		depth = 1
		extra = `,"origin":"subagent","parentSession":"parent"`
	}
	seeded := `,"isSeeded":false`
	if version < 2 {
		seeded = ""
	}
	return fmt.Sprintf(`{"type":"session","version":%d,"id":%q,"createdAt":%d%s%s,"delegationDepth":%d}`, version, id, createdAt, extra, seeded, depth)
}

// write stores one generation; the file name carries its version.
func (f *catalogFixture) write(id string, version int, child bool, events ...string) string {
	f.t.Helper()
	return f.writeHeader(catalogHeader(id, version, child), id, version, events...)
}

func (f *catalogFixture) writeHeader(header, id string, version int, events ...string) string {
	f.t.Helper()
	path, err := GenerationLogPath(f.root, "", session.SessionID(id), version, f.persistence.compression)
	must(f.t, err)
	must(f.t, os.MkdirAll(filepath.Dir(path), 0o700))
	must(f.t, os.WriteFile(path, encodeGeneration(f.t, f.persistence.compression, append([]string{header}, events...)), 0o600))
	return path
}

func (f *catalogFixture) read(id session.SessionID, access sessionpersistence.SessionAccess) ([]session.SessionEvent, error) {
	f.t.Helper()
	handle, err := f.persistence.Open(bg, id, access)
	if err != nil {
		return nil, err
	}
	defer handle.Close()
	result, err := handle.Read(bg, 0, sessionpersistence.ReadAll)
	if err != nil {
		return nil, err
	}
	return result.Events, nil
}

func (f *catalogFixture) mustRead(id session.SessionID, access sessionpersistence.SessionAccess) []session.SessionEvent {
	f.t.Helper()
	events, err := f.read(id, access)
	must(f.t, err)
	return events
}

// writeClose opens the Session for writing, reads it and closes it, which is
// DSH's publication trigger.
func (f *catalogFixture) writeClose(id session.SessionID) []session.SessionEvent {
	f.t.Helper()
	handle, err := f.persistence.Open(bg, id, sessionpersistence.AccessWrite)
	must(f.t, err)
	result, err := handle.Read(bg, 0, sessionpersistence.ReadAll)
	must(f.t, err)
	must(f.t, handle.Close())
	return result.Events
}

func (f *catalogFixture) revision(id session.SessionID) sessionpersistence.SessionPersistenceRevision {
	f.t.Helper()
	snapshot, err := f.persistence.Stat(bg, id)
	must(f.t, err)
	if snapshot == nil {
		f.t.Fatalf("no snapshot for %s", id)
	}
	return snapshot.Revision
}

func (f *catalogFixture) ids() []string {
	f.t.Helper()
	snapshots, err := f.persistence.List(bg)
	must(f.t, err)
	out := make([]string, 0, len(snapshots))
	for _, snapshot := range snapshots {
		out = append(out, string(snapshot.Header.ID))
	}
	slices.Sort(out)
	return out
}

// catalogFacts renders a catalog row as "childId/mode/label" so cases compare
// the fields DSH asserts instead of the whole payload (the source version of an
// unknown child differs from DSH's stored default).
func catalogFacts(t *testing.T, row string) string {
	t.Helper()
	value, err := sf.ParseJSON([]byte(row))
	must(t, err)
	data, _ := sf.AsObject(value.(*sf.Object).At("data"))
	field := func(key string) string {
		text, _ := data.At(key).(string)
		return text
	}
	return field("childId") + "/" + field("mode") + "/" + field("label")
}

func catalogFactList(t *testing.T, events []session.SessionEvent) []string {
	t.Helper()
	rows := make([]string, 0)
	for _, event := range events {
		if event.ToObject().At("type") != "subagent/catalog" {
			continue
		}
		rows = append(rows, catalogFacts(t, sf.Stringify(event.ToObject())))
	}
	return rows
}

func (f *catalogFixture) catalogRows(events []session.SessionEvent) []string {
	f.t.Helper()
	var out []string
	for _, event := range events {
		if event.ToObject().At("type") == "subagent/catalog" {
			out = append(out, sf.Stringify(event.ToObject()))
		}
	}
	return out
}

func (f *catalogFixture) generationFiles(id string) []string {
	f.t.Helper()
	dir, err := SessionDir(f.root, "", session.SessionID(id))
	must(f.t, err)
	return generationNames(f.t, dir)
}

const subagentDescriptor = `{"type":"subagent/descriptor","seq":0,"time":2,"data":{"version":3,"mode":"continuable","provider":"spawn","label":"old child"}}`

func TestCatalogRefusesForeignNativeDelivery(t *testing.T) {
	for _, compression := range []JsonlCompression{CompressionNone, CompressionZstd} {
		for _, access := range []sessionpersistence.SessionAccess{sessionpersistence.AccessRead, sessionpersistence.AccessWrite} {
			t.Run(string(compression)+"-"+string(access), func(t *testing.T) {
				f := newCatalogFixture(t, compression)
				f.write("parent", 4, false,
					`{"type":"feedback/record","seq":0,"time":1,"data":{}}`,
					`{"type":"session-log-deepseek/delivery-accepted","seq":1,"time":2,"data":{"sessionId":"other","sessionFormatVersion":4,"throughSeq":0}}`,
				)
				if _, err := f.read("parent", access); err == nil || !strings.Contains(err.Error(), "wrong Session") {
					t.Fatalf("%s open: %v", access, err)
				}
			})
		}
	}
}

func TestCatalogIsolatesDamagedUnrelatedLogs(t *testing.T) {
	damages := []string{"json"}
	for _, compression := range []JsonlCompression{CompressionNone, CompressionZstd} {
		damages := damages
		if compression == CompressionZstd {
			damages = []string{"json", "magic", "checksum", "lines"}
		}
		for _, damage := range damages {
			t.Run(string(compression)+"-"+damage, func(t *testing.T) {
				f := newCatalogFixture(t, compression)
				f.write("parent", 3, false)
				f.write("child", 3, true, subagentDescriptor)
				unrelated := f.write("unrelated", 3, false)
				var damaged []byte
				switch damage {
				case "json":
					damaged = encodeGeneration(t, compression, []string{`{broken header`})
				case "lines":
					damaged = encodeGeneration(t, compression, []string{`{}`, `{}`})
				default:
					data, err := os.ReadFile(unrelated)
					must(t, err)
					offset := 0
					if damage == "checksum" {
						offset = len(data) - 1
					}
					data[offset] ^= 0xFF
					damaged = data
				}
				must(t, os.WriteFile(unrelated, damaged, 0o600))

				if got := f.ids(); !slices.Equal(got, []string{"child", "parent"}) {
					t.Fatalf("listed %v", got)
				}
				want := `[{"type":"subagent/catalog","seq":0,"time":1,"data":{"version":0,"childId":"child","childCreatedAt":2,"mode":"continuable","label":"old child"}}]`
				if got := f.catalogRows(f.mustRead("parent", sessionpersistence.AccessRead)); !strings.Contains(fmt.Sprint(got), want) {
					t.Fatalf("parent catalog %v", got)
				}
				if got := f.catalogRows(f.writeClose("parent")); !strings.Contains(fmt.Sprint(got), want) {
					t.Fatalf("parent write catalog %v", got)
				}
				if got := f.generationFiles("parent"); !slices.Equal(got, []string{logName(3, compression), logName(4, compression)}) {
					t.Fatalf("parent generations %v", got)
				}
				for _, access := range []sessionpersistence.SessionAccess{sessionpersistence.AccessRead, sessionpersistence.AccessWrite} {
					if _, err := f.read("unrelated", access); err == nil {
						t.Fatalf("unrelated %s open succeeded", access)
					}
				}
				if current, err := os.ReadFile(unrelated); err != nil || !bytes.Equal(current, damaged) {
					t.Fatal("the damaged unrelated log changed")
				}
				if got := f.generationFiles("unrelated"); !slices.Equal(got, []string{logName(3, compression)}) {
					t.Fatalf("unrelated generations %v", got)
				}
			})
		}
	}
}

func TestCatalogHistoricalRevisions(t *testing.T) {
	for _, compression := range []JsonlCompression{CompressionNone, CompressionZstd} {
		t.Run(string(compression), func(t *testing.T) {
			f := newCatalogFixture(t, compression)
			f.write("parent", 3, false)
			first := f.revision("parent")
			if again := f.revision("parent"); again != first {
				t.Fatal("the revision is not stable")
			}
			f.write("child", 3, true, subagentDescriptor)
			added := f.revision("parent")
			if added == first {
				t.Fatal("adding a child did not change the revision")
			}
			snapshots, err := f.persistence.List(bg)
			must(t, err)
			var listed sessionpersistence.SessionPersistenceRevision
			for _, snapshot := range snapshots {
				if snapshot.Header.ID == "parent" {
					listed = snapshot.Revision
				}
			}
			if listed != added {
				t.Fatal("list reports an older revision")
			}
			f.write("child", 3, true, subagentDescriptor, `{"type":"feedback/record","seq":1,"time":3,"data":{}}`)
			if f.revision("parent") == added {
				t.Fatal("a child content change did not change the revision")
			}
		})
	}
}

func TestCatalogMalformedNativeCatalogIsCorruption(t *testing.T) {
	f := newCatalogFixture(t, CompressionNone)
	f.write("parent", 4, false, `{"type":"subagent/catalog","seq":0,"time":1,"data":{"version":0,"childId":"child","childCreatedAt":2,"mode":"invalid"}}`)
	_, err := f.read("parent", sessionpersistence.AccessRead)
	var corruption *sessionpersistence.SessionPersistenceCorruptionError
	if err == nil || !errors.As(err, &corruption) || strings.Contains(err.Error(), "migration requires") {
		t.Fatalf("read error %v", err)
	}
}

func TestCatalogCurrentRevisionsIgnoreUnrelatedHistoricalLogs(t *testing.T) {
	for _, compression := range []JsonlCompression{CompressionNone, CompressionZstd} {
		t.Run(string(compression), func(t *testing.T) {
			f := newCatalogFixture(t, compression)
			f.write("parent", 4, false)
			first := f.revision("parent")
			f.write("child", 3, true, subagentDescriptor)
			if f.revision("parent") != first {
				t.Fatal("an unrelated historical child changed the current revision")
			}
			f.writeClose("parent")
			if f.revision("parent") != first {
				t.Fatal("write ownership changed the current revision")
			}
		})
	}
}

func TestCatalogHistoricalRevisionFollowsChildren(t *testing.T) {
	f := newCatalogFixture(t, CompressionNone)
	f.write("parent", 3, false)
	child := f.write("child", 3, true, subagentDescriptor)
	first := f.revision("parent")
	must(t, os.Remove(child))
	removed := f.revision("parent")
	if removed == first {
		t.Fatal("removing a child did not change the revision")
	}
	f.write("child", 5, true)
	if again := f.revision("parent"); again == removed {
		t.Fatal("an opaque successor did not change the revision")
	}
}

func TestCatalogIsolatesACorruptChild(t *testing.T) {
	f := newCatalogFixture(t, CompressionNone)
	f.write("parent", 3, false)
	catalog := `{"type":"subagent/catalog","seq":0,"time":1,"data":{"version":0,"childId":"grandchild","childCreatedAt":3,"mode":"one-shot"}}`
	child := f.write("child", 4, true, catalog, strings.Replace(catalog, `"seq":0`, `"seq":1`, 1))
	f.warnings = nil
	if rows := f.catalogRows(f.mustRead("parent", sessionpersistence.AccessRead)); len(rows) != 1 ||
		!strings.Contains(rows[0], `"childId":"child"`) || !strings.Contains(rows[0], `"mode":"unknown"`) {
		t.Fatalf("parent catalog rows %v", rows)
	}
	if len(f.warnings) != 1 || !strings.Contains(f.warnings[0], child) {
		t.Fatalf("warnings %v", f.warnings)
	}
	_, err := f.read("child", sessionpersistence.AccessRead)
	var corruption *sessionpersistence.SessionPersistenceCorruptionError
	if err == nil || !errors.As(err, &corruption) {
		t.Fatalf("child open %v", err)
	}
}

func TestCatalogIsolatesMalformedChildJSON(t *testing.T) {
	for _, compression := range []JsonlCompression{CompressionNone, CompressionZstd} {
		for _, access := range []sessionpersistence.SessionAccess{sessionpersistence.AccessRead, sessionpersistence.AccessWrite} {
			t.Run(string(compression)+"-"+string(access), func(t *testing.T) {
				f := newCatalogFixture(t, compression)
				f.write("parent", 3, false)
				childPath := f.write("child", 3, true)
				broken := encodeGeneration(t, compression, []string{
					catalogHeader("child", 3, true),
					`{broken`,
					`{"type":"turn/end","seq":1,"time":2,"data":{"turn":1,"reason":{"kind":"completed"}}}`,
				})
				must(t, os.WriteFile(childPath, broken, 0o600))
				f.write("healthy", 3, true, subagentDescriptor)
				if facts := catalogFactList(t, f.mustRead("parent", access)); !slices.Equal(facts, []string{"child/unknown/", "healthy/continuable/old child"}) {
					t.Fatalf("parent catalog facts %v", facts)
				}
				_, err := f.read("child", access)
				var corruption *sessionpersistence.SessionPersistenceCorruptionError
				if err == nil || !errors.As(err, &corruption) {
					t.Fatalf("child open %v", err)
				}
				if current, _ := os.ReadFile(childPath); !bytes.Equal(current, broken) {
					t.Fatal("the malformed child changed")
				}
				if got := f.generationFiles("child"); !slices.Equal(got, []string{logName(3, compression)}) {
					t.Fatalf("child generations %v", got)
				}
			})
		}
	}
}

func TestCatalogPreservesOpaqueInheritedCatalogs(t *testing.T) {
	for _, compression := range []JsonlCompression{CompressionNone, CompressionZstd} {
		t.Run(string(compression), func(t *testing.T) {
			f := newCatalogFixture(t, compression)
			header := `{"type":"session","version":3,"id":"parent","createdAt":1,"isSeeded":true,"parentSession":"ancestor","delegationDepth":0}`
			events := []string{
				`{"type":"subagent/catalog","seq":0,"time":1,"data":{"version":99}}`,
				`{"type":"session/end-seed","seq":1,"time":2,"data":{"inherited":true}}`,
				`{"type":"subagent/catalog","seq":2,"time":3,"data":null}`,
				`{"type":"session/end-seed","seq":3,"time":4,"data":{"inherited":true}}`,
			}
			path := f.writeHeader(header, "parent", 3, events...)
			original, err := os.ReadFile(path)
			must(t, err)
			want := events
			for _, access := range []sessionpersistence.SessionAccess{sessionpersistence.AccessRead, sessionpersistence.AccessWrite} {
				got := eventsOf(f.mustRead("parent", access))
				if !slices.Equal(got, want) {
					t.Fatalf("%s events %v", access, got)
				}
			}
			if current, _ := os.ReadFile(path); !bytes.Equal(current, original) {
				t.Fatal("the historical parent changed")
			}
		})
	}
}

func eventsOf(events []session.SessionEvent) []string {
	out := make([]string, len(events))
	for index, event := range events {
		out[index] = sf.Stringify(event.ToObject())
	}
	return out
}

func TestCatalogIsolatesInvalidCompressedChildFrames(t *testing.T) {
	f := newCatalogFixture(t, CompressionZstd)
	f.write("parent", 3, false)
	child := f.write("child", 3, true)
	data, err := os.ReadFile(child)
	must(t, err)
	must(t, os.WriteFile(child, append(data, make([]byte, 8)...), 0o600))
	if rows := f.catalogRows(f.mustRead("parent", sessionpersistence.AccessRead)); len(rows) != 1 ||
		!strings.Contains(rows[0], `"mode":"unknown"`) {
		t.Fatalf("parent catalog rows %v", rows)
	}
	_, err = f.read("child", sessionpersistence.AccessRead)
	var corruption *sessionpersistence.SessionPersistenceCorruptionError
	if err == nil || !errors.As(err, &corruption) {
		t.Fatalf("child open %v", err)
	}
}

func TestCatalogKeepsParentCatalogWhenChildMetadataIsUnavailable(t *testing.T) {
	for _, corrupt := range []bool{false, true} {
		t.Run(fmt.Sprint(corrupt), func(t *testing.T) {
			f := newCatalogFixture(t, CompressionNone)
			catalog := `{"type":"subagent/catalog","seq":0,"time":2,"data":{"version":0,"childId":"child","childCreatedAt":2,"mode":"one-shot","label":"failed startup"}}`
			parent := f.write("parent", 3, false, catalog)
			childEvents := []string{}
			if corrupt {
				childEvents = []string{`{"type":"future/required","seq":0,"time":2,"data":{}}`}
			}
			child := f.write("child", 3, true, childEvents...)
			parentBytes, _ := os.ReadFile(parent)
			childBytes, _ := os.ReadFile(child)
			wantValue, err := sf.ParseJSON([]byte(catalog))
			must(t, err)
			for _, access := range []sessionpersistence.SessionAccess{sessionpersistence.AccessRead, sessionpersistence.AccessWrite} {
				events := f.mustRead("parent", access)
				if len(events) != 1 || !sf.DeepEqual(events[0].ToObject(), wantValue) {
					t.Fatalf("%s events %v", access, eventsOf(events))
				}
			}
			if after, _ := os.ReadFile(parent); !bytes.Equal(after, parentBytes) {
				t.Fatal("the parent changed")
			}
			if after, _ := os.ReadFile(child); !bytes.Equal(after, childBytes) {
				t.Fatal("the child changed")
			}
		})
	}
}

func TestCatalogBackfillsFromDescriptorVersions(t *testing.T) {
	for _, version := range []int{1, 2, 3} {
		t.Run(fmt.Sprint(version), func(t *testing.T) {
			f := newCatalogFixture(t, CompressionNone)
			f.write("parent", 3, false)
			data := fmt.Sprintf(`{"version":%d,"provider":"spawn","label":"old child"}`, version)
			if version >= 2 {
				data = fmt.Sprintf(`{"version":%d,"mode":"continuable","provider":"spawn","label":"old child"}`, version)
			}
			f.write("child", 3, true, fmt.Sprintf(`{"type":"subagent/descriptor","seq":0,"time":2,"data":%s}`, data))
			if facts := catalogFactList(t, f.mustRead("parent", sessionpersistence.AccessRead)); !slices.Equal(facts, []string{"child/continuable/old child"}) {
				t.Fatalf("facts %v", facts)
			}
			f.writeClose("parent")
		})
	}
}

func TestCatalogMigratesHistoricalParentAndChild(t *testing.T) {
	for _, version := range []int{0, 1, 2} {
		for _, descriptor := range []int{1, 2} {
			t.Run(fmt.Sprintf("v%d-descriptor-v%d", version, descriptor), func(t *testing.T) {
				f := newCatalogFixture(t, CompressionNone)
				f.write("parent", version, false)
				data := fmt.Sprintf(`{"version":%d,"provider":"spawn","label":"old child"}`, descriptor)
				if descriptor >= 2 {
					data = fmt.Sprintf(`{"version":%d,"mode":"continuable","provider":"spawn","label":"old child"}`, descriptor)
				}
				f.write("child", version, true, fmt.Sprintf(`{"type":"subagent/descriptor","seq":0,"time":2,"data":%s}`, data))
				snapshot, err := f.persistence.Stat(bg, "parent")
				must(t, err)
				if snapshot == nil || snapshot.Header.Version != session.SessionFormatVersion {
					t.Fatalf("parent snapshot %+v", snapshot)
				}
				if facts := catalogFactList(t, f.mustRead("parent", sessionpersistence.AccessRead)); !slices.Equal(facts, []string{"child/continuable/old child"}) {
					t.Fatalf("facts %v", facts)
				}
				childEvents := f.mustRead("child", sessionpersistence.AccessRead)
				if len(childEvents) != 1 || childEvents[0].ToObject().At("type") != "subagent/descriptor" {
					t.Fatalf("child events %v", childEvents)
				}
			})
		}
	}
}

func TestCatalogDoesNotInventChildDiscovery(t *testing.T) {
	for _, kind := range []string{"missing", "unknown", "multiple"} {
		t.Run(kind, func(t *testing.T) {
			f := newCatalogFixture(t, CompressionNone)
			parent := f.write("parent", 3, false)
			var events []string
			switch kind {
			case "unknown":
				events = []string{`{"type":"subagent/descriptor","seq":0,"time":2,"data":{"version":99,"extension":{"retained":true}}}`}
			case "multiple":
				events = []string{subagentDescriptor,
					`{"type":"subagent/descriptor","seq":1,"time":2,"data":{"version":3,"mode":"continuable","provider":"spawn","label":"second descriptor"}}`}
			}
			child := f.write("child", 3, true, events...)
			parentBytes, _ := os.ReadFile(parent)
			childBytes, _ := os.ReadFile(child)
			want := []string{"child/unknown/"}
			if facts := catalogFactList(t, f.mustRead("parent", sessionpersistence.AccessRead)); !slices.Equal(facts, want) {
				t.Fatalf("facts %v", facts)
			}
			if facts := catalogFactList(t, f.writeClose("parent")); !slices.Equal(facts, want) {
				t.Fatalf("write facts %v", facts)
			}
			if facts := catalogFactList(t, f.mustRead("parent", sessionpersistence.AccessRead)); !slices.Equal(facts, want) {
				t.Fatalf("published facts %v", facts)
			}
			_ = child
			childRead := f.mustRead("child", sessionpersistence.AccessRead)
			if len(childRead) != len(events) {
				t.Fatalf("child events %d", len(childRead))
			}
			if after, _ := os.ReadFile(parent); !bytes.Equal(after, parentBytes) {
				t.Fatal("the parent changed")
			}
			if after, _ := os.ReadFile(child); !bytes.Equal(after, childBytes) {
				t.Fatal("the child changed")
			}
			if got := f.generationFiles("parent"); !slices.Equal(got, []string{logName(3, CompressionNone), logName(4, CompressionNone)}) {
				t.Fatalf("parent generations %v", got)
			}
		})
	}
}

func TestCatalogOmitsUnsupportedChildGeneration(t *testing.T) {
	for _, prepared := range []bool{false, true} {
		t.Run(fmt.Sprint(prepared), func(t *testing.T) {
			f := newCatalogFixture(t, CompressionNone)
			f.write("parent", 3, false)
			f.write("child", 3, true, subagentDescriptor)
			if prepared && len(f.mustRead("parent", sessionpersistence.AccessRead)) != 1 {
				t.Fatal("prepared parent catalog missing")
			}
			f.write("child", 5, true)
			if rows := f.catalogRows(f.mustRead("parent", sessionpersistence.AccessRead)); len(rows) != 0 {
				t.Fatalf("rows %v", rows)
			}
			f.writeClose("parent")
			_, err := f.read("child", sessionpersistence.AccessRead)
			var unsupported *sessionpersistence.SessionFormatUnsupportedError
			if err == nil || !errors.As(err, &unsupported) {
				t.Fatalf("child open %v", err)
			}
		})
	}
}

func TestCatalogIgnoresUnrelatedFutureGeneration(t *testing.T) {
	f := newCatalogFixture(t, CompressionNone)
	f.write("future-root", 5, false)
	f.write("parent", 3, false)
	if got := f.ids(); !slices.Equal(got, []string{"parent"}) {
		t.Fatalf("listed %v", got)
	}
	if events := f.mustRead("parent", sessionpersistence.AccessRead); len(events) != 0 {
		t.Fatalf("parent events %v", events)
	}
}

func TestCatalogRetainsUnknownChildIdentity(t *testing.T) {
	f := newCatalogFixture(t, CompressionNone)
	f.write("parent", 3, false)
	f.write("child", 3, true, `{"type":"future/required","seq":0,"time":2,"data":{}}`)
	if facts := catalogFactList(t, f.mustRead("parent", sessionpersistence.AccessRead)); !slices.Equal(facts, []string{"child/unknown/"}) {
		t.Fatalf("facts %v", facts)
	}
	_, err := f.read("child", sessionpersistence.AccessRead)
	var unsupported *sessionpersistence.SessionFormatUnsupportedError
	if err == nil || !errors.As(err, &unsupported) {
		t.Fatalf("child open %v", err)
	}
}

func TestCatalogReportsInvalidDescriptorFields(t *testing.T) {
	f := newCatalogFixture(t, CompressionNone)
	f.write("parent", 3, false)
	child := f.write("child", 3, true, `{"type":"subagent/descriptor","seq":0,"time":2,"data":{"version":2,"provider":"spawn","mode":"unknown"}}`)
	f.warnings = nil
	if rows := f.catalogRows(f.mustRead("parent", sessionpersistence.AccessRead)); len(rows) != 1 || !strings.Contains(rows[0], `"mode":"unknown"`) {
		t.Fatalf("rows %v", rows)
	}
	if len(f.warnings) != 1 || !strings.Contains(f.warnings[0], child) {
		t.Fatalf("warnings %v", f.warnings)
	}
}

func TestCatalogRejectsDuplicateOwnCatalogs(t *testing.T) {
	for _, access := range []sessionpersistence.SessionAccess{sessionpersistence.AccessRead, sessionpersistence.AccessWrite} {
		t.Run(string(access), func(t *testing.T) {
			f := newCatalogFixture(t, CompressionNone)
			catalog := `{"type":"subagent/catalog","seq":0,"time":2,"data":{"version":0,"childId":"child","childCreatedAt":2,"mode":"one-shot"}}`
			f.write("parent", 4, false, catalog, strings.Replace(catalog, `"seq":0`, `"seq":1`, 1))
			if _, err := f.read("parent", access); err == nil || !strings.Contains(err.Error(), "duplicate catalog child") {
				t.Fatalf("%s open: %v", access, err)
			}
		})
	}
}

func TestCatalogRecollectsAChangedChild(t *testing.T) {
	f := newCatalogFixture(t, CompressionNone)
	f.write("parent", 3, false)
	f.write("child", 3, true, subagentDescriptor)
	if rows := f.catalogRows(f.mustRead("parent", sessionpersistence.AccessRead)); len(rows) != 1 {
		t.Fatalf("rows %v", rows)
	}
	f.write("child", 3, true, subagentDescriptor, `{"type":"feedback/record","seq":1,"time":3,"data":{"text":"appended"}}`)
	if rows := f.catalogRows(f.mustRead("parent", sessionpersistence.AccessRead)); len(rows) != 1 {
		t.Fatalf("rows after change %v", rows)
	}
	f.writeClose("parent")
}

func TestCatalogRefusesIncompleteMembership(t *testing.T) {
	f := newCatalogFixture(t, CompressionNone)
	f.write("parent", 3, false)
	if events := f.mustRead("parent", sessionpersistence.AccessRead); len(events) != 0 {
		t.Fatalf("prepared %d events", len(events))
	}
	child := f.write("child", 3, true, subagentDescriptor)
	if _, err := f.persistence.Open(bg, "parent", sessionpersistence.AccessWrite); err == nil || !strings.Contains(err.Error(), child) {
		t.Fatalf("write open: %v", err)
	}
	if len(f.mustRead("parent", sessionpersistence.AccessRead)) != 1 {
		t.Fatal("the fresh read lost the child")
	}
	f.writeClose("parent")
}

func TestCatalogRecollectsDiscoveryFieldsBeforePublishing(t *testing.T) {
	f := newCatalogFixture(t, CompressionNone)
	parent := f.write("parent", 3, false)
	child := f.write("child", 3, true)
	if rows := f.catalogRows(f.mustRead("parent", sessionpersistence.AccessRead)); len(rows) != 1 ||
		!strings.Contains(rows[0], `"mode":"unknown"`) {
		t.Fatalf("rows %v", rows)
	}
	f.write("child", 3, true, subagentDescriptor)
	if _, err := f.persistence.Open(bg, "parent", sessionpersistence.AccessWrite); err == nil || !strings.Contains(err.Error(), child) {
		t.Fatalf("write open: %v", err)
	}
	if got := f.generationFiles("parent"); !slices.Equal(got, []string{logName(3, CompressionNone)}) {
		t.Fatalf("parent published %v", got)
	}
	_ = parent
	if rows := f.catalogRows(f.mustRead("parent", sessionpersistence.AccessRead)); len(rows) != 1 ||
		!strings.Contains(rows[0], `"label":"old child"`) {
		t.Fatalf("rows after repair %v", rows)
	}
	f.writeClose("parent")
}

func TestCatalogCurrentChildrenNeedNoRecursiveMigration(t *testing.T) {
	f := newCatalogFixture(t, CompressionNone)
	f.write("parent", 3, false)
	f.write("child", 4, true, subagentDescriptor)
	if len(f.mustRead("parent", sessionpersistence.AccessRead)) != 1 {
		t.Fatal("the current child catalog is missing")
	}
	f.write("parent", 4, false)
	f.write("child", 4, true)
	if rows := f.catalogRows(f.mustRead("parent", sessionpersistence.AccessRead)); len(rows) != 0 {
		t.Fatalf("rows %v", rows)
	}
}

func TestCatalogRefusesADisappearedRelatedChild(t *testing.T) {
	f := newCatalogFixture(t, CompressionNone)
	f.write("parent", 3, false)
	path := f.write("child", 3, true, subagentDescriptor)
	depth := 1
	header := session.SessionHeader{Version: 3, ID: "child", CreatedAt: 2, ParentSession: "parent", Origin: session.OriginSubagent, DelegationDepth: &depth}
	sources := []catalogSource{{header: header, path: path}}
	prepared, err := prepareCatalogFacts(context.Background(), "parent", sources, CompressionNone)
	must(t, err)
	must(t, os.Remove(path))
	if err := prepared.validate(); err == nil {
		t.Fatal("the prepared plan validated after its child disappeared")
	}
	if _, err := prepareCatalogFacts(context.Background(), "parent", sources, CompressionNone); err == nil {
		t.Fatal("a fresh preparation accepted the missing child")
	}
}

func TestCatalogRejectsChangedHeaderIdentitiesAndSources(t *testing.T) {
	f := newCatalogFixture(t, CompressionNone)
	f.write("parent", 3, false)
	path := f.write("child", 3, true, subagentDescriptor)
	wrong := session.SessionHeader{Version: 3, ID: "wrong-child", CreatedAt: 2, ParentSession: "parent", Origin: session.OriginSubagent}
	if _, err := prepareCatalogFacts(context.Background(), "parent", []catalogSource{{header: wrong, path: path}}, CompressionNone); err == nil ||
		!strings.Contains(err.Error(), "changed") {
		t.Fatalf("changed header: %v", err)
	}
	if _, err := prepareCatalogFacts(context.Background(), "parent", []catalogSource{{header: wrong, path: path + ".foreign"}}, CompressionNone); err == nil ||
		!strings.Contains(err.Error(), "unrecognized historical child generation") {
		t.Fatalf("foreign source: %v", err)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	// Go's cancellation is context.Canceled; the cause string does not cross
	// the boundary (PARITY deviation 6).
	if _, err := prepareCatalogFacts(cancelled, "parent", []catalogSource{{header: wrong, path: path}}, CompressionNone); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled collection: %v", err)
	}
}

func TestCatalogComposesHistoricalParentsAndChildren(t *testing.T) {
	for _, version := range []int{0, 1, 2} {
		t.Run(fmt.Sprint(version), func(t *testing.T) {
			f := newCatalogFixture(t, CompressionNone)
			parent := f.write("parent", version, false)
			child := f.write("child", version, true, subagentDescriptor)
			parentBytes, _ := os.ReadFile(parent)
			childBytes, _ := os.ReadFile(child)
			if rows := f.catalogRows(f.mustRead("parent", sessionpersistence.AccessRead)); len(rows) != 1 ||
				!strings.Contains(rows[0], `"mode":"continuable"`) || !strings.Contains(rows[0], `"label":"old child"`) {
				t.Fatalf("rows %v", rows)
			}
			f.writeClose("parent")
			if after, _ := os.ReadFile(parent); !bytes.Equal(after, parentBytes) {
				t.Fatal("the historical parent changed")
			}
			if after, _ := os.ReadFile(child); !bytes.Equal(after, childBytes) {
				t.Fatal("the historical child changed")
			}
			if got := f.generationFiles("parent"); len(got) != 2 {
				t.Fatalf("parent generations %v", got)
			}
		})
	}
}

func TestCatalogListsHistoricalHeadersAndPublishesPrefix(t *testing.T) {
	for _, compression := range []JsonlCompression{CompressionNone, CompressionZstd} {
		t.Run(string(compression), func(t *testing.T) {
			f := newCatalogFixture(t, compression)
			parent := f.write("parent", 3, false)
			child := f.write("child", 3, true, subagentDescriptor)
			parentBytes, _ := os.ReadFile(parent)
			childBytes, _ := os.ReadFile(child)
			if got := f.ids(); !slices.Equal(got, []string{"child", "parent"}) {
				t.Fatalf("listed %v", got)
			}
			handle, err := f.persistence.Open(bg, "parent", sessionpersistence.AccessRead)
			must(t, err)
			if handle.Header().Version != session.SessionFormatVersion {
				t.Fatalf("prepared header version %d", handle.Header().Version)
			}
			read, err := handle.Read(bg, 0, sessionpersistence.ReadAll)
			must(t, err)
			want := `{"type":"subagent/catalog","seq":0,"time":1,"data":{"version":0,"childId":"child","childCreatedAt":2,"mode":"one-shot","label":"old child"}}`
			_ = want
			if len(read.Events) != 1 || read.Events[0].ToObject().At("type") != "subagent/catalog" {
				t.Fatalf("prepared events %v", read.Events)
			}
			must(t, handle.Close())
			if got := f.generationFiles("parent"); !slices.Equal(got, []string{logName(3, compression)}) {
				t.Fatalf("read published %v", got)
			}
			expected := f.writeClose("parent")
			if !persistencetestEqual(expected, read.Events) {
				t.Fatal("the write open reads differently")
			}
			if after, _ := os.ReadFile(parent); !bytes.Equal(after, parentBytes) {
				t.Fatal("the historical parent changed")
			}
			if after, _ := os.ReadFile(child); !bytes.Equal(after, childBytes) {
				t.Fatal("the historical child changed")
			}
			if again := f.mustRead("parent", sessionpersistence.AccessRead); !persistencetestEqual(again, read.Events) {
				t.Fatal("the published generation reads differently")
			}
		})
	}
}

func TestCatalogRecollectsARepairedChild(t *testing.T) {
	f := newCatalogFixture(t, CompressionNone)
	f.write("parent", 3, false)
	f.write("child", 3, true, `{"type":"future/required","seq":0,"time":2,"data":{}}`)
	if rows := f.catalogRows(f.mustRead("parent", sessionpersistence.AccessRead)); len(rows) != 1 ||
		!strings.Contains(rows[0], `"mode":"unknown"`) {
		t.Fatalf("rows %v", rows)
	}
	f.write("child", 3, true, subagentDescriptor)
	if rows := f.catalogRows(f.mustRead("parent", sessionpersistence.AccessRead)); len(rows) != 1 ||
		!strings.Contains(rows[0], `"childId":"child"`) {
		t.Fatalf("rows after repair %v", rows)
	}
	f.writeClose("parent")
}

func TestCatalogKeepsPublishedUnknownMembership(t *testing.T) {
	f := newCatalogFixture(t, CompressionNone)
	f.write("parent", 3, false)
	f.write("child", 3, true, `{"type":"future/required","seq":0,"time":2,"data":{}}`)
	f.writeClose("parent")
	current := filepath.Join(f.root, sessionDirName(t, f, "parent"), logName(4, CompressionNone))
	published, err := os.ReadFile(current)
	must(t, err)
	f.write("child", 3, true, subagentDescriptor)
	childEvents := f.mustRead("child", sessionpersistence.AccessRead)
	if len(childEvents) != 1 || childEvents[0].ToObject().At("type") != "subagent/descriptor" {
		t.Fatalf("child events %v", childEvents)
	}
	if rows := f.catalogRows(f.mustRead("parent", sessionpersistence.AccessRead)); len(rows) != 1 ||
		!strings.Contains(rows[0], `"mode":"unknown"`) {
		t.Fatalf("rows %v", rows)
	}
	if after, _ := os.ReadFile(current); !bytes.Equal(after, published) {
		t.Fatal("the published parent changed")
	}
}

func TestCatalogDefersAChildCatalog(t *testing.T) {
	f := newCatalogFixture(t, CompressionNone)
	f.write("parent", 3, false)
	child := f.write("child", 3, true, subagentDescriptor)
	grandchild := f.write("grandchild", 3, true, `{"type":"future/required","seq":0,"time":2,"data":{}}`)
	grandHeader := `{"type":"session","version":3,"id":"grandchild","createdAt":3,"isSeeded":false,"delegationDepth":2,"origin":"subagent","parentSession":"child"}`
	must(t, os.WriteFile(grandchild, encodeGeneration(t, CompressionNone, []string{
		grandHeader, `{"type":"future/required","seq":0,"time":3,"data":{}}`,
	}), 0o600))
	childBytes, _ := os.ReadFile(child)
	f.warnings = nil
	rows := f.catalogRows(f.writeClose("parent"))
	if len(rows) != 1 || !strings.Contains(rows[0], `"childId":"child"`) {
		t.Fatalf("parent rows %v", rows)
	}
	if len(f.warnings) != 0 {
		t.Fatalf("parent publication warned %v", f.warnings)
	}
	if after, _ := os.ReadFile(child); !bytes.Equal(after, childBytes) {
		t.Fatal("the child changed")
	}
	if got := f.generationFiles("child"); !slices.Equal(got, []string{logName(3, CompressionNone)}) {
		t.Fatalf("child published %v", got)
	}
	handle, err := f.persistence.Open(bg, "child", sessionpersistence.AccessWrite)
	must(t, err)
	must(t, handle.Close())
	if len(f.warnings) != 1 || !strings.Contains(f.warnings[0], grandchild) {
		t.Fatalf("child publication warnings %v", f.warnings)
	}
}

// sessionDirName returns the parent-relative directory holding one Session's
// generations.
func sessionDirName(t *testing.T, f *catalogFixture, id session.SessionID) string {
	t.Helper()
	path, err := GenerationLogPath(f.root, "", id, session.SessionFormatVersion, f.persistence.compression)
	must(t, err)
	return strings.TrimPrefix(filepath.Dir(path), f.root+string(filepath.Separator))
}

func persistencetestEqual(a, b []session.SessionEvent) bool {
	if len(a) != len(b) {
		return false
	}
	for index := range a {
		if sf.Stringify(a[index].ToObject()) != sf.Stringify(b[index].ToObject()) {
			return false
		}
	}
	return true
}
