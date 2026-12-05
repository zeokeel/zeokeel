status: done

# PARITY — packages/llm/deepseek-llm-api-extensions

DSH: `packages/llm/deepseek-llm-api-extensions` (`@deepseek-ai/dsh-deepseek-llm-api-extensions`
v0.2.3-alpha.3). Loader row `deepseek-llm-api-extensions` → `Plugin{}`; service
`deepseekLlmApiExtensions` (`Key`, `*DeepSeekLlmApiExtensionRegistry`).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (+ `Plugin` glue) |
| `src/types.ts` | `types.go` |
| `tests/registry.spec.ts` | `registry_test.go` (all cases) |

## Deviations

- Declaration-merged `DeepSeekLlmApiExtensionMap` / `DeepSeekLlmApiHeaderMap` are untyped: fields
  and header names are strings, values `any` (JSON) / `string`.
- `Register` / `RegisterHeader` take the owner `cordis.Context` explicitly (DSH: the service
  proxy's caller context) and return `(dispose, error)` instead of throwing.
- Providers return errors (panics are contained as failures). A header provider returns
  `(value, ok, err)`; `ok=false` is DSH `undefined`. Field `Prepare` returning `nil` is `undefined`.
- `structuredClone` + deep freeze → detached deep copy (`cloneJSON`), run on
  `packages/session/session-format`'s ordered JSON value model (D29). Every depth of a prepared
  field is an ordered value (`*Object`, `[]Value`, JS-number `float64`), so the request bytes keep
  JavaScript own-key order: a `json.RawMessage`/`json.Marshaler` at the top of the value is kept as
  compact bytes in its own order, one nested deeper is re-parsed into ordered members, and a Go map
  (which has no order) is materialized as an ordered object. Numbers follow `JSON.stringify`: `-0`
  is `0`, a non-finite number is `null`. A value that fails to encode omits the field like an
  uncloneable value. Results are not frozen. Evidence:
  `TestPreparedFieldSerializesLikeJSStringify` (a body with layered objects, objects inside arrays,
  an array-index-keyed object, a Unicode key, every escape class and the number shapes serializes
  byte for byte like node's `JSON.stringify`), `TestFieldNumbersFollowJSONStringify`,
  `TestMapFieldValueIsMaterializedInCanonicalKeyOrder`,
  `TestRawJSONFieldValueKeepsItsBytes`, `TestOrderedFieldValuesKeepNestedKeyOrder`.
- `PreparedDeepSeekLlmApiExtensions.FieldNames` adds the registration order a Go map loses.
- `sessionId`/`purpose` use `""` for absent (as `llm.GenerateOptions`).
- Warnings render `%o` with `%v` in the message and carry `{"error": err}` as a log field.
- `AggregateError` is a Go type (`Errors`, `Unwrap() []error`).

## Not ported (not host behavior)

- README/locale files (descriptive metadata only; served from the npm build).
