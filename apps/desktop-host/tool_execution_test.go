// The built-in tools actually run: each call goes through the session's own
// tool service (the path the agent loop uses), with the schemas the model sees.
package desktophost

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	coresession "github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// toolCaller runs one tool for a session and returns the result text.
func toolCaller(t *testing.T, host *Host, sessionID string) func(name string, input map[string]any) (string, bool) {
	t.Helper()
	web := host.Session()
	agents, _ := web.App.Ctx.Get(agent.Key)
	value, found := agents.Get(coresession.SessionID(sessionID))
	if !found || value == nil {
		t.Fatalf("agent for %s not found", sessionID)
	}
	service, _ := web.App.Ctx.Get(tools.Key)
	viewing := scope.ScopeOf(value.Ctx())
	return func(name string, input map[string]any) (string, bool) {
		if _, err := service.Get(name, viewing); err != nil {
			return err.Error(), false
		}
		arguments, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		result, err := service.Execute(tools.ToolBatchInput{
			Calls: []llm.ContentBlock{{Type: llm.BlockToolCall, ID: "call-1", Name: name, Arguments: string(arguments)}},
			Agent: value,
		})
		if err != nil {
			return err.Error(), false
		}
		raw, _ := json.Marshal(result)
		return string(raw), !strings.Contains(string(raw), `"IsError":true`)
	}
}

// TestBuiltInToolsExecute covers the families a session needs: reading and
// searching the workspace, running a command, writing, and the todo list.
func TestBuiltInToolsExecute(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ZEOKEEL_HOME", home)
	// `bash` is confined by the session's sandbox, and a host without a usable
	// backend (no bubblewrap, no Landlock) refuses to run it at all. This test is
	// about the tool reaching the shell, not about the confinement, so it runs
	// the call unconfined — the same switch an operator uses with
	// DSH_PERMISSION_MODE=danger-full-access.
	t.Setenv("DSH_PERMISSION_MODE", "danger-full-access")
	workspace := filepath.Join(home, "proj")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(workspace, "hello.txt")
	if err := os.WriteFile(source, []byte("needle in a haystack\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	host, err := Start(Options{Home: home})
	if err != nil {
		t.Fatalf("boot: %v", err)
	}
	defer host.Stop()
	call := toolCaller(t, host, createSession(t, host))

	cases := []struct {
		name  string
		input map[string]any
		want  string
	}{
		{"read", map[string]any{"file_path": source}, "needle in a haystack"},
		{"glob", map[string]any{"pattern": "*.txt", "path": workspace}, "hello.txt"},
		{"grep", map[string]any{"pattern": "needle", "path": workspace}, "needle in a haystack"},
		{"bash", map[string]any{"command": "echo zeokeel-tool-ok", "description": "print a marker"}, "zeokeel-tool-ok"},
		{"write", map[string]any{"file_path": filepath.Join(workspace, "out.txt"), "content": "written"}, `"operation":"create"`},
		{"edit", map[string]any{"file_path": filepath.Join(workspace, "out.txt"), "old_string": "written", "new_string": "edited"}, `"after":"edited"`},
		{"todo_write", map[string]any{"todos": []any{map[string]any{"content": "try a tool", "status": "pending"}}}, `"pending":1`},
	}
	for _, testCase := range cases {
		output, ok := call(testCase.name, testCase.input)
		if !ok {
			t.Errorf("%s failed: %.400s", testCase.name, output)
			continue
		}
		if !strings.Contains(output, testCase.want) {
			t.Errorf("%s output lacks %q: %.400s", testCase.name, testCase.want, output)
		}
		t.Logf("%-12s ok", testCase.name)
	}
	if data, err := os.ReadFile(filepath.Join(workspace, "out.txt")); err != nil || string(data) != "edited" {
		t.Fatalf("the edit tool did not write the file: %q %v", data, err)
	}
}
