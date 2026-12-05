status: done

# PARITY — packages/spill/spill

DSH: `packages/spill/spill` (`@deepseek-ai/dsh-spill` v0.2.3-alpha.3). Service Definition only — no
Loader row (implementations such as `@deepseek-ai/dsh-spill-local` provide `spillStore`).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`ServiceName`, `Key`, `SpillStore` interface) |
| `src/types.ts` | `types.go` |
| `tests/service.spec.ts` | `spill_test.go` |

## Deviations

1. The abstract `Service` subclass is a Go interface; `SaveText` takes a `context.Context`.
2. `SpillSource` is one struct with a `Kind` discriminant (`tool` | `session-reference`).
