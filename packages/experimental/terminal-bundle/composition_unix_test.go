//go:build !windows

// Go-only acceptance test: the bundle's published patch, applied to a root
// cordis.yml through the real Loader (app-boot overlay patches and the root
// include), mounts every row, and the composed tools drive a real /bin/sh
// sidebar terminal end to end.

package terminalbundle

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/internal/registry"
	terminalcontroller "github.com/zeokeel/zeokeel/packages/api/terminal-controller"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/third_party/loader"

	_ "github.com/zeokeel/zeokeel/packages/core/session"
	_ "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	_ "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	_ "github.com/zeokeel/zeokeel/packages/experimental/terminal-panel"
	_ "github.com/zeokeel/zeokeel/packages/experimental/tool-terminal"
	_ "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	_ "github.com/zeokeel/zeokeel/packages/jobs/jobs-local"
	_ "github.com/zeokeel/zeokeel/packages/jobs/tool-jobs"
	_ "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	_ "github.com/zeokeel/zeokeel/packages/session/session-projection"
	_ "github.com/zeokeel/zeokeel/packages/session/working-directory"
	_ "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
	_ "github.com/zeokeel/zeokeel/packages/terminal/terminal"
	_ "github.com/zeokeel/zeokeel/packages/typert/registry"
)

func baseConfig(root string) string {
	quoted, _ := json.Marshal(root)
	return fmt.Sprintf(`- name: '@deepseek-ai/dsh-session'
- name: '@deepseek-ai/dsh-session-projection'
- name: '@deepseek-ai/dsh-agent'
- name: '@deepseek-ai/dsh-system-prompt'
- name: '@deepseek-ai/dsh-tools'
- name: '@deepseek-ai/dsh-tool-registry-native'
- name: '@deepseek-ai/dsh-typert-registry'
- name: '@deepseek-ai/dsh-fs-local'
  config:
    cwd: %[1]s
- name: '@deepseek-ai/dsh-working-directory'
  config:
    defaultDirectory: %[1]s
- name: '@deepseek-ai/dsh-sandbox-policy'
  config:
    mode: danger-full-access
    workspaceRoot: %[1]s
- name: '@deepseek-ai/dsh-subprocess-local'
- name: '@deepseek-ai/dsh-api-terminal-controller'
  config:
    shell:
      path: /bin/sh
      name: sh
      args: ['-i']
    shellCandidates: []
- name: '@deepseek-ai/dsh-jobs-local'
- name: '@deepseek-ai/dsh-tool-jobs'
`, quoted)
}

func TestTheBundlePatchMountsEveryRowAndDrivesARealSidebarTerminal(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(root, "cordis.yml")
	patchPath := filepath.Join(root, "cordis.patch.yml")
	if err := os.WriteFile(configPath, []byte(baseConfig(root)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(patchPath, []byte(Patch), 0o600); err != nil {
		t.Fatal(err)
	}
	patches, err := appboot.LoadOverlayPatches("zeokeel", patchPath)
	if err != nil {
		t.Fatal(err)
	}
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	l, _, err := loader.Start(ctx, loader.Options{BaseDir: root, Lookup: registry.Lookup})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := appboot.MountRootInclude(l, configPath, patches); err != nil {
		t.Fatal(err)
	}
	ctx.WhenIdle()
	ids := map[string]bool{}
	for _, entry := range l.Entries() {
		ids[entry.ID()] = true
		if entry.Disabled() || entry.IsGroup() {
			continue
		}
		if !entry.Active() {
			t.Fatalf("entry %s (%s) did not activate", entry.Name(), entry.ID())
		}
	}
	for _, row := range append([]Row{Group}, Rows...) {
		if !ids[appboot.RootIncludeID+":"+row.ID] {
			t.Fatalf("patch row %s was not inserted: %v", row.ID, ids)
		}
	}

	owner := agenttest.New(ctx, "bundle-session", "")
	agents, _ := cordis.Get(ctx, coreagent.Key)
	if _, err := agents.Register(ctx, owner); err != nil {
		t.Fatal(err)
	}
	service, _ := cordis.Get(ctx, tools.Key)
	number := 0
	call := func(name string, args any) string {
		t.Helper()
		number++
		encoded, _ := json.Marshal(args)
		batch, err := service.Execute(tools.ToolBatchInput{
			Calls:  []llm.ContentBlock{{Type: "tool-call", ID: llm.ToolCallID(fmt.Sprintf("bundle-%d", number)), Name: name, Arguments: string(encoded)}},
			Signal: context.Background(), Agent: owner,
		})
		if err != nil {
			t.Fatal(err)
		}
		result := batch.Results[0].Result
		var parts []string
		for _, block := range result.Content {
			parts = append(parts, block.Text)
		}
		out := strings.Join(parts, "")
		if result.IsError {
			t.Fatalf("%s: %s", name, out)
		}
		return out
	}

	if got := call("terminal_open", map[string]any{"type": "shell", "name": "dev"}); !strings.Contains(got, "started terminal session pty-1 (dev) [type: shell]") {
		t.Fatalf("%q", got)
	}
	controller, _ := cordis.Get(ctx, terminalcontroller.Key)
	if listed := controller.List(string(owner.ID())); len(listed) != 1 || listed[0].Title != "dev" || listed[0].Origin != "agent" || listed[0].Cwd != root {
		t.Fatalf("%+v", listed)
	}
	if got := call("terminal_send", map[string]any{"sessionId": "pty-1", "text": "export KEEP=bundle"}); !strings.Contains(got, "[wait: stdin_read]") {
		t.Fatalf("%q", got)
	}
	if got := call("terminal_send", map[string]any{"sessionId": "pty-1", "text": `printf "keep=%s\n" "$KEEP"`}); !strings.Contains(got, "keep=bundle") {
		t.Fatalf("%q", got)
	}
	if got := call("terminal_read", map[string]any{"sessionId": "pty-1"}); !strings.Contains(got, "keep=bundle") {
		t.Fatalf("%q", got)
	}
	if got := call("terminal_list", map[string]any{}); !strings.Contains(got, "pty-1 (dev) [shell] running") {
		t.Fatalf("%q", got)
	}
	if got := call("user_terminal_list", map[string]any{}); got != "(no user terminals)" {
		t.Fatalf("%q", got)
	}
	if got := call("terminal_close", map[string]any{"sessionId": "pty-1"}); got != "closed terminal session pty-1" {
		t.Fatalf("%q", got)
	}
	if listed := controller.List(string(owner.ID())); len(listed) != 0 {
		t.Fatalf("%+v", listed)
	}
}
