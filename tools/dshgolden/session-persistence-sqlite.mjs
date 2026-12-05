// Generates DSH-written SQLite Session roots for
// packages/session/session-persistence-sqlite (golden_test.go).
//
// Runs only the PUBLISHED DSH v0.2.3-alpha.3 npm libs under
// frontend/node_modules/@deepseek-ai/ (their lib/ JS) plus node:sqlite for
// a read-only table dump; nothing from the DSH source checkout is executed.
//
// Usage (from the repo root): node tools/dshgolden/session-persistence-sqlite.mjs
//
// Replays testdata/golden/scenario.json (create header, append each batch,
// flush, close) through the session-persistence-sqlite plugin for
// compression 'none' and 'zstd' into testdata/golden/<compression>/ (fresh
// root each run), then imports the legacy JSONL Session of
// session-persistence-jsonl/testdata/golden/none ("golden-basic") into
// testdata/golden/import/ by opening it for write. Each root gets a
// dump.json (schema SQL, pragmas, every table's rows; blobs as hex).
//
// Verify mode: node tools/dshgolden/session-persistence-sqlite.mjs verify <root> <compression>
// opens a (Go-written) root with DSH and prints each listed Session's header
// and events as JSON, failing on any read error.
//
// Dump mode: node tools/dshgolden/session-persistence-sqlite.mjs dump <root>
// prints the dump.json content of <root>.

import { readdirSync, readFileSync, rmSync, mkdirSync, writeFileSync } from 'node:fs'
import { decodeTreeCopy, encodeTree } from './winsafe.mjs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'
import { DatabaseSync } from 'node:sqlite'

const root = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const modules = join(root, 'frontend/node_modules/@deepseek-ai')
const load = (pkg, entry = 'lib/index.js') => import(pathToFileURL(join(modules, pkg, entry)).href)

const { Context } = await load('cordis')
const SqlitePersistence = await load('dsh-session-persistence-sqlite')

const mount = async (dir, compression) => {
  const ctx = new Context()
  const fiber = ctx.plugin(SqlitePersistence, { root: dir, compression, coldAfterDays: 0 })
  await fiber.await()
  ctx.close = () => fiber.dispose()
  return ctx
}

const dump = (dir) => {
  const db = new DatabaseSync(join(dir, '.segments/sessions.sqlite'), { readOnly: true })
  const out = {
    user_version: db.prepare('PRAGMA user_version').get().user_version,
    application_id: db.prepare('PRAGMA application_id').get().application_id,
    journal_mode: db.prepare('PRAGMA journal_mode').get().journal_mode,
    schema: db.prepare("SELECT type, name, tbl_name, sql FROM sqlite_master WHERE name NOT LIKE 'sqlite_%' ORDER BY type, name").all(),
    tables: {},
  }
  for (const { name } of db.prepare("SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name").all()) {
    // WITHOUT ROWID tables iterate in primary-key order.
    let rows
    try { rows = db.prepare(`SELECT * FROM "${name}" ORDER BY rowid`).all() } catch { rows = db.prepare(`SELECT * FROM "${name}"`).all() }
    out.tables[name] = rows.map(row => Object.fromEntries(
      Object.entries(row).map(([key, value]) => [key, value instanceof Uint8Array ? { hex: Buffer.from(value).toString('hex') } : typeof value === 'bigint' ? Number(value) : value]),
    ))
  }
  db.close()
  return out
}

if (process.argv[2] === 'verify') {
  const [, , , dir, compression] = process.argv
  const ctx = await mount(dir, compression)
  const out = {}
  for (const snapshot of await ctx.sessionPersistence.list()) {
    const handle = await ctx.sessionPersistence.open(snapshot.header.id, 'read')
    const { events } = await handle.read()
    out[snapshot.header.id] = { header: handle.header, eventCount: snapshot.eventCount, events }
    await handle.close()
  }
  console.log(JSON.stringify(out))
  process.exit(0)
}

if (process.argv[2] === 'dump') {
  console.log(JSON.stringify(dump(process.argv[3])))
  process.exit(0)
}

// The plugin records each Session's database as an absolute path. The
// committed goldens store the portable "{{repo}}" placeholder instead
// (golden_test.go expands it to the checkout), so a worktree or CI clone
// reads the same bytes as the machine that generated them.
const repoPlaceholder = '{{repo}}'
const scrubRoutingRecords = dir => {
  const segments = join(dir, '.segments')
  for (const name of readdirSync(segments)) {
    if (!name.endsWith('.json')) continue
    const file = join(segments, name)
    writeFileSync(file, readFileSync(file, 'utf8').split(root).join(repoPlaceholder))
  }
}

const golden = join(root, 'packages/session/session-persistence-sqlite/testdata/golden')
const scenario = JSON.parse(readFileSync(join(golden, 'scenario.json'), 'utf8'))

for (const compression of ['none', 'zstd']) {
  const dir = join(golden, compression)
  rmSync(dir, { recursive: true, force: true })
  mkdirSync(dir, { recursive: true })
  const ctx = await mount(dir, compression)
  for (const { header, batches } of scenario.sessions) {
    const handle = await ctx.sessionPersistence.create(header)
    for (const batch of batches) await handle.append(batch)
    await handle.flush()
    await handle.close()
  }
  await ctx.close()
  writeFileSync(join(dir, 'dump.json'), JSON.stringify(dump(dir), null, 1) + '\n')
  for (const suffix of ['-wal', '-shm']) rmSync(join(dir, '.segments/sessions.sqlite' + suffix), { force: true })
  scrubRoutingRecords(dir)
  encodeTree(dir) // Windows-safe committed names (internal/winsafe)
  console.log(`wrote ${dir}`)
}

{
  const dir = join(golden, 'import')
  rmSync(dir, { recursive: true, force: true })
  decodeTreeCopy(join(root, 'packages/session/session-persistence-jsonl/testdata/golden/none'), dir)
  const ctx = await mount(dir, 'none')
  const handle = await ctx.sessionPersistence.open('golden-basic', 'write')
  await handle.close()
  await ctx.close()
  writeFileSync(join(dir, 'dump.json'), JSON.stringify(dump(dir), null, 1) + '\n')
  // A checkpointed, closed WAL database needs no sidecars.
  for (const suffix of ['-wal', '-shm']) rmSync(join(dir, '.segments/sessions.sqlite' + suffix), { force: true })
  scrubRoutingRecords(dir)
  encodeTree(dir)
  console.log(`imported ${dir}`)
}
process.exit(0)
