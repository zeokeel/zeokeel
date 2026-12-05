// Port of DSH packages/fs/tool-fs/tests/patch/preflight.spec.ts:
// whole-patch admission rejects all writes while preserving prior
// observation state.

package toolfs

import (
	"context"
	"errors"
	"os"
	"reflect"
	"runtime"
	"strings"
	"testing"

	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
)

func refused(record PatchOperationRecord, failure PatchFailure) PatchExecutionReport {
	return PatchExecutionReport{Phase: PhasePreflight, Refusals: []PatchRefusal{{Operation: record, Failure: failure}}}
}

func (f *patchFixture) noObservations() {
	f.t.Helper()
	if len(f.observations) != 0 {
		f.t.Fatalf("observations: %+v", f.observations)
	}
}

func TestPatchPreflight(t *testing.T) {
	t.Run("reports syntax errors before resolving paths", func(t *testing.T) {
		f := setupPatch(t, patchFixtureOptions{})
		sameReport(t, f.run("invalid"), PatchExecutionReport{Phase: PhaseSyntax, Failure: &PatchFailure{Code: "PATCH_SYNTAX", Message: "Invalid patch at line 1: Expected '*** Begin Patch'"}})
		if f.fs.resolveCalls != 0 {
			t.Fatal("resolved")
		}
		f.noObservations()
		f.absentFile("a")
		f.intentFails("a", "FS_NOT_OBSERVED")
	})

	t.Run("collects independent unread and confirmed-absent failures and skips valid writes", func(t *testing.T) {
		f := setupPatch(t, patchFixtureOptions{})
		f.file("a", "old\n", false)
		f.absent("b")
		a, b := f.record("update", "a"), f.record("update", "b", 1, 6)
		sameReport(t, f.run(patchText(updateOp("a"), updateOp("b"), addOp("c"))), PatchExecutionReport{Phase: PhasePreflight, Refusals: []PatchRefusal{
			{Operation: a, Failure: PatchFailure{Code: "FS_NOT_OBSERVED", Message: `cannot modify "` + a.Path + `": file has not been read — read the file, then retry`}},
			{Operation: b, Failure: PatchFailure{Code: "FS_NOT_FOUND", Message: `cannot edit "` + b.Path + `": not found`}},
		}})
		f.contentIs("a", "old\n")
		f.absentFile("c")
		f.noObservations()
		f.intentFails("a", "FS_NOT_OBSERVED")
		f.intentFails("b", "FS_NOT_FOUND")
	})

	for _, c := range []struct{ pattern, marker, stage, preview string }{
		{"missing", "@@", "oldLines", "missing"},
		{strings.Repeat("🙂", 81), "@@", "oldLines", strings.Repeat("🙂", 80) + "…"},
		{"old", "@@ absent anchor", "context", "absent anchor"},
	} {
		t.Run("reports the hunk line and "+c.stage+" preview", func(t *testing.T) {
			f := setupPatch(t, patchFixtureOptions{})
			f.file("a", "old\n")
			a := f.record("update", "a")
			sameReport(t, f.run(patchText("*** Update File: a\n"+c.marker+"\n-"+c.pattern+"\n+new", updateOp("a"))), refused(a, PatchFailure{
				Code: "FS_PATCH_MISMATCH", HunkLine: 3,
				Message: `cannot patch "` + a.Path + `": hunk at patch line 3 (` + c.stage + `) does not match — ` + c.preview,
			}))
			f.contentIs("a", "old\n")
			f.noObservations()
			f.intentIsCurrent("a")
		})
	}

	for _, kind := range []string{"delete", "move"} {
		ops := func(source string) string {
			if kind == "delete" {
				return removeOp(source)
			}
			return moveOp(source, "b")
		}
		record := func(f *patchFixture, source string) PatchOperationRecord {
			if kind == "move" {
				return f.record(kind, source, 0, 2, "b")
			}
			return f.record(kind, source)
		}
		t.Run("rejects a "+kind+" source the provider reports as a symbolic link", func(t *testing.T) {
			f := setupPatch(t, patchFixtureOptions{})
			f.file("a", "old\n")
			f.fs.lstatFn = func(context.Context, string, dshfs.ResolveOptions) (*dshfs.FsPathInfo, error) {
				return &dshfs.FsPathInfo{Type: "symlink", Version: "link"}, nil
			}
			a := record(f, "a")
			sameReport(t, f.run(patchText(ops("a"))), refused(a, PatchFailure{Code: "PATCH_SYMLINK_SOURCE",
				Message: "cannot " + kind + ` "` + a.Path + `": path is a symbolic link — operate on its target path instead`}))
			f.contentIs("a", "old\n")
			f.noObservations()
		})
		t.Run("rejects a symbolic-link "+kind+" source without changing its target", func(t *testing.T) {
			if runtime.GOOS == "windows" {
				t.Skip("symlinks")
			}
			f := setupPatch(t, patchFixtureOptions{})
			f.file("a", "old\n")
			if err := os.Symlink("a", f.path("link")); err != nil {
				t.Fatal(err)
			}
			a := record(f, "link")
			sameReport(t, f.run(patchText(ops("link"))), refused(a, PatchFailure{Code: "PATCH_SYMLINK_SOURCE",
				Message: "cannot " + kind + ` "` + a.Path + `": path is a symbolic link — operate on its target path instead`}))
			f.contentIs("link", "old\n")
			f.noObservations()
			f.intentIsCurrent("a")
		})
	}

	t.Run("rejects a move to an alias of its source", func(t *testing.T) {
		f := setupPatch(t, patchFixtureOptions{})
		f.file("a", "old\n")
		a := f.record("move", "a", 0, 2, "a")
		sameReport(t, f.run(patchText(moveOp("a", "./a"))), refused(a, PatchFailure{Code: "FS_SAME_TARGET", Message: `cannot move "` + a.Path + `" to itself`}))
		f.contentIs("a", "old\n")
		f.noObservations()
		f.intentIsCurrent("a")
	})

	for _, kind := range []string{"add", "move"} {
		t.Run("attributes an unread "+kind+" destination to its resolved path", func(t *testing.T) {
			f := setupPatch(t, patchFixtureOptions{})
			f.file("a", "old\n")
			f.file("b", "existing\n", false)
			operation, text := f.record("add", "b"), addOp("b")
			if kind == "move" {
				operation, text = f.record("move", "a", 0, 2, "b"), moveOp("a", "b")
			}
			sameReport(t, f.run(patchText(text)), refused(operation, PatchFailure{Code: "FS_NOT_OBSERVED", Message: `cannot modify "` + f.path("b") + `": file has not been read — read the file, then retry`}))
			f.contentIs("a", "old\n")
			f.contentIs("b", "existing\n")
			f.noObservations()
			f.intentFails("b", "FS_NOT_OBSERVED")
		})
	}

	for _, kind := range []string{"update", "delete", "add", "move"} {
		t.Run("rejects non-regular "+kind+" targets with bare guards", func(t *testing.T) {
			f := setupPatch(t, patchFixtureOptions{noPolicy: true})
			if err := os.Mkdir(f.path("directory"), 0o755); err != nil {
				t.Fatal(err)
			}
			f.file("a", "old\n")
			operation := f.record(kind, "directory")
			text := map[string]string{"add": addOp("directory"), "delete": removeOp("directory"), "update": updateOp("directory"), "move": moveOp("a", "directory")}[kind]
			if kind == "move" {
				operation = f.record(kind, "a", 0, 2, "directory")
			}
			sameReport(t, f.run(patchText(text)), refused(operation, PatchFailure{Code: "FS_NOT_REGULAR_FILE", Message: `cannot modify "` + f.path("directory") + `": not a regular file`}))
			f.contentIs("a", "old\n")
			if info, _ := f.fs.Stat(context.Background(), f.target("directory")); info == nil || info.Type != "directory" {
				t.Fatal(info)
			}
			f.noObservations()
			if intent, err := f.editIntent("a"); intent != nil || err != nil {
				t.Fatal(intent, err)
			}
		})
	}

	for _, kind := range []string{"update", "add"} {
		t.Run("rejects a stale observed version before "+kind, func(t *testing.T) {
			f := setupPatch(t, patchFixtureOptions{})
			f.file("a", "old\n")
			before, err := f.editIntent("a")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(f.path("a"), []byte("external edit\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			a, text, verb := f.record(kind, "a"), updateOp("a"), "edit"
			if kind == "add" {
				text, verb = addOp("a"), "write"
			}
			sameReport(t, f.run(patchText(text)), refused(a, PatchFailure{Code: "FS_STALE_VERSION", Message: "cannot " + verb + ` "` + a.Path + `": file changed since it was read — re-read the file, then retry`}))
			f.contentIs("a", "external edit\n")
			f.noObservations()
			after, err := f.editIntent("a")
			if err != nil || !reflect.DeepEqual(after, before) {
				t.Fatal(after, err)
			}
		})
	}

	t.Run("rejects a NUL byte beyond the read sampling window before any write", func(t *testing.T) {
		f := setupPatch(t, patchFixtureOptions{})
		binary := strings.Repeat("text\n", 2048) + "\x00tail\n"
		f.file("a", binary)
		sameReport(t, f.run(patchText(addOp("created"), "*** Update File: a\n@@\n-text\n+new")), refused(f.record("update", "a", 1, 4), PatchFailure{Code: "FS_NOT_TEXT", Message: `cannot patch "` + f.path("a") + `": binary file`}))
		f.absentFile("created")
		f.contentIs("a", binary)
		f.noObservations()
	})

	for _, code := range []string{"FS_NOT_TEXT", "FS_TOO_LARGE"} {
		t.Run("preserves a preflight read failure "+code, func(t *testing.T) {
			f := setupPatch(t, patchFixtureOptions{})
			f.file("a", "old\n")
			f.fs.readTextFn = func(context.Context, dshfs.FsTarget) (string, error) {
				return "", dshfs.NewFsError("cannot read fixture", code, nil)
			}
			sameReport(t, f.run(patchText(updateOp("a"))), refused(f.record("update", "a"), PatchFailure{Code: code, Message: "cannot read fixture"}))
			f.contentIs("a", "old\n")
			f.noObservations()
			f.intentIsCurrent("a")
		})
	}

	for _, kind := range []string{"delete", "move"} {
		t.Run("simulates the missing source after "+kind+" without performing it", func(t *testing.T) {
			f := setupPatch(t, patchFixtureOptions{})
			f.file("a", "old\n")
			first, line := removeOp("a"), 3
			if kind == "move" {
				first, line = moveOp("a", "b"), 7
			}
			a := f.record("update", "a", 1, line)
			sameReport(t, f.run(patchText(first, updateOp("a"))), refused(a, PatchFailure{Code: "FS_NOT_FOUND", Message: `cannot edit "` + a.Path + `": not found`}))
			f.contentIs("a", "old\n")
			f.noObservations()
			f.intentIsCurrent("a")
		})
	}

	t.Run("propagates programming defects from preflight without writes", func(t *testing.T) {
		f := setupPatch(t, patchFixtureOptions{})
		f.file("a", "old\n")
		defect := errors.New("provider defect")
		f.fs.readTextFn = func(context.Context, dshfs.FsTarget) (string, error) { return "", defect }
		_, err := f.sandbox.executePatch(patchEnv{ctx: f.root, fs: f.fs, sandbox: f.sandbox, exec: f.exec}, PatchExecutionRequest{Patch: patchText(updateOp("a"))})
		if !errors.Is(err, defect) {
			t.Fatal(err)
		}
		f.contentIs("a", "old\n")
		f.noObservations()
		f.intentIsCurrent("a")
	})

	t.Run("rethrows a resolution defect instead of labelling it a patch syntax failure", func(t *testing.T) {
		f := setupPatch(t, patchFixtureOptions{})
		defect := errors.New("resolver defect")
		f.fs.resolveFn = func(context.Context, string, dshfs.ResolveOptions) (dshfs.FsTarget, error) {
			return dshfs.FsTarget{}, defect
		}
		_, err := f.sandbox.executePatch(patchEnv{ctx: f.root, fs: f.fs, sandbox: f.sandbox, exec: f.exec}, PatchExecutionRequest{Patch: patchText(addOp("a"))})
		if !errors.Is(err, defect) {
			t.Fatal(err)
		}
		f.fs.resolveFn = nil
		f.absentFile("a")
		f.noObservations()
		f.intentFails("a", "FS_NOT_OBSERVED")
	})

	t.Run("rejects repeated deletion against simulated absence", func(t *testing.T) {
		f := setupPatch(t, patchFixtureOptions{})
		f.file("a", "old\n")
		sameReport(t, f.run(patchText(removeOp("a"), removeOp("a"))), refused(f.record("delete", "a", 1, 3), PatchFailure{Code: "FS_NOT_FOUND", Message: `cannot delete "` + f.path("a") + `": not found`}))
		f.contentIs("a", "old\n")
		f.noObservations()
		f.intentIsCurrent("a")
	})

	t.Run("preserves source simulation after a move destination fails admission", func(t *testing.T) {
		f := setupPatch(t, patchFixtureOptions{})
		f.file("a", "old\n")
		f.file("b", "unread\n", false)
		a := f.record("move", "a", 0, 2, "b")
		sameReport(t, f.run(patchText(moveOp("a", "b"), updateOp("a"))), refused(a, PatchFailure{Code: "FS_NOT_OBSERVED", Message: `cannot modify "` + a.Destination + `": file has not been read — read the file, then retry`}))
		f.contentIs("a", "old\n")
		f.contentIs("b", "unread\n")
		f.noObservations()
		f.intentIsCurrent("a")
	})

	t.Run("names the missing move source operation", func(t *testing.T) {
		f := setupPatch(t, patchFixtureOptions{noPolicy: true})
		sameReport(t, f.run(patchText(moveOp("missing", "destination"))), refused(f.record("move", "missing", 0, 2, "destination"), PatchFailure{Code: "FS_NOT_FOUND", Message: `cannot move "` + f.path("missing") + `": not found`}))
	})

	t.Run("applies unread, externally changed, and overwritten targets on context match alone without a policy", func(t *testing.T) {
		f := setupPatch(t, patchFixtureOptions{noPolicy: true})
		f.file("a", "old\n", false)
		f.file("b", "old\n")
		if err := os.WriteFile(f.path("b"), []byte("old\nexternal\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		f.file("c", "existing\n", false)
		if report := f.run(patchText(updateOp("a"), updateOp("b"), addOp("c"), removeOp("a"))); report.Phase != PhaseCommit {
			t.Fatal(toJSON(t, report))
		}
		f.absentFile("a")
		f.contentIs("b", "new\nexternal\n")
		f.contentIs("c", "new\n")
		got := []string{}
		for _, entry := range f.observations {
			got = append(got, entry.path+":"+string(entry.observation.Kind))
		}
		if want := []string{f.path("a") + ":present", f.path("b") + ":present", f.path("c") + ":present", f.path("a") + ":absent"}; !reflect.DeepEqual(got, want) {
			t.Fatal(got)
		}
		if intent, err := f.editIntent("b"); intent != nil || err != nil {
			t.Fatal(intent, err)
		}
	})

	t.Run("still rejects a mismatched hunk without a policy", func(t *testing.T) {
		f := setupPatch(t, patchFixtureOptions{noPolicy: true})
		f.file("a", "other\n", false)
		a := f.record("update", "a")
		sameReport(t, f.run(patchText(updateOp("a"))), refused(a, PatchFailure{Code: "FS_PATCH_MISMATCH", HunkLine: 3, Message: `cannot patch "` + a.Path + `": hunk at patch line 3 (oldLines) does not match — old`}))
		f.contentIs("a", "other\n")
	})
}
