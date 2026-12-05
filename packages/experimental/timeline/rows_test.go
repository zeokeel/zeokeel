// The bundle's patch is data here, so the test pins it against the published
// package patch (when the npm packages are installed) and composes the row
// through the production Loader over a real host.

package timeline

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
	"github.com/zeokeel/zeokeel/third_party/include"
	cordisloader "github.com/zeokeel/zeokeel/third_party/loader"
)

// publishedPatch locates the installed npm patch for this bundle.
func publishedPatch(t *testing.T) string {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	path := filepath.Join(filepath.Dir(file), "..", "..", "..", "frontend", "node_modules", "@deepseek-ai",
		"dsh-timeline", "cordis.patch.yml")
	if _, err := os.Stat(path); err != nil {
		t.Skipf("published DSH packages are not installed at %s", path)
	}
	return path
}

// TestPatchParsesToTheRowTable pins the embedded patch to the Go rows.
func TestPatchParsesToTheRowTable(t *testing.T) {
	parsed, err := include.ParseEntryYAML(Patch)
	if err != nil {
		t.Fatal(err)
	}
	list, ok := cordisloader.AsSlice(parsed)
	if !ok || len(list) != 1 {
		t.Fatalf("patch = %#v", parsed)
	}
	layer, _ := cordisloader.AsMap(list[0])
	inserts, _ := cordisloader.AsSlice(layer["insert"])
	if len(inserts) != len(Rows) {
		t.Fatalf("embedded patch rows = %#v", layer["insert"])
	}
	for index, insert := range inserts {
		row, _ := cordisloader.AsMap(insert)
		if Rows[index].ID != row["id"] || Rows[index].Name != row["name"] {
			t.Fatalf("row %d = %+v, embedded %v", index, Rows[index], row)
		}
	}
}

func TestRowsMatchThePublishedPatch(t *testing.T) {
	raw, err := os.ReadFile(publishedPatch(t))
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != Patch {
		t.Fatalf("embedded patch differs from the published package:\n%s", raw)
	}
	parsed, err := include.ParseEntryYAML(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	list, ok := cordisloader.AsSlice(parsed)
	if !ok || len(list) != 1 {
		t.Fatalf("patch = %#v", parsed)
	}
	layer, _ := cordisloader.AsMap(list[0])
	inserts, ok := cordisloader.AsSlice(layer["insert"])
	if !ok || len(inserts) != len(Rows) {
		t.Fatalf("insert rows = %#v", layer["insert"])
	}
	for index, insert := range inserts {
		row, _ := cordisloader.AsMap(insert)
		if Rows[index].ID != row["id"] || Rows[index].Name != row["name"] {
			t.Fatalf("row %d = %+v, published %v", index, Rows[index], row)
		}
	}
}

func TestRowsHaveUniqueIDsAndNames(t *testing.T) {
	ids := map[string]bool{}
	for _, row := range Rows {
		if row.ID == "" || row.Name == "" {
			t.Fatalf("incomplete row: %+v", row)
		}
		if ids[row.ID] {
			t.Fatalf("duplicate row id: %s", row.ID)
		}
		ids[row.ID] = true
	}
	if _, ok := registry.Lookup(Rows[0].Name); !ok {
		t.Fatalf("%s has no Go implementation", Rows[0].Name)
	}
}

// TestComposesTheRowThroughTheLoader mounts the patch row through the real
// Loader over a host whose prerequisite services already exist.
func TestComposesTheRowThroughTheLoader(t *testing.T) {
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	root := t.TempDir()
	if err := agentlooptestkit.MountDependencies(ctx, &agentlooptestkit.DependenciesOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Plugin(sessionpersistencejsonl.Plugin{}, map[string]any{
		"root": filepath.Join(root, "sessions"), "compression": "none",
	}); err != nil {
		t.Fatal(err)
	}
	loader, _, err := cordisloader.Start(ctx, cordisloader.Options{BaseDir: root})
	if err != nil {
		t.Fatal(err)
	}
	rows := make([]cordisloader.EntryOptions, len(Rows))
	for index, row := range Rows {
		rows[index] = cordisloader.EntryOptions{"id": row.ID, "name": row.Name}
	}
	if err := loader.Mount(rows); err != nil {
		t.Fatal(err)
	}
	ctx.WhenIdle()
	storage, ok := cordis.Get(ctx, Key)
	if !ok || storage == nil {
		t.Fatal("the timeline service did not activate")
	}
	harness, err := agentlooptestkit.MountHarness(ctx)
	if err != nil {
		t.Fatal(err)
	}
	agent, err := harness.Create(session.SessionID("timeline-row"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	service, _ := cordis.Get(ctx, tools.Key)
	definition, err := service.Get(ToolTree, nil)
	if err != nil || definition == nil {
		t.Fatalf("timeline_tree is not registered: %v", err)
	}
	value, err := definition.Execute([]byte(`{"action":"start","title":"Composed row"}`), &tools.ToolExecution{
		CallID: llm.ToolCallID("row-composition"), Agent: agent,
	})
	if err != nil {
		t.Fatalf("timeline_tree: %v", err)
	}
	if text, _ := value.(TextValue); text.Content == "" {
		t.Fatalf("timeline_tree value = %#v", value)
	}
	if len(storage.StateOf(agent.Session()).View.Trees) != 1 {
		t.Fatalf("trees = %#v", storage.StateOf(agent.Session()).View.Trees)
	}
}
