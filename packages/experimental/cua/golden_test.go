// Golden checks: the tool parameter schemas and the native protocol
// document match what DSH 0.2.3-alpha.3's published lib produces
// (testdata generated from @deepseek-ai/dsh-cua lib/protocol.js and
// lib/native-schema.js).

package cua

import (
	"os"
	"testing"
)

func readGolden(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func firstDifference(t *testing.T, name, got, want string) {
	t.Helper()
	for i := range min(len(got), len(want)) {
		if got[i] != want[i] {
			t.Fatalf("%s: first difference at %d:\n got ...%s...\nwant ...%s...", name, i,
				got[max(0, i-120):min(len(got), i+120)], want[max(0, i-120):min(len(want), i+120)])
		}
	}
	t.Fatalf("%s: length %d vs %d", name, len(got), len(want))
}

func TestToolParametersMatchDSH(t *testing.T) {
	for name, schema := range map[string]zodSchema{"request.json": Request, "system-request.json": SystemInputRequest} {
		parameters := toJSONSchema(schema)
		parameters.Set("type", "object")
		if got, want := stringifyJS(parameters), readGolden(t, name); got != want {
			firstDifference(t, name, got, want)
		}
	}
}

func TestNativeProtocolMatchesDSH(t *testing.T) {
	protocol, err := NativeProtocol(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := readGolden(t, "native.json"); protocol.JSON != want {
		firstDifference(t, "native.json", protocol.JSON, want)
	}
}
