// Cross-checks the Go session-query DSL surface (semantic documents, metadata
// and literal-text filters, session-record filters, filter materialization)
// against the PUBLISHED DSH v0.2.3-alpha.3 npm lib under frontend/node_modules/
// (@deepseek-ai/dsh-session-query/lib). Nothing from the DSH source checkout is
// executed.
//
// Usage (from the repo root):
//   node tools/dshgolden/session-query-dsl.mjs [--check]
//
// Writes testdata/dsh/session-query-dsl.golden.json. With --check it re-renders
// and compares against the committed golden instead of writing it.

import { readFileSync, writeFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'

const root = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const modules = join(root, 'frontend/node_modules/@deepseek-ai')
const load = (pkg, entry = 'lib/index.js') => import(pathToFileURL(join(modules, pkg, entry)).href)

const query = await load('dsh-session-query')

const sessionId = 'dsl-session'
const header = createdAt => ({
  version: 4,
  id: sessionId,
  createdAt,
  isSeeded: false,
  delegationDepth: 0,
})

// A log with every semantic carrier: prompt, draft attempt, visible answer
// with reasoning, tool call/result with a failure detail, a steering prompt,
// a surface replacement, a todo write, and a failed turn end.
const events = [
  { type: 'turn/start', seq: 0, time: 10, data: { turn: 1 } },
  {
    type: 'user/message', seq: 1, time: 11,
    data: { role: 'user', id: 'u1', source: { kind: 'user' }, content: [{ type: 'text', text: 'needle alpha' }] },
    surfaceOp: 'append',
  },
  {
    type: 'assistant/attempt', seq: 2, time: 12,
    data: { turn: 1, step: 1, stream: [{ type: 'text-chunks', time0: 12, index: 0, dt: [], texts: ['needle draft'] }] },
  },
  {
    type: 'assistant/message', seq: 3, time: 13,
    data: {
      turn: 1, step: 1, stream: [],
      message: {
        role: 'assistant', id: 'a1', source: { kind: 'model', provider: 'test', model: 'test' },
        content: [
          { type: 'reasoning', text: 'needle hidden chain' },
          { type: 'text', text: 'needle answer' },
        ],
      },
    },
    surfaceOp: 'append',
  },
  {
    type: 'tool/call', seq: 4, time: 14,
    data: { turn: 1, step: 1, callId: 'call-1', name: 'bash', arguments: '{"command":"ls"}' },
  },
  {
    type: 'tool/result', seq: 5, time: 15,
    data: {
      turn: 1, step: 1,
      message: {
        role: 'tool', id: 'r1', source: { kind: 'tool', callId: 'call-1' }, toolCallId: 'call-1',
        content: [{ type: 'text', text: 'needle output' }],
      },
      error: { name: 'ToolError', code: 'TOOL_FAILED', reason: 'boom' },
    },
    surfaceOp: 'append',
  },
  {
    type: 'user/message', seq: 6, time: 16,
    data: { role: 'user', id: 'u2', source: { kind: 'user' }, content: [{ type: 'text', text: 'STEER   needle' }] },
    surfaceOp: 'append',
  },
  {
    type: 'user/message', seq: 7, time: 17,
    data: { role: 'user', id: 'u3', source: { kind: 'test' }, content: [{ type: 'text', text: 'needle replacement' }] },
    surfaceOp: { op: 'replace', startSeq: 1, endSeq: 1 },
    sourceEventSeqs: [1],
  },
  {
    type: 'todo/write', seq: 8, time: 18,
    data: { todos: [{ content: 'needle todo', status: 'pending' }] },
  },
  { type: 'turn/end', seq: 9, time: 19, data: { turn: 1, reason: { kind: 'error', error: { message: 'needle failure', code: 'UNKNOWN' } } } },
]

const documents = query.buildSessionEventSearchDocuments(sessionId, events)
const record = (id, createdAt, extra = {}) => ({
  header: { version: 4, id, createdAt, isSeeded: false, delegationDepth: 0, ...extra },
})
const records = [
  { ...record('rec-live', 5), live: true, persisted: false },
  { ...record('rec-persisted', 9, { cwd: '/work', parentSession: 'dsl-parent', delegationDepth: 1 }), live: false, persisted: true },
  { ...record('rec-both', 9, { cwd: '/work' }), live: true, persisted: true },
]

const eventFilterCases = [
  { name: 'no filters', filters: [] },
  { name: 'seq window', filters: [{ kind: 'seq', from: 3, to: 5 }] },
  { name: 'time window', filters: [{ kind: 'time', from: 15, to: 17 }] },
  { name: 'type list', filters: [{ kind: 'type', values: ['tool/result', 'turn/end'] }] },
  { name: 'surface current', filters: [{ kind: 'surface', values: ['current'] }] },
  { name: 'surface shadowed or log-only', filters: [{ kind: 'surface', values: ['shadowed', 'log-only'] }] },
  { name: 'literal text', filters: [{ kind: 'text', text: 'steer needle' }] },
  { name: 'literal text with punctuation', filters: [{ kind: 'text', text: 'needle (output)' }] },
  { name: 'ANDed clauses', filters: [{ kind: 'type', values: ['user/message'] }, { kind: 'text', text: 'needle' }, { kind: 'surface', values: ['current'] }] },
]

const eventResults = eventFilterCases.map(testCase => ({
  name: testCase.name,
  filters: query.materializeSessionEventResultFilters(testCase.filters),
  acceptedSeqs: query
    .filterSessionEventDocuments(documents, query.materializeSessionEventResultFilters(testCase.filters))
    .map(document => document.seq),
}))

const sessionFilterCases = [
  { name: 'no filters', filters: [] },
  { name: 'id list', filters: [{ kind: 'id', values: ['rec-persisted', 'rec-missing'] }] },
  { name: 'cwd with null', filters: [{ kind: 'cwd', values: ['/work', null] }] },
  { name: 'parent list', filters: [{ kind: 'parent', values: ['dsl-parent'] }] },
  { name: 'created-at window', filters: [{ kind: 'created-at', from: 9, to: 9 }] },
  { name: 'availability live', filters: [{ kind: 'availability', values: ['live'] }] },
  { name: 'availability persisted', filters: [{ kind: 'availability', values: ['persisted'] }] },
  { name: 'ANDed clauses', filters: [{ kind: 'cwd', values: ['/work'] }, { kind: 'availability', values: ['persisted'] }] },
]

const sessionResults = sessionFilterCases.map(testCase => ({
  name: testCase.name,
  filters: query.materializeSessionResultFilters(testCase.filters),
  acceptedIds: query
    .filterSessionResults(records, query.materializeSessionResultFilters(testCase.filters))
    .map(record => record.header.id),
}))

const golden = {
  sessionId,
  events,
  documents: documents.map(document => ({
    sessionId: document.sessionId,
    seq: document.seq,
    type: document.type,
    time: document.time,
    surface: document.surface,
    text: document.text,
  })),
  eventFilterCases: eventResults,
  sessionRecords: records.map(record => ({
    id: record.header.id,
    createdAt: record.header.createdAt,
    cwd: record.header.cwd ?? null,
    parentSession: record.header.parentSession ?? null,
    live: record.live,
    persisted: record.persisted,
  })),
  sessionFilterCases: sessionResults,
  materializedSessionFilters: query.materializeSessionResultFilters([
    { kind: 'id', values: ['b', 'a'] },
    { kind: 'cwd', values: [null, '/work'] },
    { kind: 'created-at', to: 3, from: 1 },
    { kind: 'availability', values: ['persisted', 'live'] },
  ]),
  materializedEventFilters: query.materializeSessionEventResultFilters([
    { kind: 'type', values: ['turn/end', 'turn/start'] },
    { kind: 'surface', values: ['log-only', 'current'] },
    { kind: 'text', text: '  Mixed   CASE needle ' },
    { kind: 'seq', from: 2, to: 4 },
  ]),
}

const goldenPath = join(root, 'testdata/dsh/session-query-dsl.golden.json')
if (process.argv.includes('--check')) {
  const committed = readFileSync(goldenPath, 'utf8')
  const rendered = JSON.stringify(golden, null, 2) + '\n'
  if (committed !== rendered) {
    console.error('session-query DSL golden is stale: re-run without --check')
    process.exit(1)
  }
  process.exit(0)
}
writeFileSync(goldenPath, JSON.stringify(golden, null, 2) + '\n')
console.log(`wrote ${goldenPath}`)