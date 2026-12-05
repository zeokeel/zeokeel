// Ports packages/subprocess/subprocess-local/tests/shell-activity-files.spec.ts:
// the private activity-record lifecycle and the zsh/bash startup integration
// that prepareShellActivity writes.

package subprocesslocal

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

func TestShellActivityAcceptsOnlyFreshCompleteRecordsFromTheOriginalShell(t *testing.T) {
	directory := t.TempDir()
	activity := &ShellActivity{directory: directory, state: "unknown"}
	statePath := filepath.Join(directory, "state")

	if got := activity.Inspect(123); got.State != "unknown" {
		t.Fatalf("%+v", got)
	}
	if err := os.WriteFile(statePath, []byte("123:1:idle\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	idle := activity.Inspect(123)
	if idle.State != "idle" {
		t.Fatalf("%+v", idle)
	}
	if again := activity.Inspect(123); again != idle {
		t.Fatalf("%+v vs %+v", again, idle)
	}
	activity.Invalidate()
	if invalidated := activity.Inspect(123); invalidated.State != "unknown" || invalidated.Revision != idle.Revision+1 {
		t.Fatalf("%+v", invalidated)
	}
	if err := os.WriteFile(statePath, []byte("123:2:busy"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := activity.Inspect(123); got.State != "busy" {
		t.Fatalf("%+v", got)
	}
	if err := os.WriteFile(statePath, []byte("999:2:idle\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := activity.Inspect(123); got.State != "unknown" {
		t.Fatalf("a foreign shell wrote the record: %+v", got)
	}
	if err := os.WriteFile(statePath, []byte("123:3:id"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := activity.Inspect(123); got.State != "unknown" {
		t.Fatalf("an incomplete record was accepted: %+v", got)
	}
	activity.Dispose()
	if got := activity.Inspect(123); got.State != "unknown" {
		t.Fatalf("disposed activity kept evidence: %+v", got)
	}
}

func shellActivitySpec() subprocess.TerminalSpawnSpec {
	return subprocess.TerminalSpawnSpec{
		Argv:          []string{"/bin/zsh", "-i"},
		Cwd:           "/",
		Rows:          24,
		Cols:          80,
		TerminalType:  "xterm-256color",
		GraceMs:       100,
		ShellActivity: true,
	}
}

func TestPrepareShellActivityLeavesUnsupportedLaunchesUntouched(t *testing.T) {
	cases := []struct {
		name     string
		spec     subprocess.TerminalSpawnSpec
		platform string
	}{
		{"fish", subprocess.TerminalSpawnSpec{Argv: []string{"/bin/fish", "-i"}, ShellActivity: true}, "darwin"},
		{"login only", subprocess.TerminalSpawnSpec{Argv: []string{"/bin/zsh", "-l"}, ShellActivity: true}, "darwin"},
		{"extra argument", subprocess.TerminalSpawnSpec{Argv: []string{"/bin/zsh", "-l", "-i"}, ShellActivity: true}, "darwin"},
		{"opt out", subprocess.TerminalSpawnSpec{Argv: []string{"/bin/zsh", "-i"}}, "darwin"},
		{"windows", shellActivitySpec(), "win32"},
	}
	for _, c := range cases {
		if activity, err := PrepareShellActivity(c.spec, map[string]string{}, c.platform); err != nil || activity != nil {
			t.Fatalf("%s: %v %v", c.name, activity, err)
		}
	}
}

func TestPrepareShellActivitySupportsAnUnsetZDOTDIRAndDisposesItsFiles(t *testing.T) {
	activity, err := PrepareShellActivity(shellActivitySpec(), map[string]string{}, "darwin")
	if err != nil {
		t.Fatal(err)
	}
	directory := activity.Env()["ZDOTDIR"]
	if directory == "" {
		t.Fatal("no private ZDOTDIR")
	}
	if info, err := os.Stat(directory); err != nil || !info.IsDir() {
		t.Fatalf("%v", err)
	}
	content, err := os.ReadFile(filepath.Join(directory, ".zshenv"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Split(string(content), "\n")[0]; got != "unset ZDOTDIR" {
		t.Fatalf("%q", got)
	}
	activity.Dispose()
	if _, err := os.Stat(directory); !os.IsNotExist(err) {
		t.Fatalf("private files survived disposal: %v", err)
	}
}

func TestPrepareShellActivityRestoresAQuotedOriginalZDOTDIR(t *testing.T) {
	env := map[string]string{"ZDOTDIR": "/shell config/user's $settings", "OTHER": "preserved"}
	activity, err := PrepareShellActivity(shellActivitySpec(), env, "linux")
	if err != nil {
		t.Fatal(err)
	}
	defer activity.Dispose()
	next := activity.Env()
	directory := next["ZDOTDIR"]
	if directory == "" || directory == env["ZDOTDIR"] || next["OTHER"] != "preserved" {
		t.Fatalf("%#v", next)
	}
	if _, ok := env["ZDOTDIR"]; !ok || env["ZDOTDIR"] != "/shell config/user's $settings" {
		t.Fatal("the caller's environment was mutated")
	}
	if argv := activity.Argv(); len(argv) != 2 || argv[0] != "/bin/zsh" || argv[1] != "-i" {
		t.Fatalf("%v", argv)
	}
	content, err := os.ReadFile(filepath.Join(directory, ".zshenv"))
	if err != nil {
		t.Fatal(err)
	}
	first := strings.Split(string(content), "\n")[0]
	if first != `ZDOTDIR='/shell config/user'\''s $settings'` {
		t.Fatalf("%q", first)
	}
	activity.Dispose()
	if _, err := os.Stat(directory); !os.IsNotExist(err) {
		t.Fatalf("private files survived disposal: %v", err)
	}
}

func TestPrepareShellActivityRewritesBashLaunchThroughAPrivateRcfile(t *testing.T) {
	spec := shellActivitySpec()
	spec.Argv = []string{"/bin/bash", "-i"}
	activity, err := PrepareShellActivity(spec, map[string]string{}, "linux")
	if err != nil {
		t.Fatal(err)
	}
	defer activity.Dispose()
	argv := activity.Argv()
	if len(argv) != 4 || argv[0] != "/bin/bash" || argv[1] != "--rcfile" || argv[3] != "-i" {
		t.Fatalf("%v", argv)
	}
	content, err := os.ReadFile(argv[2])
	if err != nil {
		t.Fatal(err)
	}
	text := string(content)
	for _, fragment := range []string{
		"builtin source ~/.bashrc",
		"PROMPT_COMMAND+=(__dsh_shell_idle)",
		"__dsh_shell_idle() {",
	} {
		if !strings.Contains(text, fragment) {
			t.Fatalf("missing %q", fragment)
		}
	}
	if info, err := os.Stat(argv[2]); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", info, err)
	}
}

func TestPrepareShellActivityPropagatesAnUnusableTemporaryDirectory(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "absent", "tmp")
	t.Setenv("TMPDIR", missing)
	activity, err := PrepareShellActivity(shellActivitySpec(), map[string]string{}, "darwin")
	if err == nil || activity != nil {
		t.Fatalf("%v %v", activity, err)
	}
}

// TestPrepareShellActivityRemovesItsPrivateDirectoryWhenAStartupFileFails ports
// the `shell-activity-files.spec.ts` case that injects a `writeFileSync`
// failure: the allocated directory must not survive a half-written integration,
// so no `dsh-shell-*` leftover accumulates in the temporary root.
func TestPrepareShellActivityRemovesItsPrivateDirectoryWhenAStartupFileFails(t *testing.T) {
	for _, shell := range []string{"bash", "zsh"} {
		t.Run(shell, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("TMPDIR", root)
			original := writeStartupFile
			writeStartupFile = func(string, string) error { return errors.New("no space left on device") }
			t.Cleanup(func() { writeStartupFile = original })

			spec := shellActivitySpec()
			spec.Argv = []string{filepath.Join(t.TempDir(), shell), "-i"}
			activity, err := PrepareShellActivity(spec, map[string]string{}, "linux")
			if err == nil || activity != nil {
				t.Fatalf("%v %v", activity, err)
			}
			if !strings.Contains(err.Error(), "no space left on device") {
				t.Fatalf("err = %v", err)
			}
			entries, err := os.ReadDir(root)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Fatalf("leftovers: %v", entries)
			}
		})
	}
}
