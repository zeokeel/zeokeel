status: done

# PARITY — packages/session/session-format-v0-to-v1

DSH: `packages/session/session-format-v0-to-v1` (`@deepseek-ai/dsh-session-format-v0-to-v1`).

There are 124 DSH cases, counting each `it.each` row as one case. All 124 are ported as
`t.Run` subtests that keep the DSH test names. Two of them could not be transcribed
literally and use a Go substitute for one assertion or fixture member (see Deviations 6–7);
both assert the same behaviour. Go-only tests were added: `TestReleasedV0EventTypesOrder`,
`TestJSLiteralHelper`, `TestFieldRewritesMatchDSHPipeline`, `TestStageRewritesMatchDSH`.

## Files

| DSH file | Go file |
| --- | --- |
| `src/codec.ts` | `codec.go` |
| `src/migration.ts` | `migration.go` |
| `src/validation.ts` | `validation.go`, `validation_helpers.go` |
| `src/payload-validation.ts` | `payload_validation.go` |
| `src/relationships.ts` | `relationships.go` |
| `src/dispositions.ts` | `dispositions.go` |
| `src/index.ts` | `index.go`, `package.go` |
| `src/testing/restore.ts` | `testing_restore.go` |
| `src/testing/validation.ts` | `testing_validation.go` |
| `tests/codec.spec.ts` | `codec_test.go` |
| `tests/legacy.spec.ts` | `legacy_test.go` |
| `tests/migration.spec.ts` | `migration_test.go` |
| `tests/relationships.spec.ts` | `relationships_test.go` |
| `tests/validation.spec.ts` | `validation_test.go`, plus `TestReleasedV0EventTypesOrder` |
| (Go only) | `interop_test.go`: bidirectional field-rewrite parity with the published DSH libs |
| (Go only) | `helpers_test.go`: a relaxed JS-literal parser and vitest-like assertions (`toEqual`, `toMatchObject`, `toThrow`) |

Fixtures are kept as the DSH JS object literals. `helpers_test.go` converts them to JSON and
parses them into ordered `sf` values. Results are compared with `sf.DeepEqual`. Wherever an
output is later persisted, the test also compares `sf.Stringify` output, so key order is
checked as well.

## Bidirectional evidence (`interop_test.go`)

`tools/dshgolden/session-format-edges.mjs` runs only the published DSH v0.2.3-alpha.3 npm
libs (`frontend/node_modules/@deepseek-ai/*/lib`). Its `v0-to-v1-write` command restores a
released-v0 log through DSH's production decoder and `sessionFormatV0ToV1` stage (the
`src/testing/restore.ts` facade), and `v0-to-v1-read` decodes released-v1 rows.

- `testdata/field-rewrites/legacy-coherent.jsonl` is a coherent released-v0 log that exercises
  every rewrite this edge performs: legacy `user/message` / `assistant/message` (the
  `provenance` source key) / `tool/result` identities incl. a replacement that inherits the
  cited message id, wrapped and flat `steering/message`, `request/header` `messagePrefix`
  removal, `llm/retry` id derivation + chain reuse + explicit id, `compact/*`→`compaction/*`
  renames with the deterministic derived compaction id and the `user/message` checkpoint
  source, and every accepted old turn ending (`completed`, `aborted`, `disposed`, `error`
  with `failure`, with `message`+`code`, and with `message` only).
- Direction 1 (**DSH writes, Go reads**): DSH's own decoder + stage over that log must equal
  the Go artifact value for value and member order.
- Direction 2 (**Go writes, DSH reads**): the Go artifact is written as the shared v1
  physical layout (frozen released-v1 framing: `type` first, then the released header
  members; one row per event) and DSH must decode and validate it back to the same artifact.
  The published released-v1 codec is a frozen reader with no encoder, so this edge is
  compared logically rather than by DSH-produced bytes.
- `testdata/field-rewrites/stage-only-v0.jsonl` covers the rewrites that cannot appear in a
  valid artifact (`compaction/prune` renaming outside a group, the `session/end-seed`
  compaction reset, unknown-event pass-through). `TestStageRewritesMatchDSH` compares them
  against DSH's stage directly, as DSH's `migration.spec` does.

Node and the published packages are required; a missing one fails under
`ZEOKEEL_REQUIRE_INTEROP` and skips otherwise (`internal/testenv`).

## Deviations

- **Panic/catch internal validator style.** The internal validators in `relationships.go`,
  `payload_validation.go` and the codec row decoder follow the DSH `throw` control flow. They
  use `throw`/`throwf`/`must`/`check`, which panic with a private `failure{err}` value. Each
  exported entry point recovers it with `defer catch(&err)` and returns it as an ordinary
  `error`. `catch` re-panics on anything else, so genuine bugs are not swallowed. No exported
  function lets a panic escape.
- **Testing helpers are exported from non-test files.** `RestoreV0ToV1`, `RestoreV1`
  (`testing_restore.go`) and `AssertReleasedV0SourceArtifact`, `AssertNormalizedReleasedV0Artifact`,
  `AssertReleasedV1MigrationSource`, `AssertReleasedV1Artifact` and
  `AssertReleasedV1PhysicalArtifact` (`testing_validation.go`) are ordinary exported
  identifiers. They mirror DSH `src/testing/*`, which downstream migrations' tests import. Go
  cannot export from `_test.go` files across packages.
- **Recovery `""` means strict.** The DSH default argument `recovery = 'strict'` is written as
  the zero value: `RestoreV0ToV1(h, rows, "")` and `RestoreV1(h, rows, "")` restore strictly.
- **`ReleasedV0EventTypes` byte sort.** DSH sorts with `localeCompare(…, 'en')`, and Go uses
  `sort.Strings`, which sorts by bytes. Both give the same order for this ASCII inventory.
  `TestReleasedV0EventTypesOrder` pins the exact list. The expected list was produced by node,
  applying `localeCompare(…, 'en')` to the 51 literal keys of the disposition table. No DSH
  code was run.
- **Number type.** All JSON numbers are `float64`, as in `sf`. Literal ints passed to
  `sf.NewObject`/`With` are normalized by `sf`.
- **`KNOWN_SESSION_EVENT_TYPES` cross-check.** The released-v0 inventory assertion now runs
  against the ported `@deepseek-ai/dsh-session` (`session.KnownSessionEventTypes`): exactly
  `assistant/chunk`, `tool/code-dispatch` and `tool/code-dispatch-start` are unknown to the
  installed vocabulary, and `tool/ptc-dispatch*` are known — the same assertions as DSH.
- **Non-throwing JSON values (replacements for two DSH-only mechanisms).**
  - `codec.spec` "contains non-SessionFormatError row failures during recoverable scans": a Go
    JSON value has no throwing accessors, so the JS `Proxy` half is replaced by a malformed
    `null` row, which latches the same recoverable issue and the same refusal of a later
    `turn/end`; the wrapped `released Session row N is malformed` path is exercised by the
    same substitute in `TestReleasedV0V1PhysicalCodecs` 的子用例
    "streams the same row-atomic recoverable prefix"（断言 `released Session row 0` 包装错误）。
  - `validation.spec` "refuses opaque members that are not lossless JSON": a Go `*sf.Object`
    cannot hold `undefined` (assigning `Undefined` deletes the key), so the fixture member is
    a non-JSON Go value (`struct{}{}`) and the error is the same,
    `opaque meta is not lossless JSON`.