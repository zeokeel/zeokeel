status: done

# PARITY — packages/browser-use/browser-use

DSH: `packages/browser-use/browser-use` (`@deepseek-ai/dsh-browser-use` v0.2.3-alpha.3).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`BrowserUseRegistry`, service `browserUse`, `Plugin`) |
| `src/brand.ts`, `src/types.ts` | `brand.go` (`BrowserUseProviderName`) |
| `tests/registry.spec.ts` | `registry_test.go` |

Loader row `@deepseek-ai/dsh-browser-use` → `Plugin{}` (no Config, no inject), provides
`browserUse` (`Key`, `*BrowserUseRegistry`).

## Deviations

1. `Register(ctx, name)` takes the caller's context explicitly (DSH: the Service method's
   caller-bound `this.ctx`) and returns `(dispose, error)` instead of throwing; the error text is
   verbatim. The registration is a `browserUse.register()` effect on the caller's fiber, so
   unloading the provider releases it.
2. `providerName` getter → `ProviderName() (name, ok)`.
