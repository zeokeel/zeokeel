// Generates jsdiff 9.0.0 (`diff` on npm) golden hunks for the Go ports of
// DSH's `computeHunkDiffs` (packages/fs/tool-fs/src/diff.ts) and
// `compareText` (packages/deliverables/workspace-changes/src/compare.ts).
//
// Only the published npm package is imported (resolved from
// frontend/node_modules); nothing from the DSH checkout is executed. Both DSH
// call sites pass `{ context: 3 }` (compareText also passes `{ timeout }`) to
// `structuredPatch`, so the golden records exactly what those calls return.
//
// Usage (from the repo root): node tools/dshgolden/tool-fs-diff.mjs
// Writes packages/fs/tool-fs/testdata/jsdiff-hunks.json and
// packages/deliverables/workspace-changes/testdata/jsdiff-compare.json.

import { writeFileSync, mkdirSync } from 'node:fs'
import { createRequire } from 'node:module'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const root = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const require = createRequire(join(root, 'frontend/package.json'))
const { structuredPatch } = require('diff')

const CONTEXT = 3

// Fixed, hand-written cases: every hunk shape diff.spec.ts and compare.spec.ts name.
const cases = [
  ['single-line-change', 'a\nb\nc\nd\ne\nf\ng\nh\nb\nc\nd\ne\nf\ng\nh\n'],
  ['no-op', 'same\ntext\n', 'same\ntext\n'],
  ['insert-into-empty', '', 'first\nsecond\n'],
  ['delete-whole-file', 'only\nline\n', ''],
  ['both-empty', '', ''],
  ['no-trailing-newline-change', 'a\nb', 'a\nc'],
  ['add-trailing-newline', 'a\nb', 'a\nb\n'],
  ['remove-trailing-newline', 'a\nb\n', 'a\nb'],
  ['crlf-lines', 'a\r\nb\r\nc\r\n', 'a\r\nB\r\nc\r\n'],
  ['scattered-replace-all', 'x\n1\nx\n2\nx\n3\nx\n4\nx\n5\nx\n'],
  ['unicode-lines', '中\n文\n行\n', '中\n文!\n行\n'],
  ['empty-line-churn', '\n\n\n', '\nX\n\n'],
  ['long-gap', Array.from({ length: 40 }, (_, i) => `line ${i}`).join('\n') + '\n'],
]
// A second side for the paired cases (the first entry is the before text).
cases[0].push('a\nb\nc\nD\ne\nf\ng\nh\nb\nX\nd\ne\nf\ng\nh\n')
cases[8].push('a\r\nB\r\nc\r\n')
cases[9].push('x\n1\ny\n2\nz\n3\nw\n4\nv\n5\nu\n')
cases[10].push('中\n文？\n行\n')
cases[12].push(
  Array.from({ length: 40 }, (_, i) => (i === 3 || i === 19 || i === 36 ? `line ${i} edited` : `line ${i}`)).join('\n') + '\n',
)

// Deterministic pseudo-random corpus (LCG) so the file is reproducible.
const lcg = (seed) => () => ((seed = (seed * 1103515245 + 12345) % 2147483648) / 2147483648)
const random = lcg(20261203)
const words = ['alpha', 'beta', 'gamma', 'delta', '\u4e2d\u6587', '', '  spaced  ', 'x\ty']
const line = () => words[Math.floor(random() * words.length)]
const text = (count, trailing) => Array.from({ length: count }, line).join('\n') + (trailing ? '\n' : '')
for (let i = 0; i < 40; i += 1) {
  const before = text(Math.floor(random() * 12), random() < 0.7)
  const after = text(Math.floor(random() * 12), random() < 0.7)
  cases.push([`random-${i}`, before, after])
}

const diffsOf = (path, before, after) => {
  const patch = structuredPatch('', '', before, after, undefined, undefined, { context: CONTEXT })
  return patch.hunks.map((hunk) => {
    const oldLines = []
    const newLines = []
    for (const line of hunk.lines) {
      if (line.startsWith('\\')) continue
      const text = line.slice(1)
      if (line.startsWith('-')) oldLines.push(text)
      else if (line.startsWith('+')) newLines.push(text)
      else {
        oldLines.push(text)
        newLines.push(text)
      }
    }
    return { path, oldText: oldLines.length > 0 ? oldLines.join('\n') : null, newText: newLines.join('\n') }
  })
}

const hunkFile = cases.map(([name, before, after = before]) => ({ name, before, after, diffs: diffsOf('f.txt', before, after) }))
const toolFsDir = join(root, 'packages/fs/tool-fs/testdata')
mkdirSync(toolFsDir, { recursive: true })
writeFileSync(join(toolFsDir, 'jsdiff-hunks.json'), `${JSON.stringify({ context: CONTEXT, cases: hunkFile }, null, 1)}\n`)

// compareText: terminate both sides, then structuredPatch('', '', old, new, { context, timeout }).
const terminated = (value) => (value === '' || value.endsWith('\n') ? value : `${value}\n`)
const linesOf = (value) => (value === '' ? [] : value.slice(0, -1).split('\n'))
const compare = cases.map(([name, before, after = before]) => {
  const oldText = terminated(before)
  const newText = terminated(after)
  const patch = structuredPatch('', '', oldText, newText, undefined, undefined, { context: CONTEXT, timeout: 5000 })
  let hunks
  let coarse = false
  if (patch === undefined) {
    coarse = true
    const oldLines = linesOf(oldText)
    const newLines = linesOf(newText)
    hunks = [{
      oldStart: 1, oldLines: oldLines.length, newStart: 1, newLines: newLines.length,
      lines: [...oldLines.map((line) => `-${line}`), ...newLines.map((line) => `+${line}`)],
    }]
  } else {
    hunks = patch.hunks.map(({ oldStart, oldLines, newStart, newLines, lines }) => ({ oldStart, oldLines, newStart, newLines, lines }))
  }
  let added = 0
  let deleted = 0
  for (const hunk of hunks) {
    for (const line of hunk.lines) {
      if (line.startsWith('+')) added += 1
      else if (line.startsWith('-')) deleted += 1
    }
  }
  return { name, before: before === null ? null : before, after: after === null ? null : after, coarse, added, deleted, hunks }
})
const changesDir = join(root, 'packages/deliverables/workspace-changes/testdata')
mkdirSync(changesDir, { recursive: true })
writeFileSync(join(changesDir, 'jsdiff-compare.json'), `${JSON.stringify({ context: CONTEXT, cases: compare }, null, 1)}\n`)

console.log(`wrote ${hunkFile.length} tool-fs cases and ${compare.length} compare cases`)