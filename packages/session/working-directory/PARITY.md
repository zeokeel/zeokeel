status: done

# PARITY — packages/session/working-directory

DSH: `packages/session/working-directory` (`@deepseek-ai/dsh-working-directory` v0.2.3-alpha.3).
Loader row → `&Plugin{}` (inject `fs`, `sessionProjections`, `systemPrompt`; Config
`{defaultDirectory?: string}`), service `workingDirectory` (`Key`, `*WorkingDirectoryService`:
`Get(session)`, `Ensure(signal, agent)`, `Set(signal, agent, path)`, `DefaultDirectory`). No Remote
methods. Projection `workingDirectory` (stateVersion 3, `string|null`); required runtime context
`working-directory:current`; waterfall `working-directory/access` (`OnAccess`).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` |
| `src/error.ts` | `error.go` (`NewWorkingDirectoryError`, `AsWorkingDirectoryError`, codes) |
| `src/types.ts` | `types.go` (`ProjectionView`) |
| `tests/working-directory.spec.ts` | `working_directory_test.go` (every case) |
| `tests/stored-changes.spec.ts` | `working_directory_test.go` (every case) |

## Deviations

1. `Ensure`/`Set` take the cancellation first (`nil` = none) and return `(string, error)`; the
   per-Session queue is a channel chain in call order (DSH: promise chain in a WeakMap).
2. The `system-prompt/assemble` listener is prepended as in DSH (kernel v0.1.3
   `OnAssembleWithOptions`).
3. Fiber assertions return `cordis.ErrInactiveEffect` (DSH message "inactive context").
4. Disposal aborts with `WORKING_DIRECTORY_UNAVAILABLE` and blocks the effect cleanup until pending
   operations drain.
5. Tests use `internal/agenttest` stubs (Inject recorded) instead of the agent-loop testkit; the
   `fs.stat` spy is a wrapping `FileSystem`.
