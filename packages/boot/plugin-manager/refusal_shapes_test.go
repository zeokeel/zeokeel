// The package-operation shapes this build answers without a package manager:
// DSH's own pre-pnpm refusals, reproduced for the spec-level answers, plus the
// product-decision refusal for everything that would need pnpm.

package pluginmanager

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInspectRefusesSpecsTheRegistryWouldNotTake(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	for _, testCase := range []struct{ spec, reason string }{
		{"   ", "the package spec must not be empty"},
		{"./dsh-x", "a local path must be absolute"},
		{"https://example.com/not-a-package", "a URL must point at a git repository or a tarball"},
		{"Dsh-Upper", "not a package name the registry accepts"},
		{"pkg@", "a version after @ must not be empty"},
	} {
		inspection, err := f.manager.Inspect(testCase.spec, nil)
		mustPath(t, err)
		if inspection.Status != InspectionRefused || inspection.Problem != ProblemInvalidSpec || inspection.Reason != testCase.reason {
			t.Fatalf("%q: %+v", testCase.spec, inspection)
		}
	}
}

func TestInspectRefusesMissingLocalPackages(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	missing := filepath.Join(t.TempDir(), "absent")
	inspection, err := f.manager.Inspect(missing, nil)
	mustPath(t, err)
	if inspection.Status != InspectionRefused || inspection.Problem != ProblemNotPackage || inspection.Reason != "the path does not exist" {
		t.Fatalf("path: %+v", inspection)
	}
	inspection, err = f.manager.Inspect(missing+".tgz", nil)
	mustPath(t, err)
	if inspection.Status != InspectionRefused || inspection.Problem != ProblemNotPackage || inspection.Reason != "the tarball does not exist" {
		t.Fatalf("tarball: %+v", inspection)
	}
}

func TestInspectAcceptsWhatTheSpecAloneSays(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	inspection, err := f.manager.Inspect("github:someone/dsh-plugin", nil)
	mustPath(t, err)
	// DSH's git record carries `bundle: null`: a git spec says nothing about a
	// bundle declaration.
	if inspection.Status != InspectionAccepted || inspection.Kind != SpecKindGit || inspection.Host != "github.com" ||
		inspection.Bundle != nil {
		t.Fatalf("git: %+v", inspection)
	}
	encoded, marshalErr := json.Marshal(inspection)
	mustPath(t, marshalErr)
	if !strings.Contains(string(encoded), `"bundle":null`) {
		t.Fatalf("git wire = %s", encoded)
	}
	inspection, err = f.manager.Inspect("https://cdn.example.com/dsh-x-1.0.0.tgz", nil)
	mustPath(t, err)
	if inspection.Status != InspectionAccepted || inspection.Kind != SpecKindTarball ||
		inspection.Host != "cdn.example.com" || inspection.Bundle != nil {
		t.Fatalf("tarball URL: %+v", inspection)
	}
}

func TestInspectReadsALocalPackageManifest(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	dir := t.TempDir()
	writePackageManifest(t, dir, map[string]any{
		"name": "dsh-local-bundle", "version": "1.2.3", "description": "A local bundle",
		"dsh": map[string]any{"bundle": map[string]any{"patch": "./cordis.patch.yml"}},
	})
	inspection, err := f.manager.Inspect(dir, nil)
	mustPath(t, err)
	if inspection.Status != InspectionAccepted || inspection.Kind != SpecKindPath ||
		inspection.Name != "dsh-local-bundle" || inspection.Version != "1.2.3" ||
		inspection.Description != "A local bundle" || inspection.Bundle == nil || !*inspection.Bundle {
		t.Fatalf("bundle: %+v", inspection)
	}

	plain := t.TempDir()
	writePackageManifest(t, plain, map[string]any{"name": "dsh-plain", "version": "1.0.0"})
	inspection, err = f.manager.Inspect(plain, nil)
	mustPath(t, err)
	if inspection.Status != InspectionRefused || inspection.Problem != ProblemNotBundle ||
		inspection.Reason != "dsh-plain declares no dsh.bundle" {
		t.Fatalf("not a bundle: %+v", inspection)
	}

	unnamed := t.TempDir()
	writePackageManifest(t, unnamed, map[string]any{"version": "1.0.0"})
	inspection, err = f.manager.Inspect(unnamed, nil)
	mustPath(t, err)
	if inspection.Status != InspectionRefused || inspection.Problem != ProblemNotPackage ||
		inspection.Reason != "the package.json names no package" {
		t.Fatalf("unnamed: %+v", inspection)
	}
}

func TestInspectRefusesAnInstalledName(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	inspection, err := f.manager.Inspect("@acme/plugin", nil)
	mustPath(t, err)
	// Not installed: the registry answer would need pnpm and the network.
	if inspection.Status != InspectionRefused || inspection.Problem != ProblemUnknown || inspection.Reason != UnsupportedText {
		t.Fatalf("registry name: %+v", inspection)
	}
}

func TestInstallBundleKeepsDSHsPrePnpmRejection(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	for _, spec := range []string{"", "   ", "-D", "--global"} {
		result, err := f.manager.InstallBundle(spec, nil)
		mustPath(t, err)
		if result.Application != ApplicationFailed || result.Changed || result.Error == nil ||
			result.Error.Code != CodeInvalidSpec || result.Error.Diagnostic != "" {
			t.Fatalf("%q: %+v %+v", spec, result, result.Error)
		}
	}
}

func TestUpdateBundleKeepsDSHsPrePnpmRejection(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	update, err := f.manager.UpdateBundle("absent", "2.0.0", nil)
	mustPath(t, err)
	if update.Step != "check" || update.To != "2.0.0" || update.From != "" ||
		update.Result.Application != ApplicationFailed || update.Result.Error == nil ||
		update.Result.Error.Code != CodeInvalidSpec ||
		update.Result.Error.Diagnostic != "absent is not a third-party package installed in this profile" {
		t.Fatalf("update: %+v %+v", update, update.Result.Error)
	}
	// A version that is not a valid SemVer is not newer than anything.
	update, err = f.manager.UpdateBundle("extra", "not-a-version", nil)
	mustPath(t, err)
	if update.Result.Error == nil || update.Result.Error.Code != CodeInvalidSpec ||
		update.Result.Error.Diagnostic != "not-a-version is not a version newer than the installed 1.0.0" {
		t.Fatalf("version: %+v", update.Result.Error)
	}
}

func TestRemoveBundleKeepsDSHsNotRemovableRejection(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	remove, err := f.manager.RemoveBundle("absent")
	mustPath(t, err)
	if remove.Application != ApplicationFailed || remove.Stage != StageRemove ||
		remove.Error == nil || remove.Error.Code != CodeNotRemovable {
		t.Fatalf("remove: %+v %+v", remove, remove.Error)
	}
}

// writePackageManifest writes one package.json.
func writePackageManifest(t *testing.T, dir string, manifest map[string]any) {
	t.Helper()
	data, err := json.Marshal(manifest)
	mustPath(t, err)
	mustPath(t, os.WriteFile(filepath.Join(dir, "package.json"), data, 0o644))
}

// TestInspectionWireShapeMatchesThePublishedSchema asserts the record the
// Typert client validates: an accepted record always carries `bundle` (null
// when the spec's form does not say) and `registry` (null without a
// configured registry), in DSH's field order; a refusal carries only problem,
// reason, and the registries asked.
func TestInspectionWireShapeMatchesThePublishedSchema(t *testing.T) {
	accepted, err := json.Marshal(PluginSpecInspection{
		Status: InspectionAccepted, Kind: SpecKindGit, Bundle: nil, Registry: nil, Host: "github.com",
	})
	mustPath(t, err)
	if string(accepted) != `{"status":"accepted","kind":"git","bundle":null,"registry":null,"host":"github.com"}` {
		t.Fatalf("accepted = %s", accepted)
	}
	truth := true
	registry := "https://registry.example.com/"
	accepted, err = json.Marshal(PluginSpecInspection{
		Status: InspectionAccepted, Kind: SpecKindPath, Bundle: &truth, Registry: &registry,
		Name: "dsh-local", Version: "1.2.3", Description: "A local bundle",
	})
	mustPath(t, err)
	if string(accepted) != `{"status":"accepted","kind":"path","bundle":true,"registry":"https://registry.example.com/","name":"dsh-local","version":"1.2.3","description":"A local bundle"}` {
		t.Fatalf("accepted path = %s", accepted)
	}
	refused, err := json.Marshal(PluginSpecInspection{
		Status: InspectionRefused, Problem: ProblemInvalidSpec, Reason: "a local path must be absolute",
	})
	mustPath(t, err)
	if string(refused) != `{"status":"refused","problem":"invalid-spec","reason":"a local path must be absolute"}` {
		t.Fatalf("refused = %s", refused)
	}
}
