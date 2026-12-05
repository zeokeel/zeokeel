status: done

# PARITY — packages/client/ui-sidebar-documentpreview

DSH: `packages/client/ui-sidebar-documentpreview` (`@deepseek-ai/dsh-client-ui-sidebar-documentpreview` v0.2.3-alpha.3). Host half only; the browser half
(`src/client/**`, `*.tsx`) ships unchanged as the embedded DSH build and enters the boot graph through
packages/client/modules.

| DSH file | Go file |
| --- | --- |
| `src/index.ts`; `src/defaults.ts` + `src/types.ts` | index.go; defaults.go |
| `src/css-modules.d.ts`, `src/client/**` | — (browser) |

Loader row: `@deepseek-ai/dsh-client-ui-sidebar-documentpreview` (`Plugin`, `ConfigSchema() = Config`).

Tests: `tests/config.host.spec.ts` → index_test.go; `schema_test.go` asserts `Config.toJSON()` equals the published npm build's
(`testdata/dsh-config.json`, dumped with node from `frontend/node_modules/@deepseek-ai/dsh-client-ui-sidebar-documentpreview/lib/index.js`).

## Deviations

None beyond the Go Loader's volatile handling (volatile fields arrive as `*cosmokit.Volatile`; a config change
re-runs the fiber via `Fiber.Update` instead of `loader/volatile-update`).
