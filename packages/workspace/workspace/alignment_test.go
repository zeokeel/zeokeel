// Alignment review of DSH packages/workspace/workspace/tests/workspace.spec.ts
// against this port: the cases below pin behaviour the earlier port left to
// reading, namely history bootstrap over a link/alias farm, the
// header-validated membership projection with its missing-directory
// exemption, reindexing that exemption, and first-use concurrency.

package workspace

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"sync"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
)

// writeStoredUnit writes a DSH-shaped domain unit file, the restart fixture of
// the spec's `storedPool`.
func writeStoredUnit(t *testing.T, root string, global map[string]any, records map[WorkspaceID]WorkspaceRecord) {
	t.Helper()
	must(t, os.MkdirAll(root, 0o755))
	data, err := json.Marshal(map[string]any{
		"unit":   map[string]any{"name": "workspace", "version": 2},
		"global": global,
		"tables": map[string]any{"workspaces": records},
	})
	must(t, err)
	must(t, os.WriteFile(filepath.Join(root, "workspace.json"), data, 0o644))
}

// storedSessionIDs reads one table row's account back from the unit file.
func storedSessionIDs(t *testing.T, root string, id WorkspaceID) []session.SessionID {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, "workspace.json"))
	must(t, err)
	var unit struct {
		Tables map[string]map[string]WorkspaceRecord `json:"tables"`
	}
	must(t, json.Unmarshal(data, &unit))
	return unit.Tables["workspaces"][string(id)].SessionIDs
}

// TestBootstrapMergesAliasesAndSkipsInvalidHeaders is the spec's
// "bootstraps once from list headers only, in workspace/session createdAt
// order": a symlinked cwd joins its target's group, and missing, non-directory
// and cwd-less headers contribute nothing.
func TestBootstrapMergesAliasesAndSkipsInvalidHeaders(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows symlinks require privileges absent from some test hosts")
	}
	base := t.TempDir()
	older := mkdir(t, base, "older")
	newer := mkdir(t, base, "newer")
	alias := filepath.Join(base, "older-link")
	must(t, os.Symlink(older, alias))
	plain := filepath.Join(base, "plain.txt")
	must(t, os.WriteFile(plain, nil, 0o644))
	persistence := &fakePersistence{}
	persistence.set(
		header("older-first", older, 100),
		header("newer-only", newer, 500),
		header("older-latest", alias, 300),
		header("no-cwd", "", 900),
		header("missing-dir", filepath.Join(base, "missing"), 800),
		header("plain-file", plain, 700),
	)
	h := boot(t, filepath.Join(base, "store"), persistence, false)
	list, err := h.registry.List()
	must(t, err)
	if len(list) != 2 || list[0].Path() != newer || list[1].Path() != older {
		t.Fatalf("order %v", list)
	}
	if got := list[1].SessionIDs(); !slices.Equal(got, []session.SessionID{"older-latest", "older-first"}) {
		t.Fatalf("merged sessions %v", got)
	}
	if persistence.calls != 1 {
		t.Fatalf("bootstrap listed %d times", persistence.calls)
	}
	if !h.registry.State().Initialized {
		t.Fatal("not initialized")
	}
}

// TestMembershipProjectionKeepsOnlyMissingDirectories is the spec's "filters
// absent headers and invalid cwd facts while retaining only missing-directory
// candidates".
func TestMembershipProjectionKeepsOnlyMissingDirectories(t *testing.T) {
	base := t.TempDir()
	store := filepath.Join(base, "store")
	dir := mkdir(t, base, "candidate-validation")
	elsewhere := mkdir(t, base, "candidate-elsewhere")
	missing := filepath.Join(base, "candidate-missing")
	file := filepath.Join(base, "candidate-file")
	must(t, os.WriteFile(file, []byte("not a directory"), 0o644))
	id := WorkspaceID("00000000-0000-4000-8000-000000000031")
	writeStoredUnit(t, store,
		map[string]any{"initialized": true, "workspaceIds": []WorkspaceID{id}},
		map[WorkspaceID]WorkspaceRecord{id: {
			Path: dir, Title: "candidate-validation",
			SessionIDs: []session.SessionID{"missing-dir", "no-header", "no-cwd", "relative", "file", "elsewhere"},
			CreatedAt:  "2026-07-24T00:00:00.000Z", UpdatedAt: "2026-07-24T00:00:00.000Z",
		}})
	missingHeader := header("missing-dir", missing, 1)
	persistence := &fakePersistence{}
	persistence.set(
		missingHeader,
		header("no-cwd", "", 2),
		header("relative", "relative-missing", 3),
		header("file", file, 4),
		header("elsewhere", elsewhere, 5),
		header("unowned", missing, 6),
	)
	h := boot(t, store, persistence, false)
	workspace, ok := h.registry.Get(id)
	if !ok {
		t.Fatal("workspace missing")
	}
	if got := workspace.SessionIDs(); !slices.Equal(got, []session.SessionID{"missing-dir"}) {
		t.Fatalf("membership %v", got)
	}
	if got := workspace.GetSessionHeaders(); !reflect.DeepEqual(got, []session.SessionHeader{missingHeader}) {
		t.Fatalf("headers %v", got)
	}
	must(t, workspace.SetTitle("Validated"))
	if got := storedSessionIDs(t, store, id); !slices.Equal(got, []session.SessionID{"missing-dir"}) {
		t.Fatalf("pruned account %v", got)
	}
}

// TestMissingPathExemptionClearsOnReindex is the spec's "clears the
// missing-path exemption when a later header index resolves elsewhere or
// becomes invalid".
func TestMissingPathExemptionClearsOnReindex(t *testing.T) {
	base := t.TempDir()
	store := filepath.Join(base, "store")
	dir := filepath.Join(base, "reindexed-missing")
	elsewhere := mkdir(t, base, "reindexed-elsewhere")
	id := WorkspaceID("00000000-0000-4000-8000-000000000032")
	writeStoredUnit(t, store,
		map[string]any{"initialized": true, "workspaceIds": []WorkspaceID{id}},
		map[WorkspaceID]WorkspaceRecord{id: {
			Path: dir, Title: "reindexed-missing", SessionIDs: []session.SessionID{"kept"},
			CreatedAt: "2026-07-24T00:00:00.000Z", UpdatedAt: "2026-07-24T00:00:00.000Z",
		}})
	persistence := &fakePersistence{}
	persistence.set(header("kept", dir, 1))
	h := boot(t, store, persistence, false)
	workspace, _ := h.registry.Get(id)
	if got := workspace.SessionIDs(); !slices.Equal(got, []session.SessionID{"kept"}) {
		t.Fatalf("missing-directory membership %v", got)
	}
	// A later index that resolves the same cwd elsewhere drops the exemption.
	persistence.set(header("kept", elsewhere, 1), header("trigger-one", elsewhere, 2))
	must(t, h.registry.PinSession("trigger-one"))
	if got := workspace.SessionIDs(); len(got) != 0 {
		t.Fatalf("drift kept %v", got)
	}
	// Missing again restores it.
	persistence.set(header("kept", dir, 1), header("trigger-two", elsewhere, 3))
	must(t, h.registry.PinSession("trigger-two"))
	if got := workspace.SessionIDs(); !slices.Equal(got, []session.SessionID{"kept"}) {
		t.Fatalf("restored %v", got)
	}
	// An invalid cwd (no cwd at all) drops it again.
	persistence.set(header("kept", "", 1), header("trigger-three", elsewhere, 4))
	must(t, h.registry.PinSession("trigger-three"))
	if got := workspace.SessionIDs(); len(got) != 0 {
		t.Fatalf("invalid kept %v", got)
	}
	must(t, workspace.SetTitle("Pruned"))
	if got := storedSessionIDs(t, store, id); len(got) != 0 {
		t.Fatalf("pruned account %v", got)
	}
}

// TestInitializeDefaultResolvesOneDirectory is the spec's "creates parent
// directories and resolves only one directory for concurrent initialization".
func TestInitializeDefaultResolvesOneDirectory(t *testing.T) {
	base := t.TempDir()
	h := boot(t, filepath.Join(base, "store"), &fakePersistence{}, true)
	target := filepath.Join(base, "nested", "Workspace")
	resolved := 0
	entered := make(chan struct{})
	release := make(chan struct{})
	resolve := func() (string, error) {
		resolved++
		close(entered)
		// Hold the registry queue while the competing call is launched, so the
		// race is the one the spec means: an initialization already in flight.
		<-release
		return target, nil
	}
	unavailable := func() (string, error) { t.Error("second resolver called"); return "", nil }
	type outcome struct {
		workspace Workspace
		err       error
	}
	results := make([]outcome, 2)
	var done sync.WaitGroup
	done.Add(2)
	go func() {
		defer done.Done()
		w, err := h.registry.InitializeDefault(resolve)
		results[0] = outcome{w, err}
	}()
	<-entered
	go func() {
		defer done.Done()
		w, err := h.registry.InitializeDefault(unavailable)
		results[1] = outcome{w, err}
	}()
	close(release)
	done.Wait()
	for _, result := range results {
		must(t, result.err)
		if result.workspace == nil {
			t.Fatal("no workspace")
		}
	}
	if resolved != 1 {
		t.Fatalf("resolved %d times", resolved)
	}
	if results[0].workspace.ID() != results[1].workspace.ID() || results[0].workspace.Title() != "Workspace" {
		t.Fatalf("%v %v", results[0].workspace, results[1].workspace)
	}
	if list, err := h.registry.List(); err != nil || len(list) != 1 {
		t.Fatalf("list %v %v", list, err)
	}
	if h.registry.State().DefaultWorkspaceID != results[0].workspace.ID() {
		t.Fatal("default id not recorded")
	}
}
