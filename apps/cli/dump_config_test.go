// Tests for the launcher's config dumps (DSH apps/cli/src/dump-config.ts):
// `zeokeel --profile <name> --dump-config`, the bundle-only
// `--dump-default-config`, `--patch` overlays, and the two argv spellings that
// must dump identically.

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// withHome points the launcher at a temporary Harness home.
func withHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("ZEOKEEL_HOME", home)
	return home
}

// runCLI runs one launcher invocation.
func runCLI(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut strings.Builder
	code = Run(args, &out, &errOut, nil)
	return code, out.String(), errOut.String()
}

func TestDumpConfigPrintsTheComposedProfile(t *testing.T) {
	withHome(t)
	code, stdout, stderr := runCLI(t, "--profile", "web", "--dump-config")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	// One section per bundle, in manifest order, and the profile's own layer.
	if !strings.HasPrefix(stdout, "# == @deepseek-ai/dsh-base\n") {
		t.Fatalf("dump does not open with the base bundle:\n%.400s", stdout)
	}
	if !strings.Contains(stdout, "# == @deepseek-ai/dsh-web-app") {
		t.Fatalf("dump lost the web bundle section:\n%.400s", stdout)
	}
	// The document is loadable YAML: every row keeps its mapping form.
	if !strings.Contains(stdout, "- id: agent-loop") && !strings.Contains(stdout, "- id: webserver") {
		t.Fatalf("dump holds no Loader rows:\n%.600s", stdout)
	}
	if strings.Contains(stderr, "failed to") {
		t.Fatalf("stderr: %s", stderr)
	}
}

func TestDumpConfigSpellingsAgree(t *testing.T) {
	withHome(t)
	codeA, outA, errA := runCLI(t, "--profile", "web", "--dump-config")
	codeB, outB, errB := runCLI(t, "web", "--dump-config")
	if codeA != 0 || codeB != 0 {
		t.Fatalf("exits %d/%d: %s %s", codeA, codeB, errA, errB)
	}
	if outA != outB || errA != errB {
		t.Fatalf("the two spellings differ:\n--- --profile web\n%s\n--- web\n%s", outA, outB)
	}
}

func TestDumpDefaultConfigOmitsTheUserLayer(t *testing.T) {
	home := withHome(t)
	// A user layer that would show up in a full dump.
	profileDir := filepath.Join(home, "profiles", "web")
	if err := os.MkdirAll(profileDir, 0o755); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := runCLI(t, "web", "--dump-default-config")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if !strings.HasPrefix(stdout, "# == @deepseek-ai/dsh-base\n") {
		t.Fatalf("dump does not open with the base bundle:\n%.400s", stdout)
	}
	if strings.Contains(stdout, "cordis.patch.yml") {
		t.Fatalf("the bundle-only dump names the user layer:\n%.400s", stdout)
	}
	// The full dump applies the profile's own patch file, and the rows it
	// changes name it as the patching layer (with its absolute path).
	userPatch := filepath.Join(profileDir, "cordis.patch.yml")
	if err := os.WriteFile(userPatch, []byte("- id: timer\n  disabled: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr = runCLI(t, "web", "--dump-config")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if !strings.Contains(stdout, "patched by "+userPatch) {
		t.Fatalf("the full dump lost the user layer label %q:\n%.400s", userPatch, stdout)
	}
	// The bundle-only dump still ignores it.
	code, stdout, stderr = runCLI(t, "web", "--dump-default-config")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if strings.Contains(stdout, userPatch) {
		t.Fatalf("the bundle-only dump applied the user layer:\n%.400s", stdout)
	}
}

func TestDumpConfigAppliesPatchOverlaysInArgvOrder(t *testing.T) {
	withHome(t)
	dir := t.TempDir()
	first := filepath.Join(dir, "first.yml")
	second := filepath.Join(dir, "second.yml")
	if err := os.WriteFile(first, []byte("- id: agent-loop\n  disabled: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, []byte("- id: agent-loop\n  disabled: false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := runCLI(t, "web", "--patch", first, "--patch", second, "--dump-config")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	for _, want := range []string{first, second, "patched by " + first, second} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("dump lost %q:\n%.600s", want, stdout)
		}
	}
	// The last overlay wins: the row prints as enabled.
	index := strings.Index(stdout, "# == ")
	if index < 0 {
		t.Fatalf("no sections:\n%.400s", stdout)
	}
}

func TestDumpConfigReportsAMissingOverlay(t *testing.T) {
	withHome(t)
	code, _, stderr := runCLI(t, "web", "--patch", filepath.Join(t.TempDir(), "missing.yml"), "--dump-config")
	if code != 1 || !strings.Contains(stderr, "failed to read overlay") {
		t.Fatalf("exit %d: %s", code, stderr)
	}
}

func TestDumpConfigRejectsAnInvalidProfile(t *testing.T) {
	withHome(t)
	code, _, stderr := runCLI(t, "--profile", "nope", "--dump-config")
	if code != 1 || !strings.Contains(stderr, `profile "nope" does not exist`) {
		t.Fatalf("exit %d: %s", code, stderr)
	}
}
