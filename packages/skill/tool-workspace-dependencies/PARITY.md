status: done

# PARITY — packages/skill/tool-workspace-dependencies

DSH: `packages/skill/tool-workspace-dependencies` (`@deepseek-ai/dsh-tool-workspace-dependencies`
v0.2.3-alpha.3). Loader row `@deepseek-ai/dsh-tool-workspace-dependencies` → `&Plugin{}` (name
`tool-workspace-dependencies`, inject `tools`; config `{source (required, min 1), root? (min 1)}`).
Registers the `load_workspace_dependencies` tool. No Remote methods.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go`, `package.go` |
| `src/error.ts` | `error.go` |
| `tests/tool-workspace-dependencies.spec.ts` | `workspace_dependencies_test.go` |
| `tests/primary-runtime-copy.spec.ts` | `workspace_dependencies_test.go` (copy cases) |

Exported API: `ParsePrimaryRuntime([]byte)`, `ReadPrimaryRuntime`, `PrimaryRuntimePythonAliases`
(returns ordered `[]PythonAlias`), `CopyPrimaryRuntime`, `WorkspaceDependencyPaths`,
`ResolvePrimaryRuntime`, `InstallPrimaryRuntime`, `Apply`, `WorkspaceDependencyError` + codes.

## Deviations

1. `pythonPackages` / `pythonDistributions` are `Distributions` (ordered pairs) that decode and encode in
   JavaScript property order (array-index keys ascending, duplicates keep first position / last value), so
   the manifest comparison (`JSON.stringify` equality) and the rendered tool text match DSH byte-for-byte.
2. Node `fs.cp({recursive, dereference, filter})` is `copyTree` (follows links, keeps permission bits).
   Windows junctions are detected through Go's `ModeIrregular` (Node reports them as symbolic links).
3. Messages that embed an OS error (`primary runtime: preparation failed: …`,
   `runtime.json is not valid JSON: …`) carry Go's error text instead of Node/V8 text
   (e.g. `open /x: permission denied` vs `EACCES: permission denied, open '/x'`). The DSH-authored parts
   are verbatim.
4. `ParsePrimaryRuntime` takes the raw JSON bytes (DSH takes the decoded value).
5. Disposal waits for the in-flight preparation through a `ctx.Effect` cleanup; concurrent calls share one
   preparation and a failure clears it for retry, as in DSH.
6. `vi.mock('node:fs/promises')` substitutions are the unexported `osfs` seams (lstat, stat, readlink,
   symlink, readFile, rename, cp).

## Not ported (not host behavior / not expressible in Go)

- The Loader/`cordis:include` YAML test — **covered elsewhere**: the Go test activates the registered
  Loader row factory (`registry.Lookup(PackageName)`) with the same config, which is what the YAML
  include evaluates to. JS `!!js` config evaluation has no Go form (no code in YAML).
- Windows-only junction setup in the link tests — **environment-gated, not an unported item**: it is
  `t.Skip`s on Windows, and the same branches run with POSIX symlinks on Linux/macOS (`copyTree`
  follows links in both cases).
