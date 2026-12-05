//go:build !windows

// Ports DSH packages/shell/bash-sandbox/tests/partial-landlock.spec.ts:
// deterministic real-process proofs for runner classification through the
// REAL local provider and executor — direct runner-spawn failures of a
// configured runner, and a POSIX fake Landlock launcher that prints its
// partial-enforcement notice before exec.

package bashsandbox

import (
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxlocal "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-local"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/shell/shell"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
)

const (
	NOTICE       = "landlock-run: partial enforcement (older Landlock ABI)"
	FATAL_PREFIX = "landlock-run: "
	FATAL        = FATAL_PREFIX + "landlock ruleset error: Invalid argument"
)

// fakeLandlockLauncher writes a fake native launcher that reports partial
// enforcement, then execs or fails with fatalExit (0 = exec).
func fakeLandlockLauncher(t *testing.T, fatalExit int) string {
	t.Helper()
	launcher := filepath.Join(t.TempDir(), "landlock-run")
	fatalBranch := ""
	if fatalExit != 0 {
		fatalBranch = "printf '%s\\n' '" + FATAL + "' >&2\nexit " + strconv.Itoa(fatalExit) + "\n"
	}
	script := `#!/bin/sh
while [ "$#" -gt 0 ]; do
  case "$1" in
    --ro|--rw) shift 2 ;;
    --) shift; break ;;
    *) printf '%s\n' '` + FATAL_PREFIX + `usage error: unexpected fake argument' >&2; exit ` + strconv.Itoa(sandboxlocal.LAUNCHER_FAILURE_EXIT) + ` ;;
  esac
done
printf '%s\n' '` + NOTICE + `' >&2
` + fatalBranch + `exec "$@"
`
	if err := os.WriteFile(launcher, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return launcher
}

// realSetup mounts the real LocalSandboxProvider (internals adjusted by
// prepare), the policy service, subprocess-local, and the executor.
func realSetup(t *testing.T, sandboxConfig map[string]any, prepare func(*sandboxlocal.LocalSandboxProvider), policy map[string]any, exec map[string]any) *SandboxBashExecutor {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mount(t, root, sessionprojection.Plugin{}, nil)
	if sandboxConfig == nil {
		sandboxConfig = map[string]any{}
	}
	mount(t, root, &sandboxlocal.Plugin{Prepare: prepare}, sandboxConfig)
	mount(t, root, &sandboxpolicy.Plugin{}, policy)
	mount(t, root, subprocesslocal.Plugin{}, nil)
	runtime, _ := cordis.Get(root, subprocess.Key)
	runtime.(*subprocesslocal.LocalSubprocessRuntime).Internals.SpillDir = t.TempDir()
	p := &Plugin{}
	mount(t, root, p, exec)
	return p.Executor
}

func partialSetup(t *testing.T, fatalExit int) env {
	launcher := fakeLandlockLauncher(t, fatalExit)
	bash := realSetup(t, nil, func(p *sandboxlocal.LocalSandboxProvider) {
		p.Internals = sandboxlocal.SandboxInternals{
			Platform:         "linux",
			ProbeBwrap:       func() bool { return false },
			ProbeLandlock:    func([]string) string { return "partial" },
			LandlockLauncher: []string{launcher},
		}
	}, map[string]any{"mode": "read-only", "workspaceRoot": cwd(t)}, map[string]any{"cwd": cwd(t), "timeoutMs": 5_000})
	return env{bash: bash}
}

func configuredRunnerSetup(t *testing.T, runner string) env {
	bash := realSetup(t, map[string]any{
		"runnerCommand":           []any{runner},
		"runnerFailureSignatures": []any{"configured-runner: fatal"},
	}, nil, map[string]any{"mode": "read-only", "workspaceRoot": cwd(t)}, map[string]any{"cwd": cwd(t), "timeoutMs": 5_000})
	return env{bash: bash}
}

func TestClassifiesAnUnusableConfiguredRunnerThroughTheDirectSpawnErrorChannel(t *testing.T) {
	for _, kind := range []string{"missing", "unexecutable", "missing-interpreter"} {
		t.Run(kind, func(t *testing.T) {
			if kind == "unexecutable" && os.Geteuid() == 0 {
				// root's execve still refuses a file with no execute bit at all.
			}
			runner := filepath.Join(t.TempDir(), kind+"-runner")
			switch kind {
			case "unexecutable":
				os.WriteFile(runner, []byte("#!/bin/sh\nexit 0\n"), 0o644)
			case "missing-interpreter":
				os.WriteFile(runner, []byte("#!/dsh-definitely-missing-sandbox-interpreter\nexit 0\n"), 0o755)
			}
			e := configuredRunnerSetup(t, runner)
			_, err := e.run(t, shell.ShellExecRequest{Command: "true"})
			if code(err) != sandbox.SANDBOX_UNAVAILABLE || !isUnavailable(err) || !strings.Contains(err.Error(), runner) {
				t.Fatal(err)
			}
			task := e.start(t, shell.ShellExecRequest{Command: "true"})
			<-task.Done()
			if task.Status() != shell.StatusKilled {
				t.Fatal(task.Status())
			}
			if d := task.ReadOutput().Delta; !strings.Contains(d, "subprocess failed before reporting an outcome: Error: ") || !strings.Contains(d, runner) {
				t.Fatal(d)
			}
			yes := true
			eqInfo(t, task.Sandbox(), &shell.ShellSandboxInfo{Mode: "read-only", Enforcement: "full", RunnerFailed: &yes})
			if n := e.bash.pendingFacts(); n != 0 {
				t.Fatal(n)
			}
		})
	}
}

func TestClassifiesABareOrRelativeRunnerWhoseShebangInterpreterIsMissing(t *testing.T) {
	for _, form := range []string{"bare-name", "relative"} {
		t.Run(form, func(t *testing.T) {
			dir := t.TempDir()
			filename := "missing-interpreter-runner"
			runner := "./" + filename
			if form == "bare-name" {
				runner = filename
			}
			os.WriteFile(filepath.Join(dir, filename), []byte("#!/dsh-definitely-missing-sandbox-interpreter\nexit 0\n"), 0o755)
			e := configuredRunnerSetup(t, runner)
			request := shell.ShellExecRequest{Command: "true", Workdir: s(dir)}
			if form == "bare-name" {
				request = shell.ShellExecRequest{Command: "true", Env: map[string]string{"PATH": dir}}
			}
			_, err := e.run(t, request)
			if code(err) != sandbox.SANDBOX_UNAVAILABLE || !strings.Contains(err.Error(), runner) {
				t.Fatal(err)
			}
			task := e.start(t, request)
			<-task.Done()
			if task.Status() != shell.StatusKilled {
				t.Fatal(task.Status())
			}
			yes := true
			eqInfo(t, task.Sandbox(), &shell.ShellSandboxInfo{Mode: "read-only", Enforcement: "full", RunnerFailed: &yes})
		})
	}
}

func TestKeepsARealMalformedExecutableOrdinary(t *testing.T) {
	runner := filepath.Join(t.TempDir(), "malformed-runner")
	os.WriteFile(runner, []byte("not a native executable or shebang script\n"), 0o755)
	e := configuredRunnerSetup(t, runner)
	result, err := e.run(t, shell.ShellExecRequest{Command: "true"})
	if isUnavailable(err) {
		t.Fatal(err)
	}
	if err != nil {
		// Go exposes execve's ENOEXEC directly (DSH's Darwin branch).
		if subprocess.SpawnErrno(err) != "ENOEXEC" {
			t.Fatal(err)
		}
		background := e.start(t, shell.ShellExecRequest{Command: "true"})
		<-background.Done()
		if background.Status() != shell.StatusKilled {
			t.Fatal(background.Status())
		}
		if _, err := background.Result(); subprocess.SpawnErrno(err) != "ENOEXEC" || isUnavailable(err) {
			t.Fatal(err)
		}
	} else if *result.ExitCode != 127 {
		t.Fatalf("%+v", result)
	}
	if n := e.bash.pendingFacts(); n != 0 {
		t.Fatal(n)
	}
}

func TestKeepsChildExitsOrdinaryWhenTheNoticeIsTheOnlyRunnerLine(t *testing.T) {
	for _, exitCode := range []int{0, 1, 2, sandboxlocal.LAUNCHER_FAILURE_EXIT, 126, 127} {
		e := partialSetup(t, 0)
		result := e.mustRun(t, shell.ShellExecRequest{Command: "exit " + strconv.Itoa(exitCode)})
		if *result.ExitCode != exitCode || result.Stderr.Text != NOTICE+"\n" {
			t.Fatalf("%d: %+v", exitCode, result)
		}
		eqInfo(t, result.Sandbox, info("read-only", false, "partial"))
	}
}

func TestKeepsALandlockFatalLineAtAnOrdinaryExitAsInsufficientEvidence(t *testing.T) {
	for _, exitCode := range []int{1, 2} {
		e := partialSetup(t, exitCode)
		result := e.mustRun(t, shell.ShellExecRequest{Command: "true"})
		if *result.ExitCode != exitCode || result.Stderr.Text != NOTICE+"\n"+FATAL+"\n" {
			t.Fatalf("%+v", result)
		}
		eqInfo(t, result.Sandbox, info("read-only", false, "partial"))
	}
}

func TestReportsTheFatalLineAfterTheNoticeAsSandboxUnavailableDetail(t *testing.T) {
	e := partialSetup(t, sandboxlocal.LAUNCHER_FAILURE_EXIT)
	_, err := e.run(t, shell.ShellExecRequest{Command: "true"})
	if code(err) != sandbox.SANDBOX_UNAVAILABLE || !strings.Contains(err.Error(), "Runner failure: "+FATAL) || strings.Contains(err.Error(), NOTICE) {
		t.Fatal(err)
	}
}

func TestClassifiesANoticePlusChildPermissionDeniedAsADenial(t *testing.T) {
	e := partialSetup(t, 0)
	result := e.mustRun(t, shell.ShellExecRequest{Command: `printf "%s\n" "child: Permission denied" >&2; exit 1`})
	if result.Stderr.Text != NOTICE+"\nchild: Permission denied\n" {
		t.Fatal(result.Stderr.Text)
	}
	eqInfo(t, result.Sandbox, info("read-only", true, "partial"))
}

func TestAppliesTheSameEvidenceRuleToNoticeOnlyBackgroundExits(t *testing.T) {
	e := partialSetup(t, 0)
	for _, command := range []string{"exit 1", "exit 2", "exit " + strconv.Itoa(sandboxlocal.LAUNCHER_FAILURE_EXIT)} {
		task := e.start(t, shell.ShellExecRequest{Command: command})
		<-task.Done()
		eqInfo(t, task.Sandbox(), info("read-only", false, "partial"))
		if d := task.ReadOutput().Delta; !strings.Contains(d, NOTICE) {
			t.Fatal(d)
		}
	}
}

func TestClassifiesABackgroundNoticePlusChildPermissionDeniedAsDenial(t *testing.T) {
	e := partialSetup(t, 0)
	task := e.start(t, shell.ShellExecRequest{Command: `printf "%s\n" "child: Permission denied" >&2; exit 1`})
	<-task.Done()
	eqInfo(t, task.Sandbox(), info("read-only", true, "partial"))
}

func TestMakesABackgroundFatalLineOutrankDenialTextAfterTheNotice(t *testing.T) {
	e := partialSetup(t, sandboxlocal.LAUNCHER_FAILURE_EXIT)
	task := e.start(t, shell.ShellExecRequest{Command: "true"})
	<-task.Done()
	yes := true
	if got := task.Sandbox(); !reflect.DeepEqual(got, &shell.ShellSandboxInfo{Mode: "read-only", Enforcement: "partial", RunnerFailed: &yes}) {
		t.Fatalf("%+v", deref(got))
	}
	if d := task.ReadOutput().Delta; !strings.Contains(d, NOTICE) || !strings.Contains(d, FATAL) {
		t.Fatal(d)
	}
}
