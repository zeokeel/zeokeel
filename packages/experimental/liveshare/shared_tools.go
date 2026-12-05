// Port of DSH packages/experimental/liveshare/src/host/shared-tools.ts.
//
// The tool surface a shared Session and its fork children may use. The
// source-session sandbox and each fork child's limit read this one table, so
// both admit the same tools at the same tiers; a tool the table does not name is
// refused.

package liveshare

import "encoding/json"

// RunCodeName is the PTC transport's reserved tool name.
const RunCodeName = "run_code"

// SharedToolTier is the tier that admits one shared tool.
type SharedToolTier string

// The two tiers.
const (
	SharedToolTierView  SharedToolTier = "view"
	SharedToolTierWrite SharedToolTier = "write"
)

// SharedToolPaths is what one call's arguments declare.
type SharedToolPaths struct {
	// Paths is every path the call names; an empty slice means the tool's own
	// default is the granted workspace, and nil means they cannot be
	// established.
	Paths []string
	// NoFileEffect reports that the tool touches no workspace file at all.
	NoFileEffect bool
	// Known is false when the arguments could not be established.
	Known bool
}

// SharedToolCall is one call's declared paths and the rewrite that hands the
// tool their canonical form.
type SharedToolCall struct {
	// Paths are the paths this call names, in rewrite order.
	Paths []string
	// Rewrite rewrites the call's arguments to open the canonical targets.
	Rewrite func(canonical []string) map[string]any
}

// SharedEditArguments is one confined edit call's validated arguments.
type SharedEditArguments struct {
	FilePath   string
	OldString  string
	NewString  string
	ReplaceAll bool
}

// SharedEditArgumentsOf reads and validates one edit call's arguments.
func SharedEditArgumentsOf(args any) (SharedEditArguments, bool) {
	input, ok := asRecordValue(args)
	if !ok {
		input = map[string]any{}
	}
	filePath, _ := input["file_path"].(string)
	oldString, _ := input["old_string"].(string)
	newString, _ := input["new_string"].(string)
	if filePath == "" || oldString == "" || newString == "" || oldString == newString {
		return SharedEditArguments{}, false
	}
	replaceAll, _ := input["replace_all"].(bool)
	return SharedEditArguments{FilePath: filePath, OldString: oldString, NewString: newString, ReplaceAll: replaceAll}, true
}

// SharedToolProfile is one tool the shared surface admits.
type SharedToolProfile struct {
	// Name is the deployment tool name.
	Name string
	// Tier is the lowest tier that admits the tool.
	Tier SharedToolTier
	// NoFileEffect reports that a call needs no path check.
	NoFileEffect bool
	// DefaultsToWorkspace reports that a pathless call searches the granted
	// workspace.
	DefaultsToWorkspace bool
	// Call reads one call's paths and rewrite.
	Call func(args map[string]any) (SharedToolCall, bool)
}

// filePathCall reads a call whose only path argument is `file_path`.
func filePathCall(args map[string]any) (SharedToolCall, bool) {
	path, ok := args["file_path"].(string)
	if !ok || path == "" {
		return SharedToolCall{}, false
	}
	return SharedToolCall{Paths: []string{path}, Rewrite: func(canonical []string) map[string]any {
		out := cloneRecord(args)
		out["file_path"] = canonical[0]
		return out
	}}, true
}

// searchPathCall reads a search call whose optional `path` selects its root.
func searchPathCall(args map[string]any) (SharedToolCall, bool) {
	raw, present := args["path"]
	if !present || raw == nil {
		return SharedToolCall{Paths: []string{}, Rewrite: func(canonical []string) map[string]any {
			out := cloneRecord(args)
			out["path"] = canonical[0]
			return out
		}}, true
	}
	path, ok := raw.(string)
	if !ok || path == "" {
		return SharedToolCall{}, false
	}
	return SharedToolCall{Paths: []string{path}, Rewrite: func(canonical []string) map[string]any {
		out := cloneRecord(args)
		out["path"] = canonical[0]
		return out
	}}, true
}

// presentedFilesCall reads a delivery call whose `files` entries each name a
// path.
func presentedFilesCall(args map[string]any) (SharedToolCall, bool) {
	files, ok := args["files"].([]any)
	if !ok {
		return SharedToolCall{}, false
	}
	entries := make([]map[string]any, 0, len(files))
	paths := make([]string, 0, len(files))
	for _, file := range files {
		entry, ok := asRecordValue(file)
		if !ok {
			return SharedToolCall{}, false
		}
		path, ok := entry["path"].(string)
		if !ok || path == "" {
			return SharedToolCall{}, false
		}
		entries = append(entries, entry)
		paths = append(paths, path)
	}
	return SharedToolCall{Paths: paths, Rewrite: func(canonical []string) map[string]any {
		out := cloneRecord(args)
		rewritten := make([]any, 0, len(entries))
		for index, file := range entries {
			copied := cloneRecord(file)
			copied["path"] = canonical[index]
			rewritten = append(rewritten, copied)
		}
		out["files"] = rewritten
		return out
	}}, true
}

// noFileCall reads a call the tool declares has no filesystem effect.
func noFileCall(args map[string]any) (SharedToolCall, bool) {
	return SharedToolCall{Paths: []string{}, Rewrite: func([]string) map[string]any { return args }}, true
}

// SharedToolProfiles lists every tool the shared surface admits, in the order
// replacements are installed.
var SharedToolProfiles = []SharedToolProfile{
	{Name: "read", Tier: SharedToolTierView, Call: filePathCall},
	{Name: "read_image", Tier: SharedToolTierView, Call: filePathCall},
	{Name: "glob", Tier: SharedToolTierView, DefaultsToWorkspace: true, Call: searchPathCall},
	{Name: "grep", Tier: SharedToolTierView, DefaultsToWorkspace: true, Call: searchPathCall},
	{Name: "present", Tier: SharedToolTierView, Call: presentedFilesCall},
	{Name: "todo_write", Tier: SharedToolTierView, NoFileEffect: true, Call: noFileCall},
	{Name: "skill", Tier: SharedToolTierView, NoFileEffect: true, Call: noFileCall},
	{Name: "web_search", Tier: SharedToolTierView, NoFileEffect: true, Call: noFileCall},
	{Name: "web_fetch", Tier: SharedToolTierView, NoFileEffect: true, Call: noFileCall},
	// The PTC transport declares no path of its own: the program runs under the
	// owner's standing file policy, and every nested call is a separate
	// execution this same guard and replacement set judge.
	{Name: RunCodeName, Tier: SharedToolTierView, NoFileEffect: true, Call: noFileCall},
	{Name: "edit", Tier: SharedToolTierWrite, Call: filePathCall},
	{Name: "write", Tier: SharedToolTierWrite, Call: filePathCall},
}

// SharedToolProfileOf looks up one tool on the shared surface.
func SharedToolProfileOf(name string) *SharedToolProfile {
	for index := range SharedToolProfiles {
		if SharedToolProfiles[index].Name == name {
			return &SharedToolProfiles[index]
		}
	}
	return nil
}

// SharedToolNames lists the names the shared surface admits at one tier.
func SharedToolNames(tier SharedToolTier) []string {
	names := []string{}
	for _, profile := range SharedToolProfiles {
		if profile.Tier == SharedToolTierView || tier == SharedToolTierWrite {
			names = append(names, profile.Name)
		}
	}
	return names
}

// DescribeSharedTool describes one call for an enforcement guard.
func DescribeSharedTool(name string, args any) SharedToolPaths {
	profile := SharedToolProfileOf(name)
	if profile == nil {
		return SharedToolPaths{}
	}
	if profile.NoFileEffect {
		return SharedToolPaths{Paths: []string{}, NoFileEffect: true, Known: true}
	}
	input, ok := asRecordValue(args)
	if !ok {
		return SharedToolPaths{}
	}
	call, ok := profile.Call(input)
	if !ok {
		return SharedToolPaths{}
	}
	return SharedToolPaths{Paths: call.Paths, NoFileEffect: false, Known: true}
}

// WithDefaultSearchRoot supplies the granted workspace as the search root of a
// call that omitted its path.
func WithDefaultSearchRoot(described SharedToolPaths, name, workspace string) SharedToolPaths {
	profile := SharedToolProfileOf(name)
	if profile == nil || !profile.DefaultsToWorkspace || !described.Known || len(described.Paths) > 0 {
		return described
	}
	return SharedToolPaths{Paths: []string{workspace}, NoFileEffect: false, Known: true}
}

// asRecordValue reports whether one decoded JSON value is a plain record.
func asRecordValue(value any) (map[string]any, bool) {
	record, ok := value.(map[string]any)
	return record, ok
}

// cloneRecord copies one argument record so a rewrite never mutates the
// caller's value.
func cloneRecord(record map[string]any) map[string]any {
	out := make(map[string]any, len(record))
	for key, value := range record {
		out[key] = value
	}
	return out
}

// decodeArguments decodes one call's raw arguments as a record; ok is false
// when they are not a JSON object.
func decodeArguments(raw json.RawMessage) (map[string]any, bool) {
	if len(raw) == 0 {
		return map[string]any{}, true
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, false
	}
	return asRecordValue(value)
}
