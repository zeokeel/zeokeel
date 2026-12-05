// Test-only: a fake Chrome DevTools Protocol browser. The provider's page
// layer is the real `internal/browsermcp` client; this stand-in replaces only
// Chromium (`internal/browsermcp`'s own fake CDP is package-internal, and DSH's
// fixtures replace `@browserbasehq/stagehand`'s browser the same way).

package browserusestagehandnative

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/coder/websocket"
)

// fixturePNGBase64 is a valid one-pixel PNG (the same bytes DSH's fixture uses).
const fixturePNGBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAACXBIWXMAAAPoAAAD6AG1e1JrAAAADElEQVQImWNgZGIGAAAOAAeCcsnOAAAAAElFTkSuQmCC"

// fixtureBody is the fake page's body text.
const fixtureBody = "Fixture heading"

// fakeTarget is one fake browser tab.
type fakeTarget struct {
	targetID string
	url      string
	title    string
	body     string
	backend  map[string]int // nodeId → backendDOMNodeId
}

// fakeCDP is one fake browser: its tabs, recorded interactions, and the
// WebSocket server that answers CDP commands.
type fakeCDP struct {
	t      *testing.T
	server *httptest.Server

	mu          sync.Mutex
	targets     []*fakeTarget
	sessions    map[string]*fakeTarget
	nextTarget  int
	nextSession int
	commands    []string
	navigations []string
	clicks      []int
	typed       []string
	evaluated   []string
	screenshots int
	connections int
	readyState  string
	// failures maps a CDP method to an error message it should report.
	failures map[string]string
}

// newFakeCDP starts one fake browser with a single `about:blank` tab.
func newFakeCDP(t *testing.T) *fakeCDP {
	t.Helper()
	fake := &fakeCDP{
		t:          t,
		sessions:   map[string]*fakeTarget{},
		readyState: "complete",
		failures:   map[string]string{},
	}
	fake.addTarget("about:blank", "Fixture page")
	mux := http.NewServeMux()
	mux.HandleFunc("/json/version", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		endpoint := "ws://" + r.Host + "/devtools/browser"
		_ = json.NewEncoder(w).Encode(map[string]string{"webSocketDebuggerUrl": endpoint})
	})
	mux.HandleFunc("/devtools/browser", fake.serveWebSocket)
	fake.server = httptest.NewServer(mux)
	t.Cleanup(fake.server.Close)
	return fake
}

// Endpoint is the browser's HTTP debugging endpoint.
func (f *fakeCDP) Endpoint() string { return f.server.URL }

// addTarget appends one tab.
func (f *fakeCDP) addTarget(url, title string) *fakeTarget {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextTarget++
	target := &fakeTarget{
		targetID: "target-" + itoa(f.nextTarget),
		url:      url,
		title:    title,
		body:     fixtureBody,
		backend:  map[string]int{"1": 30, "2": 31, "3": 32},
	}
	f.targets = append(f.targets, target)
	return target
}

// urls lists the tab URLs in order.
func (f *fakeCDP) urls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	urls := make([]string, 0, len(f.targets))
	for _, target := range f.targets {
		urls = append(urls, target.url)
	}
	return urls
}

// connectionCount is how many CDP connections the browser accepted.
func (f *fakeCDP) connectionCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.connections
}

// saw reports whether one CDP method reached the browser.
func (f *fakeCDP) saw(method string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, recorded := range f.commands {
		if recorded == method {
			return true
		}
	}
	return false
}

// serveWebSocket answers one CDP connection.
func (f *fakeCDP) serveWebSocket(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	f.mu.Lock()
	f.connections++
	f.mu.Unlock()
	defer conn.Close(websocket.StatusNormalClosure, "closed")
	for {
		_, data, err := conn.Read(r.Context())
		if err != nil {
			return
		}
		var frame struct {
			ID        int64           `json:"id"`
			Method    string          `json:"method"`
			Params    json.RawMessage `json:"params"`
			SessionID string          `json:"sessionId"`
		}
		if err := json.Unmarshal(data, &frame); err != nil {
			continue
		}
		result, cdpError := f.dispatch(frame.Method, frame.SessionID, frame.Params)
		answer := map[string]any{"id": frame.ID}
		if cdpError != "" {
			answer["error"] = map[string]any{"code": -32000, "message": cdpError}
		} else {
			answer["result"] = result
		}
		encoded, err := json.Marshal(answer)
		if err != nil {
			continue
		}
		if err := conn.Write(r.Context(), websocket.MessageText, encoded); err != nil {
			return
		}
	}
}

// dispatch answers one CDP command.
func (f *fakeCDP) dispatch(method, sessionID string, params json.RawMessage) (any, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.commands = append(f.commands, method)
	if message, failed := f.failures[method]; failed {
		return nil, message
	}
	target := f.sessions[sessionID]
	switch method {
	case "Target.setDiscoverTargets":
		return map[string]any{}, ""
	case "Target.getTargets":
		infos := make([]any, 0, len(f.targets))
		for _, entry := range f.targets {
			infos = append(infos, map[string]any{
				"targetId": entry.targetID, "type": "page", "title": entry.title,
				"url": entry.url, "attached": true,
			})
		}
		return map[string]any{"targetInfos": infos}, ""
	case "Target.attachToTarget":
		var request struct {
			TargetID string `json:"targetId"`
		}
		_ = json.Unmarshal(params, &request)
		for _, entry := range f.targets {
			if entry.targetID != request.TargetID {
				continue
			}
			f.nextSession++
			session := "session-" + itoa(f.nextSession)
			f.sessions[session] = entry
			return map[string]any{"sessionId": session}, ""
		}
		return nil, "No target with given id found"
	case "Target.activateTarget", "Page.enable", "Runtime.enable", "DOM.enable",
		"Accessibility.enable", "Page.reload", "DOM.focus", "Input.dispatchMouseEvent":
		if method == "Input.dispatchMouseEvent" {
			var request struct {
				X float64 `json:"x"`
				Y float64 `json:"y"`
			}
			_ = json.Unmarshal(params, &request)
			f.clicks = append(f.clicks, int(request.X))
		}
		return map[string]any{}, ""
	case "Target.createTarget":
		var request struct {
			URL string `json:"url"`
		}
		_ = json.Unmarshal(params, &request)
		entry := &fakeTarget{
			targetID: "target-" + itoa(f.nextTarget+1), url: request.URL, title: "Fixture page",
			body: fixtureBody, backend: map[string]int{"1": 30, "2": 31, "3": 32},
		}
		f.nextTarget++
		f.targets = append(f.targets, entry)
		return map[string]any{"targetId": entry.targetID}, ""
	case "Target.closeTarget":
		var request struct {
			TargetID string `json:"targetId"`
		}
		_ = json.Unmarshal(params, &request)
		kept := make([]*fakeTarget, 0, len(f.targets))
		for _, entry := range f.targets {
			if entry.targetID != request.TargetID {
				kept = append(kept, entry)
			}
		}
		f.targets = kept
		return map[string]any{"success": true}, ""
	case "Page.navigate":
		if target == nil {
			return nil, "No session"
		}
		var request struct {
			URL string `json:"url"`
		}
		_ = json.Unmarshal(params, &request)
		target.url = request.URL
		f.navigations = append(f.navigations, request.URL)
		return map[string]any{"frameId": "frame-1"}, ""
	case "Runtime.evaluate":
		var request struct {
			Expression string `json:"expression"`
		}
		_ = json.Unmarshal(params, &request)
		f.evaluated = append(f.evaluated, request.Expression)
		if strings.Contains(request.Expression, "readyState") {
			return map[string]any{"result": map[string]any{"type": "string", "value": f.readyState}}, ""
		}
		body := ""
		if target != nil {
			body = target.body
		}
		return map[string]any{"result": map[string]any{"type": "string", "value": body}}, ""
	case "Runtime.callFunctionOn":
		return map[string]any{"result": map[string]any{"type": "undefined"}}, ""
	case "Page.captureScreenshot":
		f.screenshots++
		return map[string]any{"data": fixturePNGBase64}, ""
	case "Accessibility.getFullAXTree":
		return map[string]any{"nodes": fakeAccessibilityTree()}, ""
	case "DOM.getBoxModel":
		return map[string]any{"model": map[string]any{"content": []float64{4, 4, 12, 4, 12, 12, 4, 12}}}, ""
	case "DOM.resolveNode":
		return map[string]any{"object": map[string]any{"objectId": "node-object"}}, ""
	case "Input.insertText":
		var request struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(params, &request)
		f.typed = append(f.typed, request.Text)
		return map[string]any{}, ""
	}
	return map[string]any{}, ""
}

// fakeAccessibilityTree is one deterministic accessibility tree: a root, a
// heading, and a button carrying a backend node id.
func fakeAccessibilityTree() []any {
	return []any{
		map[string]any{"nodeId": "1", "role": map[string]any{"value": "RootWebArea"},
			"name": map[string]any{"value": "Fixture page"}, "childIds": []string{"2", "3"},
			"backendDOMNodeId": 30},
		map[string]any{"nodeId": "2", "role": map[string]any{"value": "heading"},
			"name": map[string]any{"value": fixtureBody}, "backendDOMNodeId": 31},
		map[string]any{"nodeId": "3", "role": map[string]any{"value": "button"},
			"name": map[string]any{"value": "Click fixture"}, "backendDOMNodeId": 32},
	}
}

// itoa renders one small non-negative integer.
func itoa(value int) string { return strconv.Itoa(value) }
