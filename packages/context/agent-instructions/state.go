// Port of DSH packages/context/agent-instructions/src/state.ts:
// session-visible workspace instruction state and dynamic reconciliation.

package agentinstructions

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"sync"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// Name is the plugin name and the message source kind it owns.
const Name = "agent-instructions"

// AgentInstructionSource is the durable producer, file, and reconciliation
// facts for one workspace context (`{kind:'agent-instructions',
// form:'instructions', baseline?, baselineIdentity?, changes}`).
type AgentInstructionSource struct {
	Kind string `json:"kind"`
	// Form is always `instructions`.
	Form string `json:"form"`
	// Baseline marks the complete startup/resume baseline rather than a
	// later delta.
	Baseline bool `json:"baseline,omitempty"`
	// BaselineIdentity is the discovery, precedence, and budget identity
	// used to validate a resumed baseline ("" = absent).
	BaselineIdentity string                   `json:"baselineIdentity,omitempty"`
	Changes          []AgentInstructionChange `json:"changes"`
}

// MessageSource encodes the source in DSH field order without HTML escaping.
func (s AgentInstructionSource) MessageSource() llm.MessageSource {
	if s.Changes == nil {
		s.Changes = []AgentInstructionChange{}
	}
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(s)
	return llm.MessageSource{Kind: Name, Raw: json.RawMessage(bytes.TrimRight(buf.Bytes(), "\n"))}
}

func newSource(baseline bool, identity string, changes []AgentInstructionChange) AgentInstructionSource {
	return AgentInstructionSource{Kind: Name, Form: llm.ContextFormInstructions, Baseline: baseline, BaselineIdentity: identity, Changes: changes}
}

// InstructionVersionState is the per-scope metadata cache; instruction
// prose is deliberately not retained.
type InstructionVersionState struct {
	Path    string
	Version FsVersion
	Digest  string
	// TrimmedDigest suppresses candidate-group duplicates on the metadata
	// fast path without re-reading a sibling.
	TrimmedDigest string
}

// InstructionVersionCache is the session-isolated fast-path state keyed by
// logical instruction scope (DSH `WeakMap<Session, Map>`). Callers
// serialize reconciliation per Session.
type InstructionVersionCache struct {
	mu       sync.Mutex
	sessions map[*session.Session]map[string]InstructionVersionState
}

// NewInstructionVersionCache creates an empty cache.
func NewInstructionVersionCache() *InstructionVersionCache {
	return &InstructionVersionCache{sessions: map[*session.Session]map[string]InstructionVersionState{}}
}

// Get returns the scope states of one Session.
func (c *InstructionVersionCache) Get(s *session.Session) (map[string]InstructionVersionState, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	states, ok := c.sessions[s]
	return states, ok
}

// Has reports whether the Session has cached state.
func (c *InstructionVersionCache) Has(s *session.Session) bool {
	_, ok := c.Get(s)
	return ok
}

func (c *InstructionVersionCache) set(s *session.Session, states map[string]InstructionVersionState) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sessions[s] = states
}

// Delete drops the Session's state.
func (c *InstructionVersionCache) Delete(s *session.Session) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.sessions, s)
}

// InstructionVersionUpdate is a metadata-cache transition associated with
// one rendered instruction change. A nil State deletes the scope; a
// duplicate-removal notice can retain metadata for its still-present file.
type InstructionVersionUpdate struct {
	Change AgentInstructionChange
	State  *InstructionVersionState
}

// ReconciledInstructionContext is a rendered reconciliation plus its
// metadata-cache transitions.
type ReconciledInstructionContext struct {
	Context        llm.Message
	VersionUpdates []InstructionVersionUpdate
}

func agentInstructionsHook(text string, changes []AgentInstructionChange) llm.Message {
	return llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, newSource(false, "", changes).MessageSource())
}

// AgentInstructionsMessage builds the user-role message for a rendered
// baseline.
func AgentInstructionsMessage(text string) llm.Message {
	return agentInstructionsHook(text, nil)
}

// parsedSource is an agent-instructions source read from a message.
type parsedSource struct {
	baseline         bool
	baselineIdentity *string
	changes          []AgentInstructionChange
}

// sourceOf reads an agent-instructions source whose changes are an array.
func sourceOf(source llm.MessageSource) (parsedSource, bool) {
	if source.Kind != Name || len(source.Raw) == 0 {
		return parsedSource{}, false
	}
	var fields map[string]any
	if err := json.Unmarshal(source.Raw, &fields); err != nil {
		return parsedSource{}, false
	}
	values, ok := fields["changes"].([]any)
	if !ok {
		return parsedSource{}, false
	}
	parsed := parsedSource{changes: workspaceInstructionChanges(values)}
	parsed.baseline, _ = fields["baseline"].(bool)
	if identity, ok := fields["baselineIdentity"].(string); ok {
		parsed.baselineIdentity = &identity
	}
	return parsed, true
}

func workspaceInstructionChanges(values []any) []AgentInstructionChange {
	changes := []AgentInstructionChange{}
	for _, value := range values {
		record, ok := value.(map[string]any)
		if !ok {
			continue
		}
		action, _ := record["action"].(string)
		if action != ActionSet && action != ActionReplace && action != ActionRemove {
			continue
		}
		scope, scopeOK := record["scope"].(string)
		path, pathOK := record["path"].(string)
		if !scopeOK || !pathOK {
			continue
		}
		change := AgentInstructionChange{Action: action, Scope: scope, Path: path}
		if raw, present := record["digest"]; present {
			digest, ok := raw.(string)
			if !ok {
				continue
			}
			change.Digest = digest
		}
		changes = append(changes, change)
	}
	return changes
}

// surfaceUserMessages are the user messages on the Session surface, in
// surface order.
func surfaceUserMessages(s *session.Session) []llm.Message {
	var out []llm.Message
	for _, seq := range s.Surface().Nodes() {
		event, ok := s.EventAt(seq)
		if !ok || event.Type != session.EventUserMessage {
			continue
		}
		message, err := session.DecodeData[llm.Message](event)
		if err != nil {
			continue
		}
		out = append(out, message)
	}
	return out
}

func visibleInstructionChanges(agent coreagent.Agent, authorityMessages []llm.Message) (map[string]AgentInstructionChange, []string) {
	visible := map[string]AgentInstructionChange{}
	var order []string
	set := func(change AgentInstructionChange) {
		if _, ok := visible[change.Scope]; !ok {
			order = append(order, change.Scope)
		}
		visible[change.Scope] = change
	}
	for _, message := range surfaceUserMessages(agent.Session()) {
		if source, ok := sourceOf(message.Source); ok {
			for _, change := range source.changes {
				set(change)
			}
		}
	}
	for _, message := range authorityMessages {
		if source, ok := sourceOf(message.Source); ok {
			for _, change := range source.changes {
				set(change)
			}
		}
	}
	return visible, order
}

// BaselineInstructionState converts retained baseline files into
// comparison and metadata-cache state keyed by logical scope. Order lists
// the scopes in insertion order (DSH Map iteration order).
type BaselineInstructionState struct {
	Changes  map[string]AgentInstructionChange
	Versions map[string]InstructionVersionState
	Order    []string
}

// BaselineInstructionStateOf converts retained baseline files into
// comparison and metadata-cache state.
func BaselineInstructionStateOf(files []LoadedInstructionFile) BaselineInstructionState {
	state := BaselineInstructionState{Changes: map[string]AgentInstructionChange{}, Versions: map[string]InstructionVersionState{}}
	for _, file := range files {
		digest := InstructionContentSha1(file.Content)
		change := AgentInstructionChange{Action: ActionSet, Scope: InstructionScopeKey(file.DisplayPath), Path: file.DisplayPath, Digest: digest}
		if _, ok := state.Changes[change.Scope]; !ok {
			state.Order = append(state.Order, change.Scope)
		}
		state.Changes[change.Scope] = change
		if file.Version != "" {
			state.Versions[change.Scope] = InstructionVersionState{Path: file.DisplayPath, Version: file.Version, Digest: digest, TrimmedDigest: TrimmedInstructionDigest(file.Content)}
		}
	}
	return state
}

func versionStatesFor(s *session.Session, cache *InstructionVersionCache) map[string]InstructionVersionState {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	states, ok := cache.sessions[s]
	if !ok {
		states = map[string]InstructionVersionState{}
		cache.sessions[s] = states
	}
	return states
}

// RetainedInstructionVersionUpdates keeps only cache updates represented by
// an exact retained transition.
func RetainedInstructionVersionUpdates(updates []InstructionVersionUpdate, renderedChanges []AgentInstructionChange) []InstructionVersionUpdate {
	out := []InstructionVersionUpdate{}
	for _, update := range updates {
		for _, change := range renderedChanges {
			if update.Change == change {
				out = append(out, update)
				break
			}
		}
	}
	return out
}

// ApplyInstructionVersionUpdates applies metadata-cache transitions without
// retaining instruction prose.
func ApplyInstructionVersionUpdates(s *session.Session, updates []InstructionVersionUpdate, cache *InstructionVersionCache) {
	if len(updates) == 0 {
		return
	}
	states := versionStatesFor(s, cache)
	for _, update := range updates {
		if update.State == nil {
			delete(states, update.Change.Scope)
		} else {
			states[update.Change.Scope] = *update.State
		}
	}
	if len(states) == 0 {
		cache.Delete(s)
	}
}

func relativeScope(projectRoot, dir string) string {
	scope := RelativeDisplay(projectRoot, dir)
	if scope == "" {
		return "."
	}
	return scope
}

// ReconcileOptions are the authoritative claimed context, pending scope
// hints, touched paths, and baseline participation of one reconciliation.
type ReconcileOptions struct {
	Cwd                   string
	AuthorityMessages     []llm.Message
	ScopeMessages         []llm.Message
	TouchedPaths          []string
	IncludeBaselineScopes bool
	// ExcludedBaselineScopes is nil when absent.
	ExcludedBaselineScopes map[string]bool
	// ProjectRoot is "" to discover it.
	ProjectRoot string
	Signal      context.Context
}

// orderedSet is a JS Set of strings.
type orderedSet struct {
	has   map[string]bool
	order []string
}

func newOrderedSet() *orderedSet { return &orderedSet{has: map[string]bool{}} }

func (s *orderedSet) add(value string) {
	if !s.has[value] {
		s.has[value] = true
		s.order = append(s.order, value)
	}
}

// ReconcileInstructionContext compares visible state with provider-visible
// files and renders transitions. It returns nil when unchanged or
// unavailable.
func ReconcileInstructionContext(agent coreagent.Agent, resolved ResolvedConfig, versionCache *InstructionVersionCache, fileSystem dshfs.FileSystem, options ReconcileOptions) (*ReconciledInstructionContext, error) {
	s := agent.Session()
	effective, effectiveOrder := visibleInstructionChanges(agent, options.AuthorityMessages)
	cwd := options.Cwd
	projectRoot := options.ProjectRoot
	if projectRoot == "" {
		var err error
		if projectRoot, err = FindProjectRoot(cwd, resolved.ProjectRootMarkers, fileSystem, options.Signal); err != nil {
			return nil, err
		}
	}
	scopes := newOrderedSet()
	baselineScopes := newOrderedSet()
	addDirScopes := func(target *orderedSet, directory string) {
		for _, candidate := range resolved.InstructionFileCandidates {
			target.add(CandidateScopeKey(directory, candidate))
		}
		for _, candidate := range resolved.LocalInstructionFileCandidates {
			target.add(CandidateScopeKey(directory, candidate))
		}
	}
	addProjectScopes := func(target *orderedSet, dir string) {
		addDirScopes(target, relativeScope(projectRoot, dir))
	}
	for _, directory := range UserGlobalDirectories {
		baselineScopes.add(CandidateScopeKey(directory, UserGlobalFile))
	}
	for _, dir := range AncestorChain(projectRoot, cwd) {
		addProjectScopes(baselineScopes, dir)
	}
	if options.IncludeBaselineScopes {
		for _, scope := range baselineScopes.order {
			scopes.add(scope)
		}
	}
	for _, message := range options.ScopeMessages {
		source, ok := sourceOf(message.Source)
		if !ok {
			continue
		}
		for _, change := range source.changes {
			if !options.IncludeBaselineScopes && baselineScopes.has[change.Scope] {
				continue
			}
			scopes.add(change.Scope)
		}
	}
	for _, scope := range effectiveOrder {
		if !options.IncludeBaselineScopes && baselineScopes.has[scope] {
			continue
		}
		directory, _ := DecodeScopeKey(scope)
		if IsUserGlobalDirectory(directory) {
			scopes.add(CandidateScopeKey(directory, UserGlobalFile))
		} else {
			addDirScopes(scopes, directory)
		}
	}
	for _, touchedPath := range options.TouchedPaths {
		for _, dir := range DescendantDirsBetween(cwd, touchedPath) {
			addProjectScopes(scopes, dir)
		}
	}

	versions := versionStatesFor(s, versionCache)
	seenAbsolutePaths := map[string]bool{}
	// Per-group trimmed-content identities kept so far this pass, in
	// candidate order; a later candidate matching an earlier one is a
	// duplicate and is dropped or removed rather than rendered twice.
	keptTrimmedByGroup := map[string]map[string]bool{}
	hasKeptTrimmed := func(group, digest string) bool { return keptTrimmedByGroup[group][digest] }
	registerKeptTrimmed := func(group, digest string) bool {
		digests := keptTrimmedByGroup[group]
		if digests == nil {
			digests = map[string]bool{}
			keptTrimmedByGroup[group] = digests
		}
		if digests[digest] {
			return true
		}
		digests[digest] = true
		return false
	}
	var items []ChangeRenderItem
	var versionUpdates []InstructionVersionUpdate
	pushRemoval := func(scope, path string, state *InstructionVersionState) {
		change := AgentInstructionChange{Action: ActionRemove, Scope: scope, Path: path}
		items = append(items, ChangeRenderItem{Change: change, File: LoadedInstructionFile{AbsolutePath: "removed:" + scope, DisplayPath: path}})
		versionUpdates = append(versionUpdates, InstructionVersionUpdate{Change: change, State: state})
	}
	scopesByGroup := map[string][]string{}
	var groupOrder []string
	for _, scope := range scopes.order {
		directory, _ := DecodeScopeKey(scope)
		group := InstructionCandidateGroup(directory)
		if _, ok := scopesByGroup[group]; !ok {
			groupOrder = append(groupOrder, group)
		}
		scopesByGroup[group] = append(scopesByGroup[group], scope)
	}
	for _, group := range groupOrder {
		var probedScopes []string
		for _, scope := range scopesByGroup[group] {
			if options.ExcludedBaselineScopes != nil && baselineScopes.has[scope] && options.ExcludedBaselineScopes[scope] {
				previous, ok := effective[scope]
				if !ok || previous.Action == ActionRemove {
					delete(versions, scope)
				} else {
					pushRemoval(scope, previous.Path, nil)
				}
			} else {
				probedScopes = append(probedScopes, scope)
			}
		}
		itemStart := len(items)
		versionUpdateStart := len(versionUpdates)
		type prior struct {
			state InstructionVersionState
			ok    bool
		}
		priorVersions := make(map[string]prior, len(probedScopes))
		for _, scope := range probedScopes {
			state, ok := versions[scope]
			priorVersions[scope] = prior{state, ok}
		}
		// Metadata and content availability apply to the whole deduplicated
		// group, including hidden candidates that may become visible after a
		// sibling edit.
		rollbackGroup := func() {
			items = items[:itemStart]
			versionUpdates = versionUpdates[:versionUpdateStart]
			for scope, value := range priorVersions {
				if value.ok {
					versions[scope] = value.state
				} else {
					delete(versions, scope)
				}
			}
			// Project aliases must not publish content withheld by a failed
			// group, including candidates never reached before the failure.
			for _, scope := range probedScopes {
				seenAbsolutePaths[ScopeInstructionFile(scope, projectRoot, resolved.ResolvedDiscoveryConfig).AbsolutePath] = true
			}
			delete(keptTrimmedByGroup, group)
		}
		for _, scope := range probedScopes {
			previous, hasPrevious := effective[scope]
			probe, err := ProbeScopeInstruction(scope, projectRoot, resolved, fileSystem, options.Signal)
			if err != nil {
				return nil, err
			}
			if probe.Kind == ProbeUnavailable {
				rollbackGroup()
				break
			}
			if probe.Kind == ProbeAbsent {
				if !hasPrevious || previous.Action == ActionRemove {
					delete(versions, scope)
				} else {
					pushRemoval(scope, previous.Path, nil)
				}
				continue
			}
			probedFile := *probe.File
			if seenAbsolutePaths[probedFile.AbsolutePath] {
				continue
			}
			seenAbsolutePaths[probedFile.AbsolutePath] = true
			cached, hasCached := versions[scope]
			metadataUnchanged := hasCached && cached.Path == probedFile.DisplayPath && cached.Version == probedFile.Version
			if metadataUnchanged {
				rendered := hasPrevious && previous.Action != ActionRemove && previous.Path == cached.Path && previous.Digest == cached.Digest
				if rendered {
					// Unchanged and previously rendered: keep it, but an
					// earlier group member that now matches its trimmed
					// content makes this the duplicate to remove.
					if registerKeptTrimmed(group, cached.TrimmedDigest) {
						state := cached
						pushRemoval(scope, previous.Path, &state)
					}
					continue
				}
				// Hidden duplicates include files removed from visible state
				// after becoming duplicates. Only promotion requires another
				// content read.
				if (!hasPrevious || previous.Action == ActionRemove) && hasKeptTrimmed(group, cached.TrimmedDigest) {
					continue
				}
			}

			file, err := ReadScopeInstruction(probedFile, resolved.MaxSourceBytes, fileSystem, options.Signal)
			if err != nil {
				return nil, err
			}
			if file == nil {
				rollbackGroup()
				break
			}
			currentDigest := InstructionContentSha1(file.Content)
			trimmedDigest := TrimmedInstructionDigest(file.Content)
			nextVersion := InstructionVersionState{Path: file.DisplayPath, Version: probedFile.Version, Digest: currentDigest, TrimmedDigest: trimmedDigest}
			if registerKeptTrimmed(group, trimmedDigest) {
				// A distinct file whose trimmed content already appeared
				// earlier in this group: drop it, removing any previously
				// rendered copy, and keep its metadata.
				if hasPrevious && previous.Action != ActionRemove {
					pushRemoval(scope, previous.Path, &nextVersion)
				} else {
					versions[scope] = nextVersion
				}
				continue
			}
			if hasPrevious && previous.Action != ActionRemove && previous.Path == file.DisplayPath && previous.Digest == currentDigest {
				versions[scope] = nextVersion
				continue
			}
			action := ActionReplace
			if !hasPrevious || previous.Action == ActionRemove {
				action = ActionSet
			}
			change := AgentInstructionChange{Action: action, Scope: scope, Path: file.DisplayPath, Digest: currentDigest}
			items = append(items, ChangeRenderItem{Change: change, File: *file})
			versionUpdates = append(versionUpdates, InstructionVersionUpdate{Change: change, State: &nextVersion})
		}
	}
	if len(items) == 0 {
		return nil, nil
	}
	rendered := RenderInstructionChanges(items, resolved.MaxBytes)
	// When no transition survived rendering (tiny budgets render notice-only
	// text), emit nothing and commit nothing — the uncommitted versions make
	// the next pass retry instead of spamming notice-only contexts.
	if rendered.Text == "" || len(rendered.Changes) == 0 {
		return nil, nil
	}
	return &ReconciledInstructionContext{
		Context:        agentInstructionsHook(rendered.Text, rendered.Changes),
		VersionUpdates: RetainedInstructionVersionUpdates(versionUpdates, rendered.Changes),
	}, nil
}

// sameContextPayload compares content and source (`isDeepStrictEqual`).
func sameContextPayload(left, right llm.Message) bool {
	leftContent, _ := json.Marshal(left.Content)
	rightContent, _ := json.Marshal(right.Content)
	if !bytes.Equal(leftContent, rightContent) {
		return false
	}
	return reflect.DeepEqual(sourceValue(left.Source), sourceValue(right.Source))
}

func sourceValue(source llm.MessageSource) any {
	raw, err := json.Marshal(source)
	if err != nil {
		return nil
	}
	var value any
	_ = json.Unmarshal(raw, &value)
	return value
}
