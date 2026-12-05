status: done

# PARITY — packages/storage/storage-domain

DSH: `packages/storage/storage-domain` (`@deepseek-ai/dsh-storage-domain` v0.2.3-alpha.3). Row registered.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (service `storageDomain`, form `domain`, config `{backend, routes}`) |
| `src/domain.ts` | `domain.go` |
| `src/spec.ts` | `spec.go` |
| `src/error.ts` | `error.go` |
| `src/events.ts` | `events.go` (`domain/changed`) |
| `tests/domain.spec.ts` (+helpers) | `domain_test.go` |

## Deviations

- Zod/Schemastery value schemas become a `Schema` interface (`Parse(json.RawMessage) (any, error)`). `JSONSchema[T]` decodes values into a Go type. `Typed[V]`/`TypedTable[V]` provide typed access.
- The promise write queue becomes a channel-chained serial queue. Methods are synchronous and return errors.
