status: done

# PARITY — packages/fs/fs-observation-policy

DSH: `packages/fs/fs-observation-policy` (`@deepseek-ai/dsh-fs-observation-policy` v0.2.3-alpha.3).
Loader row `@deepseek-ai/dsh-fs-observation-policy` → `Plugin{}` (name `fs-observation-policy`,
no inject, no config, no service). Registers `fs/write-intent`, `fs/edit-intent`,
`fs/delete-intent` (single-slot deciders that never call `next`) and the synchronous `fs/observed`
recorder, through the typed helpers in `packages/fs/fs/events.go`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`ObservedStateGate`, `Plugin`), `package.go` |
| `src/types.ts` | `types.go` (`FsObservationActor`) |
| `tests/policy.spec.ts` | `policy_test.go` |

## Deviations

1. **Actor narrowing.** DSH reads `actor?.agent?.session` structurally. Go actors expose it through
   `FsObservationActor.AgentSession() any` (nil when there is no agent or session); the future Go
   `ToolExecution` (core/tools) must implement it. Any other actor has no owner.
2. **Weak owner map.** A `*session.Session` owner is held through `weak.Pointer` with a
   `runtime.AddCleanup` that drops its entry (WeakMap semantics). Other owner types are held
   strongly until disposal.
3. Waterfall results carry `{Intent|Version, Err}` structs (`dshfs.WriteIntentResult`,
   `dshfs.VersionIntentResult`); a rejection is the `Err`.
