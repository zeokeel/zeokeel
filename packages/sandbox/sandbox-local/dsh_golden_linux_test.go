//go:build linux

// Replays the DSH-recorded matrix in testdata/dsh-golden.json
// (tools/dshgolden/sandbox-local.mjs, run against the PUBLISHED
// @deepseek-ai/dsh-sandbox-local provider and the prebuilt `landlock-run`
// binary) through this port and requires identical observable outcomes:
// launcher exit codes / report lines / fatal diagnostics, and per rung the
// wrap facts plus the confined command's status, output, and world effects.

package sandboxlocal

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
)

type goldenFile struct {
	Launcher []struct {
		Args   []string `json:"args"`
		Status int      `json:"status"`
		Stdout string   `json:"stdout"`
		Stderr string   `json:"stderr"`
	} `json:"launcher"`
	Rungs map[string][]goldenRun `json:"rungs"`
}

type goldenRun struct {
	Name               string                      `json:"name"`
	Argv               []string                    `json:"argv"`
	Enforcement        string                      `json:"enforcement"`
	DenialSignatures   []string                    `json:"denialSignatures"`
	RunnerFailureRules []sandbox.RunnerFailureRule `json:"runnerFailureRules"`
	Status             *int                        `json:"status"`
	Stdout             string                      `json:"stdout"`
	Stderr             string                      `json:"stderr"`
	Exists             *bool                       `json:"exists,omitempty"`
	SameAsHost         *bool                       `json:"sameAsHost,omitempty"`
}

type goldenScenario struct {
	name, mode, command, check, compare string
	extra                               bool
	argv                                []string
	env                                 []string
}

// goldenScenarios mirrors the `scenarios` list of tools/dshgolden/sandbox-local.mjs.
var goldenScenarios = []goldenScenario{
	{name: "ro-write-denied", mode: "read-only", command: "echo hi > {ws}/denied.txt", check: "{ws}/denied.txt"},
	{name: "ro-read-ok", mode: "read-only", command: "ls / > /dev/null && cat /etc/passwd > /dev/null && echo dev-ok"},
	{name: "ro-devshm-denied", mode: "read-only", command: "echo hi > /dev/shm/dsh-golden-{tag}", check: "/dev/shm/dsh-golden-{tag}"},
	{name: "ro-tmp-denied", mode: "read-only", command: "echo hi > /tmp/dsh-golden-ro-{tag}", check: "/tmp/dsh-golden-ro-{tag}"},
	{name: "ww-write-inside", mode: "workspace-write", command: "printf ok > {ws}/allowed.txt && cat {ws}/allowed.txt", check: "{ws}/allowed.txt"},
	{name: "ww-mkdir-rm-inside", mode: "workspace-write", command: "mkdir {ws}/d && touch {ws}/d/f && rm -r {ws}/d && echo cleaned"},
	{name: "ww-write-outside", mode: "workspace-write", command: "echo hi > {out}/denied.txt", check: "{out}/denied.txt"},
	{name: "ww-extra-allowed", mode: "workspace-write", extra: true, command: "printf allowed > {extra}/allowed.txt", check: "{extra}/allowed.txt"},
	{name: "ro-extra-denied", mode: "read-only", extra: true, command: "printf denied > {extra}/read-only.txt", check: "{extra}/read-only.txt"},
	{name: "ww-tmp", mode: "workspace-write", command: "printf tmp-ok > /tmp/dsh-golden-{tag} && cat /tmp/dsh-golden-{tag}", check: "/tmp/dsh-golden-{tag}"},
	{name: "exit-code", mode: "read-only", command: "echo out; echo err >&2; exit 7"},
	{name: "env-passthrough", mode: "read-only", command: `printf %s "$DSH_GOLDEN_MARK:$GOLDEN_SECRET_TOKEN"`, env: []string{"DSH_GOLDEN_MARK=mark", "GOLDEN_SECRET_TOKEN=tok"}},
	{name: "net-namespace", mode: "read-only", command: "readlink /proc/self/ns/net", compare: "net"},
	{name: "pid-namespace", mode: "read-only", command: "readlink /proc/self/ns/pid", compare: "pid"},
	{name: "missing-command", mode: "read-only", argv: []string{"nonexistent-dsh-golden-cmd"}},
}

func loadGolden(t *testing.T) goldenFile {
	t.Helper()
	data, err := os.ReadFile("testdata/dsh-golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var golden goldenFile
	if err := json.Unmarshal(data, &golden); err != nil {
		t.Fatal(err)
	}
	return golden
}

func TestDshGoldenLauncherCli(t *testing.T) {
	golden := loadGolden(t)
	launcher := LauncherPath()
	for _, c := range golden.Launcher {
		needsLandlock := len(c.Args) > 0 && (c.Args[0] == "--probe" && len(c.Args) == 1 || strings.Contains(strings.Join(c.Args, " "), " -- ") || c.Args[0] == "--")
		if needsLandlock && Probe(launcher, 5_000) == "unusable" {
			t.Logf("skip %q: kernel does not enforce Landlock", c.Args)
			continue
		}
		cmd := exec.Command(launcher[0], append(launcher[1:], c.Args...)...)
		cmd.Env = cEnv()
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		status := 0
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			status = exitErr.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		if status != c.Status || stdout.String() != c.Stdout || stderr.String() != c.Stderr {
			t.Errorf("%q: got (%d,%q,%q) want (%d,%q,%q)", c.Args, status, stdout.String(), stderr.String(), c.Status, c.Stdout, c.Stderr)
		}
	}
}

func TestDshGoldenRungs(t *testing.T) {
	golden := loadGolden(t)
	for _, rung := range []string{"bwrap", "landlock"} {
		t.Run(rung, func(t *testing.T) {
			var p *LocalSandboxProvider
			if rung == "bwrap" {
				p = bwrapProvider(t)
			} else {
				p = landlockProvider(t)
			}
			want := map[string]goldenRun{}
			for _, run := range golden.Rungs[rung] {
				want[run.Name] = run
			}
			for i, s := range goldenScenarios {
				expected, ok := want[s.name]
				if !ok {
					t.Fatalf("golden lacks %s", s.name)
				}
				base := homeDir(t)
				mk := func(prefix string) string {
					dir, err := os.MkdirTemp(base, prefix)
					if err != nil {
						t.Fatal(err)
					}
					return realpath(t, dir)
				}
				ws, outside, extra := mk("ws-"), mk("out-"), mk("extra-")
				tag := "go-" + strconv.Itoa(os.Getpid()) + "-" + strconv.Itoa(i)
				fill := strings.NewReplacer("{ws}", ws, "{out}", outside, "{extra}", extra, "{tag}", tag).Replace
				unfill := strings.NewReplacer(ws, "{ws}", outside, "{out}", extra, "{extra}", tag, "{tag}").Replace
				policy := sandbox.SandboxPolicy{Mode: s.mode, WorkspaceRoot: ws}
				if s.extra {
					policy.AdditionalWritableRoots = []string{extra}
				}
				argv := s.argv
				if argv == nil {
					argv = []string{"bash", "-c", fill(s.command)}
				}
				r, err := runArgv(t, p, argv, policy, s.env...)
				if err != nil {
					t.Fatal(s.name, err)
				}
				got := goldenRun{
					Name: s.name, Enforcement: r.confined.Enforcement, DenialSignatures: r.confined.DenialSignatures,
					RunnerFailureRules: r.confined.RunnerFailureRules, Status: &r.status,
					Stdout: unfill(r.stdout), Stderr: unfill(r.stderr),
				}
				// The launcher prefix is one path in DSH and `<exe> __dsh-landlock-run` here.
				confinedArgv := r.confined.Argv
				if rung == "landlock" {
					confinedArgv = append([]string{"{launcher}"}, confinedArgv[len(LauncherPath()):]...)
				}
				for _, arg := range confinedArgv {
					got.Argv = append(got.Argv, unfill(arg))
				}
				if s.check != "" {
					e := exists(fill(s.check))
					got.Exists = &e
					if strings.HasPrefix(s.check, "/tmp/") || strings.HasPrefix(s.check, "/dev/shm/") {
						os.Remove(fill(s.check))
					}
				}
				if s.compare != "" {
					host, _ := os.Readlink("/proc/self/ns/" + s.compare)
					same := strings.TrimSpace(r.stdout) == host
					got.SameAsHost = &same
				}
				// `bash: line 1:` diagnostics carry the bash binary's own wording; both sides ran the same bash.
				if !reflect.DeepEqual(normalize(got), normalize(expected)) {
					t.Errorf("%s:\n got: %+v\nwant: %+v", s.name, describe(got), describe(expected))
				}
			}
		})
	}
}

func normalize(run goldenRun) goldenRun {
	if run.SameAsHost != nil {
		// Namespace inode numbers differ per run; sameAsHost carries the fact.
		run.Stdout = ""
	}
	if run.RunnerFailureRules == nil {
		run.RunnerFailureRules = []sandbox.RunnerFailureRule{}
	}
	return run
}

func describe(run goldenRun) string {
	data, _ := json.Marshal(run)
	return string(data)
}
