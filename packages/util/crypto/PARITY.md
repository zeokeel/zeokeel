status: done

# PARITY — packages/util/crypto

DSH: `packages/util/crypto` (`@deepseek-ai/dsh-util-crypto` v0.2.3-alpha.3)

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` |
| `tests/uuid.spec.ts` | `index_test.go` |

## Deviations

1. `Uuid` is a string alias. The spec case "mints without the platform randomUUID" has no Go
   analogue (there is no secure-context restriction) and is omitted.
2. Go package name `crypto` shadows the stdlib name in importers; alias it (e.g. `dshcrypto`).
