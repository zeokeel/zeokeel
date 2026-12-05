// Port of DSH packages/deliverables/workspace-changes/tests/worktree.spec.ts:
// turns recorded in the checkout the Session works in — a worktree entered
// through the working-directory service.

package workspacechanges

import (
	"os"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
)

func TestSnapshotsTheWorktreeTheSessionEntered(t *testing.T) {
	requireGit(t)
	// Production headers record canonical paths; anchors compare as recorded, so the fixture does too.
	main := realpathT(t, scratchDir(t, "dsh-workspace-changes-worktree-"))
	git(t, main, "init", "-q", "-b", "main")
	writeFile(t, join(main, "a.txt"), "main\n")
	git(t, main, "add", "-A")
	git(t, main, "commit", "-q", "-m", "init")
	if err := os.MkdirAll(join(main, ".agents", "worktrees"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, join(main, ".agents", "worktrees", ".gitignore"), "*\n")
	worktree := join(main, ".agents", "worktrees", "x")
	git(t, main, "worktree", "add", "-q", "-b", "x", worktree)

	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mountT(t, root, session.Plugin{}, nil)
	mountT(t, root, sessionprojection.Plugin{}, nil)
	mountT(t, root, &systemprompt.Plugin{}, map[string]any{"includeHarnessIdentity": false})
	mountT(t, root, subprocesslocal.Plugin{}, nil)
	mountT(t, root, fslocal.Plugin{}, map[string]any{"cwd": main})
	mountT(t, root, &workingdirectory.Plugin{}, map[string]any{})
	fiber := mountT(t, root, &Plugin{}, map[string]any{})
	sessions, _ := cordis.Get(root, session.Key)
	fs, _ := cordis.Get(root, dshfs.Key)
	svc, _ := cordis.Get(root, Key)
	directories, _ := cordis.Get(root, workingdirectory.Key)
	f := &fixture{root: root, fiber: fiber, sessions: sessions, fs: fs, svc: svc}
	s := f.create(t, "worktree-turns", &session.SessionHeaderMeta{Cwd: main})
	agent := agenttest.WithSession(root, s)
	if _, err := directories.Set(bg, agent, worktree); err != nil {
		t.Fatal(err)
	}

	// A shell-only edit inside the worktree is a change of the worktree's repository.
	startTurn(t, s, 1)
	f.settle(t, s)
	writeFile(t, join(worktree, "a.txt"), "edited in the worktree\n")
	// Someone else edits the original checkout meanwhile; it is not this turn's work.
	writeFile(t, join(main, "a.txt"), "edited in the original checkout\n")
	toolCall(t, s, 1, "bash", map[string]any{"command": "edit"}, false)
	endTurn(t, s, 1, "")
	f.settle(t, s)

	// A file-tool edit lists its path relative to the worktree, not to the original project.
	startTurn(t, s, 2)
	f.settle(t, s)
	f.mutate(t, s, 2, "write", map[string]any{}, join(worktree, "b.txt"), func() { writeFile(t, join(worktree, "b.txt"), "new\n") }, false)
	endTurn(t, s, 2, "")
	f.settle(t, s)

	// Back in the original project, the next turn is snapshotted there again.
	if _, err := directories.Set(bg, agent, main); err != nil {
		t.Fatal(err)
	}
	startTurn(t, s, 3)
	f.settle(t, s)
	writeFile(t, join(main, "a.txt"), "edited again in the original checkout\n")
	toolCall(t, s, 3, "bash", map[string]any{"command": "edit"}, false)
	endTurn(t, s, 3, "")
	f.settle(t, s)

	got := f.changes(s)
	if len(got) != 3 {
		t.Fatalf("%d summaries", len(got))
	}
	for _, summary := range got {
		if summary.Snapshot == nil || !hexTree.MatchString(summary.Snapshot.Before) || !hexTree.MatchString(summary.Snapshot.After) {
			t.Fatalf("%+v", summary)
		}
		summary.Snapshot = nil
	}
	expectEqual(t, got, []*WorkspaceChangesSummary{
		{Turn: 1, Cwd: worktree, Total: 1, Added: 1, Deleted: 1, Files: []WorkspaceChangedFile{{Path: "a.txt", Display: "a.txt", Added: 1, Deleted: 1}}},
		{Turn: 2, Cwd: worktree, Total: 1, Added: 1, Files: []WorkspaceChangedFile{{Path: "b.txt", Display: "b.txt", Added: 1}}},
		{Turn: 3, Cwd: main, Total: 1, Added: 1, Deleted: 1, Files: []WorkspaceChangedFile{{Path: "a.txt", Display: "a.txt", Added: 1, Deleted: 1}}},
	})
}
