status: done

# PARITY — packages/context/session-reference

DSH: `packages/context/session-reference` (`@deepseek-ai/dsh-session-reference`
v0.2.3-alpha.3). Loader row `@deepseek-ai/dsh-session-reference` → `&Plugin{}`
(name `session-reference`, inject `sessionQuery`, `sessions`,
`sessionProjections`). Provides `ctx.sessionReferenceResolver`; one Remote
method `sessionReferenceResolver/candidates`; config `maxReferences` (3),
`candidateLimit` (50), `maxReferenceBytes` (absent), `referenceContextFraction`
(0.2).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `package.go`, `index.go` |
| `src/config.ts` | `config.go` |
| `src/types.ts` | `types.go` |
| `src/uri.ts` | `uri.go` |
| `src/serialization.ts` | `serialization.go` |
| `src/projection.ts` | `projection.go` |
| `src/spill.ts` | `spill.go` |
| `tests/session-reference.spec.ts` | `uri_test.go`, `projection_test.go`, `resolver_test.go`, `harness_test.go` |
| `tests/loader-composition.spec.ts` | not ported (Loader composition; the row is mounted plugin-by-plugin) |
| `locale/*`, `README*` | not ported (docs) |

## 已移植的行为

- Canonical URI round-trip for arbitrary session ids, `@[label](uri)` mentions
  (label escaping), bare-URI extraction, and the malformed/non-canonical/non
  string payload rejections.
- Tag-safe JSON: the serialized text carries no literal `<` (`\u003c`) while
  `>` and `&` stay literal, exactly as DSH's `JSON.stringify` + replaceAll.
- Projection: only current `user/message` (user or compaction-checkpoint
  sources) and `assistant/message` text, with snapshot metadata (id, label,
  cwd, capturedThroughSeq) and retention stats.
- Byte-bounded retention: message dropping (checkpoints and the newest message
  protected), then head/tail truncation with the exact omitted-byte notice, per
  reference and independently for up to three references; an un-fittable
  snapshot returns the `SESSION_REFERENCE_BUDGET_EXCEEDED` failure.
- Spill: intact previews save nothing; truncated previews save the full
  projected transcript (per-reference file name, `session-reference` source)
  and report the locator; missing storage reports `storage-not-configured`,
  a failed save `save-failed`.
- Preparation: content returned verbatim, the untrusted prompt envelope
  (prefix/suffix and tag-safe JSON), the durable `session-reference` /
  `recall` source with per-reference capture facts, self/duplicate/excess/cap
  validation, read-failure and cancellation codes.
- Budget: fixed `maxReferenceBytes` never consults the model; otherwise the
  floor (64 KiB) for an absent `ctx.llm` or a `NO_ADAPTER` route, and
  `max(floor, contextWindow × 4 × fraction)` for a resolved route; other
  model-info failures propagate.
- Discovery: candidate matching (fuzzy labels/display titles, substring ids and
  cwds), working-directory affinity ranking with the search rank breaking
  ties, attached titles from live projections, cold titles from the projection
  cache, id fallback, the subagent label preferring the display title, the
  Remote face's configured limit and canonical mentions.
- Pre-step: canonical mentions in direct user messages are replaced and each
  snapshot is placed right after the message that cited it; plugin and ordinary
  messages pass through; a rejected step is left untouched.

## 偏离

1. **Configured services are resolved by name and asserted to interfaces**
   (`SessionQuery`, `Sessions`, `Projections`, `ProjectionCache`, `ModelInfo`,
   `spill.SpillStore`). The kernel's typed service store cannot be filled with a
   different concrete type, so a composition binds by DSH service name and the
   suite builds the resolver through the exported `New(ctx, config, Bindings)`
   (DSH's constructor) with fakes.
2. **`settleWithCancellation` runs the work on a goroutine** and returns the
   caller's cancellation as `SESSION_REFERENCE_CANCELLED`; the work keeps its
   owner, and a late result is dropped, as DSH's un-cancelled promise behaves.
3. **`StringifyTagSafeJSON`** uses `json.Encoder` with `SetEscapeHTML(false)`
   and then rewrites `<`, so the bytes match DSH's `JSON.stringify` output
   (Go's default marshaler would also escape `>` and `&`).
4. **Candidate ordering** uses a stable insertion sort over the affinity tiers
   instead of `Array.prototype.sort` with a comparator; the ordering is the
   same (stable by search rank within a tier).
5. **`referenceBudget`** reads the model-info failure's code through
   `dsherror.CodeOf`; DSH checks `error instanceof LlmError && code ===
   'NO_ADAPTER'`.

## Tests

The suite ports `tests/session-reference.spec.ts` case by case over the DSH
fakes (`harness_test.go` builds the resolver through `New(ctx, config,
Bindings)` with fake `sessionQuery`/`sessions`/projections/cache/llm/spill
services, DSH's `ctx.provide` fakes):

- URI/mention round-trip and rejections (`uri_test.go`).
- Spill outcomes, budget rules, discovery and preparation (`resolver_test.go`),
  including candidate matching/ranking, the subagent display label, the Remote
  face, pre-step replacement, byte-bounded retention, per-reference limits and
  the fixed-prompt failure.
- Backfilled cases:
  `TestReadsAnAttachedSessionsCurrentTitleAheadOfAnyCheckpoint` (the live
  projection beats the write-behind checkpoint, no log read),
  `TestLabelsAColdSeededSessionFromItsCachedTitleAndAnUncachedOneByID` (cached
  title for the fork, id fallback otherwise, no log read),
  `TestPropagatesLookupErrorsAndCancelsAnUnresolvedLookupWithoutReadingSources`
  (a rejecting model lookup keeps its error; a hanging one settles as
  `SESSION_REFERENCE_CANCELLED` and no surface is read),
  `TestKeepsTargetReplayIndependentAfterSourceMutationCompactionAndDeletion`
  (real Sessions: the target's transcript and its replay are unchanged after
  the source grows, is compacted and disappears), and
  `TestRecordsTheCurrentSourceFormatGenerationWithoutRebasingItsFrozenSequence`
  (the durable capture carries the snapshot's format generation and watermark
  verbatim).

- `tests/loader-composition.spec.ts` "logs a bounded preview and reads the
  full immutable spill owned by the target" — **covered elsewhere, not as one
  Loader run**: it composes `session` + `session-projection` +
  `working-directory` + `system-prompt` + `tools` + `tool-registry-native` +
  `fs-local` + `tool-fs` + `session-query-sqlite` + `spill-local` + this row and
  then calls the real `read` tool over the spill file. The observations it makes
  are covered by `TestRetainsCompactCheckpointsAndTheLatestMessageWithinAnExactByteBudget`
  and `TestKeepsPerReferenceLocatorsDistinctBesideAnIntactReference` (bounded
  preview plus `## Reference omissions` notices), `spill-local`'s own suite
  (file layout under the target session directory) and `tool-fs` (reading the
  saved snapshot back). Every other case of `session-reference.spec.ts` is
  ported above.

## 未移植（非宿主行为）

- `locale/*`, `README*`, `*.tsx`, TypeScript-only assertions and branded
  `SessionId`/`SpillLocator` types.
