status: done

# PARITY — packages/session/session-title-first-prompt-llm

DSH: `packages/session/session-title-first-prompt-llm` (`@deepseek-ai/dsh-session-title-first-prompt-llm`
v0.2.3-alpha.3). Loader row `@deepseek-ai/dsh-session-title-first-prompt-llm` → `Plugin{}` (name
`session-title-first-prompt-llm`, inject `sessionTitle`, `llm`, `sessions`). No Remote methods.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` |
| `tests/provider.spec.ts` | `provider_test.go` (all cases) |
| `tests/loader-composition.spec.ts` | `load_composition_test.go` (first case), `load_composition_pi_ai_test.go` (second case) |
| `tests/provider.e2e.ts` | not ported (environment: needs a live model + `DEEPSEEK_API_KEY`) |

## Deviations

- `EMPHASIS_WRAPPER` uses a backreference RE2 cannot express; `emphasisInner` reproduces its greedy
  1–3-asterisk match with backtracking by hand.
- `apply(ctx, config)` → `Activate`; config validation is `ResolveConfig(map[string]any)` (the shared
  execution keys go through `session-title-llm`).
- `JSON.stringify` framing uses a non-HTML-escaping encoder.

## Tests

`status: done` — `tests/provider.spec.ts` is ported in full against fake adapters (no network) and
both loader-composition cases are ported:

- `tests/loader-composition.spec.ts` — `loads the service and one model provider with required
  deployment policy` — **ported** as `TestLoaderCompositionLoadsServiceAndOneModelProvider`: a
  real Loader starts `dsh-llm`, `dsh-session`, `dsh-session-projection`, `dsh-agent`,
  `dsh-session-title` (with its config) and this provider from a generated `cordis.yml`; every
  entry must activate; a registered adapter then receives the title request on `title-route` and
  the first-prompt title is stored with its message seq and provider/model identity.
- `titles a session on an inherited pi-ai route that cannot stop reasoning` — **ported** as
  `TestTitlesASessionOnAnInheritedPiAiRouteThatCannotStopReasoning`: the real Loader starts
  `dsh-llm-pi-ai` beside this row from one generated `cordis.yml`, with provider `gateway`
  (`api: anthropic-messages`, `reasoning: max`, a model whose `compat.forceAdaptiveThinking` is
  set) pointed at this build's standalone Messages mock server
  (`packages/test-support/llm-mock-server`, the counterpart of `llm-pi-ai/tests/mock-server.ts`).
  The logged `request/header` route is inherited, the title call is capped at `maxOutputTokens`
  64, and the wire body carries `thinking: {type: adaptive}` with
  `output_config.effort: low` — the route's least supported effort, not the logged `max` — while
  the stored title is the model's `hello` with the `gateway/adaptive-model` identity.
- `tests/provider.e2e.ts` — `replaces the fallback with a short model title`: not ported. DSH
  itself gates it on `describe.skipIf(!process.env.DEEPSEEK_API_KEY)` because it needs a live
  model; ZeoKeel has no API key or network access in this build, so it stays an environment-only
  case (HANDOFF §7 D13/D27).

## Not ported (not host behavior)

- README/locale files (descriptive metadata only; served from the npm build).
