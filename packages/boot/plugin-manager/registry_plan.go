// Port of DSH packages/boot/plugin-manager/src/registry.ts `registryPlan`.

package pluginmanager

// OfficialNPMRegistry is the public npm registry a private registry must never
// fall through to.
const OfficialNPMRegistry = "https://registry.npmjs.org/"

// RegistryPlan is DSH `registryPlan`: the registries one operation asks, first
// to last.
//
// A requested registry is asked first when it is one of the configured ones,
// alone otherwise, so a private registry never falls through to a public one.
// pnpm's own registry (nil) belongs to the set only when what it names is known
// to be public; this build reads no pnpm configuration, so `resolved` is always
// nil (PARITY deviation 8) and a nil entry is skipped. A registry the set
// already names is asked once. The answer is never empty.
func RegistryPlan(requested *string, configured PluginRegistries) []*string {
	own := configured.Resolved
	fallbacks := configured.FallbackRegistries
	ownIsPublic := own != nil && (*own == OfficialNPMRegistry || containsString(fallbacks, *own))
	// What a registry is compared as: a nil registry stands for whatever pnpm's
	// own configuration names, once that is known.
	keyOf := func(registry *string) string {
		if registry == nil {
			if own != nil {
				return *own
			}
			return ""
		}
		return *registry
	}
	known := make([]*string, 0, 1+len(fallbacks))
	keys := make([]string, 0, 1+len(fallbacks))
	configuredRegistries := make([]*string, 0, 1+len(fallbacks))
	configuredRegistries = append(configuredRegistries, configured.Registry)
	for index := range fallbacks {
		configuredRegistries = append(configuredRegistries, &fallbacks[index])
	}
	for _, registry := range configuredRegistries {
		if registry == nil && !ownIsPublic {
			continue
		}
		key := keyOf(registry)
		if containsString(keys, key) {
			continue
		}
		known = append(known, registry)
		keys = append(keys, key)
	}
	first := configured.Registry
	if requested != nil {
		first = requested
	}
	firstKey := keyOf(first)
	// A private or unknown registry of pnpm's own, whichever way it was asked
	// for, is asked alone.
	if (first == nil || (own != nil && firstKey == *own)) && !ownIsPublic {
		return []*string{first}
	}
	if !containsString(keys, firstKey) {
		return []*string{first}
	}
	plan := []*string{first}
	for index, registry := range known {
		if keys[index] != firstKey {
			plan = append(plan, registry)
		}
	}
	return plan
}

// containsString reports whether list holds value.
func containsString(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}
