// Go-only tests for the MCP manager: entry validation, list views, mounting a
// real stdio server, restart, probe, the watch stream, and the Remote surface.

package mcpmanager

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	mcpclient "github.com/zeokeel/zeokeel/packages/mcp/mcp-client"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
)

// env is one mounted composition.
type env struct {
	t       *testing.T
	root    cordis.Context
	manager *McpServerManager
	tools   *tools.ToolsService
	prompt  *systemprompt.SystemPrompt
	fiber   *cordis.Fiber
}

// boot mounts the services the manager needs, with the given `servers` config.
func boot(t *testing.T, servers map[string]any) *env {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mount(t, root, session.Plugin{}, nil)
	mount(t, root, sessionprojection.Plugin{}, nil)
	mount(t, root, &systemprompt.Plugin{}, map[string]any{"includeHarnessIdentity": false})
	mount(t, root, &tools.Plugin{}, nil)
	mount(t, root, toolregistrynative.Plugin{}, nil)
	config := map[string]any{}
	if servers != nil {
		config["servers"] = servers
	}
	fiber := mount(t, root, &Plugin{}, config)
	manager, ok := cordis.Get(root, Key)
	if !ok {
		t.Fatal("mcpManager is not provided")
	}
	composition := &env{t: t, root: root, manager: manager, fiber: fiber}
	composition.tools, _ = cordis.Get(root, tools.Key)
	composition.prompt, _ = cordis.Get(root, systemprompt.Key)
	return composition
}

func mount(t *testing.T, root cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := root.Plugin(plugin, config)
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	if fiber.State() != cordis.Active {
		t.Fatalf("%s did not activate: %v (%v)", plugin.Name(), fiber.Error(), fiber.State())
	}
	return fiber
}

// stdioEntry builds one configured entry running the fake server.
func stdioEntry(name string) map[string]any {
	executable, err := os.Executable()
	if err != nil {
		executable = os.Args[0]
	}
	return map[string]any{
		"transport": "stdio", "command": executable,
		"args":      []any{"-test.run=TestFakeServerNeverRuns"},
		"env":       map[string]any{"ZEOKEEL_FAKE_MCP": "1"},
		"reconnect": map[string]any{"initialDelayMs": 20, "maxDelayMs": 50, "maxAttempts": 5},
	}
}

// waitFor polls one view predicate.
func (e *env) waitFor(deadline time.Duration, predicate func([]McpManagedServerView) bool, what string) []McpManagedServerView {
	e.t.Helper()
	end := time.Now().Add(deadline)
	for time.Now().Before(end) {
		views := e.manager.List()
		if predicate(views) {
			return views
		}
		time.Sleep(10 * time.Millisecond)
	}
	e.t.Fatalf("timed out waiting for %s; views = %+v", what, e.manager.List())
	return nil
}

// connectedView reports whether the named server is connected.
func connectedView(name string) func([]McpManagedServerView) bool {
	return func(views []McpManagedServerView) bool {
		for _, view := range views {
			if view.Name == name && view.Status.State == "connected" && view.Status.ToolCount > 0 {
				return true
			}
		}
		return false
	}
}

// TestEntryValidation asserts every write-time refusal.
func TestEntryValidation(t *testing.T) {
	cases := []struct {
		name   string
		entry  map[string]any
		expect string
	}{
		{"stdio without command", map[string]any{"transport": "stdio"}, `a stdio server requires "command"`},
		{"stdio with url", map[string]any{"transport": "stdio", "command": "x", "url": "https://a"}, `"url" is not a stdio field`},
		{"stdio with headers", map[string]any{"transport": "stdio", "command": "x", "headers": map[string]any{"a": "b"}}, `"headers" is not a stdio field`},
		{"http without url", map[string]any{"transport": "streamable-http"}, `a streamable-http server requires "url"`},
		{"http with command", map[string]any{"transport": "streamable-http", "url": "https://a", "command": "x"}, `"command" is not a streamable-http field`},
		{"http with args", map[string]any{"transport": "streamable-http", "url": "https://a", "args": []any{"x"}}, `"args" is not a streamable-http field`},
		{"oauth on stdio", map[string]any{"transport": "stdio", "command": "x", "oauth": map[string]any{"credentialKey": "mcp-client/a"}}, "OAuth requires streamable-http"},
		{"bad credential key", map[string]any{"transport": "streamable-http", "url": "https://a", "oauth": map[string]any{"credentialKey": "nope"}}, "credentialKey"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			servers := map[string]any{"broken": testCase.entry}
			root := cordis.Root()
			defer func() { _ = root.DisposeAll() }()
			mount(t, root, session.Plugin{}, nil)
			mount(t, root, sessionprojection.Plugin{}, nil)
			mount(t, root, &systemprompt.Plugin{}, map[string]any{"includeHarnessIdentity": false})
			mount(t, root, &tools.Plugin{}, nil)
			mount(t, root, toolregistrynative.Plugin{}, nil)
			fiber, err := root.Plugin(&Plugin{}, map[string]any{"servers": servers})
			if err == nil && fiber.State() == cordis.Active {
				t.Fatal("invalid entry accepted")
			}
			if err == nil {
				err = fiber.Error()
			}
			if err == nil || !strings.Contains(err.Error(), testCase.expect) {
				t.Fatalf("error = %v", err)
			}
		})
	}
}

// TestDuplicateOAuthCredentialKey asserts the per-entry key uniqueness.
func TestDuplicateOAuthCredentialKey(t *testing.T) {
	servers := map[string]any{
		"a": map[string]any{"transport": "streamable-http", "url": "https://a", "oauth": map[string]any{"credentialKey": "mcp-client/shared"}},
		"b": map[string]any{"transport": "streamable-http", "url": "https://b", "oauth": map[string]any{"credentialKey": "mcp-client/shared"}},
	}
	root := cordis.Root()
	defer func() { _ = root.DisposeAll() }()
	mount(t, root, session.Plugin{}, nil)
	mount(t, root, sessionprojection.Plugin{}, nil)
	mount(t, root, &systemprompt.Plugin{}, map[string]any{"includeHarnessIdentity": false})
	mount(t, root, &tools.Plugin{}, nil)
	mount(t, root, toolregistrynative.Plugin{}, nil)
	fiber, err := root.Plugin(&Plugin{}, map[string]any{"servers": servers})
	if err == nil && fiber.State() == cordis.Active {
		t.Fatal("duplicate key accepted")
	}
	if err == nil {
		err = fiber.Error()
	}
	if err == nil || !strings.Contains(err.Error(), "already assigned") {
		t.Fatalf("duplicate key = %v", err)
	}
}

// TestMountListRestart asserts a configured server connects, restarts, and
// re-registers its tools.
func TestMountListRestart(t *testing.T) {
	composition := boot(t, map[string]any{"fake": stdioEntry("fake")})
	views := composition.waitFor(20*time.Second, connectedView("fake"), "the configured server to connect")
	if !views[0].Configured {
		t.Fatalf("view = %+v", views[0])
	}
	if err := composition.manager.Restart("fake"); err != nil {
		t.Fatalf("restart: %v", err)
	}
	composition.waitFor(20*time.Second, connectedView("fake"), "the restarted server to connect")
}

// TestDisabledEntry asserts an entry switched off reports `disabled` and mounts
// no tools.
func TestDisabledEntry(t *testing.T) {
	entry := stdioEntry("off")
	entry["enabled"] = false
	composition := boot(t, map[string]any{"off": entry})
	views := composition.waitFor(5*time.Second, func(views []McpManagedServerView) bool {
		for _, view := range views {
			if view.Name == "off" && view.Status.State == "disabled" {
				return true
			}
		}
		return false
	}, "the disabled status")
	_ = views
	definitions, err := composition.tools.GetAll(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(definitions) != 0 {
		t.Fatalf("tools registered for a disabled entry: %d", len(definitions))
	}
}

// TestRegisterAndRemove asserts a plugin-contributed entry mounts and its
// removal withdraws the server.
func TestRegisterAndRemove(t *testing.T) {
	composition := boot(t, nil)
	dispose, err := composition.manager.Register(composition.root, "registered", stdioEntry("registered"))
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	composition.waitFor(20*time.Second, connectedView("registered"), "the registered server to connect")
	views := composition.manager.List()
	found := false
	for _, view := range views {
		if view.Name == "registered" && view.Configured {
			found = true
		}
	}
	if !found {
		t.Fatalf("registered entry not listed: %+v", views)
	}
	dispose()
	composition.waitFor(20*time.Second, func(views []McpManagedServerView) bool {
		for _, view := range views {
			if view.Name == "registered" {
				return false
			}
		}
		return true
	}, "the registration to be removed")
}

// TestDuplicateRegistration asserts the name-collision refusal.
func TestDuplicateRegistration(t *testing.T) {
	composition := boot(t, map[string]any{"taken": stdioEntry("taken")})
	_, err := composition.manager.Register(composition.root, "taken", stdioEntry("taken"))
	if err == nil || !strings.Contains(err.Error(), "already configured or registered") {
		t.Fatalf("duplicate register = %v", err)
	}
}

// TestRestartUnknown asserts the unknown-server refusal.
func TestRestartUnknown(t *testing.T) {
	composition := boot(t, nil)
	if err := composition.manager.Restart("nope"); err == nil || !strings.Contains(err.Error(), "unknown server") {
		t.Fatalf("restart unknown = %v", err)
	}
}

// TestProbeConfiguredServer asserts the probe service method.
func TestProbeConfiguredServer(t *testing.T) {
	entry := stdioEntry("probe")
	entry["enabled"] = false
	composition := boot(t, map[string]any{"probe": entry})
	timeoutMs := 15_000.0
	result, err := composition.manager.Probe("probe", mcpclient.McpProbeOptions{TimeoutMs: &timeoutMs})
	if err != nil {
		t.Fatalf("probe: %v", err)
	}
	if result.Success == nil {
		t.Fatalf("probe failed: %+v", result.Failure)
	}
	if len(result.Success.ToolNames) != 1 || result.Success.ToolNames[0] != "ping" {
		t.Fatalf("toolNames = %v", result.Success.ToolNames)
	}
}

// TestAuthorizationRefusals asserts the OAuth surface on a server without OAuth.
func TestAuthorizationRefusals(t *testing.T) {
	entry := stdioEntry("no-oauth")
	entry["enabled"] = false
	composition := boot(t, map[string]any{"no-oauth": entry})
	if _, err := composition.manager.StartAuthorization("no-oauth"); err == nil || !strings.Contains(err.Error(), "OAuth is not configured") {
		t.Fatalf("start = %v", err)
	}
	if err := composition.manager.SignOut("no-oauth"); err == nil || !strings.Contains(err.Error(), "OAuth is not configured") {
		t.Fatalf("signOut = %v", err)
	}
	if err := composition.manager.CancelAuthorization("no-oauth", "attempt"); err != nil {
		t.Fatalf("cancel = %v", err)
	}
}

// TestWatchStream asserts the first frame is the current list and later frames
// follow a status change.
func TestWatchStream(t *testing.T) {
	composition := boot(t, map[string]any{"fake": stdioEntry("fake")})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream, err := composition.manager.Watch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	first, ok := <-stream
	if !ok || len(first) == 0 {
		t.Fatalf("first frame = %+v", first)
	}
	deadline := time.After(20 * time.Second)
	for {
		select {
		case frame, ok := <-stream:
			if !ok {
				t.Fatal("stream closed early")
			}
			if connectedView("fake")(frame) {
				return
			}
		case <-deadline:
			t.Fatalf("no connected frame; last = %+v", composition.manager.List())
		}
	}
}

// TestWhenSettled asserts the first-attempt wait returns once connected.
func TestWhenSettled(t *testing.T) {
	composition := boot(t, map[string]any{"fake": stdioEntry("fake")})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pending, err := composition.manager.WhenSettled(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("pending = %v", pending)
	}
}

// TestRemoteMethods asserts the Remote surface: restart, probe, and the watch
// stream through the real gateway.
func TestRemoteMethods(t *testing.T) {
	composition := boot(t, map[string]any{"fake": stdioEntry("fake")})
	composition.waitFor(20*time.Second, connectedView("fake"), "the server to connect")
	// The surface is static now (gateway.Declare): direct Call() resolves the
	// receiver from the invocation's Context, so the spec supplies the root and
	// the service key the descriptor names.
	methods := mcpManagerMethods
	endpoints := map[string]string{}
	for _, method := range methods {
		endpoints[method.Endpoint()] = method.Mode
	}
	if endpoints["mcpManager/restart"] != gateway.ModeUnary || endpoints["mcpManager/probe"] != gateway.ModeUnary ||
		endpoints["mcpManager/watch"] != gateway.ModeStream {
		t.Fatalf("endpoints = %+v", endpoints)
	}
	var restart *gateway.Method
	for index := range methods {
		if methods[index].Endpoint() == "mcpManager/restart" {
			restart = &methods[index]
		}
	}
	if restart == nil {
		t.Fatal("restart method missing")
	}
	invocation := &gateway.Invocation{Signal: context.Background(), Ctx: composition.root, Service: ServiceName}
	if _, err := restart.Call(invocation, []any{"fake"}); err != nil {
		t.Fatalf("restart remote: %v", err)
	}
	if _, err := restart.Call(invocation, []any{"missing"}); err == nil {
		t.Fatal("restart of an unknown server succeeded")
	}
}

// TestStatusWireShape asserts the status JSON the browser reads.
func TestStatusWireShape(t *testing.T) {
	status := McpManagedServerStatus{State: "connected", ToolCount: 2, ConnectedAt: 5}
	encoded, err := json.Marshal(status)
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) != `{"state":"connected","toolCount":2,"connectedAt":5}` {
		t.Fatalf("encoded = %s", encoded)
	}
	disabled, err := json.Marshal(StatusDisabled)
	if err != nil || string(disabled) != `{"state":"disabled"}` {
		t.Fatalf("disabled = %s err=%v", disabled, err)
	}
	view := McpManagedServerView{Name: "srv", Configured: true, Status: StatusDisabled}
	encoded, err = json.Marshal(view)
	if err != nil || string(encoded) != `{"name":"srv","configured":true,"status":{"state":"disabled"}}` {
		t.Fatalf("view = %s err=%v", encoded, err)
	}
}

// closedPort returns a loopback TCP port nothing listens on.
func closedPort(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatalf("close listener: %v", err)
	}
	return strconv.Itoa(port)
}

// failedView reports whether the named server settled on a manager-owned
// terminal status.
func failedView(name string, accept func(McpManagedServerStatus) bool) func([]McpManagedServerView) bool {
	return func(views []McpManagedServerView) bool {
		for _, view := range views {
			if view.Name == name && view.Status.State == "failed" && accept(view.Status) {
				return true
			}
		}
		return false
	}
}

// TestMountFailureKeepsTheManagerLockFree pins the reconcile path's lock
// discipline: a server whose instance never becomes ready settles as
// `failed/load` and the manager keeps serving lifecycle operations. `mount`
// runs under the manager's operation lock, so a second acquisition there
// deadlocked every later operation on that fleet (the instance here fails
// activation because an OAuth entry needs a credentials provider).
func TestMountFailureKeepsTheManagerLockFree(t *testing.T) {
	composition := boot(t, map[string]any{
		"orphan-oauth": map[string]any{
			"transport": "streamable-http",
			"url":       "http://127.0.0.1:" + closedPort(t) + "/mcp",
			"oauth":     map[string]any{"credentialKey": "mcp-client/orphan-oauth"},
		},
	})
	views := composition.waitFor(10*time.Second, failedView("orphan-oauth", func(status McpManagedServerStatus) bool {
		return status.Reason == ReasonLoad
	}), "a load failure for an instance that never became ready")
	if !strings.Contains(views[0].Status.LastError, "credentials provider") {
		t.Fatalf("load failure = %q", views[0].Status.LastError)
	}
	// The lifecycle lock is free again, so a restart returns instead of
	// blocking behind the reconcile that failed.
	done := make(chan error, 1)
	go func() { done <- composition.manager.Restart("orphan-oauth") }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Restart blocked after a mount failure (the operation lock was not released)")
	}
	if _, err := composition.manager.Watch(context.Background()); err != nil {
		t.Fatalf("Watch after a mount failure: %v", err)
	}
}

// TestUnreachableServerURLSettlesWithoutStalling pins that a server whose URL
// refuses connections reaches a terminal status and leaves the manager able to
// serve operations.
func TestUnreachableServerURLSettlesWithoutStalling(t *testing.T) {
	composition := boot(t, map[string]any{
		"down": map[string]any{
			"transport": "streamable-http",
			"url":       "http://127.0.0.1:" + closedPort(t) + "/mcp",
			"reconnect": map[string]any{"enabled": false},
		},
	})
	composition.waitFor(15*time.Second, failedView("down", func(status McpManagedServerStatus) bool {
		return status.Reason == mcpclient.FailedReconnectDisabled
	}), "a reconnect-disabled failure for an unreachable server")
	done := make(chan error, 1)
	go func() { done <- composition.manager.Restart("down") }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Restart blocked after an unreachable server settled")
	}
}

// TestConfigCandidateRejectsRegisteredNamesAndInvalidEntries asserts the
// manager's `internal/config` write-time check (DSH `settings.update` refusal):
// a candidate dictionary may not take a registered name, and the merged set —
// configured over registered — must still validate.
func TestConfigCandidateRejectsRegisteredNamesAndInvalidEntries(t *testing.T) {
	e := boot(t, nil)
	dispose, err := e.manager.Register(e.root, "app", stdioEntry("app"))
	if err != nil {
		t.Fatal(err)
	}
	defer dispose()
	candidate := func(servers map[string]any) cordis.Value {
		return map[string]any{"servers": servers}
	}
	// DSH's exact text, thrown from the manager's internal/config listener.
	err = e.manager.CheckConfigCandidate(candidate(map[string]any{"app": stdioEntry("app")}))
	if err == nil || err.Error() != "servers.app: a plugin already registers this server name — rename the entry key" {
		t.Fatalf("registered-name conflict = %v", err)
	}
	// Another name passes, and so does an empty candidate.
	if err := e.manager.CheckConfigCandidate(candidate(map[string]any{"docs": stdioEntry("docs")})); err != nil {
		t.Fatalf("fresh name: %v", err)
	}
	if err := e.manager.CheckConfigCandidate(map[string]any{}); err != nil {
		t.Fatalf("empty candidate: %v", err)
	}
	// A configured entry the registered set already makes invalid is named.
	err = e.manager.CheckConfigCandidate(candidate(map[string]any{"broken": map[string]any{"transport": "stdio"}}))
	if err == nil || err.Error() != `servers.broken: a stdio server requires "command"` {
		t.Fatalf("invalid entry = %v", err)
	}
	// The loader hands the resolver's live `servers` reference (a *Volatile), not
	// a plain map, so the check must unwrap it exactly like activation does.
	reference, err := cosmokit.CreateVolatile(map[string]any{"app": stdioEntry("app")})
	if err != nil {
		t.Fatal(err)
	}
	err = e.manager.CheckConfigCandidate(map[string]any{"servers": reference})
	if err == nil || err.Error() != "servers.app: a plugin already registers this server name — rename the entry key" {
		t.Fatalf("volatile candidate = %v", err)
	}
}

// TestConfigCandidateSeesRegisteredOAuthKeys asserts the merged set check:
// a configured entry may not reuse a credential key a registered row owns.
func TestConfigCandidateSeesRegisteredOAuthKeys(t *testing.T) {
	e := boot(t, nil)
	oauth := map[string]any{"credentialKey": "mcp-client/shared"}
	dispose, err := e.manager.Register(e.root, "app", map[string]any{
		"transport": "streamable-http", "url": "https://app.example.test", "oauth": oauth,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer dispose()
	candidate := map[string]any{"servers": map[string]any{
		"docs": map[string]any{
			"transport": "streamable-http", "url": "https://docs.example.test",
			"oauth": map[string]any{"credentialKey": "mcp-client/shared"},
		},
	}}
	err = e.manager.CheckConfigCandidate(candidate)
	if err == nil || err.Error() != "servers.docs: OAuth credentialKey is already assigned to another server" {
		t.Fatalf("duplicate credential key = %v", err)
	}
}
