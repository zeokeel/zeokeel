status: done

# PARITY — packages/storage/storage-sqlite

DSH: `packages/storage/storage-sqlite` (`@deepseek-ai/dsh-storage-sqlite` v0.2.3-alpha.3). Row registered (`@deepseek-ai/dsh-storage-sqlite`); not in the base profile, as in DSH.

| DSH file | Go file |
| --- | --- |
| `package.json` | `package.go` |
| `src/index.ts` | `index.go` (plugin `storage-sqlite`, backend `sqlite`, `Config{path, journalMode}`) |
| `src/schema.ts` | `schema.go` (`StorageSqliteSchemaVersion` = 1, pragmas, `units` / `unit_globals` DDL verbatim, `u_<unit>_<table>` record tables) |
| `src/unit.ts` | `unit.go` |
| `storage/tests/contract.ts` | `contract_test.go` |
| `tests/sqlite-backend.spec.ts` | `sqlite_backend_test.go` |
| — | `golden_test.go` (DSH↔Go database compatibility) |

SQLite: `modernc.org/sqlite` (pure Go) replaces `node:sqlite`. One connection per database (`SetMaxOpenConns(1)`), so pragmas and transactions behave as on DSH's single `DatabaseSync`.

## DSH goldens

The npm package is not published, so `tools/dshgolden/storage-sqlite.mjs` copies DSH's exact statements over `node:sqlite` (as the storage-json goldens do; no DSH script is run) to write `testdata/dsh/storage.db`.
- Go opens the DSH database and loads every record and the global.
- Go writing the same values gives identical `sqlite_master` SQL, `user_version` and byte-identical `value` texts (JS `JSON.stringify` output, including `1e+21`, ` ` and `__proto__` keys).
- `verify` mode reads a Go-written database the DSH way (test skips without node).

## Deviations

- `isTransaction` (node:sqlite `db.isTransaction`) is emulated by probing `BEGIN DEFERRED` and rolling back at once.
- `execHook` is a Go-only test seam that stands in for vitest `exec` spies (fault injection for BEGIN, COMMIT, ROLLBACK and the version update).
- The backend serializes calls with a mutex. DSH relies on its single event loop for this.
