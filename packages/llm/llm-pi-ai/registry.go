// Port of DSH packages/llm/llm-pi-ai/src/registry.ts: the `piAiProviders`
// service through which provider rows add routes to the adapter.

package llmpiai

import (
	"errors"
	"sort"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/third_party/loader"
)

// ProvidersServiceName is the Cordis service name of the registry.
const ProvidersServiceName = "piAiProviders"

// ProvidersKey is the `piAiProviders` service key.
var ProvidersKey = cordis.NewServiceKey[*PiAiProviderRegistry](ProvidersServiceName)

// rowRoute is PiAiRowRoute; row "" = mounted outside a Loader entry.
type rowRoute struct {
	profile *resolvedProfile
	row     string
}

// orderedRoutes is an insertion-ordered ReadonlyMap<string, PiAiRowRoute>.
type orderedRoutes struct {
	keys   []string
	routes map[string]*rowRoute
}

func newOrderedRoutes() *orderedRoutes { return &orderedRoutes{routes: map[string]*rowRoute{}} }

func (o *orderedRoutes) set(provider string, route *rowRoute) {
	if _, ok := o.routes[provider]; ok {
		o.delete(provider)
	}
	o.keys = append(o.keys, provider)
	o.routes[provider] = route
}

func (o *orderedRoutes) delete(provider string) {
	delete(o.routes, provider)
	o.keys = removeString(o.keys, provider)
}

// rowRoutes is PiAiRowRoutes.
type rowRoutes struct{ before, after *orderedRoutes }

func emptyRowRoutes() rowRoutes { return rowRoutes{newOrderedRoutes(), newOrderedRoutes()} }

func sameRoutes(left, right *orderedRoutes) bool {
	if len(left.keys) != len(right.keys) {
		return false
	}
	for i, key := range left.keys {
		if right.keys[i] != key || right.routes[key] != left.routes[key] {
			return false
		}
	}
	return true
}

// routesInEffect is registry.ts routesInEffect.
func routesInEffect(ownOrder []string, own map[string]*resolvedProfile, rows rowRoutes) *profileSet {
	set := &profileSet{byRoute: map[string]*resolvedProfile{}, rows: map[string]string{}}
	lay := func(provider string, profile *resolvedProfile, row string) {
		if _, ok := set.byRoute[provider]; !ok {
			set.order = append(set.order, provider)
		}
		set.byRoute[provider] = profile
		if row == "" {
			delete(set.rows, provider)
		} else {
			set.rows[provider] = row
		}
	}
	for _, provider := range rows.before.keys {
		route := rows.before.routes[provider]
		lay(provider, route.profile, route.row)
	}
	for _, provider := range ownOrder {
		lay(provider, own[provider], "")
	}
	for _, provider := range rows.after.keys {
		route := rows.after.routes[provider]
		lay(provider, route.profile, route.row)
	}
	return set
}

// position is registry.ts position: the entry path of indices from the root.
func position(entry *loader.Entry) []int {
	var path []int
	for entry != nil {
		parent := entry.Parent()
		if parent == nil {
			break
		}
		id := entry.Options().ID()
		index := -1
		for i, raw := range parent.Data() {
			var optionID string
			switch options := raw.(type) {
			case map[string]any:
				optionID, _ = options["id"].(string)
			case loader.EntryOptions:
				optionID = options.ID()
			}
			if optionID == id {
				index = i
				break
			}
		}
		path = append([]int{index}, path...)
		entry = parent.Owner()
	}
	return path
}

func comparePositions(left, right []int) int {
	for i := 0; i < len(left) && i < len(right); i++ {
		if left[i] != right[i] {
			return left[i] - right[i]
		}
	}
	return len(left) - len(right)
}

func resolveRow(provider string, profile map[string]any) (*resolvedProfile, error) {
	resolved, _, err := resolveProfiles(map[string]any{provider: cloneValue(profile)}, false)
	if err != nil {
		return nil, err
	}
	return resolved[provider], nil
}

type registration struct {
	provider string
	route    *rowRoute
	entry    *loader.Entry
	sequence int
}

// PiAiProviderRegistry is the `piAiProviders` service.
type PiAiProviderRegistry struct {
	owner         cordis.Context
	ownerEntry    *loader.Entry
	publish       func(rowRoutes) error
	mu            sync.Mutex
	registrations []*registration
	sequence      int
	published     rowRoutes
}

func newPiAiProviderRegistry(owner cordis.Context, ownerEntry *loader.Entry, publish func(rowRoutes) error) (*PiAiProviderRegistry, error) {
	r := &PiAiProviderRegistry{owner: owner, ownerEntry: ownerEntry, publish: publish, published: emptyRowRoutes()}
	if _, err := owner.On("app-boot/config-reload", func([]cordis.Value) cordis.EventResult {
		r.mu.Lock()
		err := r.commit()
		r.mu.Unlock()
		if err != nil {
			owner.Logger().Error("llm-pi-ai: the provider rows in effect after a configuration reload could not be applied", nil)
			owner.Logger().Error(err.Error(), nil)
		}
		return cordis.Continue()
	}); err != nil {
		return nil, err
	}
	if _, err := owner.Provide(ProvidersKey, r); err != nil {
		return nil, err
	}
	return r, nil
}

// PiAiProviderRegistration is one row's registered route.
type PiAiProviderRegistration struct {
	registry *PiAiProviderRegistry
	disposer *cordis.Disposer
	current  *registration
	provider string
}

// Dispose withdraws the registration.
func (h *PiAiProviderRegistration) Dispose() {
	if h.disposer != nil {
		h.disposer.Dispose()
	}
}

// Replace replaces the registered profile, keeping its route and place. A
// profile that cannot be applied returns an error and leaves the previous
// profile registered.
func (h *PiAiProviderRegistration) Replace(profile map[string]any) error {
	r := h.registry
	r.mu.Lock()
	defer r.mu.Unlock()
	current := h.current
	if current == nil {
		return errors.New("llm-pi-ai: a withdrawn provider registration cannot replace its profile")
	}
	resolved, err := resolveRow(h.provider, profile)
	if err != nil {
		return err
	}
	previous := current.route
	current.route = &rowRoute{profile: resolved, row: previous.row}
	if err := r.commit(); err != nil {
		current.route = previous
		return err
	}
	return nil
}

// Register registers one provider route for the calling plugin (entry is the
// caller's Loader entry, nil outside one); it is withdrawn with the caller.
func (r *PiAiProviderRegistry) Register(caller cordis.Context, entry *loader.Entry, provider string, profile map[string]any) (*PiAiProviderRegistration, error) {
	row := ""
	if entry != nil {
		row = entry.Options().ID()
	}
	handle := &PiAiProviderRegistration{registry: r, provider: provider}
	resolved, err := resolveRow(provider, profile)
	if err != nil {
		return nil, err
	}
	var commitErr error
	disposer, err := caller.Effect(func() cordis.Effect {
		r.mu.Lock()
		defer r.mu.Unlock()
		added := &registration{provider: provider, route: &rowRoute{profile: resolved, row: row}, entry: entry, sequence: r.sequence}
		r.sequence++
		r.registrations = append(r.registrations, added)
		if commitErr = r.commit(); commitErr != nil {
			r.remove(added)
			return nil
		}
		handle.current = added
		return cordis.Effect{cordis.CleanupOf(func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			handle.current = nil
			r.remove(added)
			if r.owner.Fiber().IsActive() {
				if err := r.commit(); err != nil {
					r.owner.Logger().Error(err.Error(), nil)
				}
			}
		})}
	})
	if err != nil {
		return nil, err
	}
	if commitErr != nil {
		disposer.Dispose()
		return nil, commitErr
	}
	handle.disposer = disposer
	return handle, nil
}

func (r *PiAiProviderRegistry) remove(target *registration) {
	for i, candidate := range r.registrations {
		if candidate == target {
			r.registrations = append(r.registrations[:i], r.registrations[i+1:]...)
			return
		}
	}
}

// commit publishes the routes of the rows in effect when they changed.
func (r *PiAiProviderRegistry) commit() error {
	owner := position(r.ownerEntry)
	type placed struct {
		registration *registration
		position     []int
	}
	ordered := make([]placed, len(r.registrations))
	for i, reg := range r.registrations {
		ordered[i] = placed{reg, position(reg.entry)}
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		if c := comparePositions(ordered[i].position, ordered[j].position); c != 0 {
			return c < 0
		}
		return ordered[i].registration.sequence < ordered[j].registration.sequence
	})
	next := emptyRowRoutes()
	for _, item := range ordered {
		side := next.after
		if comparePositions(item.position, owner) < 0 {
			side = next.before
		}
		side.set(item.registration.provider, item.registration.route)
	}
	if sameRoutes(next.before, r.published.before) && sameRoutes(next.after, r.published.after) {
		return nil
	}
	previous := r.published
	r.published = next
	if err := r.publish(next); err != nil {
		r.published = previous
		return err
	}
	return nil
}

// cloneValue deep-copies a JSON-shaped config value (structuredClone).
func cloneValue(value any) any {
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			out[key] = cloneValue(item)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = cloneValue(item)
		}
		return out
	}
	return value
}
