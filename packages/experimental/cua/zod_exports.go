// Exported zod builders for platform providers. DSH providers import `z`
// from zod to declare native-only protocol extensions (for example the
// macOS `native/generate-protocol.ts` traversal budgets and permission
// guide fields) and parse the shared result schemas of
// `@deepseek-ai/dsh-cua/protocol`; Go providers use these constructors over
// this package's zod subset so the generated documents stay byte-identical.

package cua

import (
	"encoding/json"
)

// ZodSchema is one schema node built with this package's zod subset.
type ZodSchema = zodSchema

// ZString is zod `z.string()`.
func ZString() *zString { return zStr() }

// ZNumber is zod `z.number()`.
func ZNumber() *zNumber { return zNum() }

// ZBoolean is zod `z.boolean()`.
func ZBoolean() *zBoolean { return zBool() }

// ZLiteral is zod `z.literal(value)`.
func ZLiteral(value any) *zLiteral { return zLit(value) }

// ZOptional is zod `schema.optional()`.
func ZOptional(inner ZodSchema) *zOptionalSchema { return zOptional(inner) }

// ZRecord is zod `z.record(key, value)`.
func ZRecord(key, value ZodSchema) *zRecordSchema { return zRecord(key, value) }

// ZObject is zod `z.object({...})`, declared as alternating property names
// and schemas in declaration order.
func ZObject(pairs ...any) ZodObject { return zObject(pairs...) }

// ParseZodJSON is zod `schema.parse(JSON.parse(raw))`: the parsed output
// (unknown object keys stripped, defaults applied) re-encoded as JSON, or a
// *ZodError.
func ParseZodJSON(schema ZodSchema, raw []byte) (json.RawMessage, error) {
	parsed, err := zParseJSON(schema, raw)
	if err != nil {
		return nil, err
	}
	return json.Marshal(parsed)
}
