status: done

# PARITY — packages/util/values

DSH: `packages/util/values` (`@deepseek-ai/dsh-util-values` v0.2.3-alpha.3)

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` |
| `src/partial-json.ts` | `partial_json.go` |
| `tests/partial-json.spec.ts` | `partial_json_test.go` |
| `tests/weak-map-with-values.spec.ts` | `index_test.go` |
| `tests/plain-prototype.spec.ts` | `index_test.go` (adapted) |

## API

| DSH | Go |
| --- | --- |
| `JsonValue` | `JsonValue = any` (nil, bool, number, string, `[]any`, `map[string]any`) |
| `assertNever(value, context?)` | `AssertNever(value, context)` — panics with DSH's message |
| `hasPlainPrototype` | `HasPlainPrototype` — true for `[]any` / `map[string]any` |
| `snapshotJsonValue` / `isJsonValue` | `SnapshotJsonValue (any, bool)` / `IsJsonValue` |
| `deepEqualJson` | `DeepEqualJson` |
| `WeakMapWithValues` | `WeakMapWithValues[K, V comparable]` (`NewWeakMapWithValues`, `Get/Has/Set/Delete/Clear/Values`) over `weak.Pointer` keys |
| `PartialArguments` | `*PartialArguments`: `NewPartialArguments`, `PartialArgumentsFromText`, `PartialArgumentsFromObject`, `EmptyPartialArguments`; methods `IsSealed, Invalid, Append, Settle, Refresh, Closed, Keys, Has, Complete, StringLength, StringExceeds, Text, TextPrefix, Value, Equal` |
| `LengthReadOptions` | `LengthReadOptions{Step, Offset}` (pass `nil` for defaults) |

## Deviations

1. **UTF-16 positions.** `PartialArguments` stores fragments as UTF-16 so lengths, bounded prefixes,
   and split `\uXXXX` escapes match DSH exactly. Returned strings are UTF-8: a lone surrogate (which a
   JS string can hold, e.g. a prefix cut inside a surrogate pair, or a streamed `\ud83d`) is returned
   as U+FFFD. Change detection still compares the exact UTF-16 units.
2. **Absence.** `undefined` answers are `ok=false`; a JSON `null` value answers `(nil, true)`.
3. **`fromObject` key order.** Go maps have no insertion order: `PartialArgumentsFromObject(map[string]any)`
   lists keys sorted. A caller holding the raw JSON should prefer `PartialArgumentsFromText`.
4. **Structural equality.** DSH relies on Vitest `toEqual` over the enumerable source fields; Go
   exposes the same comparison as `Equal` (chunks, parsed object, sealed).
5. **`Append` on a sealed view** panics with `ErrSealed` (DSH throws the same message).
6. **Value parsing** uses `encoding/json` into `any` (numbers `float64`; objects lose key order).
   Lone-surrogate escapes inside values decode to U+FFFD.
7. **JS-realm helpers adapted.** `hasPlainPrototype`'s cross-realm prototype checks have no Go
   counterpart; the Go rule is "a `[]any` or `map[string]any`". `snapshotJsonValue`/`isJsonValue`
   accept Go numeric types (finite, not −0), reject structs, typed slices/maps, funcs, and cycles.
   The `plain-prototype.spec.ts` cases are adapted to these Go shapes.
8. **`deepFreeze` is not ported**: Go has no object freezing; callers copy instead.
9. **`WeakMapWithValues`** holds keys through `weak.Pointer` (keys are `*K`); a collected key's entry
   is not swept automatically, matching DSH's "no automatic cleanup" contract for values. Not safe
   for concurrent use.
10. The spy-based assertions (`JSON.parse`, `String.prototype.indexOf`, `Array.prototype.join`) are
    ported as a swappable `parseJSONValue` hook and checks on the scan cursor.
