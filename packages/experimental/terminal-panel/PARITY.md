status: done

# PARITY — packages/experimental/terminal-panel

DSH: `packages/experimental/terminal-panel` (`@deepseek-ai/dsh-terminal-panel` v0.2.3-alpha.3).
Loader row `@deepseek-ai/dsh-terminal-panel` → `&Plugin{}` (name `terminal-panel`, inject
`terminals`, `terminalController`, `sandboxPolicy`, `tools`, `systemPrompt`). It registers the
`shell` terminal registry backend, whose sessions are Agent terminals in the Session's sidebar
(through the terminal controller), the `tool:pty-panel` guidance section (order `TOOL_PTY_PANEL`)
and, when `readUserTerminals` is on, the read-only `user_terminal_list` / `user_terminal_read`
tools. Mounted by the optional bundle `@deepseek-ai/dsh-experimental-terminal-bundle`.

No Remote surface: the package declares no typert methods (the sidebar `terminal` namespace
belongs to `@deepseek-ai/dsh-api-terminal-controller`, already ported).

| DSH file | Go file |
| --- | --- |
| `src/config.ts` | `config.go` (same schema, defaults and bounds; `ValidateConfig` holds the three timing-order messages) |
| `src/session.ts` | `session.go` |
| `src/backend.ts` | `backend.go` |
| `src/tools.ts` | `tools.go` |
| `src/index.ts` | `package.go`, `index.go` |
| `tests/fake.ts`, `tests/agent.ts` | `fake_test.go` |
| `tests/session.spec.ts` | `session_test.go` (all 27 cases) |
| `tests/backend.spec.ts` | `backend_test.go` (all 11 cases) |
| `tests/tools.spec.ts` | `tools_test.go` (all 6 cases, over the real tool, prompt, agent and terminal registries) |
| `tests/integration.spec.ts` | `integration_test.go` (`!windows`, as DSH skips win32; real `/bin/sh -i` through subprocess-local, the controller and the registry) |
| `locale/*`, `README*` | not ported (docs; the frontend reads the published package) |

Model-facing and user-visible strings (tool names, descriptions, schemas, guidance, refusals,
error messages, rendered results) are copied verbatim.

## Deviations

All of these are internal; the registry backend contract, tool names/arguments/results,
prompt section and error texts are unchanged, so the frontend and the model see the same
behaviour.

1. **Promises → goroutines and channels.** A send (`panelSend`) runs its readiness loop in one
   goroutine; `Done()` blocks on a `done` channel; a mutex guards the finished/reader/cancel
   state. The SIGINT on cancel is delivered from a goroutine, as DSH fires it without awaiting.
   Timers are `time.Timer`s and `context` cancellation instead of `AbortSignal`.
2. **Clock.** DSH reads `performance.now()`; Go measures each operation with a per-operation
   `stopwatch` over `time.Now()` (monotonic), which also keeps it correct inside a
   `testing/synctest` bubble.
3. **Fake timers.** DSH tests use vitest fake timers; the Go tests run in `testing/synctest`
   bubbles, where `advance(ms)` is `time.Sleep` plus `synctest.Wait()`. Assertions are the same.
4. **Backend read errors.** DSH backend `read` throws on an invalid page or a released screen.
   The Go `TerminalBackendSession.Read` has no error return, so the session also implements
   the new optional `terminal.TerminalBackendSessionReadChecker` (`ReadChecked`), which the
   registry prefers (shared change in `packages/terminal/terminal`, two lines). The error
   reaches the caller exactly where DSH's throw does.
5. **Send output errors.** `TerminalSendOperation.ReadOutput` has no error return in Go; a
   screen that became unavailable renders as no new lines (what DSH's caller sees after the
   send settles on the same failure).
6. **Test seam.** DSH spies on `controller.openForAgent`; the Go `Plugin` has an unexported
   `wrapOpen` hook used only by package tests.
7. **`Apply`.** DSH `apply(ctx, config)` takes a Schemastery-resolved config; Go exports
   `Apply(ctx, Config)` with the same validation and `ResolveConfig` for the schema step.
