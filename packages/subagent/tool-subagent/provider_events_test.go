// Real-registry evidence for the provider lifecycle listeners: the provider is
// registered through the production `subagents` registry, whose lifecycle emit
// carries a scope carrier, and the delegation tool must appear and retire with
// it. DSH's provider-added/provider-removed orderings are covered by
// tool_test.go; this case is the Go carrier regression.

package toolsubagent_test

import (
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	agentloop "github.com/zeokeel/zeokeel/packages/core/agent-loop"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	"github.com/zeokeel/zeokeel/packages/subagent/tool-subagent"
)

// lateProvider is a provider that satisfies the delegation row's config.
type lateProvider struct{ name string }

func (p *lateProvider) Name() string { return p.name }

func (p *lateProvider) Capabilities() subagent.Capabilities {
	return subagent.Capabilities{AgentOptions: true, DepthLimit: true}
}

func (p *lateProvider) InheritsParentContext() bool { return false }

func (p *lateProvider) PrepareContinuable(subagent.ContinuableCreateRequest) (subagent.ContinuableCreateSpec, error) {
	return subagent.ContinuableCreateSpec{}, nil
}

// TestAProviderRegisteredAfterLoadMountsAndRetiresTheTool drives the real
// `subagents` registry: the row loads first (no provider), then the provider
// is registered and removed.
func TestAProviderRegisteredAfterLoadMountsAndRetiresTheTool(t *testing.T) {
	workdir := t.TempDir()
	ctx := cordis.Root()
	t.Cleanup(func() { ctx.DisposeAll() })
	for _, step := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{session.Plugin{}, nil},
		{sp.Plugin{}, nil},
		{&agent.Plugin{}, nil},
		{llm.Plugin{}, nil},
		{&systemprompt.Plugin{}, nil},
		{&tools.Plugin{}, nil},
		{toolregistrynative.Plugin{}, nil},
		{fslocal.Plugin{}, nil},
		{&workingdirectory.Plugin{}, map[string]any{"defaultDirectory": workdir}},
		{provideSessionQuery{}, nil},
		{&agentloop.Plugin{}, map[string]any{"agents": []any{}}},
		{&subagent.Plugin{}, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4}},
		// The row loads before its provider exists.
		{&toolsubagent.Plugin{}, map[string]any{"provider": "late", "maxDepth": 2, "toolName": "subagent"}},
	} {
		mount(t, ctx, step.plugin, step.config)
	}
	toolsService := getService(t, ctx, tools.Key)
	if definition, _ := toolsService.Get("subagent", nil); definition != nil {
		t.Fatal("the tool exists before its provider is registered")
	}
	runtime := getService(t, ctx, subagent.Key)
	dispose, err := runtime.RegisterProvider(&lateProvider{name: "late"})
	if err != nil {
		t.Fatal(err)
	}
	if definition, _ := toolsService.Get("subagent", nil); definition == nil {
		t.Fatal("the registered provider did not mount the delegation tool")
	}
	dispose()
	if definition, _ := toolsService.Get("subagent", nil); definition != nil {
		t.Fatal("the removed provider left the delegation tool registered")
	}
}
