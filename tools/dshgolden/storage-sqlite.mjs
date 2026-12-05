// Generates a DSH-layout storage-sqlite database for
// packages/storage/storage-sqlite (golden_test.go).
//
// @deepseek-ai/dsh-storage-sqlite is not published to npm, so (as the
// storage-json goldens do) this script copies the exact statements of DSH
// v0.2.3-alpha.3 src/schema.ts, src/index.ts (materializeUnit) and
// src/unit.ts over node:sqlite; nothing from the DSH checkout is executed.
//
// Usage (from the repo root): node tools/dshgolden/storage-sqlite.mjs
// Writes packages/storage/storage-sqlite/testdata/dsh/storage.db and
// values.json (the JS values written, for the Go side to compare).
//
// Verify mode: node tools/dshgolden/storage-sqlite.mjs verify <path>
// opens a (Go-written) database the way DSH does and prints
// {user_version, units, globals, records} with values JSON.parse'd.

import { rmSync, writeFileSync, mkdirSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { DatabaseSync } from 'node:sqlite'

const root = resolve(dirname(fileURLToPath(import.meta.url)), '../..')

const configure = (db) => {
  db.exec('PRAGMA foreign_keys = ON')
  db.exec('PRAGMA journal_mode = WAL')
  const { user_version: onDisk } = db.prepare('PRAGMA user_version').get()
  if (onDisk !== 0 && onDisk !== 1) throw new Error(`user_version ${onDisk}`)
  db.exec(`
    CREATE TABLE IF NOT EXISTS units (
      name    TEXT PRIMARY KEY,
      version INTEGER NOT NULL
    ) STRICT
  `)
  db.exec(`
    CREATE TABLE IF NOT EXISTS unit_globals (
      unit  TEXT PRIMARY KEY REFERENCES units(name),
      value TEXT NOT NULL
    ) STRICT
  `)
  if (onDisk === 0) db.exec('PRAGMA user_version = 1')
}

if (process.argv[2] === 'verify') {
  const db = new DatabaseSync(process.argv[3])
  configure(db)
  const out = {
    user_version: db.prepare('PRAGMA user_version').get().user_version,
    units: db.prepare('SELECT name, version FROM units ORDER BY name').all().map(row => ({ ...row })),
    globals: Object.fromEntries(db.prepare('SELECT unit, value FROM unit_globals').all().map(row => [row.unit, JSON.parse(row.value)])),
    records: Object.fromEntries(db.prepare('SELECT key, value FROM "u_specimen_records"').all().map(row => [row.key, JSON.parse(row.value)])),
  }
  db.close()
  console.log(JSON.stringify(out))
  process.exit(0)
}

const values = {
  records: {
    plain: { n: 1, s: 'text' },
    unicode: { text: 'é中 😀   </script>', nested: [1.5, -2, 1e21, 0.1, null, true] },
    '__proto__': { polluting: true },
    'key with spaces/é': ['a', { b: 2 }],
    number: 9007199254740991,
  },
  global: { cursor: 42, label: 'global' },
}

const dir = join(root, 'packages/storage/storage-sqlite/testdata/dsh')
mkdirSync(dir, { recursive: true })
const path = join(dir, 'storage.db')
for (const suffix of ['', '-wal', '-shm']) rmSync(path + suffix, { force: true })
const db = new DatabaseSync(path)
configure(db)
db.prepare('INSERT INTO units (name, version) VALUES (?, ?)').run('specimen', 1)
db.exec(`
        CREATE TABLE IF NOT EXISTS "u_specimen_records" (
          key   TEXT PRIMARY KEY,
          value TEXT NOT NULL
        ) STRICT
      `)
const put = db.prepare(`INSERT INTO "u_specimen_records" (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`)
db.exec('BEGIN IMMEDIATE')
for (const [key, value] of Object.entries(values.records)) put.run(key, JSON.stringify(value))
db.prepare('INSERT INTO unit_globals (unit, value) VALUES (?, ?) ON CONFLICT(unit) DO UPDATE SET value = excluded.value')
  .run('specimen', JSON.stringify(values.global))
db.exec('COMMIT')
db.exec('PRAGMA wal_checkpoint(TRUNCATE)')
db.close()
for (const suffix of ['-wal', '-shm']) rmSync(path + suffix, { force: true })
writeFileSync(join(dir, 'values.json'), JSON.stringify(values, null, 1) + '\n')
console.log(`wrote ${path}`)
