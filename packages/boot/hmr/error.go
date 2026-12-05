// Port of DSH packages/boot/hmr/src/error.ts.

package hmr

import (
	"fmt"
	"os"

	cordis "github.com/zeokeel/zeokeel-kernel"

	vendorhmr "github.com/zeokeel/zeokeel/third_party/hmr"
)

// isBuildFailure is DSH's strict check: an object whose `errors` array holds
// only objects with a string `text`.
func isBuildFailure(e any) bool {
	object, ok := e.(map[string]any)
	if !ok {
		return false
	}
	list, ok := object["errors"].([]any)
	if !ok {
		return false
	}
	for _, item := range list {
		entry, ok := item.(map[string]any)
		if !ok {
			return false
		}
		if _, ok := entry["text"].(string); !ok {
			return false
		}
	}
	return true
}

// HandleError logs HMR build failures with code frames when source locations
// are available; any other failure is logged as is.
func HandleError(ctx cordis.Context, e any) {
	logger := ctx.Logger()
	if !isBuildFailure(e) {
		logger.Warn(vendorhmr.Describe(e), nil)
		return
	}
	for _, item := range e.(map[string]any)["errors"].([]any) {
		entry := item.(map[string]any)
		text := entry["text"].(string)
		location, ok := entry["location"].(map[string]any)
		if !ok {
			logger.Warn(text, nil)
			continue
		}
		file := vendorhmr.Describe(location["file"])
		line, column := number(location["line"]), number(location["column"])
		source, err := os.ReadFile(file)
		if err != nil {
			logger.Warn(err.Error(), nil)
			continue
		}
		logger.Warn(fmt.Sprintf("File: %s:%d:%d\n", file, line, column)+vendorhmr.CodeFrame(string(source), line, column, text), nil)
	}
}

func number(value any) int {
	switch v := value.(type) {
	case float64:
		return int(v)
	case int:
		return v
	}
	return 0
}
