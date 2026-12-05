// Windows-safe names for committed fixture trees — the Node twin of
// internal/winsafe (same encoding, see its package comment). Generators write
// a tree with DSH's real names, then call encodeTree(dir) before committing;
// decodeTreeCopy(from, to) restores DSH's names when a generator reads a
// committed tree back (e.g. the sqlite import golden starts from the jsonl one).
import { cpSync, mkdirSync, readdirSync, renameSync, statSync } from 'node:fs'
import { join } from 'node:path'

const RESERVED = /^(con|prn|aux|nul|com[1-9]|lpt[1-9])$/i

/** Escape one path segment (EncodeName in internal/winsafe). */
export function encodeName(name) {
  const bytes = Buffer.from(name, 'utf8')
  let out = ''
  for (let i = 0; i < bytes.length; i++) {
    const c = bytes[i]
    const last = i === bytes.length - 1
    if (c === 0x25 || c < 0x20 || '<>:"|?*'.includes(String.fromCharCode(c)) || (last && (c === 0x2e || c === 0x20))) {
      out += '%' + c.toString(16).toUpperCase().padStart(2, '0')
    } else {
      out += String.fromCharCode(c)
    }
  }
  // Re-decode the untouched multi-byte runs as UTF-8.
  out = Buffer.from(out, 'latin1').toString('utf8')
  if (RESERVED.test(out.split('.')[0])) out = '%' + out.charCodeAt(0).toString(16).toUpperCase().padStart(2, '0') + out.slice(1)
  return out
}

/** Undo encodeName. */
export function decodeName(name) {
  if (!name.includes('%')) return name
  const bytes = []
  const raw = Buffer.from(name, 'utf8')
  for (let i = 0; i < raw.length; i++) {
    if (raw[i] === 0x25 && i + 2 < raw.length) {
      const hex = raw.subarray(i + 1, i + 3).toString('latin1')
      if (/^[0-9A-Fa-f]{2}$/.test(hex)) { bytes.push(parseInt(hex, 16)); i += 2; continue }
    }
    bytes.push(raw[i])
  }
  return Buffer.from(bytes).toString('utf8')
}

/** Rename every entry under dir (depth first) to its Windows-safe name. */
export function encodeTree(dir) {
  for (const entry of readdirSync(dir)) {
    const path = join(dir, entry)
    if (statSync(path).isDirectory()) encodeTree(path)
    const safe = encodeName(entry)
    if (safe !== entry) renameSync(path, join(dir, safe))
  }
}

/** Copy a committed (encoded) tree to `to`, restoring DSH's names. */
export function decodeTreeCopy(from, to) {
  mkdirSync(to, { recursive: true })
  for (const entry of readdirSync(from)) {
    const source = join(from, entry)
    const target = join(to, decodeName(entry))
    if (statSync(source).isDirectory()) decodeTreeCopy(source, target)
    else cpSync(source, target)
  }
}
