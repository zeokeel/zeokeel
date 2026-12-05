// Generates DSH-produced v0→v4 migration goldens for
// packages/session/session-format-catalog (migration_e2e_test.go).
//
// Runs only the PUBLISHED DSH v0.2.3-alpha.3 npm libs under
// frontend/node_modules/@deepseek-ai/ (their lib/ JS); nothing from the DSH
// source checkout is executed.
//
// Usage (from the repo root): node tools/dshgolden/session-migrate.mjs
//
// Each testdata/v0/<name>.jsonl fixture is read the way DSH
// scripts/session-fixture-layout.ts parseFixtureRows does (missing seq = running
// event count, missing time = 0; packed chunk rows use seq0/time0), with
// `{{cwd}}` → `/workspace` and the request/header `{{tools}}` token restored
// from testdata/text-turn--tool-schemas.expected.json. The artifact is restored
// through createSessionFormatCatalogWithChildren([]) under strict recovery for
// both 'transformed' and 'current' validation, then written with the current
// writer (encodeCurrentHeader / encodeCurrentEvent, JSON.stringify per line) to
// testdata/golden/<name>.<validation>.v4.jsonl. validateSessionLog is also run
// on each 'current' artifact; results go to testdata/golden/validation.json.

import { readFileSync, readdirSync, writeFileSync, mkdirSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'

const root = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const modules = join(root, 'frontend/node_modules/@deepseek-ai')
const load = (pkg, entry = 'lib/index.js') => import(pathToFileURL(join(modules, pkg, entry)).href)

const { createSessionFormatCatalogWithChildren, sessionFormatCatalog } = await load('dsh-session-format-catalog')
const session = await load('dsh-session')
const catalogVersion = JSON.parse(readFileSync(join(modules, 'dsh-session-format-catalog/package.json'), 'utf8')).version

const testdata = join(root, 'packages/session/session-format-catalog/testdata')
const goldenDir = join(testdata, 'golden')
mkdirSync(goldenDir, { recursive: true })
const initialTools = JSON.parse(readFileSync(join(testdata, 'text-turn--tool-schemas.expected.json'), 'utf8')).initial

const PACKED = new Set(['text-chunks', 'reasoning-chunks', 'tool-call-chunks'])

function cardinality(record) {
  const data = record.data
  if (data === null || typeof data !== 'object' || Array.isArray(data)) return 1
  const values = data[record.type === 'tool-call-chunks' ? 'args' : 'texts']
  return Array.isArray(values) && values.length > 0 ? values.length : 1
}

function readFixture(path) {
  const text = readFileSync(path, 'utf8').replaceAll('{{cwd}}', '/workspace')
  let header
  const rows = []
  let next = 0
  for (const line of text.split(/\r?\n/)) {
    if (line.trim().length === 0) continue
    const record = JSON.parse(line)
    if (header === undefined) { header = record; continue }
    const packed = PACKED.has(record.type)
    const seqKey = packed ? 'seq0' : 'seq'
    const timeKey = packed ? 'time0' : 'time'
    if (!Object.hasOwn(record, seqKey)) record[seqKey] = next
    if (!Object.hasOwn(record, timeKey)) record[timeKey] = 0
    if (record.type === 'request/header' && record.data?.header?.tools === '{{tools}}') {
      record.data.header.tools = structuredClone(initialTools)
    }
    rows.push(record)
    next += cardinality(record)
  }
  return { header, rows }
}

const report = { generator: 'tools/dshgolden/session-migrate.mjs', dshVersion: catalogVersion, fixtures: {} }
const fixtures = readdirSync(join(testdata, 'v0')).filter(name => name.endsWith('.jsonl')).sort()
for (const file of fixtures) {
  const name = file.replace(/\.jsonl$/, '')
  const entry = report.fixtures[name] = {}
  for (const validation of ['transformed', 'current']) {
    const { header, rows } = readFixture(join(testdata, 'v0', file))
    const restore = createSessionFormatCatalogWithChildren([]).createRestore(header, { recovery: 'strict', validation })
    for (const row of rows) restore.decodeRow(row)
    const artifact = restore.finish()
    const lines = [JSON.stringify(sessionFormatCatalog.encodeCurrentHeader(artifact.header, artifact.inheritedEventCount))]
    for (const event of artifact.events) lines.push(JSON.stringify(sessionFormatCatalog.encodeCurrentEvent(event)))
    writeFileSync(join(goldenDir, `${name}.${validation}.v4.jsonl`), `${lines.join('\n')}\n`)
    entry[validation] = { events: artifact.events.length, inheritedEventCount: artifact.inheritedEventCount }
    if (validation === 'current') {
      try {
        session.validateSessionLog(artifact.header, artifact.events, session.SessionLogOffset(artifact.inheritedEventCount), 'detached')
        entry.validateSessionLog = 'ok'
      } catch (error) {
        entry.validateSessionLog = `error: ${error instanceof Error ? error.message : String(error)}`
      }
    }
  }
}
writeFileSync(join(goldenDir, 'validation.json'), `${JSON.stringify(report, null, 2)}\n`)
console.log(JSON.stringify(report, null, 2))
