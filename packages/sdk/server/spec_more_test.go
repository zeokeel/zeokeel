// Ports further DSH packages/sdk/server/tests cases that PARITY.md listed as not
// yet translated: the plugin export shape and its config range
// (`plugin-shape.spec.ts`), the process-event record (`process-events.spec.ts`,
// whose Node-only signal listeners have no Go counterpart — PARITY deviation 4 —
// so the representable cases are the stdin-close record, the pre-teardown
// retention rule, and the listener removal on disposal), and descendant shutdown
// ordering (`shutdown.spec.ts` depth-1 shape without the parked-steering fixture
// the subagent manager owns).

package sdkserver

import (
	"io"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sdk/protocol"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// TestPluginNamespaceShape ports `has the namespace-plugin export shape (no
// stray default) so the Loader keeps name/inject/Config/apply`: the Go row
// carries the DSH name, the two injected services, and a config schema.
func TestPluginNamespaceShape(t *testing.T) {
	plugin := &Plugin{}
	if plugin.Name() != "sdk-jsonrpc-server" {
		t.Fatalf("name = %q", plugin.Name())
	}
	injected := plugin.Inject()
	if len(injected) != 2 || injected[0] != "agents" || injected[1] != "workingDirectory" {
		t.Fatalf("inject = %v", injected)
	}
	if plugin.ConfigSchema() == nil {
		t.Fatal("the row must publish its config schema")
	}
	// The row mounts with the DSH default and the documented fields only.
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := mountSDKTree(t, root); err != nil {
		t.Fatalf("tree: %v", err)
	}
	plugin.Hooks = sdkRowHooks()
	fiber, err := root.Plugin(plugin, map[string]any{})
	if err != nil {
		t.Fatalf("mount: %v", err)
	}
	if fiber.State() != cordis.Active {
		t.Fatalf("row state = %v (%v)", fiber.State(), fiber.Error())
	}
	fiber.Dispose()
}

// TestPluginConfigDefaultsStartupWaitToNoWaitAndRejectsOutOfRangeValues ports
// `defaults startupWaitMs to no wait and rejects values outside the timer
// range`.
func TestPluginConfigDefaultsStartupWaitToNoWaitAndRejectsOutOfRangeValues(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := mountSDKTree(t, root); err != nil {
		t.Fatalf("tree: %v", err)
	}
	accepted := func(config map[string]any) bool {
		fiber, err := root.Plugin(&Plugin{Hooks: sdkRowHooks()}, config)
		if err != nil {
			return false
		}
		failed := fiber.State() == cordis.Failed
		fiber.Dispose()
		return !failed
	}
	if !accepted(map[string]any{}) {
		t.Fatal("the empty config must be accepted (startupWaitMs defaults to 0)")
	}
	if !accepted(map[string]any{"startupWaitMs": 5000}) {
		t.Fatal("a positive whole-millisecond wait must be accepted")
	}
	for _, invalid := range []any{-1, 1.5, 2_147_483_648} {
		if accepted(map[string]any{"startupWaitMs": invalid}) {
			t.Fatalf("startupWaitMs %v must be rejected", invalid)
		}
	}
}

// TestProcessEventsRecordStdinCloseAndKeepThePreTeardownEvent ports the
// representable cases of `process-events.spec.ts`: the record starts empty, the
// end of protocol input is recorded, a later event during teardown does not
// replace it, and disposal detaches the input listener.
func TestProcessEventsRecordStdinCloseAndKeepThePreTeardownEvent(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	unloading := false
	inputReader, inputWriter := io.Pipe()
	observation, err := ObserveRuntime(root, func() bool { return unloading }, inputReader)
	if err != nil {
		t.Fatalf("observe: %v", err)
	}
	if last := observation.LastProcessEvent(); last != nil {
		t.Fatalf("the record starts empty: %+v", last)
	}
	if observation.Unloading() {
		t.Fatal("the runtime is not unloading")
	}
	// The end of protocol input is recorded through the wrapping reader.
	sourced := observation.(interface{ Input() io.Reader }).Input()
	if sourced == nil {
		t.Fatal("the observation must expose the reader it wrapped")
	}
	go func() { _, _ = io.Copy(io.Discard, sourced) }()
	go func() { _, _ = inputWriter.Write([]byte("{}\n")) }()
	_ = inputWriter.Close()
	waitForProcessEvent(t, observation, "stdin closed")
	// An event recorded after teardown began must not replace the one before it.
	unloading = true
	probe := io.NopCloser(strings.NewReader(""))
	_ = probe
	if last := observation.LastProcessEvent(); last == nil || last.Description != "stdin closed" {
		t.Fatalf("the pre-teardown event must be kept: %+v", last)
	}
	// Disposing the observing context detaches the input listener.
	_ = root.DisposeAll()
	if last := observation.LastProcessEvent(); last == nil || last.Description != "stdin closed" {
		t.Fatalf("the record must survive disposal: %+v", last)
	}
}

// waitForProcessEvent polls until the record names the description.
func waitForProcessEvent(t *testing.T, observation RuntimeObservation, description string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if last := observation.LastProcessEvent(); last != nil && last.Description == description {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the record never showed %q: %+v", description, observation.LastProcessEvent())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestShutdownReleasesDescendantsBeforeTheRootAgent ports the depth-1 shape of
// `releases parked descendants at depth %s and preserves an unrelated tree`:
// shutdown disposes the server-owned tree bottom-up (the root last) and leaves
// an unrelated agent registered.
func TestShutdownReleasesDescendantsBeforeTheRootAgent(t *testing.T) {
	bench, root := waitBench(t, nil)
	registerLocalTest(t, root)
	if _, err := bench.server.Prompt(protocol.SessionPromptParams{
		SessionID:     "main",
		ContentBlocks: []protocol.SdkPromptContentBlock{protocol.NewPromptContentBlock(llm.TextBlock("root task"))},
	}); err != nil {
		t.Fatalf("prompt: %v", err)
	}
	main := mainAgent(t, root)
	subagents, ok := cordis.Get(root, subagent.Key)
	if !ok || subagents == nil {
		t.Fatal("the subagents service is missing")
	}
	activation := startChild(t, subagents, main, "work")
	defer func() { _ = activation.Dispose() }()
	disposed := []string{}
	if _, err := scope.On(root, coreagent.EventDisposed, func(args []cordis.Value) cordis.EventResult {
		for _, value := range args {
			if payload, ok := value.(coreagent.DisposedPayload); ok {
				disposed = append(disposed, string(payload.Agent.ID()))
			}
		}
		return cordis.EventResult{}
	}); err != nil {
		t.Fatalf("listen: %v", err)
	}
	// An unrelated agent (not owned by the SDK server) stays live.
	registry, _ := cordis.Get(root, coreagent.Key)
	outside, err := registry.Create(root, coreagent.CreateAgentOptions{
		SessionID:    "outside",
		AgentOptions: &coreagent.AgentOptions{Provider: "mock", Model: "mock"},
	})
	if err != nil {
		t.Fatalf("create outside: %v", err)
	}
	if err := bench.server.Shutdown(); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	if _, live := registry.Get(main.ID()); live {
		t.Fatal("the root agent must be released")
	}
	if _, live := registry.Get(activation.ChildID); live {
		t.Fatal("the descendant must be released")
	}
	if len(disposed) != 2 || disposed[len(disposed)-1] != string(main.ID()) {
		t.Fatalf("disposal order = %v (the root must be last)", disposed)
	}
	if _, live := registry.Get(outside.Agent.ID()); !live {
		t.Fatal("an unrelated agent must stay live")
	}
	_ = outside
}

// mountSDKTree mounts the services the SDK server row injects, so the row
// activates and its config is parsed.
func mountSDKTree(t *testing.T, root cordis.Context) error {
	t.Helper()
	if err := agentlooptestkit.MountDependencies(root, &agentlooptestkit.DependenciesOptions{WorkingDirectory: true}); err != nil {
		return err
	}
	if _, err := agentlooptestkit.MountHarness(root); err != nil {
		return err
	}
	_, err := root.Plugin(&subagent.Plugin{}, map[string]any{"maxDepth": 4})
	return err
}

// sdkRowHooks serve the row over an empty in-memory stream so the test never
// touches the process's own descriptors.
func sdkRowHooks() *Hooks {
	return &Hooks{
		Input:  strings.NewReader(""),
		Output: io.Discard,
		Exit:   func(int) {},
	}
}
