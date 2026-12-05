// Go port of the DSH anonymous-script generation tests
// (packages/client/remote-connection/src/anonymous/index.ts plus the public
// data its script embeds). The DOM behaviour of the serialized functions is
// browser code; its host-observable half is the exact script text asserted
// here.

package anonymous

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func recovery() Recovery {
	return Recovery{
		RequestTTLMs: 10_000, MaxRequests: 2, RequestIntervalMs: 100, PollIntervalMs: 200,
		RequestTimeoutMs: 1000, MaxRetries: 3, RetryMaxDelayMs: 1000,
	}
}

func TestRenderPairingScriptSerializesBothFunctionsAndItsData(t *testing.T) {
	script, err := RenderPairingScript(recovery())
	if err != nil {
		t.Fatal(err)
	}
	prefix := "(" + DefinePairingElementScript + ")(" + MountPairingScript + ","
	if !strings.HasPrefix(script, prefix) || !strings.HasSuffix(script, ");") {
		t.Fatalf("script shape: %s", script[:200])
	}
	data := script[len(prefix) : len(script)-len(");")]
	// Four values: locales, method labels, styles, recovery.
	values := splitJSONValues(t, data)
	if len(values) != 4 {
		t.Fatalf("data values: %d", len(values))
	}
	var locales Locales
	if err := json.Unmarshal([]byte(values[0]), &locales); err != nil {
		t.Fatal(err)
	}
	if locales.En.PairTitle != "Pair this device" || locales.Zh.PairTitle != "配对此设备" {
		t.Fatalf("locales: %+v", locales)
	}
	if !strings.HasPrefix(values[0], `{"en":{"pairTitle":`) || !strings.Contains(values[0], `"pairAgain":"Request again"}`) {
		t.Fatalf("locale order: %s", values[0])
	}
	var labels MethodLabels
	if err := json.Unmarshal([]byte(values[1]), &labels); err != nil {
		t.Fatal(err)
	}
	if labels.En != "Request to pair" || labels.Zh != "申请配对" || labels.De != "Kopplung anfordern" {
		t.Fatalf("labels: %+v", labels)
	}
	if !strings.HasPrefix(values[1], `{"en":"Request to pair","zh":"申请配对","de":`) {
		t.Fatalf("label order: %s", values[1])
	}
	var css string
	if err := json.Unmarshal([]byte(values[2]), &css); err != nil {
		t.Fatal(err)
	}
	if css != PairingStyles || !strings.HasPrefix(css, "\ndsh-device-pairing {\n  display: block;") ||
		!strings.HasSuffix(css, "}\n") {
		t.Fatalf("styles: %q", css[:40])
	}
	if values[3] != `{"requestTtlMs":10000,"maxRequests":2,"requestIntervalMs":100,"pollIntervalMs":200,"requestTimeoutMs":1000,"maxRetries":3,"retryMaxDelayMs":1000}` {
		t.Fatalf("recovery: %s", values[3])
	}
}

func TestRenderPairingScriptIsValidJavaScript(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not on PATH; the serialized script cannot be parsed here")
	}
	script, err := RenderPairingScript(recovery())
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	file := dir + "/pairing.js"
	if err := writeFile(file, script); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command(node, "--check", file).CombinedOutput(); err != nil {
		t.Fatalf("node --check: %v\n%s", err, output)
	}
}

func TestPairingLocalesCoverEveryKey(t *testing.T) {
	for _, locale := range []LocaleStrings{PairingLocales.En, PairingLocales.Zh} {
		encoded, err := json.Marshal(locale)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]string
		if err := json.Unmarshal(encoded, &fields); err != nil {
			t.Fatal(err)
		}
		if len(fields) != 19 {
			t.Fatalf("locale keys: %d", len(fields))
		}
		for key, value := range fields {
			if value == "" && key != "pairCancelled" {
				t.Fatalf("empty %s", key)
			}
		}
	}
	if PairingLocales.En.PairRemaining != "Expires in {time}" || PairingLocales.Zh.PairRemaining != "剩余时间：{time}" {
		t.Fatal("countdown placeholder changed")
	}
}

// splitJSONValues splits the top-level comma-separated JSON values of the
// script's data segment.
func splitJSONValues(t *testing.T, data string) []string {
	t.Helper()
	values := []string{}
	depth := 0
	inString := false
	escaped := false
	start := 0
	for index, r := range data {
		switch {
		case escaped:
			escaped = false
		case r == '\\' && inString:
			escaped = true
		case r == '"':
			inString = !inString
		case inString:
		case r == '{' || r == '[':
			depth++
		case r == '}' || r == ']':
			depth--
		case r == ',' && depth == 0:
			values = append(values, data[start:index])
			start = index + 1
		}
	}
	if trimmed := strings.TrimSpace(data[start:]); trimmed != "" {
		values = append(values, trimmed)
	}
	for _, value := range values {
		var parsed any
		if err := json.Unmarshal([]byte(value), &parsed); err != nil {
			t.Fatalf("data value %q: %v", value, err)
		}
	}
	return values
}

func writeFile(path, content string) error {
	return os.WriteFile(path, []byte(content), 0o600)
}
