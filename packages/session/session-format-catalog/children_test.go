// Port of DSH packages/session/session-format-catalog/tests/children.spec.ts.

package sessionformatcatalog

import (
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

func childFact(t *testing.T, id string) sf.Value {
	return o(t, `{"childCreatedAt":2,"descriptorCount":1,"descriptor":{"version":3,"provider":"spawn","mode":"one-shot"}}`).
		With("childId", id)
}

func TestCatalogRequiresExplicitChildrenForHistoricalBodies(t *testing.T) {
	header := o(t, `{"type":"session","version":3,"id":"parent","createdAt":1,"isSeeded":false,"delegationDepth":0}`)
	if SessionFormatCatalog.ReadHeader(header).Status != "migration-required" {
		t.Fatal("status")
	}
	_, err := SessionFormatCatalog.CreateRestore(header, strictCurrent)
	expectErrorMatching(t, err, `explicit historical child facts`)
	empty, err := restoreAll(t, mustCatalogWithChildren(t), header, strictCurrent)
	if err != nil {
		t.Fatal(err)
	}
	if len(empty.Events) != 0 {
		t.Fatal(eventsJSON(empty.Events))
	}
	native, err := restoreAll(t, SessionFormatCatalog, header.With("version", 4), strictCurrent)
	if err != nil {
		t.Fatal(err)
	}
	if len(native.Events) != 0 {
		t.Fatal(eventsJSON(native.Events))
	}
}

func TestCatalogIsolatesInterleavedRestoresAndChildEvidence(t *testing.T) {
	header := o(t, `{"type":"session","version":3,"id":"parent","createdAt":1,"isSeeded":false,"delegationDepth":0}`)
	left := mustCatalogWithChildren(t, childFact(t, "left-child"))
	first, err := left.CreateRestore(header, strictCurrent)
	if err != nil {
		t.Fatal(err)
	}
	second, err := mustCatalogWithChildren(t, childFact(t, "right-child")).CreateRestore(header.With("id", "other-parent"), strictCurrent)
	if err != nil {
		t.Fatal(err)
	}
	repeated, err := left.CreateRestore(header, strictCurrent)
	if err != nil {
		t.Fatal(err)
	}
	row := j(t, `{"type":"feedback/record","seq":0,"time":5,"data":{"text":"retained"}}`)
	for _, restore := range []sf.Restore{first, second, repeated} {
		if err := restore.DecodeRow(row); err != nil {
			t.Fatal(err)
		}
	}
	right, err := second.Finish()
	if err != nil {
		t.Fatal(err)
	}
	result, err := first.Finish()
	if err != nil {
		t.Fatal(err)
	}
	expectEqual(t, sf.EventsValue(result.Events), sf.Arr(row, j(t,
		`{"type":"subagent/catalog","seq":1,"time":5,"data":{"version":0,"childId":"left-child","childCreatedAt":2,"mode":"one-shot"}}`)))
	if sf.EventData(right.Events[1]).(*sf.Object).At("childId") != "right-child" {
		t.Fatal(eventsJSON(right.Events))
	}
	again, err := repeated.Finish()
	if err != nil {
		t.Fatal(err)
	}
	expectEqual(t, artifactValue(again), artifactValue(result))

	physical, err := SessionFormatCatalog.EncodeCurrentHeader(result.Header, result.InheritedEventCount)
	if err != nil {
		t.Fatal(err)
	}
	rows := make([]sf.Value, len(result.Events))
	for i, event := range result.Events {
		if rows[i], err = SessionFormatCatalog.EncodeCurrentEvent(event); err != nil {
			t.Fatal(err)
		}
	}
	reopened, err := restoreAll(t, SessionFormatCatalog, physical, strictCurrent, rows...)
	if err != nil {
		t.Fatal(err)
	}
	expectEqual(t, artifactValue(reopened), artifactValue(result))
}
