// Host behaviour of the local reads and writes against a real Git repository
// (DSH tests/local-diff.host.spec.ts, tests/local-write.host.spec.ts,
// tests/local-head.host.spec.ts, tests/git.host.spec.ts).

package clientuiforge

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestInspectCheckoutFacts(t *testing.T) {
	root := fixtureRepository(t)
	world := newPanelWorld(t, root)
	inspection := world.gitInspection(t, context.Background())
	if inspection.Checkout.Root != root || inspection.Checkout.Branch == nil || *inspection.Checkout.Branch != "main" {
		t.Fatalf("checkout = %+v", inspection.Checkout)
	}
	if inspection.Checkout.Commit == nil || len(*inspection.Checkout.Commit) < 7 {
		t.Fatalf("commit = %v", inspection.Checkout.Commit)
	}
	if inspection.Checkout.Linked {
		t.Fatal("the source checkout is not a linked worktree")
	}
	if inspection.Upstream != nil || len(inspection.Remotes) != 0 {
		t.Fatalf("upstream = %v, remotes = %v", inspection.Upstream, inspection.Remotes)
	}
	if inspection.CommonDir != filepath.Join(root, ".git") {
		t.Fatalf("commonDir = %q", inspection.CommonDir)
	}
}

func TestInspectCheckoutOutsideRepository(t *testing.T) {
	root := fixtureRepository(t)
	// The Git directory holds no working tree, so Git answers that the
	// operation must be run in a work tree.
	directory := filepath.Join(root, ".git")
	world := newPanelWorld(t, directory)
	if inspection, err := InspectCheckout(world.root, world.config.GitConfig, world.session, directory, context.Background()); err != nil || inspection != nil {
		t.Fatalf("inspection = %+v, %v", inspection, err)
	}
}

func TestLocalDiffScopes(t *testing.T) {
	root := fixtureRepository(t)
	world := newPanelWorld(t, root)
	world.write(t, "tracked.txt", "changed\n")
	world.write(t, "notes/new.txt", "hello\n")
	layers := NewFileLayers(nil, nil)

	unstaged, err := LocalDiff(world.root, world.config, world.session, root, nil,
		ForgeLocalScope{Kind: ScopeUnstaged}, layers, context.Background(), "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if len(unstaged.Files) != 2 {
		t.Fatalf("unstaged files = %+v", unstaged.Files)
	}
	if unstaged.Files[0].Path != "tracked.txt" || unstaged.Files[0].Status != DiffModified || unstaged.Files[0].Additions != 1 {
		t.Fatalf("modified = %+v", unstaged.Files[0])
	}
	if unstaged.Files[1].Path != "notes/new.txt" || !unstaged.Files[1].Untracked || unstaged.Files[1].Additions != 1 {
		t.Fatalf("untracked = %+v", unstaged.Files[1])
	}

	// The same read digests equally, which a lens version depends on.
	again, err := LocalDiff(world.root, world.config, world.session, root, nil,
		ForgeLocalScope{Kind: ScopeUnstaged}, layers, context.Background(), "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if again.Files[0].Digest != unstaged.Files[0].Digest {
		t.Fatal("equal diffs must digest equally")
	}

	if _, err := LocalWrite(world.root, world.config, world.session, root,
		ForgeLocalWrite{Kind: WriteStage, Files: []ForgeLocalWriteFile{{Path: "tracked.txt", Digest: unstaged.Files[0].Digest}}},
		layers, context.Background()); err != nil {
		t.Fatal(err)
	}
	staged, err := LocalDiff(world.root, world.config, world.session, root, nil,
		ForgeLocalScope{Kind: ScopeStaged}, layers, context.Background(), "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if len(staged.Files) != 1 || staged.Files[0].Path != "tracked.txt" || staged.Files[0].Layer != LayerImplementation {
		t.Fatalf("staged = %+v", staged.Files)
	}
}

func TestLocalWriteRefusesStaleAndReplacesPaths(t *testing.T) {
	root := fixtureRepository(t)
	world := newPanelWorld(t, root)
	world.write(t, "tracked.txt", "changed\n")
	layers := NewFileLayers(nil, nil)
	diff, err := LocalDiff(world.root, world.config, world.session, root, nil,
		ForgeLocalScope{Kind: ScopeUnstaged}, layers, context.Background(), "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	digest := diff.Files[0].Digest
	world.write(t, "tracked.txt", "changed again\n")
	_, err = LocalWrite(world.root, world.config, world.session, root,
		ForgeLocalWrite{Kind: WriteStage, Files: []ForgeLocalWriteFile{{Path: "tracked.txt", Digest: digest}}},
		layers, context.Background())
	var stale *LocalChangesStale
	if !errors.As(err, &stale) {
		t.Fatalf("stale write error = %v", err)
	}

	deleted := fixtureRepository(t)
	deletedWorld := newPanelWorld(t, deleted)
	if err := os.Remove(filepath.Join(deleted, "tracked.txt")); err != nil {
		t.Fatal(err)
	}
	removed, err := LocalDiff(deletedWorld.root, deletedWorld.config, deletedWorld.session, deleted, nil,
		ForgeLocalScope{Kind: ScopeUnstaged}, layers, context.Background(), "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if len(removed.Files) != 1 || removed.Files[0].Status != DiffDeleted {
		t.Fatalf("deleted = %+v", removed.Files)
	}
	if err := os.MkdirAll(filepath.Join(deleted, "tracked.txt"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = LocalWrite(deletedWorld.root, deletedWorld.config, deletedWorld.session, deleted,
		ForgeLocalWrite{Kind: WriteRestore, Files: []ForgeLocalWriteFile{{Path: "tracked.txt", Digest: removed.Files[0].Digest}}},
		layers, context.Background())
	var replaced *LocalPathReplaced
	if !errors.As(err, &replaced) {
		t.Fatalf("replaced path error = %v", err)
	}
}

func TestLocalTextAndOldText(t *testing.T) {
	root := fixtureRepository(t)
	world := newPanelWorld(t, root)
	world.write(t, "tracked.txt", "changed\n")
	if text, err := LocalText(world.root, world.config, world.session, root,
		ForgeLocalScope{Kind: ScopeUnstaged}, "tracked.txt", context.Background(), "HEAD"); err != nil || text != "changed\n" {
		t.Fatalf("new side = %q, %v", text, err)
	}
	old, err := LocalOldText(world.root, world.config, world.session, root,
		ForgeLocalScope{Kind: ScopeUnstaged}, nil, "tracked.txt", context.Background())
	if err != nil || old == nil || *old != "initial\n" {
		t.Fatalf("old side = %v, %v", old, err)
	}
	if _, err := LocalText(world.root, world.config, world.session, root,
		ForgeLocalScope{Kind: ScopeUnstaged}, "../outside", context.Background(), "HEAD"); err == nil {
		t.Fatal("a path outside the checkout is refused")
	}
}

func TestBaseBranchesAndCommits(t *testing.T) {
	root := fixtureRepository(t)
	world := newPanelWorld(t, root)
	inspection := world.gitInspection(t, context.Background())
	git, err := GitIn(world.root, world.config.GitConfig, world.session, root, context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	bases, err := BaseBranches(git, inspection, nil, "", 10, "HEAD", nil)
	if err != nil {
		t.Fatal(err)
	}
	if bases.Automatic != nil {
		t.Fatalf("a repository with one branch has no fork point: %+v", bases.Automatic)
	}
	if len(bases.Local) != 0 {
		t.Fatalf("the checked-out branch is hidden: %+v", bases.Local)
	}
	fixtureGit(t, root, "branch", "topic")
	bases, err = BaseBranches(git, inspection, nil, "", 10, "HEAD", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(bases.Local) != 1 || bases.Local[0].Name != "topic" {
		t.Fatalf("local = %+v", bases.Local)
	}

	fixtureGit(t, root, "checkout", "topic")
	world.write(t, "tracked.txt", "topic change\n")
	fixtureGit(t, root, "commit", "-am", "topic change")
	fixtureGit(t, root, "checkout", "main")
	git, err = GitIn(world.root, world.config.GitConfig, world.session, root, context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	fork, err := ChosenForkPoint(git, "refs/heads/topic", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if fork == nil || fork.Label != "topic" {
		t.Fatalf("fork = %+v", fork)
	}
	commits, err := LocalCommits(git, fork, 10, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if len(commits.Commits) != 0 {
		t.Fatalf("main has no commit the fork point lacks: %+v", commits)
	}
	head, err := BranchTip(git, "refs/heads/topic")
	if err != nil || head != "refs/heads/topic" {
		t.Fatalf("branch tip = %q, %v", head, err)
	}
	if _, err := BranchTip(git, "refs/heads/missing"); err == nil {
		t.Fatal("a missing branch must fail")
	}
}

func TestHasBranch(t *testing.T) {
	root := fixtureRepository(t)
	world := newPanelWorld(t, root)
	fixtureGit(t, root, "branch", "feature")
	exists, err := HasBranch(world.root, world.config.GitConfig, world.session, root, "feature", context.Background())
	if err != nil || !exists {
		t.Fatalf("feature = %v, %v", exists, err)
	}
	missing, err := HasBranch(world.root, world.config.GitConfig, world.session, root, "absent", context.Background())
	if err != nil || missing {
		t.Fatalf("absent = %v, %v", missing, err)
	}
}

func TestInsideCheckout(t *testing.T) {
	for _, path := range []string{"a", "a/b", "a b/c.txt", "./a"} {
		if !InsideCheckout(path) {
			t.Errorf("%q is inside", path)
		}
	}
	for _, path := range []string{"", "/a", "../a", "a/../../b", "C:/a", "a\x00b"} {
		if InsideCheckout(path) {
			t.Errorf("%q is outside", path)
		}
	}
}

func TestLocalDiffBranchScopeOfAnotherHead(t *testing.T) {
	root := fixtureRepository(t)
	world := newPanelWorld(t, root)
	fixtureGit(t, root, "checkout", "-b", "topic")
	world.write(t, "tracked.txt", "topic change\n")
	fixtureGit(t, root, "commit", "-am", "topic change")
	fixtureGit(t, root, "checkout", "main")
	world.write(t, "main.txt", "main change\n")
	fixtureGit(t, root, "add", "main.txt")
	fixtureGit(t, root, "commit", "-m", "main change")

	git, err := GitIn(world.root, world.config.GitConfig, world.session, root, context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	fork, err := ChosenForkPoint(git, "refs/heads/main", "refs/heads/topic")
	if err != nil {
		t.Fatal(err)
	}
	if fork == nil {
		t.Fatal("main and topic share history")
	}
	diff, err := LocalDiff(world.root, world.config, world.session, root, fork,
		ForgeLocalScope{Kind: ScopeBranch}, NewFileLayers(nil, nil), context.Background(), "refs/heads/topic")
	if err != nil {
		t.Fatal(err)
	}
	if len(diff.Files) != 1 || diff.Files[0].Path != "tracked.txt" || diff.Files[0].Additions != 1 {
		t.Fatalf("branch diff = %+v", diff.Files)
	}
	if diff.Base == nil || *diff.Base != "main" {
		t.Fatalf("base = %v", diff.Base)
	}
}
