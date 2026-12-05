// Ports DSH packages/sandbox/sandbox-local/tests/local.spec.ts: profile
// dialects, ladder selection, verdict caching, probe-report parsing,
// per-rung denial signatures, and fail-closed behaviour through the real
// Confine path, with injected probes and fake launcher scripts.

package sandboxlocal

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

var (
	RO = sandbox.SandboxPolicy{Mode: "read-only", WorkspaceRoot: "/ws"}
	WW = sandbox.SandboxPolicy{Mode: "workspace-write", WorkspaceRoot: "/ws"}
)

func setup(t *testing.T, config map[string]any, internals SandboxInternals) (*LocalSandboxProvider, error) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if config == nil {
		config = map[string]any{}
	}
	plugin := &Plugin{Prepare: func(p *LocalSandboxProvider) { p.Internals = internals }}
	fiber, err := root.Plugin(plugin, config)
	if err == nil {
		err = fiber.Error()
	}
	if err != nil {
		return nil, err
	}
	provider, ok := root.Get(sandbox.Key)
	if !ok {
		t.Fatal("ctx.sandbox not provided")
	}
	return provider.(*LocalSandboxProvider), nil
}

func mustSetup(t *testing.T, config map[string]any, internals SandboxInternals) *LocalSandboxProvider {
	t.Helper()
	p, err := setup(t, config, internals)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func must[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func realpath(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func fakeScript(t *testing.T, name, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fakes need a POSIX host")
	}
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func fakeLauncher(t *testing.T, report string) []string {
	if report == "" {
		report = "landlock: fully enforced"
	}
	return []string{fakeScript(t, "landlock-run", `if [ "$1" = "--probe" ]; then echo "`+report+`"; exit 0; fi`+"\nexit "+strconv.Itoa(LAUNCHER_FAILURE_EXIT)+"\n")}
}

func fakeSeatbeltExec(t *testing.T, status int) string {
	return fakeScript(t, "sandbox-exec", "exit "+strconv.Itoa(status)+"\n")
}

const seatbeltROProfile = `(version 1) (allow default) (deny file-write*) (allow file-write* (literal "/dev/null"))`

var landlockRules = []sandbox.RunnerFailureRule{{
	AllowedExitCodes:   []int{LAUNCHER_FAILURE_EXIT},
	FatalSignatures:    []string{"landlock-run: "},
	InformationalLines: []string{"landlock-run: partial enforcement (older Landlock ABI)"},
}}

func eq(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("\n got: %#v\nwant: %#v", got, want)
	}
}

func code(err error) string { c, _ := dsherror.CodeOf(err); return c }

func confine(t *testing.T, p *LocalSandboxProvider, argv []string, policy sandbox.SandboxPolicy) sandbox.ConfinedArgv {
	t.Helper()
	return must[sandbox.ConfinedArgv](t)(p.Confine(context.Background(), argv, policy))
}

// --- profile dialects

func TestProfileDialects(t *testing.T) {
	base := []string{"--ro-bind", "/", "/", "--dev", "/dev", "--unshare-pid", "--proc", "/proc", "--die-with-parent"}
	eq(t, must[[]string](t)(BwrapProfileArgs(RO)), base)
	eq(t, must[[]string](t)(BwrapProfileArgs(WW)), append(append([]string{}, base...), "--tmpfs", "/tmp", "--bind", "/ws", "/ws"))
	// /dev/null specifically, NOT /dev.
	eq(t, must[[]string](t)(LandlockProfileArgs(RO)), []string{"--ro", "/", "--rw", "/dev/null"})
	eq(t, must[[]string](t)(LandlockProfileArgs(WW)), []string{"--ro", "/", "--rw", "/dev/null", "--rw", "/tmp", "--rw", "/ws"})

	ws := t.TempDir()
	extra := realpath(t, t.TempDir())
	rws := realpath(t, ws)
	policy := sandbox.SandboxPolicy{Mode: "workspace-write", WorkspaceRoot: ws, AdditionalWritableRoots: []string{extra}}
	eq(t, must[[]string](t)(BwrapProfileArgs(policy)), append(append([]string{}, base...), "--tmpfs", "/tmp", "--bind", rws, rws, "--bind", extra, extra))
	eq(t, must[[]string](t)(LandlockProfileArgs(policy)), []string{"--ro", "/", "--rw", "/dev/null", "--rw", "/tmp", "--rw", rws, "--rw", extra})

	ro := sandbox.SandboxPolicy{Mode: "read-only", WorkspaceRoot: "/ws", AdditionalWritableRoots: []string{"/extra"}}
	if strings.Contains(strings.Join(must[[]string](t)(BwrapProfileArgs(ro)), " "), "--bind") {
		t.Fatal("read-only bind")
	}
	eq(t, must[[]string](t)(LandlockProfileArgs(ro)), []string{"--ro", "/", "--rw", "/dev/null"})
	eq(t, must[[]string](t)(SeatbeltProfileArgs(ro)), []string{"-p", seatbeltROProfile})
	eq(t, must[[]string](t)(SeatbeltProfileArgs(RO)), []string{"-p", seatbeltROProfile})

	roots := []string{"/ws"}
	for _, r := range []string{realpath(t, "/tmp"), realpath(t, sandbox.NodeTmpdir())} {
		if r != roots[len(roots)-1] && !contains(roots, r) {
			roots = append(roots, r)
		}
	}
	subs := []string{}
	for _, r := range roots {
		subs = append(subs, `(subpath "`+r+`")`)
	}
	eq(t, must[[]string](t)(SeatbeltProfileArgs(WW)), []string{"-p", seatbeltROProfile + " (allow file-write* " + strings.Join(subs, " ") + ")"})
	if !strings.Contains(must[[]string](t)(SeatbeltProfileArgs(policy))[1], `(subpath "`+extra+`")`) {
		t.Fatal("extra root")
	}
	profile := must[[]string](t)(SeatbeltProfileArgs(sandbox.SandboxPolicy{Mode: "workspace-write", WorkspaceRoot: sandbox.NodeTmpdir()}))[1]
	grant := `(subpath "` + realpath(t, sandbox.NodeTmpdir()) + `")`
	if strings.Count(profile, grant) != 1 {
		t.Fatal(profile)
	}
	// SBPL string quoting.
	eq(t, sbplString(`a"b\c`), `"a\"b\\c"`)
}

func contains(values []string, v string) bool {
	for _, x := range values {
		if x == v {
			return true
		}
	}
	return false
}

// --- runnerCommand config

func TestRunnerCommandSkipsTheChain(t *testing.T) {
	var probes atomic.Int32
	p := mustSetup(t, map[string]any{"runnerCommand": []any{"fake-runner", "--flag"}, "runnerFailureSignatures": []any{"fake-runner: profile rejected"}},
		SandboxInternals{ProbeBwrap: func() bool { probes.Add(1); return false }, ProbeLandlock: func([]string) string { probes.Add(1); return "unusable" }, ProbeSeatbelt: func(string) bool { probes.Add(1); return false }})
	got := confine(t, p, []string{"bash", "-c", "echo hi"}, WW)
	profile := must[[]string](t)(BwrapProfileArgs(WW))
	eq(t, got, sandbox.ConfinedArgv{
		Argv:               append(append([]string{"fake-runner", "--flag"}, profile...), "--", "bash", "-c", "echo hi"),
		Enforcement:        "full",
		DenialSignatures:   []string{"read-only file system", "permission denied"},
		RunnerFailureRules: []sandbox.RunnerFailureRule{{FatalSignatures: []string{"fake-runner: profile rejected"}}},
	})
	if probes.Load() != 0 {
		t.Fatal("probed")
	}
}

func TestEmptyRunnerCommandUsesChain(t *testing.T) {
	var probes atomic.Int32
	p := mustSetup(t, map[string]any{"runnerCommand": []any{}}, SandboxInternals{Platform: "linux", ProbeBwrap: func() bool { probes.Add(1); return false }, ProbeLandlock: func([]string) string { return "unusable" }})
	_, err := p.Confine(context.Background(), []string{"true"}, RO)
	var unavailable *sandbox.SandboxUnavailableError
	if !errors.As(err, &unavailable) || probes.Load() != 1 {
		t.Fatal(err)
	}
}

func TestRunnerCommandValidation(t *testing.T) {
	for _, c := range []struct {
		config map[string]any
		msg    string
	}{
		{map[string]any{"runnerCommand": []any{"fake-runner"}}, "runnerCommand requires at least one runnerFailureSignatures entry"},
		{map[string]any{"runnerFailureSignatures": []any{"profile rejected"}}, "runnerFailureSignatures requires runnerCommand"},
		{map[string]any{"runnerCommand": []any{"fake-runner"}, "runnerFailureSignatures": []any{"  "}}, "runnerFailureSignatures entries must be non-empty single-line strings"},
		{map[string]any{"runnerCommand": []any{"fake-runner"}, "runnerFailureSignatures": []any{"fatal\ncontinued"}}, "runnerFailureSignatures entries must be non-empty single-line strings"},
		{map[string]any{"runnerCommand": []any{"fake-runner"}, "runnerFailureSignatures": []any{"fatal\rcontinued"}}, "runnerFailureSignatures entries must be non-empty single-line strings"},
		{map[string]any{"probeTimeoutMs": 0}, "probeTimeoutMs must be a positive finite number"},
	} {
		_, err := setup(t, c.config, SandboxInternals{})
		if err == nil || !strings.Contains(err.Error(), c.msg) {
			t.Fatal(c.msg, err)
		}
	}
}

// --- the platform chains

func TestLinuxPrefersBwrap(t *testing.T) {
	var landlockCalls atomic.Int32
	p := mustSetup(t, nil, SandboxInternals{Platform: "linux", ProbeBwrap: func() bool { return true }, ProbeLandlock: func([]string) string { landlockCalls.Add(1); return "full" }})
	eq(t, confine(t, p, []string{"true"}, RO), sandbox.ConfinedArgv{
		Argv:               append(append([]string{"bwrap"}, must[[]string](t)(BwrapProfileArgs(RO))...), "--", "true"),
		Enforcement:        "full",
		DenialSignatures:   []string{"read-only file system"},
		RunnerFailureRules: []sandbox.RunnerFailureRule{{FatalSignatures: []string{"bwrap: "}}},
	})
	if landlockCalls.Load() != 0 {
		t.Fatal("landlock probed")
	}
}

func TestLinuxFallsBackToLandlock(t *testing.T) {
	launcher := fakeLauncher(t, "")
	var seen []string
	p := mustSetup(t, nil, SandboxInternals{Platform: "linux", ProbeBwrap: func() bool { return false }, ProbeLandlock: func(l []string) string { seen = l; return "full" }, LandlockLauncher: launcher})
	eq(t, confine(t, p, []string{"bash", "-c", "echo hi"}, WW), sandbox.ConfinedArgv{
		Argv:               append(append(append([]string{}, launcher...), must[[]string](t)(LandlockProfileArgs(WW))...), "--", "bash", "-c", "echo hi"),
		Enforcement:        "full",
		DenialSignatures:   []string{"permission denied"},
		RunnerFailureRules: landlockRules,
	})
	eq(t, seen, launcher)
}

func TestDarwinSoleCandidateUnprobed(t *testing.T) {
	var probes atomic.Int32
	p := mustSetup(t, nil, SandboxInternals{Platform: "darwin", ProbeSeatbelt: func(string) bool { probes.Add(1); return true }})
	eq(t, confine(t, p, []string{"bash", "-c", "echo hi"}, RO), sandbox.ConfinedArgv{
		Argv:               append(append([]string{"sandbox-exec"}, must[[]string](t)(SeatbeltProfileArgs(RO))...), "--", "bash", "-c", "echo hi"),
		Enforcement:        "full",
		DenialSignatures:   []string{"operation not permitted"},
		RunnerFailureRules: []sandbox.RunnerFailureRule{{FatalSignatures: []string{"sandbox-exec: "}}},
	})
	if probes.Load() != 0 {
		t.Fatal("probed")
	}
}

func TestNoChainFailsClosed(t *testing.T) {
	var probes atomic.Int32
	p := mustSetup(t, nil, SandboxInternals{Platform: "freebsd", ProbeBwrap: func() bool { probes.Add(1); return true }})
	_, err := p.Confine(context.Background(), []string{"true"}, RO)
	var unavailable *sandbox.SandboxUnavailableError
	if !errors.As(err, &unavailable) || unavailable.Name != "SandboxUnavailableError" || code(err) != sandbox.SANDBOX_UNAVAILABLE || probes.Load() != 0 {
		t.Fatal(err)
	}
}

func TestVerdictCached(t *testing.T) {
	var calls atomic.Int32
	p := mustSetup(t, nil, SandboxInternals{Platform: "linux", ProbeBwrap: func() bool { calls.Add(1); return true }})
	confine(t, p, []string{"true"}, RO)
	confine(t, p, []string{"true"}, WW)
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
	var b, l atomic.Int32
	q := mustSetup(t, nil, SandboxInternals{Platform: "linux", ProbeBwrap: func() bool { b.Add(1); return false }, ProbeLandlock: func([]string) string { l.Add(1); return "unusable" }})
	for range 2 {
		if _, err := q.Confine(context.Background(), []string{"true"}, RO); code(err) != sandbox.SANDBOX_UNAVAILABLE {
			t.Fatal(err)
		}
	}
	if b.Load() != 1 || l.Load() != 1 {
		t.Fatal(b.Load(), l.Load())
	}
}

func TestGrownChainProbesSeatbelt(t *testing.T) {
	exec := fakeSeatbeltExec(t, 0)
	var calls atomic.Int32
	p := mustSetup(t, nil, SandboxInternals{Chain: []string{"bwrap", "seatbelt"}, ProbeBwrap: func() bool { calls.Add(1); return false }, SeatbeltExec: exec})
	got := confine(t, p, []string{"true"}, RO)
	eq(t, got, sandbox.ConfinedArgv{
		Argv:               append(append([]string{exec}, must[[]string](t)(SeatbeltProfileArgs(RO))...), "--", "true"),
		Enforcement:        "full",
		DenialSignatures:   []string{"operation not permitted"},
		RunnerFailureRules: []sandbox.RunnerFailureRule{{FatalSignatures: []string{"sandbox-exec: "}}},
	})
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
	q := mustSetup(t, nil, SandboxInternals{Chain: []string{"bwrap", "seatbelt"}, ProbeBwrap: func() bool { return false }, SeatbeltExec: fakeSeatbeltExec(t, 1)})
	if _, err := q.Confine(context.Background(), []string{"true"}, RO); code(err) != sandbox.SANDBOX_UNAVAILABLE {
		t.Fatal(err)
	}
}

func TestRogueRunnerTags(t *testing.T) {
	p := mustSetup(t, nil, SandboxInternals{Chain: []string{"chroot", "bwrap"}})
	if _, err := p.Confine(context.Background(), []string{"true"}, RO); err == nil || !strings.Contains(err.Error(), "unreachable variant") {
		t.Fatal(err)
	}
	q := mustSetup(t, nil, SandboxInternals{})
	q.selected = &selectedRunner{runner: "chroot", enforcement: "full"}
	if _, err := q.Confine(context.Background(), []string{"true"}, RO); err == nil || !strings.Contains(err.Error(), "unreachable variant") {
		t.Fatal(err)
	}
}

func TestRealDefaultProbes(t *testing.T) {
	for _, internals := range []SandboxInternals{{Platform: "linux"}, {}} {
		p := mustSetup(t, nil, internals)
		_, err := p.Confine(context.Background(), []string{"true"}, RO)
		var unavailable *sandbox.SandboxUnavailableError
		if err != nil && !errors.As(err, &unavailable) {
			t.Fatal(err)
		}
	}
}

func TestPreAbortedConfine(t *testing.T) {
	p := mustSetup(t, nil, SandboxInternals{Platform: "linux", ProbeBwrap: func() bool { return true }})
	ctx, cancel := context.WithCancelCause(context.Background())
	reason := errors.New("stopped")
	cancel(reason)
	if _, err := p.Confine(ctx, []string{"true"}, RO); err != reason {
		t.Fatal(err)
	}
}

// --- the default landlock probe (launcher CLI contract)

func TestDefaultLandlockProbe(t *testing.T) {
	p := mustSetup(t, nil, SandboxInternals{Platform: "linux", ProbeBwrap: func() bool { return false }, LandlockLauncher: fakeLauncher(t, "")})
	eq(t, confine(t, p, []string{"true"}, RO).Enforcement, "full")
	q := mustSetup(t, nil, SandboxInternals{Platform: "linux", ProbeBwrap: func() bool { return false }, LandlockLauncher: fakeLauncher(t, "landlock: partially enforced (older ABI)")})
	eq(t, confine(t, q, []string{"true"}, RO).Enforcement, "partial")
	failing := []string{fakeScript(t, "landlock-run", "exit 125\n")}
	r := mustSetup(t, nil, SandboxInternals{Platform: "linux", ProbeBwrap: func() bool { return false }, LandlockLauncher: failing})
	if _, err := r.Confine(context.Background(), []string{"true"}, RO); code(err) != sandbox.SANDBOX_UNAVAILABLE {
		t.Fatal(err)
	}
}

func TestProbeTimeoutBoundsTheProbe(t *testing.T) {
	slow := []string{fakeScript(t, "landlock-run", "sleep 1\necho \"landlock: fully enforced\"\nexit 0\n")}
	patient := mustSetup(t, map[string]any{"probeTimeoutMs": 15_000}, SandboxInternals{Platform: "linux", ProbeBwrap: func() bool { return false }, LandlockLauncher: slow})
	eq(t, confine(t, patient, []string{"true"}, RO).Enforcement, "full")
	impatient := mustSetup(t, map[string]any{"probeTimeoutMs": 250}, SandboxInternals{Platform: "linux", ProbeBwrap: func() bool { return false }, LandlockLauncher: slow})
	if _, err := impatient.Confine(context.Background(), []string{"true"}, RO); code(err) != sandbox.SANDBOX_UNAVAILABLE {
		t.Fatal(err)
	}
}

// --- the windows-acl rung (runner invocation contract)

func TestWindowsAclIgnoresExtraRoots(t *testing.T) {
	for _, policy := range []sandbox.SandboxPolicy{RO, WW} {
		p := mustSetup(t, nil, SandboxInternals{Chain: []string{"windows-acl"}, ProbeWindowsAcl: func() bool { return true }, WindowsAclRunnerArgs: []string{"node", "windows-acl-runner.js"}})
		extra := realpath(t, t.TempDir())
		file := filepath.Join(extra, "file.txt")
		os.WriteFile(file, []byte("file"), 0o644)
		original := confine(t, p, []string{"true"}, policy)
		withExtra := policy
		withExtra.AdditionalWritableRoots = []string{extra, filepath.Join(extra, "missing"), file}
		eq(t, confine(t, p, []string{"true"}, withExtra), original)
		eq(t, original.Argv[len(original.Argv)-4:], []string{"--mode", policy.Mode, "--", "true"})
	}
}

func TestWindowsAclProbedRung(t *testing.T) {
	var calls atomic.Int32
	p := mustSetup(t, nil, SandboxInternals{Chain: []string{"windows-acl", "bwrap"}, ProbeWindowsAcl: func() bool { calls.Add(1); return true }, ProbeBwrap: func() bool { return false }, WindowsAclRunnerArgs: []string{"node", "windows-acl-runner.js"}})
	got := confine(t, p, []string{"true"}, RO)
	eq(t, got.Argv[len(got.Argv)-4:], []string{"--mode", "read-only", "--", "true"})
	eq(t, got.Enforcement, "partial")
	eq(t, got.DenialSignatures, []string{"access is denied", "access to the path", "permission denied", "operation not permitted"})
	eq(t, got.RunnerFailureRules, []sandbox.RunnerFailureRule{{AllowedExitCodes: []int{127}, FatalSignatures: []string{"windows-acl-run: "}}})
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
	q := mustSetup(t, nil, SandboxInternals{Chain: []string{"windows-acl", "bwrap"}, ProbeWindowsAcl: func() bool { return false }, ProbeBwrap: func() bool { return true }})
	eq(t, confine(t, q, []string{"true"}, RO).Argv[0], "bwrap")
	// The REAL default probe against the resolved runner: off win32 the runner
	// cannot init, so the walk falls through to bwrap.
	r := mustSetup(t, nil, SandboxInternals{Chain: []string{"windows-acl", "bwrap"}, ProbeBwrap: func() bool { return true }})
	if runtime.GOOS != "windows" {
		eq(t, confine(t, r, []string{"true"}, RO).Argv[0], "bwrap")
	}
	// An empty runner invocation probes unusable.
	s := mustSetup(t, nil, SandboxInternals{Chain: []string{"windows-acl", "bwrap"}, ProbeBwrap: func() bool { return true }, WindowsAclRunnerArgs: []string{}})
	eq(t, confine(t, s, []string{"true"}, RO).Argv[0], "bwrap")
	// The product invocation is this executable plus the reserved subcommand.
	u := mustSetup(t, nil, SandboxInternals{Chain: []string{"windows-acl"}})
	got = confine(t, u, []string{"true"}, RO)
	exe, _ := os.Executable()
	eq(t, got.Argv[:2], []string{exe, WindowsAclRunnerSubcommand})
}

func TestWindowsAclRunnerSubcommandReportsRunnerFailure(t *testing.T) {
	// DSH local.spec: the source runner exits 127 with its own diagnostic for
	// a missing --workspace, independently of cwd.
	var stderr strings.Builder
	code, handled := HiddenCommand([]string{WindowsAclRunnerSubcommand}, nil, &stderr)
	if !handled || code != 127 || stderr.String() != "windows-acl-run: missing --workspace\n" {
		t.Fatal(handled, code, stderr.String())
	}
}

func TestWindowsAclSessionGrantFailsClosedOffWindows(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("exercises the non-Windows preparation failure")
	}
	p := mustSetup(t, nil, SandboxInternals{Chain: []string{"windows-acl"}, WindowsAclRunnerArgs: []string{"runner"}})
	ws := t.TempDir()
	_, err := p.Confine(context.Background(), []string{"true"}, sandbox.SandboxPolicy{Mode: "workspace-write", WorkspaceRoot: ws, SessionID: "s1"})
	var prep *sandbox.SandboxPreparationError
	if !errors.As(err, &prep) || prep.Code != "SANDBOX_PREPARATION_FAILED" || !strings.Contains(err.Error(), "sandbox-local: windows-acl workspace grant failed: ") || !strings.Contains(err.Error(), "The command did not run;") {
		t.Fatal(err)
	}
	// A temp root inside the workspace is refused before any ACL change.
	t.Setenv("TMPDIR", filepath.Join(ws, "tmp"))
	os.Mkdir(filepath.Join(ws, "tmp"), 0o755)
	_, err = p.Confine(context.Background(), []string{"true"}, sandbox.SandboxPolicy{Mode: "workspace-write", WorkspaceRoot: ws, SessionID: "s1"})
	if code(err) != "SANDBOX_INVALID_TEMP_ROOT" || !strings.Contains(err.Error(), "windows-acl temp root must be outside the workspace") {
		t.Fatal(err)
	}
}
