// Port of DSH snapshots/session/cua-run-code/native-channel.mjs: a native
// byte-stream fixture for CUA program composition.

package cua

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

const fixturePng = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAACXBIWXMAAAPoAAAD6AG1e1JrAAAADElEQVQImWNgZGIGAAAOAAeCcsnOAAAAAElFTkSuQmCC"

type fixtureCall struct {
	ID     string
	Method string
	Params map[string]any
}

type fixtureState struct {
	Count, OpenedChannels, ClosedChannels int
}

type fixturePress struct {
	connection int
	key        string
	appHandle  any
	kind       string
	windowID   any
	mode       string
}

// fixtureControl is one controlled request (DSH `controlNext`).
type fixtureControl struct {
	method              string
	afterDispatch       bool
	waitForCancellation bool
	entered             chan struct{}
	cancelled           chan struct{}
	cancelOnce          sync.Once
	reply               func(nativeErr map[string]any)
	disconnect          func()
}

type nativeFixture struct {
	selectorPid *int

	mu            sync.Mutex
	calls         []fixtureCall
	events        []string
	state         fixtureState
	held          []fixturePress
	controlled    *fixtureControl
	nextHeldClick chan struct{}
}

func newNativeFixture(selectorPid *int) *nativeFixture {
	return &nativeFixture{selectorPid: selectorPid}
}

func (n *nativeFixture) snapshotState() fixtureState {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.state
}

func (n *nativeFixture) snapshotEvents() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]string{}, n.events...)
}

func (n *nativeFixture) snapshotCalls() []fixtureCall {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]fixtureCall(nil), n.calls...)
}

func (n *nativeFixture) heldKeys() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := []string{}
	for _, press := range n.held {
		out = append(out, press.key)
	}
	return out
}

func (n *nativeFixture) pushEvent(event string) {
	n.mu.Lock()
	n.events = append(n.events, event)
	n.mu.Unlock()
}

// holdNextClick withholds the next click reply until the client cancels it.
func (n *nativeFixture) holdNextClick() <-chan struct{} {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.nextHeldClick != nil {
		panic("A fixture click is already held")
	}
	n.nextHeldClick = make(chan struct{})
	return n.nextHeldClick
}

// controlNext withholds the next request of method until reply or disconnect.
func (n *nativeFixture) controlNext(method string, afterDispatch, waitForCancellation bool) *fixtureControl {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.controlled != nil {
		panic("Another request is already controlled")
	}
	control := &fixtureControl{method: method, afterDispatch: afterDispatch, waitForCancellation: waitForCancellation, entered: make(chan struct{}), cancelled: make(chan struct{})}
	n.controlled = control
	return control
}

func (n *nativeFixture) createChannel(cordis.Context, NativeClientConfig) (NativeChannel, error) {
	n.mu.Lock()
	n.state.OpenedChannels++
	connection := n.state.OpenedChannels
	n.mu.Unlock()
	c := &fixtureChannel{fixture: n, connection: connection, done: make(chan struct{})}
	c.stdinR, c.stdinW = io.Pipe()
	c.stdoutR, c.stdoutW = io.Pipe()
	go c.serve()
	return c, nil
}

type fixtureChannel struct {
	fixture    *nativeFixture
	connection int
	stdinR     *io.PipeReader
	stdinW     *io.PipeWriter
	stdoutR    *io.PipeReader
	stdoutW    *io.PipeWriter
	done       chan struct{}
	closeOnce  sync.Once

	// Guarded by fixture.mu.
	acquired          bool
	generation        int
	observed          string
	lastNumberedCount *int
	blockedID         string
	blocked           *fixtureControl
	blockedFinish     func(map[string]any)
	heldCallID        string
}

func (c *fixtureChannel) Stdin() io.Writer      { return c.stdinW }
func (c *fixtureChannel) Stdout() io.Reader     { return c.stdoutR }
func (c *fixtureChannel) Done() <-chan struct{} { return c.done }
func (c *fixtureChannel) Err() error            { return nil }
func (c *fixtureChannel) WaitForClose() error   { <-c.done; return nil }

func (c *fixtureChannel) Close() {
	c.closeOnce.Do(func() {
		n := c.fixture
		n.mu.Lock()
		n.events = append(n.events, "native-close")
		kept := n.held[:0]
		for _, press := range n.held {
			if press.connection != c.connection {
				kept = append(kept, press)
			}
		}
		n.held = kept
		n.state.ClosedChannels++
		n.mu.Unlock()
		_ = c.stdinR.Close()
		_ = c.stdoutW.Close()
		close(c.done)
	})
}

func (c *fixtureChannel) write(value map[string]any) {
	line, _ := json.Marshal(value)
	_, _ = c.stdoutW.Write(append(line, '\n'))
}

func (c *fixtureChannel) heldInputs() []any {
	out := []any{}
	for _, press := range c.fixture.held {
		if press.connection != c.connection {
			continue
		}
		if press.kind == "key" {
			entry := map[string]any{"kind": "key", "key": press.key, "appHandle": press.appHandle}
			if press.windowID == nil {
				entry["mode"] = "application"
			} else {
				entry["windowId"], entry["mode"] = press.windowID, "system"
			}
			out = append(out, entry)
		} else {
			out = append(out, map[string]any{"kind": "mouse", "button": press.key, "appHandle": press.appHandle, "windowId": press.windowID, "mode": press.mode})
		}
	}
	return out
}

// dispatch answers one request; the caller holds fixture.mu.
func (c *fixtureChannel) dispatch(method string, params map[string]any) (any, error) {
	n := c.fixture
	bounds := map[string]any{"x": 40, "y": 60, "width": 320, "height": 200}
	window := map[string]any{"windowId": "7", "appName": "Fixture", "title": "CUA fixture", "bounds": bounds, "isOnScreen": true, "onCurrentSpace": true}
	switch method {
	case "getHeldInputs":
		return c.heldInputs(), nil
	case "releaseHeldInputs":
		released := c.heldInputs()
		for i, j := 0, len(released)-1; i < j; i, j = i+1, j-1 {
			released[i], released[j] = released[j], released[i]
		}
		for index := len(n.held) - 1; index >= 0; index-- {
			if n.held[index].connection == c.connection {
				n.events = append(n.events, n.held[index].key+":up")
				n.held = append(n.held[:index], n.held[index+1:]...)
			}
		}
		return released, nil
	case "getCapabilities":
		return map[string]any{"sessionLocked": false, "permissions": map[string]any{"accessibility": true, "screenRecording": true}}, nil
	case "listApps":
		var pid any
		if n.selectorPid != nil {
			pid = *n.selectorPid
		}
		return []any{map[string]any{"id": "test.fixture", "identity": nil, "name": "Fixture", "isRunning": true, "pid": pid}}, nil
	case "findApps":
		app := map[string]any{"id": "test.fixture", "identity": nil, "displayName": "Fixture", "isRunning": true}
		if n.selectorPid != nil {
			app["pid"] = *n.selectorPid
		}
		return []any{app}, nil
	case "getApp":
		selector, _ := params["selector"].(string)
		if selector != "test.fixture" && (n.selectorPid == nil || selector != strconv.Itoa(*n.selectorPid)) {
			return nil, errors.New("Unknown fixture application selector")
		}
		c.acquired = true
		return map[string]any{"appHandle": "fixture-app", "name": "Fixture", "bundleId": "test.fixture", "running": true,
			"authorization": map[string]any{"id": repeatA(), "name": "Fixture", "executablePath": "/fixture/app", "persistable": true}}, nil
	}
	if !c.acquired || params["appHandle"] != "fixture-app" {
		return nil, errors.New("Acquire the application before using its handle")
	}
	switch method {
	case "sendKeyEvent", "toggleMouse":
		key, _ := params["key"].(string)
		if key == "" {
			key, _ = params["mouseButton"].(string)
		}
		index := -1
		for i, press := range n.held {
			if press.connection == c.connection && press.key == key {
				index = i
				break
			}
		}
		direction, _ := params["direction"].(string)
		if direction == "down" && index < 0 {
			kind, mode := "mouse", "window"
			if method == "sendKeyEvent" {
				kind = "key"
			}
			if system, _ := params["useSystemInput"].(bool); system {
				mode = "system"
			}
			n.held = append(n.held, fixturePress{connection: c.connection, key: key, appHandle: params["appHandle"], kind: kind, windowID: params["windowId"], mode: mode})
		}
		if direction == "up" {
			if index < 0 {
				return nil, errors.New("Input was not held by this connection")
			}
			n.held = append(n.held[:index], n.held[index+1:]...)
		}
		n.events = append(n.events, key+":"+direction)
		return map[string]any{"dispatched": true}, nil
	case "listWindows":
		return []any{window}, nil
	case "getState":
		c.generation++
		c.observed = "fixture-snapshot-" + strconv.Itoa(c.generation)
		count := n.state.Count
		output := fmt.Sprintf("- [0] AXButton \"Increment\"\n- AXStaticText \"Count: %d\"", count)
		showDiff, _ := params["showDiff"].(bool)
		if showDiff || c.lastNumberedCount != nil {
			row := fmt.Sprintf("1 AXStaticText \"Count: %d\"", count)
			target := " for Window: \"CUA fixture\""
			switch {
			case !showDiff || c.lastNumberedCount == nil:
				output = "0 AXButton \"Increment\"\n" + row
			case *c.lastNumberedCount == count:
				output = "There has been no change in the accessibility tree" + target + "."
			default:
				output = "The following is a diff from the previous accessibility tree" + target + ".\n~" + row
			}
			c.lastNumberedCount = &count
		}
		windowID := params["windowId"]
		return map[string]any{"appHandle": "fixture-app", "windowId": windowID, "snapshotId": c.observed,
			"tree": output, "windows": []any{window}, "truncated": false}, nil
	case "click":
		if params["snapshotId"] != c.observed || params["elementId"] != "0" {
			return nil, errors.New("Use the latest Increment element")
		}
		n.state.Count++
		return map[string]any{"dispatched": true}, nil
	case "screenshot":
		return map[string]any{"windowId": params["windowId"], "mimeType": "image/png", "data": fixturePng,
			"pixelWidth": 1, "pixelHeight": 1, "bounds": bounds, "coordinateSpace": "window-points"}, nil
	}
	return nil, errors.New("Unexpected native method: " + method)
}

func repeatA() string {
	out := make([]byte, 64)
	for i := range out {
		out[i] = 'a'
	}
	return string(out)
}

func (c *fixtureChannel) reply(id string, result any, err error) {
	if err != nil {
		// DSH's fixture fails the write; the client sees no reply for it.
		// Reporting a native error keeps the program from waiting forever.
		c.write(map[string]any{"id": id, "error": map[string]any{"code": "FIXTURE_ERROR", "message": err.Error()}})
		return
	}
	c.write(map[string]any{"id": id, "result": result})
}

func (c *fixtureChannel) serve() {
	n := c.fixture
	scanner := bufio.NewScanner(c.stdinR)
	scanner.Buffer(make([]byte, 0, 64*1024), 16<<20)
	for scanner.Scan() {
		var frame struct {
			Type   string         `json:"type"`
			ID     string         `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &frame); err != nil {
			continue
		}
		if frame.Params == nil {
			frame.Params = map[string]any{}
		}
		n.mu.Lock()
		switch {
		case frame.Type == "cancel" && c.blocked != nil && c.blockedID == frame.ID:
			n.events = append(n.events, "native-cancelled")
			control, finish := c.blocked, c.blockedFinish
			n.mu.Unlock()
			control.cancelOnce.Do(func() { close(control.cancelled) })
			if !control.waitForCancellation {
				finish(map[string]any{"code": "NATIVE_CANCELLED", "message": "Fixture input cancelled."})
			}
			continue
		case frame.Type == "cancel" && frame.ID == c.heldCallID && c.heldCallID != "":
			c.heldCallID = ""
			n.events = append(n.events, "native-cancelled")
			n.mu.Unlock()
			c.write(map[string]any{"id": frame.ID, "error": map[string]any{"code": "NATIVE_CANCELLED", "message": "Fixture click cancelled."}})
			continue
		case frame.Type == "cancel":
			// A reply can settle immediately before the caller's cancellation reaches the helper.
			n.mu.Unlock()
			continue
		}
		n.calls = append(n.calls, fixtureCall{ID: frame.ID, Method: frame.Method, Params: frame.Params})
		if control := n.controlled; control != nil && control.method == frame.Method {
			n.controlled = nil
			var early any
			var earlyErr error
			if control.afterDispatch {
				early, earlyErr = c.dispatch(frame.Method, frame.Params)
			}
			id, method, params := frame.ID, frame.Method, frame.Params
			var finishOnce sync.Once
			finish := func(nativeErr map[string]any) {
				finishOnce.Do(func() {
					n.mu.Lock()
					if c.blocked != control {
						n.mu.Unlock()
						return
					}
					c.blocked, c.blockedFinish = nil, nil
					if nativeErr != nil {
						n.mu.Unlock()
						c.write(map[string]any{"id": id, "error": nativeErr})
						return
					}
					result, err := early, earlyErr
					if !control.afterDispatch {
						result, err = c.dispatch(method, params)
					}
					n.mu.Unlock()
					c.reply(id, result, err)
				})
			}
			c.blocked, c.blockedID, c.blockedFinish = control, id, finish
			control.reply = finish
			control.disconnect = func() { _ = c.stdoutW.Close() }
			n.mu.Unlock()
			close(control.entered)
			continue
		}
		if frame.Method == "click" && n.nextHeldClick != nil {
			c.heldCallID = frame.ID
			started := n.nextHeldClick
			n.nextHeldClick = nil
			n.mu.Unlock()
			close(started)
			continue
		}
		result, err := c.dispatch(frame.Method, frame.Params)
		n.mu.Unlock()
		c.reply(frame.ID, result, err)
	}
}
