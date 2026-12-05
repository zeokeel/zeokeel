// Port of DSH packages/boot/app-boot/src/plugin-compatibility.ts.
//
// Evaluate plugin dsh requirements (`engines.dsh`, else dsh peers) without
// importing plugin code.

package appboot

import (
	"bytes"
	"encoding/json"
	"errors"
	"sort"
	"strings"
)

// DshRequirementEnginesKey is the engines field DSH reads first.
const DshRequirementEnginesKey = "engines.dsh"

// PluginCompatibility is the unmet dsh requirements and the exact
// plugin/runtime exemption decision (DSH `PluginCompatibility`).
type PluginCompatibility struct {
	// Name is the plugin manifest name.
	Name string
	// Version is the plugin manifest version.
	Version string
	// RuntimeVersion is the running DSH version.
	RuntimeVersion string
	// Requirements are only the requirements the runtime does not satisfy,
	// keyed `engines.dsh` or by dsh peer package name.
	Requirements map[string]string
	// Exempted is whether an exact plugin/runtime exemption was granted.
	Exempted bool
}

// objectOf validates one manifest object field; a null or absent value is not
// an object, as DSH's reader throws for it.
func objectOf(value any, field string) (map[string]any, error) {
	object, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New(field + " must be an object")
	}
	return object, nil
}

// runtimeVersionOf validates the runtime version spelling.
func runtimeVersionOf(value string) (string, error) {
	if !SemverValid(value) {
		return "", errors.New("Invalid dsh runtime version: " + MarshalJSONText(value) + "; expected a semantic version")
	}
	return value, nil
}

// identityField reads one plugin identity field, which a mismatch requires.
func identityField(manifest map[string]any, field string) (string, error) {
	value, present := manifest[field]
	if !present {
		return "", errors.New("Plugin manifest " + field + " must be a non-empty string when dsh requirements are unmet")
	}
	text, ok := value.(string)
	if !ok || strings.TrimSpace(text) == "" {
		return "", errors.New("Plugin manifest " + field + " must be a non-empty string when dsh requirements are unmet")
	}
	return text, nil
}

// satisfies is DSH's `satisfies`: a blank range is unmet.
func satisfies(runtimeVersion, rangeSpec string) bool {
	return strings.TrimSpace(rangeSpec) != "" && SemverSatisfies(runtimeVersion, rangeSpec)
}

// dshPeerRequirement reports whether one peerDependencies key is a dsh
// requirement.
func dshPeerRequirement(name string) bool {
	return name == "@deepseek-ai/dsh" || strings.HasPrefix(name, "@deepseek-ai/dsh-")
}

// unmetRequirements reads the requirements the runtime does not satisfy.
func unmetRequirements(fields map[string]any, runtimeVersion string) (map[string]string, error) {
	engines := map[string]any{}
	if value, present := fields["engines"]; present {
		parsed, err := objectOf(value, "Plugin manifest engines")
		if err != nil {
			return nil, err
		}
		engines = parsed
	}
	if rangeValue, present := engines["dsh"]; present {
		rangeSpec, ok := rangeValue.(string)
		if !ok {
			return nil, errors.New("Plugin manifest engines.dsh must be a string")
		}
		if satisfies(runtimeVersion, rangeSpec) {
			return map[string]string{}, nil
		}
		return map[string]string{DshRequirementEnginesKey: rangeSpec}, nil
	}
	value, present := fields["peerDependencies"]
	if !present {
		return map[string]string{}, nil
	}
	dependencies, err := objectOf(value, "Plugin manifest peerDependencies")
	if err != nil {
		return nil, err
	}
	// DSH iterates the object's own insertion order; Go maps have none, so the
	// keys are visited sorted (PARITY.md).
	names := make([]string, 0, len(dependencies))
	for name := range dependencies {
		names = append(names, name)
	}
	sort.Strings(names)
	unmet := map[string]string{}
	for _, name := range names {
		rangeValue := dependencies[name]
		rangeSpec, ok := rangeValue.(string)
		if !ok {
			return nil, errors.New("Plugin manifest peerDependencies[" + MarshalJSONText(name) + "] must be a string")
		}
		if !dshPeerRequirement(name) {
			continue
		}
		requirement := rangeSpec
		switch rangeSpec {
		case "workspace:^", "workspace:~", "workspace:*":
			requirement = runtimeVersion
		}
		if !satisfies(runtimeVersion, requirement) {
			unmet[name] = rangeSpec
		}
	}
	return unmet, nil
}

// EvaluatePluginCompatibility is DSH `evaluatePluginCompatibility`: an own
// `engines.dsh` range decides alone, otherwise every `@deepseek-ai/dsh` or
// `@deepseek-ai/dsh-*` peer must match. An empty runtimeVersion means the
// running build's version.
func EvaluatePluginCompatibility(
	manifest any, exemptions map[string][]string, runtimeVersion string,
) (*PluginCompatibility, error) {
	if runtimeVersion == "" {
		runtimeVersion = DshRuntimeVersion
	}
	if _, err := runtimeVersionOf(runtimeVersion); err != nil {
		return nil, err
	}
	fields, err := objectOf(manifest, "Plugin manifest")
	if err != nil {
		return nil, err
	}
	requirements, err := unmetRequirements(fields, runtimeVersion)
	if err != nil {
		return nil, err
	}
	if len(requirements) == 0 {
		return nil, nil
	}
	name, err := identityField(fields, "name")
	if err != nil {
		return nil, err
	}
	version, err := identityField(fields, "version")
	if err != nil {
		return nil, err
	}
	key := name + "@" + version
	exempted := false
	for _, allowed := range exemptions[key] {
		if allowed == runtimeVersion {
			exempted = true
			break
		}
	}
	return &PluginCompatibility{
		Name: name, Version: version, RuntimeVersion: runtimeVersion,
		Requirements: requirements, Exempted: exempted,
	}, nil
}

// PluginCompatibilityWarning is DSH `pluginCompatibilityWarning`: the unmet
// requirements, their risk, and the exact-version remedy.
func PluginCompatibilityWarning(issue *PluginCompatibility) string {
	encoded := MarshalJSONText(issue.Requirements)
	key := issue.Name + "@" + issue.Version
	exempted := "not active"
	if issue.Exempted {
		exempted = "active"
	}
	return "Plugin " + key + " is incompatible with dsh " + issue.RuntimeVersion + ": requirements " +
		encoded + ". " +
		"Running it may cause crashes or data loss. " +
		"Update the plugin or install a plugin version compatible with this dsh runtime. " +
		"To accept this risk explicitly, grant the exact-version exemption for " + key + " on dsh " +
		issue.RuntimeVersion + " with `dsh plugin allow-version` or the plugin manager, then retry the " +
		"installation or restart dsh. " +
		"Exact-version exemption: " + exempted + "."
}

// MarshalJSONText renders a value the way `JSON.stringify(value)` does: no HTML
// escaping, so a requirement range keeps its own spelling.
func MarshalJSONText(value any) string {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return ""
	}
	return strings.TrimSuffix(buffer.String(), "\n")
}
