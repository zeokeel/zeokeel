// Test composition for the real Git reads and writes: the filesystem,
// subprocess, sandbox, sandbox-policy, Session, projection, and
// working-directory services the forge panel injects (DSH's host tests).

package clientuiforge

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/internal/testenv"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxlocal "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-local"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
)

// TestMain lets the test binary act as the Landlock launcher and the scope
// bootstrap the way the zeokeel binary does.
func TestMain(m *testing.M) {
	if code, handled := sandboxlocal.HiddenCommand(os.Args[1:], os.Stdout, os.Stderr); handled {
		os.Exit(code)
	}
	if code, handled := subprocesslocal.ScopeBootstrapHiddenCommand(os.Args[1:], os.Stderr); handled {
		os.Exit(code)
	}
	_ = os.Setenv("LC_ALL", "C")
	_ = os.Setenv("LANGUAGE", "")
	os.Exit(m.Run())
}

func fixtureEnv() []string {
	var env []string
	for _, entry := range os.Environ() {
		if key, _, _ := strings.Cut(entry, "="); strings.HasPrefix(key, "GIT_") {
			continue
		}
		env = append(env, entry)
	}
	return append(env, "LC_ALL=C", "LANGUAGE=", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_PARAMETERS=", "GIT_CONFIG_COUNT=0")
}

func fixtureGit(t *testing.T, cwd string, args ...string) string {
	t.Helper()
	command := exec.Command("git", append([]string{"-c", "core.hooksPath=/dev/null"}, args...)...)
	command.Dir = cwd
	command.Env = fixtureEnv()
	out, err := command.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			t.Fatalf("git %v: %v: %s", args, err, exit.Stderr)
		}
		t.Fatalf("git %v: %v", args, err)
	}
	return strings.TrimSpace(string(out))
}

func requireGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		testenv.SkipDependency(t, "git", err)
	}
}

// fixtureRepository creates a repository with one commit.
func fixtureRepository(t *testing.T) string {
	t.Helper()
	requireGit(t)
	dir, err := os.MkdirTemp("", "dsh-forge-panel-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, path, "init", "-b", "main")
	fixtureGit(t, path, "config", "core.autocrlf", "false")
	fixtureGit(t, path, "config", "user.name", "Forge fixture")
	fixtureGit(t, path, "config", "user.email", "forge@example.invalid")
	fixtureGit(t, path, "config", "commit.gpgSign", "false")
	writeFixtureFile(t, path, "tracked.txt", "initial\n")
	fixtureGit(t, path, "add", "tracked.txt")
	fixtureGit(t, path, "commit", "-m", "initial")
	return path
}

func writeFixtureFile(t *testing.T, root, relative, content string) {
	t.Helper()
	full := filepath.Join(root, relative)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mount(t *testing.T, root cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := root.Plugin(plugin, config)
	if err != nil {
		t.Fatal(err)
	}
	if fiber.State() != cordis.Active {
		t.Fatalf("%s did not activate: %v", plugin.Name(), fiber.Error())
	}
	return fiber
}

type fsPlugin struct{ cwd string }

func (fsPlugin) Name() string { return "LocalFileSystem" }

func (p fsPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	local, err := fslocal.NewLocalFileSystem(ctx, fslocal.Config{Cwd: p.cwd, DiffBasisMaxBytes: fslocal.DefaultDiffBasisMaxBytes})
	if err != nil {
		return err
	}
	_, err = ctx.Provide(dshfs.Key, dshfs.FileSystem(local))
	return err
}

type runtimePlugin struct{}

func (runtimePlugin) Name() string { return "LocalSubprocessRuntime" }

func (runtimePlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	local := subprocesslocal.NewLocalSubprocessRuntime(ctx)
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{func() { _ = local.DisposeManagedProcesses() }}
	}); err != nil {
		return err
	}
	_, err := ctx.Provide(subprocess.Key, subprocess.Runtime(local))
	return err
}

type sandboxPlugin struct{}

func (sandboxPlugin) Name() string { return "LocalSandboxProvider" }

func (sandboxPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	probe := cordis.Root()
	defer func() { _ = probe.DisposeAll() }()
	fiber, err := probe.Plugin(&sandboxlocal.Plugin{}, nil)
	if err != nil {
		return err
	}
	if fiber.State() != cordis.Active {
		return fiber.Error()
	}
	provider, _ := cordis.Get(probe, sandbox.Key)
	_, err = ctx.Provide(sandbox.Key, provider)
	return err
}

// panelWorld is one test composition.
type panelWorld struct {
	root        cordis.Context
	session     *session.Session
	directories *workingdirectory.WorkingDirectoryService
	policies    *sandboxpolicy.SandboxPolicyService
	config      DiffConfig
}

// newPanelWorld composes the services and one Session in directory.
func newPanelWorld(t *testing.T, directory string) *panelWorld {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	mount(t, ctx, session.Plugin{}, nil)
	mount(t, ctx, sessionprojection.Plugin{}, nil)
	if _, err := agenttest.Mount(ctx); err != nil {
		t.Fatal(err)
	}
	mount(t, ctx, &systemprompt.Plugin{}, nil)
	mount(t, ctx, fsPlugin{cwd: directory}, nil)
	mount(t, ctx, runtimePlugin{}, nil)
	mount(t, ctx, sandboxPlugin{}, nil)
	mount(t, ctx, &sandboxpolicy.Plugin{}, map[string]any{"mode": "danger-full-access", "workspaceRoot": directory})
	mount(t, ctx, &workingdirectory.Plugin{}, nil)
	target, err := session.NewSession(session.SessionID("forge-panel-test"), nil, &session.SessionHeader{
		Version: session.SessionFormatVersion, ID: session.SessionID("forge-panel-test"), Cwd: directory,
	}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	directories, _ := cordis.Get(ctx, workingdirectory.Key)
	policies, _ := cordis.Get(ctx, sandboxpolicy.Key)
	return &panelWorld{
		root: ctx, session: target, directories: directories, policies: policies,
		config: DiffConfig{
			GitConfig:    GitConfig{GitCommand: "git", GitTimeoutMs: 20_000, GraceMs: 1_000, MaxOutputBytes: 1 << 20},
			MaxDiffBytes: 1 << 20, MaxUntrackedFiles: 100,
		},
	}
}

// tree writes the working tree relative to the repository root.
func (w *panelWorld) write(t *testing.T, relative, content string) {
	writeFixtureFile(t, w.directories.Get(w.session), relative, content)
}

func (w *panelWorld) gitInspection(t *testing.T, signal context.Context) *Inspection {
	t.Helper()
	inspection, err := InspectCheckout(w.root, w.config.GitConfig, w.session, w.directories.Get(w.session), signal)
	if err != nil {
		t.Fatal(err)
	}
	if inspection == nil {
		t.Fatal("the fixture is not a checkout")
	}
	return inspection
}
