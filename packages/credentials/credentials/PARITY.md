status: done

# PARITY — packages/credentials/credentials

DSH: `packages/credentials/credentials` (`@deepseek-ai/dsh-credentials` v0.2.3-alpha.3)

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` |
| `src/types.ts` | `types.go` |
| `src/api-key.ts` | `api_key.go` |
| `tests/credentials.spec.ts` | `credentials_test.go` |
| `tests/api-key.spec.ts` | `credentials_test.go` |
| `tests/reference-fallback.spec.ts` | `credentials_test.go` |
| `tests/memory.ts` | `memory_test.go` (`MemoryCredentials` test helper) |

## Deviations

1. **Synchronous provider methods.** DSH's `CredentialProvider` methods return Promises; the Go
   interface methods block and return `(value, error)`. Ordering guarantees are the same
   (each call returns after its write committed and its events fired).
2. **Launch-environment fallback reads the process environment only.** DSH resolves an
   unprovided reference through the launch-environment snapshot (process, project `.env`,
   user `.env`); this package falls back to the process environment (the `launchEnvironment`
   var, overridable in tests). The layered snapshot lives in `credentials-local`.
3. **`OrderedObject` for payloads.** A grant payload whose key order matters on disk may be an
   `OrderedObject`; plain Go maps carry no order (writers sort them).
4. **No registry row.** DSH exports no Cordis plugin from this package (it is the seam only), so
   `package.go` declares `PackageName` but registers nothing.
5. `normalizeApiKey` → `NormalizeApiKey` returning `ApiKeyCheck{OK, Value, Reason}` instead of a
   discriminated union; the trimmed whitespace set is JS `String.prototype.trim`'s.
