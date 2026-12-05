// Go-only test for the createAppReady port (DSH apps/cli/src/profile-boot.ts).

package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
)

// binName is the launcher's diagnostic prefix in these tests.
const binName = Name

func TestAppReadyCommitsOnceInOrder(t *testing.T) {
	r := newAppReady()
	var got []string
	r.OnReady(func() { got = append(got, "a") })
	cancel := r.OnReady(func() { got = append(got, "cancelled") })
	r.OnReady(func() { got = append(got, "b") })
	cancel()
	if len(got) != 0 {
		t.Fatalf("ran before commit: %v", got)
	}
	r.commit()
	r.commit()
	r.OnReady(func() { got = append(got, "late") })
	if want := []string{"a", "b", "late"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

// TestInitializeProfileFromDefaultRecreatesFromAShippedTemplate covers the
// `--from-default-profile` path (DSH initializeProfileFromDefault).
func TestInitializeProfileFromDefaultRecreatesFromAShippedTemplate(t *testing.T) {
	home := t.TempDir()
	// An existing custom profile with local state, plus the shipped template.
	dir := filepath.Join(home, "profiles", "rescue")
	if err := appboot.InitProfile(dir, []string{"@deepseek-ai/dsh-sdk-minimal"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, appboot.ProfilePatchFilename), []byte("- id: stale\n  disabled: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := InitializeProfileFromDefault("rescue", "web", home); err != nil {
		t.Fatal(err)
	}
	manifest, err := appboot.ReadProfileManifest(binName, dir)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"@deepseek-ai/dsh-base", "@deepseek-ai/dsh-web-app"}; !reflect.DeepEqual(manifest.Bundles(), want) {
		t.Fatalf("bundles = %v, want %v", manifest.Bundles(), want)
	}
	// The previous patch layer is gone: the template starts clean.
	patch, err := os.ReadFile(filepath.Join(dir, appboot.ProfilePatchFilename))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(patch), "stale") {
		t.Fatalf("the previous profile layer survived:\n%s", patch)
	}
	// The staging directory is gone.
	entries, err := os.ReadDir(filepath.Join(home, "profiles"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".rescue.staging-") {
			t.Fatalf("staging directory left behind: %s", entry.Name())
		}
	}
}

func TestInitializeProfileFromDefaultRefusesUnknownAndShippedTargets(t *testing.T) {
	home := t.TempDir()
	err := InitializeProfileFromDefault("rescue", "nope", home)
	want := `zeokeel: unknown default profile "nope"; expected one of "acp", "headless", "sdk", "sdk-minimal", "web"`
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	for _, name := range []string{"web", "Web", "HEADLESS"} {
		err := InitializeProfileFromDefault(name, "web", home)
		if err == nil || !strings.Contains(err.Error(), "cannot be a custom profile target") ||
			!strings.Contains(err.Error(), "omit --from-default-profile to use it") {
			t.Fatalf("%s: err = %v", name, err)
		}
	}
}
