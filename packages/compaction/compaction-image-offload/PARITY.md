status: done

# PARITY — packages/compaction/compaction-image-offload

DSH: `packages/compaction/compaction-image-offload` (`@deepseek-ai/dsh-compaction-image-offload`
v0.2.3-alpha.3). Loader row → `&Plugin{}` (name `compaction-image-offload`, inject `agents`,
`sessions`): registers the `image/offload` Session message projection, an `agent/request-error`
waterfall listener and a `compaction/summary-error` waterfall listener.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`Plugin`), `package.go` |
| `src/image-offload.ts` | `image_offload.go` (`OffloadOldestImages`) |
| `src/projection.ts` | `projection.go` (`EventImageOffload`, `ImageOffloadTarget`, `ImageOffloadData`, `ImageOffloadProjection`) |
| `src/project-message.ts` | `project_message.go` (`OffloadMessageImages`) |
| `tests/projection.spec.ts` | `image_offload_test.go` (all cases) |
| `tests/image-offload.spec.ts` | `image_offload_test.go` (listener contract) + `loop_test.go` (the six loop-observable cases) + `summary_e2e_test.go` (the `summary image offload` suite) |

## Deviations

1. **Summary cancellation.** DSH's `signal?.throwIfAborted()` in the `compaction/summary-error`
   listener is a returned `compaction.SignalReason(signal)` (DSH `signal.reason`, which reads a
   composite signal's own reason where `context.Cause` cannot), and a failed `image/offload` append is
   returned too; `compaction.RecoverSummaryError` reports either as its error (DSH: the waterfall
   throws).
2. `OffloadOldestImages` returns the append/derive error (DSH throws).
3. `OffloadMessageImages` returns a new `llm.Message` (Go has no `deepFreeze`; messages are value
   types and the original content slice is not modified).
4. `instanceof LlmError` is a direct `*llm.LlmError` type assertion.

## Tests

`tests/image-offload.spec.ts` drives a real `AgentLoop`, a `BasicCompactionEngine`, `TokenMeter` and the
DeepSeek adapter's image inliner. Those are covered at two layers:

1. **Seam layer** (`image_offload_test.go`): the request-error listener through the real
   `agent/request-error` waterfall (`coreagent.Waterfall`) — exact selection, request-order counting
   after a surface replacement, a tool-result target, consecutive failures, delegation of
   other/exhausted failures, cancellation, and listener removal on dispose — plus the summary listener
   through `compaction.RecoverSummaryError` (delegation of non-offload errors, selected-span-only
   offload, exhaustion, cancellation).
2. **Loop layer** (`loop_test.go`, real `agentLoop` via `packages/test-support/agent-loop-testkit` with
   the scripted `MockAdapter`, whose `ThrowEntry` is DSH's `() => never` script entry):
   - `logs one exact image selection and retries without replacing the message` — two requests with
     `offloadedNames` `[]` then `[a, b]`, nothing delegated to `agent/request-error`, no `llm/retry`,
     exactly one `assistant/attempt`, no surface replacement and no `compaction/prune`, one durable
     `image/offload` decision naming the original node with `imageIndexes: [0,1]`, ordering
     `assistant/attempt` < decision < `assistant/message`, the next `request/header` reason `series`,
     and the durable message still unmutated.
   - `cancelling at failed-attempt settlement preserves images for later turns` — the cancel lands on
     `assistant/attempt`: `turn/end` reason `aborted`, one request, no decision, and the next turn
     re-sends the image un-offloaded.
   - `cancelling after an image omission stops retry and retains the committed selection` — the cancel
     lands on `image/offload`: one request, the decision is kept, and the next turn's request carries
     the offloaded image.

## Not ported

无。`tests/image-offload.spec.ts` 与 `tests/projection.spec.ts` 的每个具名用例都有 Go 对照；先前记在
`compaction-basic` PARITY 里的缺口也已随该包的八条用例一起补齐（本包的 summary 路径依赖它的交易）。

`tests/image-offload.spec.ts` 逐条对照：

| DSH case | Go test |
| --- | --- |
| `cancelling at failed-attempt settlement preserves images for later turns` | `TestCancellingAtFailedAttemptSettlementPreservesImages` |
| `cancelling after an image omission stops retry and retains the committed selection` | `TestCancellingAfterAnImageOmissionStopsRetry` |
| `logs one exact image selection and retries without replacing the message` | `TestLogsOneExactImageSelectionAndRetriesWithoutReplacingTheMessage` |
| `counts the adapter prefix in request order after a surface replacement` | `TestCountsTheAdapterPrefixInRequestOrderAfterASurfaceReplacement` (seam layer: the same facts through the real waterfall) |
| `offloads a tool-result image and leaves later images untouched` | `TestOffloadsAToolResultImageAndLeavesLaterImagesUntouched` (loop layer) |
| `advances across consecutive failures and preserves the first request snapshot` | `TestAdvancesAcrossConsecutiveFailuresAtTheLoop` (loop layer) + `TestAdvancesAcrossConsecutiveFailures` (seam layer) |
| `removes the recovery listener when its plugin is disposed` | `TestRemovesTheRecoveryListenersWhenDisposed` |
| `leaves every other failure to downstream recovery` | `TestLeavesOtherFailuresAndExhaustedImagesToDownstreamRecovery` |
| `delegates IMAGE_OFFLOAD_REQUIRED once nothing remains to offload` | `TestLeavesOtherFailuresAndExhaustedImagesToDownstreamRecovery` |
| the six `summary image offload` cases | `summary_e2e_test.go` (one test per case) |

`tests/projection.spec.ts` is covered by `TestPreservesMessageIdentityOriginalDataAndDerivedSnapshots`,
`TestReconstructsSelectionsThroughFoldResumeRestoreAndFork`, `TestCountsAllImagesInAToolResultWithoutChangingItsIdentity`
and `TestRejectsRepeatedOffloadsAndShadowedOrAssistantTargets`.
