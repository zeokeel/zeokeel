// Port of DSH packages/skill/skill/src/index.ts.
//
// Agent skill provider registry.
//
// This package owns the Service Definition role of the skill capability seam.
// Concrete providers such as `@deepseek-ai/dsh-skill-filesystem` decide where
// skills come from; this service only merges provider catalogs, resolves the
// winning skill for a name, and exposes the winning summaries and definitions
// to consumers.

package skill

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

var skillNamePattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

const (
	defaultCollectCacheEntries = 128
	maxCollectAttempts         = 2
	runtimeProvider            = "runtime"
	runtimeRank                = 250
)

// BUNDLED_SKILL_RANK is the standard precedence rank for packaged skill
// providers and local bundled roots.
const BUNDLED_SKILL_RANK = 600

// ServiceName is the DSH Context property (`ctx.skills`).
const ServiceName = "skills"

// Key resolves `ctx.skills`.
var Key = cordis.NewServiceKey[*SkillRegistry](ServiceName)

// EventChange is the DSH `skills/change` event: a skill provider, runtime
// contribution, or provider-backed catalog may have changed. This is an
// unfiltered invalidation notification; consumers refetch the catalog for
// their own lookup options. Listener failures are contained and cannot veto
// the registry mutation.
const EventChange = "skills/change"

// IsSkillName reports whether a string is a valid kebab-case skill name.
func IsSkillName(name string) bool { return skillNamePattern.MatchString(name) }

// SkillSource is the origin bucket for a skill contribution: 'project-dsh',
// 'project-agents', 'runtime', 'user-dsh', 'user-agents', 'custom',
// 'bundled', or any provider string. The value is prompt-visible metadata,
// not precedence by itself.
type SkillSource = string

// SkillResourceBase is the optional provider-specific base used by loaded
// skill bodies to resolve relative resources: kind `directory` (Path), `url`
// (URL) or `opaque` (Description).
type SkillResourceBase struct {
	Kind        string `json:"kind"`
	Path        string `json:"path,omitempty"`
	URL         string `json:"url,omitempty"`
	Description string `json:"description,omitempty"`
}

// SkillInvocationPolicy holds the invocation controls shared by skill
// discovery consumers.
type SkillInvocationPolicy struct {
	// ModelInvocable says whether model-facing catalogs and loaders include this skill.
	ModelInvocable bool `json:"modelInvocable"`
	// UserInvocable says whether human-facing command catalogs and loaders include this skill.
	UserInvocable bool `json:"userInvocable"`
}

// SkillSummary is the invocation-neutral skill metadata returned by List.
type SkillSummary struct {
	// Path is the absolute instruction file path when supplied by the provider; empty for virtual skills.
	Path string `json:"path,omitempty"`
	// Name is the kebab-case identifier used to address the skill.
	Name string `json:"name"`
	// Description is the short routing description shown by discovery consumers.
	Description string `json:"description"`
	// WhenToUse is optional extra routing guidance.
	WhenToUse string `json:"whenToUse,omitempty"`
	// Invocation holds the resolved model and user invocation controls.
	Invocation SkillInvocationPolicy `json:"invocation"`
	// Source is the discovery source that produced this winning skill.
	Source SkillSource `json:"source"`
	// Provider is the provider that owns this skill body.
	Provider string `json:"provider"`
	// ResourceBase is the provider-specific base for relative resources.
	ResourceBase *SkillResourceBase `json:"resourceBase,omitempty"`
}

// SkillCandidate is a provider catalog entry used by the registry to merge
// and later load skills.
type SkillCandidate struct {
	SkillSummary
	// Rank: lower ranks win duplicate skill names before provider
	// registration order is considered.
	Rank float64 `json:"rank"`
	// Locator is an opaque provider-owned handle passed back to provider Get.
	Locator any `json:"-"`
	// Metadata is the parsed optional metadata object from provider-specific skill frontmatter.
	Metadata map[string]any `json:"metadata,omitempty"`
}

// SkillDefinition is a complete parsed skill definition, including the body
// loaded by Get.
type SkillDefinition struct {
	SkillSummary
	// Content is the Markdown instruction body after any provider-specific metadata removal.
	Content string `json:"content"`
	// Metadata is the parsed optional metadata object from frontmatter.
	Metadata map[string]any `json:"metadata,omitempty"`
}

// SkillRegistration is a runtime skill contribution accepted by Register.
type SkillRegistration struct {
	Path         string
	Name         string
	Description  string
	WhenToUse    string
	Source       SkillSource
	ResourceBase *SkillResourceBase
	Content      string
	Metadata     map[string]any
	// Invocation: nil permits both model and user surfaces.
	Invocation *SkillInvocationPolicy
	// Provider: empty uses the registry-owned runtime provider.
	Provider string
}

// SkillLookupOptions is the caller context used for cwd-sensitive and
// abortable provider work.
type SkillLookupOptions struct {
	// Cwd is the workspace selector for the current lookup ("" = undefined).
	Cwd string
	// Signal aborts discovery or loading work for the current caller (DSH
	// AbortSignal); nil never aborts.
	Signal context.Context
}

// SkillViewOptions are registry read options: provider lookup context plus
// the viewing scope. The registry consumes Scope to select layers; providers
// receive the embedded SkillLookupOptions.
type SkillViewOptions struct {
	SkillLookupOptions
	// Scope is the viewing scope (the calling agent); nil reads the global layer alone.
	Scope scope.ScopeKey
}

// IsModelInvocable reports whether a skill may be advertised to and loaded by a model.
func IsModelInvocable(invocation SkillInvocationPolicy) bool { return invocation.ModelInvocable }

// IsUserInvocable reports whether a skill may be advertised to and loaded by a human-facing command.
func IsUserInvocable(invocation SkillInvocationPolicy) bool { return invocation.UserInvocable }

// SkillInvocationSource is the durable source for the context message a
// user-explicit skill invocation injects (DSH MessageSourceMap
// 'skill-invocation'): the user's own words ride a plain user message, and
// the rendered skill body follows as injected `instructions`-form context
// carrying this source.
type SkillInvocationSource struct {
	// Kind is always "skill-invocation".
	Kind string `json:"kind"`
	// Name is the invoked skill name, validated user-invocable at the injecting boundary.
	Name string `json:"name"`
	// Form is always "instructions".
	Form string `json:"form"`
}

// RenderSkillContent renders one loaded skill for the model. The output is
// shared verbatim by the `skill` tool result and the user-explicit invocation
// injection, so the model sees one canonical `<skill_content>` shape on both
// paths. The name rides an escaped attribute; the body is embedded verbatim.
func RenderSkillContent(name, provider string, resourceBase *SkillResourceBase, content string) string {
	lines := []string{
		fmt.Sprintf(`<skill_content name="%s">`, escapeAttr(name)),
		"<skill_resources>",
	}
	lines = append(lines, renderResourceHint(provider, resourceBase)...)
	lines = append(lines,
		"</skill_resources>",
		"",
		"<skill_instructions>",
		content,
		"</skill_instructions>",
		"</skill_content>",
	)
	return strings.Join(lines, "\n")
}

func renderResourceHint(provider string, base *SkillResourceBase) []string {
	if base == nil {
		return []string{
			fmt.Sprintf(`Resources for this skill are managed by provider "%s".`, EscapeText(provider)),
			"Load referenced resources only as needed.",
		}
	}
	switch base.Kind {
	case "directory":
		return []string{
			"Base directory for this skill: " + EscapeText(base.Path),
			"Resolve relative paths mentioned by this skill against the base directory before using them. Load referenced resources only as needed.",
		}
	case "url":
		return []string{
			"Base URL for this skill: " + EscapeText(base.URL),
			"Resolve relative URLs mentioned by this skill against the base URL before using them. Load referenced resources only as needed.",
		}
	case "opaque":
		return []string{
			"Resources for this skill: " + EscapeText(base.Description),
			"Load referenced resources only as needed.",
		}
	default:
		// DSH assertNever: SkillResourceBase is a closed union.
		panic(fmt.Sprintf("Unexpected SkillResourceBase.kind: %q", base.Kind))
	}
}

func escapeAttr(value string) string {
	return strings.NewReplacer("&", "&amp;", `"`, "&quot;", "<", "&lt;").Replace(value)
}

// EscapeText escapes model-facing prose embedded inside skill markup so
// provider-supplied text cannot open or close framing tags.
func EscapeText(value string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(value)
}

// SkillCatalogSnapshot is one catalog observation plus whether discovery
// completed within a stable catalog revision.
type SkillCatalogSnapshot struct {
	// Skills are the sorted invocation-neutral summaries collected in this observation.
	Skills []SkillSummary `json:"skills"`
	// Complete says whether every registered provider completed without a concurrent catalog revision.
	Complete bool `json:"complete"`
}

// SkillProviderObservation is provider candidates plus whether the current
// discovery is authoritative. DSH's complete-array shorthand is
// CompleteObservation.
type SkillProviderObservation struct {
	// Candidates available from the current provider discovery.
	Candidates []SkillCandidate
	// Complete says whether discovery completed and these candidates may be cached.
	Complete bool
}

// CompleteObservation is DSH's array shorthand: a complete observation.
func CompleteObservation(candidates ...SkillCandidate) SkillProviderObservation {
	return SkillProviderObservation{Candidates: candidates, Complete: true}
}

// SkillProvider is one source of skills, such as local directories or a
// remote registry.
type SkillProvider interface {
	// Name is the unique provider name in the `ctx.skills` registry.
	Name() string
	// List lists available skill candidates for the current lookup context.
	// Provider plugins register synchronously during Activate; remote
	// initialization, authentication, and discovery happen inside this method.
	// Implementations should settle promptly when options.Signal is done.
	List(options SkillLookupOptions) (SkillProviderObservation, error)
	// Get loads a complete skill body for a previously listed candidate; nil
	// when it is no longer loadable.
	Get(candidate SkillCandidate, options SkillLookupOptions) (*SkillDefinition, error)
}

// SkillProviderControl is the registration-scoped lifecycle and invalidation
// capability borrowed by one provider.
type SkillProviderControl struct {
	// Signal is done if registration fails or when the exact provider
	// registration is disposed.
	Signal context.Context
	// Invalidate invalidates completed catalogs and notifies consumers only
	// while the exact registration remains active.
	Invalidate func()
}

// Config is the skill registry configuration.
type Config struct {
	// CollectCacheMaxEntries is the maximum number of completed cwd/provider catalogs kept in memory.
	// nil uses the default (128).
	CollectCacheMaxEntries *float64 `json:"collectCacheMaxEntries,omitempty"`
}

// ConfigSchema is DSH's SkillRegistry.Config.
var ConfigSchema = schemastery.Object(
	schemastery.Field("collectCacheMaxEntries", schemastery.Number().Default(defaultCollectCacheEntries)),
)

type indexedCandidate struct {
	candidate SkillCandidate
	// registered is nil for runtime skills (the registry-owned runtime provider).
	registered    *registeredProvider
	providerOrder int
	localOrder    int
	// layer is the owning layer, so a stale-definition invalidation can
	// verify the exact registration is still live.
	layer *skillLayer
}

// registeredProvider is one provider registration retained by its layer.
type registeredProvider struct {
	provider SkillProvider
	// order is the service-wide monotonic registration order, the
	// within-layer rank tiebreak.
	order int
}

type collectResult struct {
	entries   []*indexedCandidate // insertion order of the merged map
	byName    map[string]*indexedCandidate
	cacheable bool
}

// skillLayer is one scope's complete skill-registry contribution.
type skillLayer struct {
	// providers registered through contexts carrying this scope, insertion-ordered.
	providers *scope.NamedEntries[*registeredProvider]
	mu        sync.Mutex
	// runtime skills registered through contexts carrying this scope.
	runtime map[string]*SkillDefinition
}

func newSkillLayer(key scope.ScopeKey) (*skillLayer, error) {
	return &skillLayer{
		providers: scope.NewNamedEntries[*registeredProvider](func(name string) error {
			if key == nil {
				return fmt.Errorf(`a skill provider named "%s" is already registered`, name)
			}
			return fmt.Errorf(`a skill provider named "%s" is already registered in this scope`, name)
		}),
		runtime: map[string]*SkillDefinition{},
	}, nil
}

// IsEmpty reports whether every contribution table in this aggregate layer is empty.
func (l *skillLayer) IsEmpty() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.providers.IsEmpty() && len(l.runtime) == 0
}

func (l *skillLayer) liveProvider(name string) *registeredProvider {
	registered, ok := l.providers.Get(name)
	if !ok {
		return nil
	}
	return registered
}

// SkillRegistry is the layered registry of skill providers, the
// host+per-scope shape the tools registry established. A registration files
// into the layer of its calling context's scope (scope.ScopeOf): host rows
// and repository plugins land in the global layer, while a plugin mounted by
// an agent preset's standing composition lands in that preset's layer. A read
// merges the global layer with the viewing scope's chain — the nearest
// layer's entry wins a duplicate name outright, and the rank order decides
// duplicates only within one layer. It exposes sorted invocation-neutral
// summaries and loads full skill bodies on demand.
type SkillRegistry struct {
	ctx                    cordis.Context
	collectCacheMaxEntries int
	layers                 *scope.ScopedLayers[*skillLayer]

	mu                sync.Mutex
	collectCache      map[string]*collectResult
	collectCacheOrder []string
	revision          int
	nextProviderOrder int
	// scopeIds are stable identities for cache keys; scope keys are opaque
	// identity-compared values.
	scopeIds    map[scope.ScopeKey]int
	nextScopeID int
}

// NewSkillRegistry builds the registry owned by ctx (DSH constructor).
func NewSkillRegistry(ctx cordis.Context, config Config) (*SkillRegistry, error) {
	maxEntries := float64(defaultCollectCacheEntries)
	if config.CollectCacheMaxEntries != nil {
		maxEntries = *config.CollectCacheMaxEntries
	}
	if err := assertPositiveInteger("collectCacheMaxEntries", maxEntries, 1); err != nil {
		return nil, err
	}
	r := &SkillRegistry{
		ctx:                    ctx,
		collectCacheMaxEntries: int(maxEntries),
		collectCache:           map[string]*collectResult{},
		scopeIds:               map[scope.ScopeKey]int{},
		nextScopeID:            1,
	}
	layers, err := scope.NewScopedLayers(newSkillLayer, func() error {
		r.invalidateCache()
		return nil
	})
	if err != nil {
		return nil, err
	}
	r.layers = layers
	return r, nil
}

// RegisterProvider registers a borrowed same-process provider synchronously
// during plugin activation, into the calling context's layer: a scoped
// context (an agent preset's standing mount) registers for that scope alone,
// an unscoped context registers globally. Duplicate names within one layer
// and reserved names fail; remote initialization belongs in List. Fiber
// disposal unregisters the provider and invalidates catalog caches. The
// returned disposer is the exact Cordis effect disposer.
func (r *SkillRegistry) RegisterProvider(ctx cordis.Context, create func(control SkillProviderControl) (SkillProvider, error)) (*cordis.Disposer, error) {
	lifecycle, abort := context.WithCancelCause(context.Background())
	var (
		registrationMu sync.Mutex
		registration   *struct {
			layer *skillLayer
			name  string
		}
		registered *registeredProvider
	)
	control := SkillProviderControl{
		Signal: lifecycle,
		Invalidate: func() {
			registrationMu.Lock()
			active := registration
			registrationMu.Unlock()
			if active != nil && registered != nil && active.layer.liveProvider(active.name) == registered {
				r.invalidateCache()
			}
		},
	}
	provider, err := create(control)
	if err != nil {
		abort(err)
		return nil, err
	}
	name := provider.Name()
	if name == runtimeProvider {
		err := fmt.Errorf(`"%s" is reserved for runtime skill registrations`, runtimeProvider)
		abort(err)
		return nil, err
	}
	r.mu.Lock()
	order := r.nextProviderOrder
	r.nextProviderOrder++
	r.mu.Unlock()
	registered = &registeredProvider{provider: provider, order: order}
	disposer, err := r.layers.Effect(ctx, func(layer *skillLayer) (func(), error) {
		undo, err := layer.providers.Insert(name, registered)
		if err != nil {
			return nil, err
		}
		registrationMu.Lock()
		registration = &struct {
			layer *skillLayer
			name  string
		}{layer, name}
		registrationMu.Unlock()
		return func() {
			registrationMu.Lock()
			registration = nil
			registrationMu.Unlock()
			undo()
			abort(fmt.Errorf(`skill provider "%s" disposed`, name))
		}, nil
	}, scope.EffectOptions{Label: "skills.registerProvider()"})
	if err != nil {
		abort(err)
		return nil, err
	}
	return disposer, nil
}

// Register registers a borrowed readonly runtime skill into the calling
// context's layer. Project entries outrank runtime entries, which outrank
// user entries, within one layer. Same-name runtime entries in one layer are
// first-wins; a duplicate logs a warning and receives a no-op disposer so it
// cannot remove the winner.
func (r *SkillRegistry) Register(ctx cordis.Context, skill SkillRegistration) (*cordis.Disposer, error) {
	if err := validateRuntimeSkill(skill); err != nil {
		return nil, err
	}
	key := scope.ScopeOf(ctx)
	var existing *skillLayer
	if key == nil {
		existing = r.layers.Global
	} else if layer, ok := r.layers.Peek(key); ok {
		existing = layer
	}
	if existing != nil {
		existing.mu.Lock()
		_, duplicate := existing.runtime[skill.Name]
		existing.mu.Unlock()
		if duplicate {
			ctx.Logger().Warn(fmt.Sprintf(`runtime skill "%s" ignored because it is already registered`, skill.Name), nil)
			return cordis.NewDisposer(nil), nil
		}
	}
	definition := &SkillDefinition{
		SkillSummary: SkillSummary{
			Path:         skill.Path,
			Name:         skill.Name,
			Description:  skill.Description,
			WhenToUse:    skill.WhenToUse,
			Invocation:   SkillInvocationPolicy{ModelInvocable: true, UserInvocable: true},
			Source:       skill.Source,
			Provider:     runtimeProvider,
			ResourceBase: skill.ResourceBase,
		},
		Content:  skill.Content,
		Metadata: skill.Metadata,
	}
	if skill.Invocation != nil {
		definition.Invocation = *skill.Invocation
	}
	if skill.Provider != "" {
		definition.Provider = skill.Provider
	}
	return r.layers.Effect(ctx, func(layer *skillLayer) (func(), error) {
		layer.mu.Lock()
		layer.runtime[definition.Name] = definition
		layer.mu.Unlock()
		return func() {
			layer.mu.Lock()
			delete(layer.runtime, definition.Name)
			layer.mu.Unlock()
		}, nil
	}, scope.EffectOptions{Label: "skills.register()"})
}

// List lists invocation-neutral skill summaries for a workspace. Consumers
// apply model or user invocation policy at their operational boundary.
func (r *SkillRegistry) List(options SkillViewOptions) ([]SkillSummary, error) {
	snapshot, err := r.Snapshot(options)
	if err != nil {
		return nil, err
	}
	return snapshot.Skills, nil
}

// Snapshot observes the current invocation-neutral catalog and whether
// discovery completed within a stable revision. Incomplete observations are
// never cached, allowing consumers to retain last-good state and retry on
// their next request boundary.
func (r *SkillRegistry) Snapshot(options SkillViewOptions) (SkillCatalogSnapshot, error) {
	collected, err := r.collect(options)
	if err != nil {
		return SkillCatalogSnapshot{}, err
	}
	skills := make([]SkillSummary, 0, len(collected.entries))
	for _, entry := range collected.entries {
		skills = append(skills, toSummary(entry.candidate.SkillSummary))
	}
	slices.SortStableFunc(skills, func(a, b SkillSummary) int { return strings.Compare(a.Name, b.Name) })
	return SkillCatalogSnapshot{Skills: skills, Complete: collected.cacheable}, nil
}

// Get loads and validates the winning candidate, passing its opaque discovery
// locator back to the provider. Cancellation is rechecked after selection,
// including cache hits, and raced against loading so an uncooperative
// provider cannot hang the caller. Returns nil when there is no such skill.
func (r *SkillRegistry) Get(name string, options SkillViewOptions) (*SkillDefinition, error) {
	if !IsSkillName(name) {
		return nil, nil
	}
	collected, err := r.collect(options)
	if err != nil {
		return nil, err
	}
	if err := throwIfAborted(options.Signal); err != nil {
		return nil, err
	}
	match := collected.byName[name]
	if match == nil {
		return nil, nil
	}
	var definition *SkillDefinition
	if match.registered == nil {
		// RUNTIME_SKILL_PROVIDER.get: the locator is the runtime definition.
		definition, _ = match.candidate.Locator.(*SkillDefinition)
	} else {
		definition, err = waitWithAbort(options.Signal, func() (*SkillDefinition, error) {
			return match.registered.provider.Get(match.candidate, options.SkillLookupOptions)
		})
		if err != nil {
			return nil, err
		}
	}
	if definition == nil {
		return nil, nil
	}
	if err := validateDefinition(definition); err != nil {
		return nil, err
	}
	if definition.Name != match.candidate.Name {
		r.invalidateEntry(match)
		return nil, nil
	}
	return definition, nil
}

func (r *SkillRegistry) collect(options SkillViewOptions) (*collectResult, error) {
	if err := throwIfAborted(options.Signal); err != nil {
		return nil, err
	}
	attempt := 1
	for {
		r.mu.Lock()
		revision := r.revision
		// The chain is part of the key rather than assumed stable: a
		// blank-session recompose re-parents an existing scope without
		// touching this registry, and only a chain-bearing key makes the next
		// read see the new preset.
		key := r.collectCacheKeyLocked(options.Cwd, scope.ScopeChainOf(options.Scope), revision)
		cached := r.collectCache[key]
		r.mu.Unlock()
		if cached != nil {
			return &collectResult{entries: cached.entries, byName: cached.byName, cacheable: true}, nil
		}

		result, err := r.collectFresh(options)
		if err != nil {
			return nil, err
		}
		if err := throwIfAborted(options.Signal); err != nil {
			return nil, err
		}
		r.mu.Lock()
		if revision != r.revision {
			r.mu.Unlock()
			if attempt < maxCollectAttempts {
				attempt++
				continue
			}
			result.cacheable = false
			return result, nil
		}
		if result.cacheable {
			if _, exists := r.collectCache[key]; !exists {
				r.collectCacheOrder = append(r.collectCacheOrder, key)
			}
			r.collectCache[key] = result
			if len(r.collectCache) > r.collectCacheMaxEntries {
				oldest := r.collectCacheOrder[0]
				r.collectCacheOrder = r.collectCacheOrder[1:]
				delete(r.collectCache, oldest)
			}
		}
		r.mu.Unlock()
		return result, nil
	}
}

func (r *SkillRegistry) collectFresh(options SkillViewOptions) (*collectResult, error) {
	// Global first, then existing chain overlays farthest ancestor first and
	// the exact scope last, so the nearest layer's same-name entry replaces
	// the farther ones — the tools registry's shadowing rule. Rank decides
	// duplicates only within one layer.
	layers := append([]*skillLayer{r.layers.Global}, r.layers.ChainLayers(options.Scope)...)
	merged := &collectResult{byName: map[string]*indexedCandidate{}, cacheable: true}
	for _, layer := range layers {
		entries, cacheable, err := r.collectLayer(layer, options.SkillLookupOptions)
		if err != nil {
			return nil, err
		}
		if !cacheable {
			merged.cacheable = false
		}
		for _, entry := range entries {
			if previous, ok := merged.byName[entry.candidate.Name]; ok {
				// JS Map.set keeps the first insertion position.
				merged.entries[slices.Index(merged.entries, previous)] = entry
			} else {
				merged.entries = append(merged.entries, entry)
			}
			merged.byName[entry.candidate.Name] = entry
		}
	}
	return merged, nil
}

func (r *SkillRegistry) collectLayer(layer *skillLayer, options SkillLookupOptions) ([]*indexedCandidate, bool, error) {
	entries, cacheable, err := r.listLayerCandidates(layer, options)
	if err != nil {
		return nil, false, err
	}
	slices.SortStableFunc(entries, compareIndexedCandidates)
	seen := map[string]bool{}
	result := []*indexedCandidate{}
	for _, entry := range entries {
		skill := entry.candidate
		if seen[skill.Name] {
			r.ctx.Logger().Warn(fmt.Sprintf(`skill "%s" from %s ignored because a higher-priority skill already exists`, skill.Name, skill.Source), nil)
			continue
		}
		seen[skill.Name] = true
		result = append(result, entry)
	}
	return result, cacheable, nil
}

func (r *SkillRegistry) listLayerCandidates(layer *skillLayer, options SkillLookupOptions) ([]*indexedCandidate, bool, error) {
	if err := throwIfAborted(options.Signal); err != nil {
		return nil, false, err
	}
	candidates := []*indexedCandidate{}
	cacheable := true
	layer.mu.Lock()
	runtime := make([]*SkillDefinition, 0, len(layer.runtime))
	for _, skill := range layer.runtime {
		runtime = append(runtime, skill)
	}
	layer.mu.Unlock()
	slices.SortFunc(runtime, func(a, b *SkillDefinition) int { return strings.Compare(a.Name, b.Name) })
	for runtimeOrder, skill := range runtime {
		candidates = append(candidates, &indexedCandidate{
			candidate:     runtimeCandidate(skill),
			providerOrder: -1,
			localOrder:    runtimeOrder,
			layer:         layer,
		})
	}
	var providers []*registeredProvider
	for registered := range layer.providers.Values() {
		providers = append(providers, registered)
	}
	for _, registered := range providers {
		observation, err := waitWithAbort(options.Signal, func() (SkillProviderObservation, error) {
			return registered.provider.List(options)
		})
		if err != nil {
			if options.Signal != nil && options.Signal.Err() != nil {
				return nil, false, context.Cause(options.Signal)
			}
			cacheable = false
			r.ctx.Logger().Warn(fmt.Sprintf(`skill provider "%s" skipped: %s`, registered.provider.Name(), errorMessage(err)), nil)
			continue
		}
		if !observation.Complete {
			cacheable = false
		}
		for localOrder, candidate := range observation.Candidates {
			if err := validateCandidate(candidate, registered.provider.Name()); err != nil {
				return nil, false, err
			}
			candidates = append(candidates, &indexedCandidate{
				candidate:     candidate,
				registered:    registered,
				providerOrder: registered.order,
				localOrder:    localOrder,
				layer:         layer,
			})
		}
	}
	return candidates, cacheable, nil
}

func (r *SkillRegistry) invalidateCache() {
	r.mu.Lock()
	r.revision++
	r.collectCache = map[string]*collectResult{}
	r.collectCacheOrder = nil
	r.mu.Unlock()
	r.notifyChange()
}

// invalidateEntry invalidates after a stale definition load, only while the
// exact registration that produced the entry is still live.
func (r *SkillRegistry) invalidateEntry(entry *indexedCandidate) {
	if entry.registered != nil && entry.layer.liveProvider(entry.registered.provider.Name()) == entry.registered {
		r.invalidateCache()
	}
}

func (r *SkillRegistry) collectCacheKeyLocked(cwd string, chain []scope.ScopeKey, revision int) string {
	scopes := make([]int, 0, len(chain))
	for _, key := range chain {
		id, ok := r.scopeIds[key]
		if !ok {
			id = r.nextScopeID
			r.nextScopeID++
			r.scopeIds[key] = id
		}
		scopes = append(scopes, id)
	}
	encoded, _ := json.Marshal(struct {
		Cwd      string `json:"cwd,omitempty"`
		Scopes   []int  `json:"scopes"`
		Revision int    `json:"revision"`
	}{cwd, scopes, revision})
	return string(encoded)
}

// notifyChange notifies catalog observers without making their refresh work
// load-bearing (the kernel contains and logs listener panics).
func (r *SkillRegistry) notifyChange() {
	r.ctx.Emit(EventChange)
}

func runtimeCandidate(skill *SkillDefinition) SkillCandidate {
	return SkillCandidate{
		SkillSummary: SkillSummary{
			Name:         skill.Name,
			Description:  skill.Description,
			WhenToUse:    skill.WhenToUse,
			Invocation:   skill.Invocation,
			Source:       skill.Source,
			Provider:     skill.Provider,
			ResourceBase: skill.ResourceBase,
			Path:         skill.Path,
		},
		Rank:     runtimeRank,
		Locator:  skill,
		Metadata: skill.Metadata,
	}
}

func invalid(format string, args ...any) error {
	return NewSkillError(fmt.Sprintf(format, args...), SKILL_INVALID_DEFINITION, nil)
}

func validateCandidate(candidate SkillCandidate, providerName string) error {
	if !skillNamePattern.MatchString(candidate.Name) {
		return invalid(`skill provider "%s" returned invalid skill name "%s"`, providerName, candidate.Name)
	}
	if candidate.Description == "" {
		return invalid(`skill provider "%s" returned skill "%s" without a description`, providerName, candidate.Name)
	}
	if math.IsNaN(candidate.Rank) || math.IsInf(candidate.Rank, 0) {
		return invalid(`skill provider "%s" returned skill "%s" with an invalid rank`, providerName, candidate.Name)
	}
	if candidate.Provider != providerName {
		return invalid(`skill provider "%s" returned skill "%s" for provider "%s"`, providerName, candidate.Name, candidate.Provider)
	}
	return nil
}

func validateRuntimeSkill(skill SkillRegistration) error {
	if !skillNamePattern.MatchString(skill.Name) {
		return invalid(`invalid skill name "%s"`, skill.Name)
	}
	if skill.Description == "" {
		return invalid(`skill "%s" requires a description`, skill.Name)
	}
	return nil
}

// validateDefinition validates a definition loaded from a provider-controlled
// parser or remote source.
func validateDefinition(skill *SkillDefinition) error {
	if !skillNamePattern.MatchString(skill.Name) {
		return invalid(`loaded skill has invalid name "%s"`, skill.Name)
	}
	if skill.Description == "" {
		return invalid(`loaded skill "%s" requires a description`, skill.Name)
	}
	return nil
}

func toSummary(skill SkillSummary) SkillSummary {
	return SkillSummary{
		Name:         skill.Name,
		Path:         skill.Path,
		Description:  skill.Description,
		WhenToUse:    skill.WhenToUse,
		Invocation:   skill.Invocation,
		Source:       skill.Source,
		Provider:     skill.Provider,
		ResourceBase: skill.ResourceBase,
	}
}

func compareIndexedCandidates(left, right *indexedCandidate) int {
	if left.candidate.Rank != right.candidate.Rank {
		if left.candidate.Rank < right.candidate.Rank {
			return -1
		}
		return 1
	}
	if left.providerOrder != right.providerOrder {
		return left.providerOrder - right.providerOrder
	}
	return left.localOrder - right.localOrder
}

func assertPositiveInteger(name string, value float64, minimum float64) error {
	if value != math.Trunc(value) || math.IsInf(value, 0) || math.IsNaN(value) || value < minimum {
		return fmt.Errorf("skill: %s must be an integer greater than or equal to %v", name, minimum)
	}
	return nil
}

// waitWithAbort races fn against signal: an aborted signal settles the wait
// with its cause while fn keeps running on its own goroutine.
func waitWithAbort[T any](signal context.Context, fn func() (T, error)) (T, error) {
	if signal == nil {
		return fn()
	}
	var zero T
	if err := throwIfAborted(signal); err != nil {
		return zero, err
	}
	type outcome struct {
		value T
		err   error
	}
	done := make(chan outcome, 1)
	go func() {
		value, err := fn()
		done <- outcome{value, err}
	}()
	select {
	case result := <-done:
		return result.value, result.err
	case <-signal.Done():
		return zero, context.Cause(signal)
	}
}

// throwIfAborted returns the abort cause for an already-aborted lookup.
func throwIfAborted(signal context.Context) error {
	if signal != nil && signal.Err() != nil {
		return context.Cause(signal)
	}
	return nil
}

// errorMessage renders a provider failure the way JS String(error) does
// (`<name>: <message>`).
func errorMessage(err error) string {
	name := "Error"
	var named interface{ ErrorName() string }
	if errors.As(err, &named) && named.ErrorName() != "" {
		name = named.ErrorName()
	}
	return name + ": " + err.Error()
}

// Plugin is the `@deepseek-ai/dsh-skill` Loader row: it provides `ctx.skills`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return "skill" }

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin.
func (Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	registry, err := NewSkillRegistry(ctx, config)
	if err != nil {
		return err
	}
	_, err = ctx.Provide(Key, registry)
	return err
}
