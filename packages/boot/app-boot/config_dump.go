// Port of DSH packages/boot/app-boot/src/index.ts `renderConfigDump`
// (with `groupedDump`) and its `ConfigDumpLayer`: compose a profile's patch
// layers online — without booting and without evaluating `!!js` — and print
// the result as one loadable YAML document whose sections name the file that
// contributed the rows and the layers that patched them.
//
// DEVIATION (PARITY.md): DSH stringifies with eemeli `yaml.stringify`
// (singleQuote, lineWidth 80) over JavaScript objects whose insertion order is
// the source order. Go's Loader entry maps are unordered, so this port renders
// mapping keys in a fixed canonical order: entry keys as `id`, `name`,
// `group`, `isolate`, `disabled`, `config`, then the rest alphabetically, and
// config-object keys alphabetically. The document parses to the same value
// boot would mount, but rows whose source key order differed from that order
// print differently. Plain scalars are never folded (DSH wraps at 80 columns
// only when a value contains spaces).

package appboot

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/third_party/include"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// ConfigDumpLayer is one overlay patch list with the source label printed in
// dump comments: a file basename for a bundle, an absolute path for a profile
// layer or `--patch` overlay.
type ConfigDumpLayer struct {
	// Label is the source name shown in dump comments.
	Label string
	// Patches is the layer's patches, from LoadOverlayPatches / LoadOptionalPatches.
	Patches []include.PatchOptions
}

// entryKeyOrder is the order entry keys print in (see the file comment).
var entryKeyOrder = []string{"id", "name", "group", "isolate", "disabled", "config"}

// RenderConfigDump composes the configured entry list: parse the base config
// file with the include's entry-list dialect, apply every layer's patches as
// ONE flattened list through the include's own patch algorithm — the same call
// boot makes, so patch-visibility cases compose identically — then render the
// result as YAML in the same dialect (`!!js` expressions print verbatim,
// unevaluated).
//
// Every run of rows from the same file and patch layers is preceded by a
// `# ==` comment naming the file that contributed the rows and any layers that
// patched them, so the output stays a loadable YAML document while showing
// which section comes from which file. A patch that matches no row is reported
// through warn, mirroring the Loader's boot-time warning.
func RenderConfigDump(
	binName, absoluteConfigPath string,
	layers []ConfigDumpLayer,
	warn func(line string),
) (string, error) {
	if warn == nil {
		warn = stderrWarn
	}
	content, err := os.ReadFile(absoluteConfigPath)
	if err != nil {
		return "", fmt.Errorf("%s: failed to read config %s: %v", binName, absoluteConfigPath, err)
	}
	parsed, parseErr := include.ParseEntryYAML(string(content))
	if parseErr != nil {
		return "", fmt.Errorf("%s: failed to parse config %s: %v", binName, absoluteConfigPath, parseErr)
	}
	if parsed == nil {
		parsed = []any{}
	}
	list, ok := loader.AsSlice(parsed)
	if !ok {
		return "", fmt.Errorf("%s: config %s must be a top-level YAML array of entries", binName, absoluteConfigPath)
	}
	base := make([]loader.EntryOptions, 0, len(list))
	for _, item := range list {
		options, ok := loader.ToEntryOptions(item)
		if !ok {
			return "", fmt.Errorf("%s: config %s must be a top-level YAML array of entries", binName, absoluteConfigPath)
		}
		base = append(base, options)
	}
	baseLabel := filepath.Base(absoluteConfigPath)
	// snapshot_k is ONE application of layers 1..k flattened, using the exact
	// arguments boot passes for that prefix. The include writes the ids it
	// generates for anonymous children of a replaced group config onto those
	// patch entries, so one full composition assigns them first and every
	// prefix reuses them.
	patches := make([]include.PatchOptions, 0, len(layers))
	for _, layer := range layers {
		patches = append(patches, clonePatches(layer.Patches)...)
	}
	assignGeneratedIDs(base, patches)
	ends := make([]int, len(layers))
	for index, layer := range layers {
		ends[index] = len(layer.Patches)
		if index > 0 {
			ends[index] += ends[index-1]
		}
	}
	snapshot := func(count int, warnings *[]string) []loader.EntryOptions {
		prefix := clonePatches(patches[:ends[count-1]])
		return include.ApplyPatches(base, prefix, func(format string, args ...any) {
			*warnings = append(*warnings, include.FormatWarn(format, args...))
		}).Data
	}
	previous := base
	var previousWarnings []string
	origins := make([]entryOrigin, len(base))
	for index := range origins {
		origins[index] = entryOrigin{origin: baseLabel}
	}
	composed := base
	for count := 1; count <= len(layers); count++ {
		layer := layers[count-1]
		var warnings []string
		composed = snapshot(count, &warnings)
		start := len(previousWarnings)
		if start > len(warnings) {
			start = len(warnings)
		}
		for _, line := range warnings[start:] {
			warn(fmt.Sprintf("%s: [%s] %s", binName, layer.Label, line))
		}
		before := make([]string, len(previous))
		for index, entry := range previous {
			before[index] = canonicalJSON(entry)
		}
		for index := range composed {
			if index >= len(before) {
				origins = append(origins, entryOrigin{origin: layer.Label})
			} else if canonicalJSON(composed[index]) != before[index] && index < len(origins) {
				origins[index].patchedBy = append(origins[index].patchedBy, layer.Label)
			}
		}
		previous = composed
		previousWarnings = warnings
	}
	return groupedDump(composed, origins), nil
}

// entryOrigin records which layer contributed a row and which later layers
// changed it.
type entryOrigin struct {
	origin    string
	patchedBy []string
}

// assignGeneratedIDs runs one full composition so the include writes the ids it
// generates for anonymous children of a replaced group config onto the patch
// entries; later prefixes reuse them. Patch entries holding a `config` array get
// a copy of that array so the composition never appends into the caller's list.
func assignGeneratedIDs(base []loader.EntryOptions, patches []include.PatchOptions) {
	run := make([]include.PatchOptions, len(patches))
	for index, patch := range patches {
		copied := make(include.PatchOptions, len(patch))
		for key, value := range patch {
			copied[key] = value
		}
		if children, ok := loader.AsSlice(copied["config"]); ok {
			copied["config"] = append([]any(nil), children...)
		}
		run[index] = copied
	}
	include.ApplyPatches(base, run, nil)
}

// clonePatches deep-clones a patch list (DSH `structuredClone`).
func clonePatches(patches []include.PatchOptions) []include.PatchOptions {
	out := make([]include.PatchOptions, len(patches))
	for index, patch := range patches {
		cloned, _ := loader.Clone(map[string]any(patch)).(map[string]any)
		if cloned == nil {
			cloned = map[string]any{}
		}
		out[index] = include.PatchOptions(cloned)
	}
	return out
}

// canonicalJSON renders an entry for the change comparison.
func canonicalJSON(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprintf("%v", value)
	}
	return string(data)
}

// groupedDump renders the composed rows grouped under one source-and-patches
// comment per contiguous run.
func groupedDump(composed []loader.EntryOptions, origins []entryOrigin) string {
	var lines []string
	currentLabel := ""
	var group []any
	flush := func() {
		if currentLabel == "" || len(group) == 0 {
			return
		}
		lines = append(lines, "# == "+currentLabel)
		lines = append(lines, strings.TrimRight(stringifyEntryYAML(group), " \t\r\n"))
		group = nil
	}
	for index := range composed {
		record := origins[index]
		label := record.origin
		if len(record.patchedBy) > 0 {
			label = record.origin + ", patched by " + strings.Join(record.patchedBy, ", ")
		}
		if label != currentLabel {
			flush()
			currentLabel = label
		}
		group = append(group, map[string]any(composed[index]))
	}
	flush()
	return strings.Join(lines, "\n") + "\n"
}

// stringifyEntryYAML serializes an entry list (or entry fragment) in the
// include's YAML dialect. JavaScript expression nodes are written as `!!js`
// scalars; no anchors or aliases are ever emitted.
func stringifyEntryYAML(value any) string {
	var b strings.Builder
	writeBlock(&b, value, 0, true)
	return b.String()
}

// writeBlock writes value as a block collection at indent. The caller has
// already emitted the `key:` line (or nothing, at the document root).
func writeBlock(b *strings.Builder, value any, indent int, entryList bool) {
	if list, ok := yamlSequence(value); ok {
		if len(list) == 0 {
			b.WriteString(strings.Repeat(" ", indent))
			b.WriteString("[]\n")
			return
		}
		for _, item := range list {
			writeSeqItem(b, item, indent, entryList)
		}
		return
	}
	keys, at, ok := members(value, entryList)
	if !ok {
		b.WriteString(strings.Repeat(" ", indent))
		b.WriteString(scalarOrFlow(value))
		b.WriteString("\n")
		return
	}
	if len(keys) == 0 {
		b.WriteString(strings.Repeat(" ", indent))
		b.WriteString("{}\n")
		return
	}
	for _, key := range keys {
		b.WriteString(strings.Repeat(" ", indent))
		b.WriteString(renderKey(key))
		b.WriteString(":")
		writeBlockValue(b, at(key), indent, entryList && key == "config")
	}
}

// writeSeqItem writes one sequence item; a mapping starts on the `-` line.
func writeSeqItem(b *strings.Builder, item any, indent int, entryList bool) {
	keys, at, isMapping := members(item, entryList)
	if !isMapping || len(keys) == 0 {
		b.WriteString(strings.Repeat(" ", indent))
		b.WriteString("-")
		if isContainer(item) && !emptyContainer(item) {
			b.WriteString("\n")
			writeBlock(b, item, indent+2, entryList)
			return
		}
		b.WriteString(" ")
		b.WriteString(scalarOrFlow(item))
		b.WriteString("\n")
		return
	}
	for index, key := range keys {
		if index == 0 {
			b.WriteString(strings.Repeat(" ", indent))
			b.WriteString("- ")
		} else {
			b.WriteString(strings.Repeat(" ", indent+2))
		}
		b.WriteString(renderKey(key))
		b.WriteString(":")
		writeBlockValue(b, at(key), indent+2, entryList && key == "config")
	}
}

// writeBlockValue writes the part after a `key:` (or `- key:`) colon: an inline
// flow form, or a newline and the nested block indented past the key.
func writeBlockValue(b *strings.Builder, value any, keyIndent int, entryList bool) {
	if !isContainer(value) {
		b.WriteString(" ")
		b.WriteString(scalarOrFlow(value))
		b.WriteString("\n")
		return
	}
	if emptyContainer(value) {
		b.WriteString(" ")
		b.WriteString(emptyContainerText(value))
		b.WriteString("\n")
		return
	}
	b.WriteString("\n")
	writeBlock(b, value, keyIndent+2, entryList)
}

// yamlSequence returns a value as a sequence of items.
func yamlSequence(value any) ([]any, bool) {
	switch typed := value.(type) {
	case []any:
		return typed, true
	case []loader.EntryOptions:
		out := make([]any, len(typed))
		for index, entry := range typed {
			out[index] = map[string]any(entry)
		}
		return out, true
	}
	return nil, false
}

// yamlMapping returns a value as a string-keyed mapping.
func yamlMapping(value any) (map[string]any, bool) {
	switch typed := value.(type) {
	case map[string]any:
		return typed, true
	case loader.EntryOptions:
		return map[string]any(typed), true
	case include.PatchOptions:
		return map[string]any(typed), true
	}
	return nil, false
}

// members returns a mapping's keys in render order and a member lookup. An
// ordered config object renders in its own member order (D12); every other
// mapping keeps the canonical key order below.
func members(value any, entryList bool) ([]string, func(string) any, bool) {
	if ordered, ok := value.(*sf.Object); ok && ordered != nil {
		keys := ordered.Keys()
		return keys, func(key string) any {
			item, _ := ordered.Get(key)
			return item
		}, true
	}
	mapping, ok := yamlMapping(value)
	if !ok {
		return nil, nil, false
	}
	return orderedKeys(mapping, entryList), func(key string) any { return mapping[key] }, true
}

// orderedKeys lists a mapping's keys: entry keys in entryKeyOrder first, then
// everything else alphabetically.
func orderedKeys(mapping map[string]any, entryList bool) []string {
	if !entryList {
		keys := make([]string, 0, len(mapping))
		for key := range mapping {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		return keys
	}
	seen := make(map[string]bool, len(mapping))
	keys := make([]string, 0, len(mapping))
	for _, key := range entryKeyOrder {
		if _, ok := mapping[key]; ok {
			keys = append(keys, key)
			seen[key] = true
		}
	}
	rest := make([]string, 0, len(mapping)-len(keys))
	for key := range mapping {
		if !seen[key] {
			rest = append(rest, key)
		}
	}
	sort.Strings(rest)
	return append(keys, rest...)
}

// isContainer reports whether a value renders as a block collection.
func isContainer(value any) bool {
	switch value.(type) {
	case map[string]any, loader.EntryOptions, include.PatchOptions, []any, []loader.EntryOptions, *sf.Object:
		return true
	}
	return false
}

// emptyContainer reports a zero-length mapping or sequence.
func emptyContainer(value any) bool {
	switch typed := value.(type) {
	case []any:
		return len(typed) == 0
	case []loader.EntryOptions:
		return len(typed) == 0
	case *sf.Object:
		return typed == nil || typed.Len() == 0
	}
	if mapping, ok := yamlMapping(value); ok {
		return len(mapping) == 0
	}
	return false
}

// emptyContainerText is the flow form of an empty collection.
func emptyContainerText(value any) string {
	if _, ok := value.([]any); ok {
		return "[]"
	}
	if _, ok := value.([]loader.EntryOptions); ok {
		return "[]"
	}
	return "{}"
}

// scalarOrFlow renders a scalar, inline collection, or expression.
func scalarOrFlow(value any) string {
	switch typed := value.(type) {
	case nil:
		return "null"
	case bool:
		if typed {
			return "true"
		}
		return "false"
	case string:
		return renderString(typed)
	case float64:
		return renderNumber(typed)
	case float32:
		return renderNumber(float64(typed))
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	case uint64:
		return strconv.FormatUint(typed, 10)
	case loader.JsExpr:
		return "!!js " + typed.Expr
	case *loader.JsExpr:
		if typed == nil {
			return "null"
		}
		return "!!js " + typed.Expr
	case json.Number:
		return string(typed)
	}
	if emptyContainer(value) {
		return emptyContainerText(value)
	}
	return renderString(fmt.Sprintf("%v", value))
}

// renderKey renders a mapping key.
func renderKey(key string) string {
	if plainSafe(key) {
		return key
	}
	return singleQuote(key)
}

// renderNumber writes a number the way a JSON number prints.
func renderNumber(value float64) string {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return singleQuote(strconv.FormatFloat(value, 'g', -1, 64))
	}
	if value == math.Trunc(value) && math.Abs(value) < 1e15 {
		return strconv.FormatInt(int64(value), 10)
	}
	return strconv.FormatFloat(value, 'g', -1, 64)
}

// singleQuote quotes a string with single quotes, doubling embedded ones.
func singleQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

// renderString writes a string scalar: plain when unambiguous, single-quoted
// otherwise, and double-quoted when it holds characters single quotes cannot
// carry literally.
func renderString(value string) string {
	if plainSafe(value) {
		return value
	}
	if strings.ContainsAny(value, "\n\r\t\x00\x1b") {
		return doubleQuote(value)
	}
	return singleQuote(value)
}

// doubleQuote quotes a string with double quotes and YAML escapes.
func doubleQuote(value string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range value {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 || r == 0x7f {
				b.WriteString(fmt.Sprintf(`\x%02x`, r))
				continue
			}
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// leadingOrTrailingSpace reports a string whose plain form would lose edges.
func leadingOrTrailingSpace(value string) bool {
	return value != strings.TrimSpace(value)
}

// plainSafe reports whether a string can be written as a YAML 1.2 core-schema
// plain scalar without changing its value.
func plainSafe(value string) bool {
	if value == "" {
		return false
	}
	if leadingOrTrailingSpace(value) {
		return false
	}
	if strings.ContainsAny(value, "\n\r\t\x00") {
		return false
	}
	if strings.Contains(value, ": ") || strings.Contains(value, " #") || strings.HasSuffix(value, ":") {
		return false
	}
	switch value[0] {
	case '-', '?', ':', ',', '[', ']', '{', '}', '#', '&', '*', '!', '|', '>', '\'', '"', '%', '@', '`':
		return false
	}
	// A plain scalar must not read as a number, boolean, or null.
	switch value {
	case "true", "false", "null", "~", "True", "False", "Null", "TRUE", "FALSE", "NULL":
		return false
	}
	if _, err := strconv.ParseFloat(value, 64); err == nil {
		return false
	}
	if _, err := strconv.ParseInt(value, 0, 64); err == nil {
		return false
	}
	return true
}
