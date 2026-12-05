// Port of DSH packages/experimental/sandbox-policy-git/tests/linked-worktree.spec.ts:
// which directory layouts name a shared Git directory, against a real
// filesystem and the layouts Git writes.

package sandboxpolicygit

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

type layoutFixture struct {
	t    *testing.T
	base string
	repo string
	read func(root string) (string, error)
}

func layout(t *testing.T) *layoutFixture {
	t.Helper()
	base, repo := scratch(t, "")
	fs := filesystem(t, base)
	return &layoutFixture{t: t, base: base, repo: repo, read: func(root string) (string, error) {
		found, err := FindLinkedWorktree(context.Background(), fs, root)
		if err != nil || found == nil {
			return "", err
		}
		return found.Common, nil
	}}
}

// expect asserts the common directory read for root ("" = undefined).
func (l *layoutFixture) expect(root, want string) {
	l.t.Helper()
	got, err := l.read(root)
	if err != nil {
		l.t.Fatalf("read %s: %v", root, err)
	}
	if got != want {
		l.t.Fatalf("read %s = %q, want %q", root, got, want)
	}
}

func (l *layoutFixture) expectTooLarge(root string) {
	l.t.Helper()
	_, err := l.read(root)
	if code, _ := dsherror.CodeOf(err); code != "FS_TOO_LARGE" {
		l.t.Fatalf("read %s = %v, want FS_TOO_LARGE", root, err)
	}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	mustDo(t, os.WriteFile(path, []byte(text), 0o644))
}

func mkdirAll(t *testing.T, path string) {
	t.Helper()
	mustDo(t, os.MkdirAll(path, 0o755))
}

// checkout is a hand-written checkout directory whose `.git` file holds pointer.
func checkout(t *testing.T, base, name, pointer string) string {
	t.Helper()
	root := filepath.Join(base, name)
	mkdirAll(t, root)
	write(t, filepath.Join(root, ".git"), pointer)
	return root
}

// gitEntries gives a hand-written directory the entries Git requires of a Git directory.
func gitEntries(t *testing.T, common string) {
	t.Helper()
	write(t, filepath.Join(common, "HEAD"), "ref: refs/heads/main\n")
	mustDo(t, os.Mkdir(filepath.Join(common, "objects"), 0o755))
	mustDo(t, os.Mkdir(filepath.Join(common, "refs"), 0o755))
}

// administration is a hand-written administration directory at path with the
// given pointer files; "-" omits a file.
func administration(t *testing.T, path, commondir, gitdir string) string {
	t.Helper()
	mkdirAll(t, path)
	if commondir != "-" {
		write(t, filepath.Join(path, "commondir"), commondir)
	}
	if gitdir != "-" {
		write(t, filepath.Join(path, "gitdir"), gitdir)
	}
	return path
}

// layouts Git writes

func TestNamesTheRepositoryGitDirectoryForALinkedWorktreeAlsoThroughASymlink(t *testing.T) {
	l := layout(t)
	linked := worktree(t, l.repo, l.base, "linked")
	mustDo(t, os.Symlink(linked, filepath.Join(l.base, "alias")))

	l.expect(linked, filepath.Join(l.repo, ".git"))
	l.expect(filepath.Join(l.base, "alias"), filepath.Join(l.repo, ".git"))
}

func TestNamesItForANestedWorktreeAndAWorktreeOfABareRepository(t *testing.T) {
	l := layout(t)
	outer := worktree(t, l.repo, l.base, "outer")
	inner := filepath.Join(outer, "inner")
	runGit(t, l.repo, "worktree", "add", "-q", "-b", "inner", inner)
	runGit(t, l.base, "clone", "-q", "--bare", l.repo, "bare.git")
	fromBare := filepath.Join(l.base, "from-bare")
	runGit(t, filepath.Join(l.base, "bare.git"), "worktree", "add", "-q", "-b", "from-bare", fromBare)

	l.expect(inner, filepath.Join(l.repo, ".git"))
	l.expect(fromBare, filepath.Join(l.base, "bare.git"))
}

func TestFollowsRelativePointers(t *testing.T) {
	l := layout(t)
	linked := worktree(t, l.repo, l.base, "relative")
	admin := filepath.Join(l.repo, ".git", "worktrees", "relative")
	rel := func(from, to string) string {
		out, err := filepath.Rel(from, to)
		mustDo(t, err)
		return out
	}
	write(t, filepath.Join(linked, ".git"), "gitdir: "+rel(linked, admin)+"\n")
	write(t, filepath.Join(admin, "gitdir"), rel(admin, filepath.Join(linked, ".git"))+"\n")
	commondir, err := os.ReadFile(filepath.Join(admin, "commondir"))
	mustDo(t, err)
	if strings.TrimSpace(string(commondir)) != "../.." {
		t.Fatalf("commondir = %q", commondir)
	}

	l.expect(linked, filepath.Join(l.repo, ".git"))
}

func TestNamesNothingForTheMainCheckoutASubdirectoryAPlainOrMissingDirectory(t *testing.T) {
	l := layout(t)
	linked := worktree(t, l.repo, l.base, "linked")
	mustDo(t, os.Mkdir(filepath.Join(linked, "src"), 0o755))
	mustDo(t, os.Mkdir(filepath.Join(l.base, "plain"), 0o755))

	l.expect(l.repo, "")
	l.expect(filepath.Join(linked, "src"), "")
	l.expect(filepath.Join(l.base, "plain"), "")
	l.expect(filepath.Join(l.base, "missing"), "")
}

func TestNamesNothingOnceTheRepositoryForgotTheWorktree(t *testing.T) {
	l := layout(t)
	linked := worktree(t, l.repo, l.base, "pruned")
	mustDo(t, os.RemoveAll(filepath.Join(l.repo, ".git", "worktrees", "pruned")))

	l.expect(linked, "")
}

// pointer files the checkout itself could have written

func TestNamesNothingForAMalformedSymlinkedOrMisdirectedPointer(t *testing.T) {
	l := layout(t)
	linked := worktree(t, l.repo, l.base, "genuine")
	mustDo(t, os.Mkdir(filepath.Join(l.base, "administration"), 0o755))
	viaLink := filepath.Join(l.base, "via-link")
	mustDo(t, os.Mkdir(viaLink, 0o755))
	mustDo(t, os.Symlink(filepath.Join(linked, ".git"), filepath.Join(viaLink, ".git")))

	l.expect(checkout(t, l.base, "malformed", "not a pointer\n"), "")
	l.expect(checkout(t, l.base, "blank", "\n"), "")
	l.expect(viaLink, "")
	l.expect(checkout(t, l.base, "to-root", "gitdir: /\n"), "")
	l.expect(checkout(t, l.base, "to-base", "gitdir: "+l.base+"\n"), "")
	l.expect(checkout(t, l.base, "to-directory", "gitdir: "+filepath.Join(l.base, "administration")+"\n"), "")
	l.expect(checkout(t, l.base, "to-git-directory", "gitdir: "+filepath.Join(l.repo, ".git")+"\n"), "")
	l.expect(checkout(t, l.base, "dangling", "gitdir: "+filepath.Join(l.base, "absent", "worktrees", "x")+"\n"), "")
}

func TestNamesNothingForTheAdministrationDirectoryOfAnotherCheckoutOrASubmodule(t *testing.T) {
	l := layout(t)
	worktree(t, l.repo, l.base, "victim")
	mkdirAll(t, filepath.Join(l.base, "super", ".git", "modules", "module"))

	l.expect(checkout(t, l.base, "thief", "gitdir: "+filepath.Join(l.repo, ".git", "worktrees", "victim")+"\n"), "")
	l.expect(checkout(t, l.base, filepath.Join("super", "module"), "gitdir: ../.git/modules/module\n"), "")
}

func TestNamesNothingWhenCommondirIsAbsentBlankADirectoryOrResolvesElsewhere(t *testing.T) {
	l := layout(t)
	forged := func(name, commondir string) string {
		root := filepath.Join(l.base, name)
		admin := administration(t, filepath.Join(l.base, name+"-git", "worktrees", "x"), commondir, filepath.Join(root, ".git")+"\n")
		return checkout(t, l.base, name, "gitdir: "+admin+"\n")
	}
	directory := forged("directory", "-")
	mustDo(t, os.Mkdir(filepath.Join(l.base, "directory-git", "worktrees", "x", "commondir"), 0o755))

	l.expect(forged("absent", "-"), "")
	l.expect(forged("blank", "\n"), "")
	l.expect(directory, "")
	l.expect(forged("escaping", "/\n"), "")
	l.expect(forged("sibling", "..\n"), "")
	// Matching pointers alone name nothing: the directory they name must be a Git directory.
	complete := forged("complete", "../..\n")
	l.expect(complete, "")
	gitEntries(t, filepath.Join(l.base, "complete-git"))
	l.expect(complete, filepath.Join(l.base, "complete-git"))
}

func TestNamesNothingWhenTheAdministrationDirectoryDoesNotPointBack(t *testing.T) {
	l := layout(t)
	forged := func(name, gitdir string) string {
		admin := administration(t, filepath.Join(l.base, name+"-git", "worktrees", "x"), "../..\n", gitdir)
		return checkout(t, l.base, name, "gitdir: "+admin+"\n")
	}

	l.expect(forged("absent", "-"), "")
	l.expect(forged("blank", "\n"), "")
	l.expect(forged("elsewhere", filepath.Join(l.base, "other", ".git")+"\n"), "")
	l.expect(forged("to-root", filepath.Join(l.base, "to-root")+"\n"), "")
}

func TestNamesNothingWhenTheSharedDirectoryContainsIsOrLiesInsideTheCheckout(t *testing.T) {
	l := layout(t)
	// <base>/pool/worktrees/self is its own administration directory, so <base>/pool would contain the checkout.
	self := filepath.Join(l.base, "pool", "worktrees", "self")
	administration(t, self, "../..\n", filepath.Join(self, ".git")+"\n")
	write(t, filepath.Join(self, ".git"), "gitdir: "+self+"\n")
	same := filepath.Join(l.base, "same")
	administration(t, filepath.Join(same, "worktrees", "x"), "../..\n", filepath.Join(same, ".git")+"\n")
	write(t, filepath.Join(same, ".git"), "gitdir: "+filepath.Join(same, "worktrees", "x")+"\n")
	inside := filepath.Join(l.base, "inside")
	administration(t, filepath.Join(inside, "fake", "worktrees", "x"), "../..\n", filepath.Join(inside, ".git")+"\n")
	write(t, filepath.Join(inside, ".git"), "gitdir: "+filepath.Join(inside, "fake", "worktrees", "x")+"\n")

	l.expect(self, "")
	l.expect(same, "")
	l.expect(inside, "")
}

// what the named directory must hold

func TestNamesNothingUntilTheDirectoryHoldsHEADObjectsAndRefs(t *testing.T) {
	l := layout(t)
	common := filepath.Join(l.base, "shaped-git")
	root := filepath.Join(l.base, "shaped")
	administration(t, filepath.Join(common, "worktrees", "x"), "../..\n", filepath.Join(root, ".git")+"\n")
	checkout(t, l.base, "shaped", "gitdir: "+filepath.Join(common, "worktrees", "x")+"\n")

	l.expect(root, "")
	mustDo(t, os.Mkdir(filepath.Join(common, "HEAD"), 0o755))
	l.expect(root, "")
	mustDo(t, os.RemoveAll(filepath.Join(common, "HEAD")))
	write(t, filepath.Join(common, "HEAD"), "ref: refs/heads/main\n")
	l.expect(root, "")
	write(t, filepath.Join(common, "objects"), "")
	l.expect(root, "")
	mustDo(t, os.Remove(filepath.Join(common, "objects")))
	mustDo(t, os.Mkdir(filepath.Join(common, "objects"), 0o755))
	l.expect(root, "")
	mustDo(t, os.Mkdir(filepath.Join(common, "refs"), 0o755))
	l.expect(root, common)
}

func TestReturnsTheAdministrationDirectoryWhoseFilesNameTheWorktree(t *testing.T) {
	base, repo := scratch(t, "")
	linked := worktree(t, repo, base, "linked")

	found, err := FindLinkedWorktree(context.Background(), filesystem(t, base), linked)
	mustDo(t, err)
	want := &LinkedWorktree{Common: filepath.Join(repo, ".git"), Administration: filepath.Join(repo, ".git", "worktrees", "linked")}
	if !reflect.DeepEqual(found, want) {
		t.Fatalf("got %+v, want %+v", found, want)
	}
}

// pointer file size

func TestReadsAPointerFileOfExactly8192BytesAndRejectsOneMoreInEachFile(t *testing.T) {
	l := layout(t)
	linked := worktree(t, l.repo, l.base, "sized")
	admin := filepath.Join(l.repo, ".git", "worktrees", "sized")
	pad := func(text string, size int) string { return text + strings.Repeat("\n", size-len(text)) }
	for _, file := range []string{filepath.Join(linked, ".git"), filepath.Join(admin, "commondir"), filepath.Join(admin, "gitdir")} {
		raw, err := os.ReadFile(file)
		mustDo(t, err)
		text := strings.TrimRight(string(raw), " \t\r\n")
		write(t, file, pad(text, 8192))
		l.expect(linked, filepath.Join(l.repo, ".git"))
		write(t, file, pad(text, 8193))
		l.expectTooLarge(linked)
		write(t, file, text+"\n")
	}
}

func TestCountsBytesNotCharacters(t *testing.T) {
	l := layout(t)
	// 2731 three-byte characters are 8193 bytes.
	root := checkout(t, l.base, "multibyte", strings.Repeat("中", 2731))
	raw, err := os.ReadFile(filepath.Join(root, ".git"))
	mustDo(t, err)
	if len(raw) != 8193 {
		t.Fatalf("size = %d", len(raw))
	}

	l.expectTooLarge(root)
}

// repositories beside each other

func TestNamesEachWorktreesOwnRepository(t *testing.T) {
	l := layout(t)
	other := repository(t, l.base, "other")

	l.expect(worktree(t, l.repo, l.base, "of-repo"), filepath.Join(l.repo, ".git"))
	l.expect(worktree(t, other, l.base, "of-other"), filepath.Join(other, ".git"))
}

// Go-only: the JavaScript `m`-flag pointer grammar.

func TestGitdirPointerGrammar(t *testing.T) {
	for _, c := range []struct {
		text, want string
		ok         bool
	}{
		{"gitdir: /a/b", "/a/b", true},
		{"gitdir:\t /a b \t", "/a b", true},
		{"other\ngitdir: x", "x", true},
		{"gitdir: a\rb", "a", true},
		{"gitdir:   \nnext", " ", true},
		{"gitdir:", "", false},
		{"not gitdir: x", "", false},
	} {
		got, ok := gitdirTarget(c.text)
		if got != c.want || ok != c.ok {
			t.Errorf("gitdirTarget(%q) = %q, %v; want %q, %v", c.text, got, ok, c.want, c.ok)
		}
	}
}
