status: done

# PARITY — packages/shell/shell

DSH: `packages/shell/shell` (`@deepseek-ai/dsh-shell` v0.2.3-alpha.3). Seam only — no Loader row.
Service key: `shell.Key` (`ctx.shell`, interface `ShellExecutor`).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `package.go`, `index.go` |
| `src/types.ts` | `types.go` |
| `src/render.ts` | `render.go` |
| `tests/render.spec.ts`, `tests/service.spec.ts` | `shell_test.go` |

## Deviations

1. `execute()`'s Promise and the handle's mutable fields become the `ShellProcess` /
   `ShellExecution` interfaces: `Status()`/`ExitCode()`/`Signal()` getters, `Done()` a channel
   closed at settlement, `Result()` blocking and memoized.
2. `AbortSignal` → `context.Context` (`Signal`); optional request fields are pointers;
   `sandboxMode` "undefined" is `""`; `exitCode: null` is a nil `*int`; `signal: null` is `""`.
3. `readFrom` → `ReadFromByte` (subprocess seam naming).
4. The duplicate-service test asserts only that the second provider fails and names `shell`
   (the Go kernel words the message itself).
