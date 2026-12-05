status: done

# PARITY — packages/util/error

DSH: `packages/util/error` (`@deepseek-ai/dsh-error` v0.2.3-alpha.3)

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` |
| `tests/error.spec.ts` | `index_test.go` |

## Deviations

1. **Go package name `dsherror`.** The directory-derived name `error` would shadow the predeclared
   `error` type in every importer, so the package is `dsherror` (import path unchanged:
   `github.com/zeokeel/zeokeel/packages/util/error`).
2. **No subclasses.** `HarnessError` is a struct (`Name`, `Code`, `Message`, `Cause`). A package
   error embeds `*HarnessError` and is built with `Named("<TypeName>", …)` so `Name` matches DSH's
   `new.target.name`. `Coded` / `CodeOf` route on the code through any wrapping, replacing
   `instanceof HarnessError`.
