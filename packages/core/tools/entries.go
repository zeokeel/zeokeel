// Port of DSH packages/core/tools/src/entries.ts.
//
// Flat registrations and live inclusions shared by registry implementations.

package tools

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/zeokeel/zeokeel/packages/core/scope"
)

// ToolSource is the read half of a registry that another registry includes
// (DSH `Pick<ToolRegistry, 'get' | 'getAll'>`).
type ToolSource interface {
	// Get resolves one entry as a scope sees it (nil scope = unscoped view);
	// nil when the scope has none with that name.
	Get(name string, scope scope.ScopeKey) (*ToolDefinition, error)
	// GetAll lists the entries a scope sees; a name with several definitions
	// lists each of them.
	GetAll(scope scope.ScopeKey) ([]*ToolDefinition, error)
}

// toolCandidate is one place's resolution of a name: one definition, or
// several conflicting ones (DSH ToolCandidate / AmbiguousCandidate).
type toolCandidate struct {
	definitions []*ToolDefinition
}

func (c *toolCandidate) ambiguous() bool { return len(c.definitions) > 1 }

// mergeToolCandidate adds one definition to a place's candidate for its name;
// the same definition reached twice stays one candidate.
func mergeToolCandidate(existing *toolCandidate, definition *ToolDefinition) *toolCandidate {
	if existing == nil || (len(existing.definitions) == 1 && existing.definitions[0] == definition) {
		return &toolCandidate{definitions: []*ToolDefinition{definition}}
	}
	if slices.Contains(existing.definitions, definition) {
		return existing
	}
	return &toolCandidate{definitions: append(slices.Clone(existing.definitions), definition)}
}

// candidateMap is an insertion-ordered map of candidates by name.
type candidateMap struct {
	names  []string
	byName map[string]*toolCandidate
}

func newCandidateMap() *candidateMap {
	return &candidateMap{byName: map[string]*toolCandidate{}}
}

func (m *candidateMap) get(name string) *toolCandidate { return m.byName[name] }

func (m *candidateMap) set(name string, candidate *toolCandidate) {
	if _, ok := m.byName[name]; !ok {
		m.names = append(m.names, name)
	}
	m.byName[name] = candidate
}

func (m *candidateMap) add(definition *ToolDefinition) {
	m.set(definition.Name, mergeToolCandidate(m.get(definition.Name), definition))
}

// assertToolDefinition validates one definition before a registry retains it.
func assertToolDefinition(definition *ToolDefinition) error {
	if definition == nil {
		return errors.New("tool definition must not be nil")
	}
	name := definition.Name
	if definition.Output.Render == nil {
		return fmt.Errorf("tool %q must declare output { schema, render, presentationMeta? }", name)
	}
	if _, err := AssertSupportedJsonSchema(definition.Output.Schema); err != nil {
		return err
	}
	timeoutMs := definition.TimeoutMs
	if timeoutMs != 0 && (math.IsInf(timeoutMs, 0) || math.IsNaN(timeoutMs) || timeoutMs <= 0) {
		return fmt.Errorf("tool %q timeoutMs must be a positive finite number", name)
	}
	// Reserved unconditionally: any Agent may select a PTC root for itself.
	if name == RunCodeName {
		return fmt.Errorf("tool name %q is reserved for the PTC program entry and cannot be registered or shadowed", RunCodeName)
	}
	return nil
}

// collectToolCandidates collects one place's candidates: its own
// registrations, then the entries of each included registry for the viewing
// scope.
func collectToolCandidates(own []*ToolDefinition, sources []ToolSource, viewing scope.ScopeKey) (*candidateMap, error) {
	candidates := newCandidateMap()
	for _, definition := range own {
		candidates.add(definition)
	}
	for _, source := range sources {
		definitions, err := source.GetAll(viewing)
		if err != nil {
			return nil, err
		}
		for _, definition := range definitions {
			candidates.add(definition)
		}
	}
	return candidates, nil
}

// findToolCandidate finds one name among a place's registration and its
// included registries.
func findToolCandidate(own *ToolDefinition, sources []ToolSource, name string, viewing scope.ScopeKey) (*toolCandidate, error) {
	var found *toolCandidate
	if own != nil {
		found = &toolCandidate{definitions: []*ToolDefinition{own}}
	}
	for _, source := range sources {
		definition, err := source.Get(name, viewing)
		if err != nil {
			return nil, err
		}
		if definition != nil {
			found = mergeToolCandidate(found, definition)
		}
	}
	return found, nil
}

// resolveToolCandidate resolves one deciding candidate.
func resolveToolCandidate(name string, candidate *toolCandidate) (*ToolDefinition, error) {
	if candidate == nil {
		return nil, nil
	}
	if candidate.ambiguous() {
		return nil, ambiguousTool(name, candidate)
	}
	return candidate.definitions[0], nil
}

// resolveToolCandidates resolves every visible candidate.
func resolveToolCandidates(candidates *candidateMap) ([]*ToolDefinition, error) {
	definitions := make([]*ToolDefinition, 0, len(candidates.names))
	for _, name := range candidates.names {
		candidate := candidates.byName[name]
		if candidate.ambiguous() {
			return nil, ambiguousTool(name, candidate)
		}
		definitions = append(definitions, candidate.definitions[0])
	}
	return definitions, nil
}

// listToolCandidates lists every definition of the candidates, keeping each
// conflict's definitions.
func listToolCandidates(candidates *candidateMap) []*ToolDefinition {
	definitions := []*ToolDefinition{}
	for _, name := range candidates.names {
		definitions = append(definitions, candidates.byName[name].definitions...)
	}
	return definitions
}

// ResolveToolList resolves a registry listing to one definition per name,
// in first-seen order.
func ResolveToolList(definitions []*ToolDefinition) ([]*ToolDefinition, error) {
	candidates, _ := collectToolCandidates(definitions, nil, nil)
	return resolveToolCandidates(candidates)
}

// ambiguousTool builds the failure for a name with several definitions in
// the place that decides it.
func ambiguousTool(name string, candidate *toolCandidate) *ToolCompositionError {
	described := make([]string, len(candidate.definitions))
	for index, definition := range candidate.definitions {
		encoded, _ := json.Marshal(summaryLine(definition.Description))
		described[index] = string(encoded)
	}
	return NewToolCompositionError(fmt.Sprintf("tool %q has several definitions in the scope that decides it (described as %s); register or include one definition per name", name, strings.Join(described, ", ")))
}

// summaryLine is the first line of a description, shortened for a
// diagnostic (80 UTF-16 units).
func summaryLine(description string) string {
	line, _, _ := strings.Cut(description, "\n")
	units := utf16.Encode([]rune(line))
	if len(units) > 80 {
		return string(utf16.Decode(units[:79])) + "…"
	}
	return line
}

// ToolEntries are the registrations and inclusions of a registry that has
// no scopes. Queries pass the viewing scope to included registries, so a
// scoped source such as ctx.tools still resolves per Agent.
type ToolEntries struct {
	owner     string
	own       *scope.NamedEntries[*ToolDefinition]
	sources   scope.AnonymousEntries[ToolSource]
	resolving reentryGuard
}

// NewToolEntries creates the entries; owner labels duplicate and cycle
// diagnostics.
func NewToolEntries(owner string) *ToolEntries {
	entries := &ToolEntries{owner: owner}
	entries.own = scope.NewNamedEntries[*ToolDefinition](func(name string) error {
		return fmt.Errorf("tool %q is already registered in %s", name, owner)
	})
	return entries
}

// Register adds one definition, returning its idempotent disposer.
func (e *ToolEntries) Register(tool *ToolDefinition) (func(), error) {
	if err := assertToolDefinition(tool); err != nil {
		return nil, err
	}
	undo, err := e.own.Insert(tool.Name, tool)
	if err != nil {
		return nil, err
	}
	return e.composed(undo, func() ([]string, error) { return []string{tool.Name}, nil })
}

// Include includes another registry's entries, returning the idempotent
// disposer of this inclusion.
func (e *ToolEntries) Include(registry ToolSource) (func(), error) {
	undo := e.sources.Append(registry)
	return e.composed(undo, func() ([]string, error) {
		definitions, err := registry.GetAll(nil)
		if err != nil {
			return nil, err
		}
		names := make([]string, len(definitions))
		for index, definition := range definitions {
			names[index] = definition.Name
		}
		return names, nil
	})
}

// composed resolves the names one contribution offers in the unscoped view,
// undoing it before returning the failure.
func (e *ToolEntries) composed(undo func(), names func() ([]string, error)) (func(), error) {
	err := e.resolve(func() error {
		offered, err := names()
		if err != nil {
			return err
		}
		seen := map[string]bool{}
		for _, name := range offered {
			if seen[name] {
				continue
			}
			seen[name] = true
			own, _ := e.own.Get(name)
			candidate, err := findToolCandidate(own, slices.Collect(e.sources.Values()), name, nil)
			if err != nil {
				return err
			}
			if _, err := resolveToolCandidate(name, candidate); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		undo()
		return nil, err
	}
	return undo, nil
}

// Get resolves one name.
func (e *ToolEntries) Get(name string, viewing scope.ScopeKey) (*ToolDefinition, error) {
	var candidate *toolCandidate
	err := e.resolve(func() error {
		own, _ := e.own.Get(name)
		found, err := findToolCandidate(own, slices.Collect(e.sources.Values()), name, viewing)
		candidate = found
		return err
	})
	if err != nil {
		return nil, err
	}
	return resolveToolCandidate(name, candidate)
}

// GetAll lists every definition in registration order, then inclusion
// order; a name with several definitions lists each of them.
func (e *ToolEntries) GetAll(viewing scope.ScopeKey) ([]*ToolDefinition, error) {
	candidates, err := e.candidates(viewing)
	if err != nil {
		return nil, err
	}
	return listToolCandidates(candidates), nil
}

// ResolveAll lists one definition per name.
func (e *ToolEntries) ResolveAll(viewing scope.ScopeKey) ([]*ToolDefinition, error) {
	candidates, err := e.candidates(viewing)
	if err != nil {
		return nil, err
	}
	return resolveToolCandidates(candidates)
}

func (e *ToolEntries) candidates(viewing scope.ScopeKey) (*candidateMap, error) {
	var candidates *candidateMap
	err := e.resolve(func() error {
		found, err := collectToolCandidates(slices.Collect(e.own.Values()), slices.Collect(e.sources.Values()), viewing)
		candidates = found
		return err
	})
	return candidates, err
}

func (e *ToolEntries) resolve(read func() error) error {
	id, ok := e.resolving.enter()
	if !ok {
		return NewToolCompositionError("tool registry inclusion cycle reaches " + e.owner)
	}
	defer e.resolving.leave(id)
	return read()
}
