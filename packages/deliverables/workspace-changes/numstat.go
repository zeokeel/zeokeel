// Port of DSH packages/deliverables/workspace-changes/src/numstat.ts: parsing
// of `git diff-tree --numstat -z` output.

package workspacechanges

import (
	"errors"
	"strconv"
	"strings"
)

// NumstatEntry is one `--numstat` record; paths are slash-separated and
// relative to the repository root.
type NumstatEntry struct {
	Path string `json:"path"`
	// OldPath is the path before a detected rename ("" = kept its path).
	OldPath string `json:"oldPath,omitempty"`
	Added   int    `json:"added"`
	Deleted int    `json:"deleted"`
	Binary  bool   `json:"binary"`
}

// jsNumber is JavaScript `Number(text)` for the decimal counts git prints
// (NaN maps to 0, which numstat never emits).
func jsNumber(text string) int {
	value, err := strconv.Atoi(strings.TrimSpace(text))
	if err != nil {
		return 0
	}
	return value
}

// ParseNumstat parses NUL-terminated numstat records. A rename record carries
// an empty path followed by the old and new paths. It fails when a record is
// malformed, which indicates truncated output.
func ParseNumstat(output string) ([]NumstatEntry, error) {
	queue := strings.Split(output, "\x00")
	if queue[len(queue)-1] != "" {
		return nil, errors.New("numstat output is not NUL-terminated")
	}
	queue = queue[:len(queue)-1]
	entries := []NumstatEntry{}
	for len(queue) > 0 {
		record := queue[0]
		queue = queue[1:]
		// Only the first two tabs separate fields; a file name keeps its own tabs.
		first := strings.IndexByte(record, '\t')
		second := -1
		if first >= 0 {
			if next := strings.IndexByte(record[first+1:], '\t'); next >= 0 {
				second = first + 1 + next
			}
		}
		if second < 0 {
			return nil, errors.New("malformed numstat record: " + record)
		}
		added := record[:first]
		deleted := record[first+1 : second]
		target := record[second+1:]
		oldPath := ""
		if target == "" {
			if len(queue) < 2 {
				return nil, errors.New("malformed numstat rename record")
			}
			oldPath, target = queue[0], queue[1]
			queue = queue[2:]
		}
		binary := added == "-"
		entry := NumstatEntry{Path: target, OldPath: oldPath, Binary: binary}
		if !binary {
			entry.Added = jsNumber(added)
			entry.Deleted = jsNumber(deleted)
		}
		entries = append(entries, entry)
	}
	return entries, nil
}
