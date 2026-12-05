//go:build unix

// Port of DSH packages/experimental/cua-macos/tests/loader-composition.spec.ts:
// the real Loader mounts the production rows (llm, session, projection,
// system prompt, tools, native tool registry, agents, agent loop,
// attachments, computer use and this provider) and the real shared-native
// transport connects over the real `/tmp/dsh-cua-<uid>/<key>.sock`. Only the
// desktop and the model are fixtures.
//
// DSH launches `native-helper.mjs`, which daemonizes a shared server. Go's
// subprocess-local tracks the launched process range (a cgroup scope on
// Linux), so a detached helper would keep the launcher's range open; the
// fixture `subprocess` row instead starts the same deterministic shared
// helper in process when the launcher runs `--ensure-shared`. DSH drives the
// retained-object API (`createCuaApi`) in the test process; Go issues the
// same `cua` tool calls that API makes (the facade itself runs through PTC in
// packages/experimental/cua run_code_composition_test.go).

package cuamacos

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	attachmentlocal "github.com/zeokeel/zeokeel/packages/attachment/attachment-local"
	computeruse "github.com/zeokeel/zeokeel/packages/computer-use/computer-use"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	agentloop "github.com/zeokeel/zeokeel/packages/core/agent-loop"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	tooltestkit "github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
	cordisloader "github.com/zeokeel/zeokeel/third_party/loader"
)

// compositionCalls are the model's native operations (DSH `calls`).
var compositionCalls = []map[string]any{
	{"method": "getCapabilities", "params": map[string]any{}},
	{"method": "getApp", "params": map[string]any{"selector": "test.fixture"}},
	{"method": "getState", "params": map[string]any{"appHandle": "fixture-app", "windowId": "7"}},
	{"method": "click", "params": map[string]any{"appHandle": "fixture-app", "snapshotId": "fixture-snapshot-1", "elementId": "0", "holdMs": 800}},
	{"method": "getState", "params": map[string]any{"appHandle": "fixture-app", "windowId": "7"}},
	{"method": "screenshot", "params": map[string]any{"appHandle": "fixture-app", "windowId": "7"}},
}

// visualModel answers each request with the next native operation (DSH
// `VisualModel`).
type visualModel struct {
	mu       sync.Mutex
	requests []*llm.GenerateOptions
}

func (m *visualModel) Stream(options *llm.GenerateOptions) llm.ChunkStream {
	m.mu.Lock()
	index := len(m.requests)
	m.requests = append(m.requests, options)
	m.mu.Unlock()
	return func(yield func(llm.StreamChunk, error) bool) {
		if index < len(compositionCalls) {
			arguments, _ := json.Marshal(compositionCalls[index])
			call := llm.ToolCallBlock(llm.ToolCallID(fmt.Sprintf("native-%d", index+1)), "cua", string(arguments))
			for _, chunk := range []llm.StreamChunk{llm.BlockStartChunk(0, llm.BlockToolCall), llm.BlockEndChunk(0, call),
				llm.FinishChunk(llm.FinishReason{Kind: llm.FinishToolCalls}, nil)} {
				if !yield(chunk, nil) {
					return
				}
			}
			return
		}
		text := "Observed Count: 1 in the fixture window."
		for _, chunk := range []llm.StreamChunk{llm.BlockStartChunk(0, llm.BlockText), llm.BlockEndChunk(0, llm.TextBlock(text)),
			llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil)} {
			if !yield(chunk, nil) {
				return
			}
		}
	}
}

func (m *visualModel) ResolveModel(_ context.Context, provider, model string) (llm.LlmResolvedModelInfo, error) {
	return llm.LlmResolvedModelInfo{Provider: provider, ID: model, Name: model, InputModalities: []llm.ModelModality{llm.ModalityText, llm.ModalityImage}}, nil
}

func (m *visualModel) recorded() []*llm.GenerateOptions {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]*llm.GenerateOptions(nil), m.requests...)
}

// helperEvent is one audit line of the shared helper (DSH `AuditEvent`).
type helperEvent struct {
	event     string
	pid       int
	method    string
	requestID string
	params    map[string]any
	count     int
}

// fixtureHost is the deterministic shared native substitute (DSH
// `native-helper.mjs`): one server per started process, shared application
// state across its connections, exit when its last client leaves.
type fixtureHost struct {
	mu      sync.Mutex
	events  []helperEvent
	nextPID int
	live    map[string]*fixtureServer
	wg      sync.WaitGroup
}

type fixtureServer struct {
	host       *fixtureHost
	pid        int
	socketPath string
	listener   net.Listener
	sockets    map[net.Conn]bool
	connection int
	hadClient  bool
	exited     bool
	count      int
	// frontPID and frontWindowID are the shared foreground record.
	frontPID      int
	frontWindowID string
}

func (h *fixtureHost) record(event helperEvent) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.events = append(h.events, event)
}

func (h *fixtureHost) read() []helperEvent {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]helperEvent(nil), h.events...)
}

func (h *fixtureHost) filter(kind string) []helperEvent {
	var out []helperEvent
	for _, event := range h.read() {
		if event.event == kind {
			out = append(out, event)
		}
	}
	return out
}

// waitCount waits for the helper to record exactly n events of one kind.
func (h *fixtureHost) waitCount(t *testing.T, kind string, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(h.filter(kind)) != n {
		if time.Now().After(deadline) {
			t.Fatalf("%s events: %d, want %d", kind, len(h.filter(kind)), n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// ensure is the `--ensure-shared` launcher: it starts a server unless one
// already serves the runtime key, then reports success.
func (h *fixtureHost) ensure(argv []string) error {
	argument := func(name string) string {
		for i, value := range argv {
			if value == name && i+1 < len(argv) {
				return argv[i+1]
			}
		}
		return ""
	}
	key, directory := argument("--runtime-key"), argument("--runtime-directory")
	h.mu.Lock()
	defer h.mu.Unlock()
	if server := h.live[key]; server != nil && !server.exited {
		return nil
	}
	socketPath := filepath.Join(directory, key+".sock")
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		return err
	}
	h.nextPID++
	server := &fixtureServer{host: h, pid: 1000 + h.nextPID, socketPath: socketPath, listener: listener, sockets: map[net.Conn]bool{}, frontPID: 42, frontWindowID: "99"}
	h.live[key] = server
	h.events = append(h.events, helperEvent{event: "start", pid: server.pid})
	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			h.mu.Lock()
			server.sockets[conn] = true
			server.connection++
			connection := server.connection
			h.mu.Unlock()
			h.wg.Add(1)
			go func() {
				defer h.wg.Done()
				server.serve(conn, key, connection)
			}()
		}
	}()
	return nil
}

// stop closes every remaining server (test cleanup).
func (h *fixtureHost) stop() {
	h.mu.Lock()
	var conns []net.Conn
	for _, server := range h.live {
		if !server.exited {
			server.exited = true
			_ = server.listener.Close()
			_ = os.Remove(server.socketPath)
		}
		for conn := range server.sockets {
			conns = append(conns, conn)
		}
	}
	h.mu.Unlock()
	for _, conn := range conns {
		_ = conn.Close()
	}
	h.wg.Wait()
}

func (s *fixtureServer) serve(conn net.Conn, key string, connection int) {
	h := s.host
	reader := bufio.NewReader(conn)
	connected := false
	scope := "fixture"
	if connection != 1 {
		scope = fmt.Sprintf("fixture-%d", connection)
	}
	app := &fixtureApplication{server: s, scope: scope, snapshots: map[string]fixtureSnapshot{}}
	release := func() {
		h.mu.Lock()
		if !s.sockets[conn] {
			h.mu.Unlock()
			return
		}
		delete(s.sockets, conn)
		if connected {
			h.events = append(h.events, helperEvent{event: "disconnect", pid: s.pid})
		}
		if len(s.sockets) == 0 && s.hadClient && !s.exited {
			s.exited = true
			_ = s.listener.Close()
			_ = os.Remove(s.socketPath)
			h.events = append(h.events, helperEvent{event: "exit", pid: s.pid})
		}
		h.mu.Unlock()
		_ = conn.Close()
	}
	defer release()
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		var request map[string]any
		if json.Unmarshal([]byte(line), &request) != nil {
			return
		}
		if !connected {
			if request["type"] != "hello" || request["protocol"] != 1.0 || request["runtimeKey"] != key {
				return
			}
			connected = true
			h.mu.Lock()
			s.hadClient = true
			h.events = append(h.events, helperEvent{event: "connect", pid: s.pid})
			h.mu.Unlock()
			ready, _ := json.Marshal(map[string]any{"type": "ready", "protocol": 1, "runtimeKey": key, "pid": s.pid, "instanceId": fmt.Sprintf("instance-%d", s.pid)})
			if _, err := conn.Write(append(ready, '\n')); err != nil {
				return
			}
			continue
		}
		if request["type"] == "cancel" {
			continue
		}
		id, _ := request["id"].(string)
		method, _ := request["method"].(string)
		params, _ := request["params"].(map[string]any)
		result, failure := app.call(id, method, params)
		var reply map[string]any
		if failure != nil {
			reply = map[string]any{"id": id, "error": map[string]any{"code": failure.code, "message": failure.message}}
		} else {
			reply = map[string]any{"id": id, "result": result}
		}
		raw, _ := json.Marshal(reply)
		if _, err := conn.Write(append(raw, '\n')); err != nil {
			return
		}
	}
}

// fixtureApplication is one connection's view of the shared Fixture app
// (DSH `createApplicationState`).
type fixtureApplication struct {
	server     *fixtureServer
	scope      string
	acquired   bool
	generation int
	// snapshots is the latest observation per window ("" = application).
	snapshots map[string]fixtureSnapshot
}

type fixtureSnapshot struct {
	id, windowID string
	axless       bool
}

const fixturePNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAACXBIWXMAAAPoAAAD6AG1e1JrAAAADElEQVQImWNgZGIGAAAOAAeCcsnOAAAAAElFTkSuQmCC"

func (a *fixtureApplication) call(requestID, method string, params map[string]any) (any, *wireFailure) {
	switch method {
	case "clearWindowActivity":
		return nil, nil
	case "takeWindowActivity":
		return []any{}, nil
	}
	result, failure := a.dispatch(requestID, method, params)
	if failure == nil && params["windowId"] != nil && (method == "getState" || method == "screenshot") {
		result.(map[string]any)["activityObservedAt"] = "1"
	}
	return result, failure
}

func (a *fixtureApplication) dispatch(requestID, method string, params map[string]any) (any, *wireFailure) {
	h := a.server.host
	h.record(helperEvent{event: "call", pid: a.server.pid, method: method, requestID: requestID, params: params})
	appHandle := a.scope + "-app"
	bounds := map[string]any{"x": 40, "y": 60, "width": 320, "height": 200}
	window := map[string]any{"windowId": "7", "appName": "Fixture", "title": "CUA fixture", "bounds": bounds, "isOnScreen": true, "onCurrentSpace": true}
	axless := map[string]any{"windowId": "8", "appName": "Fixture", "title": "AXless canvas", "bounds": bounds, "isOnScreen": true, "onCurrentSpace": true}
	windows := []any{window, axless}
	switch method {
	case "getCapabilities":
		return map[string]any{"sessionLocked": false, "permissions": map[string]any{"accessibility": true, "screenRecording": true}}, nil
	case "getApp":
		if selector := params["selector"]; selector != "Fixture" && selector != "test.fixture" {
			return nil, &wireFailure{"APP_NOT_FOUND", "Select the running Fixture application"}
		}
		a.acquired = true
		return map[string]any{"appHandle": appHandle, "pid": 9, "name": "Fixture", "bundleId": "test.fixture", "running": true,
			"authorization": map[string]any{"id": strings.Repeat("a", 64), "name": "Fixture", "executablePath": "/fixture/app", "persistable": true}}, nil
	}
	if !a.acquired || params["appHandle"] != appHandle {
		return nil, &wireFailure{"APP_NOT_FOUND", "Acquire an application in this helper first"}
	}
	if method == "activate" {
		h.mu.Lock()
		defer h.mu.Unlock()
		s := a.server
		before := map[string]any{"frontPid": s.frontPID, "focusedWindowId": "7", "frontWindowId": s.frontWindowID, "frontWindowPid": s.frontPID}
		activationRequested := s.frontPID != 9
		if activationRequested {
			s.frontPID, s.frontWindowID = 9, "7"
		}
		after := map[string]any{"frontPid": s.frontPID, "focusedWindowId": "7", "frontWindowId": s.frontWindowID, "frontWindowPid": s.frontPID}
		return map[string]any{"dispatched": true, "foregroundChanged": before["frontPid"] != after["frontPid"] || before["frontWindowId"] != after["frontWindowId"],
			"foreground": map[string]any{"requestId": requestID, "targetPid": 9, "before": before, "after": after, "activationRequested": activationRequested}}, nil
	}
	windowID, hasWindow := params["windowId"].(string)
	if hasWindow && windowID != "7" && windowID != "8" {
		return nil, &wireFailure{"WINDOW_UNAVAILABLE", "Window is closed or belongs to another application"}
	}
	switch method {
	case "getState":
		a.generation++
		snapshot := fixtureSnapshot{id: fmt.Sprintf("%s-snapshot-%d", a.scope, a.generation), windowID: windowID, axless: windowID == "8"}
		a.snapshots[windowID] = snapshot
		if snapshot.axless {
			return map[string]any{"appHandle": appHandle, "windowId": "8", "snapshotId": snapshot.id, "tree": "", "elements": []any{}, "windows": windows, "truncated": false}, nil
		}
		h.mu.Lock()
		count := a.server.count
		h.mu.Unlock()
		scope := "application"
		if hasWindow {
			scope = "window"
		}
		result := map[string]any{"appHandle": appHandle, "windowId": nil, "snapshotId": snapshot.id,
			"tree": fmt.Sprintf("AX scope=%s offsets=UTF-16\n- [0] AXButton \"Increment\"\n- AXStaticText \"Count: %d\"", scope, count),
			"elements": []any{map[string]any{"elementId": "0", "role": "AXButton", "title": "Increment", "value": nil, "description": nil,
				"identifier": nil, "bounds": []any{60, 80, 100, 20}, "actions": []any{"AXPress"}, "enabled": true}},
			"focusedWindowId": "7", "windows": windows, "truncated": false}
		if hasWindow {
			result["windowId"] = windowID
		}
		return result, nil
	case "screenshot":
		return map[string]any{"windowId": windowID, "mimeType": "image/png", "data": fixturePNG, "pixelWidth": 1, "pixelHeight": 1,
			"bounds": bounds, "coordinateSpace": "window-points"}, nil
	case "click", "mouseMove":
		_, hasElement := params["elementId"]
		snapshotID, hasSnapshot := params["snapshotId"].(string)
		var observed *fixtureSnapshot
		for key, snapshot := range a.snapshots {
			if (hasSnapshot && snapshot.id == snapshotID) || (!hasSnapshot && !hasElement && key == windowID) {
				observed = &snapshot
			}
		}
		if snapshot, ok := a.snapshots[""]; ok && observed == nil && !hasSnapshot && !hasElement {
			observed = &snapshot
		}
		if observed == nil && (hasSnapshot || hasElement) {
			return nil, &wireFailure{"STALE_SNAPSHOT", "Read fresh state before acting"}
		}
		if hasWindow && observed != nil && observed.windowID != "" && observed.windowID != windowID {
			return nil, &wireFailure{"STALE_SNAPSHOT", fmt.Sprintf("Snapshot belongs to window %s; read getAccessibilityTree on window %s", observed.windowID, windowID)}
		}
		if observed != nil && observed.axless && hasElement {
			return nil, &wireFailure{"INVALID_ARGUMENT", "Element id is absent from the selected snapshot"}
		}
		if method == "mouseMove" {
			return map[string]any{"dispatched": true, "hoverRoute": "accessibility", "systemPointerMoved": false}, nil
		}
		h.mu.Lock()
		a.server.count++
		count := a.server.count
		h.mu.Unlock()
		h.record(helperEvent{event: "state", pid: a.server.pid, count: count})
		return map[string]any{"dispatched": true}, nil
	}
	return nil, &wireFailure{"UNSUPPORTED_OPERATION", method}
}

// fixtureSubprocessRow provides the `subprocess` service whose launcher runs
// the in-process shared helper.
type fixtureSubprocessRow struct{ host *fixtureHost }

const fixtureSubprocessName = "test/cua-fixture-subprocess"

func (fixtureSubprocessRow) Name() string { return fixtureSubprocessName }

func (r fixtureSubprocessRow) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := cordis.Provide[subprocess.Runtime](ctx, subprocess.Key, &fakeRuntime{spawn: func(spec subprocess.SpawnSpec) *fakeHandle {
		handle := newFakeHandle()
		handle.done = func() (subprocess.Outcome, error) {
			if err := r.host.ensure(spec.Argv); err != nil {
				handle.collected = subprocess.CollectedOutputs{Stdout: textReader(""), Stderr: textReader(err.Error())}
				return exitOutcome(1), nil
			}
			return exitOutcome(0), nil
		}
		return handle
	}})
	return err
}

// callIDs lists the session's tool-call ids.
func callIDs(t *testing.T, agent coreagent.Agent) []string {
	t.Helper()
	var ids []string
	for _, event := range agent.Session().SnapshotEvents(0, -1) {
		if event.Type != session.EventToolCall {
			continue
		}
		raw, err := json.Marshal(event.Data)
		mustDo(t, err)
		var data struct {
			CallID    string `json:"callId"`
			Arguments string `json:"arguments"`
		}
		mustDo(t, json.Unmarshal(raw, &data))
		ids = append(ids, data.CallID)
	}
	return ids
}

func TestSharesOneApplicationBetweenRetainedAgentObjectsWhileIsolatingNativeHandlesAndReleasingEachConnection(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "cua-composition-")
	mustDo(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	identity := make([]byte, 16)
	_, _ = rand.Read(identity)
	helperPath := filepath.Join(root, "native-helper")
	mustDo(t, os.WriteFile(helperPath, []byte("fixture "+hex.EncodeToString(identity)), 0o700))
	host := &fixtureHost{live: map[string]*fixtureServer{}}
	t.Cleanup(host.stop)

	ctx := cordis.Root()
	disposed := false
	t.Cleanup(func() {
		if !disposed {
			_ = ctx.DisposeAll()
		}
	})
	loader, _, err := cordisloader.Start(ctx, cordisloader.Options{Lookup: func(name string) (registry.Factory, bool) {
		if name == fixtureSubprocessName {
			return func() cordis.Plugin { return fixtureSubprocessRow{host: host} }, true
		}
		return registry.Lookup(name)
	}})
	mustDo(t, err)
	row := func(id, name string, config map[string]any) cordisloader.EntryOptions {
		entry := cordisloader.EntryOptions{"id": id, "name": name}
		if config != nil {
			entry["config"] = config
		}
		return entry
	}
	mustDo(t, loader.Mount([]cordisloader.EntryOptions{
		row("llm", llm.PackageName, nil),
		row("session", session.PackageName, nil),
		row("projection", sessionprojection.PackageName, nil),
		row("systemPrompt", systemprompt.PackageName, nil),
		row("tools", tools.PackageName, nil),
		row("toolRegistry", toolregistrynative.PackageName, nil),
		row("agents", coreagent.PackageName, nil),
		row("agentLoop", agentloop.PackageName, nil),
		row("attachments", attachmentlocal.PackageName, map[string]any{"dshHome": root}),
		row("computerUse", computeruse.PackageName, nil),
		row("subprocess", fixtureSubprocessName, nil),
		row("cua", PackageName, map[string]any{"agentPreset": false, "helperPath": helperPath, "allowedApps": []any{grant}}),
	}))
	ctx.WhenIdle()
	for _, entry := range loader.Entries() {
		if fiber := entry.Fiber(); fiber == nil || fiber.State() != cordis.Active {
			t.Fatalf("row %s is not active", entry.LocalID())
		}
	}

	model := &visualModel{}
	llmService, ok := cordis.Get(ctx, llm.Key)
	if !ok {
		t.Fatal("llm service missing")
	}
	_, err = llmService.RegisterAdapter(ctx, []string{"native-fixture"}, model)
	mustDo(t, err)
	agents, ok := cordis.Get(ctx, coreagent.Key)
	if !ok {
		t.Fatal("agents service missing")
	}
	create := func(id string) *coreagent.AgentHandle {
		handle, err := agents.Create(ctx, coreagent.CreateAgentOptions{SessionID: session.SessionID(id),
			AgentOptions: &coreagent.AgentOptions{Provider: "native-fixture", Model: "vision"}})
		mustDo(t, err)
		return handle
	}
	execute := func(agent coreagent.Agent, callID string, operation map[string]any) tools.ToolExecutionResult {
		t.Helper()
		arguments, _ := json.Marshal(operation)
		result, err := tooltestkit.ExecuteToolFixture(ctx, tools.ToolExecutionInput{
			CallID: llm.ToolCallID(callID), Name: "cua", Arguments: arguments, Agent: agent, Signal: context.Background(),
		})
		mustDo(t, err)
		return result
	}

	handle := create("native-loader")
	agent := handle.Agent
	mustDo(t, agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("Increment the fixture counter and inspect the result.")}, llm.MessageSource{Kind: "user"})))
	deadline := time.Now().Add(10 * time.Second)
	for len(model.recorded()) < len(compositionCalls)+1 {
		if time.Now().After(deadline) {
			t.Fatalf("model requests: %d", len(model.recorded()))
		}
		time.Sleep(5 * time.Millisecond)
	}
	mustDo(t, agent.WhenIdle(context.Background()))

	requests := model.recorded()
	if len(requests) != len(compositionCalls)+1 {
		t.Fatalf("model requests: %d", len(requests))
	}
	messages, err := agent.Session().DeriveMessages()
	mustDo(t, err)
	var toolMessages []llm.Message
	for _, message := range messages {
		if message.Role == llm.RoleTool {
			toolMessages = append(toolMessages, message)
			if message.IsError != nil && *message.IsError {
				raw, _ := json.Marshal(message)
				t.Fatalf("tool error: %s", raw)
			}
		}
	}
	if len(toolMessages) != len(compositionCalls) {
		t.Fatalf("tool messages: %d", len(toolMessages))
	}
	first, _ := json.Marshal(requests[0])
	for _, want := range []string{"getCapabilities", "appHandle", "Maximum click holdMs: 5000 ms."} {
		if !strings.Contains(string(first), want) {
			t.Fatalf("first request lacks %q", want)
		}
	}
	if strings.Contains(string(first), "preloaded") {
		t.Fatal("first request mentions preloaded applications")
	}
	if fifth, _ := json.Marshal(requests[5].Messages); !strings.Contains(string(fifth), "Count: 1") {
		t.Fatalf("the sixth request lacks the incremented count: %s", fifth)
	}
	lastTool := toolMessages[len(toolMessages)-1]
	var image *llm.ImageAttachmentRef
	for _, block := range lastTool.Content {
		if block.Type == llm.BlockImage {
			image = block.Image
		}
	}
	if image == nil {
		t.Fatal("Native screenshot was not admitted")
	}
	if image.MediaType != "image/png" || image.Width != 1 || image.Height != 1 {
		t.Fatalf("attachment: %+v", image)
	}
	store, ok := cordis.Get(ctx, attachment.Key)
	if !ok {
		t.Fatal("attachments service missing")
	}
	stored, err := store.ReadImage(context.Background(), *image)
	mustDo(t, err)
	if base64.StdEncoding.EncodeToString(stored.Data) != fixturePNG {
		t.Fatal("stored screenshot bytes differ")
	}
	attachmentJSON, _ := json.Marshal(image)
	if last, _ := json.Marshal(requests[len(requests)-1].Messages); !strings.Contains(string(last), string(attachmentJSON)) {
		t.Fatalf("final request lacks the attachment %s", attachmentJSON)
	}
	if raw, _ := json.Marshal(toolMessages); strings.Contains(string(raw), fixturePNG) {
		t.Fatal("tool messages carry the screenshot bytes")
	}
	if raw, _ := json.Marshal(lastTool); !strings.Contains(string(raw), "screenshot-pixels") {
		t.Fatalf("screenshot result: %s", raw)
	}

	if starts := host.filter("start"); len(starts) != 1 {
		t.Fatalf("starts: %+v", starts)
	}
	calls := host.filter("call")
	var methods, requestIDs []string
	for _, call := range calls {
		methods = append(methods, call.method)
		requestIDs = append(requestIDs, call.requestID)
	}
	var wantMethods []string
	for _, call := range compositionCalls {
		wantMethods = append(wantMethods, call["method"].(string))
	}
	if fmt.Sprint(methods) != fmt.Sprint(wantMethods) {
		t.Fatalf("methods: %v", methods)
	}
	if ids := callIDs(t, agent); fmt.Sprint(requestIDs) != fmt.Sprint(ids) {
		t.Fatalf("request ids %v, tool calls %v", requestIDs, ids)
	}
	if states := host.filter("state"); len(states) != 1 || states[0].count != 1 {
		t.Fatalf("state: %+v", states)
	}
	for _, call := range calls {
		if call.method == "getState" && (call.params["maxElements"] != 5000.0 || call.params["maxDepth"] != 50.0) {
			t.Fatalf("getState params: %v", call.params)
		}
		if call.method == "click" && call.params["holdMs"] != 800.0 {
			t.Fatalf("click params: %v", call.params)
		}
	}

	// Direct tool calls on the same Agent: a programmatic screenshot and two
	// activations that report the foreground record.
	direct := execute(agent, "programmatic-window", map[string]any{"method": "screenshot", "params": map[string]any{"appHandle": "fixture-app", "windowId": "7"}})
	if direct.IsError {
		t.Fatalf("direct screenshot: %s", contentText(direct))
	}
	if value := valueOf(t, direct).(map[string]any); value["mimeType"] != "image/png" || value["data"] != fixturePNG {
		t.Fatalf("direct screenshot value: %v", value)
	}
	if name := providerName(t, ctx); name != "dsh-cua" {
		t.Fatalf("provider name %q", name)
	}
	for _, row := range []struct {
		callID              string
		activationRequested bool
		beforePID           float64
		beforeWindowID      string
	}{{"activate-first", true, 42, "99"}, {"activate-repeat", false, 9, "7"}} {
		activated := execute(agent, row.callID, map[string]any{"method": "activate", "params": map[string]any{"appHandle": "fixture-app"}})
		if activated.IsError {
			t.Fatalf("%s: %s", row.callID, contentText(activated))
		}
		want := map[string]any{"dispatched": true, "foregroundChanged": row.beforePID != 9, "foreground": map[string]any{
			"requestId": row.callID, "targetPid": 9.0, "activationRequested": row.activationRequested,
			"before": map[string]any{"frontPid": row.beforePID, "focusedWindowId": "7", "frontWindowId": row.beforeWindowID, "frontWindowPid": row.beforePID},
			"after":  map[string]any{"frontPid": 9.0, "focusedWindowId": "7", "frontWindowId": "7", "frontWindowPid": 9.0},
		}}
		if value := valueOf(t, activated); !reflect.DeepEqual(value, want) {
			t.Fatalf("%s value: %v", row.callID, value)
		}
		if raw, _ := json.Marshal(activated.Content); !strings.Contains(string(raw), row.callID) {
			t.Fatalf("%s content: %s", row.callID, raw)
		}
	}
	allCalls := host.filter("call")
	var directIDs []string
	for _, call := range allCalls[len(allCalls)-3:] {
		directIDs = append(directIDs, call.requestID)
	}
	if fmt.Sprint(directIDs) != "[programmatic-window activate-first activate-repeat]" {
		t.Fatalf("direct request ids: %v", directIDs)
	}

	// The retained-object API (DSH `createCuaApi`) issues these tool calls:
	// each surface's getAccessibilityTree records the latest snapshot of
	// its application, and element input on a window carries that snapshot.
	objectCall := 0
	object := func(owner coreagent.Agent, operation map[string]any) tools.ToolExecutionResult {
		objectCall++
		return execute(owner, fmt.Sprintf("retained-object-%d", objectCall), operation)
	}
	objectValue := func(owner coreagent.Agent, method string, params map[string]any) map[string]any {
		t.Helper()
		result := object(owner, map[string]any{"method": method, "params": params})
		if result.IsError {
			t.Fatalf("%s: %s", method, contentText(result))
		}
		value, _ := valueOf(t, result).(map[string]any)
		return value
	}
	tree := func(owner coreagent.Agent, params map[string]any) (string, string) {
		t.Helper()
		value := objectValue(owner, "getState", params)
		return value["tree"].(string), value["snapshotId"].(string)
	}
	objectValue(agent, "getCapabilities", map[string]any{})
	retainedApp := objectValue(agent, "getApp", map[string]any{"selector": "test.fixture"})["appHandle"].(string)
	tree(agent, map[string]any{"appHandle": retainedApp, "maxDepth": 512})
	if text, _ := tree(agent, map[string]any{"appHandle": retainedApp, "windowId": "7", "maxElements": 100000}); !strings.Contains(text, "Count: 1") {
		t.Fatalf("retained window tree: %s", text)
	}
	tree(agent, map[string]any{"appHandle": retainedApp, "windowId": "7"})
	var reads []map[string]any
	for _, call := range host.filter("call") {
		if call.method == "getState" {
			reads = append(reads, call.params)
		}
	}
	wantReads := []map[string]any{
		{"appHandle": retainedApp, "maxElements": 5000.0, "maxDepth": 512.0},
		{"appHandle": retainedApp, "windowId": "7", "maxElements": 100000.0, "maxDepth": 50.0},
		{"appHandle": retainedApp, "windowId": "7", "maxElements": 5000.0, "maxDepth": 50.0},
	}
	if got := reads[len(reads)-3:]; !reflect.DeepEqual(got, wantReads) {
		t.Fatalf("object reads: %v", got)
	}

	// A peer Agent shares the helper process while holding its own handle.
	peer := create("native-loader-peer")
	objectValue(peer.Agent, "getCapabilities", map[string]any{})
	peerApp := objectValue(peer.Agent, "getApp", map[string]any{"selector": "test.fixture"})["appHandle"].(string)
	if peerApp == "" || peerApp == retainedApp {
		t.Fatalf("peer handle %q", peerApp)
	}
	shot := object(peer.Agent, map[string]any{"method": "screenshot", "params": map[string]any{"appHandle": peerApp, "windowId": "7"}})
	shotImage := imageOf(shot)
	if shot.IsError || shotImage == nil || shotImage.Width != 1 || shotImage.Height != 1 {
		t.Fatalf("peer screenshot: %s", contentText(shot))
	}
	path, ok, err := store.ImageHostPath(*shotImage)
	mustDo(t, err)
	if !ok {
		t.Fatal("Fixture image path is unavailable")
	}
	onDisk, err := os.ReadFile(path)
	mustDo(t, err)
	if base64.StdEncoding.EncodeToString(onDisk) != fixturePNG {
		t.Fatal("the screenshot file differs from the helper image")
	}
	_, axlessSnapshot := tree(peer.Agent, map[string]any{"appHandle": peerApp, "windowId": "8"})
	recovery := "Snapshot belongs to window 8; read getAccessibilityTree on window 7"
	for _, method := range []string{"click", "mouseMove"} {
		refused := object(peer.Agent, map[string]any{"method": method, "params": map[string]any{"appHandle": peerApp, "windowId": "7", "snapshotId": axlessSnapshot, "elementId": "0"}})
		if !refused.IsError || !strings.Contains(contentText(refused), recovery) {
			t.Fatalf("%s on window 7 with the window 8 snapshot: %s", method, contentText(refused))
		}
	}
	text, peerSnapshot := tree(peer.Agent, map[string]any{"appHandle": peerApp, "windowId": "7"})
	if !strings.Contains(text, "Count: 1") {
		t.Fatalf("peer tree: %s", text)
	}
	peerClick := func() {
		t.Helper()
		objectValue(peer.Agent, "click", map[string]any{"appHandle": peerApp, "windowId": "7", "snapshotId": peerSnapshot, "elementId": "0"})
	}
	peerClick()
	if text, _ := tree(agent, map[string]any{"appHandle": retainedApp, "windowId": "7"}); !strings.Contains(text, "Count: 2") {
		t.Fatalf("retained tree after the peer click: %s", text)
	}
	if starts, connects := host.filter("start"), host.filter("connect"); len(starts) != 1 || len(connects) != 2 {
		t.Fatalf("starts %d connects %d", len(starts), len(connects))
	}
	pids := map[int]bool{}
	for _, event := range host.read() {
		pids[event.pid] = true
	}
	if len(pids) != 1 {
		t.Fatalf("helper processes: %v", pids)
	}

	// Releasing the first Agent closes only its connection.
	mustDo(t, handle.Dispose())
	host.waitCount(t, "disconnect", 1)
	if exits := host.filter("exit"); len(exits) != 0 {
		t.Fatalf("exits after the first release: %d", len(exits))
	}
	peerClick()
	if text, _ := tree(peer.Agent, map[string]any{"appHandle": peerApp, "windowId": "7"}); !strings.Contains(text, "Count: 3") {
		t.Fatalf("peer read: %s", text)
	}
	mustDo(t, peer.Dispose())
	host.waitCount(t, "exit", 1)

	// A later Agent cannot reuse a released handle and starts a new helper.
	next := create("native-loader-next")
	stale := execute(next.Agent, "stale-window", map[string]any{"method": "screenshot", "params": map[string]any{"appHandle": "fixture-app", "windowId": "7"}})
	if !stale.IsError || !strings.Contains(contentText(stale), "APP_ACCESS_REQUIRED") {
		t.Fatalf("stale handle: %s", contentText(stale))
	}
	if starts := host.filter("start"); len(starts) != 1 {
		t.Fatalf("stale handle started a helper: %d", len(starts))
	}
	if again := execute(next.Agent, "select-new-task", map[string]any{"method": "getApp", "params": map[string]any{"selector": "test.fixture"}}); again.IsError {
		t.Fatalf("new task getApp: %s", contentText(again))
	}
	starts := host.filter("start")
	if len(starts) != 2 || starts[0].pid == starts[1].pid {
		t.Fatalf("starts: %+v", starts)
	}
	disposed = true
	mustDo(t, ctx.DisposeAll())
	host.waitCount(t, "exit", 2)
	if fiber := ctx.Fiber(); fiber != nil && fiber.State() != cordis.Disposed {
		t.Fatal(errors.New("root is still active"))
	}
}
