// Go-only: page operations of the built-in browser MCP server — everything
// the Node-side `chrome-devtools-mcp` tools did through a page session.

package browsermcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// PageInfo is one open page (`list_pages`).
type PageInfo struct {
	Index    int    `json:"index"`
	TargetID string `json:"targetId"`
	Title    string `json:"title"`
	URL      string `json:"url"`
	Selected bool   `json:"selected"`
}

// page is one attached page session.
type page struct {
	targetID  string
	sessionID string
	url       string
	title     string
}

// snapshotNode is one accessibility node captured by `take_snapshot`.
type snapshotNode struct {
	UID   string
	Role  string
	Name  string
	Value string
	// BackendNodeID resolves the node later (`click`, `type_text`).
	BackendNodeID int
	Children      []*snapshotNode
}

// Browser is one browser: its connection, its pages, and the page the tools
// act on.
type Browser struct {
	conn  *Conn
	owned *launched

	mu      sync.Mutex
	pages   map[string]*page
	order   []string
	current string
	// uids maps the latest snapshot's `uid=` labels to backend node ids.
	uids map[string]int
}

// Attach connects to an externally owned browser.
func Attach(ctx context.Context, endpoint string) (*Browser, error) {
	conn, err := Dial(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	browser := newBrowser(conn, nil)
	if err := browser.prepare(ctx); err != nil {
		conn.Close()
		return nil, err
	}
	return browser, nil
}

// Start launches a private browser and connects to it.
func Start(ctx context.Context, options LaunchOptions) (*Browser, error) {
	conn, state, err := Launch(ctx, options)
	if err != nil {
		return nil, err
	}
	browser := newBrowser(conn, state)
	if err := browser.prepare(ctx); err != nil {
		browser.Close()
		return nil, err
	}
	return browser, nil
}

// newBrowser builds the empty page registry of one connection.
func newBrowser(conn *Conn, state *launched) *Browser {
	return &Browser{conn: conn, owned: state, pages: map[string]*page{}, uids: map[string]int{}}
}

// prepare enables target discovery and attaches the first page.
func (b *Browser) prepare(ctx context.Context) error {
	if _, err := b.conn.Call(ctx, "Target.setDiscoverTargets", map[string]any{"discover": true}); err != nil {
		return err
	}
	if _, err := b.Pages(ctx); err != nil {
		return err
	}
	return nil
}

// Close stops the browser when this server owns it.
func (b *Browser) Close() {
	if b.conn != nil {
		_ = b.conn.Close()
	}
	if b.owned != nil {
		b.owned.Stop()
	}
}

// Pages lists the open pages, attaching a session to each.
func (b *Browser) Pages(ctx context.Context) ([]PageInfo, error) {
	raw, err := b.conn.Call(ctx, "Target.getTargets", map[string]any{})
	if err != nil {
		return nil, err
	}
	var result struct {
		TargetInfos []struct {
			TargetID string `json:"targetId"`
			Type     string `json:"type"`
			Title    string `json:"title"`
			URL      string `json:"url"`
			Attached bool   `json:"attached"`
		} `json:"targetInfos"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, err
	}
	entries := []PageInfo{}
	b.mu.Lock()
	live := map[string]bool{}
	for _, target := range result.TargetInfos {
		if target.Type != "page" {
			continue
		}
		live[target.TargetID] = true
		existing := b.pages[target.TargetID]
		if existing == nil {
			sessionID, err := b.attach(ctx, target.TargetID)
			if err != nil {
				b.mu.Unlock()
				return nil, err
			}
			existing = &page{targetID: target.TargetID, sessionID: sessionID}
			b.pages[target.TargetID] = existing
			b.order = append(b.order, target.TargetID)
		}
		existing.title = target.Title
		existing.url = target.URL
	}
	for targetID := range b.pages {
		if !live[targetID] {
			delete(b.pages, targetID)
		}
	}
	order := make([]string, 0, len(b.order))
	for _, targetID := range b.order {
		if _, ok := b.pages[targetID]; ok {
			order = append(order, targetID)
		}
	}
	b.order = order
	if b.current == "" && len(order) > 0 {
		b.current = order[0]
	}
	for index, targetID := range order {
		entry := b.pages[targetID]
		entries = append(entries, PageInfo{Index: index, TargetID: targetID, Title: entry.title, URL: entry.url, Selected: targetID == b.current})
	}
	b.mu.Unlock()
	return entries, nil
}

// attach opens a flat page session.
func (b *Browser) attach(ctx context.Context, targetID string) (string, error) {
	raw, err := b.conn.Call(ctx, "Target.attachToTarget", map[string]any{"targetId": targetID, "flatten": true})
	if err != nil {
		return "", err
	}
	var result struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return "", err
	}
	if result.SessionID == "" {
		return "", fmt.Errorf("page %s did not accept a debugging session", targetID)
	}
	for _, method := range []string{"Page.enable", "Runtime.enable", "DOM.enable"} {
		if _, err := b.conn.CallSession(ctx, result.SessionID, method, map[string]any{}); err != nil {
			return "", err
		}
	}
	return result.SessionID, nil
}

// selected returns the current page and its session, refreshing the page list
// when it is empty.
func (b *Browser) selected(ctx context.Context) (*page, error) {
	b.mu.Lock()
	current := b.current
	entry := b.pages[current]
	b.mu.Unlock()
	if entry != nil {
		return entry, nil
	}
	if _, err := b.Pages(ctx); err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.current == "" {
		return nil, errors.New("no browser page is open")
	}
	return b.pages[b.current], nil
}

// SelectPage selects the page at index.
func (b *Browser) SelectPage(ctx context.Context, index int) (PageInfo, error) {
	pages, err := b.Pages(ctx)
	if err != nil {
		return PageInfo{}, err
	}
	if index < 0 || index >= len(pages) {
		return PageInfo{}, fmt.Errorf("page index %d is out of range (0..%d)", index, len(pages)-1)
	}
	target := pages[index]
	b.mu.Lock()
	b.current = target.TargetID
	b.mu.Unlock()
	if _, err := b.conn.Call(ctx, "Target.activateTarget", map[string]any{"targetId": target.TargetID}); err != nil {
		return PageInfo{}, err
	}
	target.Selected = true
	return target, nil
}

// NewPage opens one page, optionally at url.
func (b *Browser) NewPage(ctx context.Context, url string) (PageInfo, error) {
	if url == "" {
		url = "about:blank"
	}
	raw, err := b.conn.Call(ctx, "Target.createTarget", map[string]any{"url": url})
	if err != nil {
		return PageInfo{}, err
	}
	var created struct {
		TargetID string `json:"targetId"`
	}
	if err := json.Unmarshal(raw, &created); err != nil {
		return PageInfo{}, err
	}
	pages, err := b.Pages(ctx)
	if err != nil {
		return PageInfo{}, err
	}
	for _, entry := range pages {
		if entry.TargetID == created.TargetID {
			b.mu.Lock()
			b.current = created.TargetID
			b.mu.Unlock()
			entry.Selected = true
			return entry, nil
		}
	}
	return PageInfo{TargetID: created.TargetID, URL: url, Selected: true}, nil
}

// ClosePage closes the page at index.
func (b *Browser) ClosePage(ctx context.Context, index int) error {
	pages, err := b.Pages(ctx)
	if err != nil {
		return err
	}
	if index < 0 || index >= len(pages) {
		return fmt.Errorf("page index %d is out of range (0..%d)", index, len(pages)-1)
	}
	target := pages[index]
	if _, err := b.conn.Call(ctx, "Target.closeTarget", map[string]any{"targetId": target.TargetID}); err != nil {
		return err
	}
	b.mu.Lock()
	delete(b.pages, target.TargetID)
	if b.current == target.TargetID {
		b.current = ""
	}
	b.mu.Unlock()
	return nil
}

// Navigate loads url in the selected page and waits for the document.
func (b *Browser) Navigate(ctx context.Context, url string, timeout time.Duration) (string, error) {
	entry, err := b.selected(ctx)
	if err != nil {
		return "", err
	}
	raw, err := b.conn.CallSession(ctx, entry.sessionID, "Page.navigate", map[string]any{"url": url})
	if err != nil {
		return "", err
	}
	var result struct {
		ErrorText string `json:"errorText"`
	}
	if err := json.Unmarshal(raw, &result); err == nil && result.ErrorText != "" {
		return "", errors.New(result.ErrorText)
	}
	if err := b.waitForLoad(ctx, entry, timeout); err != nil {
		return "", err
	}
	return url, nil
}

// waitForLoad waits until the document reached `complete`.
func (b *Browser) waitForLoad(ctx context.Context, entry *page, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		value, err := b.evaluateValue(ctx, entry, "document.readyState")
		if err == nil && value == "complete" {
			return nil
		}
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-time.After(25 * time.Millisecond):
		}
	}
	return fmt.Errorf("the page did not finish loading within %s", timeout)
}

// Reload reloads the selected page.
func (b *Browser) Reload(ctx context.Context, timeout time.Duration) error {
	entry, err := b.selected(ctx)
	if err != nil {
		return err
	}
	if _, err := b.conn.CallSession(ctx, entry.sessionID, "Page.reload", map[string]any{}); err != nil {
		return err
	}
	return b.waitForLoad(ctx, entry, timeout)
}

// History moves the selected page back or forward by `delta` entries.
func (b *Browser) History(ctx context.Context, delta int, timeout time.Duration) error {
	entry, err := b.selected(ctx)
	if err != nil {
		return err
	}
	raw, err := b.conn.CallSession(ctx, entry.sessionID, "Page.getNavigationHistory", map[string]any{})
	if err != nil {
		return err
	}
	var history struct {
		CurrentIndex int `json:"currentIndex"`
		Entries      []struct {
			ID int `json:"id"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(raw, &history); err != nil {
		return err
	}
	target := history.CurrentIndex + delta
	if target < 0 || target >= len(history.Entries) {
		return errors.New("the browser has no further history entry")
	}
	if _, err := b.conn.CallSession(ctx, entry.sessionID, "Page.navigateToHistoryEntry",
		map[string]any{"entryId": history.Entries[target].ID}); err != nil {
		return err
	}
	return b.waitForLoad(ctx, entry, timeout)
}

// Evaluate runs one script in the selected page and returns its JSON value.
func (b *Browser) Evaluate(ctx context.Context, script string) (json.RawMessage, error) {
	entry, err := b.selected(ctx)
	if err != nil {
		return nil, err
	}
	raw, err := b.conn.CallSession(ctx, entry.sessionID, "Runtime.evaluate", map[string]any{
		"expression": script, "awaitPromise": true, "returnByValue": true,
	})
	if err != nil {
		return nil, err
	}
	var outcome struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text      string `json:"text"`
			Exception *struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(raw, &outcome); err != nil {
		return nil, err
	}
	if outcome.ExceptionDetails != nil {
		message := outcome.ExceptionDetails.Text
		if outcome.ExceptionDetails.Exception != nil && outcome.ExceptionDetails.Exception.Description != "" {
			message = outcome.ExceptionDetails.Exception.Description
		}
		return nil, errors.New(message)
	}
	if len(outcome.Result.Value) == 0 {
		return json.RawMessage("null"), nil
	}
	return outcome.Result.Value, nil
}

// evaluateValue reads one script result as a string.
func (b *Browser) evaluateValue(ctx context.Context, entry *page, script string) (string, error) {
	raw, err := b.conn.CallSession(ctx, entry.sessionID, "Runtime.evaluate", map[string]any{
		"expression": script, "returnByValue": true,
	})
	if err != nil {
		return "", err
	}
	var outcome struct {
		Result struct {
			Value any `json:"value"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &outcome); err != nil {
		return "", err
	}
	value, _ := outcome.Result.Value.(string)
	return value, nil
}

// Screenshot captures the selected page as base64 PNG.
func (b *Browser) Screenshot(ctx context.Context, fullPage bool) (string, error) {
	entry, err := b.selected(ctx)
	if err != nil {
		return "", err
	}
	params := map[string]any{"format": "png"}
	if fullPage {
		params["captureBeyondViewport"] = true
	}
	raw, err := b.conn.CallSession(ctx, entry.sessionID, "Page.captureScreenshot", params)
	if err != nil {
		return "", err
	}
	var result struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return "", err
	}
	if result.Data == "" {
		return "", errors.New("the browser returned no screenshot")
	}
	return result.Data, nil
}

// WaitFor waits until one of texts appears in the page, or until timeout.
func (b *Browser) WaitFor(ctx context.Context, texts []string, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if len(texts) == 0 {
			return nil
		}
		value, err := b.evaluateValue(ctx, mustSelected(b), "document.body ? document.body.innerText : ''")
		if err == nil {
			for _, text := range texts {
				if text != "" && strings.Contains(value, text) {
					return nil
				}
			}
		}
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-time.After(50 * time.Millisecond):
		}
	}
	return fmt.Errorf("none of the expected texts appeared within %s", timeout)
}

// mustSelected reads the current page without a refresh; WaitFor has already
// selected one.
func mustSelected(b *Browser) *page {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.pages[b.current]
}

// Snapshot captures the accessibility tree and returns its text form plus the
// `uid=` labels the other tools accept.
func (b *Browser) Snapshot(ctx context.Context) (string, error) {
	entry, err := b.selected(ctx)
	if err != nil {
		return "", err
	}
	if _, err := b.conn.CallSession(ctx, entry.sessionID, "Accessibility.enable", map[string]any{}); err != nil {
		return "", err
	}
	raw, err := b.conn.CallSession(ctx, entry.sessionID, "Accessibility.getFullAXTree", map[string]any{})
	if err != nil {
		return "", err
	}
	var tree struct {
		Nodes []struct {
			NodeID           string                 `json:"nodeId"`
			Ignored          bool                   `json:"ignored"`
			Role             struct{ Value string } `json:"role"`
			Name             struct{ Value string } `json:"name"`
			Value            *struct{ Value any }   `json:"value"`
			BackendDOMNodeID int                    `json:"backendDOMNodeId"`
			ChildIDs         []string               `json:"childIds"`
		} `json:"nodes"`
	}
	if err := json.Unmarshal(raw, &tree); err != nil {
		return "", err
	}
	byID := map[string]*snapshotNode{}
	order := []string{}
	children := map[string][]string{}
	for _, node := range tree.Nodes {
		if node.Ignored || node.Role.Value == "" {
			continue
		}
		entry := &snapshotNode{Role: node.Role.Value, Name: node.Name.Value, BackendNodeID: node.BackendDOMNodeID}
		if node.Value != nil {
			entry.Value = stringifyValue(node.Value.Value)
		}
		byID[node.NodeID] = entry
		order = append(order, node.NodeID)
		for _, child := range node.ChildIDs {
			children[node.NodeID] = append(children[node.NodeID], child)
		}
	}
	var roots []*snapshotNode
	for _, id := range order {
		node := byID[id]
		parented := false
		for parentID, childIDs := range children {
			for _, child := range childIDs {
				if child == id {
					if parent, ok := byID[parentID]; ok {
						parent.Children = append(parent.Children, node)
						parented = true
					}
				}
			}
		}
		if !parented {
			roots = append(roots, node)
		}
	}
	b.mu.Lock()
	b.uids = map[string]int{}
	b.mu.Unlock()
	var builder strings.Builder
	next := 0
	var render func(nodes []*snapshotNode, depth int)
	render = func(nodes []*snapshotNode, depth int) {
		for _, node := range nodes {
			next++
			uid := fmt.Sprintf("%d_%d", 1, next)
			if node.BackendNodeID > 0 {
				b.mu.Lock()
				b.uids[uid] = node.BackendNodeID
				b.mu.Unlock()
			}
			builder.WriteString(strings.Repeat("  ", depth))
			builder.WriteString("uid=" + uid + " " + node.Role)
			if node.Name != "" {
				builder.WriteString(" " + jsonQuote(node.Name))
			}
			if node.Value != "" {
				builder.WriteString(" value=" + jsonQuote(node.Value))
			}
			builder.WriteString("\n")
			render(node.Children, depth+1)
		}
	}
	render(roots, 0)
	if builder.Len() == 0 {
		return "(empty accessibility tree)\n", nil
	}
	return builder.String(), nil
}

// stringifyValue renders one accessibility value.
func stringifyValue(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case float64:
		if typed == float64(int64(typed)) {
			return fmt.Sprintf("%d", int64(typed))
		}
		return fmt.Sprintf("%v", typed)
	default:
		raw, err := json.Marshal(typed)
		if err != nil {
			return fmt.Sprint(typed)
		}
		return string(raw)
	}
}

// jsonQuote renders one JSON string (DSH's tool text uses JSON quoting).
func jsonQuote(value string) string {
	raw, err := json.Marshal(value)
	if err != nil {
		return "\"" + value + "\""
	}
	return string(raw)
}

// Click clicks the element with the given `uid` (or the CSS selector).
func (b *Browser) Click(ctx context.Context, uid, selector string) error {
	entry, err := b.selected(ctx)
	if err != nil {
		return err
	}
	backendID, err := b.resolveNode(ctx, entry, uid, selector)
	if err != nil {
		return err
	}
	raw, err := b.conn.CallSession(ctx, entry.sessionID, "DOM.getBoxModel", map[string]any{"backendNodeId": backendID})
	if err == nil {
		var box struct {
			Model struct {
				Content []float64 `json:"content"`
			} `json:"model"`
		}
		if json.Unmarshal(raw, &box) == nil && len(box.Model.Content) == 8 {
			x := (box.Model.Content[0] + box.Model.Content[2] + box.Model.Content[4] + box.Model.Content[6]) / 4
			y := (box.Model.Content[1] + box.Model.Content[3] + box.Model.Content[5] + box.Model.Content[7]) / 4
			for _, kind := range []string{"mousePressed", "mouseReleased"} {
				if _, err := b.conn.CallSession(ctx, entry.sessionID, "Input.dispatchMouseEvent", map[string]any{
					"type": kind, "x": x, "y": y, "button": "left", "clickCount": 1,
				}); err != nil {
					return err
				}
			}
			return nil
		}
	}
	// A node without a box model (a hidden control) is clicked through the DOM.
	return b.callOnNode(ctx, entry, backendID, "function() { this.click() }")
}

// TypeText types text into the element with the given uid, or into the focused
// element when uid is empty.
func (b *Browser) TypeText(ctx context.Context, text, uid, selector string) error {
	entry, err := b.selected(ctx)
	if err != nil {
		return err
	}
	if uid != "" || selector != "" {
		backendID, err := b.resolveNode(ctx, entry, uid, selector)
		if err != nil {
			return err
		}
		if _, err := b.conn.CallSession(ctx, entry.sessionID, "DOM.focus", map[string]any{"backendNodeId": backendID}); err != nil {
			return err
		}
	}
	_, err = b.conn.CallSession(ctx, entry.sessionID, "Input.insertText", map[string]any{"text": text})
	return err
}

// resolveNode resolves a snapshot uid or a CSS selector to a backend node id.
func (b *Browser) resolveNode(ctx context.Context, entry *page, uid, selector string) (int, error) {
	if uid == "" && selector == "" {
		return 0, errors.New("either uid or selector is required")
	}
	if uid != "" {
		b.mu.Lock()
		backendID, ok := b.uids[uid]
		b.mu.Unlock()
		if !ok || backendID == 0 {
			return 0, fmt.Errorf("uid %q is not part of the latest snapshot", uid)
		}
		return backendID, nil
	}
	raw, err := b.conn.CallSession(ctx, entry.sessionID, "Runtime.evaluate", map[string]any{
		"expression": "document.querySelector(" + jsonQuote(selector) + ")", "returnByValue": false,
	})
	if err != nil {
		return 0, err
	}
	var outcome struct {
		Result struct {
			ObjectID string `json:"objectId"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &outcome); err != nil {
		return 0, err
	}
	if outcome.Result.ObjectID == "" {
		return 0, fmt.Errorf("no element matches the selector %q", selector)
	}
	raw, err = b.conn.CallSession(ctx, entry.sessionID, "DOM.requestNode", map[string]any{"objectId": outcome.Result.ObjectID})
	if err != nil {
		return 0, err
	}
	var resolved struct {
		NodeID int `json:"nodeId"`
	}
	if err := json.Unmarshal(raw, &resolved); err != nil {
		return 0, err
	}
	raw, err = b.conn.CallSession(ctx, entry.sessionID, "DOM.describeNode", map[string]any{"nodeId": resolved.NodeID})
	if err != nil {
		return 0, err
	}
	var described struct {
		Node struct {
			BackendNodeID int `json:"backendNodeId"`
		} `json:"node"`
	}
	if err := json.Unmarshal(raw, &described); err != nil {
		return 0, err
	}
	return described.Node.BackendNodeID, nil
}

// callOnNode runs one function with the node as `this`.
func (b *Browser) callOnNode(ctx context.Context, entry *page, backendID int, function string) error {
	raw, err := b.conn.CallSession(ctx, entry.sessionID, "DOM.resolveNode", map[string]any{"backendNodeId": backendID})
	if err != nil {
		return err
	}
	var resolved struct {
		Object struct {
			ObjectID string `json:"objectId"`
		} `json:"object"`
	}
	if err := json.Unmarshal(raw, &resolved); err != nil {
		return err
	}
	_, err = b.conn.CallSession(ctx, entry.sessionID, "Runtime.callFunctionOn", map[string]any{
		"objectId": resolved.Object.ObjectID, "functionDeclaration": function,
	})
	return err
}
