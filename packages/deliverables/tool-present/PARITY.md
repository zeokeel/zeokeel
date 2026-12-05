status: done

# PARITY — packages/deliverables/tool-present

DSH: `packages/deliverables/tool-present` (`@deepseek-ai/dsh-tool-present` v0.2.3-alpha.3).
Loader row `@deepseek-ai/dsh-tool-present` → `&Plugin{}` (name `tool-present`, inject `tools`, `fs`,
`agents`, `workingDirectory`; config `{ maxFiles: number = 8 }`). Registers the `present` tool and
appends `deliverables/presented` after a successful final `tools/result`. No Remote methods.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go`, `package.go` |
| `src/types.ts` | `types.go` (`PresentedFile`, `PresentedData`, `EventPresented`) |
| `tests/present.spec.ts` | `present_test.go` (all cases) |
| `tests/built-errors.e2e.ts` | not ported (checks the built npm artifact) |

## Deviations

1. The per-execution `WeakMap` is a mutex-guarded map keyed by `*tools.ToolExecution`; the entry is
   removed by the `tools/result` observer (DSH drops it with the execution).
2. `PresentedFile` is a struct, so the output and event payload always serialize `path` before
   `description` (DSH spreads the model's object and keeps its key order).
3. `vi.spyOn(ctx.fs, ...)` in the spec becomes a wrapping `FileSystem` in the test; its replaced
   `stat` answer applies only to the presented file because the real working-directory service
   (DSH test: a fixture) also stats the Session directory.

## Review (2026-12-03)

`src/index.ts` and `src/types.ts` were compared line by line with `index.go`/`types.go`, and all
10 `present.spec.ts` cases have a Go test of the same name: the delivery record, scope shadowing,
the ancestor+agent double mount recording once, post-execute blocking, input validation,
deployment-limit validation, the agent/open-turn/workspace requirement, absolute and relative
paths outside the Session directory, the final-symlink refusal, and the file-replaced-by-directory
refusal. No behavioural difference was found. `tests/built-errors.e2e.ts` inspects the built npm
artifact and is not portable.

## Review (2026-12-03)

`src/index.ts` and `src/types.ts` were compared line by line with `index.go`/`types.go`, and all
10 `present.spec.ts` cases have a Go test of the same name: the delivery record, scope shadowing,
the ancestor+agent double mount recording once, post-execute blocking, input validation,
deployment-limit validation, the agent/open-turn/workspace requirement, absolute and relative
paths outside the Session directory, the final-symlink refusal, and the file-replaced-by-directory
refusal. No behavioural difference was found. `tests/built-errors.e2e.ts` inspects the built npm
artifact and is not portable.
