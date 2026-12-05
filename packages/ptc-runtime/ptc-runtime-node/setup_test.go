// Port of DSH packages/ptc-runtime/ptc-runtime-node/tests/setup.ts, plus the
// Go test-binary glue (sandbox launcher, Node availability).

package ptcruntimenode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxlocal "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-local"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
)

// nodeNote explains a relaxed version check on development machines.
var nodeNote string

func TestMain(m *testing.M) {
	if code, handled := sandboxlocal.HiddenCommand(os.Args[1:], os.Stdout, os.Stderr); handled {
		os.Exit(code)
	}
	// Materialize bootstraps inside the test's own temporary tree.
	// Not under /tmp: confined workspace-write processes get a private /tmp.
	cache, err := os.UserCacheDir()
	if err != nil {
		cache = ""
	}
	_ = os.MkdirAll(cache, 0o755)
	root, err := os.MkdirTemp(cache, "zeokeel-ptc-bootstrap-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	bootstrapRoot = func() string { return root }
	// The specs exercise DSH's runtime script; a development Node older than
	// DSH's engines range still runs it, so the suite relaxes only the
	// version gate (TestNodeVersionRequirement pins the production range).
	if path, err := exec.LookPath("node"); err == nil {
		if out, err := exec.Command(path, "--version").Output(); err == nil && !SatisfiesNodeRequirement(string(out)) {
			nodeNote = fmt.Sprintf("node %s is outside %s; version gate relaxed for tests", string(out), NodeVersionRequirement)
			nodeVersionSupported = func(string) bool { return true }
		}
	}
	code := m.Run()
	_ = os.RemoveAll(root)
	os.Exit(code)
}

// requireNode skips a spec that needs the user's Node.
func requireNode(t *testing.T) {
	t.Helper()
	if _, err := LocateNode(); err != nil {
		t.Skipf("Node runtime unavailable: %v", err)
	}
}

func mountPlugin(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) (*cordis.Fiber, error) {
	t.Helper()
	fiber, err := ctx.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
		if err == nil {
			err = errors.New("plugin did not activate")
		}
	}
	return fiber, err
}

func mustPlugin(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := mountPlugin(t, ctx, plugin, config)
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	return fiber
}

type policyConfig struct {
	mode          string
	workspaceRoot string
}

type mounted struct {
	root    cordis.Context
	runtime *NodePtcRuntime
	fiber   *cordis.Fiber
	plugin  *Plugin
}

// mountServices mounts the services the provider injects (DSH setup.ts).
func mountServices(t *testing.T, policy policyConfig) cordis.Context {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mustPlugin(t, root, session.Plugin{}, nil)
	mustPlugin(t, root, fslocal.Plugin{}, map[string]any{})
	mustPlugin(t, root, subprocesslocal.Plugin{}, nil)
	mustPlugin(t, root, &sandboxlocal.Plugin{}, map[string]any{})
	mustPlugin(t, root, sessionprojection.Plugin{}, nil)
	mode := policy.mode
	if mode == "" {
		mode = sandbox.ModeDangerFullAccess
	}
	config := map[string]any{"mode": mode}
	if policy.workspaceRoot != "" {
		config["workspaceRoot"] = policy.workspaceRoot
	}
	mustPlugin(t, root, &sandboxpolicy.Plugin{}, config)
	return root
}

// mountConfiguredRuntime mounts the provider with its exact configuration.
func mountConfiguredRuntime(t *testing.T, config map[string]any, policy policyConfig) *mounted {
	t.Helper()
	root := mountServices(t, policy)
	plugin := &Plugin{}
	fiber := mustPlugin(t, root, plugin, config)
	return &mounted{root: root, runtime: plugin.Runtime, fiber: fiber, plugin: plugin}
}

// mountRuntime mounts the provider; suites exercise function bodies unless
// the configuration names an execution mode.
func mountRuntime(t *testing.T, config map[string]any, policy policyConfig) *mounted {
	t.Helper()
	merged := map[string]any{"executionMode": ExecutionPerCall}
	for key, value := range config {
		merged[key] = value
	}
	return mountConfiguredRuntime(t, merged, policy)
}

func tempWorkspace(t *testing.T) (root, cwd string) {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	root, err = os.MkdirTemp(home, ".dsh-node-runtime-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	root, _ = filepath.EvalSymlinks(root)
	cwd = filepath.Join(root, "workspace")
	if err := os.Mkdir(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	return root, cwd
}

func (m *mounted) run(t *testing.T, request ptcruntime.PtcRunRequest) ptcruntime.PtcRunResult {
	t.Helper()
	spec, err := m.runtime.Resolve(request)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	result, err := m.runtime.Run(spec)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	return result
}

func ms(value float64) *float64 { return &value }

func texts(result ptcruntime.PtcRunResult) []string {
	out := []string{}
	for _, block := range result.Output {
		if block.Type == "text" {
			out = append(out, block.Text)
		}
	}
	return out
}

func tools(functions map[string]ptcruntime.PtcBindingFunction) []ptcruntime.PtcBindingNamespace {
	return []ptcruntime.PtcBindingNamespace{{Global: "tools", Functions: functions, ErrorClass: &ptcruntime.PtcBindingErrorClass{Name: "ToolCallError", MemberNameProperty: "toolName"}}}
}

func echo(_ context.Context, args any) (ptcruntime.PtcJsonValue, error) { return args, nil }
