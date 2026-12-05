status: done

# PARITY — packages/experimental/tool-terminal

DSH: `packages/experimental/tool-terminal` (`@deepseek-ai/dsh-tool-terminal` v0.2.3-alpha.3).
Loader row `@deepseek-ai/dsh-tool-terminal` → `&Plugin{}` (name `tool-terminal`, inject
`terminals`, `tools`, `systemPrompt`, `workingDirectory`). Registers the six model tools
`terminal_open`, `terminal_send`, `terminal_read`, `terminal_signal`, `terminal_close`,
`terminal_list` and the `tool:pty` guidance section (order `TOOL_PTY`, with its retirement
text). Config `enableRunInBackground` (default on) and `maxResultBytes` (default 256 KiB, at
least 64). Background sends are generic `pty-send` jobs through `jobs` / `tool-jobs`.

No Remote surface: the package declares no typert methods.

| DSH file | Go file |
| --- | --- |
| `src/render.ts` | `render.go` |
| `src/background.ts` | `background.go` |
| `src/index.ts` | `package.go`, `index.go`, `values.go` (JSON carriers, see Deviations) |
| `tests/render.spec.ts` | `render_test.go` (all 4 cases) |
| `tests/tools.spec.ts` | `tools_test.go` (all 17 cases, including the PTC `ToolOutputMap` snapshot through `toolregistryptc.RenderToolsSdk`, the policy/pipeline bounding cases through `tools.OnPreExecute`/`OnExecute`/`OnPostExecute`, and the jobs-local + tool-jobs background cases) |
| `tests/loader-composition.spec.ts` | `composition_unix_test.go` (`!windows`; the same rows and configs, real terminal-bash, subprocess-local and `/bin/bash`) |
| `locale/*`, `README*` | not ported (docs; the frontend reads the published package) |

Tool names, descriptions, parameter and output schemas, presentations (`terminal` card for
foreground sends, `generic` otherwise), rendered texts and error messages are verbatim.

## Deviations

All internal; tool arguments, canonical values, presentation metadata, rendered content and
job labels/outcomes match DSH, so the frontend and the model see the same behaviour.

1. **JSON carriers (`values.go`).** DSH returns the registry objects as they are; the Go
   registry's `TerminalSessionStatus` omits absent `exitCode`/`signal`, while the output
   schemas require both (as `null`) on an exited status. `SessionStatus`, `SessionSnapshot`,
   `SpawnValue`, `SendValue` (tagged `background`/`foreground` union) and `CloseValue` encode
   the DSH shapes exactly.
2. **Read positions.** DSH lets `ctx.terminals.read` reject non-integer `offset`/`count`; Go's
   `TerminalReadRequest` carries `*int`, so the tool validates first with the registry's own
   messages (`PTY read offset must be a non-negative safe integer`, `PTY read count must be a
   positive safe integer`).
3. **Foreground abort.** After the send settles on an aborted call signal, the tool returns an
   error that unwraps to the signal's cause, which the Go tool runtime classifies as
   `AbortError`/`ABORTED` (DSH: `throwIfAborted`).
4. **Tests.** DSH's "already closing" case relies on microtask ordering; Go runs it in a
   `testing/synctest` bubble and waits until the second close is blocked on the first.
   Background-job cases poll `job_output` where DSH waits one macrotask. The loader
   composition mounts the rows directly (the terminal-bundle test covers a real Loader).
5. **Plugin shape.** DSH asserts the module has no default export; Go has no module exports,
   so the case checks the plugin name and inject list only.
