status: done

# PARITY — @deepseek-ai/schemastery (DSH `vendor/schemastery`)

Library package: no Loader row.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` — Schema node, statics, builder methods, `i18n`, `simplify`, `from`, `lazy`, `date`, `regExp`, `arrayBuffer` | `index.go`, `meta.go`, `callbacks.go` |
| `src/index.ts` — `ValidationError`, `Schema.resolve`, `Schema.extend`, every built-in resolver, volatile validation | `resolve.go` |
| `src/index.ts` — `toString` formatters, message coercions | `format.go` |
| `src/index.ts` — `toJSON` | `json.go` |
| — | `config.go` (Go-only: `cordis.ConfigSchema`, `Decode`, `Parse[T]`) |

Tests: `golden_test.go` compares `toJSON()` (uids by rank), `toString()` and validation results /
error messages of 29 schemas against `testdata/golden.json`, generated from the published npm build
by `testdata/gen_golden.mjs`. DSH vendors no spec for this package.

## Ordered config objects (D12)

A config object may arrive as a `session-format` ordered object instead of a Go map (the Loader
carries YAML member order that way). `resolveDict`/`resolveObject` read one through a detached plain
map (`plainObject`), and `Decode`'s `jsonSafe` encodes one as the object with the same members.
Neither changes how a value the schema already accepted behaves — in particular, **the resolvers'
own key ordering is untouched**: a dict still validates in sorted-key order and the ordered
member order is restored by the caller (`third_party/loader`'s `restoreConfigOrder`).

## Go API

`String() Number() Natural() Percent() Boolean() Const(v) Any() Never() Function() Bitset(bits...)
Is(name, test?) Array(inner) Dict(inner, sKey?) Tuple(list...) Object(Field(k, s)...) Union(list...)
Intersect(list...) Transform(inner, fn, preserve?) Lazy(builder) Date() RegExp(flag?)
ArrayBuffer(encoding?) From(v)`; builders `.Default .Required(b?) .Description .I18n .Role(r, extra?)
.Min .Max .Step .Pattern(src, flags?) .Hidden .Loose .Collapse .Disabled .Link .Comment .Extra
.Deprecated .Experimental .Volatile .Set .Push .WithCallbackSource`; `Resolve`, `(*Schema).Parse`,
`Simplify`, `String`/`Format`, `ToJSON`/`MarshalJSON`, `Extend`, `NewValidationError`.
Members of `Union`/`Intersect`/`Tuple`/`Array`/`Dict`/`Field` go through `From`, so DSH's
`z.union(['a', 'b'])` is `Union("a", "b")` and `z.array(String)` is `Array(StringType)`.

`(*Schema).Clone()` (Go-only, `clone.go`) is DSH `new Schema(schema.toJSON())`: a detached graph with
fresh uids; `(*Meta).Set` / `(*Meta).Delete` edit a cloned node's meta in place.

## Deviations

1. **Values.** Inputs are JSON-shaped Go values (see cosmokit PARITY); `nil` is both `null` and
   `undefined`. Number outputs are normalised to `float64`. `Date()` yields `time.Time` (parses
   RFC 3339 and ISO-like layouts, not JavaScript's `Date` parser), `RegExp()` a Go `*regexp.Regexp`
   (RE2: no look-around/back-references), `ArrayBuffer()` `[]byte`, `Function()` any Go func.
   `Is(name)` maps `Date`/`RegExp`/`ArrayBuffer`/`URL` to their Go types, else takes a test func.
2. **Patterns** compile the JavaScript source with RE2; flags `i m s` map to inline flags, `g y u d v`
   are ignored. A source RE2 rejects fails validation with the compile error.
3. **Transform callbacks** are Go functions; `toJSON` emits `CallbackSource` (set with
   `WithCallbackSource`, DSH `callback.toString()`) and omits `callback` when it is empty. The
   built-in `date`/`regExp`/`arrayBuffer` callbacks carry the exact source text of the published
   build.
4. **Iteration order.** `Dict` keys are validated in sorted order; values inside `meta`
   (`default`, `extra`, i18n `description` maps) serialise with sorted object keys. Schema field order,
   meta key order and `Object` property order match DSH.
5. **`Validate`** (cordis.ConfigSchema, Go-only) resolves a deep copy so the Loader's raw config is
   never rewritten; `Parse`/`Resolve` rewrite their input in place like DSH (adapted values, renamed
   dict keys, autofix deletions; an autofixed array element becomes `nil`). `Merge` merges object
   layers per key. `~standard` (Standard Schema) is not ported; `Validate` is its Go counterpart.
6. **`deprecated()`/`experimental()`** copy the badge list instead of pushing onto the meta object
   shared with the source schema.
7. **`volatile()` on a volatile schema** panics with DSH's TypeError text. Volatile outputs are
   `*cosmokit.Volatile`; `Decode` binds them to `*cosmokit.Volatile` struct fields.
