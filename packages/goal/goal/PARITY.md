status: done

# PARITY — packages/goal/goal

DSH: `packages/goal/goal` (`@deepseek-ai/dsh-goal` v0.2.3-alpha.3), Host half. Loader row
`@deepseek-ai/dsh-goal` → `&Plugin{}` (service `goals`, `Key`, `*GoalService`; inject `agents`,
`sessionProjections`; config `defaultMaxGoalRounds` default 256). Remote namespace `goals`:
`get`, `edit`, `pause`, `resume`, `complete`, `clear`, `create` (all with the `agent` lookup, wire
`agentId`). Projection key `goal` (stateVersion 6).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`GoalService`, `GoalProjectionDefinition`, `ApplyGoalProjection`, `Plugin`) |
| `src/types.ts` | `types.go` |
| `src/domain.ts` | `domain.go` (`GoalChangeMeta` with DSH-order `MarshalJSON`, `goal/changed` payload, `OnGoalChanged`, `OnActivationChanged`) |
| `src/fold.ts` | `fold.go` |
| `src/runtime.ts` | `runtime.go` |
| `tests/goal.spec.ts`, `tests/projection.spec.ts` | `goal_test.go` (selected cases + Gateway e2e) |

Not ported: `src/client.ts` (browser re-export), `tests/goal.e2e.ts` and the cases that need the
agent loop, `SessionStore.fork`, or the TS loader (fork inheritance, session-start edges through
the loop, HMR/loader-smoke cases).

## Deviations

1. **Concurrency.** DSH mutations run synchronously on one thread. Go serializes mutations with one
   service mutex; a `goal/changed` or `goal/activation-changed` listener must not call a mutating
   `GoalService` method synchronously (it would deadlock). Reads (`Get`) are safe.
2. **Process-local state.** DSH keys activation by a `WeakMap<Session>`; Go keeps a map keyed by
   `*Session`, dropped on `session/disposed`.
3. `Now` is an injectable clock (DSH tests use fake timers).
4. `block(reason)` takes a typed `GoalBlockReason`; malformed non-object reasons are a compile-time
   error rather than `GOAL_INVALID_BLOCK_REASON`. Methods return errors instead of throwing.
5. The zod projection/state schemas are hand-written validators (`validateView`, `decodeState`) with
   the same checks and messages where DSH defines them.
