// Port of DSH packages/core/tools/src/index.ts.
//
// Scoped tool contributions routed to the selected root registry, which
// answers lookups and dispatch. Registration methods take the owning
// cordis.Context explicitly (DSH: the service proxy's caller `this.ctx`).

package tools

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/scope"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the Cordis service name (`ctx.tools`).
const ServiceName = "tools"

// Key is the `tools` service key.
var Key = cordis.NewServiceKey[*ToolsService](ServiceName)

// SourceToolRegistry is the message source kind for tool availability
// changes supplied by the tool registry (DSH MessageSourceMap
// `tool-registry`).
const SourceToolRegistry = "tool-registry"

// ExtraToolStep is the systemprompt.AssembleContext Extra key of the model
// step whose declared entries the assembly lists (DSH augments
// AssembleContext with `toolStep`); absent when inspecting the root's
// current entries.
const ExtraToolStep = "toolStep"

// WithAssemblyToolStep records step on an assembly context.
func WithAssemblyToolStep(actx *systemprompt.AssembleContext, step *ToolStep) *systemprompt.AssembleContext {
	if actx.Extra == nil {
		actx.Extra = map[string]any{}
	}
	actx.Extra[ExtraToolStep] = step
	return actx
}

// AssemblyToolStep reads the step of an assembly context.
func AssemblyToolStep(actx *systemprompt.AssembleContext) *ToolStep {
	if actx == nil {
		return nil
	}
	step, _ := actx.Extra[ExtraToolStep].(*ToolStep)
	return step
}

// compiledToolRestriction is one restriction compiled at registration.
type compiledToolRestriction struct {
	allow map[string]bool
	deny  map[string]bool
}

// toolNames are the names one scope's contributions can offer before
// restrictions.
type toolNames struct {
	// known are the names of the scope's own and inherited contributions.
	known []string
	// restrictable are the names of inherited contributions.
	restrictable map[string]bool
}

// toolLayer is one scope's complete tool contribution.
type toolLayer struct {
	tools        *scope.NamedEntries[*ToolDefinition]
	includes     scope.AnonymousEntries[ToolSource]
	restrictions scope.AnonymousEntries[*compiledToolRestriction]
}

func newToolLayer(key scope.ScopeKey) (*toolLayer, error) {
	layer := &toolLayer{}
	layer.tools = scope.NewNamedEntries[*ToolDefinition](func(name string) error {
		if key == nil {
			return fmt.Errorf("tool %q is already registered (for a per-agent variant, register through that agent's `agent.ctx` instead)", name)
		}
		return fmt.Errorf("tool %q is already registered in this scope", name)
	})
	return layer, nil
}

// IsEmpty implements scope.ScopeLayer.
func (l *toolLayer) IsEmpty() bool {
	return l.tools.IsEmpty() && l.includes.IsEmpty() && l.restrictions.IsEmpty()
}

// admits is whether every compiled restriction admits an inherited name.
func (l *toolLayer) admits(name string) bool {
	for filter := range l.restrictions.Values() {
		if (filter.allow != nil && !filter.allow[name]) || (filter.deny != nil && filter.deny[name]) {
			return false
		}
	}
	return true
}

func (l *toolLayer) includeList() []ToolSource { return slices.Collect(l.includes.Values()) }

// candidates are registrations, then included entries, as the viewing scope
// resolves them.
func (l *toolLayer) candidates(viewing scope.ScopeKey) (*candidateMap, error) {
	return collectToolCandidates(slices.Collect(l.tools.Values()), l.includeList(), viewing)
}

// candidate is the registration or included entry with one name.
func (l *toolLayer) candidate(name string, viewing scope.ScopeKey) (*toolCandidate, error) {
	own, _ := l.tools.Get(name)
	return findToolCandidate(own, l.includeList(), name, viewing)
}

// names are every name this layer can offer.
func (l *toolLayer) names() ([]string, error) {
	names := slices.Collect(l.tools.Keys())
	for _, source := range l.includeList() {
		definitions, err := source.GetAll(nil)
		if err != nil {
			return nil, err
		}
		for _, definition := range definitions {
			names = append(names, definition.Name)
		}
	}
	return names, nil
}

// rootSelection is a root selected in one scope; an unloaded root stays
// selected as unavailable.
type rootSelection struct {
	registry ToolRegistry
}

// guardLayer is one scope's guards.
type guardLayer struct {
	guards scope.AnonymousEntries[ToolGuard]
}

// IsEmpty implements scope.ScopeLayer.
func (l *guardLayer) IsEmpty() bool { return l.guards.IsEmpty() }

// guidanceList is the registered tools sharing one guidance section.
type guidanceList struct {
	tools []*ToolDefinition
}

// unscopedKey is the `roots` key of the unscoped selection.
type unscopedKey struct{ _ byte }

// ToolsService is `ctx.tools`: it routes scoped tool contributions to the
// root registry each scope selects, answers lookups and dispatch from that
// root, and applies scoped restrictions and guards. A root receives the
// registrations its scope sees when it is selected; a native root offers
// them as model entries, and a PTC root binds them in programs.
type ToolsService struct {
	ctx          cordis.Context
	systemPrompt *systemprompt.SystemPrompt
	layers       *scope.ScopedLayers[*toolLayer]
	guards       *scope.ScopedLayers[*guardLayer]

	mu            sync.Mutex
	roots         map[scope.ScopeKey]*rootSelection
	unscoped      *unscopedKey
	includedRoots map[ToolRegistry]bool
	guidanceTools map[string]*guidanceList

	// viewing marks a read of contributions; callingRoot a call into a root.
	viewing     reentryGuard
	callingRoot reentryGuard

	registrations ToolSource

	// Spec is the Go-only double for the `ToolsService.prototype.execute`
	// spy and the `pipelineStages` replacements the DSH specs install (see
	// PARITY.md): nil = production behavior, and production never sets it.
	Spec *ExecutionSpec
}

// ExecutionSpec are the Go-only seams standing in for the vitest spies over
// `ToolsService.prototype.execute` and the shared `pipelineStages` entries.
// Every field is nil in production; a test installs one to observe a batch
// input or to fail one pipeline stage for one call and assert the batch
// scheduler's recovery (a returned error is the Go form of a thrown stage).
type ExecutionSpec struct {
	// Observe runs with each Execute input before the batch is scheduled.
	Observe func(input ToolBatchInput)
	// ExecutionMode, Prepare, Dispatch and Complete replace the pipeline
	// stages of the batch Execute starts; each receives the live pipeline so it
	// can delegate to the production stage for the calls it does not fail.
	ExecutionMode func(pipeline *ToolExecutionPipeline, input ToolExecutionInput) (ToolExecutionMode, error)
	Prepare       func(pipeline *ToolExecutionPipeline, input ToolExecutionInput) (ScheduledToolPreparation, error)
	Dispatch      func(pipeline *ToolExecutionPipeline, exec *ToolExecution) (ScheduledToolDispatch, error)
	Complete      func(pipeline *ToolExecutionPipeline, exec *ToolExecution, outcome ScheduledToolDispatch) (ToolExecutionResult, error)
}

// registrationsSource is the registrations each scope sees, which every
// selected root includes.
type registrationsSource struct{ service *ToolsService }

func (r registrationsSource) Get(name string, viewing scope.ScopeKey) (*ToolDefinition, error) {
	return r.service.registered(name, viewing)
}

func (r registrationsSource) GetAll(viewing scope.ScopeKey) ([]*ToolDefinition, error) {
	visible, err := r.service.visible(viewing)
	if err != nil {
		return nil, err
	}
	return listToolCandidates(visible), nil
}

// NewToolsService creates the service on ctx and registers its tool-schema
// provider with systemPrompt.
func NewToolsService(ctx cordis.Context, prompt *systemprompt.SystemPrompt) (*ToolsService, error) {
	s := &ToolsService{
		ctx:           ctx,
		systemPrompt:  prompt,
		roots:         map[scope.ScopeKey]*rootSelection{},
		unscoped:      &unscopedKey{},
		includedRoots: map[ToolRegistry]bool{},
		guidanceTools: map[string]*guidanceList{},
	}
	s.registrations = registrationsSource{service: s}
	var err error
	s.layers, err = scope.NewScopedLayers(newToolLayer, func() error {
		s.notifyChange()
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.guards, err = scope.NewScopedLayers(func(scope.ScopeKey) (*guardLayer, error) { return &guardLayer{}, nil }, nil)
	if err != nil {
		return nil, err
	}
	if prompt != nil {
		if _, err := prompt.Tools(ctx, s.promptTools); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// promptTools is the systemPrompt tool provider: the step's declarations for
// the step's Agent, otherwise the root's current entries.
func (s *ToolsService) promptTools(actx *systemprompt.AssembleContext) systemprompt.ToolProviderResult {
	viewing := actx.Scope
	var declared []*ToolDefinition
	if step := AssemblyToolStep(actx); step != nil && step.Agent != nil && scope.ScopeKey(step.Agent) == viewing {
		declared = step.Declarations()
	} else {
		all, err := s.GetAll(viewing)
		if err != nil {
			return systemprompt.ToolProviderResult{Err: err}
		}
		declared = all
	}
	schemas := make([]llm.ToolSchema, 0, len(declared))
	known := []string{}
	seen := map[string]bool{}
	for _, definition := range declared {
		schema, err := ProjectToolSchema(definition, false)
		if err != nil {
			return systemprompt.ToolProviderResult{Err: err}
		}
		schemas = append(schemas, schema)
		if !seen[definition.Name] {
			seen[definition.Name] = true
			known = append(known, definition.Name)
		}
	}
	names, err := s.names(viewing)
	if err != nil {
		return systemprompt.ToolProviderResult{Err: err}
	}
	for _, name := range names.known {
		if !seen[name] {
			seen[name] = true
			known = append(known, name)
		}
	}
	return systemprompt.ToolProviderResult{Schemas: schemas, KnownNames: known}
}

// notifyChange emits `tools/change` from this service's own context.
func (s *ToolsService) notifyChange() { s.ctx.Emit(EventChange) }

// Register registers tool in owner's scope. The tool reaches the root the
// scope selects and the roots its descendant scopes select. Nearer scopes
// shadow farther ones; duplicates within one scope, a name an inclusion in
// the scope already offers, and the reserved `run_code` name fail. A tool's
// Guidance registers its system prompt section in the same effect.
func (s *ToolsService) Register(owner cordis.Context, tool *ToolDefinition) (*cordis.Disposer, error) {
	if err := assertToolDefinition(tool); err != nil {
		return nil, err
	}
	if err := s.read(func() error {
		layer := s.ownLayer(owner)
		var includes []ToolSource
		if layer != nil {
			includes = layer.includeList()
		}
		offered, err := findToolCandidate(nil, includes, tool.Name, nil)
		if err != nil {
			return err
		}
		if offered != nil {
			// A different definition already offered here makes the name ambiguous.
			_, err = resolveToolCandidate(tool.Name, mergeToolCandidate(offered, tool))
		}
		return err
	}); err != nil {
		return nil, err
	}
	insert := func(layer *toolLayer) (func(), error) { return layer.tools.Insert(tool.Name, tool) }
	guidance := tool.Guidance
	if guidance == nil || s.systemPrompt == nil {
		return s.layers.Effect(owner, insert, scope.EffectOptions{Label: "tools.register()"})
	}
	section := guidance.Section
	if section == "" {
		section = "tool:" + tool.Name
	}
	// DSH getSectionOrder throws for an unknown name; the Go port panics, so
	// resolve it before the effect and fail the registration instead.
	var order int
	if err := contain(func() error { order = s.systemPrompt.GetSectionOrder(guidance.Order); return nil }); err != nil {
		return nil, err
	}
	var failure error
	disposer, err := owner.EffectLabeled("tools.register()", func() cordis.Effect {
		registration, err := s.layers.Effect(owner, insert, scope.EffectOptions{Label: "tools.register()"})
		if err != nil {
			failure = err
			return nil
		}
		s.mu.Lock()
		list := s.guidanceTools[section]
		if list == nil {
			list = &guidanceList{}
			s.guidanceTools[section] = list
		}
		list.tools = append(list.tools, tool)
		s.mu.Unlock()
		removeGuidance := func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if index := slices.Index(list.tools, tool); index >= 0 {
				list.tools = slices.Delete(list.tools, index, index+1)
			}
			if len(list.tools) == 0 && s.guidanceTools[section] == list {
				delete(s.guidanceTools, section)
			}
		}
		literal := false
		sectionDisposer, err := s.systemPrompt.Section(owner, systemprompt.PromptSection{
			Name:        section,
			Order:       order,
			Interpolate: &literal,
			Retirement:  guidance.Retirement,
			TextFunc: func(actx *systemprompt.AssembleContext) string {
				return s.guidanceText(list, guidance, actx)
			},
		})
		if err != nil {
			removeGuidance()
			registration.Dispose()
			failure = err
			return nil
		}
		return cordis.Effect{registration.Dispose, removeGuidance, sectionDisposer.Dispose}
	})
	if err != nil {
		return nil, err
	}
	if failure != nil {
		disposer.Dispose()
		return nil, failure
	}
	return disposer, nil
}

// guidanceText renders a guidance section for the viewing scope: empty when
// the scope's registrations resolve none of the section's tools.
func (s *ToolsService) guidanceText(list *guidanceList, guidance *ToolGuidance, actx *systemprompt.AssembleContext) string {
	s.mu.Lock()
	tools := slices.Clone(list.tools)
	s.mu.Unlock()
	var viewing scope.ScopeKey
	if actx != nil {
		viewing = actx.Scope
	}
	available := []string{}
	seen := map[string]bool{}
	for _, tool := range tools {
		registered, err := s.registered(tool.Name, viewing)
		if err != nil {
			s.ctx.Logger().Warn(fmt.Sprintf("tool guidance %q cannot render: %s", tool.Name, err.Error()), nil)
			return ""
		}
		if registered == tool && !seen[tool.Name] {
			seen[tool.Name] = true
			available = append(available, tool.Name)
		}
	}
	if len(available) == 0 {
		return ""
	}
	sort.Strings(available)
	if guidance.TextFunc != nil {
		return guidance.TextFunc(available)
	}
	return guidance.Text
}

// Include includes another registry's entries in owner's scope; they reach
// roots as registrations do. Descendant scopes inherit the entries, so their
// restrictions apply; the including scope's own restrictions do not.
func (s *ToolsService) Include(owner cordis.Context, registry ToolSource) (*cordis.Disposer, error) {
	if err := s.read(func() error {
		layer := s.ownLayer(owner)
		var sources []ToolSource
		var own func(name string) *ToolDefinition
		if layer != nil {
			sources = layer.includeList()
			own = func(name string) *ToolDefinition { definition, _ := layer.tools.Get(name); return definition }
		} else {
			own = func(string) *ToolDefinition { return nil }
		}
		sources = append(sources, registry)
		definitions, err := registry.GetAll(nil)
		if err != nil {
			return err
		}
		seen := map[string]bool{}
		for _, definition := range definitions {
			if seen[definition.Name] {
				continue
			}
			seen[definition.Name] = true
			candidate, err := findToolCandidate(own(definition.Name), sources, definition.Name, nil)
			if err != nil {
				return err
			}
			if _, err := resolveToolCandidate(definition.Name, candidate); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return s.layers.Effect(owner, func(layer *toolLayer) (func(), error) {
		return layer.includes.Append(registry), nil
	}, scope.EffectOptions{Label: "tools.include()"})
}

// ownLayer is owner's existing layer; the global layer for an unscoped
// context (nil when the scope has none yet).
func (s *ToolsService) ownLayer(owner cordis.Context) *toolLayer {
	key := scope.ScopeOf(owner)
	if key == nil {
		return s.layers.Global
	}
	layer, _ := s.layers.Peek(key)
	return layer
}

// read runs one read of contributions, rejecting a read that re-enters
// through an inclusion.
func (s *ToolsService) read(read func() error) error {
	id, ok := s.viewing.enter()
	if !ok {
		return inclusionCycle()
	}
	defer s.viewing.leave(id)
	return read()
}

// Restrict restricts inherited tools for owner's scope. Restrictions
// intersect; the scope's own registrations and inclusions stay visible.
// Allow names must be ones an inherited registration or inclusion can
// offer; Deny accepts any name.
func (s *ToolsService) Restrict(owner cordis.Context, filter ToolRestriction) (*cordis.Disposer, error) {
	key := scope.ScopeOf(owner)
	if key == nil {
		return nil, fmt.Errorf("tools.restrict() requires a scoped context (agent.ctx): a context-global restriction would mask every agent — deny the tool for the intended agent instead")
	}
	if filter.Allow == nil && filter.Deny == nil {
		return nil, fmt.Errorf("tools.restrict({}) is a no-op: pass `allow` and/or `deny` (an empty filter is almost always a materialized-empty-config bug)")
	}
	compiled := &compiledToolRestriction{}
	if filter.Allow != nil {
		compiled.allow = map[string]bool{}
		for _, name := range filter.Allow {
			compiled.allow[name] = true
		}
	}
	if filter.Deny != nil {
		compiled.deny = map[string]bool{}
		for _, name := range filter.Deny {
			compiled.deny[name] = true
		}
	}
	if slices.Contains(filter.Allow, RunCodeName) || slices.Contains(filter.Deny, RunCodeName) {
		return nil, fmt.Errorf("tools.restrict() cannot name reserved PTC program entry %q; restrict the tools programs call instead", RunCodeName)
	}
	names, err := s.names(key)
	if err != nil {
		return nil, err
	}
	var unknown []string
	for _, name := range filter.Allow {
		if !names.restrictable[name] {
			unknown = append(unknown, fmt.Sprintf("%q", name))
		}
	}
	if len(unknown) > 0 {
		known := make([]string, 0, len(names.restrictable))
		for name := range names.restrictable {
			known = append(known, name)
		}
		sort.Strings(known)
		list := strings.Join(known, ", ")
		if list == "" {
			list = "(none)"
		}
		plural := ""
		if len(unknown) > 1 {
			plural = "s"
		}
		return nil, fmt.Errorf("tools.restrict() names unknown inherited tool%s %s; known inherited tools: %s", plural, strings.Join(unknown, ", "), list)
	}
	return s.layers.Effect(owner, func(layer *toolLayer) (func(), error) {
		return layer.restrictions.Append(compiled), nil
	}, scope.EffectOptions{Label: "tools.restrict()"})
}

// visible resolves the deciding candidates a scope sees.
func (s *ToolsService) visible(viewing scope.ScopeKey) (*candidateMap, error) {
	var visible *candidateMap
	err := s.read(func() error {
		layers := s.layers.ChainLayers(viewing)
		own, _ := s.layers.Peek(viewing)
		inherited, err := s.layers.Global.candidates(viewing)
		if err != nil {
			return err
		}
		for _, layer := range layers {
			if layer == own {
				continue
			}
			candidates, err := layer.candidates(viewing)
			if err != nil {
				return err
			}
			for _, name := range candidates.names {
				inherited.set(name, candidates.byName[name])
			}
		}
		visible = newCandidateMap()
		for _, name := range inherited.names {
			admitted := true
			for _, layer := range layers {
				if !layer.admits(name) {
					admitted = false
					break
				}
			}
			if admitted {
				visible.set(name, inherited.byName[name])
			}
		}
		if own != nil {
			candidates, err := own.candidates(viewing)
			if err != nil {
				return err
			}
			for _, name := range candidates.names {
				visible.set(name, candidates.byName[name])
			}
		}
		return nil
	})
	return visible, err
}

// names collects the names a scope's contributions can offer before
// restrictions.
func (s *ToolsService) names(viewing scope.ScopeKey) (toolNames, error) {
	var result toolNames
	err := s.read(func() error {
		layers := s.layers.ChainLayers(viewing)
		own, _ := s.layers.Peek(viewing)
		inheritedLayers := []*toolLayer{s.layers.Global}
		for _, layer := range layers {
			if layer != own {
				inheritedLayers = append(inheritedLayers, layer)
			}
		}
		result.restrictable = map[string]bool{}
		seen := map[string]bool{}
		for _, layer := range inheritedLayers {
			names, err := layer.names()
			if err != nil {
				return err
			}
			for _, name := range names {
				result.restrictable[name] = true
				if !seen[name] {
					seen[name] = true
					result.known = append(result.known, name)
				}
			}
		}
		if own != nil {
			names, err := own.names()
			if err != nil {
				return err
			}
			for _, name := range names {
				if !seen[name] {
					seen[name] = true
					result.known = append(result.known, name)
				}
			}
		}
		return nil
	})
	return result, err
}

// registered resolves one registration as a scope sees it: nearer
// contributions shadow farther ones, and a restricted inherited tool reads
// as absent.
func (s *ToolsService) registered(name string, viewing scope.ScopeKey) (*ToolDefinition, error) {
	var candidate *toolCandidate
	err := s.read(func() error {
		layers := s.layers.ChainLayers(viewing)
		own, _ := s.layers.Peek(viewing)
		if own != nil {
			owned, err := own.candidate(name, viewing)
			if err != nil {
				return err
			}
			if owned != nil {
				candidate = owned
				return nil
			}
		}
		for _, layer := range layers {
			if !layer.admits(name) {
				return nil
			}
		}
		for index := len(layers) - 1; index >= 0; index-- {
			layer := layers[index]
			if layer == own {
				continue
			}
			inherited, err := layer.candidate(name, viewing)
			if err != nil {
				return err
			}
			if inherited != nil {
				candidate = inherited
				return nil
			}
		}
		global, err := s.layers.Global.candidate(name, viewing)
		candidate = global
		return err
	})
	if err != nil {
		return nil, err
	}
	return resolveToolCandidate(name, candidate)
}

// Get resolves one entry of the root a scope selects (nil scope = the root
// the unscoped context selects): a native root resolves the scope's
// registrations, a PTC root only its program entry. Fails with
// ToolRegistryUnavailableError when the selected root is missing or
// unloaded.
func (s *ToolsService) Get(name string, viewing scope.ScopeKey) (*ToolDefinition, error) {
	var definition *ToolDefinition
	err := s.callRoot(func() error {
		root, err := s.selectRoot(viewing)
		if err != nil {
			return err
		}
		definition, err = root.Get(name, viewing)
		return err
	})
	return definition, err
}

// GetAll lists the entries of the root a scope selects, which its model
// steps declare.
func (s *ToolsService) GetAll(viewing scope.ScopeKey) ([]*ToolDefinition, error) {
	var definitions []*ToolDefinition
	err := s.callRoot(func() error {
		root, err := s.selectRoot(viewing)
		if err != nil {
			return err
		}
		listed, err := root.GetAll(viewing)
		if err != nil {
			return err
		}
		definitions, err = ResolveToolList(listed)
		return err
	})
	return definitions, err
}

// callRoot runs one call into a root registry; a root that reads ctx.tools
// during the call fails instead of recursing.
func (s *ToolsService) callRoot(call func() error) error {
	if s.viewing.inside() {
		return inclusionCycle()
	}
	id, ok := s.callingRoot.enter()
	if !ok {
		return NewToolCompositionError("a root tool registry must not include or read ctx.tools; ctx.tools.setRoot() gives the root the registrations each scope sees")
	}
	defer s.callingRoot.leave(id)
	return call()
}

func (s *ToolsService) rootKey(viewing scope.ScopeKey) scope.ScopeKey {
	if viewing == nil {
		return s.unscoped
	}
	return viewing
}

// SetRoot selects the root registry for owner's scope; an unscoped owner
// selects the root for every scope without its own. Agents use the nearest
// selected root. The root includes the registrations each viewing scope
// sees, and keeps them after unloading so accepted batches settle their
// calls; selecting the same registry again does not include them twice.
// Unloading leaves the selection unavailable until it is replaced.
func (s *ToolsService) SetRoot(owner cordis.Context, registry ToolRegistry) (*cordis.Disposer, error) {
	viewing := scope.ScopeOf(owner)
	key := s.rootKey(viewing)
	s.mu.Lock()
	existing := s.roots[key]
	s.mu.Unlock()
	if existing != nil && existing.registry != nil {
		return nil, fmt.Errorf("Only one root tool registry may be installed in each scope")
	}
	record := &rootSelection{registry: registry}
	var failure error
	disposer, err := owner.EffectLabeled("tools.setRoot()", func() cordis.Effect {
		// A root that reads ctx.tools fails this probe instead of later queries.
		err := s.callRoot(func() error {
			s.mu.Lock()
			included := s.includedRoots[registry]
			s.mu.Unlock()
			var removeInclusion func()
			if !included {
				remove, err := registry.Include(s.registrations)
				if err != nil {
					return err
				}
				removeInclusion = remove
			}
			listed, err := registry.GetAll(viewing)
			if err == nil {
				_, err = ResolveToolList(listed)
			}
			if err != nil {
				if removeInclusion != nil {
					removeInclusion()
				}
				return err
			}
			// The inclusion stays for the registry's lifetime (includedRoots).
			return nil
		})
		if err != nil {
			failure = err
			return nil
		}
		s.mu.Lock()
		s.roots[key] = record
		s.includedRoots[registry] = true
		s.mu.Unlock()
		s.notifyChange()
		return cordis.Effect{func() {
			// Keep an unloaded selection so calls cannot fall through to a different root.
			s.mu.Lock()
			record.registry = nil
			s.mu.Unlock()
			s.notifyChange()
		}}
	})
	if err != nil {
		return nil, err
	}
	if failure != nil {
		disposer.Dispose()
		return nil, failure
	}
	return disposer, nil
}

// selectRoot resolves the nearest root selected along the scope chain,
// ending with the unscoped selection.
func (s *ToolsService) selectRoot(viewing scope.ScopeKey) (ToolRegistry, error) {
	chain := append(scope.ScopeChainOf(viewing), scope.ScopeKey(s.unscoped))
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, key := range chain {
		if record, ok := s.roots[key]; ok {
			if record.registry == nil {
				return nil, NewToolRegistryUnavailableError()
			}
			return record.registry, nil
		}
	}
	return nil, NewToolRegistryUnavailableError()
}

// Execute executes a complete batch of calls to the entries of the root the
// Agent selects (or the unscoped root for a standalone call). With a model
// step, only the exact entries the step declared run; any other call fails
// as UNKNOWN_TOOL. A call naming a tool the Agent can reach only from the
// root's entries, such as a program binding, fails as UNKNOWN_TOOL before
// policy. An accepted batch settles through the root it started with even if
// that root unloads. One outcome is returned per input call in input order.
// Internal failures return *ToolBatchExecutionError after draining.
func (s *ToolsService) Execute(input ToolBatchInput) (ToolBatchResult, error) {
	if s.Spec != nil && s.Spec.Observe != nil {
		s.Spec.Observe(input)
	}
	var viewing scope.ScopeKey
	if input.Agent != nil {
		viewing = input.Agent
	}
	root, err := s.selectRoot(viewing)
	if err != nil {
		return ToolBatchResult{}, err
	}
	pipeline := newPipeline(s.ctx, s, ToolExecutionSource{
		Get: func(name string, viewing scope.ScopeKey, step *ToolStep) (*ToolDefinition, error) {
			var entry *ToolDefinition
			if err := s.callRoot(func() (err error) { entry, err = root.Get(name, viewing); return err }); err != nil {
				return nil, err
			}
			if entry != nil && (step == nil || step.Declares(entry)) {
				return entry, nil
			}
			return nil, nil
		},
		Reject: func(exec ToolExecutionInput) error {
			viewing := inputAgentKey(exec)
			// Only a registered tool the root does not offer directly, such as a program binding, is refused.
			var direct *ToolDefinition
			if err := s.callRoot(func() (err error) { direct, err = root.Get(exec.Name, viewing); return err }); err != nil {
				return err
			}
			if direct != nil {
				return nil
			}
			registered, err := s.registered(exec.Name, viewing)
			if err != nil {
				return err
			}
			if registered == nil {
				return nil
			}
			// A step's declarations count only while the batch's root still offers them.
			var callable []*ToolDefinition
			if exec.ToolStep == nil {
				if err := s.callRoot(func() (err error) { callable, err = root.GetAll(viewing); return err }); err != nil {
					return err
				}
			} else {
				for _, entry := range exec.ToolStep.Declarations() {
					var current *ToolDefinition
					if err := s.callRoot(func() (err error) { current, err = root.Get(entry.Name, viewing); return err }); err != nil {
						return err
					}
					if current == entry {
						callable = append(callable, entry)
					}
				}
			}
			names := []string{}
			seen := map[string]bool{}
			for _, entry := range callable {
				if !seen[entry.Name] {
					seen[entry.Name] = true
					names = append(names, entry.Name)
				}
			}
			return NewToolNotFoundError(exec.Name, names)
		},
	})
	pipeline.spec = s.Spec
	return ExecuteToolBatch(input, pipeline)
}

// Guard registers a monotonic denial in owner's scope.
func (s *ToolsService) Guard(owner cordis.Context, guard ToolGuard) (*cordis.Disposer, error) {
	return s.guards.Effect(owner, func(layer *guardLayer) (func(), error) {
		return layer.guards.Append(guard), nil
	}, scope.EffectOptions{Label: "tools.guard()"})
}

// CheckGuards checks global and inherited guards after pre-execute policy
// and approval resolve; it returns the first denial, or nil.
func (s *ToolsService) CheckGuards(exec *ToolExecution) *ToolGuardDenial {
	layers := append([]*guardLayer{s.guards.Global}, s.guards.ChainLayers(agentKey(exec))...)
	for _, layer := range layers {
		for guard := range layer.guards.Values() {
			if denial := guard(exec); denial != nil {
				return denial
			}
		}
	}
	return nil
}

// inclusionCycle is the failure of a read that re-enters ctx.tools through
// an included registry.
func inclusionCycle() *ToolCompositionError {
	return NewToolCompositionError("tool registry inclusion cycle reaches ctx.tools")
}

// Config is the (retired) service configuration: both keys are `never`.
type Config struct{}

// ConfigSchema is DSH `ToolsService.Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("mode", schemastery.Never().Description("Removed. Mount a native or PTC root tool registry instead.")),
	schemastery.Field("maxParallelSubCalls", schemastery.Never().Description("Moved to the PTC tool registry configuration.")),
)

// Plugin mounts ToolsService as `tools` (inject systemPrompt).
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return ServiceName }

// Inject implements the DSH `static inject`.
func (*Plugin) Inject() []string { return []string{systemprompt.ServiceName} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	if _, err := schemastery.Parse[map[string]any](ConfigSchema, value); err != nil {
		return err
	}
	prompt, _ := cordis.Get(ctx, systemprompt.Key)
	service, err := NewToolsService(ctx, prompt)
	if err != nil {
		return err
	}
	_, err = ctx.Provide(Key, service)
	return err
}

// ToolRuntime is the DSH alias of ToolsService.
type ToolRuntime = ToolsService
