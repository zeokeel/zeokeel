status: done

# @deepseek-ai/dsh-session-format-v1-to-v2 → sessionformatv1tov2

| DSH source | Go file | Notes |
|---|---|---|
| package.json | package.go | `PackageName` |
| src/index.ts | index.go | re-export `ReleasedV1SessionFormatCodec` (from v0-to-v1); other exports live in their files |
| src/codec.ts | codec.go | `ReleasedV2Codec`, `ReleasedV2SessionFormatCodec` |
| src/dispositions.ts | dispositions.go | `ReleasedV2EventDispositions`, `ReleasedV2EventTypes` |
| src/validation.ts | validation.go | `AssertReleasedV2Header`, `ReleasedV2Record`, `AssertReleasedV2Keys`, `RestoreReleasedV2Artifact`, `AssertReleasedV2PhysicalArtifact` |
| src/migration.ts | migration.go | `SessionFormatV1ToV2` |
| src/testing/validation.ts | testing_validation.go | `AssertReleasedV2Artifact` |
| (dsh-llm, not ported) | llm_assistant_stream.go | private copy of `AssistantStreamAccumulator`, `expandAssistantStream`, `BlockAssembler` |
| — | helpers.go | Go-only panic/recover plumbing, number/string helpers |
| tests/codec.spec.ts | codec_test.go | |
| tests/migration.spec.ts | migration_test.go | |
| tests/validation.spec.ts | validation_test.go | |
| — | helpers_test.go | Go-only test helpers (JSON literals, toMatchObject, toEqual) |

## Deviations

- dsh-llm is not ported; the parts the migration and test validator need are a private copy in `llm_assistant_stream.go` (unexported).
- DSH throws; internals panic with a typed failure and every exported function recovers it into an `error`. Messages are verbatim.
- `RestoreReleasedV2Artifact(artifact, known, relationshipHeaderVersion ...int)`: the optional TS parameter is variadic.
- `path.isAbsolute` → `filepath.IsAbs`; JS `trim()` → `strings.TrimSpace` (Unicode whitespace sets differ only on exotic code points).
- `appendStreamRecord` always copies a record before mutating (DSH mutates its own freshly-built records in place); the output is byte-identical.
- `src/testing/*` is exported from the main package (Go has no subpath exports) so sibling packages' tests can use it.
- Tests: codec.spec rows that feed throwing `Proxy` objects are not portable (Go JSON values cannot throw on access) and are omitted with a comment. `null` events are representable as nil `*sf.Object` and are tested.
