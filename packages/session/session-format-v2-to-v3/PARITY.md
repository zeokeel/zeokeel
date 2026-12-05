status: done

# @deepseek-ai/dsh-session-format-v2-to-v3 → sessionformatv2tov3

| DSH source | Go file | Notes |
|---|---|---|
| package.json | package.go | `PackageName` |
| src/index.ts | index.go | re-export `ReleasedV2SessionFormatCodec` (from v1-to-v2) |
| src/codec.ts | codec.go | `ReleasedV3Codec`, `ReleasedV3SessionFormatCodec`, `AssertV3RowAdmission` |
| src/migration.ts | migration.go | `SessionFormatV2ToV3` |
| src/validation.ts | validation.go | `AssertReleasedV3Header`, `RestoreReleasedV3Artifact`, `AssertV3EventAdmission` |
| src/payload.ts | payload.go | unexported (not in index.ts) |
| src/references.ts | references.go | unexported (not in index.ts) |
| — | helpers.go | Go-only panic/recover plumbing, `jsString`, JSON helpers |
| tests/catalog.ts | catalog_test.go | `v3Catalog` (+ `emptyKnownCatalog` for specs composing with `new Set()`) |
| tests/admission.spec.ts | admission_test.go | |
| tests/canonical-envelopes.spec.ts | canonical_envelopes_test.go | |
| tests/canonical-regressions.spec.ts | canonical_regressions_test.go | |
| tests/combined-migration.spec.ts | combined_migration_test.go | |
| tests/content-admission.spec.ts | content_admission_test.go | |
| tests/migration.spec.ts | migration_test.go | |
| tests/preset-migration.spec.ts | preset_migration_test.go | |
| tests/structural-regressions.spec.ts | structural_regressions_test.go | |
| — | helpers_test.go | Go-only test helpers; private copy of `KNOWN_SESSION_EVENT_TYPES` (dsh-session not ported) |

## Deviations

- DSH throws; internals panic with a typed failure, exported functions return `error`. Messages are verbatim.
- `AssertV3EventAdmission` and `AssertV3RowAdmission` are exported as named in DSH even though `index.ts` only re-exports through `export *`; payload/reference helpers stay unexported as in DSH (they are not in index.ts).
- Tests: `deepFreeze`/`Object.freeze` inputs are replaced by JSON-image before/after comparisons; `toBe` identity checks compare Go pointers (artifact, event and data objects).
