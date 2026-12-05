status: done

# PARITY — packages/session/session-checkpoint-policy

DSH: `packages/session/session-checkpoint-policy` (`@deepseek-ai/dsh-session-checkpoint-policy`
v0.2.3-alpha.3). Loader row `@deepseek-ai/dsh-session-checkpoint-policy` → `&Plugin{}` (name
`session-checkpoint-policy`, inject `llm`, `sessionPersistence`, `sessions`, `tools`). Listens on
`llm/stream`, `tools/execute` and `agent/pre-step`. No service, no config, no Remote methods.

| DSH file | Go file |
| --- | --- |
| `package.json` | `package.go` |
| `src/index.ts` | `index.go` (`Name`, `Apply`, `Plugin`) |
| `tests/session-checkpoint-policy.spec.ts` | `session_checkpoint_policy_test.go` (every case) |
| `tests/crash-recovery.e2e.ts`, `tests/fixtures/crash-child.ts` | `crash_recovery_test.go` (both cases: the child is this test binary re-executed, SIGKILLed at the request / tool failpoint) |
| `locale/*.json` | not ported (front-end metadata only) |

## Deviations

1. `llm/stream` is a synchronous Go waterfall returning an `llm.ChunkStream` (iterator). The wrapper
   returns a lazy iterator that runs `sessions.Flush` on first pull and only then calls `next.Next()`,
   so the downstream adapter stream is still constructed after the checkpoint (DSH async generator). A
   checkpoint failure is yielded as the stream's error.
2. `sessions.Flush` is called with `context.Background()` (DSH passes no signal), so a checkpoint in
   progress is never cut short by request/tool cancellation; the tool wrapper checks `exec.Signal`
   afterwards, as DSH does.
3. "No agent" is `exec.Agent == nil`; "nested" is `exec.Parent != nil`.
4. **The crash child is this Go test binary re-executed**, not `tsx crash-child.ts`: Go has no `tsx`
   loader, so `TestCrashChildHelper` boots the same composition when
   `ZEOKEEL_CRASH_CHILD_MODE/_ROOT/_MARKER` are present and blocks forever, and the parent SIGKILLs it
   once the failpoint marker file holds the expected content. The waiting rule is DSH's: readiness is
   the marker *content*, not the path's existence.

## Tests

- DSH's `TestPersistence` subclass is a `sessionpersistence.SessionPersistence` stub provided under
  `sessionPersistence`; `{ session } as Agent` is an `internal/agenttest` stub over a live Session.
- The nested-dispatch case cannot forge a foreign `parent` token (Go tokens are pipeline-minted), so the
  nested call runs inside an agent-less outer tool with `Parent: exec.Token`.
- "Loader-safe namespace plugin shape" becomes a check of `Name()`/`Inject()`.
- `crash_recovery_test.go` drives the real loop end to end (POSIX only; DSH skips win32, the Go test
  does too):
  - `persists the complete request before model dispatch` — after the SIGKILL the durable log is
    exactly `agent/inbox/spliced, turn/start, agent/inbox/spliced, step/start, system/message,
    user/message, request/header, request/context, step/end, turn/end`, with the synthetic closer
    giving `turn/end` reason `interrupted`.
  - `persists tool intent before a side effect and repairs its missing result as unknown` — the
    assistant message and `tool/call` are durable, and the closer synthesizes the `tool/result` with
    error `{name: ToolOutcomeUnknownError, code: TOOL_OUTCOME_UNKNOWN}` whose text ends
    "Do not retry blindly."
