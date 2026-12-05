// Port of DSH packages/preset/agent-preset-registry/src/definition.ts:
// declarative preset configuration and entry-list validation.

package agentpresetregistry

import (
	"strconv"

	"github.com/zeokeel/zeokeel/third_party/loader"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// PresetDefinition is the identity, display fields and child Cordis plugins
// of one preset.
type PresetDefinition struct {
	ID          string
	Name        *string
	Description *string
	Order       *float64
	// Plugins is the declared Loader entry list as parsed (raw rows, `!!js`
	// nodes kept as loader.JsExpr).
	Plugins any
}

// asRow reads one parsed entry-list row as a map.
func asRow(value any) (map[string]any, bool) {
	switch row := value.(type) {
	case map[string]any:
		return row, row != nil
	case loader.EntryOptions:
		return map[string]any(row), row != nil
	case *sf.Object:
		// A plugin row inside an ordered config object (D12): read it through
		// its members.
		return sf.Members(row)
	}
	return nil, false
}

// asList reads a parsed entry list.
func asList(value any) ([]any, bool) {
	switch list := value.(type) {
	case []any:
		return list, true
	case []map[string]any:
		out := make([]any, len(list))
		for i, row := range list {
			out[i] = row
		}
		return out, true
	case []loader.EntryOptions:
		out := make([]any, len(list))
		for i, row := range list {
			out[i] = row
		}
		return out, true
	}
	return nil, false
}

// EntryListProblem validates a parsed Cordis entry list, including nested
// groups: it returns the first invalid row's diagnostic, or ok=false when
// the list is valid.
func EntryListProblem(rows any) (string, bool) {
	return entryListProblem(rows, "")
}

func entryListProblem(rows any, at string) (string, bool) {
	list, ok := asList(rows)
	if !ok {
		if at == "" {
			return "the composition must be a top-level list of plugin rows", true
		}
		return "group " + at + " must hold a list of plugin rows", true
	}
	for index, value := range list {
		label := "row " + strconv.Itoa(index+1)
		if at != "" {
			label = at + " " + label
		}
		row, ok := asRow(value)
		if !ok {
			return label + ` is not a plugin row (expected a map with a "name")`, true
		}
		if name, ok := row["name"].(string); !ok || name == "" {
			return label + ` names no plugin (a "name" string is required)`, true
		}
		if row["group"] == true {
			if problem, found := entryListProblem(row["config"], label); found {
				return problem, true
			}
		}
	}
	return "", false
}
