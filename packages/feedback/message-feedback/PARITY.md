status: done

# PARITY — packages/feedback/message-feedback

DSH: `packages/feedback/message-feedback` (`@deepseek-ai/dsh-message-feedback` v0.2.3-alpha.3).
Loader row → `&Plugin{}` (inject `sessionPersistence`, `sessions`; config `maxNoteBytes`, required
positive integer): provides `messageFeedback` (`Key` → `*MessageFeedbackService`) and the Remote
methods `messageFeedback/list`, `messageFeedback/put`, `messageFeedback/delete` (one `request`
argument each). Session events `feedback/message-put`, `feedback/message-delete`; Host event
`feedback/committed` (parallel, argument `sessionpersistence.SessionInspection`).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`MessageFeedbackService`, `NewMessageFeedbackService`, `Plugin`, `ConfigSchema`) |
| `src/types.ts` | `types.go` |
| `tests/helpers.ts` | `helpers_test.go` (in-memory `testPersistence`, message fixtures) |
| `tests/message-feedback.spec.ts` | `message_feedback_test.go` |
| `tests/loader-composition.spec.ts` | `composition_test.go` (real `session-persistence-jsonl`, composed directly instead of through a YAML Include) |
| — | `message_feedback_test.go` `TestGatewayEndToEnd` (Go-only: the three Remotes over the real Gateway) |

## Deviations

1. **Results.** The `ok/value | ok/error` unions are `MessageFeedbackResult[T]`; the failure union
   is one `MessageFeedbackFailure` struct whose `MarshalJSON` writes only its variant's members in
   DSH order. Go values are copies, so DSH's `Object.freeze` snapshots need no counterpart.
2. **Payload validation.** The zod schemas (`putSchema`, `deleteSchema`, `z.uuid()`, the
   category enum, JS `trim()` whitespace) are hand-written validators over the stored `sf.Value`;
   a malformed stored record fails `list/put/delete` with an error, as DSH's `parse` throws.
3. **Strict request codec.** `MessageFeedbackRating` and `FeedbackCategory` reject values outside
   their literal unions, and `MessageFeedbackPutRequest` requires `sessionId`, `messageId`,
   `rating` and `ifVersion` (null allowed) to be present.
4. **Serialization (decision D11, same-session FIFO).** Operations of one Session chain onto a
   per-Session tail channel, the counterpart of DSH's promise tail, so they run in arrival order
   (FIFO). `queue_test.go` pins the chain itself (`TestRunsOneSessionsOperationsInArrivalOrder`) and
   the ordering through the public API (`TestPublicOperationsObserveTheirPredecessorsCommittedEvent`:
   a queued put reads, and therefore commits, only events of its predecessor). Disposal closes
   admission and waits for every admitted operation, as DSH's drain.
5. **Time and ids.** `Date.now()` is the package variable `now` (test seam for DSH's fake timers);
   `randomUUID` is a crypto/rand RFC 9562 v4 UUID.
6. **`feedback/committed`** is dispatched with `ctx.ParallelAsync` (awaits listeners); a listener
   failure is not reported back (DSH logs a rejected observer).
7. **Live checkpoint comparison** (`isDeepStrictEqual(stored[0], last)`) compares the events' DSH
   JSON encodings.

## Not ported (not host behavior / covered elsewhere)

- `tests/message-feedback.spec.ts` — `publishes the exact Gateway namespace and Remote method names`
  (introspects the `remoteMethods` marker). **Covered elsewhere**: `TestGatewayEndToEnd` in
  `message_feedback_test.go` calls all three Remote methods by their wire names through the real
  Gateway, which is what the marker introspection asserts. The Go registry has no `remoteMethods`
  marker object to introspect.
