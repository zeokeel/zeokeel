status: skip

# PARITY — packages/util/lazy-require

DSH: `packages/util/lazy-require` (`@deepseek-ai/dsh-lazy-require` v0.2.3-alpha.3)

| DSH file | Go file |
| --- | --- |
| `src/index.ts` (`createLazyRequire`) | — |
| `tests/index.spec.ts` | — |

Skipped: the package wraps Node's caller-relative `createRequire` so a CommonJS dependency is
resolved on first use and a failed load can be retried. Go resolves every dependency at compile
time; a ported caller simply imports the Go package (or uses `sync.OnceValues` for lazy, expensive
initialization). Only `PackageName` exists here so the parity inventory finds the package.
