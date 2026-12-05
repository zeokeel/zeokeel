// Port of vendor/loader/src/config/diff.ts (@deepseek-ai/cordis-plugin-loader):
// `equalExceptVolatile`, which compares two raw plugin configs using schema
// metadata without executing config hooks, expressions or validators.
package loader

import (
	cordis "github.com/zeokeel/zeokeel-kernel"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// isRecord is DSH's `isRecord`: a plain object that is not a serialized
// expression node. A map whose `__jsExpr` key holds a string is an expression
// node too (DSH `isJsExpr` duck-types the marker), so a parent expression edit
// compares raw even when a volatile field is named `__jsExpr`.
func isRecord(value any) bool {
	if IsJsExpr(value) {
		return false
	}
	m, ok := asMap(value)
	if !ok {
		return false
	}
	if _, expr := m["__jsExpr"].(string); expr {
		return false
	}
	return true
}

func equalAt(a, b any, schema *schemastery.Schema, ancestors map[*schemastery.Schema]bool) bool {
	if schema == nil {
		// DSH: "an absent schema compares everything raw".
		return DeepEqual(a, b)
	}
	if schema.Meta() != nil && schema.Meta().Volatile() {
		return true
	}
	if schema.Type != "object" || schema.Dict == nil || ancestors[schema] {
		return DeepEqual(a, b)
	}
	left, right := a, b
	if left == nil {
		left = schema.Meta().Default()
	}
	if right == nil {
		right = schema.Meta().Default()
	}
	leftMap, leftOK := asMap(left)
	rightMap, rightOK := asMap(right)
	if !isRecord(left) || !isRecord(right) || !leftOK || !rightOK {
		return DeepEqual(left, right)
	}
	ancestors[schema] = true
	defer delete(ancestors, schema)
	keys := make(map[string]bool, len(leftMap)+len(rightMap))
	for key := range leftMap {
		keys[key] = true
	}
	for key := range rightMap {
		keys[key] = true
	}
	for key := range keys {
		if !equalAt(leftMap[key], rightMap[key], schema.Dict[key], ancestors) {
			return false
		}
	}
	return true
}

// EqualExceptVolatile compares two raw configs, treating schema-declared
// volatile fields at fixed object paths as equal and absent objects as their
// schema default. Schema back-edges, expressions, unknown fields and opaque
// values keep strict raw equality; an absent or non-Schemastery schema
// compares everything raw.
//
// It never evaluates expressions, validates config or modifies its inputs, so
// a volatile-only change can be told apart from an ordinary one before any
// config hook runs (DSH `equalExceptVolatile`).
func EqualExceptVolatile(previous, next any, schema cordis.ConfigSchema) bool {
	typed, ok := schema.(*schemastery.Schema)
	if !ok {
		return DeepEqual(previous, next)
	}
	return equalAt(previous, next, typed, map[*schemastery.Schema]bool{})
}
