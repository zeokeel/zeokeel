status: done

# PARITY — packages/experimental/session-title-all-prompts-llm

DSH: `packages/experimental/session-title-all-prompts-llm` (`@deepseek-ai/dsh-session-title-all-prompts-llm`
v0.2.3-alpha.3). Loader row `@deepseek-ai/dsh-session-title-all-prompts-llm` → `Plugin{}` (name
`session-title-all-prompts-llm`, inject `sessionTitle`, `llm`, `sessions`). No Remote methods.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` |
| `tests/provider.spec.ts` | `provider_test.go` (all cases; the output-line parsing table is shared with first-prompt and covered by `TitleFromOutput` cases) |

## Deviations

Same as `session-title-first-prompt-llm` (hand-written emphasis matcher, `ResolveConfig(map)`,
non-HTML-escaping `JSON.stringify`). The `{currentTitle, messages}` frame keeps DSH member order.

## Not ported (not host behavior)

- README/locale files (descriptive metadata only; served from the npm build).
