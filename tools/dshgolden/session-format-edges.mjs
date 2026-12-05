// Cross-checks the Go session-format migration edges against the PUBLISHED DSH
// v0.2.3-alpha.3 npm libs under frontend/node_modules/@deepseek-ai/ (their lib/
// JS). Nothing from the DSH source checkout is executed.
//
// Usage (from the repo root):
//   node tools/dshgolden/session-format-edges.mjs <command> <path> [<cwd>]
//
// Commands:
//   v0-to-v1-write <v0.jsonl>            DSH writes the v1 rows for a v0 log:
//                                        prints {"lines": [...], "inheritedEventCount": n}
//   v0-to-v1-read  <v1.jsonl>            DSH reads a v1 log: {"events": n, "inheritedEventCount": n}
//   v3-to-v4-write <v3.jsonl> [<cwd>]    DSH writes the v4 rows for a v3 log (the corpus
//                                        fixture-layout fixups DSH's corpus.spec applies)
//   v3-to-v4-read  <v4.jsonl>            DSH reads a v4 log through the installed catalog
//   v0-to-v4-write <v0.jsonl>            DSH migrates a released-v0 log all the way to v4
//   v0-to-v4-read  <v4.jsonl>            same reader as v3-to-v4-read
//
// Every command exits non-zero when DSH rejects the input, so a Go test can use
// "read" as the real "Go writes, DSH reads" half and "write" as the
// "DSH writes, Go reads" half.

import { readFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'

const root = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const modules = join(root, 'frontend/node_modules/@deepseek-ai')
const load = (pkg, entry = 'lib/index.js') => import(pathToFileURL(join(modules, pkg, entry)).href)

const format = await load('dsh-session-format')
const v0v1 = await load('dsh-session-format-v0-to-v1')
const v3v4 = await load('dsh-session-format-v3-to-v4')
const catalogModule = await load('dsh-session-format-catalog')

const [command, input, cwdArgument] = process.argv.slice(2)
if (!command || !input) {
  console.error('usage: session-format-edges.mjs <command> <path> [<cwd>]')
  process.exit(2)
}

function readLines(path) {
  return readFileSync(path, 'utf8').trim().split('\n').map(line => JSON.parse(line))
}

const currentEncoder = {
  encodeHeader: (header, inheritedEventCount) => catalogModule.sessionFormatCatalog.encodeCurrentHeader(header, inheritedEventCount),
  encodeEvent: event => catalogModule.sessionFormatCatalog.encodeCurrentEvent(event),
}

function emitLines(header, events, encoder, inheritedEventCount) {
  const lines = [JSON.stringify(encoder.encodeHeader(header, inheritedEventCount))]
  for (const event of events) lines.push(JSON.stringify(encoder.encodeEvent(event)))
  return lines
}

// The v0→v1 test facade from DSH src/testing/restore.ts (identity restore, so
// nothing validates the transformed artifact).
function v0ToV1Catalog() {
  const unusedEncoder = { encodeHeader: header => header, encodeEvent: event => event }
  return format.createSessionFormatCatalog({
    currentVersion: 1,
    codecs: [v0v1.releasedV0SessionFormatCodec, v0v1.releasedV1SessionFormatCodec],
    currentEncoder: unusedEncoder,
    migrations: [v0v1.sessionFormatV0ToV1],
    restoreCurrent(artifact) { return artifact },
    restoreTransformedCurrent(artifact) { return artifact },
    restoreCurrentHeader(header) { return header },
  })
}

function restoreThrough(catalog, header, rows, validation = 'transformed') {
  const restore = catalog.createRestore(header, { recovery: 'strict', validation })
  for (const row of rows) restore.decodeRow(row)
  return restore.finish()
}

// The published released-v1 codec is a frozen READER (no encodeHeader/encodeEvent),
// so the v0→v1 edge is compared at the logical level: DSH's own stage output
// against DSH decoding the physical rows Go wrote.
function v0ToV1Write(path) {
  const [header, ...rows] = readLines(path)
  const artifact = restoreThrough(v0ToV1Catalog(), header, rows)
  return { header: artifact.header, events: artifact.events, inheritedEventCount: artifact.inheritedEventCount }
}

// Stage-level variant: the decoder and the v0→v1 stage only, no released-v1
// artifact validation. DSH's own migration.spec uses the same stage directly for
// rewrites that cannot appear in a valid artifact (compaction/prune renaming,
// the session/end-seed compaction reset).
function v0ToV1Stage(path) {
  const [header, ...rows] = readLines(path)
  const artifact = restoreThrough(v0ToV1Catalog(), header, rows, 'current')
  return { header: artifact.header, events: artifact.events, inheritedEventCount: artifact.inheritedEventCount }
}

function v0ToV1Read(path) {
  const [header, ...rows] = readLines(path)
  const decoder = v0v1.releasedV1SessionFormatCodec.createDecoder(header, 'strict')
  const collector = new format.SessionFormatEventCollector()
  for (const row of rows) decoder.decodeRow(row, collector)
  const inheritedEventCount = decoder.finish(collector)
  v0v1.restoreReleasedV1Artifact(
    { header: decoder.header, events: collector.values, inheritedEventCount },
    new Set(collector.values.map(event => event.type)),
  )
  return { header: decoder.header, events: collector.values, inheritedEventCount }
}

// DSH corpus.spec.ts restoreFixture: the snapshot layout has no seq/time and
// carries the {{cwd}}/{{tools}} placeholder tokens.
function corpusFixups(records, cwd) {
  const header = records[0]
  if (typeof header.cwd === 'string' && header.cwd.startsWith('{{cwd}}')) header.cwd = cwd
  records.slice(1).forEach((record, seq) => {
    if (record.type === 'request/header' && record.data && typeof record.data === 'object' && !Array.isArray(record.data)) {
      const request = record.data.header
      if (request && typeof request === 'object' && !Array.isArray(request)) {
        record.data = { ...record.data, header: { ...request } }
        const tools = record.data.header.tools
        if (tools === '{{tools}}') delete record.data.header.tools
        else if (Array.isArray(tools) && tools.every(tool => typeof tool === 'string')) {
          record.data.header.tools = tools.map(name => ({ name, description: '', parameters: {} }))
        }
      }
    }
    if (!Object.hasOwn(record, 'seq')) record.seq = seq
    if (!Object.hasOwn(record, 'time')) record.time = 0
  })
  return records
}

function historicalCatalog() {
  return catalogModule.historicalSessionFormatCatalog
}

function v3ToV4Write(path) {
  const records = corpusFixups(readLines(path), cwdArgument ?? resolve('snapshot-cwd'))
  const [header, ...rows] = records
  const restore = historicalCatalog().createRestore(header, { recovery: 'strict', validation: 'current' })
  for (const row of rows) restore.decodeRow(row)
  const parent = restore.finish()
  // No children: the corpus parent alone against the first-party catalog.
  const target = catalogModule.createSessionFormatCatalogWithChildren([]).createRestore(
    { type: 'session', ...parent.header }, { recovery: 'strict', validation: 'current' },
  )
  for (const event of parent.events) target.decodeRow(event)
  const artifact = target.finish()
  return {
    lines: emitLines(artifact.header, artifact.events, currentEncoder, artifact.inheritedEventCount),
    inheritedEventCount: artifact.inheritedEventCount,
  }
}

function v0ToV4Write(path) {
  const [header, ...rows] = readLines(path)
  const restore = catalogModule.createSessionFormatCatalogWithChildren([]).createRestore(header, { recovery: 'strict', validation: 'current' })
  for (const row of rows) restore.decodeRow(row)
  const artifact = restore.finish()
  return {
    lines: emitLines(artifact.header, artifact.events, currentEncoder, artifact.inheritedEventCount),
    inheritedEventCount: artifact.inheritedEventCount,
  }
}

async function v4Read(path) {
  const [header, ...rows] = readLines(path)
  const decoder = catalogModule.sessionFormatCatalog.createRestore(header, { recovery: 'strict', validation: 'current' })
  for (const row of rows) decoder.decodeRow(row)
  const artifact = decoder.finish()
  // The installed Session reader: validateSessionLog through the catalog.
  const session = await load('dsh-session')
  session.validateSessionLog(
    artifact.header, artifact.events, session.SessionLogOffset(artifact.inheritedEventCount), 'detached',
  )
  return { events: artifact.events.length, inheritedEventCount: artifact.inheritedEventCount }
}

let result
try {
  switch (command) {
    case 'v0-to-v1-write': result = v0ToV1Write(input); break
    case 'v0-to-v1-stage': result = v0ToV1Stage(input); break
    case 'v0-to-v1-read': result = v0ToV1Read(input); break
    case 'v3-to-v4-write': result = v3ToV4Write(input); break
    case 'v0-to-v4-write': result = v0ToV4Write(input); break
    case 'v3-to-v4-read':
    case 'v0-to-v4-read': result = await v4Read(input); break
    default:
      console.error(`unknown command ${command}`)
      process.exit(2)
  }
} catch (error) {
  console.error(`DSH rejected ${input}: ${error instanceof Error ? error.message : String(error)}`)
  process.exit(1)
}
process.stdout.write(`${JSON.stringify(result)}\n`)