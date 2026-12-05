status: done

# PARITY — packages/context/time-context

DSH: `packages/context/time-context` (`@deepseek-ai/dsh-time-context` v0.2.3-alpha.3). Loader row
→ `&Plugin{}` (inject `agents`, `sessionProjections`; Config `timeZone?`, `refreshIntervalMs?`
default 600000). Projection `timeContext` (stateVersion 3) and an `agent/pre-step` listener that
appends a `<system-reminder>` user message with source `{kind:"time-context", form:"snapshot",
sections:[{name,text}]}`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`Plugin`, `Projection`, `FoldState`, render/format) |
| `src/request-zone.ts` | `request_zone.go` |
| `src/timestamp.ts` | `timestamp.go` (`TimestampFormatter`, `FormatTimestamp`) |
| `tests/request-zone.spec.ts`, `tests/time-context.spec.ts`, `tests/initialization.spec.ts` | `time_context_test.go` (request-zone, durable step context, configuration, fold cases) |

## Deviations

1. The listener is prepended as in DSH (kernel v0.1.3 `EventOptions.Prepend`). The "real agent-loop request history" and Loader-export cases are not ported (no
   agent-loop testkit); the activation race cases do not apply (projection registration is sync).
2. Process zone: Intl/ICU's default is emulated as `TZ` (leading `:` stripped, empty → UTC,
   `…/zoneinfo/<Zone>` paths), then the `/etc/localtime` link, then `UTC`. An unknown `TZ` reads as
   UTC. Explicit `timeZone` accepts canonical IANA names (via `util/time`) or any name Go's tzdata
   loads; formatting uses Go tzdata instead of ICU.
3. `longOffset` with seconds (historical LMT) renders `±HH:MM:SS`, as ICU does.
4. Tests seed Session event times with `session.NewSession` (the session clock is package-private);
   the plugin clock is the `now` seam.
