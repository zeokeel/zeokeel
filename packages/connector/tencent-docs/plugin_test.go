// Port of DSH packages/connector/tencent-docs/tests/plugin.spec.ts over the real
// `mcpManager`, `systemPrompt`, `mcpAccounts`, and `connectorAccounts`
// services. The spec's OAuth authorize / tool-loading / tool-call cases run
// inside dsh-mcp-client and dsh-mcp-manager (see PARITY.md).

package tencentdocs

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	ca "github.com/zeokeel/zeokeel/packages/client/ui-connector-account"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	mcpaccount "github.com/zeokeel/zeokeel/packages/mcp/mcp-account"
	mcpmanager "github.com/zeokeel/zeokeel/packages/mcp/mcp-manager"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// Verbatim pin of the model-visible guidance.
const guidance = "Tools named `mcp__tencent-docs__*` come from the Tencent Docs plugin. In user-facing replies, call it the Tencent Docs plugin (腾讯文档插件 in Chinese), not MCP." +
	" If no `mcp__tencent-docs__*` tool appears in your tool list, Tencent Docs is not connected yet; ask the user to connect it on the Tencent Docs plugin page in Plugins."

// env is one composition with the real manager and prompt.
type env struct {
	t       *testing.T
	root    cordis.Context
	manager *mcpmanager.McpServerManager
	prompt  *systemprompt.SystemPrompt
}

// boot mounts the services the manager needs with the given configured
// servers.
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
	mount(t, root, &mcpmanager.Plugin{}, config)
	manager, ok := cordis.Get(root, mcpmanager.Key)
	if !ok {
		t.Fatal("mcpManager is not provided")
	}
	prompt, ok := cordis.Get(root, systemprompt.Key)
	if !ok {
		t.Fatal("systemPrompt is not provided")
	}
	return &env{t: t, root: root, manager: manager, prompt: prompt}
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

// mountConnector loads the Tencent Docs row; the returned error is the row's.
func (e *env) mountConnector(config cordis.Value) (*cordis.Fiber, error) {
	fiber, err := e.root.Plugin(Plugin{}, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	return fiber, err
}

// view returns the manager's entry for the Tencent Docs server.
func (e *env) view() *mcpmanager.McpManagedServerView {
	for _, view := range e.manager.List() {
		if view.Name == ServerName {
			copied := view
			return &copied
		}
	}
	return nil
}

// promptText renders the assembled system prompt.
func (e *env) promptText() string {
	e.t.Helper()
	assembly, err := e.prompt.Assemble(context.Background(), &systemprompt.AssembleContext{})
	if err != nil {
		e.t.Fatal(err)
	}
	text, err := systemprompt.RenderPrompt(assembly)
	if err != nil {
		e.t.Fatal(err)
	}
	return text
}

// eventually polls a predicate.
func eventually(t *testing.T, what string, predicate func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if predicate() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestDefaultsToTheHostedEndpoint(t *testing.T) {
	options, err := ParseOptions(nil)
	if err != nil || options != (Options{URL: "https://docs.qq.com/openapi/mcp", ToolLoading: "on-demand"}) {
		t.Fatal(options, err)
	}
}

func TestRegistersForThePluginLifetime(t *testing.T) {
	e := boot(t, nil)
	// A loopback endpoint that answers nothing: the manager owns the
	// connection, so the server stays unauthorized and unreachable here.
	unreachable := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(unreachable.Close)
	fiber, err := e.mountConnector(map[string]any{"url": unreachable.URL + "/mcp", "toolLoading": "eager"})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the Tencent Docs entry", func() bool { return e.view() != nil })
	view := e.view()
	// Without a reachable endpoint the manager reports the failed connection
	// rather than leaving the entry connecting.
	eventually(t, "a settled connection status", func() bool {
		view = e.view()
		return view != nil && view.Status.State != "connecting"
	})
	if state := view.Status.State; state != "failed" && state != mcpaccount.PhaseWaitingBrowser {
		t.Fatalf("state %q", state)
	}
	if text := e.promptText(); !strings.Contains(text, guidance) {
		t.Fatalf("guidance missing from the prompt: %q", text)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if view := e.view(); view != nil {
		t.Fatalf("entry kept: %+v", view)
	}
	if text := e.promptText(); strings.Contains(text, guidance) {
		t.Fatal("guidance leaked after disposal")
	}
}

func TestShowsTheAccountWhileTheAccountRegistryRuns(t *testing.T) {
	e := boot(t, nil)
	mount(t, e.root, ca.Plugin{}, nil)
	mount(t, e.root, mcpaccount.Plugin{}, nil)
	accounts, ok := cordis.Get(e.root, ca.Key)
	if !ok {
		t.Fatal("connectorAccounts is not provided")
	}
	first := func() ca.ConnectorAccountsView {
		var view ca.ConnectorAccountsView
		signal, cancel := context.WithCancel(context.Background())
		_ = accounts.Watch(signal, func(v ca.ConnectorAccountsView) error { view = v; cancel(); return context.Canceled })
		return view
	}
	fiber, err := e.mountConnector(nil)
	if err != nil {
		t.Fatal(err)
	}
	view := first()
	if len(view.Accounts) != 1 {
		t.Fatalf("%+v", view)
	}
	account := view.Accounts[0]
	if account.Key != "mcp:tencent-docs" || account.PackageName != PackageName {
		t.Fatalf("%+v", account)
	}
	copyJSON, err := json.Marshal(account.Copy)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"Tencent Docs account", "Connect Tencent Docs", "Connect your Tencent Docs account"} {
		if !strings.Contains(string(copyJSON), text) {
			t.Fatalf("copy %s lacks %q", copyJSON, text)
		}
	}
	// The unreachable endpoint leaves the account unavailable rather than
	// disconnected; both are the connector's own accounting of the entry.
	if account.Display.Phase != "disconnected" && account.Display.Phase != "unavailable" {
		t.Fatalf("display %+v", account.Display)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if view := first(); len(view.Accounts) != 0 {
		t.Fatalf("%+v", view)
	}
}

func TestRefusesAConfiguredName(t *testing.T) {
	e := boot(t, map[string]any{ServerName: map[string]any{
		"transport": "streamable-http", "url": "https://tencent-docs.example/mcp", "enabled": false,
	}})
	if _, err := e.mountConnector(nil); err == nil || !strings.Contains(err.Error(), "server \"tencent-docs\" is already configured or registered") {
		t.Fatal(err)
	}
	if text := e.promptText(); strings.Contains(text, guidance) {
		t.Fatal("guidance leaked")
	}
}

func TestRefusesAConfiguredCredentialKey(t *testing.T) {
	e := boot(t, map[string]any{"tracker": map[string]any{
		"transport": "streamable-http", "url": "https://tracker.example/mcp",
		"oauth": map[string]any{"credentialKey": CredentialKey}, "enabled": false,
	}})
	if _, err := e.mountConnector(nil); err == nil || !strings.Contains(err.Error(), "OAuth credentialKey is already assigned to another server") {
		t.Fatal(err)
	}
	if text := e.promptText(); strings.Contains(text, guidance) {
		t.Fatal("guidance leaked")
	}
}
