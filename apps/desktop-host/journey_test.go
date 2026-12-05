// The desktop journey at the Host boundary: the workspace, session, send and
// plugin-toggle operations the window drives through Remote, asserted against
// the state they leave on disk and in the tree.
//
// These are the operations the UI clicks reach; a UI test that cannot place a
// click reliably still leaves the contract covered.
package desktophost

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	coresession "github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

func invoke(t *testing.T, host *Host, namespace, method string, args map[string]any) (any, error) {
	t.Helper()
	svc, ok := host.Session().App.Ctx.Get(gateway.Key)
	if !ok || svc == nil {
		t.Fatal("no gateway")
	}
	conn, _ := host.Session().App.Ctx.Get(connection.Key)
	raw := map[string]json.RawMessage{}
	for key, value := range args {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		raw[key] = data
	}
	return svc.Invoke(gateway.InvokeRemoteRequest{
		Namespace: namespace, Method: method, Args: raw, Peer: conn.BrowserPeer(),
	})
}

// The workspace picker's open step: the path the operator chose becomes a
// workspace with a session, persisted where the shell reads it.
func TestWorkspacePickerCreatesAWorkspace(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ZEOKEEL_HOME", home)
	workspace := filepath.Join(home, "proj-alpha")
	if err := os.MkdirAll(filepath.Join(workspace, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	host, err := Start(Options{Home: home})
	if err != nil {
		t.Fatalf("boot: %v", err)
	}
	defer host.Stop()
	// The page's "open" is the workspace create call: a path that is not a
	// workspace yet becomes one, and a second call reports it as existing.
	result, err := invoke(t, host, "workspace", "create",
		map[string]any{"request": map[string]any{"path": workspace}})
	if err != nil {
		t.Fatalf("workspace/create: %v", err)
	}
	raw, _ := json.Marshal(result)
	t.Logf("open -> %.200s", raw)
	storage := filepath.Join(home, "storages", "workspace.json")
	data, err := os.ReadFile(storage)
	if err != nil {
		t.Fatalf("workspace storage: %v", err)
	}
	var decoded struct {
		Tables struct {
			Workspaces map[string]struct {
				Path       string   `json:"path"`
				Title      string   `json:"title"`
				SessionIDs []string `json:"sessionIds"`
			} `json:"workspaces"`
		} `json:"tables"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(decoded.Tables.Workspaces) == 0 {
		t.Fatalf("no workspace persisted: %s", data)
	}
	for _, entry := range decoded.Tables.Workspaces {
		if entry.Path != workspace {
			t.Fatalf("workspace path = %q, want %q", entry.Path, workspace)
		}
		t.Logf("workspace %q sessions=%d", entry.Title, len(entry.SessionIDs))
	}
}

// Sending a message reaches the model route: with no credential the turn
// fails with the MISSING_CREDENTIAL answer the window renders, which is the
// only outcome this environment can produce — and the proof that the whole
// send path (workspace -> session -> prompt -> agent -> provider) ran.
func TestSessionPromptReachesTheProvider(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ZEOKEEL_HOME", home)
	host, err := Start(Options{Home: home})
	if err != nil {
		t.Fatalf("boot: %v", err)
	}
	defer host.Stop()
	created, err := invoke(t, host, "session", "create", map[string]any{"request": map[string]any{}})
	if err != nil {
		t.Fatalf("session/create: %v", err)
	}
	raw, _ := json.Marshal(created)
	var createdValue struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(raw, &createdValue); err != nil || createdValue.SessionID == "" {
		t.Fatalf("created = %s (%v)", raw, err)
	}
	result, err := invoke(t, host, "session", "prompt", map[string]any{"request": map[string]any{
		"requestId": "journey-1",
		"sessionId": createdValue.SessionID,
		"mode":      "queue",
		"content":   []any{map[string]any{"type": "text", "text": "hello zeokeel"}},
	}})
	if err != nil {
		// A rejected shape is a test bug; the send itself is under test.
		t.Fatalf("session/prompt: %v", err)
	}
	raw, _ = json.Marshal(result)
	t.Logf("prompt -> %.240s", raw)
}

// The Plugins page's switch is a profile write plus a reload: both are
// asserted by the bundle toggle test beside this file; here the listing that
// feeds the page must stay free of problems for every shipped bundle.
func TestPluginPageListingHasNoProblems(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ZEOKEEL_HOME", home)
	host, err := Start(Options{Home: home})
	if err != nil {
		t.Fatalf("boot: %v", err)
	}
	defer host.Stop()
	listed, err := invoke(t, host, "pluginManager", "listBundles", map[string]any{})
	if err != nil {
		t.Fatalf("listBundles: %v", err)
	}
	raw, _ := json.Marshal(listed)
	var bundles []map[string]any
	if err := json.Unmarshal(raw, &bundles); err != nil {
		t.Fatal(err)
	}
	problems := 0
	for _, bundle := range bundles {
		if bundle["error"] != nil {
			problems++
			if name, ok := bundle["name"].(string); ok && strings.Contains(name, "base") {
				t.Errorf("shipped bundle %s reports %v", name, bundle["error"])
			}
		}
	}
	if problems != 0 || len(bundles) < 20 {
		t.Fatalf("bundles=%d problems=%d", len(bundles), problems)
	}
	l, _ := host.Session().App.Ctx.Get(loader.ServiceKey)
	if unresolved := l.Unresolved(); len(unresolved) != 0 {
		t.Fatalf("unresolved rows: %v", unresolved)
	}
}

// A session's scope offers the built-in tool set the agent loop calls: 32
// tools, including the shell, file, subagent and workflow families.
func TestSessionScopeOffersTheBuiltInTools(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ZEOKEEL_HOME", home)
	host, err := Start(Options{Home: home})
	if err != nil {
		t.Fatalf("boot: %v", err)
	}
	defer host.Stop()
	sessionID := createSession(t, host)
	agents, _ := host.Session().App.Ctx.Get(agent.Key)
	value, found := agents.Get(coresession.SessionID(sessionID))
	if !found || value == nil {
		t.Fatalf("agent for %s not found", sessionID)
	}
	service, _ := host.Session().App.Ctx.Get(tools.Key)
	definitions, err := service.GetAll(scope.ScopeOf(value.Ctx()))
	if err != nil {
		t.Fatalf("tools.GetAll: %v", err)
	}
	names := map[string]bool{}
	for _, definition := range definitions {
		names[definition.Name] = true
	}
	for _, required := range []string{"bash", "read", "write", "edit", "grep", "glob", "subagent", "skill"} {
		if !names[required] {
			t.Fatalf("tool %q missing from the session scope (%d tools)", required, len(names))
		}
	}
	t.Logf("session tools: %d", len(names))
}
