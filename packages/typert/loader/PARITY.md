status: done

# PARITY — @deepseek-ai/dsh-typert-loader (DSH `packages/typert/loader`)

Loader row: `@deepseek-ai/dsh-typert-loader` (base bundle `typert-loader`). Plugin name
`typert-loader`; injects `typert` and `loader`. Config (schemastery): `packages: string[]`
(min length 1, default `[]`).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go`, `package.go` |
| `tests/loader.spec.ts` | `loader_test.go` (mount/late mount/unmount, activation aggregate, config, manifest basics); `loader_spec_test.go` (explicit packages, subpath rows, import failures, steady-state containment, manifest matrix); `typert_artifacts_test.go` (every shipped `./typert` artifact validates and registers) |
| — | `typert_artifacts_test.go` + `tools/dshgolden/typert-artifacts.mjs` → `testdata/dsh/typert-artifacts.json` |

## Deviations

1. **No dynamic import.** The `./typert` export is replaced by a compile-time table: a
   contributing package calls `loader.Contribute(pkg, factory)` from `init()`. "Resolvable from
   the config tree" means: a compiled-in row (`internal/registry`) or a Loader entry of that
   name. Message texts for unresolvable / no-export / broken packages are DSH's; a factory error
   reads `<pkg> exports "./typert" but importing it failed: <cause>`.
2. **Manifest validation** keeps the checks that remain meaningful on typed Go values (ownership,
   face, schema factories, model strings and member kinds, descriptor shape, strict codecs, scope,
   cancellation, source location); JS `typeof`/array checks vanish with the types, and the
   client-only `input`/`invoke` selector checks do not apply (deviation 3). `sourceLocation` line
   and column must be positive, DSH's `Number.isInteger` check becoming an integer field.
3. **Reconciliation.** `internal/plugin` and `internal/status` hooks only queue the fiber; a
   goroutine (DSH `queueMicrotask`) locates its entry and flushes. A fiber the Loader no longer
   locates re-checks every registered entry (DSH reads `fiber.entry`). Manifest factories are
   synchronous, so there is no in-flight import to drop; the activation pass is synchronous and
   returns `*ContributorsError` (DSH `AggregateError`, same message).
4. `ctx.baseUrl`, `pluginPackages` and package.json `exports` parsing (string/one-level conditional
   forms, node `import.meta.resolve`) have no counterpart: the Go assembly is static, so the
   config-tree resolution anchor is not checked. Alias validation degenerates to "the contributor
   owns the manifest it returns".

## Contract evidence

The 47 published packages that export `./typert` are recorded from their npm artifacts
(`node tools/dshgolden/typert-artifacts.mjs`): all 297 generated invocation descriptors register
unchanged through this package's validation and `typert`'s descriptor validation, and the golden
pins the exact descriptor/parameter/codec field vocabulary.

## 未移植（非宿主行为）

- `tests/lazy-info.spec.ts` — validates the generated Client face (`createTypertRemoteInfo` input
  policy, lazy tool-schema projections); no Host counterpart.
- Conditional/`exports`-field artifact resolution and npm alias resolution (`typertExportOf`,
  `createRequire`) — Node module resolution, replaced by the compile-time table (deviation 1/4).