// Go-only tests: the built-in browser MCP server over a real stdio-shaped
// JSON-RPC exchange, driven against a fake CDP upstream that answers fixed
// JSON. The DSH packages these replace are covered by the providers' own
// tests; the real-Chromium journey is gated on ZEOKEEL_CHROMIUM (no browser is
// installed on the CI hosts).

package browsermcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// fakeCDP is one Chromium stand-in: `/json/version` plus a WebSocket that
// answers every CDP command with a fixed result.
type fakeCDP struct {
	server *httptest.Server

	mu       sync.Mutex
	received []fakeCommand
}

// fakeCommand is one observed CDP command.
type fakeCommand struct {
	ID        int64
	SessionID string
	Method    string
	Params    json.RawMessage
}

// newFakeCDP starts the stand-in.
func newFakeCDP(t *testing.T) *fakeCDP {
	t.Helper()
	fake := &fakeCDP{}
	mux := http.NewServeMux()
	mux.HandleFunc("/json/version", func(w http.ResponseWriter, r *http.Request) {
		wsURL := "ws" + strings.TrimPrefix(fake.server.URL, "http") + "/devtools/browser/fake"
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"Browser":              "FakeChromium/1.0",
			"webSocketDebuggerUrl": wsURL,
		})
	})
	mux.HandleFunc("/devtools/browser/fake", func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: []string{"*"}})
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "done")
		for {
			_, data, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			var command struct {
				ID        int64           `json:"id"`
				Method    string          `json:"method"`
				Params    json.RawMessage `json:"params"`
				SessionID string          `json:"sessionId"`
			}
			if err := json.Unmarshal(data, &command); err != nil {
				continue
			}
			fake.mu.Lock()
			fake.received = append(fake.received, fakeCommand{ID: command.ID, SessionID: command.SessionID, Method: command.Method, Params: command.Params})
			fake.mu.Unlock()
			result := fake.result(command.Method, command.Params)
			frame, _ := json.Marshal(map[string]any{"id": command.ID, "result": result})
			if err := conn.Write(r.Context(), websocket.MessageText, frame); err != nil {
				return
			}
		}
	})
	fake.server = httptest.NewServer(mux)
	t.Cleanup(fake.server.Close)
	return fake
}

// Endpoint is the HTTP debugging endpoint of the stand-in.
func (f *fakeCDP) Endpoint() string { return f.server.URL }

// result answers one CDP command.
func (f *fakeCDP) result(method string, params json.RawMessage) any {
	switch method {
	case "Target.setDiscoverTargets", "Page.enable", "Runtime.enable", "DOM.enable",
		"Accessibility.enable", "Page.reload", "Page.navigateToHistoryEntry",
		"Input.dispatchMouseEvent", "Input.insertText", "Target.activateTarget",
		"DOM.focus":
		return map[string]any{}
	case "Target.getTargets":
		return map[string]any{"targetInfos": []any{
			map[string]any{"targetId": "page-1", "type": "page", "title": "Fixture", "url": "http://127.0.0.1:1/", "attached": false},
		}}
	case "Target.attachToTarget":
		return map[string]any{"sessionId": "session-1"}
	case "Target.createTarget":
		return map[string]any{"targetId": "page-2"}
	case "Target.closeTarget":
		return map[string]any{"success": true}
	case "Page.navigate":
		return map[string]any{"frameId": "frame-1"}
	case "Page.getNavigationHistory":
		return map[string]any{"currentIndex": 1, "entries": []any{
			map[string]any{"id": 1, "url": "http://127.0.0.1:1/one"},
			map[string]any{"id": 2, "url": "http://127.0.0.1:1/two"},
			map[string]any{"id": 3, "url": "http://127.0.0.1:1/three"},
		}}
	case "Page.captureScreenshot":
		return map[string]any{"data": "iVBORw0KGgoAAAANSUhEUg=="}
	case "Runtime.evaluate":
		var request struct {
			Expression string `json:"expression"`
		}
		_ = json.Unmarshal(params, &request)
		if strings.Contains(request.Expression, "readyState") {
			return map[string]any{"result": map[string]any{"value": "complete"}}
		}
		if strings.Contains(request.Expression, "innerText") {
			return map[string]any{"result": map[string]any{"value": "Hello fixture page"}}
		}
		if strings.Contains(request.Expression, "querySelector") {
			return map[string]any{"result": map[string]any{"objectId": "object-1"}}
		}
		return map[string]any{"result": map[string]any{"value": 42, "type": "number"}}
	case "DOM.requestNode":
		return map[string]any{"nodeId": 7}
	case "DOM.describeNode":
		return map[string]any{"node": map[string]any{"backendNodeId": 11}}
	case "DOM.getBoxModel":
		return map[string]any{"model": map[string]any{"content": []float64{10, 20, 110, 20, 110, 60, 10, 60}}}
	case "DOM.resolveNode":
		return map[string]any{"object": map[string]any{"objectId": "object-node"}}
	case "Runtime.callFunctionOn":
		return map[string]any{"result": map[string]any{"value": nil}}
	case "Accessibility.getFullAXTree":
		return map[string]any{"nodes": []any{
			map[string]any{"nodeId": "1", "role": map[string]any{"value": "RootWebArea"},
				"name": map[string]any{"value": "Fixture"}, "backendDOMNodeId": 1, "childIds": []any{"2", "3"}},
			map[string]any{"nodeId": "2", "role": map[string]any{"value": "heading"},
				"name": map[string]any{"value": "Fixture heading"}, "backendDOMNodeId": 2, "childIds": []any{}},
			map[string]any{"nodeId": "3", "role": map[string]any{"value": "button"},
				"name": map[string]any{"value": "Press me"}, "backendDOMNodeId": 3, "childIds": []any{}},
		}}
	}
	return map[string]any{}
}

// commands returns the observed CDP commands.
func (f *fakeCDP) commands() []fakeCommand {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeCommand(nil), f.received...)
}

// sawMethod reports whether one CDP method was called.
func (f *fakeCDP) sawMethod(method string) bool {
	for _, command := range f.commands() {
		if command.Method == method {
			return true
		}
	}
	return false
}

// runner drives one server over pipes so a test can send one request at a time
// and read its answer, as an MCP client does.
type runner struct {
	input  *io.PipeWriter
	output *bufio.Reader
	done   chan error
}

// newRunner starts one server.
func newRunner(t *testing.T, options Options) *runner {
	t.Helper()
	inReader, inWriter := io.Pipe()
	outReader, outWriter := io.Pipe()
	server := NewServer(options)
	done := make(chan error, 1)
	go func() { done <- server.Serve(inReader, outWriter) }()
	t.Cleanup(func() {
		_ = inWriter.Close()
		_ = outWriter.Close()
	})
	return &runner{input: inWriter, output: bufio.NewReader(outReader), done: done}
}

// send writes one request and reads its answer.
func (r *runner) send(t *testing.T, payload string) frame {
	t.Helper()
	if _, err := io.WriteString(r.input, payload+"\n"); err != nil {
		t.Fatalf("write: %v", err)
	}
	line, err := r.output.ReadString('\n')
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	decoded := frame{}
	if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &decoded); err != nil {
		t.Fatalf("frame %q: %v", line, err)
	}
	return decoded
}

// notify writes one notification (no answer is read).
func (r *runner) notify(t *testing.T, payload string) {
	t.Helper()
	if _, err := io.WriteString(r.input, payload+"\n"); err != nil {
		t.Fatalf("write: %v", err)
	}
}

// frame is one JSON-RPC frame the server wrote.
type frame map[string]any

// session runs one server over in-memory pipes and collects its frames.
type session struct {
	server *Server
	input  *strings.Reader
	output *strings.Builder
	mu     sync.Mutex
	frames []frame
}

// startServer serves lines and returns the written frames.
func startServer(t *testing.T, options Options, lines []string) []frame {
	t.Helper()
	input := strings.NewReader(strings.Join(lines, "\n") + "\n")
	var output strings.Builder
	server := NewServer(options)
	if err := server.Serve(input, &output); err != nil {
		t.Fatalf("serve: %v", err)
	}
	frames := []frame{}
	for _, line := range strings.Split(strings.TrimSpace(output.String()), "\n") {
		if line == "" {
			continue
		}
		decoded := frame{}
		if err := json.Unmarshal([]byte(line), &decoded); err != nil {
			t.Fatalf("frame %q: %v", line, err)
		}
		frames = append(frames, decoded)
	}
	return frames
}

// byID finds one answered frame.
func byID(frames []frame, id float64) frame {
	for _, candidate := range frames {
		if value, ok := candidate["id"].(float64); ok && value == id {
			return candidate
		}
	}
	return nil
}

// resultText reads one tool result's first text block.
func resultText(t *testing.T, answered frame) string {
	t.Helper()
	result, ok := answered["result"].(map[string]any)
	if !ok {
		t.Fatalf("frame %v has no result", answered)
	}
	content, _ := result["content"].([]any)
	if len(content) == 0 {
		return ""
	}
	block, _ := content[0].(map[string]any)
	text, _ := block["text"].(string)
	return text
}

// isError reads one tool result's `isError`.
func isError(answered frame) bool {
	result, _ := answered["result"].(map[string]any)
	value, _ := result["isError"].(bool)
	return value
}

func TestParseArgsAcceptsBothUpstreamShapes(t *testing.T) {
	options, err := ParseArgs([]string{"--no-usage-statistics", "--isolated", "--headless=true", "--executable-path", "/custom/chrome"})
	if err != nil {
		t.Fatal(err)
	}
	if !options.Headless || !options.Isolated || options.ExecutablePath != "/custom/chrome" || options.Endpoint != "" {
		t.Fatalf("chrome-devtools launch = %+v", options)
	}
	options, err = ParseArgs([]string{"--no-usage-statistics", "--ws-endpoint", "wss://browser.example/devtools/browser/id"})
	if err != nil || options.Endpoint != "wss://browser.example/devtools/browser/id" {
		t.Fatalf("ws attach = %+v, %v", options, err)
	}
	options, err = ParseArgs([]string{"--browser", "chromium", "--isolated", "--cdp-endpoint", "http://127.0.0.1:9222"})
	if err != nil || options.Endpoint != "http://127.0.0.1:9222" || !options.Isolated {
		t.Fatalf("playwright attach = %+v, %v", options, err)
	}
	options, err = ParseArgs([]string{"--dialect", "playwright", "--browser", "chromium", "--headless=false"})
	if err != nil || options.Dialect != DialectPlaywright || options.Headless {
		t.Fatalf("playwright headed = %+v, %v", options, err)
	}
	if _, err := ParseArgs([]string{"--unsupported"}); err == nil {
		t.Fatal("an unsupported option was accepted")
	}
}

func TestServerServesInitializeAndBothCatalogs(t *testing.T) {
	frames := startServer(t, Options{Dialect: DialectChromeDevTools}, []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/unknown"}`,
	})
	initialize := byID(frames, 1)
	if initialize == nil {
		t.Fatalf("no initialize answer: %v", frames)
	}
	handshake, _ := initialize["result"].(map[string]any)
	if handshake["protocolVersion"] != "2025-06-18" {
		t.Fatalf("protocol = %v", handshake["protocolVersion"])
	}
	capabilities, _ := handshake["capabilities"].(map[string]any)
	if _, ok := capabilities["tools"]; !ok {
		t.Fatalf("capabilities = %v", capabilities)
	}
	serverInfo, _ := handshake["serverInfo"].(map[string]any)
	if serverInfo["name"] != ServerName {
		t.Fatalf("serverInfo = %v", serverInfo)
	}
	listing := byID(frames, 2)
	tools, _ := listing["result"].(map[string]any)["tools"].([]any)
	names := map[string]bool{}
	for _, entry := range tools {
		tool, _ := entry.(map[string]any)
		name, _ := tool["name"].(string)
		names[name] = true
		if tool["inputSchema"] == nil {
			t.Fatalf("tool %q has no input schema", name)
		}
	}
	for _, want := range []string{"navigate_page", "click", "type_text", "take_snapshot", "evaluate_script",
		"take_screenshot", "wait_for", "new_page", "list_pages", "select_page", "close_page", "go_back", "go_forward", "reload"} {
		if !names[want] {
			t.Fatalf("the catalog is missing %q: %v", want, names)
		}
	}
	if ping := byID(frames, 3); ping == nil || ping["result"] == nil {
		t.Fatalf("ping = %v", ping)
	}
	unknown := byID(frames, 4)
	errorBody, _ := unknown["error"].(map[string]any)
	if errorBody["code"] != float64(CodeMethodNotFound) {
		t.Fatalf("unknown method = %v", unknown)
	}

	playwright := startServer(t, Options{Dialect: DialectPlaywright}, []string{`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`})
	playwrightTools, _ := byID(playwright, 1)["result"].(map[string]any)["tools"].([]any)
	playwrightNames := map[string]bool{}
	for _, entry := range playwrightTools {
		tool, _ := entry.(map[string]any)
		name, _ := tool["name"].(string)
		playwrightNames[name] = true
	}
	for _, want := range []string{"browser_navigate", "browser_click", "browser_type", "browser_snapshot",
		"browser_evaluate", "browser_take_screenshot", "browser_wait_for", "browser_tabs", "browser_close"} {
		if !playwrightNames[want] {
			t.Fatalf("the Playwright catalog is missing %q: %v", want, playwrightNames)
		}
	}
	if playwrightNames["navigate_page"] {
		t.Fatal("the Playwright dialect serves the chrome-devtools names")
	}
}

func TestServerCallsToolsThroughTheFakeBrowser(t *testing.T) {
	fake := newFakeCDP(t)
	client := newRunner(t, Options{Dialect: DialectChromeDevTools, Endpoint: fake.Endpoint()})
	if answered := client.send(t, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`); answered["result"] == nil {
		t.Fatalf("initialize = %v", answered)
	}
	client.notify(t, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if text := resultText(t, client.send(t, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_pages","arguments":{}}}`)); !strings.Contains(text, "Fixture") {
		t.Fatalf("list_pages = %q", text)
	}
	if text := resultText(t, client.send(t, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"navigate_page","arguments":{"url":"http://127.0.0.1:1/page"}}}`)); !strings.Contains(text, "http://127.0.0.1:1/page") {
		t.Fatalf("navigate_page = %q", text)
	}
	snapshot := resultText(t, client.send(t, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"take_snapshot","arguments":{}}}`))
	for _, want := range []string{"uid=1_1 RootWebArea", "heading", "button", "Press me"} {
		if !strings.Contains(snapshot, want) {
			t.Fatalf("snapshot %q is missing %q", snapshot, want)
		}
	}
	// The snapshot's third node is the button; `click` resolves its uid.
	clickID := "1_3"
	if !strings.Contains(snapshot, "uid="+clickID+" button") {
		t.Fatalf("snapshot %q does not label the button %s", snapshot, clickID)
	}
	if text := resultText(t, client.send(t, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"click","arguments":{"uid":"`+clickID+`"}}}`)); text != "Clicked" {
		t.Fatalf("click = %q", text)
	}
	if !fake.sawMethod("DOM.getBoxModel") || !fake.sawMethod("Input.dispatchMouseEvent") {
		t.Fatal("click did not reach the browser")
	}
	if text := resultText(t, client.send(t, `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"type_text","arguments":{"text":"hello","uid":"`+clickID+`"}}}`)); text != "Typed" {
		t.Fatalf("type_text = %q", text)
	}
	if text := resultText(t, client.send(t, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"evaluate_script","arguments":{"function":"1+41"}}}`)); text != "42" {
		t.Fatalf("evaluate_script = %q", text)
	}
	if text := resultText(t, client.send(t, `{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"take_screenshot","arguments":{}}}`)); !strings.HasPrefix(text, "iVBORw0KGgo") {
		t.Fatalf("take_screenshot = %q", text)
	}
	if answered := client.send(t, `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"wait_for","arguments":{"text":["Hello"]}}}`); isError(answered) {
		t.Fatalf("wait_for = %v", answered)
	}
	for id, name := range map[int]string{10: "go_back", 11: "reload", 12: "new_page"} {
		payload := `{"jsonrpc":"2.0","id":` + strconv.Itoa(id) + `,"method":"tools/call","params":{"name":"` + name + `","arguments":{}}}`
		if answered := client.send(t, payload); isError(answered) {
			t.Fatalf("%s = %v", name, answered)
		}
	}
	for _, command := range fake.commands() {
		if command.Method == "Page.enable" || command.Method == "Runtime.evaluate" {
			if command.SessionID == "" {
				t.Fatalf("%s ran outside a page session", command.Method)
			}
		}
	}
}

func TestServerReportsToolAndParameterFailures(t *testing.T) {
	fake := newFakeCDP(t)
	client := newRunner(t, Options{Dialect: DialectChromeDevTools, Endpoint: fake.Endpoint()})
	unknown := client.send(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"no_such_tool","arguments":{}}}`)
	if !isError(unknown) || !strings.Contains(resultText(t, unknown), "unknown tool") {
		t.Fatalf("unknown tool = %v", unknown)
	}
	params := client.send(t, `{"jsonrpc":"2.0","id":2,"method":"tools/call"}`)
	errorBody, _ := params["error"].(map[string]any)
	if errorBody["code"] != float64(CodeInvalidParams) {
		t.Fatalf("missing params = %v", params)
	}
	if answered := client.send(t, `{"jsonrpc":"2.0","id":3,"method":"tools/unsupported"}`); func() bool {
		body, _ := answered["error"].(map[string]any)
		return body["code"] == float64(CodeMethodNotFound)
	}() == false {
		t.Fatalf("unknown method = %v", answered)
	}
	missingURL := client.send(t, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"navigate_page","arguments":{}}}`)
	if !isError(missingURL) || !strings.Contains(resultText(t, missingURL), "url") {
		t.Fatalf("missing url = %v", missingURL)
	}
	if answered := client.send(t, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"click","arguments":{"uid":"9_9"}}}`); !isError(answered) {
		t.Fatalf("a stale uid was accepted: %v", answered)
	}
}

// TestServerCancelledRequestIsNotAnswered covers the cancellation frame
// semantics: a request cancelled while it runs is never answered (the MCP
// SDK's behaviour), its work stops, and later requests still run.
func TestServerCancelledRequestIsNotAnswered(t *testing.T) {
	fake := newFakeCDP(t)
	client := newRunner(t, Options{Dialect: DialectChromeDevTools, Endpoint: fake.Endpoint()})
	// `wait_for` polls the page until the text appears, so it stays in flight
	// long enough to be cancelled.
	if _, err := io.WriteString(client.input, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"wait_for","arguments":{"text":["never present"],"timeout":30000}}}`+"\n"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for !fake.sawMethod("Runtime.evaluate") && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !fake.sawMethod("Runtime.evaluate") {
		t.Fatal("the cancelled tool never started")
	}
	client.notify(t, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1,"reason":"test"}}`)
	answered := client.send(t, `{"jsonrpc":"2.0","id":2,"method":"ping"}`)
	if answered["result"] == nil {
		t.Fatalf("the follow-up request was not answered: %v", answered)
	}
	if id, ok := answered["id"].(float64); !ok || id != 2 {
		t.Fatalf("the cancelled request was answered: %v", answered)
	}
}

// TestServerCancelledRequestIsNotAnswered asserts `notifications/cancelled`
// semantics: the cancelled request never receives a frame, and later requests
// still do.
func TestBrowsersStartOnlyWhenAToolNeedsOne(t *testing.T) {
	frames := startServer(t, Options{Dialect: DialectChromeDevTools, ExecutablePath: "/definitely/not/a/browser"}, []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_pages","arguments":{}}}`,
	})
	if byID(frames, 1) == nil {
		t.Fatal("initialize needed a browser")
	}
	failure := byID(frames, 2)
	if !isError(failure) || !strings.Contains(resultText(t, failure), "cannot be found") {
		t.Fatalf("a missing browser = %v", failure)
	}
}

func TestDialReportsAnUnreachableEndpoint(t *testing.T) {
	_, err := Dial(context.Background(), "http://127.0.0.1:1")
	if err == nil || !strings.Contains(err.Error(), "not reachable") {
		t.Fatalf("unreachable endpoint = %v", err)
	}
	if _, err := Dial(context.Background(), "file:///tmp/browser"); err == nil {
		t.Fatal("a non-HTTP endpoint was accepted")
	}
}

func TestResolvePrefersConfigurationThenNodeThenTheBuiltin(t *testing.T) {
	launcher, err := Resolve(KindChromeDevTools, DialectChromeDevTools, []string{"--isolated"}, map[string]string{
		EnvCommand: "/usr/local/bin/chrome-devtools-mcp",
		EnvEntry:   "/opt/mcp/server.js",
	})
	if err != nil {
		t.Fatal(err)
	}
	if launcher.Backend != BackendConfigured || launcher.Command != "/usr/local/bin/chrome-devtools-mcp" {
		t.Fatalf("configured launcher = %+v", launcher)
	}
	if strings.Join(launcher.Args, " ") != "/opt/mcp/server.js --isolated" {
		t.Fatalf("configured args = %v", launcher.Args)
	}
	builtin, err := Resolve(KindPlaywright, DialectPlaywright, []string{"--browser", "chromium"}, map[string]string{
		EnvModules: "/nonexistent/node_modules",
		EnvNode:    "definitely-not-a-node-executable",
	})
	if err != nil {
		t.Fatalf("builtin fallback = %v", err)
	}
	if builtin.Backend != BackendBuiltin || len(builtin.Args) < 3 || builtin.Args[0] != Subcommand {
		t.Fatalf("builtin launcher = %+v", builtin)
	}
	if builtin.Args[1] != "--dialect" || builtin.Args[2] != string(DialectPlaywright) {
		t.Fatalf("builtin argv = %v", builtin.Args)
	}
}

// TestRealChromiumJourney is the gated real-browser case: it needs Chromium,
// which the CI hosts do not have.
func TestRealChromiumJourney(t *testing.T) {
	executable := firstNonEmpty(envOr("ZEOKEEL_CHROMIUM", ""), envOr("ZEOKEEL_BROWSER_EXECUTABLE", ""))
	if executable == "" {
		t.Skip("real Chromium journey: set ZEOKEEL_CHROMIUM to run it")
	}
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<!doctype html><title>Browser fixture</title><h1>Browser integration works</h1><button>Press me</button>`)
	}))
	defer fixture.Close()
	frames := startServer(t, Options{Dialect: DialectChromeDevTools, Headless: true, Isolated: true, ExecutablePath: executable}, []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"navigate_page","arguments":{"url":%q}}}`, fixture.URL+"/journey"),
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"take_snapshot","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"evaluate_script","arguments":{"function":"document.title"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"take_screenshot","arguments":{}}}`,
	})
	if text := resultText(t, byID(frames, 4)); !strings.Contains(text, "Browser fixture") {
		t.Fatalf("evaluate_script = %q", text)
	}
	if snapshot := resultText(t, byID(frames, 3)); !strings.Contains(snapshot, "Browser integration works") {
		t.Fatalf("snapshot = %q", snapshot)
	}
	if screenshot := resultText(t, byID(frames, 5)); len(screenshot) < 100 {
		t.Fatalf("screenshot = %q", screenshot)
	}
}

// envOr reads one environment default.
func envOr(name, fallback string) string {
	if value := lookupEnv(name); value != "" {
		return value
	}
	return fallback
}

// firstNonEmpty returns the first non-empty value.
func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// lookupEnv reads one environment variable.
func lookupEnv(name string) string { return os.Getenv(name) }

// TestHiddenCommandServesTheBuiltinEntryPoint covers the `__browser-mcp`
// subcommand the providers fall back to: argv parsing, the MCP handshake over
// the passed streams, and the exit code.
func TestHiddenCommandServesTheBuiltinEntryPoint(t *testing.T) {
	var out strings.Builder
	if code, handled := HiddenCommand([]string{"other"}, strings.NewReader(""), &out, &strings.Builder{}); handled || code != 0 {
		t.Fatalf("an unrelated argv was handled: %d, %v", code, handled)
	}
	input := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}` + "\n")
	code, handled := HiddenCommand([]string{Subcommand, "--dialect", "playwright", "--headless=false"}, input, &out, &strings.Builder{})
	if !handled || code != 0 {
		t.Fatalf("subcommand = %d, %v", code, handled)
	}
	if !strings.Contains(out.String(), `"protocolVersion":"2025-06-18"`) {
		t.Fatalf("handshake frame = %q", out.String())
	}
	var stderr strings.Builder
	code, handled = HiddenCommand([]string{Subcommand, "--bogus"}, strings.NewReader(""), &out, &stderr)
	if !handled || code != 2 || !strings.Contains(stderr.String(), "not supported") {
		t.Fatalf("bad option = %d, %v, %q", code, handled, stderr.String())
	}
}
