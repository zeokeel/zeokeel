status: done

# PARITY — packages/storage/storage

DSH: `packages/storage/storage` (`@deepseek-ai/dsh-storage` v0.2.3-alpha.3). Row registered.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (service `storage`, `Storage{Backend, Mount, Form}`, Plugin) |
| `src/backend.ts` | `backend.go` |
| `src/error.ts` | `error.go` |
| `src/registry.ts` | `registry.go` |
| `tests/registry.spec.ts` | `registry_test.go` |
| `tests/contract.ts` | `packages/storage/storage-json/contract_test.go` (Go cannot share test helpers across packages without exporting them) |
| — | `json_value.go` (Go-only: JS JSON value model) |

## Deviations

- `json_value.go` (Go-only) models JS values: ordered objects with array-index keys first, JS number formatting and JS string escaping, so `Stringify(v, 2)` equals `JSON.stringify(v, null, 2)`. Go maps sort their keys, so byte-compatible writers must use `Object`/`Normalize`.
- Backends are typed services `storage.backend.<name>` (`BackendServiceKey`), as in DSH.
- Async methods are synchronous Go calls that return errors.
