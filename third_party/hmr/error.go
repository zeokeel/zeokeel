// Port of DSH vendor/hmr/src/error.ts.
//
// The failure is a JSON-shaped value (DSH duck-types esbuild's BuildFailure);
// code frames follow @babel/code-frame's plain (uncoloured) layout.

package hmr

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// isBuildFailure is DSH's vendored check: `errors` is an array whose every
// element has a truthy `text`.
func isBuildFailure(e any) ([]any, bool) {
	object, ok := e.(map[string]any)
	if !ok {
		return nil, false
	}
	list, ok := object["errors"].([]any)
	if !ok {
		return nil, false
	}
	for _, item := range list {
		entry, ok := item.(map[string]any)
		if !ok || !truthy(entry["text"]) {
			return nil, false
		}
	}
	return list, true
}

func truthy(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		return v != ""
	case float64:
		return v != 0
	case int:
		return v != 0
	}
	return true
}

// HandleError logs HMR build failures with code frames when source locations
// are available; any other failure is logged as is.
func HandleError(ctx cordis.Context, e any) {
	logger := ctx.Logger()
	list, ok := isBuildFailure(e)
	if !ok {
		logger.Warn(Describe(e), nil)
		return
	}
	for _, item := range list {
		entry := item.(map[string]any)
		text := Describe(entry["text"])
		location, ok := entry["location"].(map[string]any)
		if !ok || !truthy(entry["location"]) {
			logger.Warn(text, nil)
			continue
		}
		file := Describe(location["file"])
		line, column := intOf(location["line"]), intOf(location["column"])
		source, err := os.ReadFile(file)
		if err != nil {
			logger.Warn(Describe(err), nil)
			continue
		}
		formatted := CodeFrame(string(source), line, column, text)
		logger.Warn(fmt.Sprintf("File: %s:%d:%d\n", file, line, column)+formatted, nil)
	}
}

// Describe renders a logged value (DSH passes the value to the logger, which
// formats it with `%o`).
func Describe(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case error:
		return v.Error()
	case nil:
		return "null"
	}
	return fmt.Sprint(value)
}

func intOf(value any) int {
	switch v := value.(type) {
	case float64:
		return int(v)
	case int:
		return v
	case int64:
		return int(v)
	}
	return 0
}

// CodeFrame is @babel/code-frame `codeFrameColumns(source, {start: {line,
// column}}, {message})` without highlighting: two lines above, three below,
// `>` on the marked line and a `^` marker under the column.
func CodeFrame(source string, line, column int, message string) string {
	lines := strings.Split(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(source), "\n")
	start := max(line-3, 0)
	end := min(line+3, len(lines))
	if line < 1 || line > len(lines) {
		start, end = 0, 0
	}
	width := len(strconv.Itoa(end))
	var out []string
	for index := start; index < end; index++ {
		number := index + 1
		gutter := fmt.Sprintf(" %*d |", width, number)
		text := lines[index]
		if number == line {
			row := ">" + gutter
			if text != "" {
				row += " " + text
			}
			out = append(out, row)
			marker := " " + strings.Repeat(" ", len(gutter)-1) + "|"
			padding := ""
			count := 0
			for _, r := range text {
				if count >= column-1 {
					break
				}
				count++
				if r == '\t' {
					padding += "\t"
				} else {
					padding += " "
				}
			}
			marker += " " + padding + "^"
			if message != "" {
				marker += " " + message
			}
			out = append(out, marker)
			continue
		}
		row := " " + gutter
		if text != "" {
			row += " " + text
		}
		out = append(out, row)
	}
	if line < 1 || line > len(lines) {
		return message
	}
	return strings.Join(out, "\n")
}
