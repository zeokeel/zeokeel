// Port of DSH packages/fs/tool-fs/src/apply-patch-presentation.ts.
//
// Pure patch call previews and known applied diff metadata for Host and Web
// replay.

package toolfs

import (
	"errors"
	"fmt"
	"strings"

	"github.com/zeokeel/zeokeel/packages/core/tools"
	fspatch "github.com/zeokeel/zeokeel/packages/fs/fs-patch"
)

// PresentPatchCall previews the requested operations without resolving paths
// or reading the filesystem; nil when the syntax is invalid. A deletion has
// no diff text and appears only among the locations.
func PresentPatchCall(patch string) tools.ToolCallView {
	operations, err := fspatch.ParsePatch(patch)
	if err != nil {
		var parseErr *fspatch.PatchParseError
		if !errors.As(err, &parseErr) {
			panic(err)
		}
		return nil
	}
	diffs := []tools.FileDiff{}
	paths := []string{}
	seen := map[string]bool{}
	addPath := func(path string) {
		if !seen[path] {
			seen[path] = true
			paths = append(paths, path)
		}
	}
	for _, operation := range operations {
		switch operation.Kind {
		case fspatch.KindAdd:
			diffs = append(diffs, tools.FileDiff{Path: operation.Path, OldText: nil, NewText: operation.Content})
		case fspatch.KindUpdate:
			oldLines, newLines := []string{}, []string{}
			for _, hunk := range operation.Hunks {
				oldLines = append(oldLines, hunk.OldLines...)
				newLines = append(newLines, hunk.NewLines...)
			}
			var oldText *string
			if joined := strings.Join(oldLines, "\n"); joined != "" {
				oldText = &joined
			}
			diffs = append(diffs, tools.FileDiff{Path: operation.Path, OldText: oldText, NewText: strings.Join(newLines, "\n")})
		}
		addPath(operation.Path)
		if operation.Kind == fspatch.KindUpdate && operation.MoveTo != nil {
			addPath(*operation.MoveTo)
		}
	}
	noun := "files"
	if len(paths) == 1 {
		noun = "file"
	}
	locations := make([]tools.FileLocation, len(paths))
	for i, path := range paths {
		locations[i] = tools.FileLocation{Path: path}
	}
	return tools.DiffCallView{Title: fmt.Sprintf("Apply patch (%d %s)", len(paths), noun), Diffs: diffs, Locations: locations}
}

// PresentPatchResult presents applied metadata; failed or missing metadata
// uses generic result rendering.
func PresentPatchResult(result tools.ToolResult) tools.ToolResultView {
	if result.IsError {
		return nil
	}
	diffs := DiffsFromMeta(result.Meta)
	if diffs == nil {
		return nil
	}
	title := "Apply patch"
	if StoppedFromMeta(result.Meta) {
		title = "Apply patch (stopped)"
	}
	return tools.DiffResultView{Title: title, Diffs: diffs}
}
