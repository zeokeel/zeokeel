status: done

# PARITY — packages/util/brand

DSH: `packages/util/brand` (`@deepseek-ai/dsh-brand` v0.2.3-alpha.3)

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` |
| `tests/brand.spec.ts` | `index_test.go` |

## Deviations

1. A brand is a Go defined type (`type SessionId string`); `Branded` / `BrandedNumber` are type-set
   constraints rather than intersection types. `BrandString` / `BrandNumber` are identity
   conversions, exactly as in DSH. The type-level `expectTypeOf` assertion becomes a compile-time
   assignment in the test.
