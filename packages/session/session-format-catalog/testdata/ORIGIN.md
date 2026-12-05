# testdata origin

Copied verbatim from DSH v0.2.3-alpha.3 (read-only checkout; no DSH script was run):

| File | DSH source |
| --- | --- |
| `v0/session--<scenario>.jsonl` | `snapshots/session/<scenario>/session.jsonl` (empty-response-retry, error-finish, packed-chunks, subagent-multi, text-turn): frozen released-v0 inputs |
| `v0/sdk--serial-created.jsonl` | `snapshots/sdk/serial-created/session.jsonl` (released v0) |
| `text-turn--tool-schemas.expected.json` | `snapshots/session/text-turn/tool-schemas.expected.json` (sidecar that restores the `{{tools}}` token) |
| `released-v0-real-shapes.jsonl` | `packages/session/session-persistence-jsonl/tests/fixtures/released-v0-real-shapes.jsonl` |

These are the only released-v0 session logs in DSH. The snapshot files use the projected layout,
so `seq` and `time` are left out. `migration_e2e_test.go` fills them in the same way as DSH
`scripts/session-fixture-layout.ts`, and replaces `{{cwd}}` with `/workspace`.

`golden/*.v4.jsonl` is **produced by this Go port**, not by DSH. DSH ships no v0→v4 migration
output. Its `writer.expected.jsonl` files come from native-writer replay and are not migration
results. The goldens pin the migrated physical v4 bytes so that regressions show up. To
regenerate them, run `ZK_UPDATE_GOLDEN=1 go test -run ReleasedV0FixturesMigrate`.

DSH-produced goldens are named `golden/<name>.transformed.v4.jsonl` and `golden/<name>.current.v4.jsonl`, with a `golden/validation.json` report. They come from `node tools/dshgolden/session-migrate.mjs`, which runs only the published DSH v0.2.3-alpha.3 libs in `frontend/node_modules/@deepseek-ai/`. When these files exist, the e2e test compares against them in place of the Go-produced `<name>.v4.jsonl`.
