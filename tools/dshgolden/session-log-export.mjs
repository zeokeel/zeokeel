// Byte-for-byte golden for the session-log-export serializers, generated from
// the PUBLISHED DSH v0.2.3-alpha.3 npm lib under frontend/node_modules/
// (@deepseek-ai/dsh-session-log-export/lib). Nothing from the DSH source
// checkout is executed.
//
// Usage (from the repo root):
//   node tools/dshgolden/session-log-export.mjs [--check]
//
// Writes testdata/dsh/session-log-export.golden.json:
//   { "serializedLog": "<JSONL text>", "markdown": "<Markdown text>" }
// With --check it re-renders and compares against the committed golden instead
// of writing it (exit 1 on any difference).

import { readFileSync, writeFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'

const root = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const modules = join(root, 'frontend/node_modules/@deepseek-ai')
const load = (pkg, entry = 'lib/index.js') => import(pathToFileURL(join(modules, pkg, entry)).href)

const exporting = await load('dsh-session-log-export')

const fixturePath = join(root, 'testdata/dsh/session-log-export-fixture.json')
const goldenPath = join(root, 'testdata/dsh/session-log-export.golden.json')
const fixture = JSON.parse(readFileSync(fixturePath, 'utf8'))

const serializedLog = exporting.serializeSessionLog(fixture.header, fixture.events)
const markdown = exporting.formatSessionMarkdown(fixture.events, fixture.sourcePath)
const golden = { serializedLog, markdown }

if (process.argv.includes('--check')) {
  const committed = readFileSync(goldenPath, 'utf8')
  const rendered = JSON.stringify(golden, null, 2) + '\n'
  if (committed !== rendered) {
    console.error('session-log-export golden is stale: re-run without --check')
    process.exit(1)
  }
  process.exit(0)
}

writeFileSync(goldenPath, JSON.stringify(golden, null, 2) + '\n')
console.log(`wrote ${goldenPath}`)