status: done

# PARITY — packages/session/session-title-llm

DSH: `packages/session/session-title-llm` (`@deepseek-ai/dsh-session-title-llm` v0.2.3-alpha.3). A library:
no Loader row, no Remote methods.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` |
| `tests/llm.spec.ts` | `llm_test.go` (all cases; fake adapters, no network) |

## Deviations

- `resolveSessionTitleLlmConfig(config)` → `ResolveSessionTitleLlmConfig(map[string]any)`: validates the
  plain config object (unknown keys, positive integers, route pair) like DSH and returns
  `ResolvedSessionTitleLlmConfig` (optional route as `*string`).
- `SessionTitleLlmConfigFields` is a function returning `[]schemastery.Prop` in DSH order.
- `executeSessionTitleLlm(ctx, …)` → `ExecuteSessionTitleLlm(ctx, …)`; it reads the `llm` service from ctx
  and errors when it is unavailable. The returned options are not frozen (Go has no deep freeze).
- `selectReasoningEffort` returns `""` for undefined.
- An `error` / `aborted` terminal finish is a `*FinishError{Message, Code}` (DSH: `Error` with `code`).
- The `MessageSourceMap` / `LlmRequestPurposeMap` / `SessionEventMap` declaration merges are the constants
  `MessageSourceKind`, `RequestPurpose`, `EventTitleLlmRequest`.

## Not ported (not host behavior)

- README files (descriptive only; served from the npm build).
