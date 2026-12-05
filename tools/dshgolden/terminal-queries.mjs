// Records what the published @xterm/headless terminal answers to terminal
// queries (DSR/DA/DECRQM) for packages/terminal/terminal-bash
// (terminal_protocol_test.go): the Go minimal responder must emit exactly
// these bytes, in this order, for the same chunk sequence.
//
// Runs only the PUBLISHED @xterm/headless npm package from
// frontend/node_modules (the emulator DSH feeds in src/session.ts), with an
// in-process terminal; nothing from the DSH source checkout is executed and
// no network request leaves the process.
//
// Usage (from the repo root): node tools/dshgolden/terminal-queries.mjs
//
// Writes packages/terminal/terminal-bash/testdata/xterm-queries.json:
//   { xtermVersion, scenarios: [{ name, cols, rows,
//       chunks: [string], replies: [[string]] }] }
// replies[i] lists the data events the terminal emitted while chunk i was
// written (a query split across chunks replies on the chunk that ends it).

import { mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'

const root = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const xtermDir = join(root, 'frontend/node_modules/@xterm/headless')
const xtermVersion = JSON.parse(readFileSync(join(xtermDir, 'package.json'), 'utf8')).version
const require = createRequire(join(root, 'package.json'))
const { Terminal } = require(join(xtermDir, 'lib-headless/xterm-headless.js'))

const S = (name, cols, rows, ...chunks) => ({ name, cols, rows, chunks })

const scenarios = [
  S('dsr-cursor-and-status', 80, 24, '\x1b[6n', '\x1b[5n', 'abc\x1b[6n', '\r\n\x1b[6n'),
  S('dsr-split-query', 80, 24, 'dsh> \x1b[', '6n'),
  S('dsr-private-and-variants', 80, 24, '\x1b[?6n', '\x1b[6;1n', '\x1b[0n', '\x1b[3n'),
  S('device-attributes', 80, 24, '\x1b[c', '\x1b[0c', '\x1b[1c', '\x1b[>c', '\x1b[>0c', '\x1b[>1;1;0c', '\x1b[>0q'),
  S('dec-rqm-defaults', 80, 24,
    ...([1, 2, 3, 4, 6, 7, 8, 9, 12, 20, 25, 45, 66, 67, 1000, 1002, 1003, 1004, 1005, 1006, 1015, 1016, 1047, 1048, 1049, 2004, 2026].
      map(mode => `\x1b[?${mode}$p`))),
  S('dec-rqm-after-set-reset', 80, 24,
    '\x1b[?7l\x1b[?7$p', '\x1b[?7h\x1b[?7$p', '\x1b[?25l\x1b[?25$p', '\x1b[?25h\x1b[?25$p',
    '\x1b[?1h\x1b[?1$p', '\x1b[?1l\x1b[?1$p', '\x1b[?2004h\x1b[?2004$p',
    '\x1b[?1000h\x1b[?1000$p', '\x1b[?1006h\x1b[?1006$p', '\x1b[?1000l\x1b[?1006l', '\x1b[?1000$p\x1b[?1006$p',
    '\x1b[4h\x1b[4$p', '\x1b[4l\x1b[4$p'),
  S('cursor-moves', 80, 24, '\x1b[3;4Hx\x1b[6n', '\x1b[5;10H\x1b[2A\x1b[3C\x1b[6n', '\x1b[10G\x1b[6n',
    '\x1b[d\x1b[6n', '\x1b[`\x1b[6n', '\x1b[2B\x1b[6n', '\x1b[3E\x1b[6n', '\x1b[2F\x1b[6n', '\x1b[4a\x1b[6n', '\x1b[3e\x1b[6n'),
  S('wrap-and-wide', 10, 5, '\x1b[1;10HX\x1b[6n', 'Y\x1b[6n', '\x1b[1;6H中\x1b[6n', '中\x1b[6n', 'abc\x1b[6n'),
  S('wrap-off', 10, 5, '\x1b[?7l\x1b[1;10Habc\x1b[6n', '\x1b[6n', '\x1b[?7h\x1b[6n'),
  S('tabs', 10, 5, '\x1b[1;5H\t\x1b[6n', '\t\x1b[6n', '\t\x1b[6n', '\x1b[Z\x1b[6n', '\x1b[2I\x1b[6n', '\x1b[2Z\x1b[6n',
    '\x1b[3g\x1b[1;1H\t\x1b[6n'),
  S('scroll-region-moves', 10, 10, '\x1b[3;6r\x1b[6n', '\x1b[5;1H\x1b[10A\x1b[6n', '\x1b[10B\x1b[6n',
    '\x1b[1;1H\x1b[10B\x1b[6n', '\x1b[99;99H\x1b[6n'),
  S('line-feeds', 10, 10, '\x1b[3;6r\x1b[6;1Hx\n\x1b[6n', '\x1b[2;1Hx\n\x1b[6n', '\x1b[24;1H\n\x1b[6n'),
  S('pending-wrap-cleared-by-line-feed', 10, 5, '\x1b[1;10HX\n\x1b[6n'),
  S('index-nel-ri', 10, 5, '\x1b[2;2H\x1bE\x1b[6n', '\x1bD\x1b[6n', '\x1bM\x1b[6n'),
  S('origin-mode', 10, 10, '\x1b[3;6r\x1b[?6h\x1b[1;1H\x1b[6n', '\x1b[?6l\x1b[1;1H\x1b[6n'),
  S('save-restore', 10, 5, '\x1b[3;7H\x1b7\x1b[1;1H\x1b8\x1b[6n', '\x1b[2;2H\x1b[s\x1b[1;1H\x1b[u\x1b[6n', '\x1b[?1048h\x1b[4;4H\x1b[?1048l\x1b[6n'),
  S('alternate-screens', 10, 5, '\x1b[3;7H\x1b[?47h\x1b[1;1H\x1b[?47l\x1b[6n', '\x1b[3;7H\x1b[?1049h\x1b[1;1H\x1b[?1049l\x1b[6n',
    '\x1b[2;3H\x1b[?1047h\x1b[4;4H\x1b[?1047l\x1b[6n'),
  S('erase-keeps-cursor', 10, 5, '\x1b[1;5H\x1b[K\x1b[6n', '\x1b[2J\x1b[6n', '\x1b[1;10HX\x1b[K\x1b[6n', '\x1b[3;3H\x1b[X\x1b[6n'),
  S('osc-dcs-and-sgr-ignored', 20, 5, '\x1b]0;title\x07abc\x1b[6n', '\x1b]8;;http://x\x07link\x1b]8;;\x07\x1b[6n',
    '\x1bP1$r0m\x1b\\\x1b[31mred\x1b[0m\x1b[6n', '\x1b]133;D;0\x07dsh> \x1b[6n'),
  S('scroll-and-insert-keep-cursor', 10, 5, '\x1b[3;3H\x1b[S\x1b[6n', '\x1b[T\x1b[6n', '\x1b[2L\x1b[6n', '\x1b[1M\x1b[6n',
    '\x1b[2@\x1b[6n', '\x1b[2P\x1b[6n'),
  S('reset', 10, 5, '\x1b[3;3H\x1b[?7l\x1bc\x1b[6n', '\x1b[?7$p'),
  S('backspace-cr', 10, 5, 'abc\x08\x1b[6n', '\r\x1b[6n', 'x\x08\x08\x08\x1b[6n'),
  S('alt-screen-dec-rqm', 10, 5, '\x1b[?1049h\x1b[?1049$p', '\x1b[?1049l\x1b[?1049$p', '\x1b[?47h\x1b[?47$p', '\x1b[?47l\x1b[?47$p'),
  S('full-screen-program', 20, 6, '\x1b[?1049h\x1b[2J\x1b[Hline one\r\nline two\x1b[6n', '\x1b[3;7H\x1b[6n', '\x1b[?1049l\x1b[6n'),
  S('scrolling-output', 12, 4, 'a\r\nb\r\nc\r\nd\r\ne\r\nf\x1b[6n', '\x1b[4;1H\r\ng\r\nh\x1b[6n'),
  S('cursor-style-and-sgr', 12, 4, '\x1b[2 qabc\x1b[6n', '\x1b[1;31;4mred\x1b[0m\x1b[6n'),
]

const recorded = []
for (const scenario of scenarios) {
  const terminal = new Terminal({ cols: scenario.cols, rows: scenario.rows, scrollback: 0 })
  let events = []
  terminal.onData(data => { events.push(data) })
  const replies = []
  for (const chunk of scenario.chunks) {
    events = []
    await new Promise(resolve => { terminal.write(chunk, () => { resolve() }) })
    await new Promise(resolve => setTimeout(resolve, 0))
    replies.push(events.slice())
  }
  terminal.dispose()
  recorded.push({ name: scenario.name, cols: scenario.cols, rows: scenario.rows, chunks: scenario.chunks, replies })
}

const out = join(root, 'packages/terminal/terminal-bash/testdata/xterm-queries.json')
mkdirSync(dirname(out), { recursive: true })
writeFileSync(out, JSON.stringify({ xtermVersion, scenarios: recorded }, null, 2) + '\n')
console.log(`wrote ${out} (${recorded.length} scenarios, @xterm/headless ${xtermVersion})`)