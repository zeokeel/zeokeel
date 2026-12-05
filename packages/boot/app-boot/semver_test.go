// Go-only tests: the npm `semver` subset used by plugin-compatibility.ts,
// checked against values recorded from semver 7.8.5 with
// `{ includePrerelease: true }` (tools: node -e with the installed package).

package appboot

import "testing"

// The runtime version this build targets, spelled exactly as
// `getDshRuntimeVersion()` reports it.
const testRuntimeVersion = "0.2.3-alpha.3"

func TestSemverSatisfiesMatchesNodeSemverWithIncludePrerelease(t *testing.T) {
	cases := []struct {
		runtime string
		ranging string
		want    bool
	}{
		{testRuntimeVersion, "<0.0.0", false},
		{testRuntimeVersion, "^9.0.0", false},
		{testRuntimeVersion, "^0.2.0", true},
		{testRuntimeVersion, "0.2.3-alpha.3", true},
		{testRuntimeVersion, "0.2.3", false},
		{testRuntimeVersion, "~0.2.0", true},
		{testRuntimeVersion, "~0.2", true},
		{testRuntimeVersion, "^0.2", true},
		{testRuntimeVersion, "*", true},
		{testRuntimeVersion, ">=0.2.3", false},
		{testRuntimeVersion, "<0.3.0", true},
		{testRuntimeVersion, ">=0.2.0 <0.3.0", true},
		{testRuntimeVersion, "0.1.0 - 0.3.0", true},
		{testRuntimeVersion, "0.2.x", true},
		{testRuntimeVersion, "0.x", true},
		{testRuntimeVersion, "x", true},
		{testRuntimeVersion, "<=0.2", true},
		{testRuntimeVersion, "<0.2", false},
		{testRuntimeVersion, ">0.2", false},
		{testRuntimeVersion, "", true},
		{testRuntimeVersion, "^0.0.3", false},
		{testRuntimeVersion, "^0.0", false},
		{testRuntimeVersion, "^1.2.3", false},
		{testRuntimeVersion, "^0", true},
		{testRuntimeVersion, "1.2.3 - 2", false},
		{testRuntimeVersion, "0.2.3 - 0.2.4", true},
		{testRuntimeVersion, "^0.2.3-alpha.1", true},
		{testRuntimeVersion, "~0.2.3-alpha.1", true},
		{testRuntimeVersion, "<0.0.0-0", false},
		{testRuntimeVersion, "^0.2.3 || ^9.0.0", false},
		{testRuntimeVersion, "0.2.2", false},
		{testRuntimeVersion, "0.2.4", false},
		{testRuntimeVersion, "0.3.0", false},
		{testRuntimeVersion, "0.2.3-beta", false},
		// Workspace ranges never reach semver: plugin-compatibility maps the
		// peer forms to the runtime version and leaves other workspace ranges
		// unmet, so an invalid range is unmet here too.
		{testRuntimeVersion, "workspace:^", false},
		{testRuntimeVersion, "9.9.9", false},
	}
	for _, test := range cases {
		if got := SemverSatisfies(test.runtime, test.ranging); got != test.want {
			t.Errorf("SemverSatisfies(%q, %q) = %v, want %v", test.runtime, test.ranging, got, test.want)
		}
	}
}

func TestSemverSatisfiesOrdersPrereleasesLikeNodeSemver(t *testing.T) {
	cases := []struct {
		version string
		ranging string
		want    bool
	}{
		{"1.2.3-alpha.1", ">=1.2.3-alpha.0", true},
		{"1.2.3-alpha.1", "<1.2.3-alpha.2", true},
		{"1.2.3-alpha.10", ">1.2.3-alpha.2", true},
		{"1.2.3-alpha", ">1.2.3-alpha.1", false},
		{"1.2.3-beta", ">1.2.3-alpha", true},
		{"1.3.0-alpha", "<1.3.0", true},
		{"1.3.0-alpha", "~1.2.3", false},
		{"2.0.0-0", "^1.2.3", false},
	}
	for _, test := range cases {
		if got := SemverSatisfies(test.version, test.ranging); got != test.want {
			t.Errorf("SemverSatisfies(%q, %q) = %v, want %v", test.version, test.ranging, got, test.want)
		}
	}
}

func TestSemverValidAcceptsOnlyCanonicalSpellings(t *testing.T) {
	cases := []struct {
		value string
		want  bool
	}{
		{"0.2.3-alpha.3", true},
		{"1.2.3", true},
		{"1.2.3+build.5", true},
		{"1.2.3-rc.1+build", true},
		{"v1.2.3", false},
		{"1.2", false},
		{"01.2.3", false},
		{"1.2.3-01", false},
		{" 1.2.3", false},
		{"1.2.3.4", false},
		{"", false},
	}
	for _, test := range cases {
		if got := SemverValid(test.value); got != test.want {
			t.Errorf("SemverValid(%q) = %v, want %v", test.value, got, test.want)
		}
	}
}
