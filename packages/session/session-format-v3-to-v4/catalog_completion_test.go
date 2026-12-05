// Port of DSH packages/session/session-format-v3-to-v4/tests/catalog-completion.spec.ts.

package sessionformatv3tov4_test

import (
	"errors"
	"iter"
	"slices"
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	v4 "github.com/zeokeel/zeokeel/packages/session/session-format-v3-to-v4"
)

var (
	completionHeader = o(`{"version":3,"id":"parent","createdAt":1,"isSeeded":false,"delegationDepth":0}`)
	completionChild  = o(`{"version":0,"childId":"child","childCreatedAt":2,"mode":"continuable","label":"child task"}`)
)

type testRun struct{ events []sf.Event }

func (r testRun) RunType() string            { return "test" }
func (r testRun) FirstSeq() int              { return 0 }
func (r testRun) EventCount() int            { return len(r.events) }
func (r testRun) Expand() iter.Seq[sf.Event] { return slices.Values(r.events) }

type collectingContext struct{ events []sf.Event }

func (c *collectingContext) EmitEvent(event sf.Event) error {
	c.events = append(c.events, event)
	return nil
}
func (c *collectingContext) EmitRun(sf.EventRun) error { return errors.New("unexpected run") }

type migrated struct {
	cut    int
	events []sf.Event
}

type migrateOptions struct {
	seeded bool
	cut    *int
	run    bool
}

func completionMigrate(evs []sf.Event, facts []sf.Value, options migrateOptions) (*migrated, error) {
	children := make([]sf.Value, len(facts))
	for i, value := range facts {
		object, ok := sf.AsObject(value)
		if !ok || !object.Has("version") {
			children[i] = value
			continue
		}
		fact, err := v4.CatalogFact(value, "")
		if err != nil {
			return nil, err
		}
		descriptor := sf.NewObject("version", 3, "provider", "spawn", "mode", fact.At("mode"))
		if !sf.IsUndefined(fact.At("label")) {
			descriptor.Set("label", fact.At("label"))
		}
		children[i] = sf.NewObject("childId", fact.At("childId"), "childCreatedAt", fact.At("childCreatedAt"), "descriptorCount", 1, "descriptor", descriptor)
	}
	migration := v4.CreateSessionFormatV3ToV4(children)
	source := completionHeader.With("isSeeded", options.seeded)
	if options.seeded {
		source = source.With("parentSession", "ancestor")
	}
	cut := sf.UnknownCount
	if options.cut != nil {
		cut = sf.Count(*options.cut)
	} else if !options.seeded {
		cut = sf.Count(0)
	}
	stage, err := migration.CreateStage(sf.MigrationStageInput{
		SourceHeader: source, TargetHeader: completionHeader.With("version", 4, "isSeeded", options.seeded),
		SourceKind: "decoded", SourceInheritedEventCount: cut,
	})
	if err != nil {
		return nil, err
	}
	context := &collectingContext{}
	if options.run {
		if err := stage.TransformRun(testRun{evs}, context); err != nil {
			return nil, err
		}
	} else {
		for _, event := range evs {
			if err := stage.TransformEvent(event, context); err != nil {
				return nil, err
			}
		}
	}
	finished, err := stage.Finish(context)
	if err != nil {
		return nil, err
	}
	return &migrated{cut: finished, events: context.events}, nil
}

func migrateEvents(t *testing.T, evs []sf.Event, facts ...sf.Value) []sf.Event {
	t.Helper()
	result, err := completionMigrate(evs, facts, migrateOptions{})
	expectNoError(t, err)
	return result.events
}

func TestV3ParentCatalogCompletion(t *testing.T) {
	child := completionChild
	catalogRow := func(seq, time int, data sf.Value) sf.Event {
		return sf.NewObject("type", "subagent/catalog", "seq", seq, "time", time, "data", data)
	}
	seededOpts := migrateOptions{seeded: true}

	t.Run("interprets V1 descriptors and includes an evidence source path in diagnostics", func(t *testing.T) {
		expectJSON(t, must(v4.ChildCatalogFact(o(`{"childId":"child","childCreatedAt":2,"descriptorCount":1,"descriptor":{"version":1,"provider":"spawn","label":"legacy child"}}`))),
			`{"version":0,"childId":"child","childCreatedAt":2,"mode":"continuable","label":"legacy child"}`)
		if got := v4.ChildCatalogSubject(o(`{"childId":"child","sourcePath":"/tmp/session.v3.jsonl"}`)); got != "Session child (raw log: /tmp/session.v3.jsonl)" {
			t.Fatalf("subject %q", got)
		}
	})

	t.Run("appends deterministic child facts without changing source events", func(t *testing.T) {
		source := events(j(`{"type":"feedback/record","seq":0,"time":10,"data":{"text":"retained"}}`))
		result := must(completionMigrate(source, []sf.Value{child}, migrateOptions{}))
		if result.events[0] != source[0] {
			t.Fatal("expected the same source event")
		}
		expectEqual(t, result.events[1], catalogRow(1, 10, child))
		again := must(completionMigrate(source, []sf.Value{child}, migrateOptions{}))
		if again.cut != result.cut {
			t.Fatal("cut differs")
		}
		expectEqual(t, eventsValue(again.events), eventsValue(result.events))
		if len(source) != 1 {
			t.Fatal("source changed")
		}
	})

	t.Run("preserves existing facts and adds only missing children", func(t *testing.T) {
		source := []sf.Event{catalogRow(0, 5, child)}
		expectEqual(t, eventsValue(migrateEvents(t, source, child, child)), eventsValue(source))
		if n := len(migrateEvents(t, source, child, child.With("childId", "second"))); n != 2 {
			t.Fatalf("got %d events", n)
		}
	})

	t.Run("does not treat inherited catalog membership as owned", func(t *testing.T) {
		source := []sf.Event{catalogRow(0, 1, child), o(`{"type":"session/end-seed","seq":1,"time":2,"data":{"inherited":true}}`)}
		result := must(completionMigrate(source, []sf.Value{child}, seededOpts))
		if result.cut != 1 {
			t.Fatalf("cut %d", result.cut)
		}
		expectMatch(t, result.events[2], sf.NewObject("type", "subagent/catalog", "seq", 2, "data", child))
	})

	t.Run("validates catalog payloads only after the final inherited seed marker", func(t *testing.T) {
		opaque := o(`{"type":"subagent/catalog","seq":0,"time":1,"data":{"version":99}}`)
		seed := o(`{"type":"session/end-seed","seq":1,"time":2,"data":{"inherited":true}}`)
		source := []sf.Event{opaque, seed, opaque.With("seq", 2), seed.With("seq", 3)}
		expectEqual(t, eventsValue(must(completionMigrate(source, []sf.Value{child}, seededOpts)).events),
			eventsValue(append(slices.Clone(source), catalogRow(4, 2, child))))
		_, err := completionMigrate(append(slices.Clone(source), opaque.With("seq", 4)), nil, seededOpts)
		expectErrorText(t, err, "supported versioned")
		_, err = completionMigrate([]sf.Event{opaque}, nil, migrateOptions{})
		expectErrorText(t, err, "supported versioned")
	})

	t.Run("requires explicit corpus facts and refuses conflicting identities", func(t *testing.T) {
		_, err := v4.SessionFormatV3ToV4.CreateStage(sf.MigrationStageInput{SourceHeader: completionHeader, TargetHeader: completionHeader.With("version", 4),
			SourceKind: "decoded", SourceInheritedEventCount: sf.Count(0)})
		expectErrorText(t, err, "explicit historical child facts")
		_, err = completionMigrate(nil, []sf.Value{child.With("mode", "invalid")}, migrateOptions{})
		expectErrorText(t, err, "supported versioned")
		_, err = completionMigrate([]sf.Event{catalogRow(0, 2, child)}, []sf.Value{child.With("childCreatedAt", 3)}, migrateOptions{})
		expectErrorText(t, err, "conflicts")
	})

	t.Run("extracts the own descriptor after a fork prefix", func(t *testing.T) {
		artifact := &sf.Artifact{
			Header:              completionHeader.With("id", "child", "createdAt", 2, "origin", "subagent", "parentSession", "parent", "isSeeded", true),
			InheritedEventCount: 1,
			Events: events(
				j(`{"type":"subagent/descriptor","seq":0,"time":1,"data":{"version":3,"mode":"one-shot","provider":"fork"}}`),
				j(`{"type":"subagent/descriptor","seq":1,"time":2,"data":{"version":3,"mode":"continuable","provider":"fork","label":"child task"}}`),
			),
		}
		expectEqual(t, must(v4.ChildCatalogFact(must(v4.HistoricalChildCatalogSource(artifact)))), child)
		unknown := j(`[{"data":{"childId":"child","mode":"unknown"}}]`)
		expectMatch(t, eventsValue(migrateEvents(t, nil, must(v4.HistoricalChildCatalogSource(&sf.Artifact{Header: artifact.Header, Events: artifact.Events})))), unknown)
		expectMatch(t, eventsValue(migrateEvents(t, nil, must(v4.HistoricalChildCatalogSource(&sf.Artifact{Header: artifact.Header, InheritedEventCount: 1, Events: []sf.Event{}})))), unknown)
	})

	t.Run("orders tied and differently dated children independently of directory enumeration", func(t *testing.T) {
		children := []sf.Value{child.With("childId", "z"), child.With("childId", "a"), child.With("childId", "first", "childCreatedAt", 1)}
		got := migrateEvents(t, nil, children...)
		data := make([]sf.Value, len(got))
		for i, e := range got {
			data[i] = e.At("data")
		}
		expectEqual(t, data, sf.Arr(children[2], children[1], children[0]))
		expectEqual(t, got[0].At("time"), 1)
	})

	t.Run("rejects duplicates, sparse events, and missing or inconsistent seed cuts", func(t *testing.T) {
		catalog := catalogRow(0, 1, child)
		_, err := completionMigrate([]sf.Event{catalog, catalog.With("seq", 1)}, nil, migrateOptions{})
		expectErrorText(t, err, "duplicate")
		_, err = completionMigrate([]sf.Event{catalog.With("seq", 1)}, nil, migrateOptions{})
		expectErrorText(t, err, "dense")
		_, err = completionMigrate(nil, nil, seededOpts)
		expectErrorText(t, err, "inherited event count")
		one := 1
		_, err = completionMigrate(nil, nil, migrateOptions{cut: &one})
		expectErrorText(t, err, "disagrees")
		expectEqual(t, eventsValue(must(completionMigrate([]sf.Event{catalog}, nil, migrateOptions{run: true})).events), sf.Arr(catalog))
	})

	t.Run("refuses target delivery activation and invalid current delivery ownership", func(t *testing.T) {
		preceding := o(`{"type":"feedback/record","seq":0,"time":1,"data":{"text":"prior"}}`)
		delivery := o(`{"type":"session-log-deepseek/delivery-accepted","seq":1,"time":1,"data":{"sessionId":"other","throughSeq":0,"sessionFormatVersion":4}}`)
		_, err := completionMigrate([]sf.Event{preceding, delivery}, nil, migrateOptions{})
		expectErrorText(t, err, "claims target format v4")
		_, err = completionMigrate([]sf.Event{preceding, delivery.With("data", delivery.At("data").(*sf.Object).With("sessionFormatVersion", 3))}, nil, migrateOptions{})
		expectErrorText(t, err, "wrong Session")
	})

	t.Run("retains unknown children while validating available descriptor fields", func(t *testing.T) {
		artifact := &sf.Artifact{Header: completionHeader.With("origin", "subagent", "parentSession", "parent"), Events: []sf.Event{}}
		_, err := v4.HistoricalChildCatalogSource(&sf.Artifact{Header: completionHeader, Events: []sf.Event{}})
		expectErrorText(t, err, "direct parent")
		for _, data := range []sf.Value{nil, j(`{}`), j(`{"version":4,"mode":"one-shot","provider":"spawn"}`)} {
			source := must(v4.HistoricalChildCatalogSource(&sf.Artifact{Header: artifact.Header, Events: []sf.Event{
				sf.NewObject("type", "subagent/descriptor", "seq", 0, "time", 1, "data", data)}}))
			expectMatch(t, eventsValue(migrateEvents(t, nil, source)), j(`[{"data":{"childId":"parent","mode":"unknown"}}]`))
		}
		for _, value := range []sf.Value{nil, child.With("version", 2), child.With("childId", nil), child.With("label", nil), child.With("childCreatedAt", -1)} {
			_, err := completionMigrate(nil, []sf.Value{value}, migrateOptions{})
			expectAnyError(t, err)
		}
		if n := len(migrateEvents(t, nil, j(`{"version":0,"childId":"one-shot","childCreatedAt":2,"mode":"one-shot"}`))); n != 1 {
			t.Fatalf("got %d events", n)
		}
	})

	for _, descriptor := range []sf.Value{nil, j(`{"version":99}`)} {
		t.Run("retains existing catalog extensions without interpreting unavailable descriptors: "+sf.Stringify(descriptor), func(t *testing.T) {
			source := []sf.Event{catalogRow(0, 1, child.With("plugin", "retained"))}
			count := 1
			if descriptor == nil {
				count = 0
			}
			evidence := sf.NewObject("childId", "child", "childCreatedAt", 2, "descriptorCount", count, "descriptor", descriptor)
			expectEqual(t, eventsValue(migrateEvents(t, source, evidence)), eventsValue(source))
		})
	}

	t.Run("keeps parent facts authoritative when a child has multiple own descriptors", func(t *testing.T) {
		source := []sf.Event{catalogRow(0, 1, child.With("extension", o(`{"retained":true}`)))}
		evidence := o(`{"childId":"child","childCreatedAt":2,"descriptorCount":2,"descriptor":{"version":3,"mode":"one-shot","provider":"spawn","label":"ambiguous child identity"}}`)
		expectEqual(t, eventsValue(migrateEvents(t, source, evidence)), eventsValue(source))
		_, err := completionMigrate(source, []sf.Value{evidence.With("childCreatedAt", 3)}, migrateOptions{})
		expectErrorText(t, err, "conflicts")
	})

	for _, kind := range []string{"missing", "unknown", "multiple"} {
		t.Run("continues catalog backfill after "+kind+" child evidence", func(t *testing.T) {
			var descriptor sf.Value = j(`{"version":3,"mode":"one-shot","provider":"spawn"}`)
			count := 2
			switch kind {
			case "missing":
				descriptor, count = nil, 0
			case "unknown":
				descriptor, count = j(`{"version":99}`), 1
			}
			unavailable := sf.NewObject("childId", "unavailable", "childCreatedAt", 1, "descriptorCount", count, "descriptor", descriptor)
			expectEqual(t, eventsValue(migrateEvents(t, nil, child, unavailable)), sf.Arr(
				o(`{"type":"subagent/catalog","seq":0,"time":1,"data":{"version":1,"childId":"unavailable","childCreatedAt":1,"mode":"unknown"}}`),
				catalogRow(1, 1, child),
			))
		})
	}

	t.Run("refuses malformed supplemental evidence and known descriptor conflicts", func(t *testing.T) {
		for _, source := range []sf.Value{nil, j(`{}`), j(`{"childId":"child","childCreatedAt":2,"descriptor":null,"descriptorCount":-1}`)} {
			_, err := completionMigrate(nil, []sf.Value{source}, migrateOptions{})
			expectAnyError(t, err)
		}
		source := o(`{"childId":"child","childCreatedAt":2,"descriptorCount":1,"descriptor":{"version":3,"mode":"continuable","label":"child task"}}`)
		_, err := completionMigrate(nil, []sf.Value{source}, migrateOptions{})
		expectErrorText(t, err, "invalid subagent descriptor provider")
		existing := []sf.Event{catalogRow(0, 1, child)}
		descriptor := source.At("descriptor").(*sf.Object).With("provider", "spawn", "label", "different")
		_, err = completionMigrate(existing, []sf.Value{source.With("descriptor", descriptor)}, migrateOptions{})
		expectErrorText(t, err, "conflicts")
	})

	t.Run("validates predecessor delivery before preserving its generation identity", func(t *testing.T) {
		prior := o(`{"type":"feedback/record","seq":0,"time":1,"data":{"text":"prior"}}`)
		marker := o(`{"type":"session-log-deepseek/delivery-accepted","seq":1,"time":1,"data":{"sessionId":"ancestor","throughSeq":0,"sessionFormatVersion":3}}`)
		seed := o(`{"type":"session/end-seed","seq":2,"time":2,"data":{"inherited":true}}`)
		expectEqual(t, eventsValue(must(completionMigrate([]sf.Event{prior, marker, seed}, nil, seededOpts)).events), sf.Arr(prior, marker, seed))
		_, err := completionMigrate([]sf.Event{prior, seed.With("seq", 1), marker.With("seq", 2)}, nil, seededOpts)
		expectErrorText(t, err, "wrong Session")
		markerData := marker.At("data").(*sf.Object)
		if n := len(migrateEvents(t, []sf.Event{prior, marker.With("data", markerData.With("sessionFormatVersion", 2))})); n != 2 {
			t.Fatalf("got %d events", n)
		}
		if n := len(migrateEvents(t, []sf.Event{prior, marker.With("data", markerData.With("sessionId", "parent"))})); n != 2 {
			t.Fatalf("got %d events", n)
		}
		expectJSON(t, must(v4.ChildCatalogFact(must(v4.HistoricalChildCatalogSource(&sf.Artifact{
			Header: completionHeader.With("origin", "subagent", "parentSession", "ancestor"),
			Events: events(j(`{"type":"subagent/descriptor","seq":0,"time":1,"data":{"version":3,"mode":"one-shot","provider":"spawn"}}`)),
		})))), `{"version":0,"childId":"parent","childCreatedAt":1,"mode":"one-shot"}`)
	})
}
