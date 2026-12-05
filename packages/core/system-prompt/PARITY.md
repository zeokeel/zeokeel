status: done

# PARITY — packages/core/system-prompt

DSH: `packages/core/system-prompt` (`@deepseek-ai/dsh-system-prompt` v0.2.3-alpha.3). Loader row
`@deepseek-ai/dsh-system-prompt` → `&Plugin{}` (inject `sessionProjections`); service `systemPrompt`
(`Key`, `*SystemPrompt`). No Remote methods.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` |
| `src/admission.ts` | `admission.go` |
| `src/projection.ts` | `projection.go` (`SectionAdmissionsDefinition`, host-only `systemSections`, stateVersion 4) |
| `tests/system-prompt.spec.ts`, `admission.spec.ts`, `tool-order.spec.ts`, `scoped.spec.ts` | `system_prompt_test.go` (selected cases) |

## Deviations

1. Registration methods take the owner `cordis.Context` explicitly (DSH: the service proxy's caller) and
   return `(*cordis.Disposer, error)` instead of throwing.
2. Section/context `order` is `int` (DSH: any finite number), so the non-finite checks do not exist.
3. `text: string | fn` → `Text` + `TextFunc`; `interpolate`/`replacement`/`retirement` are pointers
   (nil = omitted). Variable providers return `(value, ok)`; `ok=false` is `undefined`.
   `PromptPresentation.Variables` is `map[string]*string` with `VariableNames` keeping registration order
   for the "registered variables" diagnostic.
4. `system-prompt/assemble` waterfall: register with `OnAssemble(ctx, listener)`; it filters by the scope
   carrier (`scope.ScopeTarget`) like dsh-scope dispatch. `AssembleContext.signal` is the
   `context.Context` passed to `Assemble`. `SystemUpdates` returns `([]SystemUpdate, error)`.
5. Per-Session retained sources are a map cleared on `session/disposed` (DSH WeakMap).
6. The `{{…}}` diagnostic preview is 16 UTF-16 code units, as in DSH. A surrogate pair cut at the
   boundary leaves U+FFFD where DSH leaves a lone surrogate, which is what Node writes for it on
   every UTF-8 boundary.
7. `toolOrder`'s `.default(undefined)` is `Default(nil)`; an omitted order stays omitted.
8. A tool provider reports a failure through `ToolProviderResult.Err` (DSH: the provider throws), which
   fails `Assemble`; `tools` uses it for an unavailable root registry or an invalid tool composition.
