// Port of DSH packages/preset/agent-preset-registry/src/index.ts: declarative
// Agent capability sets, activation and session binding.

package agentpresetregistry

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	dshsettings "github.com/zeokeel/zeokeel/packages/settings/settings"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
	"github.com/zeokeel/zeokeel/third_party/loader"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the Cordis service name (`ctx.agentPresets`).
const ServiceName = "agentPresets"

// Key resolves the registry.
var Key = cordis.NewServiceKey[*AgentPresetRegistry](ServiceName)

// toolsChangeEvent is core/tools `tools/change` (named here so the registry
// does not link the tools runtime, as DSH imports it type-only).
const toolsChangeEvent = "tools/change"

// generationKey is a revision's scope key; non-zero size so every revision
// gets a distinct pointer (DSH `const key = {}`).
type generationKey struct{ _ byte }

// generation is one retained revision.
type generation struct {
	scope   *scope.Scope
	key     *generationKey
	mount   *PresetMount
	users   int
	retired bool
}

// definition is one registered declaration.
type definition struct {
	config  PresetDefinition
	baseDir string
	ready   chan struct{}
	// generation is the mounted revision (nil while activating or broken).
	generation *generation
	// broken is the mount failure; empty while a tree is mounted, whose rows
	// diagnostic re-audits on read.
	broken string
}

// binding is one scoped Agent's link to a revision.
type binding struct {
	parent     *scope.ScopeParentBinding
	generation *generation
}

// switchLock serializes preset selection for one Agent in arrival order
// (DSH chains each selection onto the previous one's promise): tail is
// closed when the last queued selection finishes.
type switchLock struct {
	tail chan struct{}
}

// AgentPresetRegistry is the registry of YAML-declared presets and the
// revisions live Agents retain (`ctx.agentPresets`).
type AgentPresetRegistry struct {
	owner      cordis.Context
	config     Config
	loader     *loader.Loader
	entry      *loader.Entry
	agents     *coreagent.AgentRegistry
	projection *sessionprojection.ProjectionHandle[*string]

	mu          sync.Mutex
	definitions map[string]*definition
	order       []string
	generations []*generation
	bindings    map[scope.ScopeKey]*binding
	switches    map[session.SessionID]*switchLock
}

// New builds the registry owned by ctx (the plugin's fiber context). The
// `loader`, `sessionProjections` and `agents` services are read from ctx.
func New(ctx cordis.Context, config Config) (*AgentPresetRegistry, error) {
	r := &AgentPresetRegistry{
		owner: ctx, config: config,
		definitions: map[string]*definition{},
		bindings:    map[scope.ScopeKey]*binding{},
		switches:    map[session.SessionID]*switchLock{},
	}
	r.loader, _ = ctx.Get(loader.ServiceKey)
	r.agents, _ = ctx.Get(coreagent.Key)
	if r.loader != nil {
		// DSH `ctx.fiber.entry`: the registry's own Loader row owns every
		// preset tree (its id prefixes the rows).
		if fiber := ctx.Fiber(); fiber != nil {
			for _, entry := range r.loader.Entries() {
				if f := entry.Fiber(); f != nil && f.ID() == fiber.ID() {
					r.entry = entry
					break
				}
			}
		}
	}
	handle, err := sessionprojection.Register(ctx, AgentPresetProjectionDefinition())
	if err != nil {
		return nil, err
	}
	r.projection = handle
	if err := dshsettings.ConfigurePresentation(ctx, dshsettings.Presentation{Auto: dshsettings.Bool(false)}); err != nil {
		return nil, err
	}
	if _, err := session.OnEvent(ctx, func(s *session.Session, event session.SessionEvent) {
		if event.Type != SelectedEventType {
			return
		}
		data, err := session.DecodeData[SelectedData](event)
		if err != nil {
			return
		}
		ctx.Emit(EventSelected, s.ID(), data.AgentPreset)
	}); err != nil {
		return nil, err
	}
	return r, nil
}

// DefaultID is the default preset for a subsequently created session: the
// saved selection, else the deployment default; ok=false when neither is
// configured.
func (r *AgentPresetRegistry) DefaultID() (string, bool) {
	if r.config.SelectedDefault != nil {
		if selected, ok := r.config.SelectedDefault.Get().(string); ok {
			return selected, true
		}
	}
	if r.config.Default != nil {
		return *r.config.Default, true
	}
	return "", false
}

func (r *AgentPresetRegistry) availableLocked() []string {
	return append([]string{}, r.order...)
}

func (r *AgentPresetRegistry) available() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.availableLocked()
}

func notFound(wanted string, available []string) error {
	return gateway.NewRemoteError(ErrNotFound, "Unknown agent preset: "+wanted,
		map[string]any{"agentPreset": wanted, "available": available})
}

// requested is the requested preset, or the default for a caller that names
// none ("").
func (r *AgentPresetRegistry) requested(id string) (string, error) {
	if id != "" {
		return id, nil
	}
	if wanted, ok := r.DefaultID(); ok {
		return wanted, nil
	}
	return "", gateway.NewRemoteError(ErrNoDefault, "No default agent preset is configured. Specify a preset or configure `default`.",
		map[string]any{"available": r.available()})
}

// PresetForSession reads the preset recorded for a Session, including
// selections no longer in the roster (nil when none was selected).
func (r *AgentPresetRegistry) PresetForSession(s *session.Session) *string {
	return r.projection.StateOf(s)
}

// Register registers and eagerly mounts a definition; an activation failure
// stays visible in the roster. owner is the declaring plugin's context (its
// Loader row's tree supplies the resolution base). The returned disposer
// unregisters the definition; the declaring plugin owns it.
func (r *AgentPresetRegistry) Register(owner cordis.Context, config PresetDefinition) (func() error, error) {
	if strings.TrimSpace(config.ID) == "" {
		return nil, errors.New("Preset id must not be empty")
	}
	record := &definition{config: config, baseDir: r.baseDirOf(owner), ready: make(chan struct{})}
	r.mu.Lock()
	if _, exists := r.definitions[config.ID]; exists {
		r.mu.Unlock()
		return nil, fmt.Errorf("Duplicate agent preset: %s", config.ID)
	}
	r.definitions[config.ID] = record
	r.order = append(r.order, config.ID)
	r.mu.Unlock()
	var once sync.Once
	unregister := func() error {
		var err error
		once.Do(func() {
			r.mu.Lock()
			if r.definitions[config.ID] == record {
				delete(r.definitions, config.ID)
				r.order = removeString(r.order, config.ID)
			}
			r.mu.Unlock()
			<-record.ready
			r.mu.Lock()
			g := record.generation
			if g != nil {
				g.retired = true
			}
			r.mu.Unlock()
			if g != nil {
				err = r.collect(g)
			}
		})
		return err
	}
	r.activate(record)
	return unregister, nil
}

// baseDirOf is the declaring Loader row's tree base (DSH `ctx.baseUrl`).
func (r *AgentPresetRegistry) baseDirOf(owner cordis.Context) string {
	if r.loader == nil {
		return ""
	}
	fiber := owner.Fiber()
	if fiber != nil {
		for _, entry := range r.loader.Entries() {
			if f := entry.Fiber(); f != nil && f.ID() == fiber.ID() {
				if parent := entry.Parent(); parent != nil && parent.Tree != nil {
					return parent.Tree.BaseDir
				}
			}
		}
	}
	return r.loader.BaseDir
}

func removeString(list []string, value string) []string {
	for i, item := range list {
		if item == value {
			return append(list[:i:i], list[i+1:]...)
		}
	}
	return list
}

func (r *AgentPresetRegistry) activate(record *definition) {
	defer close(record.ready)
	key := &generationKey{}
	revision, err := scope.CreateScope(r.owner, key, nil)
	if err != nil {
		r.fail(record, err, nil)
		return
	}
	if problem, broken := EntryListProblem(record.config.Plugins); broken {
		r.fail(record, errors.New(problem), revision)
		return
	}
	mount, err := MountPreset(revision.Ctx, r.loader, r.entry, record.baseDir, record.config.ID, record.config.Plugins)
	if err != nil {
		r.fail(record, err, revision)
		return
	}
	g := &generation{scope: revision, key: key, mount: mount}
	if _, err := revision.Ctx.EffectLabeled("agent-preset.mount", func() cordis.Effect {
		r.mu.Lock()
		r.generations = append(r.generations, g)
		r.mu.Unlock()
		return cordis.Effect{func() { r.forget(g) }}
	}); err != nil {
		r.fail(record, err, revision)
		return
	}
	r.mu.Lock()
	record.generation = g
	r.mu.Unlock()
}

func (r *AgentPresetRegistry) fail(record *definition, err error, revision *scope.Scope) {
	r.mu.Lock()
	record.broken = err.Error()
	r.mu.Unlock()
	r.owner.Logger().Warn(fmt.Sprintf("agent preset %s: %s", record.config.ID, err.Error()), nil)
	if revision != nil {
		_ = revision.Dispose()
	}
}

func (r *AgentPresetRegistry) forget(g *generation) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, item := range r.generations {
		if item == g {
			r.generations = append(r.generations[:i:i], r.generations[i+1:]...)
			return
		}
	}
}

// diagnostic is the current activation diagnostic of a definition ("" when
// usable). A mount failure is final; a mounted tree is re-audited on every
// read, waiting for the Host tree to settle before reporting a row that
// waits for a service. Callers must not run inside a Host row's activation.
func (r *AgentPresetRegistry) diagnostic(record *definition) string {
	<-record.ready
	r.mu.Lock()
	g, broken := record.generation, record.broken
	r.mu.Unlock()
	if g == nil {
		return broken
	}
	audit := AuditRows(g.mount.Tree)
	if len(audit.Pending) > 0 {
		r.owner.WhenIdle()
		audit = AuditRows(g.mount.Tree)
	}
	lines := append(append([]string{}, audit.Failed...), audit.Pending...)
	return strings.Join(lines, "\n")
}

func (r *AgentPresetRegistry) collect(g *generation) error {
	r.mu.Lock()
	if !g.retired || g.users != 0 {
		r.mu.Unlock()
		return nil
	}
	r.mu.Unlock()
	r.forget(g)
	return g.scope.Dispose()
}

func (r *AgentPresetRegistry) generationFor(ctx cordis.Context) *generation {
	key := scope.ScopeOf(ctx)
	if key == nil {
		return nil
	}
	parent := scope.ScopeParentOf(key)
	if parent == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, g := range r.generations {
		if scope.ScopeKey(g.key) == parent {
			return g
		}
	}
	return nil
}

func inspect(g *generation) AgentPresetInspection {
	return AgentPresetInspection{
		ID:             g.mount.PresetID,
		Modules:        ActiveCompositionModules(g.mount.Tree),
		LeakedServices: g.mount.LeakedServices(),
	}
}

// InspectCompositions inspects every retained revision: detached module
// references and isolation diagnostics.
func (r *AgentPresetRegistry) InspectCompositions() []AgentPresetInspection {
	r.mu.Lock()
	generations := append([]*generation{}, r.generations...)
	r.mu.Unlock()
	out := []AgentPresetInspection{}
	for _, g := range generations {
		out = append(out, inspect(g))
	}
	return out
}

// InspectCompositionsFor inspects the exact revision an Agent context
// joined; no match returns an empty list.
func (r *AgentPresetRegistry) InspectCompositionsFor(ctx cordis.Context) []AgentPresetInspection {
	g := r.generationFor(ctx)
	if g == nil {
		return []AgentPresetInspection{}
	}
	return []AgentPresetInspection{inspect(g)}
}

func (r *AgentPresetRegistry) snapshot() []*definition {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*definition, 0, len(r.order))
	for _, id := range r.order {
		out = append(out, r.definitions[id])
	}
	return out
}

var (
	collatorMu sync.Mutex
	collator   = collate.New(language.Und)
)

// localeCompare is `String.prototype.localeCompare` (ICU root collation).
func localeCompare(a, b string) int {
	collatorMu.Lock()
	defer collatorMu.Unlock()
	return collator.CompareString(a, b)
}

func orderOf(row AgentPreset) float64 {
	if row.Order == nil {
		return math.Inf(1)
	}
	return *row.Order
}

// List reads every declared preset, including activation failures, sorted by
// `order` (absent last) and then id.
func (r *AgentPresetRegistry) List() []AgentPreset {
	records := r.snapshot()
	rows := make([]AgentPreset, len(records))
	var wg sync.WaitGroup
	for i, record := range records {
		wg.Add(1)
		go func() {
			defer wg.Done()
			row := AgentPreset{ID: record.config.ID, Name: record.config.Name, Description: record.config.Description, Order: record.config.Order}
			if broken := r.diagnostic(record); broken != "" {
				row.Broken = &broken
			}
			rows[i] = row
		}()
	}
	wg.Wait()
	sort.SliceStable(rows, func(i, j int) bool {
		// JS `(a.order ?? Infinity) - (b.order ?? Infinity) || a.id.localeCompare(b.id)`:
		// Infinity - Infinity is NaN, which falls through to the id.
		difference := orderOf(rows[i]) - orderOf(rows[j])
		if difference != 0 && !math.IsNaN(difference) {
			return difference < 0
		}
		return localeCompare(rows[i].ID, rows[j].ID) < 0
	})
	return rows
}

// RemoteExportList reads the selection roster (`agentPresets/list`): current
// presets, each marked when it is the default.
func (r *AgentPresetRegistry) RemoteExportList() AgentPresetRoster {
	defaultID, hasDefault := r.DefaultID()
	presets := []AgentPresetRow{}
	for _, row := range r.List() {
		presets = append(presets, AgentPresetRow{
			ID: row.ID, Name: row.Name, Description: row.Description, Order: row.Order, Broken: row.Broken,
			IsDefault: hasDefault && row.ID == defaultID,
		})
	}
	return AgentPresetRoster{Presets: presets}
}

// Resolve resolves an identity ("" = the default) without starting an Agent:
// current metadata, including the failure when activation failed.
func (r *AgentPresetRegistry) Resolve(id string) (AgentPreset, error) {
	wanted, err := r.requested(id)
	if err != nil {
		return AgentPreset{}, err
	}
	r.mu.Lock()
	record := r.definitions[wanted]
	available := r.availableLocked()
	r.mu.Unlock()
	if record == nil {
		return AgentPreset{}, notFound(wanted, available)
	}
	out := AgentPreset{ID: wanted}
	if broken := r.diagnostic(record); broken != "" {
		out.Broken = &broken
	}
	return out, nil
}

// ReadDocument reads one declaration's child plugin list as YAML, for viewing
// only (`agentPresets/read`).
func (r *AgentPresetRegistry) ReadDocument(agentPreset string) (AgentPresetDocument, error) {
	r.mu.Lock()
	record := r.definitions[agentPreset]
	available := r.availableLocked()
	r.mu.Unlock()
	if record == nil {
		return AgentPresetDocument{}, notFound(agentPreset, available)
	}
	config := record.config
	return AgentPresetDocument{
		AgentPreset: config.ID,
		Content:     stringifyEntryYAML(config.Plugins),
		Name:        config.Name,
		Description: config.Description,
	}, nil
}

func (r *AgentPresetRegistry) retain(id string) (*generation, error) {
	wanted, err := r.requested(id)
	if err != nil {
		return nil, err
	}
	for {
		r.mu.Lock()
		record := r.definitions[wanted]
		available := r.availableLocked()
		r.mu.Unlock()
		if record == nil {
			return nil, notFound(wanted, available)
		}
		broken := r.diagnostic(record)
		r.mu.Lock()
		if r.definitions[wanted] != record {
			r.mu.Unlock()
			continue
		}
		g := record.generation
		if broken != "" || g == nil {
			r.mu.Unlock()
			return nil, gateway.NewRemoteError(ErrInvalid, broken, map[string]any{"agentPreset": wanted, "reason": broken})
		}
		g.users++
		r.mu.Unlock()
		return g, nil
	}
}

func (r *AgentPresetRegistry) release(g *generation) error {
	r.mu.Lock()
	g.users--
	r.mu.Unlock()
	return r.collect(g)
}

func (r *AgentPresetRegistry) bind(ctx cordis.Context, g *generation) error {
	key := scope.ScopeOf(ctx)
	if key == nil {
		return errors.New("Agent preset binding requires a scoped context")
	}
	r.mu.Lock()
	current := r.bindings[key]
	if current != nil && current.generation == g {
		r.mu.Unlock()
		return nil
	}
	if current == nil {
		r.mu.Unlock()
		return r.join(ctx, key, g)
	}
	if err := current.parent.Rebind(g.key); err != nil {
		r.mu.Unlock()
		return err
	}
	old := current.generation
	g.users++
	current.generation = g
	old.users--
	r.mu.Unlock()
	return r.collect(old)
}

func (r *AgentPresetRegistry) join(ctx cordis.Context, key scope.ScopeKey, g *generation) error {
	parent, err := scope.BindScopeParent(key, g.key)
	if err != nil {
		return err
	}
	b := &binding{parent: parent, generation: g}
	r.mu.Lock()
	g.users++
	r.bindings[key] = b
	r.mu.Unlock()
	_, err = ctx.EffectLabeled("agent-preset.binding", func() cordis.Effect {
		return cordis.Effect{func() {
			r.mu.Lock()
			if r.bindings[key] == b {
				delete(r.bindings, key)
			}
			current := b.generation
			current.users--
			r.mu.Unlock()
			if err := r.collect(current); err != nil {
				r.owner.Logger().Warn("agent preset binding: "+err.Error(), nil)
			}
		}}
	})
	if err != nil {
		r.mu.Lock()
		delete(r.bindings, key)
		g.users--
		r.mu.Unlock()
	}
	return err
}

// Mount binds an unpublished Agent (its setup context) to the current
// revision of id ("" = the default) and returns the bound identity.
func (r *AgentPresetRegistry) Mount(ctx cordis.Context, id string) (AgentPreset, error) {
	g, err := r.retain(id)
	if err != nil {
		return AgentPreset{}, err
	}
	bindErr := r.bind(ctx, g)
	releaseErr := r.release(g)
	if bindErr != nil {
		return AgentPreset{}, bindErr
	}
	if releaseErr != nil {
		return AgentPreset{}, releaseErr
	}
	return AgentPreset{ID: g.mount.PresetID}, nil
}

// ComposeFrom joins a child to the exact revision retained by its parent. It
// returns the inherited preset id, or ok=false in a preset-free composition.
func (r *AgentPresetRegistry) ComposeFrom(ctx, parent cordis.Context) (string, bool, error) {
	g := r.generationFor(parent)
	if g == nil {
		if other, ok := parent.Get(Key); ok && other != nil {
			if _, composed := other.ComposedPreset(parent); composed {
				return "", false, errors.New("Parent preset revision is unavailable")
			}
		}
		return "", false, nil
	}
	key := scope.ScopeOf(ctx)
	if key == nil {
		return "", false, errors.New("Child preset binding requires a scope")
	}
	r.mu.Lock()
	_, joined := r.bindings[key]
	r.mu.Unlock()
	if joined {
		return "", false, errors.New("Child already joined a preset")
	}
	if err := r.join(ctx, key, g); err != nil {
		return "", false, err
	}
	return g.mount.PresetID, true, nil
}

// ComposedPreset reads the preset a live Agent context uses, if bound.
func (r *AgentPresetRegistry) ComposedPreset(ctx cordis.Context) (string, bool) {
	if g := r.generationFor(ctx); g != nil {
		return g.mount.PresetID, true
	}
	return "", false
}

// ServiceFor reads a service supplied inside an Agent's isolated preset
// group (agentCtx is the Agent's context).
func (r *AgentPresetRegistry) ServiceFor(agentCtx cordis.Context, name string) (any, bool) {
	g := r.generationFor(agentCtx)
	if g == nil {
		return nil, false
	}
	return g.mount.ServiceFor(name)
}

// Recompose rebinds a blank Agent context; the caller owns the blank-session
// check. It announces `tools/change`; an observer failure is only logged.
func (r *AgentPresetRegistry) Recompose(ctx cordis.Context, id string) (AgentPreset, error) {
	preset, err := r.Mount(ctx, id)
	if err != nil {
		return preset, err
	}
	func() {
		defer func() {
			if failure := recover(); failure != nil {
				r.owner.Logger().Warn(fmt.Sprintf("Preset tools observer: %v", failure), nil)
			}
		}()
		r.owner.Emit(toolsChangeEvent)
	}()
	return preset, nil
}

func (r *AgentPresetRegistry) lockSwitch(id session.SessionID) func() {
	r.mu.Lock()
	lock := r.switches[id]
	if lock == nil {
		lock = &switchLock{}
		r.switches[id] = lock
	}
	previous, mine := lock.tail, make(chan struct{})
	lock.tail = mine
	r.mu.Unlock()
	if previous != nil {
		<-previous
	}
	return func() {
		r.mu.Lock()
		close(mine)
		if lock.tail == mine && r.switches[id] == lock {
			delete(r.switches, id)
		}
		r.mu.Unlock()
	}
}

// Select selects a preset before a session starts its first turn
// (`agentPresets/select`). A Session whose log records the preset and whose
// Agent runs its current revision keeps its composition; nothing is logged
// or announced. Selections for one Agent run one at a time.
func (r *AgentPresetRegistry) Select(agent coreagent.Agent, agentPreset string) (string, error) {
	unlock := r.lockSwitch(agent.ID())
	defer unlock()
	if r.agents != nil {
		if boundary := r.agents.TurnBoundaryOf(agent.Session()); boundary != nil && (boundary.OpenTurnStartSeq != nil || boundary.LastTurn > 0) {
			return "", gateway.NewRemoteError(ErrLocked, "This session has already started",
				map[string]any{"sessionId": string(agent.ID()), "agentPreset": agentPreset})
		}
	}
	r.mu.Lock()
	var current *generation
	if record := r.definitions[agentPreset]; record != nil {
		current = record.generation
	}
	r.mu.Unlock()
	if current != nil && r.generationFor(agent.Ctx()) == current {
		if recorded := r.projection.StateOf(agent.Session()); recorded != nil && *recorded == agentPreset {
			return agentPreset, nil
		}
	}
	preset, err := r.Recompose(agent.Ctx(), agentPreset)
	if err != nil {
		return "", err
	}
	if _, err := agent.Session().Append(SelectedEventType, SelectedData{AgentPreset: preset.ID}, nil); err != nil {
		return "", err
	}
	return preset.ID, nil
}

// ScopeLease is a retained revision for a cold scoped read; Dispose it after
// the read completes (idempotent).
type ScopeLease struct {
	// Key is the revision's scope key.
	Key scope.ScopeKey

	once    sync.Once
	release func() error
}

// Dispose releases the lease.
func (l *ScopeLease) Dispose() error {
	var err error
	l.once.Do(func() { err = l.release() })
	return err
}

// AcquireScope retains the current registrations of id ("" = the default)
// for cold transcript presentation.
func (r *AgentPresetRegistry) AcquireScope(id string) (*ScopeLease, error) {
	g, err := r.retain(id)
	if err != nil {
		return nil, err
	}
	return &ScopeLease{Key: g.key, release: func() error { return r.release(g) }}, nil
}

// CompositionInventory reads plugin rows without creating an Agent: current
// declaration metadata and activation states.
func (r *AgentPresetRegistry) CompositionInventory() []AgentPresetComposition {
	records := r.snapshot()
	defaultID, hasDefault := r.DefaultID()
	out := make([]AgentPresetComposition, len(records))
	var wg sync.WaitGroup
	for i, record := range records {
		wg.Add(1)
		go func() {
			defer wg.Done()
			config := record.config
			broken := r.diagnostic(record)
			row := AgentPresetComposition{ID: config.ID, Name: config.Name, Description: config.Description,
				IsDefault: hasDefault && config.ID == defaultID}
			if broken != "" {
				row.Broken = &broken
			}
			r.mu.Lock()
			g := record.generation
			r.mu.Unlock()
			if g != nil {
				row.Rows = MountedCompositionRows(g.mount.Tree)
			} else {
				rows, _, failed := DefinitionComposition(config.Plugins, func(string) (any, error) {
					return nil, errors.New("Inactive definition")
				})
				if failed {
					rows = []AgentPresetCompositionRow{}
				}
				row.Rows = rows
			}
			out[i] = row
		}()
	}
	wg.Wait()
	return out
}

type readArgs struct {
	AgentPreset string `remote:"agentPreset"`
}

type selectArgs struct {
	Agent       coreagent.Agent `remote:"agent,lookup"`
	AgentPreset string          `remote:"agentPreset"`
}

// Plugin is the `@deepseek-ai/dsh-agent-preset-registry` Loader row: it
// provides `ctx.agentPresets` and the `agentPresets/*` Remote methods.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "agent-preset-registry" }

// Inject is DSH `static inject = ['loader', 'sessionProjections', 'agents']`.
func (*Plugin) Inject() []string {
	return []string{"loader", sessionprojection.ServiceName, coreagent.ServiceName}
}

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin (the constructor plus `[Service.init]`).
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	if config.SelectedDefault == nil {
		config.SelectedDefault = &cosmokit.Volatile{}
	}
	registry, err := New(ctx, config)
	if err != nil {
		return err
	}
	if _, err := gateway.Register(ctx, agentPresetRegistryMethods...); err != nil {
		return err
	}
	_, err = ctx.Provide(Key, registry)
	return err
}

// agentPresetRegistryOf resolves the service owning one invocation of this package.
// The Gateway already refused the call when the service is absent.
func agentPresetRegistryOf(inv *gateway.Invocation) *AgentPresetRegistry {
	return gateway.MustReceiver[*AgentPresetRegistry](inv)
}

// agentPresetRegistryMethods is this package's static Remote surface, declared at
// package load (see packages/api/gateway/static.go).
// agentPresetRegistryService is the option every method here carries: the Cordis key
// checked (and resolved) at call time.
var agentPresetRegistryService = gateway.WithService(ServiceName)

var agentPresetRegistryMethods = []gateway.Method{
	gateway.Unary(ServiceName, "list", func(inv *gateway.Invocation, _ struct{}) (AgentPresetRoster, error) {
		return agentPresetRegistryOf(inv).RemoteExportList(), nil
	}, agentPresetRegistryService),
	gateway.Unary(ServiceName, "read", func(inv *gateway.Invocation, a readArgs) (AgentPresetDocument, error) {
		return agentPresetRegistryOf(inv).ReadDocument(a.AgentPreset)
	}, agentPresetRegistryService),
	gateway.Unary(ServiceName, "select", func(inv *gateway.Invocation, a selectArgs) (string, error) {
		return agentPresetRegistryOf(inv).Select(a.Agent, a.AgentPreset)
	}, agentPresetRegistryService),
}

func init() { gateway.Declare(PackageName, agentPresetRegistryMethods...) }
