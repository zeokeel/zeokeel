status: done

# PARITY — packages/util/package-manifest

DSH: `packages/util/package-manifest` (`@deepseek-ai/dsh-package-manifest` v0.2.3-alpha.3)

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (type re-exports only) |
| `src/types.ts` | `types.go` |
| `src/client-module.ts` | — not ported (browser module factory types) |
| — (no DSH spec) | `types_test.go` |

## Deviations

1. **`LocalizedText`** (`string | { en, [locale]: string }`) is a struct: `Text` for the literal form,
   `Locales` (ordered `[]LocaleText`) for translations. JSON (un)marshalling round-trips both forms
   and keeps key order, so `Values()` equals DSH's `Object.values`. Validation (required `en`,
   language-id keys) stays with each reader, as in DSH.
2. **`DshBundleManifest.patch`** (`string | string[]`) is `PatchPaths{Paths, Single}`; it marshals
   back in the spelling it was read with.
3. Optional booleans/numbers are pointers (`Private`, `ListedByDefault`, `Immediately`,
   `ManifestVersion`) so "absent" stays distinguishable, as DSH's readers require.
4. `client-module.ts` declares the browser module system's JS factory types
   (`ClientModuleFactory`, `ClientBundleRequire`, stylesheet descriptors); they have no host-side
   meaning and are not ported. `packages/client/modules` keeps its own validated
   `DshClientManifest` (it predates this package); the shapes are identical.
