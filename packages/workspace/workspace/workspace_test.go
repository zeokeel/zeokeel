// Port of DSH packages/workspace/workspace/tests/workspace.spec.ts (selected
// cases) plus Go-only disk-format checks.

package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
)

func TestBootstrapsOnceFromListHeadersInCreatedAtOrder(t *testing.T) {
	base := t.TempDir()
	a := mkdir(t, base, "a")
	b := mkdir(t, base, "b")
	persistence := &fakePersistence{}
	persistence.set(header("s1", a, 1), header("s2", b, 5), header("s3", a, 3), header("s4", "", 9), header("s5", "relative", 2))
	h := boot(t, filepath.Join(base, "store"), persistence, false)
	list, err := h.registry.List()
	must(t, err)
	if len(list) != 2 || list[0].Path() != b || list[1].Path() != a {
		t.Fatalf("order %v", list)
	}
	if got := list[1].SessionIDs(); !slices.Equal(got, []session.SessionID{"s3", "s1"}) {
		t.Fatalf("sessions %v", got)
	}
	if list[1].Title() != "a" || list[0].CreatedAt() != "1970-01-01T00:00:00.005Z" {
		t.Fatalf("record %v %v", list[1].Title(), list[0].CreatedAt())
	}
	if !h.registry.State().Initialized {
		t.Fatal("not initialized")
	}
	// A restart does not rerun bootstrap even with new history.
	must(t, h.ctx.DisposeAll())
	persistence.set(header("s9", mkdir(t, base, "c"), 50))
	h2 := boot(t, filepath.Join(base, "store"), persistence, false)
	if got := ids(t, h2.registry); !slices.Equal(got, []WorkspaceID{list[0].ID(), list[1].ID()}) {
		t.Fatalf("reloaded %v", got)
	}
}

func TestEmptyHomeWritesTheInitializedMarker(t *testing.T) {
	root := t.TempDir()
	boot(t, root, nil, false)
	data, err := os.ReadFile(filepath.Join(root, "workspace.json"))
	must(t, err)
	want := `{
  "unit": {
    "name": "workspace",
    "version": 2
  },
  "global": {
    "initialized": true,
    "workspaceIds": [],
    "archivedSessionIds": [],
    "pinnedSessionIds": []
  },
  "tables": {
    "workspaces": {}
  }
}
`
	if string(data) != want {
		t.Fatalf("file:\n%s", data)
	}
}

func TestCreatesNewestFirstAndReusesACanonicalPath(t *testing.T) {
	base := t.TempDir()
	a := mkdir(t, base, "a")
	b := mkdir(t, base, "b")
	h := boot(t, filepath.Join(base, "store"), nil, false)
	first, err := h.registry.Create(a, "")
	must(t, err)
	second, err := h.registry.Create(b+"/", "")
	must(t, err)
	if got := ids(t, h.registry); !slices.Equal(got, []WorkspaceID{second.ID(), first.ID()}) {
		t.Fatalf("order %v", got)
	}
	must(t, first.SetTitle("renamed"))
	again, err := h.registry.Create(filepath.Join(b, "..", "a"), "other")
	must(t, err)
	if again.ID() != first.ID() || again.Title() != "renamed" {
		t.Fatalf("reuse %v %v", again.ID(), again.Title())
	}
	if _, err := h.registry.Create(filepath.Join(base, "missing"), ""); err == nil || !strings.HasPrefix(err.Error(), "ENOENT: no such file or directory, realpath") {
		t.Fatalf("missing: %v", err)
	}
	if _, err := h.registry.Create("relative", ""); err == nil || err.Error() != "Workspace path is not fully qualified: 'relative'" {
		t.Fatalf("relative: %v", err)
	}
	file := filepath.Join(base, "file")
	must(t, os.WriteFile(file, nil, 0o644))
	if _, err := h.registry.Create(file, ""); err == nil || !strings.Contains(err.Error(), "path is not a directory") {
		t.Fatalf("file: %v", err)
	}
	found, err := h.registry.ResolveByPath(a)
	must(t, err)
	if found.ID() != first.ID() {
		t.Fatal("resolveByPath")
	}
	// Delete keeps the directory and the pending marker is cleared.
	deleted, err := h.registry.Delete(first.ID())
	must(t, err)
	if !deleted || h.registry.State().PendingMutation != nil {
		t.Fatal("delete")
	}
	if deleted, _ := h.registry.Delete(first.ID()); deleted {
		t.Fatal("second delete")
	}
	if _, err := os.Stat(a); err != nil {
		t.Fatal(err)
	}
	must(t, h.ctx.DisposeAll())
	h2 := boot(t, filepath.Join(base, "store"), nil, false)
	if got := ids(t, h2.registry); !slices.Equal(got, []WorkspaceID{second.ID()}) {
		t.Fatalf("reloaded %v", got)
	}
}

func TestMovesAWorkspaceAndRejectsUnknownIDs(t *testing.T) {
	base := t.TempDir()
	h := boot(t, filepath.Join(base, "store"), nil, false)
	var created []WorkspaceID
	for _, name := range []string{"a", "b", "c"} {
		w, err := h.registry.Create(mkdir(t, base, name), "")
		must(t, err)
		created = append(created, w.ID())
	}
	// order: c b a
	order, err := h.registry.InsertBefore(created[0], created[2])
	must(t, err)
	if !slices.Equal(order, []WorkspaceID{created[0], created[2], created[1]}) {
		t.Fatalf("order %v", order)
	}
	h.takeChanges()
	if _, err := h.registry.InsertBefore(created[0], created[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := h.registry.InsertBefore(created[0], created[2]); err != nil {
		t.Fatal(err)
	}
	if changes := h.takeChanges(); len(changes) != 0 {
		t.Fatalf("no-op moves wrote %v", changes)
	}
	var invalid *WorkspaceOrderInvalidError
	if _, err := h.registry.InsertBefore("nope", ""); !errors.As(err, &invalid) || invalid.WorkspaceID != "nope" {
		t.Fatalf("unknown: %v", err)
	}
	order, err = h.registry.InsertBefore(created[0], "")
	must(t, err)
	if order[2] != created[0] {
		t.Fatalf("append %v", order)
	}
}

func TestSessionMembershipOrdering(t *testing.T) {
	base := t.TempDir()
	dir := mkdir(t, base, "w")
	other := mkdir(t, base, "o")
	persistence := &fakePersistence{}
	h := boot(t, filepath.Join(base, "store"), persistence, false)
	w, err := h.registry.Create(dir, "")
	must(t, err)
	persistence.set(header("s1", dir, 1), header("s2", dir, 2), header("s3", dir, 3), header("x", other, 4), header("n", "", 5))
	for _, id := range []session.SessionID{"s1", "s2", "s3", "s3"} {
		must(t, w.AttachSession(id))
	}
	if got := w.SessionIDs(); !slices.Equal(got, []session.SessionID{"s3", "s2", "s1"}) {
		t.Fatalf("attach %v", got)
	}
	if err := w.AttachSession("x"); err == nil || !strings.Contains(err.Error(), "its cwd resolves to") {
		t.Fatalf("mismatch: %v", err)
	}
	if err := w.AttachSession("n"); err == nil || !strings.Contains(err.Error(), "carries no cwd") {
		t.Fatalf("no cwd: %v", err)
	}
	if err := w.AttachSession("unknown"); err == nil || !strings.Contains(err.Error(), "session persistence holds no such session") {
		t.Fatalf("unknown: %v", err)
	}
	must(t, w.InsertSessionBefore("s1", "s3"))
	if got := w.SessionIDs(); !slices.Equal(got, []session.SessionID{"s1", "s3", "s2"}) {
		t.Fatalf("move %v", got)
	}
	h.takeChanges()
	must(t, w.InsertSessionBefore("s1", "s3"))
	must(t, w.InsertSessionBefore("s2", ""))
	if changes := h.takeChanges(); len(changes) != 0 {
		t.Fatalf("no-op moves wrote %v", changes)
	}
	var invalid *WorkspaceMoveInvalidError
	if err := w.InsertSessionBefore("zz", ""); !errors.As(err, &invalid) {
		t.Fatalf("unaccounted: %v", err)
	}
	if err := w.InsertSessionBefore("s1", "zz"); !errors.As(err, &invalid) || !strings.Contains(err.Error(), "anchor session is not accounted") {
		t.Fatalf("anchor: %v", err)
	}
	must(t, w.DetachSession("s3"))
	must(t, w.DetachSession("s3"))
	if got := w.SessionIDs(); !slices.Equal(got, []session.SessionID{"s1", "s2"}) {
		t.Fatalf("detach %v", got)
	}
	if headers := w.GetSessionHeaders(); len(headers) != 2 || headers[0].ID != "s1" {
		t.Fatalf("headers %v", headers)
	}
	// Removed directory: membership is preserved, status reports it.
	must(t, os.RemoveAll(dir))
	must(t, h.ctx.DisposeAll())
	h2 := boot(t, filepath.Join(base, "store"), persistence, false)
	list, _ := h2.registry.List()
	if got := list[0].SessionIDs(); !slices.Equal(got, []session.SessionID{"s1", "s2"}) || list[0].Status() != StatusMissingDir {
		t.Fatalf("missing dir %v %v", got, list[0].Status())
	}
}

func TestArchiveAndPin(t *testing.T) {
	base := t.TempDir()
	dir := mkdir(t, base, "w")
	persistence := &fakePersistence{}
	persistence.set(header("s1", dir, 1), header("s2", dir, 2))
	h := boot(t, filepath.Join(base, "store"), persistence, false)
	r := h.registry
	must(t, r.PinSession("s1"))
	must(t, r.PinSession("s2"))
	must(t, r.PinSession("s1"))
	if got := r.PinnedSessionIDs(); !slices.Equal(got, []session.SessionID{"s2", "s1"}) {
		t.Fatalf("pins %v", got)
	}
	var unknown *WorkspaceUnknownSessionError
	if err := r.PinSession("ghost"); !errors.As(err, &unknown) || err.Error() != "cannot pin session 'ghost': live sessions and session persistence hold no such session" {
		t.Fatalf("unknown pin: %v", err)
	}
	// Activity refuses without writing.
	_, err := OnSessionActivity(h.ctx, func(_ context.Context, request SessionActivityRequest, next func() ([]SessionActivity, error)) ([]SessionActivity, error) {
		rest, err := next()
		if request.SessionID == "s1" {
			return append([]SessionActivity{{Kind: "turn"}}, rest...), err
		}
		return rest, err
	})
	must(t, err)
	var active *WorkspaceActiveSessionError
	if err := r.ArchiveSession("s1", ArchiveSessionOptions{}); !errors.As(err, &active) || err.Error() != "cannot archive session 's1': the session is active (turn)" {
		t.Fatalf("active: %v", err)
	}
	var stopped, archived []session.SessionID
	_, _ = OnSessionStop(h.ctx, func(_ context.Context, request SessionActivityRequest) error {
		stopped = append(stopped, request.SessionID)
		return errors.New("provider failed")
	})
	_, _ = OnSessionArchived(h.ctx, func(_ context.Context, request SessionActivityRequest) error {
		archived = append(archived, request.SessionID)
		return nil
	})
	must(t, r.ArchiveSession("s1", ArchiveSessionOptions{StopActivity: true}))
	must(t, r.ArchiveSession("s2", ArchiveSessionOptions{}))
	must(t, r.ArchiveSession("s2", ArchiveSessionOptions{}))
	if got := r.ArchivedSessionIDs(); !slices.Equal(got, []session.SessionID{"s1", "s2"}) || len(r.PinnedSessionIDs()) != 0 {
		t.Fatalf("archive %v pins %v", got, r.PinnedSessionIDs())
	}
	if !slices.Equal(stopped, []session.SessionID{"s1"}) || !slices.Equal(archived, []session.SessionID{"s1", "s2"}) {
		t.Fatalf("stopped %v archived %v", stopped, archived)
	}
	var pinArchived *WorkspaceArchivedSessionPinError
	if err := r.PinSession("s1"); !errors.As(err, &pinArchived) {
		t.Fatalf("pin archived: %v", err)
	}
	must(t, r.UnarchiveSession("s1"))
	must(t, r.UnarchiveSession("ghost"))
	must(t, h.ctx.DisposeAll())
	h2 := boot(t, filepath.Join(base, "store"), persistence, false)
	if got := h2.registry.ArchivedSessionIDs(); !slices.Equal(got, []session.SessionID{"s2"}) {
		t.Fatalf("restart %v", got)
	}
	persistence.fail = errors.New("listing failed")
	if err := h2.registry.ArchiveSession("ghost", ArchiveSessionOptions{}); err == nil || err.Error() != "listing failed" {
		t.Fatalf("listing failure: %v", err)
	}
}

func TestInitializeDefault(t *testing.T) {
	base := t.TempDir()
	persistence := &fakePersistence{}
	h := boot(t, filepath.Join(base, "store"), persistence, true)
	target := filepath.Join(base, "docs", "deepseek-harness", "default-workspace")
	calls := 0
	resolve := func() (string, error) { calls++; return target, nil }
	w, err := h.registry.InitializeDefault(resolve)
	must(t, err)
	if w == nil || w.Title() != "default-workspace" || calls != 1 {
		t.Fatalf("created %v %d", w, calls)
	}
	again, err := h.registry.InitializeDefault(resolve)
	must(t, err)
	if again.ID() != w.ID() || calls != 1 {
		t.Fatal("reuse")
	}
	data, err := os.ReadFile(filepath.Join(base, "store", "workspace.json"))
	must(t, err)
	if !strings.Contains(string(data), `"pinnedSessionIds": [],
    "defaultWorkspaceId": "`+string(w.ID())+`"`) {
		t.Fatalf("DSH key order not kept:\n%s", data)
	}
	_, err = h.registry.Delete(w.ID())
	must(t, err)
	gone, err := h.registry.InitializeDefault(resolve)
	must(t, err)
	if gone != nil || calls != 1 {
		t.Fatal("deleted default was recreated")
	}
}

func TestInitializeDefaultIneligibleAndFailures(t *testing.T) {
	base := t.TempDir()
	persistence := &fakePersistence{}
	persistence.set(header("s1", "", 1))
	h := boot(t, filepath.Join(base, "store"), persistence, true)
	w, err := h.registry.InitializeDefault(func() (string, error) { t.Fatal("resolved"); return "", nil })
	if w != nil || err != nil {
		t.Fatalf("ineligible %v %v", w, err)
	}
	persistence.set()
	if _, err := h.registry.InitializeDefault(func() (string, error) { return "", errors.New("spawn xdg-user-dir ENOENT") }); err == nil || err.Error() != "spawn xdg-user-dir ENOENT" {
		t.Fatalf("resolve failure: %v", err)
	}
	if _, err := h.registry.InitializeDefault(func() (string, error) { return "rel", nil }); err == nil || err.Error() != "Workspace path is not fully qualified: 'rel'" {
		t.Fatalf("relative: %v", err)
	}
	if _, err := os.Stat(filepath.Join(base, "rel")); err == nil {
		t.Fatal("relative directory created")
	}
	file := filepath.Join(base, "same")
	must(t, os.WriteFile(file, nil, 0o644))
	if _, err := h.registry.InitializeDefault(func() (string, error) { return file, nil }); err == nil || !strings.HasPrefix(err.Error(), "EEXIST: file already exists, mkdir") {
		t.Fatalf("same-path file: %v", err)
	}
	// Without a session store initialization refuses.
	h2 := boot(t, filepath.Join(base, "store2"), &fakePersistence{}, false)
	if _, err := h2.registry.InitializeDefault(func() (string, error) { return base, nil }); err == nil || err.Error() != "default Workspace initialization requires the Session store" {
		t.Fatalf("no store: %v", err)
	}
}

func TestStaysPendingWithoutSessionPersistence(t *testing.T) {
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	fiber, err := ctx.Plugin(Plugin{}, nil)
	must(t, err)
	if fiber.State() == cordis.Active {
		t.Fatal("active without dependencies")
	}
}

func TestRecoversAnInterruptedCreateAndRejectsDivergedState(t *testing.T) {
	root := t.TempDir()
	unit := filepath.Join(root, "workspace.json")
	write := func(global, tables string) {
		must(t, os.WriteFile(unit, []byte(`{"unit":{"name":"workspace","version":2},"global":`+global+`,"tables":{"workspaces":`+tables+`}}`), 0o644))
	}
	record := `{"path":"/x","title":"x","sessionIds":[],"createdAt":"2026-01-01T00:00:00.000Z","updatedAt":"2026-01-01T00:00:00.000Z"}`
	write(`{"initialized":true,"workspaceIds":[],"pendingMutation":{"operation":"create","workspaceId":"w1"}}`, `{"w1":`+record+`}`)
	h := boot(t, root, nil, false)
	if len(ids(t, h.registry)) != 0 || h.registry.State().PendingMutation != nil {
		t.Fatal("not recovered")
	}
	must(t, h.ctx.DisposeAll())
	write(`{"initialized":true,"workspaceIds":[]}`, `{"w1":`+record+`}`)
	if _, err := tryBoot(t, root, nil, false); err == nil || !strings.HasSuffix(err.Error(), "workspace domain is inconsistent: workspace 'w1' is absent from registry order") {
		t.Fatalf("diverged: %v", err)
	}
}

func TestPaths(t *testing.T) {
	for _, c := range []struct {
		path, platform string
		want           bool
	}{{"/a", "linux", true}, {"a", "linux", false}, {`C:\a`, "win32", true}, {`C:a`, "win32", false}, {`\a`, "win32", false}, {`\\server\share\x`, "win32", true}} {
		if got := FullyQualifiedWorkspacePath(c.path, c.platform); got != c.want {
			t.Errorf("%q %s: %v", c.path, c.platform, got)
		}
	}
	for _, c := range []struct{ path, platform, want string }{{"/", "linux", "/"}, {"/a/b/", "linux", "b"}, {`C:\`, "win32", `C:\`}, {`C:\x\y`, "win32", "y"}} {
		if got := DefaultWorkspaceTitle(c.path, c.platform); got != c.want {
			t.Errorf("title %q: %q", c.path, got)
		}
	}
}
