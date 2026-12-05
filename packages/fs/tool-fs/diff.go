// Port of DSH packages/fs/tool-fs/src/diff.ts.
//
// Result-time contextual diff presentation for write and edit. Storage
// returns before/after text; this model-facing layer derives one
// three-line-context card per applied hunk.

package toolfs

import (
	"encoding/json"
	"strings"

	"github.com/zeokeel/zeokeel/packages/core/tools"
)

// DIFF_CONTEXT is the number of context lines shown on each side of an
// applied hunk.
const DIFF_CONTEXT = 3

// FsDiffMeta is the `write`/`edit` tools' private `tool/result` meta payload.
type FsDiffMeta struct {
	Diffs     []tools.FileDiff `json:"diffs"`
	Operation string           `json:"operation,omitempty"`
}

// ComputeHunkDiffs computes one FileDiff per hunk between before and after,
// each carrying the applied change plus DIFF_CONTEXT context lines. Pure
// insertions use a nil OldText, no-newline markers are omitted, and
// scattered replacements remain separate hunks.
func ComputeHunkDiffs(path, before, after string) []tools.FileDiff {
	diffs := []tools.FileDiff{}
	for _, hunk := range jsdiffStructuredPatch(before, after, DIFF_CONTEXT) {
		oldLines := []string{}
		newLines := []string{}
		for _, line := range hunk.lines {
			if strings.HasPrefix(line, "\\") {
				continue
			}
			text := line[1:]
			switch {
			case strings.HasPrefix(line, "-"):
				oldLines = append(oldLines, text)
			case strings.HasPrefix(line, "+"):
				newLines = append(newLines, text)
			default:
				oldLines = append(oldLines, text)
				newLines = append(newLines, text)
			}
		}
		var oldText *string
		if len(oldLines) > 0 {
			joined := strings.Join(oldLines, "\n")
			oldText = &joined
		}
		diffs = append(diffs, tools.FileDiff{Path: path, OldText: oldText, NewText: strings.Join(newLines, "\n")})
	}
	return diffs
}

// metaObject decodes opaque meta as a JSON object; ok=false for absent,
// non-object, or array meta.
func metaObject(meta json.RawMessage) (map[string]json.RawMessage, bool) {
	if len(meta) == 0 {
		return nil, false
	}
	trimmed := strings.TrimSpace(string(meta))
	if !strings.HasPrefix(trimmed, "{") {
		return nil, false
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(meta, &object); err != nil {
		return nil, false
	}
	return object, true
}

// jsonString decodes a JSON string value.
func jsonString(raw json.RawMessage) (string, bool) {
	trimmed := strings.TrimSpace(string(raw))
	if !strings.HasPrefix(trimmed, `"`) {
		return "", false
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", false
	}
	return value, true
}

func isJSONNull(raw json.RawMessage) bool {
	return strings.TrimSpace(string(raw)) == "null"
}

// fileDiffFromJSON narrows one opaque entry to a FileDiff.
func fileDiffFromJSON(raw json.RawMessage) (tools.FileDiff, bool) {
	object, ok := metaObject(raw)
	if !ok {
		return tools.FileDiff{}, false
	}
	path, ok := jsonString(object["path"])
	if !ok {
		return tools.FileDiff{}, false
	}
	newText, ok := jsonString(object["newText"])
	if !ok {
		return tools.FileDiff{}, false
	}
	oldRaw, present := object["oldText"]
	if !present {
		return tools.FileDiff{}, false
	}
	diff := tools.FileDiff{Path: path, NewText: newText}
	if !isJSONNull(oldRaw) {
		oldText, ok := jsonString(oldRaw)
		if !ok {
			return tools.FileDiff{}, false
		}
		diff.OldText = &oldText
	}
	return diff, true
}

// DiffsFromMeta narrows opaque live or replayed result metadata to non-empty
// file diffs; nil for absent or malformed data.
func DiffsFromMeta(meta json.RawMessage) []tools.FileDiff {
	object, ok := metaObject(meta)
	if !ok {
		return nil
	}
	raw, ok := object["diffs"]
	if !ok || !strings.HasPrefix(strings.TrimSpace(string(raw)), "[") {
		return nil
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil || len(entries) == 0 {
		return nil
	}
	diffs := make([]tools.FileDiff, 0, len(entries))
	for _, entry := range entries {
		diff, ok := fileDiffFromJSON(entry)
		if !ok {
			return nil
		}
		diffs = append(diffs, diff)
	}
	return diffs
}

// StoppedFromMeta narrows the patch tool's optional stopped flag: true only
// for an explicit `stopped: true`.
func StoppedFromMeta(meta json.RawMessage) bool {
	object, ok := metaObject(meta)
	if !ok {
		return false
	}
	return strings.TrimSpace(string(object["stopped"])) == "true"
}

// PathFromMeta reads the operation's file path even when the applied diff is
// empty; "" for old or malformed metadata.
func PathFromMeta(meta json.RawMessage) string {
	object, ok := metaObject(meta)
	if !ok {
		return ""
	}
	path, ok := jsonString(object["path"])
	if !ok {
		return ""
	}
	return path
}
