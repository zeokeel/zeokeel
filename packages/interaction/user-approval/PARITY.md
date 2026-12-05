status: done

# PARITY — packages/interaction/user-approval

DSH: `packages/interaction/user-approval` (`@deepseek-ai/dsh-user-approval` v0.2.3-alpha.3). Loader
row → `&Plugin{}` (inject `sessionProjections`; optional `systemPrompt`; Config
`{policy: 'ask'|'never' = 'ask'}`), service `approval` (`Key`, `*ApprovalService`). No Remote methods.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`ApprovalService.Request/SetPolicy/OverrideOf/Config`, `SetApprovalPolicy`, `ApprovalStateDefinition`, `OnRequest`, `Plugin`) |
| `src/types.ts` | `types.go` (outcomes, `approval/asked|decided|policy` payloads, `approval/request` event) |
| `tests/approval.spec.ts` | `approval_test.go` |
| `tests/projection.spec.ts` | `approval_test.go` (long history, replacement service, required registry) |

## Deviations

1. `Request` returns `(ApprovalOutcome, error)`; the idle-ask precondition and append failures are
   errors (messages verbatim).
2. The answerer waterfall runs in a goroutine raced against `Signal`; a late answer or error is
   discarded. A panicking answerer is contained as `unavailable`.
3. Cordis `{ prepend: true }` has no Go waterfall form. The `never` policy is decided in `Request`
   before any dispatch, so no registration order can bypass it (the two prepend cases hold by
   construction and are not ported separately).
4. Policy-switch notices are injected through `Agent.Inject` with source kind `user-approval`.

## Not ported (not host behavior / not expressible in Go / covered elsewhere)

- `tests/projection.spec.ts` cases about asynchronous service readiness ordering (`the handle is
  delivered after dispose`, the prompt service restarting later, a registration failure during
  activation) — **not expressible in Go**: every case spies on the projection registry's
  asynchronous `register` so the handle resolves after the fiber was disposed. Go plugin activation
  is synchronous and a handle cannot arrive after the owning fiber is gone, so the interleaving does
  not exist.
- `tests/approval.spec.ts` observer-throw containment cases (`approval/asked` / `approval/decided`
  observers) — **covered elsewhere**: containment is provided by the kernel's `session/event`
  dispatch (`cordis.Emit`, `github.com/zeokeel/zeokeel-kernel`), which owns those tests; this package
  only emits the events.
- `tests/approval.spec.ts` — `propagates an append failure` — **not expressible in Go**: it needs a
  Session whose `append` fails on demand. `*session.Session` has no failing-append seam; a failing
  append is an invariant violation in Go, not an injectable state. The precondition error path it
  also exercises is covered by `TestRequestFailsBeforeAppendingWhenNoTurnHasOpened`.
