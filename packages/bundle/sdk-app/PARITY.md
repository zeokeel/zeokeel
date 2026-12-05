status: done

# PARITY — packages/bundle/sdk-app

DSH: `packages/bundle/sdk-app` (`@deepseek-ai/dsh-sdk-app` v0.2.3-alpha.3). The SDK profile bundle:
stdio JSON-RPC serving and process lifecycle over dsh-base.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`Plugin`, `SDKAppStartupKey`, the zero-option program) |
| `cordis.patch.yml` | `rows.go` (`Rows`: 22 insert rows, startup first) |
| `tests/sdk-app.spec.ts`, `tests/startup.spec.ts` | `startup_test.go` (readiness publication, help without transport, unknown option, help text) |
| — | `rows_test.go` (table pinned to the published patch) |

## Deviations

1. **No commander.** `cmdline.Program` is the port's own interface (see `packages/boot/cmdline`
   PARITY); the SDK command accepts only `-h/--help`, mirroring DSH's zero-option grammar, and reports
   help/rejections through `CommanderError` so `ParseCmdline` requests the launcher exit.
2. **`parseCmdline(ctx, program)` → `cmdline.ParseCmdline`.** Same contract: it needs
   `ctx.cmdlineArgs` and `ctx.appExit`, and the action publishes the readiness service.
3. **`exitOnStdinEnd(ctx, 'sdk-app.stdin')`** is `cmdline.ExitOnStdinEnd` with the same label.

## 未移植（非宿主行为）

- The DSH spec's Node-specific assertions (a real `process.stdin` TTY, the commander `--help` exit
  channel) are covered through the substituted `cmdline` internals instead.
