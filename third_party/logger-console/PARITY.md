status: done

# PARITY — third_party/logger-console

DSH: `vendor/logger-console` (`@deepseek-ai/cordis-plugin-logger-console`).

| DSH file | Go file |
| --- | --- |
| `src/shared.ts` | `shared.go` (`Config`, `ConsoleExporter`, `Render`; Cordis `Logger.color`/`Logger.code` as `Color`/`Code`) |
| `src/index.ts` | `index.go` (`Plugin`, `DefaultColors`) |
| `src/browser.ts` | — (browser) |
| — | `console_test.go` |

Loader row `@deepseek-ai/cordis-plugin-logger-console` → `Plugin` (name `logger-console`).

## Deviations

1. Go log records arrive already rendered (`LogRecord.Message`), so Cordis `Logger.format` and the
   `util.inspect` `%o`/`%O` formatters are not applied; `maxLength` and `levels` are validated
   but unused (as in DSH's shared exporter, which also does not read them).
2. `DefaultColors` approximates supports-color (FORCE_COLOR, NO_COLOR, TTY, TERM, COLORTERM).
3. Output goes to `ConsoleExporter.Out` (stdout by default).
