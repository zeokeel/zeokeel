// Port of DSH packages/boot/app-boot/tests/profile-compatibility.spec.ts's
// writer half (through plugin-manager's `setVersionExemption` change), plus
// the management-surface refusals DSH throws from the same function.

package pluginmanager

import (
	"os"
	"path/filepath"
	"testing"

	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
)

// compatibilityPath is the fixture profile's exemption file.
func compatibilityPath(f *managerFixture) string {
	return filepath.Join(f.profile.Dir, compatibilityFilename)
}

// readCompatibilityFile returns the raw exemption file text.
func readCompatibilityFile(t *testing.T, f *managerFixture) string {
	t.Helper()
	data, err := os.ReadFile(compatibilityPath(f))
	if err != nil {
		t.Fatalf("read compatibility file: %v", err)
	}
	return string(data)
}

func TestSetVersionExemptionWritesTheProfileFile(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	result, err := f.manager.SetVersionExemption("@acme/plugin@1.0.0", appboot.DshRuntimeVersion, true, true)
	mustPath(t, err)
	if result.Application != ApplicationRestartRequired || result.RestartReason != RestartReasonNoHMR {
		t.Fatalf("application: %+v", result)
	}
	if !result.Changed || result.Error != nil || result.Enabled == nil || !*result.Enabled {
		t.Fatalf("result: %+v", result)
	}
	// DSH writes JSON.stringify(exemptions, undefined, 2) plus a newline, with
	// owner-only permissions.
	want := "{\n  \"@acme/plugin@1.0.0\": [\n    \"" + appboot.DshRuntimeVersion + "\"\n  ]\n}\n"
	if got := readCompatibilityFile(t, f); got != want {
		t.Fatalf("file:\n%q\nwant:\n%q", got, want)
	}
	if info, err := os.Stat(compatibilityPath(f)); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode: %v %v", info, err)
	}
	// The reader app-boot's preflight uses sees exactly this grant.
	read := appboot.ReadProfileCompatibility(f.profile.Dir)
	if len(read.Exemptions["@acme/plugin@1.0.0"]) != 1 || !read.Rewritable || len(read.Warnings) != 0 {
		t.Fatalf("read: %+v", read)
	}
	// A repeated grant changes nothing.
	again, err := f.manager.SetVersionExemption("@acme/plugin@1.0.0", appboot.DshRuntimeVersion, true, true)
	mustPath(t, err)
	if again.Changed {
		t.Fatalf("repeated grant changed the profile: %+v", again)
	}
}

func TestSetVersionExemptionKeepsKeyOrderAndRevokes(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	// Two grants: the second key appends after the first, as DSH's object
	// assignment does.
	mustPath(t, func() error {
		_, err := f.manager.SetVersionExemption("@acme/plugin@1.0.0", appboot.DshRuntimeVersion, true, true)
		return err
	}())
	_, err := f.manager.SetVersionExemption("@acme/other@2.0.0", appboot.DshRuntimeVersion, true, true)
	mustPath(t, err)
	want := "{\n  \"@acme/plugin@1.0.0\": [\n    \"" + appboot.DshRuntimeVersion + "\"\n  ],\n  \"@acme/other@2.0.0\": [\n    \"" + appboot.DshRuntimeVersion + "\"\n  ]\n}\n"
	if got := readCompatibilityFile(t, f); got != want {
		t.Fatalf("file:\n%q\nwant:\n%q", got, want)
	}
	// Revoking one key drops it and keeps the other in place.
	result, err := f.manager.SetVersionExemption("@acme/plugin@1.0.0", appboot.DshRuntimeVersion, false, false)
	mustPath(t, err)
	if !result.Changed || result.Application != ApplicationRestartRequired {
		t.Fatalf("revoke: %+v", result)
	}
	want = "{\n  \"@acme/other@2.0.0\": [\n    \"" + appboot.DshRuntimeVersion + "\"\n  ]\n}\n"
	if got := readCompatibilityFile(t, f); got != want {
		t.Fatalf("after revoke:\n%q\nwant:\n%q", got, want)
	}
	// The last revocation leaves DSH's empty object.
	_, err = f.manager.SetVersionExemption("@acme/other@2.0.0", appboot.DshRuntimeVersion, false, false)
	mustPath(t, err)
	if got := readCompatibilityFile(t, f); got != "{}\n" {
		t.Fatalf("after last revoke: %q", got)
	}
}

func TestSetVersionExemptionRefusals(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	current := appboot.DshRuntimeVersion
	cases := []struct {
		name           string
		packageVersion string
		runtimeVersion string
		enabled        bool
		acceptRisk     bool
		want           string
	}{
		{"missing risk acknowledgement", "@acme/plugin@1.0.0", current, true, false,
			"Incompatible plugins may cause crashes or data loss. To grant this exact-version exemption, explicitly acknowledge the risk with --accept-risk (acceptRisk: true)."},
		{"other runtime version", "@acme/plugin@1.0.0", "9.9.9", true, true,
			"Cannot approve DSH 9.9.9: this application runs DSH " + current + ". Use --dsh-version " + current + "."},
		{"no version", "@acme/plugin", current, true, true,
			"Version exemptions require an exact npm package-name@version and an exact DSH runtime version"},
		{"range version", "@acme/plugin@^1.0.0", current, true, true,
			"Version exemptions require an exact npm package-name@version and an exact DSH runtime version"},
		{"empty package", "", current, true, true,
			"Version exemptions require an exact npm package-name@version and an exact DSH runtime version"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			result, err := f.manager.SetVersionExemption(
				testCase.packageVersion, testCase.runtimeVersion, testCase.enabled, testCase.acceptRisk)
			mustPath(t, err)
			if result.Application != ApplicationFailed || result.Changed {
				t.Fatalf("result: %+v", result)
			}
			if result.Error == nil || result.Error.Code != CodeOperationError || result.Error.Diagnostic != testCase.want {
				t.Fatalf("error: %+v", result.Error)
			}
		})
	}
	// None of the refusals wrote a file.
	if _, err := os.Stat(compatibilityPath(f)); !os.IsNotExist(err) {
		t.Fatalf("refusal wrote a file: %v", err)
	}
}

func TestSetVersionExemptionRefusesADamagedFile(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	damaged := "{\"@acme/plugin@1.0.0\":\"nope\"}\n"
	mustPath(t, os.WriteFile(compatibilityPath(f), []byte(damaged), 0o600))
	result, err := f.manager.SetVersionExemption("@acme/plugin@1.0.0", appboot.DshRuntimeVersion, true, true)
	mustPath(t, err)
	if result.Application != ApplicationFailed || result.Error == nil {
		t.Fatalf("result: %+v", result)
	}
	// DSH refuses to rewrite a file that holds a record its reader rejected,
	// and names the repair first.
	if want := compatibilityFilename + " must be repaired before exemptions change:\n"; len(result.Error.Diagnostic) < len(want) ||
		result.Error.Diagnostic[:len(want)] != want {
		t.Fatalf("diagnostic: %q", result.Error.Diagnostic)
	}
	if got := readCompatibilityFile(t, f); got != damaged {
		t.Fatalf("damaged file was rewritten: %q", got)
	}
}
