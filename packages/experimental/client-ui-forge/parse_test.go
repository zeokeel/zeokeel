// Port of DSH packages/experimental/client-ui-forge/tests/parse.host.spec.ts.

package clientuiforge

import "testing"

func TestParseTopLevelAndName(t *testing.T) {
	if root, err := ParseTopLevel("/repo\n"); err != nil || root != "/repo" {
		t.Fatalf("ParseTopLevel = %q, %v", root, err)
	}
	if root, err := ParseTopLevel("/repo\r\n"); err != nil || root != "/repo" {
		t.Fatalf("ParseTopLevel CRLF = %q, %v", root, err)
	}
	if _, err := ParseTopLevel("\n"); err == nil {
		t.Fatal("empty output must fail")
	}
	if name := ParseName("main\n"); name == nil || *name != "main" {
		t.Fatalf("ParseName = %v", name)
	}
	if name := ParseName("\n"); name != nil {
		t.Fatal("no name must be nil")
	}
}

func TestParseRemotesGroupsURLs(t *testing.T) {
	remotes := ParseRemotes("origin\tgit@github.com:a/b.git (fetch)\norigin\tgit@github.com:a/b.git (push)\n" +
		"upstream\thttps://example.invalid/u/b (fetch)\n")
	if len(remotes) != 2 || remotes[0].Name != "origin" || len(remotes[0].URLs) != 1 || remotes[1].Name != "upstream" {
		t.Fatalf("remotes = %+v", remotes)
	}
}

func TestUpstreamBranchPicksLongestRemote(t *testing.T) {
	remotes := []GitRemote{{Name: "origin"}, {Name: "origin/fork"}}
	owner := upstreamBranch("origin/fork/main", remotes)
	if owner == nil || owner.Remote.Name != "origin/fork" || owner.Branch != "main" {
		t.Fatalf("owner = %+v", owner)
	}
	if upstreamBranch("elsewhere/main", remotes) != nil {
		t.Fatal("a branch without a configured remote has no owner")
	}
}

func TestRemoteOrder(t *testing.T) {
	remotes := []GitRemote{{Name: "up"}, {Name: "zeta"}, {Name: "origin"}}
	upstream := "up/main"
	ordered := RemoteOrder(&upstream, remotes)
	if ordered[0].Name != "up" || ordered[1].Name != "origin" || ordered[2].Name != "zeta" {
		t.Fatalf("order = %+v", ordered)
	}
}

func TestParseBaseBranches(t *testing.T) {
	output := "refs/heads/main\x00\nrefs/heads/feature/x\x00\nrefs/remotes/origin/HEAD\x00refs/remotes/origin/main\n" +
		"refs/remotes/origin/main\x00\n"
	selection := ParseBaseBranches(output, []string{"refs/heads/main"}, "FEAT", 10)
	if len(selection.Local) != 1 || selection.Local[0].Name != "feature/x" {
		t.Fatalf("local = %+v", selection.Local)
	}
	if len(selection.Remote) != 0 {
		t.Fatalf("the query filters remote branches too: %+v", selection.Remote)
	}
	all := ParseBaseBranches(output, nil, "", 10)
	if len(all.Remote) != 1 || all.Remote[0].Name != "origin/main" {
		t.Fatalf("remote = %+v", all.Remote)
	}
	limited := ParseBaseBranches(output, nil, "", 1)
	if len(limited.Local) != 1 || len(limited.Remote) != 1 {
		t.Fatalf("limit ignored: %+v", limited)
	}
}

func TestParseWorktrees(t *testing.T) {
	output := "worktree /repo\nHEAD abc\nbranch refs/heads/main\n\n" +
		"worktree /repo/wt\nHEAD def\nbranch refs/heads/topic\n\n" +
		"worktree /repo/gone\nHEAD ghi\nbranch refs/heads/lost\nprunable gitdir file points to non-existent location\n"
	trees := ParseWorktrees(output)
	if len(trees) != 2 || trees["refs/heads/main"] != "/repo" || trees["refs/heads/topic"] != "/repo/wt" {
		t.Fatalf("worktrees = %+v", trees)
	}
	if _, held := trees["refs/heads/lost"]; held {
		t.Fatal("a prunable entry is left out")
	}
}

func TestParseWorktreeBasesGroups(t *testing.T) {
	output := "refs/heads/main\x00\nrefs/heads/topic\x00\nrefs/remotes/origin/HEAD\x00refs/remotes/origin/main\n" +
		"refs/remotes/origin/main\x00\nrefs/remotes/origin/dev\x00\n"
	remotes := []GitRemote{{Name: "origin", URLs: []string{"https://example.invalid/o/r"}}}
	current := "main"
	bases := ParseWorktreeBases(output, &current, remotes, "", 10, func(GitRemote) *string {
		value := "o/r"
		return &value
	})
	if bases.Current == nil || bases.Current.Name != "main" {
		t.Fatalf("current = %+v", bases.Current)
	}
	if len(bases.Defaults) != 1 || bases.Defaults[0].Name != "origin/main" || bases.Defaults[0].Remote != "origin" {
		t.Fatalf("defaults = %+v", bases.Defaults)
	}
	if len(bases.Local) != 1 || bases.Local[0].Name != "topic" {
		t.Fatalf("local = %+v", bases.Local)
	}
	if len(bases.Remotes) != 1 || bases.Remotes[0].Name != "origin" || len(bases.Remotes[0].Branches) != 1 ||
		bases.Remotes[0].Branches[0].Name != "origin/dev" || bases.Remotes[0].Repository == nil || *bases.Remotes[0].Repository != "o/r" {
		t.Fatalf("remotes = %+v", bases.Remotes)
	}
}

func TestRemoteRepositoryStripsUserInfo(t *testing.T) {
	remote := GitRemote{Name: "origin", URLs: []string{"https://token@example.invalid/o/r.git"}}
	name := RemoteRepository(remote, func(string) *ForgeRepositoryName { return nil })
	if name == nil || *name != "https://example.invalid/o/r.git" {
		t.Fatalf("name = %v", name)
	}
	recognized := RemoteRepository(remote, func(string) *ForgeRepositoryName {
		return &ForgeRepositoryName{Owner: "o", Name: "r"}
	})
	if recognized == nil || *recognized != "o/r" {
		t.Fatalf("recognized = %v", recognized)
	}
	if empty := RemoteRepository(GitRemote{Name: "none"}, func(string) *ForgeRepositoryName { return nil }); empty != nil {
		t.Fatal("a remote without a URL names no repository")
	}
}
