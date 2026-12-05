// Port of DSH packages/experimental/liveshare/src/host/viewer-capability-selection.ts.
//
// Reading one share's owner-submitted plugin policy against the platform
// catalog: a submission is accepted only where the plugin and every named
// endpoint are still offered, and the result is what the share record carries.
// (host/viewer-* is a next-wave module set; this reader is a dependency of the
// owner share operations.)

package liveshare

// ViewerPluginPolicyRefusal is why one submission was refused.
type ViewerPluginPolicyRefusal struct {
	// Code is "invalid-capabilities", "unknown-plugin", or
	// "endpoint-not-offered".
	Code     string
	Plugin   string
	Endpoint string
}

// ViewerPluginPolicySelection is the accepted policies, or the refusal that
// replaces them.
type ViewerPluginPolicySelection struct {
	OK        bool
	Selection []ViewerPluginPolicy
	Refusal   ViewerPluginPolicyRefusal
}

// ReadViewerPluginPolicies accepts one `viewerPlugins` submission against the
// endpoints the platform catalog offers.
func ReadViewerPluginPolicies(offered []ShareCapabilityGroup, input []ViewerPluginPolicy) ViewerPluginPolicySelection {
	offeredByPlugin := map[string][]string{}
	for _, group := range offered {
		offeredByPlugin[group.Plugin] = group.Endpoints
	}
	accepted := map[string]ViewerPluginPolicy{}
	for _, entry := range input {
		if entry.Plugin == "" {
			return ViewerPluginPolicySelection{Refusal: ViewerPluginPolicyRefusal{Code: "invalid-capabilities"}}
		}
		endpoints, ok := offeredByPlugin[entry.Plugin]
		if !ok {
			return ViewerPluginPolicySelection{Refusal: ViewerPluginPolicyRefusal{Code: "unknown-plugin", Plugin: entry.Plugin}}
		}
		switch entry.Mode {
		case "all":
			accepted[entry.Plugin] = ViewerPluginPolicy{Plugin: entry.Plugin, Mode: "all"}
			continue
		case "none":
			continue
		case "selected":
		default:
			return ViewerPluginPolicySelection{Refusal: ViewerPluginPolicyRefusal{Code: "invalid-capabilities"}}
		}
		if entry.Endpoints == nil {
			return ViewerPluginPolicySelection{Refusal: ViewerPluginPolicyRefusal{Code: "invalid-capabilities"}}
		}
		selected := []string{}
		seen := map[string]bool{}
		for _, endpoint := range *entry.Endpoints {
			if endpoint == "" {
				return ViewerPluginPolicySelection{Refusal: ViewerPluginPolicyRefusal{Code: "invalid-capabilities"}}
			}
			found := false
			for _, candidate := range endpoints {
				if candidate == endpoint {
					found = true
					break
				}
			}
			if !found {
				return ViewerPluginPolicySelection{Refusal: ViewerPluginPolicyRefusal{Code: "endpoint-not-offered",
					Plugin: entry.Plugin, Endpoint: endpoint}}
			}
			if !seen[endpoint] {
				seen[endpoint] = true
				selected = append(selected, endpoint)
			}
		}
		if len(selected) > 0 {
			sortStrings(selected)
			names := selected
			accepted[entry.Plugin] = ViewerPluginPolicy{Plugin: entry.Plugin, Mode: "selected", Endpoints: &names}
		}
	}
	selection := []ViewerPluginPolicy{}
	for _, group := range offered {
		if policy, ok := accepted[group.Plugin]; ok {
			selection = append(selection, policy)
		}
	}
	return ViewerPluginPolicySelection{OK: true, Selection: selection}
}
