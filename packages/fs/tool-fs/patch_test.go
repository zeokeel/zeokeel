// Port of DSH packages/fs/tool-fs/tests/patch/{success,resolution}.spec.ts,
// apply-patch.spec.ts and apply-patch-presentation.spec.ts over real
// fs-local / fs-sandbox providers.

package toolfs

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/tools"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
)

func change(path string, before, after *string) PatchFileChange {
	return PatchFileChange{Path: path, Before: before, After: after}
}

func completed(record PatchOperationRecord, changes ...PatchFileChange) PatchOperationOutcome {
	return PatchOperationOutcome{Status: StatusCompleted, Operation: record, Changes: changes}
}

func commitReport(outcomes []PatchOperationOutcome, affected ...string) PatchExecutionReport {
	if affected == nil {
		affected = []string{}
	}
	return PatchExecutionReport{Phase: PhaseCommit, Outcomes: outcomes, AffectedPaths: affected}
}

func sameReport(t *testing.T, got, want PatchExecutionReport) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("report mismatch\n got: %s\nwant: %s", toJSON(t, got), toJSON(t, want))
	}
}

func (f *patchFixture) intentIsCurrent(name string) {
	f.t.Helper()
	intent, err := f.editIntent(name)
	if err != nil || intent == nil || *intent != f.version(name) {
		f.t.Fatalf("edit intent for %s: %v %v", name, intent, err)
	}
}

func (f *patchFixture) intentFails(name, code string) {
	f.t.Helper()
	_, err := f.editIntent(name)
	if fsErr, ok := asFsError(err); !ok || fsErr.Code != code {
		f.t.Fatalf("edit intent for %s: %v (want %s)", name, err, code)
	}
}

func (f *patchFixture) absentFile(name string) {
	f.t.Helper()
	if _, ok := f.bytes(name); ok {
		f.t.Fatalf("%s exists", name)
	}
}

func (f *patchFixture) contentIs(name, want string) {
	f.t.Helper()
	if got, ok := f.bytes(name); !ok || got != want {
		f.t.Fatalf("%s: %q (exists %v), want %q", name, got, ok, want)
	}
}

func TestPatchSuccess(t *testing.T) {
	t.Run("applies multiple files and hunks while preserving storage line endings", func(t *testing.T) {
		f := setupPatch(t, patchFixtureOptions{})
		f.file("a", "old\r\ntail\r\n")
		a, b := f.record("update", "a"), f.record("add", "b", 1, 9)
		sameReport(t, f.run(patchText("*** Update File: a\n@@\n-old\n+new\n@@\n-tail\n+end", addOp("b"))), commitReport([]PatchOperationOutcome{
			completed(a, change(a.Path, strp("old\ntail\n"), strp("new\nend\n"))),
			completed(b, change(b.Path, nil, strp("new\n"))),
		}, a.Path, b.Path))
		f.contentIs("a", "new\r\nend\r\n")
		f.contentIs("b", "new\n")
		f.intentIsCurrent("a")
		f.intentIsCurrent("b")
	})

	t.Run("retains aliased updates and reacquires the version produced by the preceding update", func(t *testing.T) {
		f := setupPatch(t, patchFixtureOptions{})
		f.file("a", "old\n")
		a, second := f.record("update", "./a"), f.record("update", "a", 1, 6)
		a.Path = f.path("a")
		sameReport(t, f.run(patchText(updateOp("./a"), updateOp("a", "new", "last"))), commitReport([]PatchOperationOutcome{
			completed(a, change(a.Path, strp("old\n"), strp("new\n"))),
			completed(second, change(a.Path, strp("new\n"), strp("last\n"))),
		}, a.Path))
		if len(f.fs.patchCalls) != 2 || f.fs.patchCalls[1] == nil || len(f.observations) == 0 || *f.fs.patchCalls[1] != f.observations[0].observation.Version {
			t.Fatalf("second patch expected version %v / %v", f.fs.patchCalls, f.observations)
		}
		f.contentIs("a", "last\n")
		f.intentIsCurrent("a")
	})

	t.Run("simulates deletion then recreation at the same target", func(t *testing.T) {
		f := setupPatch(t, patchFixtureOptions{})
		f.file("a", "old\n")
		a := f.record("delete", "a")
		sameReport(t, f.run(patchText(removeOp("a"), addOp("a"))), commitReport([]PatchOperationOutcome{
			completed(a, change(a.Path, strp("old\n"), nil)),
			completed(f.record("add", "a", 1, 3), change(a.Path, nil, strp("new\n"))),
		}, a.Path))
		f.contentIs("a", "new\n")
		f.intentIsCurrent("a")
	})

	t.Run("simulates creation then update before the file exists on disk", func(t *testing.T) {
		f := setupPatch(t, patchFixtureOptions{})
		a := f.record("add", "a")
		sameReport(t, f.run(patchText(addOp("a"), updateOp("a", "new", "last"))), commitReport([]PatchOperationOutcome{
			completed(a, change(a.Path, nil, strp("new\n"))),
			completed(f.record("update", "a", 1, 4), change(a.Path, strp("new\n"), strp("last\n"))),
		}, a.Path))
		f.contentIs("a", "last\n")
		f.intentIsCurrent("a")
	})

	t.Run("moves and patches in one provider call then updates the simulated destination", func(t *testing.T) {
		f := setupPatch(t, patchFixtureOptions{})
		f.file("a", "old\r\n")
		f.file("b", "previous\n")
		a, b := f.record("move", "a", 0, 2, "b"), f.record("update", "b", 1, 7)
		sameReport(t, f.run(patchText(moveOp("a", "b"), updateOp("b", "new", "last"))), commitReport([]PatchOperationOutcome{
			completed(a, change(b.Path, strp("previous\n"), strp("new\n")), change(a.Path, strp("old\n"), nil)),
			completed(b, change(b.Path, strp("new\n"), strp("last\n"))),
		}, b.Path, a.Path))
		if len(f.fs.moveCalls) != 1 || len(f.fs.moveCalls[0].Hunks) != 1 {
			t.Fatalf("%+v", f.fs.moveCalls)
		}
		f.absentFile("a")
		f.contentIs("b", "last\r\n")
		f.intentFails("a", "FS_NOT_FOUND")
		f.intentIsCurrent("b")
	})

	t.Run("supports unconditional updates and moves without observation policy", func(t *testing.T) {
		f := setupPatch(t, patchFixtureOptions{noPolicy: true})
		f.file("a", "old\n", false)
		a, b := f.record("update", "a"), f.record("move", "a", 1, 6, "b")
		sameReport(t, f.run(patchText(updateOp("a"), moveOp("a", "b", "new", "last"))), commitReport([]PatchOperationOutcome{
			completed(a, change(a.Path, strp("old\n"), strp("new\n"))),
			completed(b, change(b.Destination, nil, strp("last\n")), change(a.Path, strp("new\n"), nil)),
		}, a.Path, b.Destination))
		f.contentIs("b", "last\n")
		f.absentFile("a")
		if intent, err := f.editIntent("b"); err != nil || intent != nil {
			t.Fatal(intent, err)
		}
	})

	for _, mode := range []sandbox.SandboxMode{sandbox.ModeWorkspaceWrite, sandbox.ModeDangerFullAccess} {
		t.Run("commits guarded changes under "+string(mode)+" policy", func(t *testing.T) {
			f := setupPatch(t, patchFixtureOptions{mode: mode})
			a := f.record("add", "a")
			sameReport(t, f.run(patchText(addOp("a"))), commitReport([]PatchOperationOutcome{
				completed(a, change(a.Path, nil, strp("new\n"))),
			}, a.Path))
			f.contentIs("a", "new\n")
			f.intentIsCurrent("a")
		})
	}

	t.Run("allows an add to overwrite a target already created in the patch", func(t *testing.T) {
		f := setupPatch(t, patchFixtureOptions{})
		a := f.record("add", "a")
		sameReport(t, f.run(patchText(addOp("a"), addOp("a", "last"))), commitReport([]PatchOperationOutcome{
			completed(a, change(a.Path, nil, strp("new\n"))),
			completed(f.record("add", "a", 1, 4), change(a.Path, strp("new\n"), strp("last\n"))),
		}, a.Path))
		f.contentIs("a", "last\n")
		f.intentIsCurrent("a")
	})

	t.Run("updates through a symbolic link and shares its observation with the target", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symlinks")
		}
		f := setupPatch(t, patchFixtureOptions{})
		f.file("a", "old\n")
		if err := os.Symlink("a", f.path("link")); err != nil {
			t.Fatal(err)
		}
		link := f.record("update", "link")
		sameReport(t, f.run(patchText(updateOp("link"))), commitReport([]PatchOperationOutcome{
			completed(link, change(f.path("a"), strp("old\n"), strp("new\n"))),
		}, f.path("a")))
		f.contentIs("link", "new\n")
		f.contentIs("a", "new\n")
		intent, err := f.editIntent("link")
		if err != nil || intent == nil || *intent != f.version("a") {
			t.Fatal(intent, err)
		}
	})

	t.Run("deletes a file created earlier in the patch and records confirmed absence", func(t *testing.T) {
		f := setupPatch(t, patchFixtureOptions{})
		a := f.record("add", "a")
		sameReport(t, f.run(patchText(addOp("a"), removeOp("a"))), commitReport([]PatchOperationOutcome{
			completed(a, change(a.Path, nil, strp("new\n"))),
			completed(f.record("delete", "a", 1, 4), change(a.Path, strp("new\n"), nil)),
		}, a.Path))
		f.absentFile("a")
		f.intentFails("a", "FS_NOT_FOUND")
	})
}

func TestPatchResolution(t *testing.T) {
	t.Run("collects path resolution failures while retaining resolved paths", func(t *testing.T) {
		f := setupPatch(t, patchFixtureOptions{})
		f.file("a", "old\n")
		f.fs.resolveFn = func(c context.Context, path string, options dshfs.ResolveOptions) (dshfs.FsTarget, error) {
			if path == "./denied" {
				return dshfs.FsTarget{}, dshfs.NewFsError("cannot resolve denied path", "FS_PERMISSION_DENIED", nil)
			}
			return f.fs.FileSystem.Resolve(c, path, options)
		}
		sameReport(t, f.run(patchText(updateOp("a"), addOp("./denied"), addOp("c"))), PatchExecutionReport{Phase: PhasePreflight, Refusals: []PatchRefusal{
			{Operation: PatchOperationRecord{Kind: "add", Path: "./denied", Index: 1, PatchLine: 6}, Failure: PatchFailure{Code: "FS_PERMISSION_DENIED", Message: "cannot resolve denied path"}},
		}})
		f.contentIs("a", "old\n")
		f.absentFile("c")
		if len(f.observations) != 0 {
			t.Fatal(f.observations)
		}
		f.intentIsCurrent("a")
	})

	t.Run("retains a resolved move source when only its destination cannot be resolved", func(t *testing.T) {
		f := setupPatch(t, patchFixtureOptions{})
		f.file("a", "old\n")
		f.fs.resolveFn = func(c context.Context, path string, options dshfs.ResolveOptions) (dshfs.FsTarget, error) {
			if path == "./denied" {
				return dshfs.FsTarget{}, dshfs.NewFsError("destination unread", "FS_NOT_OBSERVED", nil)
			}
			return f.fs.FileSystem.Resolve(c, path, options)
		}
		record := f.record("move", "a")
		record.Destination = "./denied"
		sameReport(t, f.run(patchText(moveOp("a", "./denied"), updateOp("a"))), PatchExecutionReport{Phase: PhasePreflight, Refusals: []PatchRefusal{
			{Operation: record, Failure: PatchFailure{Code: "FS_NOT_OBSERVED", Message: `cannot modify "./denied": file has not been read — read the file, then retry`}},
		}})
		f.contentIs("a", "old\n")
		f.intentIsCurrent("a")
	})

	t.Run("returns aborted resolution refusals for a signal aborted before entry", func(t *testing.T) {
		f := setupPatch(t, patchFixtureOptions{})
		// DSH's working-directory fixture ignores the signal; the real Go
		// service fails first with context.Canceled, so this case resolves
		// without an agent to reach the provider's abort check.
		agentExec := f.exec
		noAgent := *f.exec
		noAgent.Agent = nil
		f.exec = &noAgent
		f.cancel()
		sameReport(t, f.run(patchText(addOp("a"), moveOp("b", "c"))), PatchExecutionReport{Phase: PhasePreflight, Refusals: []PatchRefusal{
			{Operation: PatchOperationRecord{Kind: "add", Path: "a", Index: 0, PatchLine: 2}, Failure: PatchFailure{Code: "FS_ABORTED", Message: "resolve aborted"}},
			{Operation: PatchOperationRecord{Kind: "move", Path: "b", Destination: "c", Index: 1, PatchLine: 4}, Failure: PatchFailure{Code: "FS_ABORTED", Message: "resolve aborted"}},
		}})
		f.absentFile("a")
		if len(f.observations) != 0 {
			t.Fatal(f.observations)
		}
		f.exec = agentExec
		f.intentFails("a", "FS_NOT_OBSERVED")
	})
}

const patchGuidance = "Prefer apply_patch over separate edit calls for changes across files or separated regions. " +
	"Give every hunk enough surrounding context lines to match one place in the current file. " +
	"The whole patch is checked first (syntax, hunk matching, missing files) and a rejected patch changes nothing; once applying starts, operations run in order, stop at the first failure, and are not rolled back, so re-read affected files before retrying when needed."

func TestApplyPatchTool(t *testing.T) {
	t.Run("omits patch registration and guidance when disabled", func(t *testing.T) {
		disabled := false
		f := setupPatch(t, patchFixtureOptions{applyPatch: &disabled})
		if f.definition("apply_patch") != nil {
			t.Fatal("registered")
		}
		assembly, err := f.prompt.Assemble(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, section := range assembly.Sections {
			if section.Name == "tool:apply_patch" {
				t.Fatal("section present")
			}
		}
	})

	t.Run("registers patch guidance and removes tool and section on disposal", func(t *testing.T) {
		f := setupPatch(t, patchFixtureOptions{})
		if got := f.definition("apply_patch").Description; got != "Create, update, delete, or move UTF-8 text files with one patch; prefer it over multiple edit calls when a change spans several files or separated regions." {
			t.Fatal(got)
		}
		section := func() (string, bool) {
			assembly, err := f.prompt.Assemble(context.Background(), nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, section := range assembly.Sections {
				if section.Name == "tool:apply_patch" && !section.Retire {
					return section.Text, true
				}
			}
			return "", false
		}
		if text, ok := section(); !ok || text != patchGuidance {
			t.Fatal(text)
		}
		if err := f.env.toolFs.Dispose(); err != nil {
			t.Fatal(err)
		}
		if f.definition("apply_patch") != nil {
			t.Fatal("still registered")
		}
		if _, ok := section(); ok {
			t.Fatal("section remains")
		}
	})

	t.Run("returns exact native values and applied metadata for all four operation kinds", func(t *testing.T) {
		f := setupPatch(t, patchFixtureOptions{})
		f.file("edit", "old\n")
		f.file("delete", "gone\n")
		f.file("source", "old\n")
		result := f.callPatch(patchText(updateOp("edit"), addOp("created"), removeOp("delete"), moveOp("source", "destination")))
		if result.IsError {
			t.Fatal(text(result))
		}
		p := f.path
		sameJSON(t, result.Value, `{"phase":"commit","cancelled":false,"operations":[`+
			`{"kind":"update","path":`+jsonQ(p("edit"))+`,"index":0,"patchLine":2,"status":"completed","changes":[{"path":`+jsonQ(p("edit"))+`,"before":"old\n","after":"new\n"}]},`+
			`{"kind":"add","path":`+jsonQ(p("created"))+`,"index":1,"patchLine":6,"status":"completed","changes":[{"path":`+jsonQ(p("created"))+`,"before":null,"after":"new\n"}]},`+
			`{"kind":"delete","path":`+jsonQ(p("delete"))+`,"index":2,"patchLine":8,"status":"completed","changes":[{"path":`+jsonQ(p("delete"))+`,"before":"gone\n","after":null}]},`+
			`{"kind":"move","path":`+jsonQ(p("source"))+`,"destination":`+jsonQ(p("destination"))+`,"index":3,"patchLine":9,"status":"completed","changes":[{"path":`+jsonQ(p("destination"))+`,"before":null,"after":"new\n"},{"path":`+jsonQ(p("source"))+`,"before":"old\n","after":null}]}`+
			`],"affectedPaths":[`+jsonQ(p("edit"))+`,`+jsonQ(p("created"))+`,`+jsonQ(p("delete"))+`,`+jsonQ(p("destination"))+`,`+jsonQ(p("source"))+`]}`)
		if got := text(result); got != "Success. Updated the following files:\nA "+p("created")+"\nM "+p("edit")+"\nM "+p("destination")+"\nD "+p("delete") {
			t.Fatalf("%q", got)
		}
		sameJSON(t, result.Meta, `{"stopped":false,"diffs":[{"path":`+jsonQ(p("edit"))+`,"oldText":"old","newText":"new"},{"path":`+jsonQ(p("delete"))+`,"oldText":"gone\n","newText":""},{"path":`+jsonQ(p("source"))+`,"oldText":"old\n","newText":""}]}`)
		f.contentIs("edit", "new\n")
		f.contentIs("destination", "new\n")
		f.absentFile("source")
	})

	t.Run("returns the empty patch confirmation", func(t *testing.T) {
		f := setupPatch(t, patchFixtureOptions{})
		result := f.callPatch(patchText())
		if result.IsError || text(result) != "Success. No operations in patch." {
			t.Fatal(text(result))
		}
		sameJSON(t, result.Value, `{"phase":"commit","cancelled":false,"operations":[],"affectedPaths":[]}`)
		sameJSON(t, result.Meta, `{"diffs":[],"stopped":false}`)
	})

	t.Run("throws typed syntax and aggregated unread-file refusals without diffs", func(t *testing.T) {
		f := setupPatch(t, patchFixtureOptions{})
		syntax := f.callPatch("invalid")
		if !syntax.IsError || info(syntax) != (tools.ToolErrorInfo{Name: "PatchToolError", Code: "PATCH_SYNTAX"}) || text(syntax) != "Error: Invalid patch at line 1: Expected '*** Begin Patch'" {
			t.Fatalf("%q %+v", text(syntax), info(syntax))
		}
		f.file("a", "old\n", false)
		f.file("b", "old\n", false)
		result := f.callPatch(patchText(updateOp("a"), updateOp("b")))
		a, b := f.path("a"), f.path("b")
		want := "Error: Patch rejected before any change (2 problems):\n" +
			"- operation 1 (update " + a + ", patch line 2): cannot modify \"" + a + "\": file has not been read — read the file, then retry\n" +
			"- operation 2 (update " + b + ", patch line 6): cannot modify \"" + b + "\": file has not been read — read the file, then retry"
		if !result.IsError || info(result) != (tools.ToolErrorInfo{Name: "FsError", Code: "FS_NOT_OBSERVED"}) || text(result) != want || result.Meta != nil {
			t.Fatalf("%q %+v %s", text(result), info(result), result.Meta)
		}
		f.contentIs("a", "old\n")
	})

	t.Run("preserves the symbolic-link refusal code", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symlinks")
		}
		f := setupPatch(t, patchFixtureOptions{})
		f.file("a", "old\n")
		if err := os.Symlink("a", f.path("link")); err != nil {
			t.Fatal(err)
		}
		if got := info(f.callPatch(patchText(removeOp("link")))); got != (tools.ToolErrorInfo{Name: "PatchToolError", Code: "PATCH_SYMLINK_SOURCE"}) {
			t.Fatal(got)
		}
	})

	t.Run("keeps a partial move as a value with its destination diff and exact stop text", func(t *testing.T) {
		f := setupPatch(t, patchFixtureOptions{})
		f.file("a", "old\n")
		f.fs.moveFn = func(c context.Context, source, destination dshfs.FsTarget, options dshfs.MoveOptions, policy *sandbox.SandboxExecutionPolicy) (dshfs.FsMoveOutcome, error) {
			read, err := f.fs.FileSystem.ReadText(c, source)
			if err != nil {
				return dshfs.FsMoveOutcome{}, err
			}
			outcome, err := f.fs.FileSystem.WriteText(c, destination, "new\n", options.ExpectedDestination, policy)
			if err != nil {
				return dshfs.FsMoveOutcome{}, err
			}
			return dshfs.FsMoveOutcome{SourceBefore: &read, Destination: outcome, SourceDeleted: false,
				SourceFailure: &dshfs.FsMoveSourceFailure{Code: "FS_PERMISSION_DENIED", Message: "source removal denied"}}, nil
		}
		result := f.callPatch(patchText(addOp("first"), moveOp("a", "b"), addOp("last")))
		if result.IsError {
			t.Fatal(text(result))
		}
		p := f.path
		want := "Patch stopped after 1 of 3 operations.\nCompleted:\nA " + p("first") + "\nFailed:\n" +
			"- operation 2 (move " + p("a") + " -> " + p("b") + ", patch line 4): source removal denied\n" +
			"  destination " + p("b") + " was written; source " + p("a") + " remains\nNot executed:\n- operation 3 (add " + p("last") + ")"
		if text(result) != want {
			t.Fatalf("%q", text(result))
		}
		sameJSON(t, result.Meta, `{"stopped":true,"diffs":[]}`)
		f.contentIs("a", "old\n")
		f.contentIs("b", "new\n")
		f.absentFile("last")
	})

	t.Run("reports uncertain writes with no invented diff and the reread remedy", func(t *testing.T) {
		f := setupPatch(t, patchFixtureOptions{})
		f.fs.writeFn = func(c context.Context, target dshfs.FsTarget, content string, intent *dshfs.FsWriteIntent, policy *sandbox.SandboxExecutionPolicy) (dshfs.FsWriteOutcome, error) {
			if _, err := f.fs.FileSystem.WriteText(c, target, content, intent, policy); err != nil {
				return dshfs.FsWriteOutcome{}, err
			}
			return dshfs.FsWriteOutcome{}, dshfs.NewFsError("connection lost", "FS_IO_ERROR", nil)
		}
		result := f.callPatch(patchText(addOp("a"), addOp("b")))
		want := "Patch stopped after 0 of 2 operations.\nOutcome unknown:\n" +
			"- operation 1 (add " + f.path("a") + ", patch line 2): connection lost — re-read the affected files before retrying\n" +
			"Not executed:\n- operation 2 (add " + f.path("b") + ")"
		if result.IsError || text(result) != want {
			t.Fatalf("%q", text(result))
		}
		sameJSON(t, result.Meta, `{"diffs":[],"stopped":true}`)
	})

	t.Run("advertises escalation only for a confining backend and throws the sandbox refusal", func(t *testing.T) {
		bare := setupPatch(t, patchFixtureOptions{})
		if strings.Contains(string(bare.definition("apply_patch").Parameters), "sandbox_permissions") {
			t.Fatal("bare advertises")
		}
		f := setupPatch(t, patchFixtureOptions{mode: sandbox.ModeReadOnly})
		if !strings.Contains(string(f.definition("apply_patch").Parameters), "sandbox_permissions") {
			t.Fatal("confining does not advertise")
		}
		a := f.path("a")
		result := f.call(nil, "apply_patch", map[string]any{"input": patchText(addOp(a), addOp(f.path("b")))})
		want := "Error: Patch rejected before any change (1 problems):\n- operation 1 (add " + a + ", patch line 2): [sandbox: file access denied under read-only mode]\n[sandbox: escalation available — retry this exact operation once with sandbox_permissions (the narrowest wider mode that suffices) + justification; the approval prompt asks the user]"
		if info(result) != (tools.ToolErrorInfo{Name: "FsError", Code: "FS_SANDBOX_DENIED"}) || text(result) != want || result.Meta != nil {
			t.Fatalf("%q %+v", text(result), info(result))
		}
	})

	t.Run("retains completed operations after a real write permission failure", func(t *testing.T) {
		if runtime.GOOS == "windows" || os.Getuid() == 0 {
			t.Skip("needs a non-root POSIX user")
		}
		f := setupPatch(t, patchFixtureOptions{})
		locked := f.path("locked")
		if err := os.Mkdir(locked, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
		result := f.callPatch(patchText(addOp("first"), addOp("locked/denied"), addOp("last")))
		denied := filepath.Join(locked, "denied")
		want := "Patch stopped after 1 of 3 operations.\nCompleted:\nA " + f.path("first") + "\nFailed:\n" +
			"- operation 2 (add " + denied + ", patch line 4): cannot write \"" + denied + "\": permission denied\nNot executed:\n" +
			"- operation 3 (add " + f.path("last") + ")"
		if result.IsError || text(result) != want {
			t.Fatalf("%q", text(result))
		}
		sameJSON(t, result.Meta, `{"stopped":true,"diffs":[]}`)
		f.contentIs("first", "new\n")
		f.absentFile("last")
	})
}

func jsonQ(s string) string {
	data, _ := json.Marshal(s)
	return string(data)
}

func TestApplyPatchPresentation(t *testing.T) {
	t.Run("previews every operation using raw paths, counting distinct files including move endpoints", func(t *testing.T) {
		input := patchText(addOp("a"), updateOp("b"), removeOp("c"), moveOp("d", "e"), "*** Update File: empty\n@@\n+insert", updateOp("b", "new", "last"))
		want := `{"card":"diff","title":"Apply patch (6 files)","diffs":[` +
			`{"path":"a","oldText":null,"newText":"new\n"},{"path":"b","oldText":"old","newText":"new"},` +
			`{"path":"d","oldText":"old","newText":"new"},{"path":"empty","oldText":null,"newText":"insert"},` +
			`{"path":"b","oldText":"new","newText":"last"}],"locations":[{"path":"a"},{"path":"b"},{"path":"c"},{"path":"d"},{"path":"e"},{"path":"empty"}]}`
		if got := toJSON(t, PresentPatchCall(input)); got != want {
			t.Fatal(got)
		}
		f := setupPatch(t, patchFixtureOptions{})
		if got := toJSON(t, f.definition("apply_patch").PresentCall(json.RawMessage(toJSON(t, map[string]any{"input": input})))); got != want {
			t.Fatal(got)
		}
		if got := toJSON(t, PresentPatchCall(patchText(removeOp("only")))); got != `{"card":"diff","title":"Apply patch (1 file)","diffs":[],"locations":[{"path":"only"}]}` {
			t.Fatal(got)
		}
		if PresentPatchCall("invalid") != nil {
			t.Fatal("invalid previews nothing")
		}
	})

	t.Run("falls back on failed or missing metadata and titles known stopped diffs", func(t *testing.T) {
		diffs := `[{"path":"a","oldText":"old","newText":"new"}]`
		result := tools.ToolResult{Content: []llm.ContentBlock{}, Meta: json.RawMessage(`{"diffs":` + diffs + `}`)}
		failed := result
		failed.IsError = true
		if PresentPatchResult(failed) != nil || PresentPatchResult(tools.ToolResult{Content: []llm.ContentBlock{}}) != nil {
			t.Fatal("must decline")
		}
		if got := toJSON(t, PresentPatchResult(result)); got != `{"card":"diff","title":"Apply patch","diffs":`+diffs+`}` {
			t.Fatal(got)
		}
		stopped := tools.ToolResult{Content: []llm.ContentBlock{}, Meta: json.RawMessage(`{"diffs":` + diffs + `,"stopped":true}`)}
		if got := toJSON(t, PresentPatchResult(stopped)); got != `{"card":"diff","title":"Apply patch (stopped)","diffs":`+diffs+`}` {
			t.Fatal(got)
		}
		f := setupPatch(t, patchFixtureOptions{})
		if got := toJSON(t, f.definition("apply_patch").PresentResult(json.RawMessage(toJSON(t, map[string]any{"input": patchText()})), stopped)); got != `{"card":"diff","title":"Apply patch (stopped)","diffs":`+diffs+`}` {
			t.Fatal(got)
		}
	})

	t.Run("rejects a malformed stopped flag", func(t *testing.T) {
		for _, meta := range []string{"", "null", "[]", `"stopped"`, "{}", `{"stopped":"true"}`, `{"stopped":false}`} {
			var raw json.RawMessage
			if meta != "" {
				raw = json.RawMessage(meta)
			}
			if StoppedFromMeta(raw) {
				t.Fatal(meta)
			}
		}
	})

	t.Run("stores no diff for creations or for removals without a bounded basis", func(t *testing.T) {
		value := PatchToolValue{Phase: PhaseCommit, AffectedPaths: []string{"a", "b"}, Operations: []PatchToolOperation{
			{Index: 0, Kind: "delete", Path: "a", PatchLine: 2, Status: StatusCompleted, Changes: []PatchFileChange{change("a", nil, nil)}},
			{Index: 1, Kind: "add", Path: "d", PatchLine: 3, Status: StatusCompleted, Changes: []PatchFileChange{change("d", nil, strp("created\n"))}},
			{Index: 2, Kind: "delete", Path: "e", PatchLine: 5, Status: StatusCompleted, Changes: []PatchFileChange{change("e", strp("gone\n"), nil)}},
			{Index: 3, Kind: "update", Path: "b", PatchLine: 6, Status: StatusFailed, Code: "FS_PERMISSION_DENIED", Message: strp("denied")},
			{Index: 4, Kind: "add", Path: "c", PatchLine: 7, Status: StatusSkipped},
		}}
		if got := toJSON(t, PatchPresentationMetaOf(value)); got != `{"diffs":[{"path":"e","oldText":"gone\n","newText":""}],"stopped":true}` {
			t.Fatal(got)
		}
		if got := RenderPatch(value); got != "Patch stopped after 3 of 5 operations.\nCompleted:\nA d\nD a\nD e\nFailed:\n"+
			"- operation 4 (update b, patch line 6): denied\nNot executed:\n- operation 5 (add c)" {
			t.Fatalf("%q", got)
		}
	})

	t.Run("reports cancellation and a move failure with no written destination", func(t *testing.T) {
		value := PatchToolValue{Phase: PhaseCommit, Cancelled: true, AffectedPaths: []string{}, Operations: []PatchToolOperation{
			{Index: 0, Kind: "move", Path: "a", Destination: "b", PatchLine: 2, Status: StatusFailed, Message: strp("cancelled"), Changes: []PatchFileChange{}},
			{Index: 1, Kind: "delete", Path: "c", PatchLine: 7, Status: StatusSkipped},
		}}
		if got := RenderPatch(value); got != "Patch stopped after 0 of 2 operations.\nFailed:\n"+
			"- operation 1 (move a -> b, patch line 2): cancelled\nNot executed:\n- operation 2 (delete c)" {
			t.Fatalf("%q", got)
		}
	})
}
