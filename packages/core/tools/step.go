// Port of DSH packages/core/tools/src/step.ts.
//
// Entries one model step declared, shared by its direct calls and program
// calls.

package tools

import (
	"slices"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
)

// ToolStep is the root entries one model step declares to its model. Calls
// from that step execute only the exact declared entries; additions and
// replacements made while the model responds take effect in the next step;
// a declared tool removed or withdrawn for the Agent fails the step's
// unstarted calls as UNKNOWN_TOOL.
type ToolStep struct {
	// Agent is the Agent whose model step this is.
	Agent   agent.Agent
	names   []string
	entries map[string]*ToolDefinition
}

// ToolLister is the listing a step captures (DSH `Pick<ToolRegistry, 'getAll'>`).
type ToolLister interface {
	GetAll(viewing scope.ScopeKey) ([]*ToolDefinition, error)
}

// CaptureToolStep captures the entries a registry offers an Agent now;
// ToolsService answers from the Agent's selected root. It fails with
// ToolRegistryUnavailableError when ToolsService has no available root, and
// ToolCompositionError when the registry offers several definitions under
// one name.
func CaptureToolStep(tools ToolLister, a agent.Agent) (*ToolStep, error) {
	listed, err := tools.GetAll(a)
	if err != nil {
		return nil, err
	}
	declarations, err := ResolveToolList(listed)
	if err != nil {
		return nil, err
	}
	step := &ToolStep{Agent: a, entries: make(map[string]*ToolDefinition, len(declarations))}
	for _, definition := range declarations {
		if _, ok := step.entries[definition.Name]; !ok {
			step.names = append(step.names, definition.Name)
		}
		step.entries[definition.Name] = definition
	}
	return step, nil
}

// Declarations are the declared root entries in declaration order.
func (s *ToolStep) Declarations() []*ToolDefinition {
	declarations := make([]*ToolDefinition, 0, len(s.names))
	for _, name := range s.names {
		declarations = append(declarations, s.entries[name])
	}
	return declarations
}

// Declares tests whether this step declared one exact entry.
func (s *ToolStep) Declares(definition *ToolDefinition) bool {
	return definition != nil && s.entries[definition.Name] == definition
}

// DeclaredNames are the declared entry names in declaration order.
func (s *ToolStep) DeclaredNames() []string { return slices.Clone(s.names) }
