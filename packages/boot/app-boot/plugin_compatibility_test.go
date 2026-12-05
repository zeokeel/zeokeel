// Port of DSH packages/boot/app-boot/tests/plugin-compatibility.spec.ts.
//
// Plugin dsh requirement checks prefer engines.dsh, retain exact mismatches,
// and never interpret exemption values as ranges.
//
// Not ported: `getDshRuntimeVersion`'s own package.json read (this build has no
// app-boot package to read; the repository is pinned to the release the
// constant names, see PARITY.md) and JavaScript prototype-inheritance cases,
// which Go maps cannot express.

package appboot

import (
	"reflect"
	"strings"
	"testing"
)

// testPluginRuntime is the runtime the DSH spec pins for these cases.
const testPluginRuntime = "0.1.7-alpha.1"

func pluginFixture(peerDependencies map[string]any) map[string]any {
	manifest := map[string]any{"name": "@example/plugin", "version": "2.0.0"}
	if peerDependencies != nil {
		manifest["peerDependencies"] = peerDependencies
	}
	return manifest
}

func TestPluginCompatibilityNeedsNoIdentityWithoutMismatches(t *testing.T) {
	for _, manifest := range []map[string]any{{}, pluginFixture(map[string]any{"@deepseek-ai/dsh": DshRuntimeVersion})} {
		issue, err := EvaluatePluginCompatibility(manifest, nil, "")
		if err != nil || issue != nil {
			t.Fatalf("compatible manifest %+v = %+v, %v", manifest, issue, err)
		}
	}
}

func TestPluginCompatibilityIncludesPrereleasesInSupportedRanges(t *testing.T) {
	for _, rangeSpec := range []string{
		"*", "^0.1.0", "~0.1.0", ">=0.1.0 <0.2.0", "0.1.x", "0.1.0 - 0.1.9", "^0.2.0 || ^0.1.0", testPluginRuntime,
	} {
		manifest := pluginFixture(map[string]any{
			"@deepseek-ai/dsh": rangeSpec, "@deepseek-ai/dsh-session": rangeSpec,
		})
		if issue, err := EvaluatePluginCompatibility(manifest, nil, testPluginRuntime); err != nil || issue != nil {
			t.Fatalf("range %q = %+v, %v", rangeSpec, issue, err)
		}
	}
	for _, rangeSpec := range []string{"workspace:^", "workspace:~", "workspace:*"} {
		manifest := pluginFixture(map[string]any{"@deepseek-ai/dsh-session": rangeSpec})
		if issue, err := EvaluatePluginCompatibility(manifest, nil, testPluginRuntime); err != nil || issue != nil {
			t.Fatalf("workspace range %q = %+v, %v", rangeSpec, issue, err)
		}
	}
}

func TestPluginCompatibilityReturnsOnlyMismatches(t *testing.T) {
	manifest := pluginFixture(map[string]any{
		"@deepseek-ai/dsh":           "^0.1.0",
		"@deepseek-ai/dsh-session":   ">=0.2.0",
		"@deepseek-ai/dsh-tools":     "<0.1.0",
		"@deepseek-ai/cordis":        "^99.0.0",
		"@deepseek-ai/cordis-plugin": "^99.0.0",
		"@other/dsh":                 "^99.0.0",
		"@deepseek-ai/dshx":          "^99.0.0",
	})
	issue, err := EvaluatePluginCompatibility(manifest, nil, testPluginRuntime)
	if err != nil {
		t.Fatal(err)
	}
	want := &PluginCompatibility{
		Name: "@example/plugin", Version: "2.0.0", RuntimeVersion: testPluginRuntime,
		Requirements: map[string]string{
			"@deepseek-ai/dsh-session": ">=0.2.0", "@deepseek-ai/dsh-tools": "<0.1.0",
		},
	}
	if !reflect.DeepEqual(issue, want) {
		t.Fatalf("issue = %+v, want %+v", issue, want)
	}
}

func TestPluginCompatibilityFailsClosedForUnusableRanges(t *testing.T) {
	for _, rangeSpec := range []string{
		"^0.2.0", ">=0.1.7", "broken", "", " ", "workspace:>=0.2.0", "file:../dsh", "npm:dsh@*",
	} {
		issue, err := EvaluatePluginCompatibility(pluginFixture(map[string]any{"@deepseek-ai/dsh": rangeSpec}), nil, testPluginRuntime)
		if err != nil {
			t.Fatalf("range %q: %v", rangeSpec, err)
		}
		if issue == nil || !reflect.DeepEqual(issue.Requirements, map[string]string{"@deepseek-ai/dsh": rangeSpec}) {
			t.Fatalf("range %q = %+v", rangeSpec, issue)
		}
	}
}

func TestPluginCompatibilityRejectsMalformedPeerFields(t *testing.T) {
	for _, value := range []any{nil, []any{}, "bad", 1, false} {
		manifest := pluginFixture(nil)
		manifest["peerDependencies"] = value
		_, err := EvaluatePluginCompatibility(manifest, nil, testPluginRuntime)
		if err == nil || !strings.Contains(err.Error(), "peerDependencies must be an object") {
			t.Fatalf("peerDependencies %#v = %v", value, err)
		}
	}
	for _, name := range []string{"@deepseek-ai/dsh", "@deepseek-ai/dsh-session", "@deepseek-ai/cordis"} {
		for _, value := range []any{nil, []any{}, map[string]any{}, 1, false} {
			_, err := EvaluatePluginCompatibility(pluginFixture(map[string]any{name: value}), nil, testPluginRuntime)
			if err == nil || !strings.Contains(err.Error(), "peerDependencies["+quoteJSON(name)+"] must be a string") {
				t.Fatalf("%s: %#v = %v", name, value, err)
			}
		}
	}
}

func TestPluginCompatibilityRequiresIdentityOnAMismatch(t *testing.T) {
	for _, field := range []string{"name", "version"} {
		for _, value := range []any{nil, "", " ", 3} {
			manifest := map[string]any{
				"name": "@example/plugin", "version": "2.0.0",
				"peerDependencies": map[string]any{"@deepseek-ai/dsh": "^0.2.0"},
			}
			manifest[field] = value
			_, err := EvaluatePluginCompatibility(manifest, nil, testPluginRuntime)
			if err == nil || !strings.Contains(err.Error(), "Plugin manifest "+field+" must be a non-empty string") {
				t.Fatalf("%s = %#v: %v", field, value, err)
			}
		}
	}
}

func TestPluginCompatibilityRejectsAnInvalidRuntimeOrManifest(t *testing.T) {
	if _, err := EvaluatePluginCompatibility(map[string]any{}, nil, "invalid"); err == nil ||
		!strings.Contains(err.Error(), "Invalid dsh runtime version") {
		t.Fatalf("invalid runtime = %v", err)
	}
	if _, err := EvaluatePluginCompatibility([]any{}, nil, testPluginRuntime); err == nil ||
		!strings.Contains(err.Error(), "Plugin manifest must be an object") {
		t.Fatalf("array manifest = %v", err)
	}
}

func TestPluginCompatibilityEnginesDecideAlone(t *testing.T) {
	failingPeers := map[string]any{"@deepseek-ai/dsh": "^0.2.0"}
	passingPeers := map[string]any{"@deepseek-ai/dsh": "*"}
	engines := func(dsh any, peers map[string]any) map[string]any {
		manifest := map[string]any{
			"name": "@example/plugin", "version": "2.0.0",
			"engines": map[string]any{"dsh": dsh}, "peerDependencies": peers,
		}
		return manifest
	}
	for _, rangeSpec := range []string{"^0.1.0", ">=0.1.7-alpha.0", "0.1.x", testPluginRuntime} {
		if issue, err := EvaluatePluginCompatibility(engines(rangeSpec, failingPeers), nil, testPluginRuntime); err != nil || issue != nil {
			t.Fatalf("engines %q = %+v, %v", rangeSpec, issue, err)
		}
	}
	issue, err := EvaluatePluginCompatibility(engines("^0.2.0", passingPeers), nil, testPluginRuntime)
	if err != nil {
		t.Fatal(err)
	}
	if issue == nil || !reflect.DeepEqual(issue.Requirements, map[string]string{"engines.dsh": "^0.2.0"}) {
		t.Fatalf("unsatisfied engines = %+v", issue)
	}
	for _, rangeSpec := range []string{"", " ", "broken", "workspace:^", "workspace:*", "workspace:~"} {
		issue, err := EvaluatePluginCompatibility(engines(rangeSpec, passingPeers), nil, testPluginRuntime)
		if err != nil {
			t.Fatal(err)
		}
		if issue == nil || !reflect.DeepEqual(issue.Requirements, map[string]string{"engines.dsh": rangeSpec}) {
			t.Fatalf("engines %q = %+v", rangeSpec, issue)
		}
	}
	for _, value := range []any{nil, []any{}, "bad", 1, false} {
		manifest := pluginFixture(passingPeers)
		manifest["engines"] = value
		if _, err := EvaluatePluginCompatibility(manifest, nil, testPluginRuntime); err == nil ||
			!strings.Contains(err.Error(), "Plugin manifest engines must be an object") {
			t.Fatalf("engines %#v = %v", value, err)
		}
	}
	for _, value := range []any{nil, []any{}, map[string]any{}, 1, false} {
		manifest := pluginFixture(passingPeers)
		manifest["engines"] = map[string]any{"dsh": value}
		if _, err := EvaluatePluginCompatibility(manifest, nil, testPluginRuntime); err == nil ||
			!strings.Contains(err.Error(), "Plugin manifest engines.dsh must be a string") {
			t.Fatalf("engines.dsh %#v = %v", value, err)
		}
	}
	// An engines object without an own dsh member leaves the peers to decide.
	for _, value := range []any{map[string]any{}, map[string]any{"node": ">=99"}} {
		manifest := pluginFixture(failingPeers)
		manifest["engines"] = value
		issue, err := EvaluatePluginCompatibility(manifest, nil, testPluginRuntime)
		if err != nil || issue == nil || !reflect.DeepEqual(issue.Requirements, map[string]string{"@deepseek-ai/dsh": "^0.2.0"}) {
			t.Fatalf("engines %#v = %+v, %v", value, issue, err)
		}
	}
}

func TestPluginCompatibilityAppliesExactVersionExemptions(t *testing.T) {
	manifest := map[string]any{"name": "@example/plugin", "version": "2.0.0", "engines": map[string]any{"dsh": "^0.2.0"}}
	issue, err := EvaluatePluginCompatibility(manifest, map[string][]string{"@example/plugin@2.0.0": {testPluginRuntime}}, testPluginRuntime)
	if err != nil {
		t.Fatal(err)
	}
	if issue == nil || !issue.Exempted || !reflect.DeepEqual(issue.Requirements, map[string]string{"engines.dsh": "^0.2.0"}) {
		t.Fatalf("exempted engines = %+v", issue)
	}
	incompatible := pluginFixture(map[string]any{"@deepseek-ai/dsh": "^0.2.0"})
	exemptions := map[string][]string{"@example/plugin@2.0.0": {testPluginRuntime}}
	otherVersion := pluginFixture(map[string]any{"@deepseek-ai/dsh": "^0.2.0"})
	otherVersion["version"] = "2.0.1"
	otherName := pluginFixture(map[string]any{"@deepseek-ai/dsh": "^0.2.0"})
	otherName["name"] = "@other/plugin"
	cases := []struct {
		manifest map[string]any
		runtime  string
		want     bool
	}{
		{incompatible, testPluginRuntime, true},
		{otherVersion, testPluginRuntime, false},
		{otherName, testPluginRuntime, false},
		{incompatible, "0.1.7-alpha.2", false},
		{incompatible, testPluginRuntime + "+build", false},
	}
	for _, test := range cases {
		issue, err := EvaluatePluginCompatibility(test.manifest, exemptions, test.runtime)
		if err != nil {
			t.Fatal(err)
		}
		if issue == nil || issue.Exempted != test.want {
			t.Fatalf("%+v on %s = %+v", test.manifest, test.runtime, issue)
		}
	}
	// An exemption value is an exact version, never a range.
	for _, version := range []string{"*", "^0.1.0", "0.1.7", "0.1.7-alpha.2"} {
		issue, err := EvaluatePluginCompatibility(incompatible, map[string][]string{"@example/plugin@2.0.0": {version}}, testPluginRuntime)
		if err != nil {
			t.Fatal(err)
		}
		if issue == nil || issue.Exempted {
			t.Fatalf("exemption %q = %+v", version, issue)
		}
	}
}

func TestPluginCompatibilityWarningRetainsDetailAndRisk(t *testing.T) {
	for _, exempted := range []bool{false, true} {
		got := PluginCompatibilityWarning(&PluginCompatibility{
			Name: "@example/plugin", Version: "2.0.0", RuntimeVersion: testPluginRuntime,
			Requirements: map[string]string{"@deepseek-ai/dsh": "^0.2.0", "@deepseek-ai/dsh-session": "broken"},
			Exempted:     exempted,
		})
		status := "not active"
		if exempted {
			status = "active"
		}
		want := "Plugin @example/plugin@2.0.0 is incompatible with dsh 0.1.7-alpha.1: " +
			`requirements {"@deepseek-ai/dsh":"^0.2.0","@deepseek-ai/dsh-session":"broken"}. ` +
			"Running it may cause crashes or data loss. " +
			"Update the plugin or install a plugin version compatible with this dsh runtime. " +
			"To accept this risk explicitly, grant the exact-version exemption for @example/plugin@2.0.0 on dsh " +
			"0.1.7-alpha.1 with `dsh plugin allow-version` or the plugin manager, then retry the installation " +
			"or restart dsh. Exact-version exemption: " + status + "."
		if got != want {
			t.Fatalf("warning = %q, want %q", got, want)
		}
	}
}
