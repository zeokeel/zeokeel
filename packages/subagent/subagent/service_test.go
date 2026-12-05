// Port of DSH packages/subagent/subagent/tests/service.spec.ts.
//
// The service seam itself: provider registration and its lifecycle events,
// typed refusals before provider startup, the quiet faces of a host without a
// manager, the catalog binding owned by the service fiber, root resolution,
// and the run lifecycle edges.

package subagent_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
)

// stubProvider is the spec's StubProvider: one external backend with fixed
// capabilities and a canned result.
type stubProvider struct {
	name         string
	capabilities subagent.Capabilities
	inherits     bool
	startCount   int
	lastRequest  subagent.ResolvedStartRequest
	startFn      func(subagent.ResolvedStartRequest) (*subagent.Run, error)
}

func (p *stubProvider) Name() string                        { return p.name }
func (p *stubProvider) Capabilities() subagent.Capabilities { return p.capabilities }
func (p *stubProvider) InheritsParentContext() bool         { return p.inherits }
func (p *stubProvider) Start(r subagent.ResolvedStartRequest) (*subagent.Run, error) {
	p.startCount++
	p.lastRequest = r
	if p.startFn != nil {
		return p.startFn(r)
	}
	completed := subagent.NewResultFuture()
	completed.Resolve(subagent.Result{Output: []llm.ContentBlock{llm.TextBlock("ok")}, StopReason: subagent.StopCompleted})
	return &subagent.Run{ID: session.SessionID("child:" + p.name), Result: completed, Dispose: func() error { return nil }}, nil
}

// allCapabilities is the spec's ALL_CAPS provider.
func allCapabilities() subagent.Capabilities {
	return subagent.Capabilities{AgentOptions: true, AgentPreset: true, OutputSchema: true, DepthLimit: true}
}

// noCapabilities is the spec's NO_CAPS provider.
func noCapabilities() subagent.Capabilities { return subagent.Capabilities{} }

// bareService mounts the subagent runtime without the agents service, so no
// manager is ever bound.
func bareService(t *testing.T) (cordis.Context, *subagent.Runtime) {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	mount(t, ctx, session.Plugin{}, nil)
	mount(t, ctx, sessionprojection.Plugin{}, nil)
	mount(t, ctx, fslocal.Plugin{}, nil)
	mount(t, ctx, &systemprompt.Plugin{}, nil)
	mount(t, ctx, &workingdirectory.Plugin{}, map[string]any{"defaultDirectory": t.TempDir()})
	mount(t, ctx, &subagent.Plugin{}, map[string]any{})
	return ctx, mustGet(t, ctx, subagent.Key)
}

// isSubagentCode reports whether err is the typed subagent error with code.
func isSubagentCode(err error, code string) bool {
	var typed *subagent.SubagentError
	return errors.As(err, &typed) && typed.Code == code
}

// TestRuntimeRegistersLooksUpStartsAndRemovesProviders follows one provider
// through registration, dispatch, and removal with its lifecycle events.
func TestRuntimeRegistersLooksUpStartsAndRemovesProviders(t *testing.T) {
	h := compose(t)
	parent := h.createAgent(t, "session-service-providers", t.TempDir())
	var mu sync.Mutex
	var added, removed []string
	if _, err := scope.On(h.root, subagent.EventProviderAdded, func(args []cordis.Value) cordis.EventResult {
		if len(args) > 0 {
			if provider, ok := args[0].(subagent.Provider); ok {
				mu.Lock()
				added = append(added, provider.Name())
				mu.Unlock()
			}
		}
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := scope.On(h.root, subagent.EventProviderRemoved, func(args []cordis.Value) cordis.EventResult {
		if len(args) > 0 {
			if name, ok := args[0].(string); ok {
				mu.Lock()
				removed = append(removed, name)
				mu.Unlock()
			}
		}
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	provider := &stubProvider{name: "alpha", capabilities: allCapabilities()}
	dispose, err := h.runtime.RegisterProvider(provider)
	if err != nil {
		t.Fatal(err)
	}
	if registered, ok := h.runtime.GetProvider("alpha"); !ok || registered != provider {
		t.Fatal("the provider must be resolvable under its name")
	}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "alpha", Label: "alpha", Prompt: []llm.ContentBlock{llm.TextBlock("do a thing")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := started.Result.Wait(waitContext(t, 20*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if result.StopReason != subagent.StopCompleted {
		t.Fatalf("result = %+v", result)
	}
	if provider.startCount != 1 {
		t.Fatalf("startCount = %d", provider.startCount)
	}
	// The resolved request carries the absolute directory captured before
	// startup and the caller's label.
	if provider.lastRequest.Cwd == "" || provider.lastRequest.Label != "alpha" {
		t.Fatalf("start request = %+v", provider.lastRequest)
	}
	dispose()
	if _, ok := h.runtime.GetProvider("alpha"); ok {
		t.Fatal("a disposed registration must leave")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(added) != 1 || added[0] != "alpha" || len(removed) != 1 || removed[0] != "alpha" {
		t.Fatalf("added=%v removed=%v", added, removed)
	}
}

// TestDuplicateAndAbsentProviderNamesAreTyped proves both registry refusals
// carry their stable codes.
func TestDuplicateAndAbsentProviderNamesAreTyped(t *testing.T) {
	h := compose(t)
	parent := h.createAgent(t, "session-service-typed", t.TempDir())
	if _, err := h.runtime.RegisterProvider(&stubProvider{name: "dup", capabilities: allCapabilities()}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.runtime.RegisterProvider(&stubProvider{name: "dup", capabilities: allCapabilities()}); !isSubagentCode(err, subagent.CodeDuplicateProvider) {
		t.Fatalf("duplicate registration = %v", err)
	}
	if _, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "missing", Label: "missing", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
	}); !isSubagentCode(err, subagent.CodeNoProvider) {
		t.Fatalf("absent provider = %v", err)
	}
}

// TestUnsupportedCapabilitiesAreRejectedBeforeProviderStart proves the seam
// refuses every unsupported start option without touching the backend.
func TestUnsupportedCapabilitiesAreRejectedBeforeProviderStart(t *testing.T) {
	h := compose(t)
	parent := h.createAgent(t, "session-service-caps", t.TempDir())
	provider := &stubProvider{name: "weak", capabilities: noCapabilities()}
	if _, err := h.runtime.RegisterProvider(provider); err != nil {
		t.Fatal(err)
	}
	depth := 1
	cases := []struct {
		name string
		spec subagent.ActivationSpec
	}{
		{"agentOptions", subagent.ActivationSpec{AgentOptions: &agent.AgentOptions{Model: "child-model"}}},
		{"outputSchema", subagent.ActivationSpec{OutputSchema: &tools.ObjectJsonSchema{Type: tools.SchemaObject}}},
		{"maxDepth", subagent.ActivationSpec{MaxDepth: &depth}},
	}
	for _, item := range cases {
		spec := item.spec
		spec.Provider = "weak"
		spec.Label = item.name
		spec.Prompt = []llm.ContentBlock{llm.TextBlock("work")}
		spec.Parent = parent
		spec.Signal = context.Background()
		spec.Delivery = subagent.DeliveryCaller
		if _, err := h.runtime.StartActivation(spec); !isSubagentCode(err, subagent.CodeUnsupportedCapability) {
			t.Fatalf("%s: %v", item.name, err)
		}
	}
	if provider.startCount != 0 {
		t.Fatalf("the backend must not start: %d", provider.startCount)
	}
}

// TestDepthAndSchemaSemanticsAreValidatedBeforeProviderStart proves the
// numeric depth cap and the object-rooted schema are checked up front.
func TestDepthAndSchemaSemanticsAreValidatedBeforeProviderStart(t *testing.T) {
	h := compose(t)
	parent := h.createAgent(t, "session-service-depth", t.TempDir())
	provider := &stubProvider{name: "strong", capabilities: allCapabilities()}
	if _, err := h.runtime.RegisterProvider(provider); err != nil {
		t.Fatal(err)
	}
	negative := -1
	if _, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "strong", Label: "negative", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryCaller, MaxDepth: &negative,
	}); err == nil || !strings.Contains(err.Error(), "non-negative safe integer") {
		t.Fatalf("negative maxDepth = %v", err)
	}
	if _, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "strong", Label: "schema", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
		OutputSchema: &tools.ObjectJsonSchema{Type: tools.SchemaString},
	}); err == nil {
		t.Fatal("a non-object output schema must be refused")
	}
	if provider.startCount != 0 {
		t.Fatalf("the backend must not start: %d", provider.startCount)
	}
	if err := subagent.AssertSubagentMaxDepth(nil); err != nil {
		t.Fatalf("an absent cap is valid: %v", err)
	}
}

// TestBareServiceIsQuietWithoutAManager proves the no-manager faces: no tree
// work, no-op drains, accepted interrupts, and typed refusals for the
// continuable operations.
func TestBareServiceIsQuietWithoutAManager(t *testing.T) {
	// A real Agent from another composition stands in for the caller: the
	// bare runtime has no manager, so it never inspects the caller.
	fake := compose(t).createAgent(t, "session-service-detached", t.TempDir())
	_, runtime := bareService(t)
	if working, err := runtime.WaitForTreeWork(fake); err != nil || working {
		t.Fatalf("waitForTreeWork = %v, %v", working, err)
	}
	if err := runtime.DrainDescendants(nil); err != nil {
		t.Fatalf("drain = %v", err)
	}
	if err := runtime.Interrupt("child", subagent.UserInterruptAuthority()); err != nil {
		t.Fatalf("interrupt = %v", err)
	}
	if _, err := runtime.SendMessage(fake, "child", []llm.ContentBlock{llm.TextBlock("hello")},
		subagent.SendMessageOptions{Signal: context.Background()}); !isSubagentCode(err, subagent.CodeContinuationUnavailable) {
		t.Fatalf("sendMessage = %v", err)
	}
	// An absent provider is still reported first, exactly like DSH.
	if _, err := runtime.StartActivation(subagent.ActivationSpec{
		Provider: "unused", Label: "unused child", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: fake, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	}); !isSubagentCode(err, subagent.CodeNoProvider) {
		t.Fatalf("absent provider = %v", err)
	}
	// A registered external provider reaches the manager check and reports
	// the unavailable runtime without starting the backend.
	provider := &stubProvider{name: "external", capabilities: allCapabilities()}
	if _, err := runtime.RegisterProvider(provider); err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.StartActivation(subagent.ActivationSpec{
		Provider: "external", Label: "Unavailable runtime", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: fake, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
	}); !isSubagentCode(err, subagent.CodeContinuationUnavailable) {
		t.Fatalf("no-manager start = %v", err)
	}
	if provider.startCount != 0 {
		t.Fatalf("the backend must not start: %d", provider.startCount)
	}
}

// TestServiceFiberReleasesCatalogProjection proves the catalog binding
// belongs to the service row.
func TestServiceFiberReleasesCatalogProjection(t *testing.T) {
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	mount(t, ctx, session.Plugin{}, nil)
	mount(t, ctx, sessionprojection.Plugin{}, nil)
	mount(t, ctx, fslocal.Plugin{}, nil)
	mount(t, ctx, &systemprompt.Plugin{}, nil)
	mount(t, ctx, &workingdirectory.Plugin{}, map[string]any{"defaultDirectory": t.TempDir()})
	row := mountFiber(t, ctx, &subagent.Plugin{}, map[string]any{})
	registry := mustGet(t, ctx, sessionprojection.Key)
	plain, err := session.NewSession("catalog-parent", nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := plain.Append(subagent.EventCatalog, subagent.CatalogEvent{
		Version: 0, ChildID: "catalog-child", ChildCreatedAt: 1, Mode: subagent.CatalogOneShot,
	}, nil); err != nil {
		t.Fatal(err)
	}
	before, err := registry.Snapshot(plain, nil)
	if err != nil {
		t.Fatal(err)
	}
	if entries, ok := before.Values[subagent.CatalogProjectionKey].([]subagent.CatalogEntry); !ok || len(entries) != 1 {
		t.Fatalf("catalog view = %#v", before.Values[subagent.CatalogProjectionKey])
	}
	if err := row.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	after, err := registry.Snapshot(plain, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := after.Values[subagent.CatalogProjectionKey]; ok {
		t.Fatal("the released catalog key must have no value")
	}
}

// TestRootOfRequiresExactLiveOwners proves an unmanaged Agent has no runtime
// owner and an ordinary Session fork is its own root.
func TestRootOfRequiresExactLiveOwners(t *testing.T) {
	h := compose(t)
	parent := h.createAgent(t, "session-service-root", t.TempDir())
	// An ordinary fork (a parent Session without subagent origin) leads its
	// own tree.
	fork := h.createAgent(t, "session-service-fork", t.TempDir())
	if root, err := h.runtime.RootOf(fork); err != nil || root.ID() != fork.ID() {
		t.Fatalf("ordinary fork root = %v, %v", root, err)
	}
	// A live Agent without a bound Activation has no owner.
	orphan, err := h.agents.Create(h.root, agent.CreateAgentOptions{SessionID: "session-service-orphan",
		Meta: &agent.CreateAgentMeta{Origin: session.OriginSubagent}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.runtime.RootOf(orphan.Agent); err == nil || !strings.Contains(err.Error(), "no active runtime owner") {
		t.Fatalf("unbound child root = %v", err)
	}
	// A bound child resolves to its creator, and a detached look-alike does
	// not.
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
	})
	if err != nil {
		t.Fatal(err)
	}
	live, ok := h.agents.Get(started.ChildID)
	if !ok {
		t.Fatal("the child must be live")
	}
	if root, err := h.runtime.RootOf(live); err != nil || root.ID() != parent.ID() {
		t.Fatalf("bound child root = %v, %v", root, err)
	}
	// A look-alike instance with the same Session id (here: the same id in
	// another composition) is not the registry's caller, so it has no owner.
	lookAlike := compose(t).createAgent(t, started.ChildID, t.TempDir())
	if _, err := h.runtime.RootOf(lookAlike); err == nil || !strings.Contains(err.Error(), "exact live caller") {
		t.Fatalf("detached look-alike root = %v", err)
	}
	if _, err := started.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatal(err)
	}
}

// TestLifecyclePublishesOnlyAfterAsyncStart proves no lifecycle edge is
// published while the backend is still starting, and that repeated provider
// and child ids mint distinct run identities.
func TestLifecyclePublishesOnlyAfterAsyncStart(t *testing.T) {
	h := compose(t)
	parent := h.createAgent(t, "session-service-lifecycle", t.TempDir())
	ready := make(chan *subagent.Run, 1)
	if _, err := h.runtime.RegisterProvider(&stubProvider{name: "deferred", capabilities: noCapabilities(),
		startFn: func(subagent.ResolvedStartRequest) (*subagent.Run, error) {
			return <-ready, nil
		}}); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var starts []subagent.RunInfo
	var ends []subagent.RunEndInfo
	if _, err := scope.On(h.root, subagent.EventStart, func(args []cordis.Value) cordis.EventResult {
		if info, ok := args[0].(subagent.RunInfo); ok {
			mu.Lock()
			starts = append(starts, info)
			mu.Unlock()
		}
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := scope.On(h.root, subagent.EventEnd, func(args []cordis.Value) cordis.EventResult {
		if info, ok := args[0].(subagent.RunEndInfo); ok {
			mu.Lock()
			ends = append(ends, info)
			mu.Unlock()
		}
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	starting := make(chan *subagent.Activation, 1)
	go func() {
		activation, err := h.runtime.StartActivation(subagent.ActivationSpec{
			Provider: "deferred", Label: "deferred", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
			Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
		})
		if err != nil {
			t.Error(err)
		}
		starting <- activation
	}()
	time.Sleep(20 * time.Millisecond)
	mu.Lock()
	if len(starts) != 0 {
		mu.Unlock()
		t.Fatal("no start edge may be published while the backend is starting")
	}
	mu.Unlock()
	result := subagent.NewResultFuture()
	ready <- &subagent.Run{ID: "child", Result: result, Dispose: func() error { return nil }}
	activation := <-starting
	if activation == nil {
		t.Fatal("start failed")
	}
	mu.Lock()
	if len(starts) != 1 {
		mu.Unlock()
		t.Fatalf("starts = %d", len(starts))
	}
	firstRun := starts[0].RunID
	mu.Unlock()
	result.Resolve(subagent.Result{Output: []llm.ContentBlock{llm.TextBlock("answer")}, StopReason: subagent.StopCompleted})
	if _, err := activation.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := activation.Dispose(); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if len(ends) != 1 || ends[0].RunID != firstRun {
		mu.Unlock()
		t.Fatalf("ends = %+v", ends)
	}
	mu.Unlock()

	// A second run through the same provider and child id mints a new run id.
	secondResult := subagent.NewResultFuture()
	ready <- &subagent.Run{ID: "child", Result: secondResult, Dispose: func() error { return nil }}
	second, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "deferred", Label: "deferred", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
	})
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if len(starts) != 2 || starts[1].RunID == firstRun {
		mu.Unlock()
		t.Fatalf("run ids must be distinct: %+v", starts)
	}
	mu.Unlock()
	secondResult.Resolve(subagent.Result{Output: []llm.ContentBlock{llm.TextBlock("again")}, StopReason: subagent.StopCompleted})
	if _, err := second.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := second.Dispose(); err != nil {
		t.Fatal(err)
	}
}

// TestLifecycleEndCarriesTheOutcome proves the enriched end payload: the final
// assistant message is present when the child answered and absent when it
// produced no output.
func TestLifecycleEndCarriesTheOutcome(t *testing.T) {
	h := compose(t)
	parent := h.createAgent(t, "session-service-end", t.TempDir())
	var mu sync.Mutex
	var ends []subagent.RunEndInfo
	if _, err := scope.On(h.root, subagent.EventEnd, func(args []cordis.Value) cordis.EventResult {
		if info, ok := args[0].(subagent.RunEndInfo); ok {
			mu.Lock()
			ends = append(ends, info)
			mu.Unlock()
		}
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	answer := subagent.NewResultFuture()
	answer.Resolve(subagent.Result{Output: []llm.ContentBlock{llm.TextBlock("answer")}, StopReason: subagent.StopCompleted})
	if _, err := h.runtime.RegisterProvider(&stubProvider{name: "completed", capabilities: noCapabilities(),
		startFn: func(subagent.ResolvedStartRequest) (*subagent.Run, error) {
			return &subagent.Run{ID: "completed-child", Result: answer, Dispose: func() error { return nil }}, nil
		}}); err != nil {
		t.Fatal(err)
	}
	silent := subagent.NewResultFuture()
	silent.Resolve(subagent.Result{Output: nil, StopReason: subagent.StopCompleted})
	if _, err := h.runtime.RegisterProvider(&stubProvider{name: "silent", capabilities: noCapabilities(),
		startFn: func(subagent.ResolvedStartRequest) (*subagent.Run, error) {
			return &subagent.Run{ID: "silent-child", Result: silent, Dispose: func() error { return nil }}, nil
		}}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"completed", "silent"} {
		run, err := h.runtime.StartActivation(subagent.ActivationSpec{
			Provider: name, Label: name, Prompt: []llm.ContentBlock{llm.TextBlock("work")},
			Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := run.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
			t.Fatal(err)
		}
		if err := run.Dispose(); err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	var completed, quiet *subagent.RunEndInfo
	for index := range ends {
		switch ends[index].Provider {
		case "completed":
			completed = &ends[index]
		case "silent":
			quiet = &ends[index]
		}
	}
	if completed == nil || completed.StopReason != subagent.StopCompleted || len(completed.LastAssistantMessage) != 1 ||
		completed.LastAssistantMessage[0].Text != "answer" {
		t.Fatalf("completed end = %+v", completed)
	}
	if quiet == nil || len(quiet.LastAssistantMessage) != 0 {
		t.Fatalf("silent end must omit the message: %+v", quiet)
	}
}

// TestSubagentErrorTaxonomy proves the typed error carries its name and code.
func TestSubagentErrorTaxonomy(t *testing.T) {
	err := subagent.NewSubagentError("boom", subagent.CodeNoProvider, nil)
	if err.Error() != "boom" {
		t.Fatalf("message = %q", err.Error())
	}
	var typed *subagent.SubagentError
	if !errors.As(error(err), &typed) || typed.Code != subagent.CodeNoProvider {
		t.Fatalf("code = %v", typed)
	}
	if typed.Name != "SubagentError" {
		t.Fatalf("name = %q", typed.Name)
	}
}
