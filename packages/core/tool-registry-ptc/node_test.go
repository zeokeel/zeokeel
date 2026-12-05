// Go-only end-to-end coverage: `run_code` programs executed by DSH's
// embedded runtime script on the user's Node (ptc-runtime-node), calling
// registry bindings through the real binding bridge.

package toolregistryptc

import (
	"github.com/zeokeel/zeokeel/internal/testenv"

	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	ptcruntimenode "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime-node"
	sandboxlocal "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-local"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
)

func TestMain(m *testing.M) {
	if code, handled := sandboxlocal.HiddenCommand(os.Args[1:], os.Stdout, os.Stderr); handled {
		os.Exit(code)
	}
	os.Exit(m.Run())
}

// testNode finds the user's Node. A development Node older than DSH's
// engines range still runs the runtime script, so the tests relax only the
// version gate (production keeps ptcruntimenode.LocateNode).
func testNode(t *testing.T) func() (string, error) {
	t.Helper()
	path, err := exec.LookPath("node")
	if err != nil {
		testenv.SkipDependency(t, "the Node runtime", err)
	}
	return func() (string, error) { return path, nil }
}

func setupNode(t *testing.T) *harness {
	t.Helper()
	locate := testNode(t)
	// Not under /tmp: the runtime's sandbox may give processes a private /tmp.
	// A read-only home (CI sandboxes) falls back to the build's TMPDIR so the
	// end-to-end coverage still runs there.
	base := ""
	if home, err := os.UserHomeDir(); err == nil {
		base = home
	}
	dir, err := os.MkdirTemp(base, ".zeokeel-ptc-registry-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mount(t, root, session.Plugin{}, nil)
	mount(t, root, sp.Plugin{}, nil)
	mount(t, root, &systemprompt.Plugin{}, map[string]any{"includeHarnessIdentity": false})
	mount(t, root, fslocal.Plugin{}, map[string]any{"cwd": dir})
	mount(t, root, subprocesslocal.Plugin{}, nil)
	mount(t, root, &sandboxlocal.Plugin{}, map[string]any{})
	mount(t, root, &sandboxpolicy.Plugin{}, map[string]any{"mode": "danger-full-access"})
	mount(t, root, &workingdirectory.Plugin{}, map[string]any{"defaultDirectory": dir})
	mount(t, root, &tools.Plugin{}, nil)
	mount(t, root, &ptcruntimenode.Plugin{LocateNode: locate}, map[string]any{"executionMode": ptcruntimenode.ExecutionPerCall})
	plugin := &Plugin{}
	fiber := mount(t, root, plugin, nil)
	h := &harness{root: root, dir: dir, registry: plugin.Registry, fiber: fiber}
	h.tools, _ = cordis.Get(root, tools.Key)
	h.prompt, _ = cordis.Get(root, systemprompt.Key)
	h.store, _ = cordis.Get(root, session.Key)
	return h
}

func TestNodeRunsProgramsAgainstRegistryBindings(t *testing.T) {
	h := setupNode(t)
	calls := h.registerEcho(t, "echo")
	a := h.agent(t)
	result := h.runCode(t, `const first = await tools.echo({ value: "a" })
const [second, third] = await Promise.all([tools.echo({ value: "b" }), tools.echo({ value: "c" })])
inspect([first, second, third].join(","))`, runExtras{agent: a})
	got := valueOf(t, result)
	if strings.Join(got.Logs, "") != "echo:a,echo:b,echo:c\n" {
		t.Fatalf("%q", got.Logs)
	}
	// ptc-runtime-node invokes each binding message on its own goroutine, so
	// calls submitted together under Promise.all reach the registry in
	// either order (see PARITY.md); sequential awaits stay ordered.
	got2 := calls()
	if len(got2) != 3 || got2[0] != "a" || !slices.Contains(got2, "b") || !slices.Contains(got2, "c") {
		t.Fatal(got2)
	}
	if starts := ptcEvents(t, a, EventPtcDispatchStart); len(starts) != 3 {
		t.Fatal(starts)
	}
}

func TestNodeSurfacesToolCallErrorsAndProgramFailures(t *testing.T) {
	h := setupNode(t)
	h.registerEcho(t, "echo")
	result := h.runCode(t, `try { await tools.echo({}) } catch (error) { inspect(error.name + ":" + error.toolName) }`, runExtras{})
	if got := valueOf(t, result); strings.Join(got.Logs, "") != "ToolCallError:echo\n" {
		t.Fatalf("%q", got.Logs)
	}
	result = h.runCode(t, `inspect("before"); throw new Error("boom")`, runExtras{})
	if !result.IsError || errorCode(result) != CODE_RUN_FAILED || !strings.Contains(result.Error.Message, "code run failed (exception)") ||
		!strings.Contains(result.Error.Message, "boom") || !strings.Contains(result.Error.Message, "Captured output:\nbefore") {
		t.Fatal(result.Error)
	}
}

func TestNodeProjectsTheRuntimeSchema(t *testing.T) {
	h := setupNode(t)
	schema, err := tools.ProjectToolSchema(h.registry.Entry(), false)
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, schema.Description, "Execute a TypeScript program against the available tools")
	mustContain(t, string(schema.Parameters), `"code"`, `"description"`, "timeoutMs", "sandbox_permissions")
}
