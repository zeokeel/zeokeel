// Port of DSH packages/boot/app-boot/tests/profile-compatibility.spec.ts (the
// reader half): exact identities, and malformed records that never make a
// profile unusable.
//
// Not ported: `setProfileVersionExemption` / `validatePluginVersionExemption`
// (the interactive grant), which this build's plugin manager refuses (see
// packages/boot/plugin-manager/PARITY.md).

package appboot

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// writeCompatibility writes one profile compatibility file.
func writeCompatibility(t *testing.T, dir string, value any) {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ProfileCompatibilityFilename), encoded, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestProfileCompatibilityReadsNoPermissionsWithoutAFile(t *testing.T) {
	read := ReadProfileCompatibility(t.TempDir())
	if len(read.Exemptions) != 0 || len(read.Warnings) != 0 || !read.Rewritable {
		t.Fatalf("absent file = %+v", read)
	}
}

func TestProfileCompatibilityReportsAnUnreadableFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ProfileCompatibilityFilename), 0o755); err != nil {
		t.Fatal(err)
	}
	read := ReadProfileCompatibility(dir)
	if len(read.Exemptions) != 0 || read.Rewritable {
		t.Fatalf("unreadable file = %+v", read)
	}
	if len(read.Warnings) != 1 || !strings.Contains(read.Warnings[0], "cannot be read") {
		t.Fatalf("warnings = %v", read.Warnings)
	}
}

func TestProfileCompatibilityReadsExactIdentitiesIncludingBuildMetadata(t *testing.T) {
	dir := t.TempDir()
	writeCompatibility(t, dir, map[string]any{"@scope/plugin@1.2.3+build.7": []any{testRuntimeVersion, "2.0.0-alpha+runtime"}})
	read := ReadProfileCompatibility(dir)
	want := map[string][]string{"@scope/plugin@1.2.3+build.7": {testRuntimeVersion, "2.0.0-alpha+runtime"}}
	if !reflect.DeepEqual(read.Exemptions, want) || !read.Rewritable || len(read.Warnings) != 0 {
		t.Fatalf("read = %+v", read)
	}
}

func TestProfileCompatibilityAuthorizesNothingForMalformedRecords(t *testing.T) {
	cases := []any{
		[]any{},
		"all",
		nil,
		map[string]any{"plugin@1.2.3": "1.2.3"},
		map[string]any{"plugin@1.2.3": []any{1}},
		map[string]any{"plugin@1.2.3": []any{"^1.2.3"}},
		map[string]any{"plugin@^1.2.3": []any{testRuntimeVersion}},
		map[string]any{"plugin": []any{testRuntimeVersion}},
	}
	for _, value := range cases {
		dir := t.TempDir()
		writeCompatibility(t, dir, value)
		read := ReadProfileCompatibility(dir)
		if len(read.Exemptions) != 0 || read.Rewritable || len(read.Warnings) != 1 {
			t.Fatalf("permissions %#v = %+v", value, read)
		}
		if !strings.Contains(read.Warnings[0], ProfileCompatibilityFilename) {
			t.Fatalf("warning %q", read.Warnings[0])
		}
	}
}

func TestProfileCompatibilityKeepsAcceptedRecords(t *testing.T) {
	dir := t.TempDir()
	writeCompatibility(t, dir, map[string]any{
		"good@1.2.3": []any{testRuntimeVersion}, "bad@^1.0.0": []any{testRuntimeVersion}, "also-good@2.0.0": []any{},
	})
	read := ReadProfileCompatibility(dir)
	want := map[string][]string{"good@1.2.3": {testRuntimeVersion}, "also-good@2.0.0": {}}
	if !reflect.DeepEqual(read.Exemptions, want) {
		t.Fatalf("exemptions = %+v", read.Exemptions)
	}
	if len(read.Warnings) != 1 || !strings.Contains(read.Warnings[0], "bad@^1.0.0") || read.Rewritable {
		t.Fatalf("read = %+v", read)
	}
}

func TestProfileCompatibilityAcceptsAnEmptyList(t *testing.T) {
	dir := t.TempDir()
	writeCompatibility(t, dir, map[string]any{"plugin@1.2.3": []any{}})
	read := ReadProfileCompatibility(dir)
	if !reflect.DeepEqual(read.Exemptions, map[string][]string{"plugin@1.2.3": {}}) ||
		len(read.Warnings) != 0 || !read.Rewritable {
		t.Fatalf("read = %+v", read)
	}
}

func TestProfileCompatibilityRecognizesExactVersions(t *testing.T) {
	for _, version := range []string{"1.2.3", "1.2.3-alpha.1", "1.2.3+build.7", "1.2.3-alpha+build"} {
		if !IsExactPluginVersion(version) {
			t.Fatalf("%q is not exact", version)
		}
	}
	for _, version := range []string{"1.2.3", "v1.2.3", "*", " 1.2.3", "^1.2.3", "1.2", "01.2.3", "1.2.3-01"} {
		want := version == "1.2.3"
		if got := IsExactPluginVersion(version); got != want {
			t.Fatalf("IsExactPluginVersion(%q) = %v, want %v", version, got, want)
		}
	}
}
