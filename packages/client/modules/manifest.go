// Port of DSH packages/client/modules/src/client/manifest.ts — the
// browser-safe contract face the host half consumes: the `__DSH_BOOT__` wire
// types, the `dsh.client` declaration validator, the isolation switch decoder,
// the package-specifier helpers, and the boot-manifest parser (used here to
// validate composed graphs in tests, exactly as the browser half would).
//
// The browser-only parts of manifest.ts (ClientModuleLoader, the window facade
// types, ClientModuleSystemOptions) are browser code and are not ported.

package modules

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	packagemanifest "github.com/zeokeel/zeokeel/packages/util/package-manifest"
)

// ClientIsolation is one of the unstable per-package test modes: a dedicated
// Script Realm, scoped stylesheets, or both.
type ClientIsolation string

// Isolation modes.
const (
	IsolationScript         ClientIsolation = "script"
	IsolationStyle          ClientIsolation = "style"
	IsolationScriptAndStyle ClientIsolation = "scriptandstyle"
)

// ClientIsolationFlags is the script placement and stylesheet scoping
// selected for a package.
type ClientIsolationFlags struct {
	Script bool
	Style  bool
}

// NoIsolation is the isolation of modules supplied by the shell or registered
// without a graph row.
var NoIsolation = ClientIsolationFlags{}

var isolationFlags = map[ClientIsolation]ClientIsolationFlags{
	IsolationScript:         {Script: true},
	IsolationStyle:          {Style: true},
	IsolationScriptAndStyle: {Script: true, Style: true},
}

// IsClientIsolation recognizes an explicit mode in a Loader entry, boot graph
// or development overlay.
func IsClientIsolation(value any) bool {
	s, ok := value.(string)
	if !ok {
		return false
	}
	_, ok = isolationFlags[ClientIsolation(s)]
	return ok
}

// ParseClientIsolation decodes the isolation mode in a Loader entry or a boot
// graph row; nil means no isolation.
func ParseClientIsolation(subject, field string, value any) (ClientIsolationFlags, error) {
	if value == nil {
		return NoIsolation, nil
	}
	if !IsClientIsolation(value) {
		return NoIsolation, fmt.Errorf("client-modules: %s %s must be \"script\", \"style\", or \"scriptandstyle\", received %s", subject, field, jsonStringify(value))
	}
	return isolationFlags[ClientIsolation(value.(string))], nil
}

// SyncedConfigValues are the browser-synced values of a plugin's top-level
// volatile Config fields (DSH `@deepseek-ai/dsh-client-config/types`): a plain
// JavaScript object, so the members serialize in the order the schema declares
// them, exactly as DSH builds it.
type SyncedConfigValues = jsObject

// WebBootEntry is one composed client entry pushed by the host (a graph row).
// Fields serialize in DSH's insertion order: id, url, rev, inject,
// immediately, external, isolation, config.
type WebBootEntry struct {
	// ID is the entry name == package name.
	ID string
	// URL is the revisioned single-resource combo reference used by HMR,
	// relative to the document.
	URL string
	// Rev is the opaque plugin-artifact revision used for HMR cache busting.
	Rev string
	// Inject holds package-name dependency edges (nil: omitted).
	Inject []string
	// Immediately is the stage-one prefetch mark (false: omitted).
	Immediately bool
	// External holds non-baseline module specifiers this row requests (empty: omitted).
	External []string
	// Config holds the browser-synced Config values (nil: omitted).
	Config SyncedConfigValues
	// Isolation is the unstable isolation switch ("" when not isolated).
	Isolation ClientIsolation
}

// jsValue renders the row as an ordered object in DSH's key order.
func (e WebBootEntry) jsValue() jsObject {
	o := jsObject{{"id", e.ID}, {"url", e.URL}, {"rev", e.Rev}}
	if e.Inject != nil {
		o = append(o, jsField{"inject", stringsToAny(e.Inject)})
	}
	if e.Immediately {
		o = append(o, jsField{"immediately", true})
	}
	if len(e.External) > 0 {
		o = append(o, jsField{"external", stringsToAny(e.External)})
	}
	if e.Isolation != "" {
		o = append(o, jsField{"isolation", string(e.Isolation)})
	}
	if e.Config != nil {
		o = append(o, jsField{"config", e.Config})
	}
	return o
}

// MarshalJSON emits the DSH wire shape.
func (e WebBootEntry) MarshalJSON() ([]byte, error) { return []byte(jsonStringify(e.jsValue())), nil }

// WebBootBatchPhase is the initial scheduling phase for one revisioned combo script.
type WebBootBatchPhase string

// Phases.
const (
	PhaseBootstrap   WebBootBatchPhase = "bootstrap"
	PhaseApplication WebBootBatchPhase = "application"
)

// WebBootBatch is one initial combo script.
type WebBootBatch struct {
	Phase   WebBootBatchPhase
	URL     string
	Rev     string
	Entries []string
}

func (b WebBootBatch) jsValue() jsObject {
	return jsObject{{"phase", string(b.Phase)}, {"url", b.URL}, {"rev", b.Rev}, {"entries", stringsToAny(b.Entries)}}
}

// MarshalJSON emits the DSH wire shape.
func (b WebBootBatch) MarshalJSON() ([]byte, error) { return []byte(jsonStringify(b.jsValue())), nil }

// WebBootRelease is the host release identity; two releases are the same when
// both fields are equal.
type WebBootRelease struct {
	Version string
	// Commit is the source commit fixed in at build ("" when none).
	Commit string
}

func (r WebBootRelease) jsValue() jsObject {
	o := jsObject{{"version", r.Version}}
	if r.Commit != "" {
		o = append(o, jsField{"commit", r.Commit})
	}
	return o
}

// MarshalJSON emits the DSH wire shape.
func (r WebBootRelease) MarshalJSON() ([]byte, error) { return []byte(jsonStringify(r.jsValue())), nil }

// WebBootGraph is the composed client entry graph the host injects as
// `window.__DSH_BOOT__`.
type WebBootGraph struct {
	Rev     string
	Release *WebBootRelease
	Entries []WebBootEntry
	Batches []WebBootBatch
}

func (g WebBootGraph) jsValue() jsObject {
	o := jsObject{{"rev", g.Rev}}
	if g.Release != nil {
		o = append(o, jsField{"release", g.Release.jsValue()})
	}
	entries := make([]any, len(g.Entries))
	for i, e := range g.Entries {
		entries[i] = e.jsValue()
	}
	batches := make([]any, len(g.Batches))
	for i, b := range g.Batches {
		batches[i] = b.jsValue()
	}
	return append(o, jsField{"entries", entries}, jsField{"batches", batches})
}

// MarshalJSON emits the DSH wire shape.
func (g WebBootGraph) MarshalJSON() ([]byte, error) { return []byte(jsonStringify(g.jsValue())), nil }

// BootModuleRow is the npm-package view of one boot row.
type BootModuleRow struct {
	ID         string
	URL        string
	InitialURL string
	Rev        string
	Inject     []string
	External   []string
	Isolation  ClientIsolationFlags
}

// BootPluginRow is the cordis-plugin view of one boot row.
type BootPluginRow struct {
	ID          string
	Inject      []string
	Immediately bool
	Config      map[string]any
}

// BootManifest is the parsed boot manifest: one wire, two consumer views.
type BootManifest struct {
	Rev     string
	Release *WebBootRelease
	Modules []BootModuleRow
	Plugins []BootPluginRow
}

// DshClientManifest is the validated `dsh.client` declaration: DSH
// `@deepseek-ai/dsh-package-manifest` DshClientManifest (nil slices/pointer
// when a field is absent).
type DshClientManifest = packagemanifest.DshClientManifest

// OptionalStringArray validates an optional string-array field read from a
// `dsh.client` declaration or from the boot wire; nil means absent.
func OptionalStringArray(subject, field string, value any, present bool) ([]string, error) {
	if !present {
		return nil, nil
	}
	list, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("client-modules: %s %s must be a string array", subject, field)
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		s, ok := item.(string)
		if !ok {
			return nil, fmt.Errorf("client-modules: %s %s must be a string array", subject, field)
		}
		out = append(out, s)
	}
	return out, nil
}

// ParseDshClient narrows the raw `dsh.client` field (JSON-decoded) to the
// declaration; (nil, nil) when the field is absent.
func ParseDshClient(pkgName string, value any, present bool) (*DshClientManifest, error) {
	if !present {
		return nil, nil
	}
	decl, ok := value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("client-modules: %s has a non-object dsh.client declaration", pkgName)
	}
	platform, ok := decl["platform"].(string)
	if !ok {
		return nil, fmt.Errorf("client-modules: %s dsh.client.platform must be a string", pkgName)
	}
	inject, injectPresent := decl["inject"]
	injectList, err := OptionalStringArray(pkgName, "dsh.client.inject", inject, injectPresent)
	if err != nil {
		return nil, err
	}
	external, externalPresent := decl["external"]
	externalList, err := OptionalStringArray(pkgName, "dsh.client.external", external, externalPresent)
	if err != nil {
		return nil, err
	}
	out := &DshClientManifest{Platform: platform, Inject: injectList, External: externalList}
	if immediately, present := decl["immediately"]; present {
		b, ok := immediately.(bool)
		if !ok {
			return nil, fmt.Errorf("client-modules: %s dsh.client.immediately must be a boolean", pkgName)
		}
		out.Immediately = &b
	}
	return out, nil
}

// ExactPackageSpecifier is the bare package-root specifier a Loader row name
// names, or "" for a subpath, a path, or any scheme-qualified specifier.
func ExactPackageSpecifier(specifier string) string {
	if strings.HasPrefix(specifier, "@") {
		parts := strings.Split(specifier, "/")
		if len(parts) == 2 && parts[0] != "" && parts[1] != "" {
			return specifier
		}
		return ""
	}
	if specifier != "" && !strings.Contains(specifier, "/") && !strings.Contains(specifier, ":") {
		return specifier
	}
	return ""
}

// StripClientSuffix normalizes a module specifier onto the graph row that
// owns it: a trailing `/client` is removed.
func StripClientSuffix(spec string) string {
	return strings.TrimSuffix(spec, "/client")
}

// ParseBootManifest parses a JSON-decoded `window.__DSH_BOOT__` into the two
// consumer views, with the browser half's validation and diagnostics.
func ParseBootManifest(wire any) (*BootManifest, error) {
	graph, ok := wire.(map[string]any)
	if !ok {
		return nil, errors.New("client-modules: window.__DSH_BOOT__ is missing or not an object")
	}
	rev, ok := graph["rev"].(string)
	if !ok {
		return nil, errors.New("client-modules: boot manifest rev must be a string")
	}
	release, releaseOK := decodeRelease(graph["release"], hasKey(graph, "release"))
	if !releaseOK {
		return nil, errors.New("client-modules: boot manifest release must carry a string version and an optional string commit")
	}
	entries, ok := graph["entries"].([]any)
	if !ok {
		return nil, errors.New("client-modules: boot manifest entries must be an array")
	}
	batches, ok := graph["batches"].([]any)
	if !ok {
		return nil, errors.New("client-modules: boot manifest batches must be an array")
	}
	var modules []BootModuleRow
	var plugins []BootPluginRow
	seen := map[string]bool{}
	for _, value := range entries {
		row, ok := value.(map[string]any)
		if !ok {
			return nil, errors.New("client-modules: boot manifest entry is not an object")
		}
		where := jsonStringify(row)
		if id, ok := row["id"].(string); ok {
			where = `"` + id + `"`
		}
		id, idOK := row["id"].(string)
		url, urlOK := row["url"].(string)
		rowRev, revOK := row["rev"].(string)
		if !idOK || !urlOK || !revOK {
			return nil, fmt.Errorf("client-modules: boot manifest entry %s must carry string id/url/rev", where)
		}
		if seen[id] {
			return nil, fmt.Errorf("client-modules: duplicate graph entry \"%s\"", id)
		}
		seen[id] = true
		subject := "boot manifest entry " + where
		inject, err := OptionalStringArray(subject, "inject", row["inject"], hasKey(row, "inject"))
		if err != nil {
			return nil, err
		}
		external, err := OptionalStringArray(subject, "external", row["external"], hasKey(row, "external"))
		if err != nil {
			return nil, err
		}
		immediately := false
		if v, present := row["immediately"]; present {
			b, ok := v.(bool)
			if !ok {
				return nil, fmt.Errorf("client-modules: boot manifest entry %s immediately must be a boolean", where)
			}
			immediately = b
		}
		isolation, err := ParseClientIsolation(subject, "isolation", row["isolation"])
		if err != nil {
			return nil, err
		}
		if immediately && isolation.Script {
			return nil, fmt.Errorf("client-modules: boot manifest entry %s cannot isolate scripts of a stage-one row", where)
		}
		if inject == nil {
			inject = []string{}
		}
		if external == nil {
			external = []string{}
		}
		modules = append(modules, BootModuleRow{ID: id, URL: url, Rev: rowRev, Inject: inject, External: external, Isolation: isolation})
		var config map[string]any
		if v, present := row["config"]; present {
			m, ok := v.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("client-modules: boot manifest entry %s config must be an object", where)
			}
			config = m
		}
		plugins = append(plugins, BootPluginRow{ID: id, Inject: inject, Immediately: immediately, Config: config})
	}
	initialURLs := map[string]string{}
	batchURLs := map[string]bool{}
	for _, value := range batches {
		batch, ok := value.(map[string]any)
		if !ok {
			return nil, errors.New("client-modules: boot manifest batch is not an object")
		}
		phase, _ := batch["phase"].(string)
		if phase != string(PhaseBootstrap) && phase != string(PhaseApplication) {
			return nil, fmt.Errorf("client-modules: boot manifest batch phase must be \"bootstrap\" or \"application\", received %s", jsonStringify(batch["phase"]))
		}
		url, urlOK := batch["url"].(string)
		_, revOK := batch["rev"].(string)
		if !urlOK || !revOK {
			return nil, fmt.Errorf("client-modules: boot manifest %s batch must carry string url/rev", phase)
		}
		if batchURLs[url] {
			return nil, fmt.Errorf("client-modules: boot manifest carries duplicate batch URL %s", jsonStringify(url))
		}
		batchURLs[url] = true
		ids, err := OptionalStringArray("boot manifest "+phase+" batch", "entries", batch["entries"], hasKey(batch, "entries"))
		if err != nil {
			return nil, err
		}
		if len(ids) == 0 {
			return nil, fmt.Errorf("client-modules: boot manifest %s batch entries must be a non-empty string array", phase)
		}
		for _, id := range ids {
			var module *BootModuleRow
			for i := range modules {
				if modules[i].ID == id {
					module = &modules[i]
				}
			}
			if module == nil {
				return nil, fmt.Errorf("client-modules: boot manifest %s batch names unknown entry \"%s\"", phase, id)
			}
			if module.Isolation.Script {
				return nil, fmt.Errorf("client-modules: boot manifest %s batch names script-isolated entry \"%s\"", phase, id)
			}
			if _, dup := initialURLs[id]; dup {
				return nil, fmt.Errorf("client-modules: boot manifest entry \"%s\" belongs to more than one batch", id)
			}
			initialURLs[id] = url
		}
	}
	for i := range modules {
		if modules[i].Isolation.Script {
			modules[i].InitialURL = modules[i].URL
			continue
		}
		initial, ok := initialURLs[modules[i].ID]
		if !ok {
			return nil, fmt.Errorf("client-modules: boot manifest entry \"%s\" belongs to no initial-load batch", modules[i].ID)
		}
		modules[i].InitialURL = initial
	}
	return &BootManifest{Rev: rev, Release: release, Modules: modules, Plugins: plugins}, nil
}

// decodeRelease decodes a wire release identity; ok is false when present but malformed.
func decodeRelease(value any, present bool) (*WebBootRelease, bool) {
	if !present {
		return nil, true
	}
	release, ok := value.(map[string]any)
	if !ok {
		return nil, false
	}
	version, ok := release["version"].(string)
	if !ok {
		return nil, false
	}
	out := &WebBootRelease{Version: version}
	if commit, present := release["commit"]; present {
		s, ok := commit.(string)
		if !ok {
			return nil, false
		}
		out.Commit = s
	}
	return out, true
}

// ReadRelease reads a host graph's release without validating the rest.
func ReadRelease(wire any) *WebBootRelease {
	graph, ok := wire.(map[string]any)
	if !ok {
		return nil
	}
	release, _ := decodeRelease(graph["release"], hasKey(graph, "release"))
	return release
}

func hasKey(m map[string]any, key string) bool {
	_, ok := m[key]
	return ok
}

// decodeJSON decodes JSON into plain Go values (map[string]any, []any, float64, ...).
func decodeJSON(data []byte) (any, error) {
	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		return nil, err
	}
	return value, nil
}
