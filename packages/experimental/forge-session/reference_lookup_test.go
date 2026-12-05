// Ports of the resolve half of DSH
// packages/experimental/forge-session/tests/reference-lookup.spec.ts: a
// confirmed lookup URL is recorded, and a lookup that fails, prints no URL, or
// outlives its signal records nothing. The lookup runs through the real local
// bash executor and shell environment, as DSH's spec does.

package forgesession

import (
	"context"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	bashlocal "github.com/zeokeel/zeokeel/packages/shell/bash-local"
	"github.com/zeokeel/zeokeel/packages/shell/shell"
	shellenv "github.com/zeokeel/zeokeel/packages/shell/shell-env"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
)

// mountShell mounts the local bash executor, its subprocess runtime, and the
// shell environment registry.
func mountShell(t *testing.T) (cordis.Context, shell.ShellExecutor, *shellenv.ShellEnvRegistry) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mount(t, root, subprocesslocal.Plugin{}, nil)
	mount(t, root, &bashlocal.Plugin{}, nil)
	mount(t, root, &shellenv.Plugin{}, nil)
	executor, err := root.Require(shell.Key)
	if err != nil {
		t.Fatal(err)
	}
	environment, err := root.Require(shellenv.Key)
	if err != nil {
		t.Fatal(err)
	}
	return root, executor, environment
}

// lookupFor builds a lookup whose command prints `output`.
func lookupFor(command string) lookup {
	return lookup{
		command: command,
		cwd:     "/",
		rules:   compileRules([]*ForgeCommandRule{ghCommands()}),
		rule:    "gh",
	}
}

func TestRecordsAConfirmedLookupURL(t *testing.T) {
	root, executor, environment := mountShell(t)
	url := "https://fake.test/octo/demo/pull/3"
	var recorded []string
	err := resolveLookup(root, executor, environment, lookupFor("echo "+url), context.Background(), 30_000, func(_ *session.Session, found string) {
		recorded = append(recorded, found)
	})
	if err != nil {
		t.Fatal(err)
	}
	sameJSON(t, "recorded", recorded, []string{url})
}

func TestFailsALookupThatPrintsNoChangeRequestURL(t *testing.T) {
	root, executor, environment := mountShell(t)
	var recorded []string
	err := resolveLookup(root, executor, environment, lookupFor("echo not-a-url"), context.Background(), 30_000, func(_ *session.Session, found string) {
		recorded = append(recorded, found)
	})
	if err == nil || !strings.Contains(err.Error(), "the gh lookup printed no change request URL") {
		t.Fatalf("got %v", err)
	}
	if len(recorded) != 0 {
		t.Fatalf("recorded %v", recorded)
	}
}

func TestFailsALookupThatDoesNotCompleteSuccessfully(t *testing.T) {
	root, executor, environment := mountShell(t)
	err := resolveLookup(root, executor, environment, lookupFor("echo https://fake.test/octo/demo/pull/3; exit 3"), context.Background(), 30_000, func(*session.Session, string) {})
	if err == nil || !strings.Contains(err.Error(), "the gh lookup did not complete successfully") {
		t.Fatalf("got %v", err)
	}
}

func TestAbandonsALookupWhoseSignalEnds(t *testing.T) {
	root, executor, environment := mountShell(t)
	signal, cancel := context.WithCancelCause(context.Background())
	cancel(context.Canceled)
	recorded := 0
	err := resolveLookup(root, executor, environment, lookupFor("echo https://fake.test/octo/demo/pull/3"), signal, 30_000, func(*session.Session, string) {
		recorded++
	})
	if err == nil {
		t.Fatal("expected the cancellation")
	}
	if recorded != 0 {
		t.Fatalf("recorded %d", recorded)
	}
}
