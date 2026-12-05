status: done

# PARITY — packages/client/locale

DSH: `packages/client/locale` (`@deepseek-ai/dsh-client-locale` v0.2.3-alpha.3). Only the Host half
is ported; the browser half (`src/client/**`, `src/locales/**` dictionaries, `LanguageRow.tsx`)
ships unchanged from the embedded npm build (served by `packages/client/modules`).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`ConfigSchema`, `Config`, `Plugin`) |
| `src/locale-settings.ts` | `locale_settings.go` |
| `src/locales/**` | — (browser dictionaries) |
| `tests/config.host.spec.ts` | `index_test.go` |

Loader row: `@deepseek-ai/dsh-client-locale` (base bundle id `locale`). Client specs are browser-only.

## Deviations

1. **`settings` presentation.** DSH `ctx.inject(['settings'], child => child.effect(() => child.settings.configure({ auto: false }, ctx.fiber)))`
   is `settings.ConfigurePresentation(ctx, settings.Presentation{Auto: settings.Bool(false)})` from
   `packages/settings/settings` (inject + child effect around `(*SettingsForms).Configure`).
2. `ConfigSchema.toJSON()` is asserted against the published build's output (uids by rank).
