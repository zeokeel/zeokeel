// Tests for `zeokeel plugin` (this build's replacement for DSH's pnpm
// forwarder, HANDOFF §7 D6): list the composed rows, enable/disable one through
// the profile patch layer, read and write a config override, and refuse every
// package-manager command with the unsupported diagnostic.

package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	pluginmanager "github.com/zeokeel/zeokeel/packages/boot/plugin-manager"
	"github.com/zeokeel/zeokeel/third_party/include"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// pluginHome is a temporary Harness home for plugin commands.
func pluginHome(t *testing.T) string { return withHome(t) }

// profilePatch reads the profile's own patch layer.
func profilePatch(t *testing.T, home, profile string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(home, "profiles", profile, appboot.ProfilePatchFilename))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// findComposedRow returns one row of a profile's composition.
func findComposedRow(t *testing.T, home, profile, id string) (rowInfo, bool) {
	t.Helper()
	loaded, err := appboot.LoadProfile(Name, profile, home, appboot.ProfileOptions{})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := pluginRows(loaded)
	if err != nil {
		t.Fatal(err)
	}
	return findRow(rows, id)
}

func TestPluginListPrintsEveryRowWithItsEnablement(t *testing.T) {
	pluginHome(t)
	code, stdout, stderr := runCLI(t, "plugin", "--profile", "web", "list")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	lines := strings.Split(strings.TrimRight(stdout, "\n"), "\n")
	if len(lines) < 20 {
		t.Fatalf("only %d rows:\n%s", len(lines), stdout)
	}
	// Every line is `<state>\t<id>\t<module>`; the plugin manager is a row the
	// base bundle disables by default.
	var sawDisabledManager, sawEnabledRow bool
	for _, line := range lines {
		fields := strings.Split(line, "\t")
		if len(fields) != 3 {
			t.Fatalf("malformed row line %q", line)
		}
		switch fields[1] {
		case "tool-plugin-manager":
			sawDisabledManager = fields[0] == "disabled"
		case "session":
			sawEnabledRow = fields[0] == "enabled"
		}
	}
	if !sawDisabledManager {
		t.Fatalf("the disabled plugin-manager row is not reported:\n%s", stdout)
	}
	if !sawEnabledRow {
		t.Fatalf("no enabled row in the listing:\n%s", stdout)
	}
	if !strings.Contains(stdout, "conditional") {
		t.Fatalf("expression-driven rows are not reported:\n%s", stdout)
	}
}

func TestPluginDisableAndEnableRewriteTheProfilePatch(t *testing.T) {
	home := pluginHome(t)
	code, stdout, stderr := runCLI(t, "plugin", "--profile", "web", "disable", "session")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if !strings.Contains(stdout, "disabled session") {
		t.Fatalf("stdout: %q", stdout)
	}
	patch := profilePatch(t, home, "web")
	if !strings.Contains(patch, "id: session") || !strings.Contains(patch, "disabled: true") {
		t.Fatalf("profile patch:\n%s", patch)
	}
	if row, _ := findComposedRow(t, home, "web", "session"); rowState(row) != "disabled" {
		t.Fatalf("row state after disable: %s", rowState(row))
	}

	// Re-enabling removes the plain switch again, as DSH's writePluginEnabled
	// does when the override says nothing else.
	code, stdout, stderr = runCLI(t, "plugin", "--profile", "web", "enable", "session")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if !strings.Contains(stdout, "enabled session") {
		t.Fatalf("stdout: %q", stdout)
	}
	if strings.Contains(profilePatch(t, home, "web"), "id: session") {
		t.Fatalf("the switch survived re-enabling:\n%s", profilePatch(t, home, "web"))
	}
	if row, _ := findComposedRow(t, home, "web", "session"); rowState(row) != "enabled" {
		t.Fatalf("row state after enable: %s", rowState(row))
	}
}

func TestPluginConfigReadsAndWritesAnOverride(t *testing.T) {
	home := pluginHome(t)
	// Reading the effective config prints JSON.
	code, stdout, stderr := runCLI(t, "plugin", "--profile", "web", "config", "session-title")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	var current map[string]any
	if err := json.Unmarshal([]byte(stdout), &current); err != nil {
		t.Fatalf("reading the config did not print JSON: %v (%q)", err, stdout)
	}
	if _, ok := current["fallbackMaxBytes"]; !ok {
		t.Fatalf("the read lost the composed config: %v", current)
	}

	// Writing replaces it in the profile patch layer.
	code, stdout, stderr = runCLI(t, "plugin", "--profile", "web", "config", "session-title", `{"fallbackMaxBytes": 12}`)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if !strings.Contains(stdout, "configured session-title") {
		t.Fatalf("stdout: %q", stdout)
	}
	patch := profilePatch(t, home, "web")
	if !strings.Contains(patch, "fallbackMaxBytes: 12") {
		t.Fatalf("profile patch:\n%s", patch)
	}
	row, ok := findComposedRow(t, home, "web", "session-title")
	if !ok {
		t.Fatal("row disappeared")
	}
	config, _ := loader.AsMap(row.Config)
	if config["fallbackMaxBytes"] != float64(12) {
		t.Fatalf("composed config: %v", row.Config)
	}

	// A JSON null clears the override and, once nothing else is left, the item.
	code, stdout, stderr = runCLI(t, "plugin", "--profile", "web", "config", "session-title", "null")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if !strings.Contains(stdout, "cleared the config override for session-title") {
		t.Fatalf("stdout: %q", stdout)
	}
	if strings.Contains(profilePatch(t, home, "web"), "session-title") {
		t.Fatalf("the cleared item survived:\n%s", profilePatch(t, home, "web"))
	}
	row, _ = findComposedRow(t, home, "web", "session-title")
	config, _ = loader.AsMap(row.Config)
	if config["fallbackMaxBytes"] != float64(40) {
		t.Fatalf("the profile layer did not fall back to the bundle config: %v", row.Config)
	}
}

func TestPluginConfigKeepsOneOverridePerRow(t *testing.T) {
	home := pluginHome(t)
	if code, _, stderr := runCLI(t, "plugin", "--profile", "web", "config", "session-title", `{"fallbackMaxBytes": 1}`); code != 0 {
		t.Fatalf("%s", stderr)
	}
	if code, _, stderr := runCLI(t, "plugin", "--profile", "web", "config", "session-title", `{"fallbackMaxWords": 2}`); code != 0 {
		t.Fatalf("%s", stderr)
	}
	patch := profilePatch(t, home, "web")
	if strings.Count(patch, "id: session-title") != 1 {
		t.Fatalf("the patch holds more than one override:\n%s", patch)
	}
	patches, err := include.ParsePatchList("cordis.patch.yml", patch)
	if err != nil {
		t.Fatalf("the patch is not a patch list: %v", err)
	}
	if len(patches) != 1 {
		t.Fatalf("patches: %v", patches)
	}
	config, _ := loader.AsMap(patches[0]["config"])
	if config["fallbackMaxWords"] != float64(2) || config["fallbackMaxBytes"] != nil {
		t.Fatalf("the rewrite lost the new value or kept the old one: %v", patches[0]["config"])
	}
}

func TestPluginRefusesPackageManagerCommands(t *testing.T) {
	pluginHome(t)
	// `add` is this build's narrowed row declaration (plugin_add_test.go); every
	// real package operation stays refused.
	for _, command := range []string{"remove", "rm", "install", "uninstall", "update", "up", "why", "link", "publish"} {
		code, stdout, stderr := runCLI(t, "plugin", "--profile", "web", command, "some-package")
		if code != 1 {
			t.Fatalf("%s: exit %d", command, code)
		}
		if stdout != "" {
			t.Fatalf("%s: stdout %q", command, stdout)
		}
		if !strings.Contains(stderr, pluginmanager.UnsupportedText) {
			t.Fatalf("%s: stderr %q", command, stderr)
		}
		if strings.Contains(stderr, "pnpm") {
			t.Fatalf("%s: the refusal mentions pnpm: %q", command, stderr)
		}
	}
}

func TestPluginReportsUnknownRowsAndCommands(t *testing.T) {
	pluginHome(t)
	code, _, stderr := runCLI(t, "plugin", "--profile", "web", "disable", "no-such-row")
	if code != 1 || !strings.Contains(stderr, `unknown plugin row "no-such-row"`) {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	code, _, stderr = runCLI(t, "plugin", "--profile", "web", "frobnicate")
	if code != 1 || !strings.Contains(stderr, `unknown plugin command "frobnicate"`) ||
		!strings.Contains(stderr, "Usage: zeokeel plugin --profile <name> <command>") {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	code, _, stderr = runCLI(t, "plugin", "--profile", "nope", "list")
	if code != 1 || !strings.Contains(stderr, `profile "nope" does not exist`) {
		t.Fatalf("exit %d: %s", code, stderr)
	}
}

func TestPluginCommandNeedsArguments(t *testing.T) {
	pluginHome(t)
	for _, args := range [][]string{
		{"plugin", "--profile", "web", "enable"},
		{"plugin", "--profile", "web", "disable"},
		{"plugin", "--profile", "web", "config"},
		{"plugin", "--profile", "web", "config", "session", "{}", "extra"},
	} {
		code, stdout, stderr := runCLI(t, args...)
		if code != 1 || stdout != "" || !strings.Contains(stderr, "Usage: zeokeel plugin --profile <name> <command>") {
			t.Fatalf("%v: exit %d stdout %q stderr %q", args, code, stdout, stderr)
		}
	}
	// A config value that is not JSON is a usage error, not a silent write.
	code, _, stderr := runCLI(t, "plugin", "--profile", "web", "config", "session", "{oops")
	if code != 1 || !strings.Contains(stderr, "config must be a JSON value") {
		t.Fatalf("exit %d: %s", code, stderr)
	}
}
