status: done

# PARITY — packages/session/session-stats

DSH: `packages/session/session-stats` (`@deepseek-ai/dsh-session-stats` v0.2.3-alpha.3). Loader row →
`Plugin{}` (name `session-stats`, inject `sessionProjections`); registers the `sessionStats` unit
(stateVersion 1, summary-excluded).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` |
| `src/projection.ts` | `projection.go` |
| `src/types.ts`, `src/client.ts` | `types.go` |
| `tests/projection.spec.ts`, `loader-composition.spec.ts` | `projection_test.go` (selected cases) |

## Deviations

1. State is `*SessionStatsState` (embedding the view totals); the view is a fresh
   `*SessionStatsProjection` per call (DSH: a fresh object), so publication cadence matches.
2. Time/token figures are `float64`, counts `int`.
3. Malformed payloads fold to the same state (DSH would throw on property access).
