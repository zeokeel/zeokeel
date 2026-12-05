status: done

# PARITY — packages/context/harness-dev-context

DSH: `packages/context/harness-dev-context` (`@deepseek-ai/dsh-harness-dev-context`
v0.2.3-alpha.3). Loader row → `&Plugin{}` (inject `systemPrompt`, `sessionProjections`, `webApp`):
two prompt sections (HARNESS_SOURCE, WEB_SURFACE orders), their runtime contexts, and the
host-only projection `harnessDevLegacyPrompt` (stateVersion 2) folding legacy admitted paragraphs.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` |
| `tests/harness-dev-context.spec.ts` | `harness_dev_context_test.go` (system-prompt assembly instead of a full agent loop, plus fold tests) |

## Deviations

1. `SourceRoot`: DSH resolves four directories above the package's source entry; Go resolves the
   module root from `runtime.Caller` (falling back to the executable's directory in stripped builds).
2. `webApp.getAdvertisedUrl()` failing yields an empty URL (DSH would throw out of the context
   callback); the `advertisedURL` seam exists for tests.
