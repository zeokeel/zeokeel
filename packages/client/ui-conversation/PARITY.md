status: done

# PARITY — packages/client/ui-conversation

DSH: `packages/client/ui-conversation` (`@deepseek-ai/dsh-client-ui-conversation` v0.2.3-alpha.3). Host half only; the browser half
(`src/client/**`, `*.tsx`) ships unchanged as the embedded DSH build and enters the boot graph through
packages/client/modules.

| DSH file | Go file |
| --- | --- |
| `src/index.ts`, `src/types.ts`; `src/submission-settings.ts` | index.go; submission_settings.go |
| `src/css-modules.d.ts`, `src/client/**` | — (browser) |

Loader row: `@deepseek-ai/dsh-client-ui-conversation` (`Plugin`, `ConfigSchema() = Config`).

Tests: `tests/config.host.spec.ts` → index_test.go (without SessionStore/projection, which the Host plugin does not use); `schema_test.go` asserts `Config.toJSON()` equals the published npm build's
(`testdata/dsh-config.json`, dumped with node from `frontend/node_modules/@deepseek-ai/dsh-client-ui-conversation/lib/index.js`).

## Deviations

1. **`settings` presentation.** DSH `ctx.inject(['settings'], child => child.effect(() => child.settings.configure({ auto: false }, ctx.fiber)))`
   is `settings.ConfigurePresentation(ctx, settings.Presentation{Auto: settings.Bool(false)})` from
   `packages/settings/settings` (inject + child effect around `(*SettingsForms).Configure`).
2. **Volatile values.** Volatile fields arrive as `*cosmokit.Volatile` and are read at use time; the Go Loader has
   no `loader/volatile-update`, so a config change re-runs the fiber (`Fiber.Update`) instead of updating in place.
