// Port of DSH
// packages/extensions/cordis-host-runner/src/inspect-config.ts: the Config
// inspect provider over the live Loader tree.
//
// DSH's runner registers this provider beside its own catalogs. Nothing in it
// belongs to the dynamic runner (decision D5): it reads the Loader this Host
// already runs, so the projection is the same one the schema dump uses
// (`packages/boot/app-boot`'s Config projector).

package cordishostrunner

import (
	"encoding/json"
	"errors"

	cordis "github.com/zeokeel/zeokeel-kernel"

	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/third_party/loader"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// configInput is DSH `CONFIG_INPUT`.
var configInput = json.RawMessage(`{"type":"object","properties":{` +
	`"entry":{"type":"string","description":"Exact Loader entry id from the directory; returns that entry's projected Config schema."},` +
	`"name":{"type":"string","description":"Exact plugin package name; limits the directory to its entries."},` +
	`"offset":{"type":"number","description":"Zero-based directory offset; defaults to 0."},` +
	`"limit":{"type":"number","description":"Directory page size, from 1 to 100; defaults to 25."}},` +
	`"additionalProperties":false}`)

// configOutput is DSH `CONFIG_OUTPUT`.
var configOutput = json.RawMessage(`{"description":"One directory page of live entries with patch ids, Config status, total, and nextOffset, or one entry's projected JSON Schema with shared definitions, omission acceptance, and projection limitations."}`)

// Config statuses (DSH `ConfigStatus`).
const (
	configStatusSchema      = "schema"
	configStatusAbsent      = "absent"
	configStatusUnsupported = "unsupported"
	configStatusTree        = "tree"
	configStatusInactive    = "inactive"
)

// configPageSize bounds one directory page (DSH DEFAULT_LIMIT/MAX_LIMIT).
const (
	configDefaultLimit = 25
	configMaxLimit     = 100
)

// liveConfig is one entry's Config status over the running tree.
type liveConfig struct {
	id      string
	patchID string
	name    string
	status  string
	native  *schemastery.Schema
}

// configQuery is one parsed `listConfigs` input.
type configQuery struct {
	entry  string
	name   string
	offset int
	limit  int
}

// parseConfigQuery is DSH `parseQuery`: DSH's ToolArgsError wording for a
// malformed field, which the registry reports as INSPECT_FAILED.
func parseConfigQuery(input json.RawMessage) (configQuery, error) {
	query := configQuery{limit: configDefaultLimit}
	var fields map[string]any
	if len(input) > 0 {
		if err := json.Unmarshal(input, &fields); err != nil {
			return query, errors.New("invalid arguments: input must be a JSON object")
		}
	}
	text := func(key string) (string, error) {
		value, ok := fields[key]
		if !ok || value == nil {
			return "", nil
		}
		text, ok := value.(string)
		if !ok || text == "" {
			return "", errors.New("invalid arguments: " + key + " must be a non-empty string")
		}
		return text, nil
	}
	var err error
	if query.entry, err = text("entry"); err != nil {
		return query, err
	}
	if query.name, err = text("name"); err != nil {
		return query, err
	}
	if value, ok := fields["offset"]; ok && value != nil {
		offset, ok := value.(float64)
		if !ok || offset != float64(int(offset)) || offset < 0 {
			return query, errors.New("invalid arguments: offset must be a non-negative integer")
		}
		query.offset = int(offset)
	}
	if value, ok := fields["limit"]; ok && value != nil {
		limit, ok := value.(float64)
		if !ok || limit != float64(int(limit)) || limit < 1 || limit > configMaxLimit {
			return query, errors.New("invalid arguments: limit must be an integer from 1 to 100")
		}
		query.limit = int(limit)
	}
	return query, nil
}

// queryLiveConfig answers `Config.listConfigs` from the live Loader tree
// (DSH `queryLiveConfig`).
func queryLiveConfig(ctx cordis.Context, input json.RawMessage) (any, error) {
	service, ok := cordis.Get(ctx, loader.ServiceKey)
	if !ok || service == nil {
		return nil, errors.New("Config inspection requires the Loader that mounted this profile; this Host was composed without one")
	}
	query, err := parseConfigQuery(input)
	if err != nil {
		return nil, err
	}
	entries := service.Entries()
	live := make([]liveConfig, 0, len(entries))
	for _, entry := range entries {
		live = append(live, describeLiveConfig(entry))
	}
	if query.entry == "" {
		matching := make([]liveConfig, 0, len(live))
		for _, candidate := range live {
			if query.name == "" || candidate.name == query.name {
				matching = append(matching, candidate)
			}
		}
		end := query.offset + query.limit
		if query.offset < len(matching) {
			if end > len(matching) {
				end = len(matching)
			}
		} else {
			end = query.offset
		}
		listed := make([]sessionformat.Value, 0, len(matching))
		for _, candidate := range matching[minInt(query.offset, len(matching)):minInt(end, len(matching))] {
			listed = append(listed, configListing(candidate))
		}
		var nextOffset sessionformat.Value
		if end < len(matching) {
			nextOffset = float64(end)
		}
		return sessionformat.NewObject(
			"entries", listed,
			"total", float64(len(matching)),
			"nextOffset", nextOffset,
		), nil
	}
	index := -1
	for position := range live {
		if live[position].id == query.entry {
			index = position
			break
		}
	}
	if index < 0 {
		quoted, _ := json.Marshal(query.entry)
		return nil, NewInspectError("unknown entry id "+string(quoted), InspectTargetNotFound, nil)
	}
	selected := live[index]
	listed := configListing(selected)
	if dir, ok := configPackageDir(ctx, entries, selected.id); ok {
		listed.Set("packageDir", dir)
	}
	if selected.native == nil {
		return listed, nil
	}
	projection, err := appboot.CreateConfigProjector()(selected.native, "config")
	if err != nil {
		return nil, err
	}
	document := sessionformat.NewObject("$schema", "https://json-schema.org/draft/2020-12/schema")
	definitions := sessionformat.NewObject()
	projection.Definitions.Range(func(key string, value sessionformat.Value) bool {
		definitions.Set(key, value)
		return true
	})
	definitions.Set("loaderExpression", appboot.LoaderExpressionSchema())
	document.Set("$defs", definitions)
	projection.Schema.Range(func(key string, value sessionformat.Value) bool {
		document.Set(key, value)
		return true
	})
	if projection.AcceptsMissing != nil {
		listed.Set("acceptsMissing", projection.AcceptsMissing)
	}
	limitations := make([]sessionformat.Value, 0, len(projection.Limitations))
	for _, limitation := range projection.Limitations {
		limitations = append(limitations, limitation)
	}
	listed.Set("limitations", limitations)
	listed.Set("schema", document)
	return listed, nil
}

// configListing is DSH `listing`: the directory row for one live entry.
func configListing(entry liveConfig) *sessionformat.Object {
	return sessionformat.NewObject(
		"id", entry.id,
		"patchId", entry.patchID,
		"name", entry.name,
		"status", entry.status,
	)
}

// liveFiber reports whether an entry's fiber still carries a registry identity
// (DSH `fiber !== undefined && fiber.uid !== null`): a disposed fiber keeps its
// pointer but reports no uid, so it can no longer describe a Config.
func liveFiber(fiber *cordis.Fiber) bool {
	if fiber == nil {
		return false
	}
	_, ok := fiber.UID()
	return ok
}

// describeLiveConfig is DSH `liveConfig`: the Config status of one entry. A
// plugin whose apply failed keeps its fiber here as in DSH, so only a missing
// fiber — or one whose registry identity is gone because it was disposed — is
// inactive.
func describeLiveConfig(entry *loader.Entry) liveConfig {
	described := liveConfig{id: entry.ID(), patchID: entry.Options().ID(), name: entry.Name()}
	if entry.IsGroup() || entry.Subtree() != nil {
		described.status = configStatusTree
		return described
	}
	if !liveFiber(entry.Fiber()) || entry.Disabled() {
		described.status = configStatusInactive
		return described
	}
	schema := entry.Schema()
	if schema == nil {
		described.status = configStatusAbsent
		return described
	}
	native, ok := appboot.IsNativeConfigSchema(schema)
	if !ok {
		described.status = configStatusUnsupported
		return described
	}
	described.status = configStatusSchema
	described.native = native
	return described
}

// configPackageDir resolves the package directory behind one entry's plugin
// name through the profile package lookup (DSH `packageDir`).
func configPackageDir(ctx cordis.Context, entries []*loader.Entry, id string) (string, bool) {
	packages, ok := cordis.Get(ctx, appboot.PluginPackagesKey)
	if !ok || packages == nil {
		return "", false
	}
	for _, entry := range entries {
		if entry.ID() != id {
			continue
		}
		parent := entry.Parent()
		if parent == nil || parent.Tree == nil {
			return "", false
		}
		baseURL := parent.Tree.BaseURL()
		if baseURL == "" {
			return "", false
		}
		resolved, ok := packages.PackageOf(entry.Name(), baseURL)
		if !ok || resolved == nil || resolved.Dir == "" {
			return "", false
		}
		return resolved.Dir, true
	}
	return "", false
}

// minInt is the smaller of two page bounds.
func minInt(left, right int) int {
	if left < right {
		return left
	}
	return right
}
