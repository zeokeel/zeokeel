// Port of DSH packages/experimental/worktree/tests/checkout-safety.spec.ts:
// worktree checkout Git configuration.

package worktree

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

func asNamed(err error, target *interface{ ErrorName() string }) bool { return errors.As(err, target) }

// gitCommandWith is fixture Git with extra environment entries.
func gitCommandWith(cwd string, extra []string, args ...string) *exec.Cmd {
	command := exec.Command("git", append([]string{"-c", "core.hooksPath=/dev/null"}, args...)...)
	command.Dir = cwd
	command.Env = append(gitEnv(), extra...)
	return command
}

func TestDisablesRequiredCleanAndSmudgeFiltersWithoutChangingRepositoryConfiguration(t *testing.T) {
	for _, driver := range []string{"some.nested.driver", "x=y", "lfs"} {
		t.Run(driver, func(t *testing.T) {
			root := repository(t, "")
			committed := "initial\n"
			if driver == "lfs" {
				committed = "version https://git-lfs.github.com/spec/v1\noid sha256:" + strings.Repeat("0", 64) + "\nsize 8\n"
			}
			must(t, os.WriteFile(filepath.Join(root, "tracked.txt"), []byte(committed), 0o644))
			must(t, os.WriteFile(filepath.Join(root, ".gitattributes"), []byte("*.txt filter="+driver+" -text\n"), 0o644))
			git(t, root, "add", ".gitattributes", "tracked.txt")
			git(t, root, "commit", "-m", "attributes")
			command, marker := filterCommand(t, root, false)
			git(t, root, "config", "filter."+driver+".clean", command)
			git(t, root, "config", "filter."+driver+".smudge", command)
			git(t, root, "config", "filter."+driver+".required", "true")
			git(t, root, "config", "filter."+driver+".unused", "preserved")
			configuration, err := os.ReadFile(filepath.Join(root, ".git/config"))
			must(t, err)

			control := filepath.Join(root, "ordinary-checkout")
			git(t, root, "worktree", "add", "-b", "ordinary", control)
			if !strings.Contains(contents(t, marker), "executed") {
				t.Fatal("control filter did not run")
			}
			eq(t, contents(t, filepath.Join(control, "tracked.txt")), "filtered\n"+committed)
			must(t, os.Remove(marker))

			w := harness(t, root, nil, "")
			created := w.mustCreate(w.testAgent(root), named("unfiltered"))

			eq(t, exists(marker), false)
			eq(t, contents(t, filepath.Join(created.Path, "tracked.txt")), committed)
			after, err := os.ReadFile(filepath.Join(root, ".git/config"))
			must(t, err)
			eq(t, bytes.Equal(after, configuration), true)
		})
	}
}

func TestDisablesARequiredProcessFilterThatMakesOrdinaryCheckoutFail(t *testing.T) {
	root := repository(t, "")
	must(t, os.WriteFile(filepath.Join(root, ".gitattributes"), []byte("*.txt filter=process-driver -text\n"), 0o644))
	git(t, root, "add", ".gitattributes")
	git(t, root, "commit", "-m", "attributes")
	command, marker := filterCommand(t, root, true)
	git(t, root, "config", "filter.process-driver.process", command)
	git(t, root, "config", "filter.process-driver.required", "true")
	control := filepath.Join(root, "ordinary-checkout")
	if _, err := gitErr(root, "worktree", "add", "-b", "ordinary", control); err == nil {
		t.Fatal("ordinary checkout succeeded")
	}
	eq(t, contents(t, marker), "executed\n")
	must(t, os.Remove(marker))

	w := harness(t, root, nil, "")
	created := w.mustCreate(w.testAgent(root), named("unfiltered"))

	eq(t, exists(marker), false)
	eq(t, contents(t, filepath.Join(created.Path, "tracked.txt")), "initial\n")
}

func TestRestoresARemovedCheckoutWithoutRunningItsRequiredSmudgeFilter(t *testing.T) {
	root := repository(t, "")
	must(t, os.WriteFile(filepath.Join(root, ".gitattributes"), []byte("*.txt filter=configured -text\n"), 0o644))
	git(t, root, "add", ".gitattributes")
	git(t, root, "commit", "-m", "attributes")
	w := harness(t, root, nil, "")
	agent := w.testAgent(root)
	created := w.mustCreate(agent, named("restored"))
	must(t, os.RemoveAll(created.Path))
	command, marker := filterCommand(t, root, false)
	git(t, root, "config", "filter.configured.smudge", command)
	git(t, root, "config", "filter.configured.required", "true")
	control := filepath.Join(root, "ordinary-checkout")
	git(t, root, "worktree", "add", "-b", "ordinary", control)
	eq(t, contents(t, filepath.Join(control, "tracked.txt")), "filtered\ninitial\n")
	must(t, os.Remove(marker))

	_, err := w.restore(agent, created)
	must(t, err)

	eq(t, exists(marker), false)
	eq(t, contents(t, filepath.Join(created.Path, "tracked.txt")), "initial\n")
}

func TestRetainsStoredBinaryContentWithoutRunningItsDecryptionFilter(t *testing.T) {
	root := repository(t, "")
	stored := []byte{0, 255, 17, 128, 10}
	must(t, os.WriteFile(filepath.Join(root, "tracked.txt"), stored, 0o644))
	must(t, os.WriteFile(filepath.Join(root, ".gitattributes"), []byte("tracked.txt filter=encrypted -text\n"), 0o644))
	git(t, root, "add", ".gitattributes", "tracked.txt")
	git(t, root, "commit", "-m", "stored binary content")
	git(t, root, "config", "filter.encrypted.smudge", `printf 'decrypted content\n'`)
	control := filepath.Join(root, "ordinary-checkout")
	git(t, root, "worktree", "add", "-b", "ordinary", control)
	eq(t, contents(t, filepath.Join(control, "tracked.txt")), "decrypted content\n")

	w := harness(t, root, nil, "")
	created := w.mustCreate(w.testAgent(root), named("stored"))

	got, err := os.ReadFile(filepath.Join(created.Path, "tracked.txt"))
	must(t, err)
	eq(t, got, stored)
}

func TestReportsInvalidDestinationOnlyConfigurationAndRetainsTheUnpopulatedCheckout(t *testing.T) {
	root := repository(t, "")
	included := filepath.Join(root, "invalid-config")
	must(t, os.WriteFile(included, []byte("[invalid configuration\n"), 0o644))
	git(t, root, "config", "includeIf.onbranch:invalid.path", included)
	w := harness(t, root, nil, "")
	agent := w.testAgent(root)

	_, err := w.create(agent, named("invalid"))
	wantCode(t, err, WORKTREE_COMMAND_FAILED, "")
	if !regexp.MustCompile(`(?s)Any created checkout and branch are retained.*bad config line`).MatchString(err.Error()) {
		t.Fatalf("message %q", err.Error())
	}
	var named interface{ ErrorName() string }
	if !asNamed(err, &named) || named.ErrorName() != "WorktreeError" {
		t.Fatalf("name of %v", err)
	}

	eq(t, w.cwd(agent), root)
	eq(t, exists(filepath.Join(root, ".agents/worktrees/invalid/.git")), true)
	eq(t, exists(filepath.Join(root, ".agents/worktrees/invalid/tracked.txt")), false)
	if !strings.Contains(git(t, root, "branch", "--list", "invalid"), "invalid") {
		t.Fatal("branch not retained")
	}
}

func TestRefusesTruncatedDestinationFilterConfigurationBeforeMaterializingFiles(t *testing.T) {
	root := repository(t, "")
	git(t, root, "config", "filter."+strings.Repeat("long-driver-", 100)+".smudge", "unavailable-filter")
	w := harness(t, root, map[string]any{"maxOutputBytes": 256}, "")
	agent := w.testAgent(root)

	_, err := w.create(agent, named("bounded"))
	wantCode(t, err, WORKTREE_OUTPUT_TOO_LARGE, "output exceeds maxOutputBytes")

	eq(t, w.cwd(agent), root)
	eq(t, exists(filepath.Join(root, ".agents/worktrees/bounded/.git")), true)
	eq(t, exists(filepath.Join(root, ".agents/worktrees/bounded/tracked.txt")), false)
}

func TestDiscoversFiltersSelectedOnlyByTheNewlyCreatedBranch(t *testing.T) {
	root := repository(t, "")
	must(t, os.WriteFile(filepath.Join(root, ".gitattributes"), []byte("*.txt filter=destination-only -text\n"), 0o644))
	git(t, root, "add", ".gitattributes")
	git(t, root, "commit", "-m", "attributes")
	command, marker := filterCommand(t, root, false)
	included := filepath.Join(root, "destination-config")
	git(t, root, "config", "--file", included, "filter.destination-only.smudge", command)
	git(t, root, "config", "--file", included, "filter.destination-only.required", "true")
	git(t, root, "config", "includeIf.onbranch:destination.path", included)
	if _, err := gitErr(root, "config", "--get-regexp", `^filter\.`); exitCode(err) != 1 {
		t.Fatalf("source sees filters: %v", err)
	}

	w := harness(t, root, nil, "")
	created := w.mustCreate(w.testAgent(root), named("destination"))

	eq(t, git(t, created.Path, "config", "filter.destination-only.smudge"), command)
	eq(t, exists(marker), false)
	eq(t, contents(t, filepath.Join(created.Path, "tracked.txt")), "initial\n")
}

func TestIgnoresInheritedRepositoryReplacementRefAndCommandConfigSelectors(t *testing.T) {
	root := repository(t, "")
	other := repository(t, "")
	baseCommit := git(t, root, "rev-parse", "HEAD")
	git(t, root, "checkout", "-b", "replacement")
	must(t, os.WriteFile(filepath.Join(root, "tracked.txt"), []byte("redirected\n"), 0o644))
	git(t, root, "commit", "-am", "replacement")
	replacement := git(t, root, "rev-parse", "HEAD")
	git(t, root, "checkout", "main")
	git(t, root, "update-ref", "refs/alternate-replacements/"+baseCommit, replacement)
	w := harness(t, root, nil, "")
	agent := w.testAgent(root)
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_WORK_TREE", other)
	t.Setenv("GIT_COMMON_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_INDEX_FILE", filepath.Join(other, ".git/index"))
	t.Setenv("GIT_OBJECT_DIRECTORY", filepath.Join(other, ".git/objects"))
	t.Setenv("GIT_IMPLICIT_WORK_TREE", "0")
	t.Setenv("GIT_REPLACE_REF_BASE", "refs/alternate-replacements/")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.bare")
	t.Setenv("GIT_CONFIG_VALUE_0", "true")

	created := w.mustCreate(agent, named("selected"))

	eq(t, created.RepositoryRoot, root)
	eq(t, created.BaseCommit, baseCommit)
	eq(t, contents(t, filepath.Join(created.Path, "tracked.txt")), "initial\n")
	eq(t, git(t, other, "branch", "--list", "selected"), "")
}

func TestUsesTheSelectedCheckoutAttributesInsteadOfAnInheritedAttributeTree(t *testing.T) {
	root := repository(t, "")
	baseCommit := git(t, root, "rev-parse", "HEAD")
	git(t, root, "checkout", "-b", "foreign-attributes")
	must(t, os.WriteFile(filepath.Join(root, ".gitattributes"), []byte("tracked.txt text eol=crlf\n"), 0o644))
	git(t, root, "add", ".gitattributes")
	git(t, root, "commit", "-m", "foreign attributes")
	attributesCommit := git(t, root, "rev-parse", "HEAD")
	git(t, root, "checkout", "main")
	// The fixture Git drops every GIT_ variable, so the control checkout sets it explicitly.
	control := filepath.Join(root, "ordinary-checkout")
	controlCommand := gitCommandWith(root, []string{"GIT_ATTR_SOURCE=" + attributesCommit}, "worktree", "add", "-b", "ordinary", control)
	if out, err := controlCommand.CombinedOutput(); err != nil {
		t.Fatalf("control checkout: %v: %s", err, out)
	}
	if contents(t, filepath.Join(control, "tracked.txt")) != "initial\r\n" {
		t.Skip("this Git release ignores GIT_ATTR_SOURCE")
	}
	t.Setenv("GIT_ATTR_SOURCE", attributesCommit)

	w := harness(t, root, nil, "")
	created := w.mustCreate(w.testAgent(root), named("selected"))

	eq(t, created.BaseCommit, baseCommit)
	eq(t, contents(t, filepath.Join(created.Path, "tracked.txt")), "initial\n")
}

func TestHonorsRepositoryLocalReplacementRefsWhileReportingTheResolvedObjectName(t *testing.T) {
	root := repository(t, "")
	baseCommit := git(t, root, "rev-parse", "HEAD")
	git(t, root, "checkout", "-b", "replacement")
	must(t, os.WriteFile(filepath.Join(root, "tracked.txt"), []byte("repository replacement\n"), 0o644))
	git(t, root, "commit", "-am", "replacement")
	replacement := git(t, root, "rev-parse", "HEAD")
	git(t, root, "checkout", "main")
	git(t, root, "replace", baseCommit, replacement)
	configuration, err := os.ReadFile(filepath.Join(root, ".git/config"))
	must(t, err)

	w := harness(t, root, nil, "")
	created := w.mustCreate(w.testAgent(root), named("selected"))

	eq(t, created.BaseCommit, baseCommit)
	eq(t, contents(t, filepath.Join(created.Path, "tracked.txt")), "repository replacement\n")
	eq(t, git(t, root, "replace", "--list"), baseCommit)
	after, err := os.ReadFile(filepath.Join(root, ".git/config"))
	must(t, err)
	eq(t, bytes.Equal(after, configuration), true)
}

func TestReportsAMissingGitExecutableBeforeAllocatingACheckout(t *testing.T) {
	root := repository(t, "")
	w := harness(t, root, map[string]any{"gitCommand": filepath.Join(root, "unavailable-git")}, "")
	agent := w.testAgent(root)

	_, err := w.create(agent, named("unavailable"))
	if !subprocess.IsSubprocessError(err, subprocess.CodeExecutableNotFound) {
		t.Fatalf("err = %v", err)
	}

	eq(t, w.cwd(agent), root)
	eq(t, exists(filepath.Join(root, ".agents/worktrees")), false)
	eq(t, git(t, root, "branch", "--list", "unavailable"), "")
}
