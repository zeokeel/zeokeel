status: done

# @deepseek-ai/dsh-session-format-v3-to-v4 → sessionformatv3tov4

All `src/` files and every spec case are ported. The assertions that adopt an artifact into a
detached `@deepseek-ai/dsh-session` Session (`Session.fromRestore`, `surface.nodes`,
`deriveMessages`, the image-offload projection) now run against the ported
`packages/core/session`; the fork cases run against `session.NewSession`/`BuildForkSeed`, the
ported TokenMeter and ToolResultPruner.

| DSH source | Go file | Notes |
|---|---|---|
| package.json | package.go | `PackageName` |
| src/index.ts | index.go | doc of the export list |
| src/codec.ts | codec.go | `ReleasedV4Codec`, `ReleasedV4SessionFormatCodec` (Codec + CurrentEncoder), `AssertV4RowAdmission` |
| src/content.ts | content.go | `MigrateV3Content`, `MigrateV3EventContent` |
| src/developer.ts | developer.go | `AssertV4DeveloperData` |
| src/extension-identities.ts | extension_identities.go | `ReleasedV3EventTypes`, `NamespaceV3OpaqueEvent` |
| src/facts.ts | facts.go | `HistoricalChildCatalogSource`, `ChildCatalogSource`, `ChildCatalogFact`, `CatalogFact`, `ChildCatalogSubject` |
| src/fork-result.ts | fork_result.go | `AssertV4ForkResult` |
| src/message-sources.ts | message_sources.go | `AssertV4MessageSources`, `AssertV4SourceRowAdmission` |
| src/migration.ts | migration.go | `SessionFormatV3ToV4`, `CreateSessionFormatV3ToV4` |
| src/references.ts | references.go | `RemapV3References` |
| src/relationships.ts | relationships.go | `AssertV4LifecycleRelationships` |
| src/retired-syntax.ts | retired_syntax.go | `AssertV4RetiredSyntax` |
| src/sources.ts | sources.go | `MessageTransform`, `MapEventMessages`, `RewritePluginSource`, `RewriteV3MessageSource` |
| src/system-message.ts | system_message.go | `AssertV4SystemMessageFields` |
| src/tool-role.ts | tool_role.go | `LiftToolResult`, `AssertV4ToolResultMessage` |
| src/validation.ts | validation.go | `AssertReleasedV4Header`, `RestoreReleasedV4Artifact`, `ValidateDeliveryAccepted`, `AssertReleasedV4Relationships` |
| src/testing/validation.ts | testing_validation.go | `AssertReleasedV4Artifact` |
| — | deps.go | Go-only: re-export `ReleasedV3SessionFormatCodec` (v2-to-v3), released V2 codec and V3 header check imports |
| — | js.go | Go-only JS-semantics helpers (`String()`, node `path.isAbsolute`, decimal/safe-integer checks) |
| tests/attribution.spec.ts | attribution_test.go | incl. adoption + `deriveMessages` |
| tests/canonical.spec.ts | canonical_test.go | all cases (incl. the noncanonical `sourceEventSeqs: []` rejection) |
| tests/catalog-completion.spec.ts | catalog_completion_test.go | |
| tests/codec.spec.ts | codec_test.go | top-level `it`s grouped in `TestNativeCatalogFacts` |
| tests/content.spec.ts | content_test.go | |
| tests/corpus.spec.ts | corpus_test.go, interop_test.go | fixtures in `testdata/` (see `testdata/ORIGIN.md`) |
| tests/developer-relationships.spec.ts | developer_relationships_test.go | incl. `surface.nodes` + `deriveMessages` |
| tests/developer.spec.ts | developer_test.go | |
| tests/fork.spec.ts | fork_test.go | Go-only reconstructed fork fixture; nested grandchild fork and pruned-fork round trip ported |
| tests/interrupted-turn.spec.ts | interrupted_turn_test.go | incl. `deriveMessages`, with and without the image-offload projection |
| tests/message-sources.spec.ts | message_sources_test.go | |
| tests/migration.spec.ts | migration_test.go | |
| tests/open-vocabulary.spec.ts | open_vocabulary_test.go | |
| tests/relationships.spec.ts | relationships_test.go | incl. `deriveMessages` roles/sources |
| tests/retired-content.spec.ts | retired_content_test.go | |
| tests/retired-syntax.spec.ts | retired_syntax_test.go | |
| tests/sources.spec.ts | sources_test.go | |
| tests/system-message.spec.ts | system_message_test.go | |
| tests/tool-role.spec.ts | tool_role_test.go | |
| tests/validation.spec.ts | validation_test.go | |
| — | helpers_test.go | Go-only test helpers: the real first-party catalog (installed Session validation included), `adoptDetached`, message derivation helpers |

## Bidirectional evidence (`interop_test.go`)

`tools/dshgolden/session-format-edges.mjs` runs only the published DSH v0.2.3-alpha.3 libs.
`v3-to-v4-write` restores a snapshot parent through the published
`historicalSessionFormatCatalog` and migrates it with
`createSessionFormatCatalogWithChildren([])` — the exact paths DSH's `corpus.spec` takes —
then encodes the current-version rows. `v3-to-v4-read` restores a written v4 log through the
installed catalog and validates it with `validateSessionLog`.

For every released-v3 corpus parent (20 files, both `sdk/` and `session/` profiles):

- **Go writes == DSH writes**: the physical v4 rows (header + one line per event, DSH member
  order, DSH escaping) are byte-identical.
- **Go writes, DSH reads**: DSH restores the Go bytes and `validateSessionLog` accepts them,
  reporting the same event count.

The fixture-layout fixups (`{{cwd}}`, `{{tools}}` → `{name, description:'', parameters:{}}`,
projected `seq`/`time`) are applied identically on both sides, as DSH's own
`scripts/session-fixture-layout.ts` does. Node and the published packages are required; a
missing one fails under `ZEOKEEL_REQUIRE_INTEROP` and skips otherwise.

## Deviations

- DSH throws; Go functions return `error` (`*sf.Error` / `*sf.UnsupportedMigrationError`). Messages are verbatim.
- Event-type sets (`ReadonlySet<string>`) are `map[string]bool`; `nil` stands for an omitted (`undefined`) set where DSH accepts one (`AssertV4RowAdmission`).
- `MigrateV3Content` returns `(content, changed, err)`; `changed == false` means the input slice is returned unchanged (DSH identity `===`). Other transforms return the same `*sf.Object` when unchanged.
- `ValidateDeliveryAccepted` returns `(id, ok, err)` instead of `string | undefined`.
- `CreateSessionFormatV3ToV4` returns an explicit nil stage on error to avoid a typed-nil interface.
- The released V2 codec is imported from v1-to-v2 (its owner); DSH imports the same object via the v2-to-v3 re-export.
- Tests: `Object.getPrototypeOf` checks have no Go counterpart (`*sf.Object` has no prototype) and are dropped; own-key checks (`Object.hasOwn`) are kept. `toBe` identity compares Go pointers.
- The specs' `Session.fromRestore` is `adoptDetached` (`session.ValidateRestoredSessionHeader`
  + `session.RestoreSession(..., SeedDetached)`). `session/end-seed` markers that DSH's
  `fromRestore` appends are produced by the same Go constructor, so event counts match.