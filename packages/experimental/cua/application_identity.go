// Port of DSH packages/experimental/cua/src/application-identity.ts.
//
// Permission-only application matching; native discovery identifiers remain
// opaque.

package cua

import "slices"

// ApplicationAttributes are provider-qualified attribute sets; nonempty
// values are compared only within the same attribute (DSH
// `ApplicationAttributes`).
type ApplicationAttributes = *orderedMap[[]string]

// ApplicationIdentity is an observed identity; providers without
// additional metadata use their existing identity alone.
type ApplicationIdentity struct {
	ID         CuaApplicationId
	Attributes ApplicationAttributes
}

// applicationAttributesOf collects observations without changing their
// attribute namespaces, including every observed native identity.
func applicationAttributesOf(identities ...ApplicationIdentity) ApplicationAttributes {
	sets := newOrderedMap[[]string]()
	add := func(key, value string) {
		values, _ := sets.Get(key)
		if !slices.Contains(values, value) {
			values = append(values, value)
		}
		sets.Set(key, values)
	}
	for _, identity := range identities {
		for _, key := range identity.Attributes.Keys() {
			values, _ := identity.Attributes.Get(key)
			if _, ok := sets.Get(key); !ok {
				sets.Set(key, []string{})
			}
			for _, value := range values {
				add(key, value)
			}
		}
		add("cua.id", string(identity.ID))
	}
	return sets
}

// attributed is a stored record carrying attributes.
type attributed interface{ attributesOf() ApplicationAttributes }

type matched[T any] struct {
	ID  CuaApplicationId
	App T
}

// matchingApplications finds the connected permission group, including
// observations that bridge existing records, in storage order.
func matchingApplications[T attributed](applications *orderedMap[T], identity ApplicationIdentity) []matched[T] {
	var out []matched[T]
	seen := map[CuaApplicationId]bool{}
	attributes := applicationAttributesOf(identity)
	for added := true; added; {
		added = false
		for _, key := range applications.Keys() {
			id := CuaApplicationId(key)
			if seen[id] {
				continue
			}
			app, _ := applications.Get(key)
			candidate := applicationAttributesOf(ApplicationIdentity{ID: id, Attributes: app.attributesOf()})
			overlap := false
			for _, name := range candidate.Keys() {
				values, _ := candidate.Get(name)
				known, _ := attributes.Get(name)
				for _, value := range values {
					if slices.Contains(known, value) {
						overlap = true
					}
				}
			}
			if !overlap {
				continue
			}
			seen[id] = true
			out = append(out, matched[T]{id, app})
			attributes = applicationAttributesOf(ApplicationIdentity{ID: identity.ID, Attributes: attributes},
				ApplicationIdentity{ID: id, Attributes: app.attributesOf()})
			added = true
		}
	}
	return out
}
