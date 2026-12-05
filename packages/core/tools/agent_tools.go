// Port of DSH packages/core/tools/src/agent-tools.ts.
//
// Tools that a provider adds to individual Agents as their state changes.

package tools

import (
	"fmt"
	"strings"
	"sync"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
)

// AgentToolRegistry is a registry whose tools each Agent sees only after the
// provider adds them for that Agent. Include it once in the provider's scope
// with ToolsService.Include: Agents then inherit their added tools, so their
// restrictions still apply. The unscoped view lists every registered tool. A
// call without an Agent resolves that view and reaches the tool, so a tool
// that needs an Agent checks exec.Agent.
type AgentToolRegistry struct {
	*NativeToolRegistry
	mu    sync.Mutex
	added map[scope.ScopeKey]map[string]bool
}

// NewAgentToolRegistry creates the registry.
func NewAgentToolRegistry() *AgentToolRegistry {
	return &AgentToolRegistry{NativeToolRegistry: NewNativeToolRegistry("an Agent tool registry"), added: map[scope.ScopeKey]map[string]bool{}}
}

func (r *AgentToolRegistry) addedFor(viewing scope.ScopeKey) (map[string]bool, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	names, ok := r.added[viewing]
	return names, ok
}

// Get implements ToolSource.
func (r *AgentToolRegistry) Get(name string, viewing scope.ScopeKey) (*ToolDefinition, error) {
	if viewing != nil {
		if names, _ := r.addedFor(viewing); !names[name] {
			return nil, nil
		}
	}
	return r.NativeToolRegistry.Get(name, viewing)
}

// GetAll implements ToolSource.
func (r *AgentToolRegistry) GetAll(viewing scope.ScopeKey) ([]*ToolDefinition, error) {
	all, err := r.NativeToolRegistry.GetAll(viewing)
	if err != nil || viewing == nil {
		return all, err
	}
	names, ok := r.addedFor(viewing)
	if !ok {
		return []*ToolDefinition{}, nil
	}
	visible := []*ToolDefinition{}
	for _, tool := range all {
		if names[tool.Name] {
			visible = append(visible, tool)
		}
	}
	return visible, nil
}

// Set replaces the registered tools one Agent sees. Other Agents, including
// the Agent's descendants, keep their own sets; Forget drops an Agent's set
// (DSH: a WeakMap entry released with the Agent).
func (r *AgentToolRegistry) Set(a agent.Agent, names []string) error {
	all, err := r.NativeToolRegistry.GetAll(a)
	if err != nil {
		return err
	}
	registered := map[string]bool{}
	for _, tool := range all {
		registered[tool.Name] = true
	}
	var unknown []string
	for _, name := range names {
		if !registered[name] {
			unknown = append(unknown, fmt.Sprintf("%q", name))
		}
	}
	if len(unknown) > 0 {
		plural := ""
		if len(unknown) > 1 {
			plural = "s"
		}
		return fmt.Errorf("cannot add unregistered tool%s %s to an Agent", plural, strings.Join(unknown, ", "))
	}
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[name] = true
	}
	r.mu.Lock()
	r.added[a] = set
	r.mu.Unlock()
	return nil
}

// Forget drops one Agent's set (Go-only; call it when the Agent is disposed).
func (r *AgentToolRegistry) Forget(a agent.Agent) {
	r.mu.Lock()
	delete(r.added, a)
	r.mu.Unlock()
}
