// The page half of native file drops (HANDOFF D15 deviation 5, DSH
// apps/desktop/src/file-drag.ts): the shell emits `zeokeel:file-drop`, and the
// brand overlay injects the bridge that turns it into a DOM event, because the
// DSH frontend package cannot listen for a Wails event and must stay
// byte-identical.

package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/testenv"
)

// bridgeTag is the only markup the overlay adds for the bridge: an external
// classic script (DSH renders its own `script-src` injection rows the same way,
// so no inline code and no extra Content-Security-Policy authority).
const bridgeTag = `<script src="/zeokeel-file-drop.js"></script>`

func TestRewriteIndexDocumentInjectsTheFileDropBridge(t *testing.T) {
	rewritten := string(RewriteIndexDocument([]byte(dshIndex)))
	if count := strings.Count(rewritten, FileDropScriptPath); count != 1 {
		t.Fatalf("bridge references = %d; want exactly one:\n%s", count, rewritten)
	}
	if !strings.Contains(rewritten, bridgeTag) {
		t.Fatalf("the overlay injected no bridge tag:\n%s", rewritten)
	}
	// Head placement: before the application's module entry, which is deferred
	// and therefore cannot register a listener before this runs.
	bridgeAt := strings.Index(rewritten, FileDropScriptPath)
	entryAt := strings.Index(rewritten, "assets/index-BeE8uOOg.js")
	headAt := strings.Index(rewritten, "<head>")
	if headAt < 0 || bridgeAt < headAt || entryAt < 0 || bridgeAt > entryAt {
		t.Fatalf("bridge placement: head=%d bridge=%d entry=%d\n%s", headAt, bridgeAt, entryAt, rewritten)
	}
	// The Host's own tags stay untouched.
	for _, kept := range []string{
		`<script type="module" crossorigin src="./assets/index-BeE8uOOg.js"></script>`,
		`<link rel="stylesheet" crossorigin href="./assets/index-B-Ft6Qw2.css">`,
	} {
		if !strings.Contains(rewritten, kept) {
			t.Fatalf("the bridge injection dropped host content %q", kept)
		}
	}
	// Idempotent: the second pass adds nothing.
	if twice := string(RewriteIndexDocument([]byte(rewritten))); twice != rewritten {
		t.Fatalf("second overlay changed the document:\n%s\n---\n%s", rewritten, twice)
	}
	if count := strings.Count(rewritten, "<script>"); count != 0 {
		// The fixture has no inline boot tail; the bridge must not add inline
		// code, only the external tag.
		t.Fatalf("inline scripts = %d; the bridge must not add inline code:\n%s", count, rewritten)
	}
}

func TestInjectFileDropBridgeHandlesADocumentWithoutHead(t *testing.T) {
	document := "<body><div id=\"root\"></div></body>"
	injected := InjectFileDropBridge(document)
	if !strings.HasPrefix(injected, bridgeTag) || !strings.HasSuffix(injected, document) {
		t.Fatalf("a headless document was not prefixed with the bridge: %q", injected)
	}
}

func TestShellServesTheFileDropBridge(t *testing.T) {
	upstream := upstreamDouble(t)
	_, base := newShell(t, upstream.URL)
	origin := strings.TrimSuffix(base, "/")
	response, body := fetch(t, origin+FileDropScriptPath, nil)
	if response.StatusCode != 200 {
		t.Fatalf("bridge status = %d", response.StatusCode)
	}
	if got := response.Header.Get("Content-Type"); got != "text/javascript; charset=utf-8" {
		t.Fatalf("bridge content-type = %q", got)
	}
	if got := response.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("bridge cache-control = %q; want no-store", got)
	}
	if body != string(FileDropBridgeJS) {
		t.Fatal("the served bridge is not the embedded asset")
	}
	// The document the shell serves references it.
	_, document := fetch(t, base, nil)
	if !strings.Contains(document, bridgeTag) {
		t.Fatalf("the served document does not reference the bridge:\n%s", document)
	}
}

// runBridge executes the shipped bridge in Node against the DOM harness and
// returns what the page listener observed.
//
// Why not jsdom or Playwright: neither is a dependency of this repository
// (`frontend/node_modules` ships only the published DSH packages, and CI must
// not reach outside it), while `node` is installed by CI (HANDOFF D21). The
// harness therefore executes the real asset in a real JavaScript engine with
// the exact DOM surface the bridge touches — window.dispatchEvent,
// addEventListener, CustomEvent and its legacy initializer — and a page
// listener is the consumer the assertion is about. A real-browser assertion
// would add nothing to the bridge contract and would need Chromium.
func runBridge(t *testing.T, mode string) map[string]json.RawMessage {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		testenv.SkipDependency(t, "node", err)
	}
	bridge := filepath.Join(t.TempDir(), "zeokeel-file-drop.js")
	if err := os.WriteFile(bridge, FileDropBridgeJS, 0o600); err != nil {
		t.Fatal(err)
	}
	harness, err := filepath.Abs(filepath.Join("testdata", "filedrop_harness.mjs"))
	if err != nil {
		t.Fatal(err)
	}
	args := []string{harness, bridge}
	if mode != "" {
		args = append(args, mode)
	}
	command := exec.Command(node, args...)
	command.Env = append(os.Environ(), "NODE_OPTIONS=")
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("running the bridge failed: %v\n%s", err, output)
	}
	var report map[string]json.RawMessage
	if err := json.Unmarshal(output, &report); err != nil {
		t.Fatalf("harness output is not JSON: %v\n%s", err, output)
	}
	return report
}

// dropFiles decodes the `files` array of one observed DOM event.
type dropFiles struct {
	Files []struct {
		Path string `json:"path"`
		Name string `json:"name"`
	} `json:"files"`
}

func TestFileDropBridgeDispatchesTheWindowEvent(t *testing.T) {
	for _, mode := range []string{"", "legacy"} {
		name := "custom-event-constructor"
		if mode == "legacy" {
			name = "legacy-initializer"
		}
		t.Run(name, func(t *testing.T) {
			report := runBridge(t, mode)
			var events []dropFiles
			if err := json.Unmarshal(report["received"], &events); err != nil {
				t.Fatal(err)
			}
			// Two drops were dispatched; the unrelated event and the one
			// without data produced no DOM event.
			if len(events) != 2 {
				t.Fatalf("page listener observed %d events; want 2: %s", len(events), report["received"])
			}
			files := events[0].Files
			if len(files) != 2 {
				t.Fatalf("first drop files = %+v; want the two absolute paths", files)
			}
			if files[0].Path != "/data/zeokeel/a.txt" || files[0].Name != "a.txt" {
				t.Fatalf("first file = %+v", files[0])
			}
			if files[1].Path != "/data/zeokeel/sub/b.txt" || files[1].Name != "b.txt" {
				t.Fatalf("second file = %+v; want the name derived from the path", files[1])
			}
			if len(events[1].Files) != 1 || events[1].Files[0].Path != "/tmp/c.txt" {
				t.Fatalf("second drop = %+v", events[1].Files)
			}
			// The framework's own dispatcher still sees every event, and the
			// rest of window._wails is untouched.
			var previousCalls int
			if err := json.Unmarshal(report["previousCalls"], &previousCalls); err != nil {
				t.Fatal(err)
			}
			if previousCalls != 4 {
				t.Fatalf("previous dispatcher calls = %d; want all four events forwarded", previousCalls)
			}
			for _, key := range []string{"invokePreserved", "bridgeInstalled"} {
				if string(report[key]) != "true" {
					t.Fatalf("%s = %s; want true", key, report[key])
				}
			}
		})
	}
}

func TestFileDropBridgeIsASingleClassicScript(t *testing.T) {
	source := string(FileDropBridgeJS)
	// A classic script: no module syntax, nothing to import, and no closing
	// sequence that would end the element early if it were ever inlined.
	for _, forbidden := range []string{"import ", "export ", "require(", "</script"} {
		if strings.Contains(source, forbidden) {
			t.Fatalf("the bridge contains %q", forbidden)
		}
	}
	if !strings.Contains(source, "zeokeel:file-drop") || !strings.Contains(source, "dispatchWailsEvent") {
		t.Fatalf("the bridge does not implement the drop contract:\n%s", source)
	}
	if len(source) > 8<<10 {
		t.Fatalf("the bridge is %d bytes; it must stay a small injected script", len(source))
	}
}

func TestFileDropPayloadMatchesTheBridgeContract(t *testing.T) {
	files := []DroppedFile{{Path: "/data/zeokeel/a.txt", Name: "a.txt"}}
	// The framework marshals the event as {name, data} (Wails CustomEvent).
	payload, err := json.Marshal(map[string]any{"name": DropEventName, "data": files})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(payload), `"data":[{"path":"/data/zeokeel/a.txt","name":"a.txt"}]`) {
		t.Fatalf("emitted payload = %s; the bridge reads path/name", payload)
	}
	// And the bridge's own contract document mentions both keys.
	source := string(FileDropBridgeJS)
	for _, key := range []string{"entry.path", "entry.name", "'" + DropEventName + "'"} {
		if !strings.Contains(source, key) {
			t.Fatalf("the bridge does not read %q", key)
		}
	}
}

func TestFileDropEventNameMatchesTheBridge(t *testing.T) {
	if !strings.Contains(string(FileDropBridgeJS), "'"+DropEventName+"'") {
		t.Fatalf("the bridge does not listen for %q", DropEventName)
	}
}
