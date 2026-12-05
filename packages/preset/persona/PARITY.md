status: done

# PARITY — packages/preset/persona

DSH: `packages/preset/persona` (`@deepseek-ai/dsh-persona` v0.2.3-alpha.3). Loader row
`@deepseek-ai/dsh-persona` → `&Plugin{}` (name `persona`, inject `systemPrompt`; Config
`{prefix: string (required), suffix: string = '', complete: boolean = false, includeRuntimeContext: boolean = true}`).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`Config`, `ConfigSchema`, `Apply`, `Plugin`; re-exported section names) |
| `tests/persona.spec.ts` | `persona_test.go` (every case; the `it.each` case loops over both inputs) |
| `locale/*.json` | — (only `meta.title`) |

## Deviations

1. `Apply(ctx, config)` returns an error instead of throwing; the registrations are effects owned by
   `ctx`, so disposing the plugin's fiber reveals the inherited or earlier same-scope persona, as in DSH.
2. `IncludeRuntimeContext` is a `*bool`: nil (DSH `undefined` when `apply` bypasses schema defaults)
   keeps runtime context, the same as `true`.
3. Go-only extra test `TestRejectsAConfigWithoutPrefix` covers the required `prefix` in `ConfigSchema`.
