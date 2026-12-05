# testdata/field-rewrites origin

Hand-built released-v0 logs, not copied from DSH. They exist so the v0→v1 field rewrites are
checked against the published DSH libs in both directions
(`packages/session/session-format-v0-to-v1/interop_test.go`:
`TestFieldRewritesMatchDSHPipeline`, `TestStageRewritesMatchDSH`).

The row shapes are taken from DSH's own released-v0 specs (`tests/legacy.spec.ts`,
`tests/migration.spec.ts`, `tests/validation.spec.ts`) and from the released-v0 payload
dispositions in `packages/session/session-format-v0-to-v1/dispositions.go`, so every log is
admitted by the frozen physical codec and every payload is a legal released-v0 payload.

| File | Contents |
| --- | --- |
| `legacy-coherent.jsonl` | A coherent released-v0 Session that exercises every rewrite of this edge: legacy `user/message`, `assistant/message` (the `provenance` source key) and `tool/result` identities (including a replacement that inherits the cited message id), wrapped and flat `steering/message`, `request/header` `messagePrefix` removal, `llm/retry` id derivation + chain reuse + explicit id, `compact/*`→`compaction/*` renames with the derived compaction id and the checkpoint `user/message` source, and every accepted old turn ending (`completed`, `aborted`, `disposed`, `error` with `failure`, with `message`+`code`, and with `message` only). Artifact-validated, so the header relationship checks run on both sides. |
| `stage-only-v0.jsonl` | Rows that exercise rewrites which cannot appear in a valid artifact: `compact/prune` renaming outside a compaction group, the `session/end-seed` compaction reset, and unknown-event pass-through. Both sides run only the decoder plus the v0→v1 stage (what DSH's `migration.spec` does with `createMigrationStage`). |

Every row carries explicit `seq`/`time`; the files are physical released-v0 logs (a header line,
then one row per event), so the published reader can consume them unchanged.