// Records the HTML→markdown conversion DSH packages/web/tool-web/src/fetch.ts
// performs, for packages/web/tool-web/markdown_test.go.
//
// Runs only the PUBLISHED turndown and @joplin/turndown-plugin-gfm npm packages
// under frontend/node_modules/, configured exactly as fetch.ts configures them
// (turndown 7.2.5 with `headingStyle: 'atx'`, `codeBlockStyle: 'fenced'`,
// `bulletListMarker: '-'`, the gfm plugin, and the package's own
// `removeNonVisibleContent` / `tableCellWithoutSpanExpansion` /
// `tableRowWithoutSpanExpansion` rules). Nothing from the DSH source checkout is
// executed and no network request leaves the process.
//
// Usage (from the repo root): node tools/dshgolden/tool-web-turndown.mjs
//
// Writes packages/web/tool-web/testdata/turndown.json:
//   { turndownVersion, gfmVersion, cases: [{ html, markdown }] }

import { readFileSync, writeFileSync, mkdirSync } from 'node:fs'
import { createRequire } from 'node:module'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const root = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const require = createRequire(join(root, 'frontend/node_modules/'))
const TurndownService = require('turndown')
const { gfm } = require('@joplin/turndown-plugin-gfm')
const turndownVersion = require('turndown/package.json').version
const gfmVersion = require('@joplin/turndown-plugin-gfm/package.json').version

// The converter fetch.ts builds once at module load.
const turndown = new TurndownService({ headingStyle: 'atx', codeBlockStyle: 'fenced', bulletListMarker: '-' })
turndown.use(gfm)
turndown.addRule('removeNonVisibleContent', {
  filter (node) {
    if (['SCRIPT', 'STYLE', 'NOSCRIPT', 'TEMPLATE', 'IFRAME', 'OBJECT', 'EMBED'].includes(node.nodeName)) return true
    if (node.hasAttribute('hidden') || node.getAttribute('aria-hidden')?.toLowerCase() === 'true') return true
    if (node.nodeName === 'INPUT' && node.getAttribute('type')?.toLowerCase() === 'hidden') return true
    const declarations = node.getAttribute('style')?.split(';') ?? []
    return declarations.some((declaration) => {
      const separator = declaration.indexOf(':')
      if (separator === -1) return false
      const property = declaration.slice(0, separator).trim().toLowerCase()
      const value = declaration.slice(separator + 1).trim().toLowerCase().replace(/\s*!important\s*$/u, '')
      return (property === 'display' && value === 'none') ||
        (property === 'visibility' && (value === 'hidden' || value === 'collapse'))
    })
  },
  replacement () { return '' },
})
function renderTableCell (content, index) {
  const prefix = index === 0 ? '| ' : ' '
  const escaped = content.trim().replace(/\n\r/g, '<br>').replace(/\n/g, '<br>').replace(/\|+/g, '\\|').padEnd(3, ' ')
  return `${prefix}${escaped} |`
}
function isTableHeadingRow (row) {
  const cells = Array.from(row.cells)
  const section = row.parentElement
  const table = section.parentElement
  return (section.nodeName === 'THEAD' || table.rows[0] === row) && cells.every(cell => cell.nodeName === 'TH')
}
function tableBorder (cell) {
  const alignment = (cell.getAttribute('align') || cell.style.textAlign || '').toLowerCase()
  if (alignment === 'left') return ':---'
  if (alignment === 'right') return '---:'
  if (alignment === 'center') return ':---:'
  return '---'
}
turndown.addRule('tableCellWithoutSpanExpansion', {
  filter: ['th', 'td'],
  replacement (content, node) {
    const cell = node
    const row = cell.parentNode
    return renderTableCell(content, Array.prototype.indexOf.call(row.childNodes, cell))
  },
})
turndown.addRule('tableRowWithoutSpanExpansion', {
  filter: 'tr',
  replacement (content, node) {
    const row = node
    const border = isTableHeadingRow(row)
      ? Array.from(row.cells, (cell, index) => renderTableCell(tableBorder(cell), index)).join('')
      : ''
    return `\n${content}${border.length > 0 ? `\n${border}` : ''}`
  },
})

// Cases: the fixtures DSH's tool-web.spec.ts asserts byte for byte, plus the
// shapes real pages produce (navigation lists, article bodies, tables with
// alignment and captions, code fences, definition lists, whitespace-only
// markup, malformed input).
const corpus = JSON.parse(readFileSync(join(root, 'tools/dshgolden/tool-web-turndown-cases.json'), 'utf8'))

const cases = corpus.map((html) => ({ html, markdown: turndown.turndown(html) }))
const out = join(root, 'packages/web/tool-web/testdata/turndown.json')
mkdirSync(dirname(out), { recursive: true })
writeFileSync(out, JSON.stringify({ turndownVersion, gfmVersion, cases }, null, 2) + '\n')
console.log(`wrote ${out} (${cases.length} cases, turndown ${turndownVersion}, gfm ${gfmVersion})`)