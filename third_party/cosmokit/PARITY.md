status: done

# PARITY — @deepseek-ai/cosmokit (DSH `vendor/cosmokit`)

Library package: no Loader row, no DSH spec files (the vendor package ships none), so the Go tests
are written against the TypeScript source.

| DSH file | Go file | Status |
| --- | --- | --- |
| `src/misc.ts` | `misc.go` | `isNullable`, `isNonNullable`, `isPlainObject`, `filterKeys`, `mapValues`/`valueMap`, `pick`, `omit` ported |
| `src/array.ts` | `array.go` | ported (generic over comparable items) |
| `src/string.ts` | `string.go` | ported (`capitalize`, `uncapitalize`, `camelCase`/`camelize`, `paramCase`/`hyphenate`, `snakeCase`, `formatProperty`, `trimSlash`, `sanitize`) |
| `src/time.ts` | `time.go` | `Time.*` constants, `parseTime`, `format` (`FormatTime`), `toDigits`, `template`, timezone offset, `getDateNumber`, `fromDateNumber` ported; `parseDate` approximated |
| `src/types.ts` | `types.go` | `clone`, `deepEqual`, `Binary` ported |
| `src/volatile.ts` | `volatile.go` | ported |
| `src/index.ts` | `package.go` | |
| — | `time.go` `NumberToString`, `types.go` `ToNumber` | Go-only: JavaScript number formatting / coercion shared by schemastery |

## Ordered objects (D12)

`Clone`, `DeepEqual`, `CreateVolatile`/`snapshot` and `VolatileEntries` also accept a
`session-format` ordered object: it clones and snapshots as an ordered object (member order kept),
compares like an object (`deepEqual` ignores member order), and its members are visited in own-key
order when references are collected. Plain maps behave exactly as before.

## Deviations

1. **Value model.** Objects are `map[string]any`, arrays `[]any`, numbers any Go numeric kind
   (compared as float64), `Date` is `time.Time`, `RegExp` `*regexp.Regexp`, `ArrayBuffer` `[]byte`,
   `URL` `*url.URL`. `undefined` and `null` are both Go `nil`; `DeepEqual` distinguishes an absent
   object key from a `nil` value only in strict mode (DSH: strict distinguishes `undefined`/`null`).
   Strict mode does not check object prototypes (Go maps are always plain).
2. **Volatile.** `*Volatile` replaces the frozen `{ get }` object; `Get()` returns the shared
   snapshot, which callers must not mutate (Go cannot freeze). Snapshotting also accepts typed Go
   slices and string-keyed maps (converted to `[]any`/`map[string]any`). `MarshalJSON` /
   `UnmarshalJSON` (Go-only) encode the snapshot so validated configs decode into structs.
   `VolatileEntries` visits object keys in sorted order (DSH: insertion order).
3. **Clone** preserves map cycles; slices are copied per occurrence. Opaque values other than
   `[]byte`, `time.Time` and `*regexp.Regexp` are shared (DSH copies own properties with their
   prototype).
4. **Binary.** `FromBase64`/`FromHex` follow Node `Buffer` leniency (alphabet mix, missing padding,
   stop at the first invalid character / pair).
5. **ParseDate** returns `(time.Time, ok)` and accepts the relative duration, `hh:mm[:ss]`,
   `MM-dd-hh:mm[:ss]` and ISO-like layouts instead of JavaScript's `Date` parser.

## 未移植（非宿主行为）

- `is(type[, value])`: it tests `Object.prototype.toString`/constructor identity against JS globals
  (`Array`, `Map`, `Date`, …). Go types are static and every value model above is one of a fixed set
  of Go types, so there is nothing to probe at run time; callers use type switches instead.
- `noop` and `defineProperty`: JS-level helpers with no Go counterpart (`noop` is a caller-supplied
  empty closure; `defineProperty` exists to define non-enumerable/frozen properties, which Go
  cannot express).
- The type-level helpers (`Dict`, `Get`, `Extract`, `MaybeArray`, `Promisify`, `Awaitable`,
  `Intersect`, the `camelize`/`hyphenate` template literal types): TypeScript-only, erased at run time.

## 测试

`go test -tags purego -count=1 -p 1 ./third_party/cosmokit/` → ok（8 个用例）；`-race`（CGO_ENABLED=1）→ ok。
