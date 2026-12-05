// Generates DSH-written JSONL session roots for
// packages/session/session-persistence-jsonl (golden_test.go).
//
// Runs only the PUBLISHED DSH v0.2.3-alpha.3 npm libs under
// frontend/node_modules/@deepseek-ai/ (their lib/ JS); nothing from the DSH
// source checkout is executed.
//
// Usage (from the repo root): node tools/dshgolden/session-persistence-jsonl.mjs
//
// Replays testdata/golden/scenario.json (create header, append each batch,
// flush, close) through JsonlSessionPersistence for compression 'none' and
// 'zstd', into testdata/golden/<compression>/ (a fresh root each run).
//
// Migration golden: the released v0 fixture
// packages/session/session-format-catalog/testdata/v0/session--error-finish.jsonl
// is laid out as DSH scripts/session-fixture-layout.ts does (`{{cwd}}` →
// /workspace, missing seq = running event count, missing time = 0, request
// header `{{tools}}` from text-turn--tool-schemas.expected.json) into
// testdata/golden/migration-input/ as a stored v0 generation; a copy in
// testdata/golden/migration-none/ is opened for write by DSH, which publishes
// the current session.v4.jsonl next to the untouched v0 source.
//
// Verify mode: node tools/dshgolden/session-persistence-jsonl.mjs verify <root> <compression>
// opens a (Go-written) root with DSH and prints each session's header id and
// event seqs as JSON, failing on any read error.
//
// Hold mode: node tools/dshgolden/session-persistence-jsonl.mjs hold <root> <compression> <id> <ms>
// opens <id> for write with DSH (taking its session.lock lease), prints
// "held", and keeps it for <ms> milliseconds (lease interop cross-check).
//
// Contend mode: node tools/dshgolden/session-persistence-jsonl.mjs contend <root> <compression> <id> <read|write>
// attempts that open once and prints "opened" or the DSH error class name
// (e.g. SessionAlreadyOwnedError). The reverse of `hold`: it lets a Go holder
// assert that DSH is excluded by a lease Go already owns
// (twoprocess_test.go, TestDSHIsExcludedWhileGoHoldsTheLease).

import { readFileSync, rmSync, mkdirSync, writeFileSync } from 'node:fs'
import { encodeTree } from './winsafe.mjs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'

const root = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const modules = join(root, 'frontend/node_modules/@deepseek-ai')
const load = (pkg, entry = 'lib/index.js') => import(pathToFileURL(join(modules, pkg, entry)).href)

const { Context } = await load('cordis')
const { JsonlSessionPersistence } = await load('dsh-session-persistence-jsonl')

if (process.argv[2] === 'verify') {
  const [, , , dir, compression] = process.argv
  const ctx = new Context()
  await ctx.plugin(JsonlSessionPersistence, { root: dir, compression })
  const out = {}
  for (const snapshot of await ctx.sessionPersistence.list()) {
    const handle = await ctx.sessionPersistence.open(snapshot.header.id, 'read')
    const { events } = await handle.read()
    out[snapshot.header.id] = events.map(event => event.seq)
    await handle.close()
  }
  console.log(JSON.stringify(out))
  process.exit(0)
}

if (process.argv[2] === 'hold') {
  const [, , , dir, compression, id, ms] = process.argv
  const ctx = new Context()
  await ctx.plugin(JsonlSessionPersistence, { root: dir, compression })
  const handle = await ctx.sessionPersistence.open(id, 'write')
  console.log('held')
  await new Promise(resolve => setTimeout(resolve, Number(ms)))
  await handle.close()
  process.exit(0)
}

if (process.argv[2] === 'contend') {
  const [, , , dir, compression, id, access = 'write'] = process.argv
  const ctx = new Context()
  await ctx.plugin(JsonlSessionPersistence, { root: dir, compression })
  try {
    // Read first (never touches the lease) so a granted write can append at the
    // right position: the verdict then covers both the lease and a real write
    // on a log another host owns (PORTING.md §6).
    const probe = await ctx.sessionPersistence.open(id, 'read')
    const { events } = await probe.read()
    await probe.close()
    const next = events.reduce((max, event) => Math.max(max, event.seq + 1), 0)
    const turns = events.filter(event => event.type === 'turn/start').length
    const handle = await ctx.sessionPersistence.open(id, access)
    if (access === 'write') {
      await handle.append([{ type: 'turn/start', seq: next, time: 3, data: { turn: turns + 1 } }])
    }
    await handle.close()
    console.log('opened')
  } catch (error) {
    console.log(error?.name ?? 'UnknownError')
  }
  process.exit(0)
}

const golden = join(root, 'packages/session/session-persistence-jsonl/testdata/golden')
const scenario = JSON.parse(readFileSync(join(golden, 'scenario.json'), 'utf8'))

for (const compression of ['none', 'zstd']) {
  const dir = join(golden, compression)
  rmSync(dir, { recursive: true, force: true })
  mkdirSync(dir, { recursive: true })
  const ctx = new Context()
  await ctx.plugin(JsonlSessionPersistence, { root: dir, compression })
  const persistence = ctx.sessionPersistence
  for (const { header, batches } of scenario.sessions) {
    const handle = await persistence.create(header)
    for (const batch of batches) await handle.append(batch)
    await handle.flush()
    await handle.close()
  }
  encodeTree(dir) // Windows-safe committed names (internal/winsafe)
  console.log(`wrote ${dir}`)
}

{
  const fixture = join(root, 'packages/session/session-format-catalog/testdata/v0/session--error-finish.jsonl')
  const lines = readFileSync(fixture, 'utf8').replaceAll('{{cwd}}', '/workspace').split('\n').filter(line => line.trim() !== '')
  const header = JSON.parse(lines[0])
  const initialTools = JSON.parse(readFileSync(join(root, 'packages/session/session-format-catalog/testdata/text-turn--tool-schemas.expected.json'), 'utf8')).initial
  let next = 0
  const rows = lines.slice(1).map((line) => {
    const record = JSON.parse(line)
    const packed = ['text-chunks', 'reasoning-chunks', 'tool-call-chunks'].includes(record.type)
    const seqKey = packed ? 'seq0' : 'seq'
    const timeKey = packed ? 'time0' : 'time'
    if (!Object.hasOwn(record, seqKey)) record[seqKey] = next
    if (!Object.hasOwn(record, timeKey)) record[timeKey] = 0
    if (record.type === 'request/header' && record.data?.header?.tools === '{{tools}}') {
      record.data.header.tools = structuredClone(initialTools)
    }
    const values = record.data?.[record.type === 'tool-call-chunks' ? 'args' : 'texts']
    next += Array.isArray(values) && values.length > 0 ? values.length : 1
    return JSON.stringify(record)
  })
  const encode = (raw) => [...raw].map((ch) => {
    const code = ch.charCodeAt(0)
    return ch !== '~' && /^[A-Za-z0-9._-]$/.test(ch) ? ch : '~' + code.toString(16).toUpperCase().padStart(4, '0')
  }).join('')
  const relative = join('--workspace--', encode(header.id), 'session.jsonl')
  const content = [JSON.stringify(header), ...rows].join('\n') + '\n'
  for (const name of ['migration-input', 'migration-none']) {
    const dir = join(golden, name)
    rmSync(dir, { recursive: true, force: true })
    mkdirSync(dirname(join(dir, relative)), { recursive: true })
    writeFileSync(join(dir, relative), content)
  }
  const ctx = new Context()
  await ctx.plugin(JsonlSessionPersistence, { root: join(golden, 'migration-none'), compression: 'none' })
  const handle = await ctx.sessionPersistence.open(header.id, 'write')
  await handle.close()
  for (const name of ['migration-input', 'migration-none']) encodeTree(join(golden, name))
  console.log(`migrated ${header.id}`)
}
process.exit(0)
