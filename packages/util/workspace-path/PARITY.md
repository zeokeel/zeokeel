status: done

# PARITY — packages/util/workspace-path

DSH: `packages/util/workspace-path` (`@deepseek-ai/dsh-util-workspace-path` v0.2.3-alpha.3)

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` |
| `src/file-address.ts` | `file_address.go` (+ `uri_component.go`: JS `encodeURIComponent` / `decodeURIComponent`) |
| `tests/index.spec.ts`, `tests/file-media-url.spec.ts` | `index_test.go` |
| `tests/file-address.spec.ts` | `file_address_test.go` |

## Deviations

1. `undefined` arguments (`cwd`, `home`) are `""`; results that can be `undefined`
   (`ParseFileAddress`, `FileMediaURL`) return `(value, ok)`.
2. `FileAddress` is one struct with `Scope` (`SessionID` empty for the absolute scope) instead of a
   discriminated union; JSON field names match DSH.
3. `FileMediaURL` resolves with `net/url` `ResolveReference` instead of WHATWG `new URL`; the query is
   built with `encodeURIComponent` exactly as DSH does, and the spec cases match.
