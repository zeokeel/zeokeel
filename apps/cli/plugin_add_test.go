// Tests for `zeokeel plugin add` (this build's narrowed form of DSH's
// package-installing subcommand, apps/cli/PARITY.md deviation 9): it accepts
// exactly a compiled-in row name and declares that row in the profile — the
// create action the profile-missing diagnostic names — and still refuses
// npm-style package specs with D6's unsupported diagnostic.

package cli

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pluginmanager "github.com/zeokeel/zeokeel/packages/boot/plugin-manager"
)

func TestPluginAddCreatesTheProfileTheDiagnosticNames(t *testing.T) {
	home := withHome(t)
	// The diagnostic that sends users here: the profile does not exist.
	code, _, stderr := runCLI(t, "plugin", "--profile", "custom", "list")
	if code != 1 || !strings.Contains(stderr, `does not exist; create it with 'dsh plugin --profile custom add <package>'`) {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	// The hinted command creates the profile and declares the row.
	code, stdout, stderr := runCLI(t, "plugin", "--profile", "custom", "add", "@deepseek-ai/dsh-schedule")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if !strings.Contains(stdout, "added @deepseek-ai/dsh-schedule as schedule (profile custom)") {
		t.Fatalf("stdout: %q", stdout)
	}
	manifest, err := os.ReadFile(filepath.Join(home, "profiles", "custom", "package.json"))
	if err != nil {
		t.Fatalf("the profile manifest was not created: %v", err)
	}
	if !strings.Contains(string(manifest), `"bundles"`) {
		t.Fatalf("the profile manifest holds no bundles: %s", manifest)
	}
	patch := profilePatch(t, home, "custom")
	if !strings.Contains(patch, "insert:") || !strings.Contains(patch, "@deepseek-ai/dsh-schedule") {
		t.Fatalf("the profile patch does not declare the row:\n%s", patch)
	}
	// The declared row composes and is enabled.
	row, ok := findComposedRow(t, home, "custom", "schedule")
	if !ok || rowState(row) != "enabled" || row.Name != "@deepseek-ai/dsh-schedule" {
		t.Fatalf("composed row: %+v (present %v)", row, ok)
	}
	// Adding it again is a no-op, not a duplicate row.
	code, stdout, stderr = runCLI(t, "plugin", "--profile", "custom", "add", "@deepseek-ai/dsh-schedule")
	if code != 0 || !strings.Contains(stdout, "is already enabled") {
		t.Fatalf("exit %d stdout %q stderr %q", code, stdout, stderr)
	}
	if strings.Count(profilePatch(t, home, "custom"), "@deepseek-ai/dsh-schedule") != 1 {
		t.Fatalf("the row was declared twice:\n%s", profilePatch(t, home, "custom"))
	}
}

func TestPluginAddEnablesARowTheProfileDisables(t *testing.T) {
	home := withHome(t)
	if code, _, stderr := runCLI(t, "plugin", "--profile", "web", "disable", "session-title"); code != 0 {
		t.Fatalf("disable: %s", stderr)
	}
	code, stdout, stderr := runCLI(t, "plugin", "--profile", "web", "add", "@deepseek-ai/dsh-session-title")
	if code != 0 || !strings.Contains(stdout, "enabled session-title (profile web)") {
		t.Fatalf("exit %d stdout %q stderr %q", code, stdout, stderr)
	}
	row, ok := findComposedRow(t, home, "web", "session-title")
	if !ok || rowState(row) != "enabled" {
		t.Fatalf("row state: %+v (present %v)", row, ok)
	}
}

func TestPluginAddRefusesPackageSpecs(t *testing.T) {
	home := withHome(t)
	// A profile has to exist before its patch file can be inspected.
	if code, _, stderr := runCLI(t, "plugin", "--profile", "web", "list"); code != 0 {
		t.Fatalf("list: %s", stderr)
	}
	for _, spec := range []string{
		"@scope/package@1.2.3", "@scope/package@^1", "left-pad", "./local-plugin",
		"/abs/plugin", "file:../plugin", "git+https://example.invalid/plugin.git",
		"https://example.invalid/plugin.tgz", "@deepseek-ai/dsh-no-such-row",
		"a b",
	} {
		code, stdout, stderr := runCLI(t, "plugin", "--profile", "web", "add", spec)
		if code != 1 || stdout != "" {
			t.Fatalf("%s: exit %d stdout %q", spec, code, stdout)
		}
		if !strings.Contains(stderr, pluginmanager.UnsupportedText) {
			t.Fatalf("%s: stderr %q", spec, stderr)
		}
	}
	// Nothing was written into the profile.
	if patch := profilePatch(t, home, "web"); strings.Contains(patch, "insert:") {
		t.Fatalf("a refused spec changed the profile patch:\n%s", patch)
	}
}

func TestPluginAddNeedsExactlyOneArgument(t *testing.T) {
	withHome(t)
	for _, args := range [][]string{
		{"plugin", "--profile", "web", "add"},
		{"plugin", "--profile", "web", "add", "a", "b"},
	} {
		code, stdout, stderr := runCLI(t, args...)
		if code != 1 || stdout != "" || !strings.Contains(stderr, "Usage: zeokeel plugin --profile <name> <command>") {
			t.Fatalf("%v: exit %d stdout %q stderr %q", args, code, stdout, stderr)
		}
	}
	_ = io.Discard
}
