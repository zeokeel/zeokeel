// Byte-for-byte golden for the session-snapshot normalizers, generated from
// DSH v0.2.3-alpha.3 `@deepseek-ai/dsh-session-snapshot/src/normalize.ts`.
//
// Usage (from the repo root):
//   node tools/dshgolden/session-snapshot-normalize.mjs [--check]
//
// Writes testdata/dsh/session-snapshot-normalize.golden.json. With --check it
// re-renders and compares against the committed golden instead of writing it
// (exit 1 on any difference).
//
// Source of the reference implementation:
//   1. preferred: the published npm package under
//      frontend/node_modules/@deepseek-ai/dsh-session-snapshot/lib/normalize.js
//      (only importable when a published tarball is installed);
//   2. fallback: the read-only DSH checkout at $DSH_SRC
//      (default /root/.cache/zeokeel-scratch/src/dsh). `normalize.ts` is not
//      part of the published npm set, so this fixture package has to be taken
//      from the checkout. Its own imports are resolved against the PUBLISHED
//      packages in frontend/node_modules; the only other checkout source it
//      pulls in is @deepseek-ai/dsh-llm-replay (used by
//      normalizeSessionSnapshots), which is likewise unpublished. Nothing from
//      the checkout is ever installed or executed as a script: the sources are
//      copied into a temporary directory and imported as libraries, and Node
//      strips/transforms their TypeScript types.

import { execFileSync } from 'node:child_process'
import { copyFileSync, cpSync, existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, symlinkSync, writeFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'

const root = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const modules = join(root, 'frontend/node_modules/@deepseek-ai')
const dshSrc = process.env.DSH_SRC ?? '/root/.cache/zeokeel-scratch/src/dsh'
const fixtureDir = join(root, 'testdata/dsh')
const goldenPath = join(fixtureDir, 'session-snapshot-normalize.golden.json')

const SNAPSHOT_PKG = 'dsh-session-snapshot'

/** Import the published normalizer when it is installed. */
async function loadPublished() {
  const entry = join(modules, SNAPSHOT_PKG, 'lib/normalize.js')
  if (!existsSync(entry)) return undefined
  return import(pathToFileURL(entry).href)
}

/**
 * Import the checkout's normalizer against the published dependency set.
 * The three local source files and the llm-replay package are copied into a
 * temporary directory so bare imports resolve against frontend/node_modules.
 */
async function loadFromCheckout() {
  const snapshotSrc = join(dshSrc, 'packages/test-support/session-snapshot/src')
  const replaySrc = join(dshSrc, 'packages/test-support/llm-replay/src')
  if (!existsSync(join(snapshotSrc, 'normalize.ts')) || !existsSync(join(replaySrc, 'index.ts'))) {
    throw new Error(`session-snapshot golden needs the DSH checkout at $DSH_SRC (${dshSrc})`)
  }
  const work = mkdtempSync(join(process.env.TMPDIR ?? '/tmp', 'dsh-snapshot-golden-'))
  for (const file of ['normalize.ts', 'identity.ts', 'session-files.ts']) {
    copyFileSync(join(snapshotSrc, file), join(work, file))
  }
  const installed = join(work, 'node_modules/@deepseek-ai')
  mkdirSync(installed, { recursive: true })
  for (const name of readdirSync(modules)) {
    symlinkSync(join(modules, name), join(installed, name), 'dir')
  }
  cpSync(replaySrc, join(work, 'llm-replay'), { recursive: true })
  const replayEntry = pathToFileURL(join(work, 'llm-replay/index.ts')).href
  const { registerHooks } = await import('node:module')
  registerHooks({
    resolve(specifier, context, nextResolve) {
      if (specifier === '@deepseek-ai/dsh-llm-replay') return { url: replayEntry, shortCircuit: true }
      if (specifier === '@deepseek-ai/dsh-session-snapshot') {
        return { url: pathToFileURL(join(work, 'normalize.ts')).href, shortCircuit: true }
      }
      return nextResolve(specifier, context)
    },
  })
  return import(pathToFileURL(join(work, 'normalize.ts')).href)
}

async function loadNormalizer() {
  const published = await loadPublished()
  if (published !== undefined) return { module: published, source: 'published' }
  if (!process.execArgv.includes('--experimental-transform-types')) {
    // llm-replay's TypeScript uses parameter properties, which strip-only mode rejects.
    execFileSync(process.execPath, ['--experimental-transform-types', ...process.execArgv, fileURLToPath(import.meta.url), ...process.argv.slice(2)], {
      stdio: 'inherit',
      env: process.env,
    })
    process.exit(0)
  }
  return { module: await loadFromCheckout(), source: 'checkout' }
}

const { module: normalize, source } = await loadNormalizer()

const sessionLog = readFileSync(join(fixtureDir, 'session-snapshot-normalize-fixture.jsonl'), 'utf8')
const stdout = readFileSync(join(fixtureDir, 'session-snapshot-normalize-stdout.ndjson'), 'utf8')
// Complete, schema-valid v4 snapshots for the migrating comparison entry point
// (prepareSessionSnapshotFixtureForComparison validates every row).
const snapshotInputs = [
  'packages/session/session-format-catalog/testdata/golden/session--text-turn.v4.jsonl',
  'packages/session/session-format-catalog/testdata/golden/sdk--serial-created.v4.jsonl',
  'packages/session/session-format/v4events/testdata/snapshots/session--hook-cc-pretool-ask--session.v4.jsonl',
]
const snapshotLogs = snapshotInputs.map(relative => readFileSync(join(root, relative), 'utf8'))
const snapshotContext = { sessionIds: [], cwd: '/workspace' }
// Alias and path-boundary case: the parent directory is a known cwd spelling.
const aliasLog = readFileSync(join(fixtureDir, 'session-snapshot-normalize-alias.jsonl'), 'utf8')
const aliasContext = { sessionIds: [], cwd: '/tmp/work/session-1', cwdAliases: ['/tmp/work'] }

const context = {
  sessionIds: ['3f2b8c1e-9a4d-4e6f-8b2a-1c2d3e4f5a6b'],
  cwd: '/tmp/dsh-acp-snap-3f9c2a1b4/session-abc123def456',
  cwdAliases: ['/tmp/dsh-acp-snap-3f9c2a1b4'],
}

const cases = {}
const record = (name, run) => { cases[name] = run() }

record('normalizeSessionLog.default', () => normalize.normalizeSessionLog(sessionLog, context))
record('normalizeSessionLog.native', () => normalize.normalizeSessionLog(sessionLog, context, { cwdPathMode: 'native' }))
record('normalizeSessionLog.preserve', () => normalize.normalizeSessionLog(sessionLog, context, { identityMode: 'preserve' }))
record('normalizeSessionLog.noSessionIds', () => normalize.normalizeSessionLog(sessionLog, { ...context, sessionIds: [] }))
record('normalizeSessionSnapshot.default', () => normalize.normalizeSessionSnapshot(sessionLog, context))
record('normalizeSessionSnapshot.native', () => normalize.normalizeSessionSnapshot(sessionLog, context, { cwdPathMode: 'native' }))
record('scrubSessionSnapshot', () => normalize.scrubSessionSnapshot(sessionLog))
record('scrubModelRequestBulk', () => normalize.scrubModelRequestBulk(sessionLog))
record('scrubSystemPrompts', () => normalize.scrubSystemPrompts(sessionLog))
record('scrubToolSchemas', () => normalize.scrubToolSchemas(sessionLog))
record('tokenizeSessionFixtureCwd.header', () => normalize.tokenizeSessionFixtureCwd(sessionLog))
record('tokenizeSessionFixtureCwd.explicit', () => normalize.tokenizeSessionFixtureCwd(sessionLog, context.cwd))
record('normalizeStdout.default', () => normalize.normalizeStdout(stdout, context))
record('normalizeStdout.native', () => normalize.normalizeStdout(stdout, context, { cwdPathMode: 'native' }))
record('normalizeSessionFormatMetadata.bare', () => normalize.normalizeSessionFormatMetadata(sessionLog))
record('normalizeSessionFormatMetadata.source4', () => normalize.normalizeSessionFormatMetadata(sessionLog, 4))
record('normalizeSessionSnapshots.default', () => normalize.normalizeSessionSnapshots(snapshotLogs, snapshotContext))
record('normalizeSessionSnapshots.nativeWriter', () => normalize.normalizeSessionSnapshots(snapshotLogs, snapshotContext, { nativeWriterOutput: true }))
record('normalizeSessionLog.empty', () => normalize.normalizeSessionLog('', context))
record('normalizeStdout.empty', () => normalize.normalizeStdout('', context))
record('normalizeSessionLog.aliasBoundaries', () => normalize.normalizeSessionLog(aliasLog, aliasContext))
record('normalizeSessionLog.twice', () => normalize.normalizeSessionLog(cases['normalizeSessionLog.default'], context))
record('normalizeSessionSnapshot.twice', () => normalize.normalizeSessionSnapshot(cases['normalizeSessionSnapshot.default'], context))
record('normalizeSessionLog.catalogTextTurn', () => normalize.normalizeSessionLog(snapshotLogs[0], snapshotContext))
record('normalizeSessionSnapshot.catalogSdk', () => normalize.normalizeSessionSnapshot(snapshotLogs[1], snapshotContext))

const spillPaths = {}
for (const [name, path] of normalize.extractSnapshotSpillPaths(sessionLog)) spillPaths[name] = path

const inputs = {
  sessionLog: 'testdata/dsh/session-snapshot-normalize-fixture.jsonl',
  aliasLog: 'testdata/dsh/session-snapshot-normalize-alias.jsonl',
  stdout: 'testdata/dsh/session-snapshot-normalize-stdout.ndjson',
  snapshots: snapshotInputs,
}
const golden = { generatedBy: { package: '@deepseek-ai/dsh-session-snapshot', version: '0.2.3-alpha.3', source }, context, snapshotContext, aliasContext, inputs, cases, spillPaths }
const rendered = JSON.stringify(golden, null, 2) + '\n'

if (process.argv.includes('--check')) {
  const committed = readFileSync(goldenPath, 'utf8')
  if (committed !== rendered) {
    console.error('session-snapshot-normalize golden is stale: re-run without --check')
    process.exit(1)
  }
  process.exit(0)
}

writeFileSync(goldenPath, rendered)
console.log(`wrote ${goldenPath} (${Object.keys(cases).length} cases, source: ${source})`)