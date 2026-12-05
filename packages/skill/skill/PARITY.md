status: done

# PARITY — packages/skill/skill

DSH: `packages/skill/skill` (`@deepseek-ai/dsh-skill` v0.2.3-alpha.3). Loader row
`@deepseek-ai/dsh-skill` (bundle/base `id: skill`) provides `ctx.skills` (`skill.Key`, service name
`skills`); event `skills/change` (`skill.EventChange`). No browser half.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`SkillRegistry`, `Plugin`, `RenderSkillContent`, `EscapeText`, types) |
| `src/error.ts` | `error.go` (`SkillError`, `SKILL_ERROR_CODES`) |
| `tests/skill.spec.ts` | `skill_test.go` |
| `locale/*.json` | not ported (plugin-manager metadata; served from the npm artifact) |

## Deviations

1. **Caller context.** DSH binds `this.ctx` to the caller through the Cordis service proxy. Go has
   no proxy: `RegisterProvider(ctx, create)` and `Register(ctx, skill)` take the registering
   context explicitly (it selects the scope layer and owns the effect). Both return
   `(*cordis.Disposer, error)` instead of throwing.
2. **Async → sync.** `list`/`snapshot`/`get` and provider `List`/`Get` are blocking calls;
   `AbortSignal` is `SkillLookupOptions.Signal context.Context` (abort reason = `context.Cause`).
   `waitWithAbort` runs the provider call on a goroutine and abandons it when the signal fires.
   The control's `signal` is a `context.Context` cancelled with DSH's reasons.
3. **Typed provider contract.** The array-or-observation return is always a
   `SkillProviderObservation` (`CompleteObservation(...)` is the array shorthand), so the
   "list() must return an array or { candidates, complete } observation" check and the
   non-string / non-boolean / non-object field checks are unrepresentable and not ported. The
   string-level checks (name grammar, empty description, finite rank, provider mismatch, loaded
   name/description, runtime name/description) keep DSH's texts.
4. **Identity.** Provider identity is the registration record pointer (Go interface values may not
   be comparable). Scope ids for cache keys live in a plain map (no WeakMap).
5. **Change notification.** `skills/change` goes through `ctx.Emit`; the kernel contains and logs
   listener panics itself (DSH logs `skills/change listener threw/rejected: …` through
   `ctx.logger`). Provider-skip warnings render the error JS-style (`<name>: <message>`); the
   hostile-`toString` case is unrepresentable.
6. `Config.CollectCacheMaxEntries` is `*float64` so an explicit `0` fails like DSH while an absent
   value takes the default (128).
