status: done

# PARITY — packages/interaction/commands

DSH: `packages/interaction/commands` (`@deepseek-ai/dsh-commands` v0.2.3-alpha.3). Loader row →
`&Plugin{}` (no inject), service `commands` (`Key`, `*CommandRuntime`), Remote `commands/list`
(`agent` lookup → `agentId`; result `CommandDescriptor[]`) and `commands/execute` (`agent`, `line`,
`submittedAttachments`, trailing `signal`; result `CommandExecution | undefined`).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`CommandRuntime.Register/RegisterFileReceiptResolver/List/Find/Execute`, `ParseCommand`, `Plugin`) |
| `src/builtin.ts` | `builtin.go` |
| `src/brand.ts` | `brand.go` |
| `src/types.ts` | `types.go` |
| `tests/commands.spec.ts` | `commands_test.go` (every case) |
| `tests/builtin.spec.ts` | `builtin_test.go` |
| — | `e2e_test.go` (both Remote methods over the real Gateway) |

## Deviations

1. The owning context is explicit: `Register(owner, definition)` returns a `*cordis.Disposer` bound
   to `owner` (DSH: Cordis proxy `this.ctx`); `RegisterFileReceiptResolver` returns an idempotent
   release.
2. `Execute(signal, agent, line, submitted)` returns `(*CommandExecution, error)`; nil = DSH
   `undefined`. A handler that ignores the signal is raced against it; the abort reason is
   `context.Cause(signal)`.
3. Handler panics become errors; a non-error panic value becomes
   `command handler rejected with a non-Error value: …`.
4. `commands/change` listener failures are contained by the kernel (log text differs).
5. Reply/result JSON uses the non-HTML-escaping encoder so text matches `JSON.stringify`.
