status: done

# PARITY — packages/interaction/user-questions

DSH: `packages/interaction/user-questions` (`@deepseek-ai/dsh-user-questions` v0.2.3-alpha.3). Loader
row → `&Plugin{}` (no required inject; `sessionProjections` optional), service `userQuestions`
(`Key`, `*UserQuestionService`), Remote `userQuestions/answer` (unary, `agent` lookup → wire
`agentId`, `callId`, `answer`; result boolean) and `userQuestions/attachWait` (stream, `agent`,
`callId`, trailing `signal`; frames `{remainingMs}`).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`Ask`, `AskTimed`, `Answer`, `AttachWait`, `UserQuestionError` helpers, `OnRequest`, `Plugin`) |
| `src/projection.ts` | `projection.go` (`ApplyUserQuestionEvent`, `FoldUserQuestions`, `QuestionsOf`, `IsTimedAskUserQuestionSchema`, `ProjectionDefinition`) |
| `src/timed-wait.ts` | `timed_wait.go` (`TimedQuestionWait`) |
| `src/types.ts` | `types.go` |
| `tests/projection.spec.ts` | `projection_test.go` (every case) |
| `tests/timed-wait.spec.ts` | `timed_wait_test.go` (every case; fake timers → short real durations and the `now` clock seam) |
| `tests/user-questions.spec.ts` | `user_questions_test.go` (every case except those listed below) |
| — | `e2e_test.go` (both Remote methods over the real Gateway) |

## Deviations

1. `UserQuestionError` is a `*dsherror.HarnessError` with `Name == "UserQuestionError"`
   (`NewUserQuestionError`, `AsUserQuestionError`). DSH's restoration of a structurally cloned
   error-like record becomes: a UserQuestionError found deeper in the error chain (e.g. wrapped by a
   transport) is re-created with that chain as cause.
2. Go answerers return `error`; a panicking answerer is contained as `PROVIDER_ERROR` with the panic
   text. The DSH cases for non-Error rejections and a namesake Error without a string code have no Go
   form and are not ported.
3. An agentless `Ask` dispatches with an unkeyed scope carrier: unscoped answerers see it,
   agent-scoped answerers do not (DSH: unscoped `ctx.waterfall`).
4. `AskTimed` takes `timeoutMs int64` (no non-integer case); the result is `TimedUserQuestionResult`
   (`Answer` or `Pending`+`CallID`, marshalling to the DSH union).
5. The queued-reply `WeakMap<Session>` is a map dropped on `session/disposed`; waits map is keyed by
   Agent identity as in DSH.
6. A thrown `UserQuestionError` crosses the Gateway as `gateway/internal` with its message (same as
   the DSH typert gateway for non-`RemoteError` failures).
7. `tool/ptc-dispatch` is declared here as `EventToolPtcDispatch` (DSH: declared by
   `dsh-tool-registry-ptc`, not yet ported).

## Not ported (not host behavior / not expressible in Go)

- `tests/user-questions.spec.ts` — `answers nothing when the composition carries no Session
  projections`. **Not expressible in Go**: the Go `agents` registry *requires* a `sessionProjections`
  service, so a composition without one cannot be built at all (DSH's registry accepts the omission
  and the service then sees a nil projection handle). The nil-handle branch of `continued` is covered
  by construction.
