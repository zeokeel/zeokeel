// Port of vendor/loader/src/config/utils.ts (@deepseek-ai/cordis-plugin-loader).
//
// `evaluate` is replaced by the whitelist interpreter in evaluate.go.
package loader

import (
	"fmt"
	"strings"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// JsExpr is a serialized JavaScript expression produced by the include YAML
// `!!js` tag (DSH `{ __jsExpr: string }`).
type JsExpr struct {
	Expr string
}

// IsJsExpr reports whether a value is a serialized loader JavaScript expression.
func IsJsExpr(value any) bool {
	switch value.(type) {
	case JsExpr, *JsExpr:
		return true
	}
	return false
}

func jsExprOf(value any) (string, bool) {
	switch x := value.(type) {
	case JsExpr:
		return x.Expr, true
	case *JsExpr:
		if x != nil {
			return x.Expr, true
		}
	}
	return "", false
}

// Interpolate recursively replaces YAML `!!js` expression nodes with evaluated values.
//
// The input is not modified. An `undefined` result drops its object key (the
// Go analogue of a JS property holding `undefined`) and is nil elsewhere.
func Interpolate(env *Env, value any) (any, error) {
	if expr, ok := jsExprOf(value); ok {
		v, err := Evaluate(env, expr)
		if err != nil {
			return nil, err
		}
		return exportValue(v), nil
	}
	switch x := value.(type) {
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			v, err := Interpolate(env, item)
			if err != nil {
				return nil, err
			}
			out[i] = v
		}
		return out, nil
	}
	if object, ok := orderedObjectOf(value); ok {
		// An ordered config object keeps its member order: a later member may
		// name an earlier one in a tool or preset table (D12).
		out := sf.NewObject()
		var failure error
		object.Range(func(key string, item sf.Value) bool {
			if expr, ok := jsExprOf(item); ok {
				v, err := Evaluate(env, expr)
				if err != nil {
					failure = err
					return false
				}
				if v != Undefined {
					out.Set(key, exportValue(v))
				}
				return true
			}
			v, err := Interpolate(env, item)
			if err != nil {
				failure = err
				return false
			}
			out.Set(key, v)
			return true
		})
		if failure != nil {
			return nil, failure
		}
		return out, nil
	}
	if m, ok := asMap(value); ok {
		out := make(map[string]any, len(m))
		for k, item := range m {
			if expr, ok := jsExprOf(item); ok {
				v, err := Evaluate(env, expr)
				if err != nil {
					return nil, err
				}
				if v == Undefined {
					continue
				}
				out[k] = exportValue(v)
				continue
			}
			v, err := Interpolate(env, item)
			if err != nil {
				return nil, err
			}
			out[k] = v
		}
		return out, nil
	}
	return value, nil
}

// exportValue turns an expression result into a plain config value.
func exportValue(v any) any {
	switch x := v.(type) {
	case undefinedValue:
		return nil
	case jsFunc, boundMethod:
		return nil
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = exportValue(item)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, item := range x {
			if item == Undefined {
				continue
			}
			out[k] = exportValue(item)
		}
		return out
	}
	return v
}

// SourceLocation is the source position of a config value: 1-based.
type SourceLocation struct {
	// Filename is the path of the config file that writes the value.
	Filename string
	Line     int
	Column   int
}

// FormatLocation formats a source position as `file:line:column`.
func FormatLocation(location SourceLocation) string {
	return fmt.Sprintf("%s:%d:%d", location.Filename, location.Line, location.Column)
}

// FormatIssue formats one validation issue as an indented list item.
func FormatIssue(message string, location *SourceLocation, path string) string {
	var where []string
	if path != "" {
		where = append(where, path)
	}
	if location != nil {
		where = append(where, FormatLocation(*location))
	}
	if len(where) > 0 {
		return fmt.Sprintf("  - %s (at %s)", message, strings.Join(where, ", "))
	}
	return "  - " + message
}

// Issue is one rejected entry option.
type Issue struct {
	Message string
	// Path from the entry options to the rejected value; empty for the entry itself.
	Path []any
}

// Locate maps an option path to the source position that writes it.
type Locate func(path []any) *SourceLocation

func joinPath(path []any) string {
	parts := make([]string, len(path))
	for i, p := range path {
		parts[i] = fmt.Sprint(p)
	}
	return strings.Join(parts, ".")
}

// FormatIssues formats a titled list of validation issues.
func FormatIssues(title string, issues []Issue, locate Locate) string {
	lines := make([]string, len(issues))
	for i, issue := range issues {
		var location *SourceLocation
		if locate != nil {
			location = locate(issue.Path)
		}
		lines[i] = FormatIssue(issue.Message, location, joinPath(issue.Path))
	}
	return title + ":\n" + strings.Join(lines, "\n")
}

// EntryValidationError is entry options rejected by ValidateOptions; Issues lists every rejected option.
type EntryValidationError struct {
	Issues  []Issue
	message string
}

// NewEntryValidationError builds the error with DSH's message.
func NewEntryValidationError(issues []Issue) *EntryValidationError {
	return &EntryValidationError{Issues: issues, message: FormatIssues("invalid entry options", issues, nil)}
}

func (e *EntryValidationError) Error() string { return e.message }

// only `disabled` takes an expression
func isPlainObject(value any) bool {
	if value == nil || IsJsExpr(value) {
		return false
	}
	_, ok := asMap(value)
	return ok
}

// ValidateOptions checks entry options before an entry is created or updated.
// Explicit ids may contain `sep`. With deep, the entries of a group's `config`
// are checked too. It returns every issue found; empty when the options are valid.
func ValidateOptions(options any, sep string, deep bool) []Issue {
	_ = sep // kept for the upstream signature
	if !isPlainObject(options) {
		return []Issue{{Message: "entry must be an object", Path: []any{}}}
	}
	opts, _ := asMap(options)
	var issues []Issue
	check := func(key, expected string, valid func(value any) bool, required bool) {
		value, ok := opts[key]
		if !ok || value == nil {
			if required {
				issues = append(issues, Issue{Message: key + " is required", Path: []any{key}})
			}
		} else if !valid(value) {
			issues = append(issues, Issue{Message: key + " must be " + expected, Path: []any{key}})
		}
	}
	isString := func(v any) bool { _, ok := v.(string); return ok }
	isBool := func(v any) bool { _, ok := v.(bool); return ok }
	isArray := func(v any) bool { _, ok := asSlice(v); return ok }

	check("id", "a string", isString, false)
	check("name", "a string", isString, true)
	check("group", "a boolean", isBool, false)
	check("disabled", "a boolean", func(v any) bool { return isBool(v) || IsJsExpr(v) }, false)
	// a group's config is its entry list
	isGroup := opts["group"] == true
	if isGroup {
		check("config", "an array", isArray, true)
	}

	check("inject", "an array or an object", func(v any) bool { return isArray(v) || isPlainObject(v) }, false)
	if list, ok := asSlice(opts["inject"]); ok {
		for index, name := range list {
			if _, ok := name.(string); ok {
				continue
			}
			issues = append(issues, Issue{Message: fmt.Sprintf("inject.%d must be a string", index), Path: []any{"inject", index}})
		}
	}
	check("intercept", "an object", isPlainObject, false)
	check("isolate", "an object", isPlainObject, false)
	if isolate, ok := opts["isolate"]; ok && isPlainObject(isolate) {
		m, _ := asMap(isolate)
		for _, name := range sortedKeys(m) {
			label := m[name]
			if label == true || isString(label) {
				continue
			}
			issues = append(issues, Issue{Message: fmt.Sprintf("isolate.%s must be true or a string", name), Path: []any{"isolate", name}})
		}
	}
	// from a source, each entry is checked as its group creates it
	if deep && isGroup {
		if children, ok := asSlice(opts["config"]); ok {
			for index, child := range children {
				for _, issue := range ValidateOptions(child, sep, true) {
					issues = append(issues, Issue{Message: issue.Message, Path: append([]any{"config", index}, issue.Path...)})
				}
			}
		}
	}
	return issues
}
