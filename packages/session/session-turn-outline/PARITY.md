status: done

# PARITY — packages/session/session-turn-outline

DSH: `packages/session/session-turn-outline` (`@deepseek-ai/dsh-session-turn-outline` v0.2.3-alpha.3).
Loader row → `Plugin{}` (name `session-turn-outline`, inject `sessionProjections`); registers the
`turnOutline` unit (stateVersion 2, summary-excluded, view = `[]TurnOutlineEntry`).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` |
| `src/projection.ts` | `projection.go` |
| `src/types.ts`, `src/client.ts` | `types.go` |
| `tests/projection.spec.ts` | `projection_test.go` (selected cases) |

## Deviations

1. Preview lengths count UTF-16 code units like DSH; clipping decodes back through UTF-16, so a split
   surrogate pair becomes U+FFFD (DSH keeps the lone surrogate).
2. Draft-only applies share the `Turns` slice (same data pointer and length), which is the identity the
   registry compares.
