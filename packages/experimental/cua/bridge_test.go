// Port of DSH packages/experimental/cua/tests/bridge.spec.ts and
// tests/api.spec.ts: the program-side object API is DSH's own published
// lib/bridge.js (embedded verbatim), so its specs run under node against
// the materialized bridge (testdata/node holds the translated copies and a
// minimal vitest-compatible runner). Skipped when node is unavailable.

package cua

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runBridgeSpec(t *testing.T, spec string) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not available")
	}
	url, err := BridgeURL()
	if err != nil {
		t.Fatal(err)
	}
	dir, err := filepath.Abs("testdata/node")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, "--experimental-strip-types", "--no-warnings", filepath.Join(dir, spec))
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "CUA_BRIDGE_URL="+url)
	output, err := cmd.CombinedOutput()
	text := string(output)
	if strings.Contains(text, "ERR_UNKNOWN_FILE_EXTENSION") || strings.Contains(text, "--experimental-strip-types is not") {
		t.Skip("node cannot strip TypeScript types: " + text)
	}
	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		if strings.HasPrefix(line, "FAIL ") {
			t.Error(line)
		}
	}
	if err != nil {
		t.Fatalf("%s failed: %v\n%s", spec, err, text)
	}
	t.Log(strings.TrimSpace(text[strings.LastIndex(strings.TrimSpace(text), "\n")+1:]))
}

func TestBridgeSpec(t *testing.T) { runBridgeSpec(t, "bridge.spec.ts") }

func TestObjectAPISpec(t *testing.T) { runBridgeSpec(t, "api.spec.ts") }

func TestBridgeMaterializesWithZod(t *testing.T) {
	path, err := BridgePath()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"bridge.js", "package.json", "node_modules/zod/index.js", "node_modules/zod/package.json"} {
		if _, err := os.Stat(filepath.Join(filepath.Dir(path), filepath.FromSlash(name))); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if url, _ := BridgeURL(); !strings.HasPrefix(url, "file:///") || !strings.HasSuffix(url, "/bridge.js") {
		t.Errorf("bridge URL %q", url)
	}
}
