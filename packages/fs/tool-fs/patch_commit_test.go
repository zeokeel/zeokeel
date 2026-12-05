// Port of DSH packages/fs/tool-fs/tests/patch/commit.spec.ts: sequential
// commits retain known effects and distinguish unchanged from uncertain
// failures. Cases that patch fs-local internals (removeFile, inspectTemp)
// are not ported (Go fs-local has no injectable internals).

package toolfs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	fspatch "github.com/zeokeel/zeokeel/packages/fs/fs-patch"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
)

func skipped(record PatchOperationRecord) PatchOperationOutcome {
	return PatchOperationOutcome{Status: StatusSkipped, Operation: record}
}

func unknown(record PatchOperationRecord, code, message string) PatchOperationOutcome {
	return PatchOperationOutcome{Status: StatusUnknown, Operation: record, Failure: &PatchFailure{Code: code, Message: message}}
}

func failedOutcome(record PatchOperationRecord, code, message string, changes ...PatchFileChange) PatchOperationOutcome {
	if changes == nil {
		changes = []PatchFileChange{}
	}
	return PatchOperationOutcome{Status: StatusFailed, Operation: record, Failure: &PatchFailure{Code: code, Message: message}, Changes: changes}
}

func (f *patchFixture) intentEquals(name string, want *dshfs.FsVersion) {
	f.t.Helper()
	got, err := f.editIntent(name)
	if err != nil || !reflect.DeepEqual(got, want) {
		f.t.Fatalf("intent %s: %v %v want %v", name, got, err, want)
	}
}

func (f *patchFixture) mustIntent(name string) *dshfs.FsVersion {
	f.t.Helper()
	intent, err := f.editIntent(name)
	if err != nil {
		f.t.Fatal(err)
	}
	return intent
}

func TestPatchCommit(t *testing.T) {
	t.Run("stops between operations after cancellation without undoing the first write", func(t *testing.T) {
		f := setupPatch(t, patchFixtureOptions{})
		if _, err := dshfs.OnObserved(f.root, func(dshfs.FsTarget, dshfs.FsObservation, any) { f.cancel() }); err != nil {
			t.Fatal(err)
		}
		a := f.record("add", "a")
		report := commitReport([]PatchOperationOutcome{
			completed(a, change(a.Path, nil, strp("new\n"))),
			skipped(f.record("add", "b", 1, 4)),
			skipped(f.record("add", "c", 2, 6)),
		}, a.Path)
		report.Cancelled = true
		sameReport(t, f.run(patchText(addOp("a"), addOp("b"), addOp("c"))), report)
		f.contentIs("a", "new\n")
		f.absentFile("b")
		f.intentIsCurrent("a")
		f.intentFails("b", "FS_NOT_OBSERVED")
	})

	t.Run("does not mark a fully completed patch cancelled when its final observation aborts", func(t *testing.T) {
		f := setupPatch(t, patchFixtureOptions{})
		if _, err := dshfs.OnObserved(f.root, func(dshfs.FsTarget, dshfs.FsObservation, any) { f.cancel() }); err != nil {
			t.Fatal(err)
		}
		a := f.record("add", "a")
		sameReport(t, f.run(patchText(addOp("a"))), commitReport([]PatchOperationOutcome{completed(a, change(a.Path, nil, strp("new\n")))}, a.Path))
		f.contentIs("a", "new\n")
		f.intentIsCurrent("a")
	})

	t.Run("reports unknown after the provider changes disk and loses its reply", func(t *testing.T) {
		f := setupPatch(t, patchFixtureOptions{})
		f.file("a", "old\n")
		observed := f.mustIntent("a")
		f.fs.patchFn = func(c context.Context, target dshfs.FsTarget, hunks []fspatch.PatchHunk, expected *dshfs.FsVersion, policy *sandbox.SandboxExecutionPolicy) (dshfs.FsEditOutcome, error) {
			if _, err := f.fs.FileSystem.PatchText(c, target, hunks, expected, policy); err != nil {
				return dshfs.FsEditOutcome{}, err
			}
			return dshfs.FsEditOutcome{}, dshfs.NewFsError("reply lost", "FS_IO_ERROR", nil)
		}
		sameReport(t, f.run(patchText(updateOp("a"), addOp("b"))), commitReport([]PatchOperationOutcome{
			unknown(f.record("update", "a"), "FS_IO_ERROR", "reply lost — re-read the affected files before retrying"),
			skipped(f.record("add", "b", 1, 6)),
		}))
		f.contentIs("a", "new\n")
		f.absentFile("b")
		f.noObservations()
		f.intentEquals("a", observed)
	})

	for _, scenario := range []string{"unchanged", "stat fails", "stat defect"} {
		t.Run("verifies an I/O failure after provider entry: "+scenario, func(t *testing.T) {
			f := setupPatch(t, patchFixtureOptions{})
			f.file("a", "old\n")
			observed := f.mustIntent("a")
			defect := errors.New("stat defect")
			f.fs.patchFn = func(context.Context, dshfs.FsTarget, []fspatch.PatchHunk, *dshfs.FsVersion, *sandbox.SandboxExecutionPolicy) (dshfs.FsEditOutcome, error) {
				if scenario != "unchanged" {
					f.fs.statFn = func(context.Context, dshfs.FsTarget) (*dshfs.FsInfo, error) {
						if scenario == "stat fails" {
							return nil, dshfs.NewFsError("stat failed", "FS_IO_ERROR", nil)
						}
						return nil, defect
					}
				}
				return dshfs.FsEditOutcome{}, dshfs.NewFsError("write failed", "FS_IO_ERROR", nil)
			}
			report, err := f.sandbox.executePatch(patchEnv{ctx: f.root, fs: f.fs, sandbox: f.sandbox, exec: f.exec}, PatchExecutionRequest{Patch: patchText(updateOp("a"), addOp("b"))})
			f.fs.statFn = nil
			if scenario == "stat defect" {
				if !errors.Is(err, defect) {
					t.Fatal(err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				first := unknown(f.record("update", "a"), "FS_IO_ERROR", "write failed — re-read the affected files before retrying")
				if scenario == "unchanged" {
					first = failedOutcome(f.record("update", "a"), "FS_IO_ERROR", "write failed")
				}
				sameReport(t, report, commitReport([]PatchOperationOutcome{first, skipped(f.record("add", "b", 1, 6))}))
			}
			f.contentIs("a", "old\n")
			f.noObservations()
			f.intentEquals("a", observed)
		})
	}

	t.Run("checks both move targets when its destination was published but the reply is lost", func(t *testing.T) {
		f := setupPatch(t, patchFixtureOptions{})
		f.file("a", "old\n")
		observed := f.mustIntent("a")
		f.fs.moveFn = func(_ context.Context, _, destination dshfs.FsTarget, _ dshfs.MoveOptions, _ *sandbox.SandboxExecutionPolicy) (dshfs.FsMoveOutcome, error) {
			if err := os.WriteFile(string(destination.TargetKey), []byte("published\n"), 0o644); err != nil {
				return dshfs.FsMoveOutcome{}, err
			}
			return dshfs.FsMoveOutcome{}, dshfs.NewFsError("move reply lost", "FS_IO_ERROR", nil)
		}
		sameReport(t, f.run(patchText(moveOp("a", "b"), addOp("c"))), commitReport([]PatchOperationOutcome{
			unknown(f.record("move", "a", 0, 2, "b"), "FS_IO_ERROR", "move reply lost — re-read the affected files before retrying"),
			skipped(f.record("add", "c", 1, 7)),
		}))
		f.contentIs("a", "old\n")
		f.contentIs("b", "published\n")
		f.noObservations()
		f.intentEquals("a", observed)
		f.intentFails("b", "FS_NOT_OBSERVED")
	})

	t.Run("retains preceding changes when an external edit invalidates the next commit guard", func(t *testing.T) {
		f := setupPatch(t, patchFixtureOptions{})
		f.file("b", "old\n")
		observed := f.mustIntent("b")
		f.fs.writeFn = func(c context.Context, target dshfs.FsTarget, content string, intent *dshfs.FsWriteIntent, policy *sandbox.SandboxExecutionPolicy) (dshfs.FsWriteOutcome, error) {
			result, err := f.fs.FileSystem.WriteText(c, target, content, intent, policy)
			if writeErr := os.WriteFile(f.path("b"), []byte("external edit\n"), 0o644); writeErr != nil {
				t.Fatal(writeErr)
			}
			return result, err
		}
		a, b := f.record("add", "a"), f.record("update", "b", 1, 4)
		report := f.run(patchText(addOp("a"), updateOp("b"), addOp("c")))
		if len(report.Outcomes) != 3 || report.Outcomes[1].Failure == nil || !strings.Contains(report.Outcomes[1].Failure.Message, "re-read the file, then retry") {
			t.Fatal(toJSON(t, report))
		}
		report.Outcomes[1].Failure.Message = ""
		sameReport(t, report, commitReport([]PatchOperationOutcome{
			completed(a, change(a.Path, nil, strp("new\n"))),
			failedOutcome(b, "FS_STALE_VERSION", ""),
			skipped(f.record("add", "c", 2, 8)),
		}, a.Path))
		f.contentIs("a", "new\n")
		f.contentIs("b", "external edit\n")
		f.absentFile("c")
		f.intentIsCurrent("a")
		f.intentEquals("b", observed)
	})

	t.Run("propagates programmer defects from mutation and preserves observed state", func(t *testing.T) {
		f := setupPatch(t, patchFixtureOptions{})
		f.file("a", "old\n")
		defect := errors.New("mutation defect")
		f.fs.patchFn = func(context.Context, dshfs.FsTarget, []fspatch.PatchHunk, *dshfs.FsVersion, *sandbox.SandboxExecutionPolicy) (dshfs.FsEditOutcome, error) {
			return dshfs.FsEditOutcome{}, defect
		}
		_, err := f.sandbox.executePatch(patchEnv{ctx: f.root, fs: f.fs, sandbox: f.sandbox, exec: f.exec}, PatchExecutionRequest{Patch: patchText(updateOp("a"))})
		if !errors.Is(err, defect) {
			t.Fatal(err)
		}
		f.contentIs("a", "old\n")
		f.noObservations()
		f.intentIsCurrent("a")
	})

	t.Run("reports the locked move source after an external edit following preflight", func(t *testing.T) {
		f := setupPatch(t, patchFixtureOptions{noPolicy: true})
		f.file("a", "old\n")
		f.fs.moveFn = func(c context.Context, source, destination dshfs.FsTarget, options dshfs.MoveOptions, policy *sandbox.SandboxExecutionPolicy) (dshfs.FsMoveOutcome, error) {
			if err := os.WriteFile(f.path("a"), []byte("old\nexternal\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			return f.fs.FileSystem.MoveFile(c, source, destination, options, policy)
		}
		f.fs.readCalls = 0
		report := f.run(patchText(moveOp("a", "b")))
		sameReport(t, report, commitReport([]PatchOperationOutcome{completed(f.record("move", "a", 0, 2, "b"),
			change(f.path("b"), nil, strp("new\nexternal\n")),
			change(f.path("a"), strp("old\nexternal\n"), nil),
		)}, f.path("b"), f.path("a")))
		if f.fs.readCalls != 1 {
			t.Fatal(f.fs.readCalls)
		}
		f.contentIs("b", "new\nexternal\n")
	})

	t.Run("stops at the first provider sandbox denial under read-only policy", func(t *testing.T) {
		f := setupPatch(t, patchFixtureOptions{mode: sandbox.ModeReadOnly})
		f.file("a", "old\n")
		b := f.record("add", "b")
		report := f.run(patchText(addOp("b"), updateOp("a"), removeOp("a")))
		if len(report.Outcomes) != 3 || report.Outcomes[0].Failure == nil || !strings.Contains(report.Outcomes[0].Failure.Message, "[sandbox: file access denied under read-only mode]") {
			t.Fatal(toJSON(t, report))
		}
		report.Outcomes[0].Failure.Message = ""
		sameReport(t, report, commitReport([]PatchOperationOutcome{
			failedOutcome(b, "FS_SANDBOX_DENIED", ""),
			skipped(f.record("update", "a", 1, 4)),
			skipped(f.record("delete", "a", 2, 8)),
		}))
		f.contentIs("a", "old\n")
		f.absentFile("b")
		f.noObservations()
	})

	t.Run("retains earlier writes when the provider denies a move destination outside writable roots", func(t *testing.T) {
		f := setupPatch(t, patchFixtureOptions{mode: sandbox.ModeWorkspaceWrite})
		f.file("a", "old\n")
		// DSH uses process.cwd(); the temp dir is writable under workspace-write.
		cwd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		outside := filepath.Join(cwd, "patch-commit-outside-root")
		t.Cleanup(func() { _ = os.Remove(outside) })
		b := f.record("add", "b")
		report := f.run(patchText(addOp("b"), moveOp("a", outside)))
		if len(report.Outcomes) != 2 || report.Outcomes[1].Failure == nil || !strings.Contains(report.Outcomes[1].Failure.Message, "[sandbox: file access denied under workspace-write mode]") {
			t.Fatal(toJSON(t, report))
		}
		report.Outcomes[1].Failure.Message = ""
		move := f.record("move", "a", 1, 4)
		move.Destination = outside
		sameReport(t, report, commitReport([]PatchOperationOutcome{
			completed(b, change(b.Path, nil, strp("new\n"))),
			failedOutcome(move, "FS_SANDBOX_DENIED", ""),
		}, b.Path))
		f.contentIs("a", "old\n")
		f.contentIs("b", "new\n")
		got := []string{}
		for _, entry := range f.observations {
			got = append(got, entry.path)
		}
		if !reflect.DeepEqual(got, []string{b.Path}) {
			t.Fatal(got)
		}
	})
}
