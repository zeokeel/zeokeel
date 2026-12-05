status: done

# PARITY — packages/compaction/compaction

DSH: `packages/compaction/compaction` (`@deepseek-ai/dsh-compaction` v0.2.3-alpha.3). Service
Definition package: no Loader row. Service key `compaction` (`Key`, interface `CompactionEngine`),
waterfall `compaction/summary-error`, Session events `compaction/start|summary|end|prune`, message
source kind `compact-checkpoint`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`CompactionEngine`, `CompactionTrigger`, `ManualCompactionError`, `CompactionAgentContext`, `ManualCompactAgentContext`, `OnSummaryError`/`RecoverSummaryError`) |
| `src/types.ts` | `types.go` (event payloads, `CompactionResult`) |
| `src/checkpoint.ts` | `checkpoint.go` |
| `src/tool-pairing.ts` | `tool_pairing.go` |
| `src/brand.ts` | `brand.go` |
| `tests/compaction.spec.ts` | `compaction_test.go` |
| `tests/tool-pairing.spec.ts` | `compaction_test.go` |

## Deviations

1. `CompactionEngine` is a Go interface (DSH abstract `Service` subclass); a backend provides it
   with `ctx.Provide(Key, engine)`, so fiber disposal unregisters it as in DSH.
2. `CompactionAgentContext` / `ManualCompactAgentContext` are structs (DSH plain objects);
   `RunMaintenance` is a function field shaped like `agent.Agent.RunMaintenance`.
3. `CompactCheckpointSource` returns an `llm.MessageSource` whose `Raw` holds
   `{kind, compactionId, sourceCommandId?}` in DSH key order; `DecodeCompactCheckpointSource`
   reads it back. The DSH `Object.freeze` has no counterpart.
4. Tool-pairing helpers take a `PairingSession` interface (`Surface()`, `EventAt`) and return
   `(bool, error)` with DSH's messages. The per-Session cache is weak for `*session.Session`
   (`weak` + `runtime.AddCleanup`, the DSH WeakMap) and identity-held for other implementations
   (test doubles). Folds are serialized by a package mutex.
5. `compaction/summary-error` is exposed as `OnSummaryError` / `RecoverSummaryError` over the
   kernel waterfall; the payload's `error` is a Go `error`. A listener returns `(bool, error)`:
   an error is DSH's throwing listener and rejects the dispatch (`next` and
   `RecoverSummaryError` report it).
6. `SummaryData` flattens DSH's `llmStreamCall` discriminated union: `LlmStreamCall` true requires
   `RawOutput` (not enforced by the type).
