# Origin of test data

- `persistence-schema.json` — copied verbatim from DSH v0.2.3-alpha.3 (commit `841f76d3`)
  `docs/persistence-schema.json` (formatVersion 2: 68 roots, 677 type nodes). It is the input of
  the generator in `gen_test.go`, which writes `schema_gen.go`.
- `snapshots/<profile>--<scenario>--<file>` — copied verbatim from DSH v0.2.3-alpha.3
  `snapshots/<profile>/<scenario>/<file>`: the smallest set of recorded v4 session snapshots
  (projected form: `seq`/`time` omitted, `{{…}}` scrub tokens) that together contain every
  v4 event type. Used by `roundtrip_test.go`.
