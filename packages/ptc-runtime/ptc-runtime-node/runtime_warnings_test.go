// Port of the host-relevant part of DSH
// packages/ptc-runtime/ptc-runtime-node/tests/runtime-warnings.spec.ts.
//
// `filterRuntimeWarnings` and `quietRuntimeCall` wrap `process.emitWarning`
// inside the JavaScript child (the embedded bootstrap and the host's
// type-stripping helper). Go has no such emitter, so the host-relevant
// behavior is the one the ported code really runs: the type-stripping helper
// (strip.go) must keep Node's `stripTypeScriptTypes` experimental warning out
// of the child's stderr and out of program output, while still letting other
// warnings through.

package ptcruntimenode

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"
)

// helperWarningFilter extracts the quiet wrapper the stripping helper installs
// (strip.go's `quiet` set plus the `process.emitWarning` replacement).
func helperWarningFilter(t *testing.T) string {
	t.Helper()
	start := strings.Index(stripHelperSource, "const quiet = new Set(")
	end := strings.Index(stripHelperSource, "const lines = createInterface")
	if start < 0 || end <= start {
		t.Fatal("strip helper no longer installs a warning filter")
	}
	return stripHelperSource[start:end]
}

func TestRuntimeWarningsDropTheStrippingWarning(t *testing.T) {
	requireNode(t)
	program := helperWarningFilter(t) + `
process.emitWarning('stripTypeScriptTypes is an experimental feature and might change at any time');
process.emitWarning('vm.USE_MAIN_CONTEXT_DEFAULT_LOADER is an experimental feature and might change at any time');
process.emitWarning('a program warning', 'Warning', 'PROGRAM');
process.emitWarning(new Error('error warning'));
process.stdout.write('done\n');
`
	node, err := LocateNode()
	if err != nil {
		t.Skipf("Node runtime unavailable: %v", err)
	}
	command := exec.Command(node, "--input-type=module", "--eval", program)
	var stderr bytes.Buffer
	command.Stderr = &stderr
	output, err := command.Output()
	if err != nil {
		t.Fatalf("%v: %s", err, stderr.String())
	}
	if string(output) != "done\n" {
		t.Fatalf("%q", output)
	}
	trace := stderr.String()
	for _, warning := range []string{"stripTypeScriptTypes is an experimental feature", "USE_MAIN_CONTEXT_DEFAULT_LOADER is an experimental feature"} {
		if strings.Contains(trace, warning) {
			t.Fatalf("runtime warning leaked: %q", trace)
		}
	}
	// Other warnings still print, with their text and code.
	for _, part := range []string{"a program warning", "PROGRAM", "error warning"} {
		if !strings.Contains(trace, part) {
			t.Fatalf("forwarded warning missing %q: %q", part, trace)
		}
	}
}

func TestRuntimeWarningsMatchTheHostedStripHelper(t *testing.T) {
	if !RUNTIME_WARNINGS["stripTypeScriptTypes is an experimental feature and might change at any time"] {
		t.Fatal("the stripping warning is missing from RUNTIME_WARNINGS")
	}
	if !strings.Contains(stripHelperSource, "stripTypeScriptTypes is an experimental feature and might change at any time") {
		t.Fatal("the strip helper does not suppress its own experimental warning")
	}
	// The startup environment the helper inherits keeps only native names.
	for _, name := range []string{"PATH", "PATHEXT", "SYSTEMROOT", "WINDIR", "TEMP", "TMP"} {
		if !STARTUP_ENVIRONMENT_NAMES[name] {
			t.Fatalf("startup environment name %q is missing", name)
		}
	}
}
