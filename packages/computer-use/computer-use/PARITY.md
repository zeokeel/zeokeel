status: done

# PARITY — packages/computer-use/computer-use

DSH: `packages/computer-use/computer-use` (`@deepseek-ai/dsh-computer-use` v0.2.3-alpha.3).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`ComputerUseRegistry`, service `computerUse`, `Plugin`) |
| `src/brand.ts`, `src/types.ts` | `brand.go` (`ComputerUseProviderName`) |
| `tests/registry.spec.ts` | `registry_test.go` |

Loader row `@deepseek-ai/dsh-computer-use` → `Plugin{}` (no Config, no inject), provides
`computerUse` (`Key`, `*ComputerUseRegistry`).

## Deviations

1. `Register(ctx, name)` takes the caller's context explicitly (DSH: the Service method's
   caller-bound `this.ctx`) and returns `(dispose, error)` instead of throwing; the error text is
   verbatim. The registration is a `computerUse.register()` effect on the caller's fiber, so
   unloading the provider releases it.
2. `providerName` getter → `ProviderName() (name, ok)`.
