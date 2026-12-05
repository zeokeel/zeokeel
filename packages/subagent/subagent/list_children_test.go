// Port of DSH packages/subagent/subagent/tests/list-children.spec.ts.
//
// Descendant discovery over parent-owned catalogs: settled local children,
// external leaves, unknown children as diagnostics, per-branch diagnostics for
// unreadable catalogs, the missing-service refusals, and cancellation.

package subagent_test

import (
	"context"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
)

// settle runs one activation to its result and releases it.
func settle(t *testing.T, activation *subagent.Activation) {
	t.Helper()
	if _, err := activation.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := activation.Dispose(); err != nil {
		t.Fatal(err)
	}
}

// TestListDescendantsReportsSettledLocalChildren proves a cataloged child is
// listed once with its mode, label, name, path and edge depth.
func TestListDescendantsReportsSettledLocalChildren(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-list-parent", t.TempDir())
	h.adapter.steps = [][]llm.StreamChunk{textChunks("done")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "first task", Name: "worker",
		Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	settle(t, started)
	entries, err := h.runtime.ListDescendants(parent.ID(), context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries = %+v", entries)
	}
	entry := entries[0]
	if entry.Kind != subagent.ListKindChild || entry.ID != started.ChildID || entry.Mode != subagent.CatalogContinuable ||
		entry.Label != "first task" || entry.Name != "worker" || entry.Depth != 1 || entry.ParentID != parent.ID() {
		t.Fatalf("entry = %+v", entry)
	}
	if entry.Path == nil || *entry.Path != "worker" {
		t.Fatalf("path = %v", entry.Path)
	}
	if entry.Activity != "inactive" || entry.HasChildren {
		t.Fatalf("activity = %q hasChildren = %v", entry.Activity, entry.HasChildren)
	}
	// A caller-delivered external run is not cataloged and never appears.
	t.Cleanup(func() {})
	if _, err := h.runtime.RegisterProvider(&stubProvider{name: "external", capabilities: allCapabilities()}); err != nil {
		t.Fatal(err)
	}
	external, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "external", Label: "external work", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
	})
	if err != nil {
		t.Fatal(err)
	}
	settle(t, external)
	entries, err = h.runtime.ListDescendants(parent.ID(), context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("caller-delivered runs must not be cataloged: %+v", entries)
	}
}

// TestListDescendantsReportsExternalLeavesAndUnknownChildren proves external
// children are leaves and unknown children are diagnostics.
func TestListDescendantsReportsExternalLeavesAndUnknownChildren(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-list-modes", t.TempDir())
	if _, err := h.runtime.RegisterProvider(&stubProvider{name: "external", capabilities: allCapabilities()}); err != nil {
		t.Fatal(err)
	}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "external", Label: "Review", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	settle(t, started)
	// One unknown-mode child recorded by a newer producer: its Session exists
	// (so its catalog is readable) but its mode is unreadable here.
	unknown, err := h.sessions.Create(h.root, "newer-child", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := unknown.Append(subagent.EventCatalog, subagent.CatalogEvent{
		Version: 3, ChildID: "leaf-child", ChildCreatedAt: 3, Mode: subagent.CatalogContinuable,
		Label: "leaf", Name: "leaf",
	}, nil); err != nil {
		t.Fatal(err)
	}
	leaf, err := h.sessions.Create(h.root, "leaf-child", nil)
	if err != nil {
		t.Fatal(err)
	}
	leaf.Seq() // the leaf Session exists but has no catalog of its own
	if _, err := parent.Session().Append(subagent.EventCatalog, subagent.CatalogEvent{
		Version: 1, ChildID: "newer-child", ChildCreatedAt: 2, Mode: subagent.CatalogUnknown,
	}, nil); err != nil {
		t.Fatal(err)
	}
	entries, err := h.runtime.ListDescendants(parent.ID(), context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("entries = %+v", entries)
	}
	if entries[0].Kind != subagent.ListKindChild || entries[0].Mode != subagent.CatalogExternal ||
		entries[0].Label != "Review" || entries[0].HasChildren {
		t.Fatalf("external entry = %+v", entries[0])
	}
	if entries[1].Kind != subagent.ListKindDiagnostic || entries[1].Reason != subagent.DiagnosticUnsupported ||
		entries[1].ID != "newer-child" || entries[1].Mode != "" || entries[1].Depth != 1 {
		t.Fatalf("unknown entry = %+v", entries[1])
	}
	// The unknown child stays a traversal node: its continuable child is
	// listed one level deeper.
	if len(entries) != 3 || entries[2].ID != "leaf-child" || entries[2].Depth != 2 || entries[2].ParentID != "newer-child" {
		t.Fatalf("traversal below the unknown child = %+v", entries)
	}
}

// TestListDescendantsReportsUnavailableBranch proves one unreadable child
// catalog becomes an unavailable diagnostic without failing the listing.
func TestListDescendantsReportsUnavailableBranch(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-list-unavailable", t.TempDir())
	// A catalog entry whose child Session does not exist.
	if _, err := parent.Session().Append(subagent.EventCatalog, subagent.CatalogEvent{
		Version: 3, ChildID: "gone-child", ChildCreatedAt: 1, Mode: subagent.CatalogContinuable,
		Label: "gone", Name: "gone",
	}, nil); err != nil {
		t.Fatal(err)
	}
	entries, err := h.runtime.ListDescendants(parent.ID(), context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Kind != subagent.ListKindDiagnostic ||
		entries[0].Reason != subagent.DiagnosticUnavailable || entries[0].ID != "gone-child" {
		t.Fatalf("entries = %+v", entries)
	}
}

// TestListDescendantsReturnsNothingForAnEmptyCatalog proves an empty root
// catalog lists no descendants.
func TestListDescendantsReturnsNothingForAnEmptyCatalog(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-list-empty", t.TempDir())
	entries, err := h.runtime.ListDescendants(parent.ID(), context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("entries = %+v", entries)
	}
}

// TestListDescendantsFailsWithoutTheQueryService proves the listing refuses
// when the Session query service is absent.
func TestListDescendantsFailsWithoutTheQueryService(t *testing.T) {
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	mount(t, ctx, session.Plugin{}, nil)
	if _, err := subagent.ListDescendants(ctx, "parent", context.Background()); !isSubagentCode(err, subagent.CodeControlQueryUnavailable) {
		t.Fatalf("missing query service = %v", err)
	}
}

// TestListDescendantsFailsWithoutTheSessionStore proves the listing refuses
// before reading when the Session store is absent.
func TestListDescendantsFailsWithoutTheSessionStore(t *testing.T) {
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	if _, err := subagent.ListDescendants(ctx, "parent", context.Background()); !isSubagentCode(err, subagent.CodeControlSessionStoreUnavailable) {
		t.Fatalf("missing session store = %v", err)
	}
}

// TestListDescendantsHonoursCancellation proves a cancelled listing stops
// before observing the root.
func TestListDescendantsHonoursCancellation(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-list-cancelled", t.TempDir())
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := h.runtime.ListDescendants(parent.ID(), cancelled); !isSubagentCode(err, subagent.CodeCancelled) {
		t.Fatalf("cancelled listing = %v", err)
	}
}

// TestResolveNameFindsNestedMembers proves a model-supplied name resolves to
// its durable child id and an unknown name is treated as an id.
func TestResolveNameFindsNestedMembers(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-list-resolve", t.TempDir())
	h.adapter.steps = [][]llm.StreamChunk{textChunks("done")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Name: "worker", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	settle(t, started)
	resolved, err := h.runtime.ResolveName(parent, "worker", context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if resolved != started.ChildID {
		t.Fatalf("resolved = %q, want %q", resolved, started.ChildID)
	}
	root, err := h.runtime.ResolveName(parent, subagent.ROOT_AGENT_NAME, context.Background())
	if err != nil || root != parent.ID() {
		t.Fatalf("root name = %q, %v", root, err)
	}
	// An unknown single token is returned verbatim (it may be an id); a path
	// that cannot be resolved is a named miss.
	verbatim, err := h.runtime.ResolveName(parent, "some-child-id", context.Background())
	if err != nil || verbatim != "some-child-id" {
		t.Fatalf("verbatim = %q, %v", verbatim, err)
	}
	if _, err := h.runtime.ResolveName(parent, "worker/checker", context.Background()); !isSubagentCode(err, subagent.CodeAgentNameNotFound) {
		t.Fatalf("missing path = %v", err)
	}
}
