# Test fixture origin

`snapshots/{sdk,session}/*/session*.v3.jsonl` are verbatim copies of the DSH
snapshot corpus files read by
`packages/session/session-format-v3-to-v4/tests/corpus.spec.ts`:

- Source: DSH repository `snapshots/sdk/` and `snapshots/session/`
- DSH version: v0.2.3-alpha.3 (`@deepseek-ai/dsh-session-format-v3-to-v4@0.2.3-alpha.3`)
- Selection: only directories holding at least two files matching
  `^session(?:\.\d+)?\.v3\.jsonl$` (the spec ignores every other directory),
  and only those matching files. Paths below `testdata/` mirror the DSH
  repository-relative paths, so `EXPECTED_CONFLICTS` keeps DSH's spelling.

The files are unmodified; `corpus_test.go` applies the same in-memory
`{{cwd}}` / `{{tools}}` placeholder substitutions as the DSH spec.
