// The tool path the agent loop walks: a session's scope must reach a root
// registry, and the built-in tools must be inside it.
package desktophost

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	coresession "github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// createSession returns the id of a fresh session in the booted tree.
func createSession(t *testing.T, host *Host) string {
	t.Helper()
	svc, _ := host.Session().App.Ctx.Get(gateway.Key)
	conn, _ := host.Session().App.Ctx.Get(connection.Key)
	out, err := svc.Invoke(gateway.InvokeRemoteRequest{
		Namespace: "session", Method: "create",
		Args:   map[string]json.RawMessage{"request": json.RawMessage(`{}`)},
		Peer:   conn.BrowserPeer(),
		Signal: context.Background(),
	})
	if err != nil {
		t.Fatalf("session/create: %v", err)
	}
	raw, _ := json.Marshal(out)
	var created struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(raw, &created); err != nil || created.SessionID == "" {
		t.Fatalf("session/create -> %s", raw)
	}
	return created.SessionID
}

// TestTheAgentLoopHasAToolRootAndBuiltInTools proves the wiring the agent loop
// depends on: a mounted root registry, the native tools inside it, and the tool
// schemas the provider request actually carries.
func TestTheAgentLoopHasAToolRootAndBuiltInTools(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ZEOKEEL_HOME", home)
	host, err := Start(Options{Home: home})
	if err != nil {
		t.Fatalf("boot: %v", err)
	}
	defer host.Stop()
	session := host.Session()

	// 1. The composition mounts the native root registry and the agent loop.
	l, _ := session.App.Ctx.Get(loader.ServiceKey)
	state := map[string]string{}
	for _, entry := range l.Entries() {
		switch entry.Name() {
		case "@deepseek-ai/dsh-tool-registry-native", "@deepseek-ai/dsh-agent-loop", "@deepseek-ai/dsh-tools":
			fiber := entry.Fiber()
			if fiber == nil {
				state[entry.Name()] = "no-fiber"
				continue
			}
			state[entry.Name()] = fiber.State().String()
		}
	}
	sort.Strings([]string{})
	for _, name := range []string{"@deepseek-ai/dsh-tools", "@deepseek-ai/dsh-tool-registry-native", "@deepseek-ai/dsh-agent-loop"} {
		if state[name] != "active" {
			t.Fatalf("%s is %q, want active", name, state[name])
		}
	}

	// 2. The root offers the session the built-in tools the loop calls.
	sessionID := createSession(t, host)
	agents, ok := session.App.Ctx.Get(agent.Key)
	if !ok || agents == nil {
		t.Fatal("no agents service")
	}
	value, found := agents.Get(coresession.SessionID(sessionID))
	if !found || value == nil {
		t.Fatalf("agent for %s not found", sessionID)
	}
	service, ok := session.App.Ctx.Get(tools.Key)
	if !ok || service == nil {
		t.Fatal("no tools service")
	}
	definitions, err := service.GetAll(scope.ScopeOf(value.Ctx()))
	if err != nil {
		t.Fatalf("tools.GetAll: %v", err)
	}
	names := make([]string, 0, len(definitions))
	for _, definition := range definitions {
		names = append(names, definition.Name)
	}
	sort.Strings(names)
	t.Logf("session tools (%d): %v", len(names), names)
	if len(names) == 0 {
		t.Fatal("the session's scope offers no tools")
	}

	// 3. The turn's own record carries those schemas: sending a prompt writes
	// the provider request into the session log, tools included. Without a
	// credential the turn fails afterwards, which is the expected outcome here
	// and proof that the request was built and sent.
	sendPrompt(t, host, sessionID, "hi")
	logText := readSessionLog(t, home, sessionID)
	if !containsSub(logText, `"tools"`) {
		t.Fatal("the provider request carries no tools")
	}
	for _, required := range []string{"bash", "read", "write", "edit"} {
		if !containsSub(logText, `"`+required+`"`) {
			t.Fatalf("tool %q missing from the provider request", required)
		}
	}
	if !containsSub(logText, "MISSING_CREDENTIAL") {
		t.Fatal("the turn did not report the credential failure")
	}
}

// sendPrompt queues one text prompt in the session and waits for the turn.
func sendPrompt(t *testing.T, host *Host, sessionID, text string) {
	t.Helper()
	svc, _ := host.Session().App.Ctx.Get(gateway.Key)
	conn, _ := host.Session().App.Ctx.Get(connection.Key)
	request, err := json.Marshal(map[string]any{
		"requestId": "tool-wiring", "sessionId": sessionID, "mode": "queue",
		"content": []any{map[string]any{"type": "text", "text": text}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Invoke(gateway.InvokeRemoteRequest{
		Namespace: "session", Method: "prompt",
		Args: map[string]json.RawMessage{"request": request}, Peer: conn.BrowserPeer(),
		Signal: context.Background(),
	}); err != nil {
		t.Fatalf("session/prompt: %v", err)
	}
	time.Sleep(5 * time.Second)
}

// readSessionLog decodes the session's persisted log (zstd jsonl).
func readSessionLog(t *testing.T, home, sessionID string) string {
	t.Helper()
	var logPath string
	_ = filepath.Walk(filepath.Join(home, "sessions"), func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && filepath.Ext(path) == ".zstd" &&
			strings.Contains(path, string(sessionID)) {
			logPath = path
		}
		return nil
	})
	if logPath == "" {
		t.Fatal("no session log was written")
	}
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	decoder, err := zstd.NewReader(nil)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := decoder.DecodeAll(raw, nil)
	if err != nil {
		t.Fatalf("decode session log: %v", err)
	}
	return string(plain)
}

func containsSub(s, sub string) bool { return strings.Contains(s, sub) }
