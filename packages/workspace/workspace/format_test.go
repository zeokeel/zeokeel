// Go-only disk-format checks: testdata/dsh/workspace.json is the unit DSH
// writes after first-use initialization (global keys in the order DSH's
// spreads leave them: `defaultWorkspaceId` appended last), built from DSH's
// storage-json serialize logic. Go reads it and, after a pin, writes exactly
// what DSH writes after the same reload and pin (zod-parsed schema key order),
// testdata/dsh/workspace-pinned.json.

package workspace

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
)

func TestReadsAndRewritesTheDSHUnitByteForByte(t *testing.T) {
	root := t.TempDir()
	data, err := os.ReadFile("testdata/dsh/workspace.json")
	must(t, err)
	must(t, os.WriteFile(filepath.Join(root, "workspace.json"), data, 0o644))
	persistence := &fakePersistence{}
	persistence.set(header("s1", "/home/user/Documents/deepseek-harness/default-workspace", 1))
	h := boot(t, root, persistence, false)
	state := h.registry.State()
	const id = "0b6f1f3e-2c4d-4e5f-8a9b-0c1d2e3f4a5b"
	if !state.Initialized || state.DefaultWorkspaceID != id || !slices.Equal(state.WorkspaceIDs, []WorkspaceID{id}) {
		t.Fatalf("state %+v", state)
	}
	w, ok := h.registry.Get(id)
	if !ok || w.Title() != "default-workspace" || !slices.Equal(w.SessionIDs(), []session.SessionID{"s1"}) {
		t.Fatalf("workspace %v", w)
	}
	unchanged, err := os.ReadFile(filepath.Join(root, "workspace.json"))
	must(t, err)
	if string(unchanged) != string(data) {
		t.Fatalf("startup rewrote the unit:\n%s", unchanged)
	}
	must(t, h.registry.PinSession("s1"))
	got, err := os.ReadFile(filepath.Join(root, "workspace.json"))
	must(t, err)
	want, err := os.ReadFile("testdata/dsh/workspace-pinned.json")
	must(t, err)
	if string(got) != string(want) {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}
