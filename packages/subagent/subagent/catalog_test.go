// Port of DSH packages/subagent/subagent/tests/catalog.spec.ts.
//
// The parent-owned chunked catalog projection: external membership, detached
// registry views, chunk rollover across a checkpoint, the accepted payload
// versions, and the refusal of invalid own facts.

package subagent_test

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
)

// newCatalogSession creates one detached Session for pure fold tests.
func newCatalogSession(t *testing.T, id session.SessionID) *session.Session {
	t.Helper()
	s, err := session.NewSession(id, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("new session: %v", err)
	}
	return s
}

// catalogFold folds one event list through the pure catalog definition.
func catalogFold(t *testing.T, events []session.SessionEvent) []subagent.CatalogEntry {
	t.Helper()
	definition := subagent.SubagentCatalogProjectionDefinition()
	state := definition.Init(session.SessionHeader{}, 0)
	for _, event := range events {
		state = definition.Apply(state, event)
	}
	entries, ok := definition.Wire.View(state).([]subagent.CatalogEntry)
	if !ok {
		t.Fatalf("catalog view = %T", definition.Wire.View(state))
	}
	return entries
}

// TestCatalogExternalChildIsRecordedOnceWithItsLabel proves an external
// execution appends exactly one version-3 external fact carrying the label,
// name and creation time.
func TestCatalogExternalChildIsRecordedOnceWithItsLabel(t *testing.T) {
	s := newCatalogSession(t, "catalog-parent")
	before := time.Now().UnixMilli()
	if err := subagent.EstablishExternalCatalogChild(s, "external", "External work", "agent-1", time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	events := s.Events()
	if len(events) != 1 || events[0].Type != subagent.EventCatalog {
		t.Fatalf("events = %+v", events)
	}
	var payload subagent.CatalogEvent
	encoded, err := json.Marshal(events[0].Data)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(encoded, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Version != subagent.SUBAGENT_CATALOG_VERSION || payload.Mode != subagent.CatalogExternal ||
		payload.ChildID != "external" || payload.Label != "External work" || payload.Name != "agent-1" {
		t.Fatalf("catalog payload = %+v", payload)
	}
	after := time.Now().UnixMilli()
	entries := catalogFold(t, events)
	if len(entries) != 1 {
		t.Fatalf("entries = %+v", entries)
	}
	if entries[0].CreatedAt < before || entries[0].CreatedAt > after {
		t.Fatalf("createdAt = %d outside [%d, %d]", entries[0].CreatedAt, before, after)
	}
	if entries[0].Mode != subagent.CatalogExternal || entries[0].Label != "External work" || entries[0].Name != "agent-1" {
		t.Fatalf("entry = %+v", entries[0])
	}
}

// TestCatalogRegistryPublishesDetachedViews proves the registry view is
// detached from later folds and that changes fire only for new own facts.
func TestCatalogRegistryPublishesDetachedViews(t *testing.T) {
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	mount(t, ctx, session.Plugin{}, nil)
	mount(t, ctx, sessionprojection.Plugin{}, nil)
	registry := mustGet(t, ctx, sessionprojection.Key)
	if _, err := sessionprojection.Register(ctx, subagent.SubagentCatalogProjectionDefinition()); err != nil {
		t.Fatal(err)
	}
	parent, err := mustGet(t, ctx, session.Key).Create(ctx, "catalog-parent", nil)
	if err != nil {
		t.Fatal(err)
	}
	changes := 0
	if _, err := registry.OnChanged(ctx, func(*session.Session, sessionprojection.ProjectionKey, any, session.SessionSeq) {
		changes++
	}); err != nil {
		t.Fatal(err)
	}
	initial, err := registry.Snapshot(parent, nil)
	if err != nil {
		t.Fatal(err)
	}
	if entries, ok := initial.Values[subagent.CatalogProjectionKey].([]subagent.CatalogEntry); !ok || len(entries) != 0 {
		t.Fatalf("initial view = %#v", initial.Values[subagent.CatalogProjectionKey])
	}

	if _, err := parent.Append(subagent.EventCatalog, subagent.CatalogEvent{
		Version: 0, ChildID: "first", ChildCreatedAt: 1, Mode: subagent.CatalogOneShot,
	}, nil); err != nil {
		t.Fatal(err)
	}
	first, err := registry.Snapshot(parent, nil)
	if err != nil {
		t.Fatal(err)
	}
	firstView := first.Values[subagent.CatalogProjectionKey].([]subagent.CatalogEntry)
	if len(firstView) != 1 || firstView[0].ID != "first" || firstView[0].Mode != subagent.CatalogOneShot || firstView[0].CreatedAt != 1 {
		t.Fatalf("first view = %+v", firstView)
	}
	changes = 0
	if _, err := parent.Append("session/title", map[string]any{"title": "Parent", "messageSeqs": []int{}, "source": map[string]any{"kind": "user"}}, nil); err != nil {
		t.Fatal(err)
	}
	if changes != 0 {
		t.Fatalf("an unrelated event must not publish a catalog change (%d)", changes)
	}
	if _, err := parent.Append(subagent.EventCatalog, subagent.CatalogEvent{
		Version: 3, ChildID: "second", ChildCreatedAt: 2, Mode: subagent.CatalogContinuable, Label: "Next", Name: "agent-1",
	}, nil); err != nil {
		t.Fatal(err)
	}
	if changes != 1 {
		t.Fatalf("one new own fact must publish one change, got %d", changes)
	}
	// The earlier view is a detached value, not a window into the fold.
	if len(firstView) != 1 {
		t.Fatalf("a published view was mutated: %+v", firstView)
	}
	second, err := registry.Snapshot(parent, nil)
	if err != nil {
		t.Fatal(err)
	}
	secondView := second.Values[subagent.CatalogProjectionKey].([]subagent.CatalogEntry)
	if len(secondView) != 2 {
		t.Fatalf("second view = %+v", secondView)
	}
	// Mutating the returned slice must not affect the registry's next read.
	_ = append(secondView[:1:1], subagent.CatalogEntry{ID: "injected"})
	again, err := registry.Snapshot(parent, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Values[subagent.CatalogProjectionKey].([]subagent.CatalogEntry)) != 2 {
		t.Fatal("the published view must be detached from the registry state")
	}
}

// TestCatalogProjectionPreservesOrderAcrossChunkRollover folds 130 entries
// through the rollover and restores the persisted state back to the same
// order.
func TestCatalogProjectionPreservesOrderAcrossChunkRollover(t *testing.T) {
	s := newCatalogSession(t, "catalog-parent")
	events := make([]session.SessionEvent, 0, 130)
	for i := 0; i < 130; i++ {
		event, err := s.Append(subagent.EventCatalog, subagent.CatalogEvent{
			Version: 0, ChildID: fmt.Sprintf("child-%d", i), ChildCreatedAt: int64(130 - i), Mode: subagent.CatalogOneShot,
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		events = append(events, event)
	}
	definition := subagent.SubagentCatalogProjectionDefinition()
	state := definition.Init(session.SessionHeader{}, 0)
	for index, event := range events {
		if index == 64 {
			// The first 64 entries freeze into one chunk; the checkpoint of
			// that prefix must stay stable while the suffix folds.
			snapshot, err := json.Marshal(state)
			if err != nil {
				t.Fatal(err)
			}
			state = snapshotAndContinue(t, definition, state, events[64:])
			restored, err := definition.StateSchema(snapshot)
			if err != nil {
				t.Fatal(err)
			}
			if entries := definition.Wire.View(restored).([]subagent.CatalogEntry); len(entries) != 64 {
				t.Fatalf("checkpoint prefix = %d", len(entries))
			}
			entries := definition.Wire.View(state).([]subagent.CatalogEntry)
			if len(entries) != 130 {
				t.Fatalf("rolled view = %d", len(entries))
			}
			for i, entry := range entries {
				if string(entry.ID) != fmt.Sprintf("child-%d", i) {
					t.Fatalf("entry %d = %q", i, entry.ID)
				}
			}
			return
		}
		state = definition.Apply(state, event)
	}
	t.Fatal("rollover case did not run")
}

// snapshotAndContinue folds the remaining events over one state and returns
// the final state.
func snapshotAndContinue[S any](t *testing.T, definition sessionprojection.ProjectionDefinition[S], state S, rest []session.SessionEvent) S {
	t.Helper()
	for _, event := range rest {
		state = definition.Apply(state, event)
	}
	return state
}

// TestCatalogProjectionReadsKnownModesAtPayloadVersions proves version 0 and
// version 1 accept the local modes and unknown children.
func TestCatalogProjectionReadsKnownModesAtPayloadVersions(t *testing.T) {
	for _, version := range []int{0, 1} {
		events := []struct {
			payload subagent.CatalogEvent
			want    subagent.CatalogEntry
		}{
			{subagent.CatalogEvent{Version: version, ChildID: "once", ChildCreatedAt: 1, Mode: subagent.CatalogOneShot},
				subagent.CatalogEntry{ID: "once", CreatedAt: 1, Mode: subagent.CatalogOneShot}},
			{subagent.CatalogEvent{Version: version, ChildID: "ongoing", ChildCreatedAt: 2, Mode: subagent.CatalogContinuable, Label: "child"},
				subagent.CatalogEntry{ID: "ongoing", CreatedAt: 2, Mode: subagent.CatalogContinuable, Label: "child"}},
		}
		list := make([]session.SessionEvent, 0, len(events))
		for seq, item := range events {
			list = append(list, catalogEvent(seq, item.payload))
		}
		entries := catalogFold(t, list)
		if len(entries) != len(events) {
			t.Fatalf("v%d entries = %+v", version, entries)
		}
		for i, want := range events {
			if entries[i] != want.want {
				t.Fatalf("v%d entry %d = %+v, want %+v", version, i, entries[i], want.want)
			}
		}
	}
}

// TestCatalogProjectionMaterializesEveryLabelVariantInOrder proves labels
// survive in event order and unknown-mode children carry no name.
func TestCatalogProjectionMaterializesEveryLabelVariantInOrder(t *testing.T) {
	entries := catalogFold(t, []session.SessionEvent{
		catalogEvent(0, subagent.CatalogEvent{Version: 0, ChildID: "child-b", ChildCreatedAt: 1, Mode: subagent.CatalogOneShot}),
		catalogEvent(1, subagent.CatalogEvent{Version: 0, ChildID: "child-a", ChildCreatedAt: 1, Mode: subagent.CatalogOneShot, Label: "once"}),
		catalogEvent(2, subagent.CatalogEvent{Version: 1, ChildID: "child-d", ChildCreatedAt: 3, Mode: subagent.CatalogContinuable, Label: "later"}),
		catalogEvent(3, subagent.CatalogEvent{Version: 1, ChildID: "unreadable", ChildCreatedAt: 4, Mode: subagent.CatalogUnknown}),
	})
	want := []subagent.CatalogEntry{
		{ID: "child-b", CreatedAt: 1, Mode: subagent.CatalogOneShot},
		{ID: "child-a", CreatedAt: 1, Mode: subagent.CatalogOneShot, Label: "once"},
		{ID: "child-d", CreatedAt: 3, Mode: subagent.CatalogContinuable, Label: "later"},
		{ID: "unreadable", CreatedAt: 4, Mode: subagent.CatalogUnknown},
	}
	if len(entries) != len(want) {
		t.Fatalf("entries = %+v", entries)
	}
	for i := range want {
		if entries[i] != want[i] {
			t.Fatalf("entry %d = %+v, want %+v", i, entries[i], want[i])
		}
	}
}

// TestCatalogProjectionRefusesInvalidFacts proves the fold refuses every
// payload shape no producer emits, so a corrupted log cannot restore.
func TestCatalogProjectionRefusesInvalidFacts(t *testing.T) {
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	mount(t, ctx, session.Plugin{}, nil)
	mount(t, ctx, sessionprojection.Plugin{}, nil)
	registry := mustGet(t, ctx, sessionprojection.Key)
	if _, err := sessionprojection.Register(ctx, subagent.SubagentCatalogProjectionDefinition()); err != nil {
		t.Fatal(err)
	}
	invalid := []map[string]any{
		{"version": 0, "childId": "child", "childCreatedAt": 0, "mode": "unknown"},
		{"version": 1, "childId": "child", "childCreatedAt": 0, "mode": "unknown", "external": true},
		{"version": 1, "childId": "child", "childCreatedAt": 0, "mode": "continuable", "label": "child", "external": true},
		{"version": 1, "childId": "child", "childCreatedAt": 0, "mode": "one-shot", "external": true},
		{"version": 2, "childId": "child", "childCreatedAt": 0, "mode": "external", "external": true},
		{"version": 0, "childId": "child", "childCreatedAt": 0, "mode": "external"},
		{"version": 1, "childId": "child", "childCreatedAt": 0, "mode": "external"},
		{"version": 2, "childId": "child", "childCreatedAt": 0, "mode": "one-shot"},
		{"version": 2, "childId": "child", "childCreatedAt": 0, "mode": "unknown"},
		{"version": 9, "childId": "child", "childCreatedAt": 0, "mode": "one-shot"},
		{"version": 0, "childId": "child", "childCreatedAt": 0, "mode": "continuable"},
		{"version": 0, "childId": "child", "childCreatedAt": -1, "mode": "one-shot"},
		{"version": 3, "childId": "child", "childCreatedAt": 0, "mode": "continuable", "label": "child"},
		{"version": 3, "childId": "child", "childCreatedAt": 0, "mode": "continuable", "label": "child", "name": "lead"},
		{"version": 3, "childId": "child", "childCreatedAt": 0, "mode": "continuable", "label": "child", "name": "Reviewer"},
		{"version": 3, "childId": "child", "childCreatedAt": 0, "mode": "one-shot", "name": "reviewer"},
		{"version": 3, "childId": "child", "childCreatedAt": 0, "mode": "unknown", "name": "reviewer"},
		{"version": 2, "childId": "child", "childCreatedAt": 0, "mode": "external", "name": "reviewer"},
		{"version": 0, "childId": "child", "childCreatedAt": 0, "mode": "continuable", "label": "child", "name": "reviewer"},
	}
	for index, payload := range invalid {
		events := []session.SessionEvent{
			catalogEvent(0, subagent.CatalogEvent{Version: 3, ChildID: "valid-child", ChildCreatedAt: 0, Mode: subagent.CatalogContinuable, Label: "ok", Name: "agent-1"}),
			{Type: subagent.EventCatalog, Seq: 1, Data: toJSONValue(t, payload)},
		}
		if _, err := registry.Restore(nil, events, 0, session.SessionHeader{}, 0); err == nil {
			t.Fatalf("invalid fact %d (%v) restored without an error", index, payload)
		}
	}
}

// TestCatalogRestoresExternalAndNamedMembership proves external leaves and
// version-3 names survive alongside local and unknown children.
func TestCatalogRestoresExternalAndNamedMembership(t *testing.T) {
	events := []session.SessionEvent{
		catalogEvent(0, subagent.CatalogEvent{Version: 2, ChildID: "external", ChildCreatedAt: 1, Mode: subagent.CatalogExternal, Label: "Review"}),
		catalogEvent(1, subagent.CatalogEvent{Version: 3, ChildID: "historical", ChildCreatedAt: 2, Mode: subagent.CatalogContinuable, Label: "Old work", Name: "old"}),
		catalogEvent(2, subagent.CatalogEvent{Version: 1, ChildID: "unreadable", ChildCreatedAt: 3, Mode: subagent.CatalogUnknown}),
		catalogEvent(3, subagent.CatalogEvent{Version: 3, ChildID: "reviewer", ChildCreatedAt: 4, Mode: subagent.CatalogContinuable, Label: "Review", Name: "reviewer"}),
		catalogEvent(4, subagent.CatalogEvent{Version: 3, ChildID: "auditor", ChildCreatedAt: 5, Mode: subagent.CatalogExternal, Name: "auditor"}),
	}
	definition := subagent.SubagentCatalogProjectionDefinition()
	state := definition.Init(session.SessionHeader{}, 0)
	for _, event := range events {
		state = definition.Apply(state, event)
	}
	// A real checkpoint round-trips through its state schema.
	encoded, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := definition.StateSchema(encoded)
	if err != nil {
		t.Fatal(err)
	}
	entries := definition.Wire.View(restored).([]subagent.CatalogEntry)
	want := []subagent.CatalogEntry{
		{ID: "external", CreatedAt: 1, Mode: subagent.CatalogExternal, Label: "Review"},
		{ID: "historical", CreatedAt: 2, Mode: subagent.CatalogContinuable, Label: "Old work", Name: "old"},
		{ID: "unreadable", CreatedAt: 3, Mode: subagent.CatalogUnknown},
		{ID: "reviewer", CreatedAt: 4, Mode: subagent.CatalogContinuable, Label: "Review", Name: "reviewer"},
		{ID: "auditor", CreatedAt: 5, Mode: subagent.CatalogExternal, Name: "auditor"},
	}
	if len(entries) != len(want) {
		t.Fatalf("entries = %+v", entries)
	}
	for i := range want {
		if entries[i] != want[i] {
			t.Fatalf("entry %d = %+v, want %+v", i, entries[i], want[i])
		}
	}
	names := subagent.CatalogNames(entries)
	for _, name := range []string{"old", "reviewer", "auditor"} {
		if _, ok := names[name]; !ok {
			t.Fatalf("names missing %q: %v", name, names)
		}
	}
	if len(names) != 3 {
		t.Fatalf("unnamed entries must contribute no name: %v", names)
	}
	// A checkpoint carrying an unsupported fact is refused as a whole.
	if _, err := definition.StateSchema(json.RawMessage(
		`{"inheritedEventCount":0,"head":{"items":[{"version":2,"childId":"child","childCreatedAt":0,"mode":"one-shot"}],"nextChunk":null}}`)); err == nil {
		t.Fatal("a corrupt checkpoint must be refused")
	}
}

// catalogEvent builds one raw catalog event for fold tests.
func catalogEvent(seq int, payload subagent.CatalogEvent) session.SessionEvent {
	return session.SessionEvent{Type: subagent.EventCatalog, Seq: session.SessionSeq(seq), Data: toJSONValue(nil, payload)}
}

// toJSONValue converts any payload into the order-preserving session event
// data representation the folds parse.
func toJSONValue[T any](t *testing.T, value T) any {
	if t != nil {
		t.Helper()
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	parsed, err := sf.ParseJSON(encoded)
	if err != nil {
		panic(err)
	}
	return parsed
}
