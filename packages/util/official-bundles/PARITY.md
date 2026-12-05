status: done

# PARITY — packages/util/official-bundles

DSH: `packages/util/official-bundles` (`@deepseek-ai/dsh-official-bundles` v0.2.3-alpha.3)

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` |
| `src/bundles.ts` | `bundles.go` |
| `src/plugin-manager.ts` | `plugin_manager.go` |
| `src/catalog.generated.ts` | `catalog_generated.go` (converted verbatim) |
| `tests/official-bundles.spec.ts` | `official_bundles_test.go` |

## Deviations

1. Names: `SCREAMING_CASE` constants become Go identifiers (`PROFILE_TEMPLATES` → `ProfileTemplates`,
   `OFFICIAL_CONNECTOR_CATALOG` → `OfficialConnectorCatalog`, …). Every value is copied unchanged.
2. `ReadonlySet<string>` → `map[string]bool`; readonly arrays/records → slices/maps. Go cannot
   freeze them: treat them as read-only.
3. `PROFILE_TEMPLATES` is a Go map; `ProfileTemplateNames` (Go-only) gives DSH's record order.
4. `catalog_generated.go` was produced from `catalog.generated.ts` by a one-off text conversion
   (localized text keeps key order via `packagemanifest.Translations`). Regenerate it the same way
   when DSH regenerates the catalog.
