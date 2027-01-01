/**
 * 受限 Markdown 解析（ADR-267）：只认常见 GFM 语法，输出纯数据结构，由 Markdown.tsx 渲染为 React 元素。
 * - 不解析原始 HTML：`<script>`、`<img onerror>` 等一律作为文字保留；
 * - 链接只接受 http / https / mailto 与站内相对路径（safeHref），其余协议只显示文字；
 * - 图片默认不加载，显示为链接，由渲染层按需加载；
 * - 未闭合的代码块按代码块显示、未闭合的强调按原文显示（流式输出中途不抖动）。
 * 解析为线性或近线性复杂度，病态输入（大量 `*`、`[`）有上限保护。
 */

export type LinkKind = 'external' | 'internal' | 'mailto'

export type Inline =
  | { t: 'text'; v: string }
  | { t: 'code'; v: string }
  | { t: 'strong' | 'em' | 'del'; c: Inline[] }
  | { t: 'link'; kind: LinkKind; href: string; c: Inline[] }
  | { t: 'image'; alt: string; kind?: LinkKind; href?: string }
  /** 行内公式（`$…$`、`\(…\)`，ADR-334）：v 为 TeX 源码。 */
  | { t: 'math'; v: string }

export type Align = 'left' | 'right' | 'center' | null

export interface ListItem {
  /** 任务列表：true 已完成、false 未完成；普通列表项省略。 */
  task?: boolean
  blocks: Block[]
}

export type Block =
  | { type: 'heading'; level: number; c: Inline[] }
  | { type: 'paragraph'; c: Inline[] }
  | { type: 'code'; lang: string; text: string; closed: boolean }
  | { type: 'list'; ordered: boolean; start: number; items: ListItem[] }
  | { type: 'quote'; blocks: Block[] }
  | { type: 'hr' }
  | { type: 'table'; align: Align[]; header: Inline[][]; rows: Inline[][][] }
  /** 块公式（`$$…$$`、`\[…\]`，ADR-334）；closed=false 为流式中尚未闭合。 */
  | { type: 'math'; tex: string; closed: boolean }

// ---------- 链接白名单 ----------

/** 链接地址白名单：http(s) / mailto 与站内绝对路径（不含协议相对地址 `//`、反斜杠）；其余返回 null。 */
export function safeHref(raw: string): { kind: LinkKind; href: string } | null {
  const href = raw.trim()
  // 控制字符、空白、反斜杠：浏览器会忽略或改写，可能把 "java\nscript:" 拼成危险协议
  // biome-ignore lint/suspicious/noControlCharactersInRegex: 明确拒绝控制字符
  if (href === '' || /[\s\u0000-\u001f\u007f\\]/.test(href)) return null
  if (/^https?:\/\/[^/?#]/i.test(href)) return { kind: 'external', href }
  if (/^mailto:[^/]/i.test(href)) return { kind: 'mailto', href }
  if (href.startsWith('/') && !href.startsWith('//')) return { kind: 'internal', href }
  return null
}

// ---------- 表格单元格（与 @zeokeel/assistant 的 splitMarkdownTables 共用） ----------

const SEPARATOR = /^\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?$/

/** 表格分隔行（`| --- | :-: |`）。 */
export function isTableSeparator(line: string): boolean {
  return SEPARATOR.test(line.trim())
}

/** 拆分一行表格的单元格：去掉首尾竖线与空白，\| 为单元格内的竖线。 */
export function tableCells(line: string): string[] {
  let s = line.trim()
  if (s.startsWith('|')) s = s.slice(1)
  if (s.endsWith('|') && !s.endsWith('\\|')) s = s.slice(0, -1)
  return s.split(/(?<!\\)\|/).map((c) => c.trim().replaceAll('\\|', '|'))
}

function cellAlign(c: string): Align {
  const l = c.startsWith(':')
  const r = c.endsWith(':')
  return l && r ? 'center' : l ? 'left' : r ? 'right' : null
}

// ---------- 行内 ----------

const PUNCT = /[!-/:-@[-`{-~]/
const ALNUM = /[\p{L}\p{N}]/u
const URL_CHARS = /^https?:\/\/[A-Za-z0-9\-._~:/?#[\]@!$&'()*+,;=%]+/i
const AUTOLINK = /^<([A-Za-z][A-Za-z0-9+.-]{1,31}:[^\s<>]+)>/
/** 链接文字的最大长度：防止大量 `[` 时退化为平方复杂度。 */
const MAX_LABEL = 1000

const isSpace = (c: string | undefined) => c === undefined || /\s/.test(c)

/** 去掉裸 URL 末尾的标点；右括号仅在不配对时去掉。 */
function trimUrl(url: string): string {
  let u = url
  for (;;) {
    const last = u.at(-1)
    if (last && '.,;:!?\'"*_~'.includes(last)) u = u.slice(0, -1)
    else if (last === ')' && (u.match(/\(/g)?.length ?? 0) < (u.match(/\)/g)?.length ?? 0)) u = u.slice(0, -1)
    else if (last === ']' && !u.includes('[')) u = u.slice(0, -1)
    else return u
  }
}

/** 解析 `[label](dest "title")`，s[i] 为 `[`。 */
function linkAt(s: string, i: number): { label: string; dest: string; end: number } | null {
  let depth = 0
  let k = i
  for (; k < s.length && k - i <= MAX_LABEL; k++) {
    const c = s[k]
    if (c === '\\') k++
    else if (c === '[') depth++
    else if (c === ']' && --depth === 0) break
  }
  if (depth !== 0 || s[k] !== ']' || s[k + 1] !== '(') return null
  let p = k + 2
  while (s[p] === ' ') p++
  let dest = ''
  if (s[p] === '<') {
    const close = s.indexOf('>', p)
    if (close < 0) return null
    dest = s.slice(p + 1, close)
    p = close + 1
  } else {
    let paren = 0
    const from = p
    for (; p < s.length; p++) {
      const c = s[p]
      if (c === '(') paren++
      else if (c === ')') {
        if (paren === 0) break
        paren--
      } else if (c === ' ' || c === '\n') break
    }
    dest = s.slice(from, p)
  }
  while (s[p] === ' ' || s[p] === '\n') p++
  const q = s[p]
  if (q === '"' || q === "'") {
    const close = s.indexOf(q, p + 1)
    if (close < 0) return null
    p = close + 1
    while (s[p] === ' ') p++
  }
  if (s[p] !== ')') return null
  return { label: s.slice(i + 1, k), dest, end: p + 1 }
}

const DIGIT = /[0-9]/

/**
 * 行内公式 `$…$` / `$$…$$`（s[i] 为 `$`）：开启符后不能是空白，闭合符前不能是空白或反斜杠，
 * 单个 `$` 的闭合符后不能紧跟数字（"$5 和 $10"、"$5$10" 是金额）。找不到闭合时记入 noCloseFrom，避免平方复杂度。
 */
function mathAt(s: string, i: number, noCloseFrom: Record<string, number>): { tex: string; end: number } | null {
  const d = s[i + 1] === '$' ? '$$' : '$'
  const from = i + d.length
  if (isSpace(s[from]) || s[from] === '$') return null
  if (from >= (noCloseFrom[d] ?? Number.POSITIVE_INFINITY)) return null
  for (let j = s.indexOf(d, from + 1); j >= 0; j = s.indexOf(d, j + 1)) {
    if (isSpace(s[j - 1]) || s[j - 1] === '\\') continue
    if (d === '$' && (s[j + 1] === '$' || DIGIT.test(s[j + 1] ?? ''))) continue
    return { tex: s.slice(from, j), end: j + d.length }
  }
  noCloseFrom[d] = Math.min(noCloseFrom[d] ?? Number.POSITIVE_INFINITY, from)
  return null
}

/** 解析一段行内文字。 */
export function parseInline(s: string): Inline[] {
  const out: Inline[] = []
  let buf = ''
  const flush = () => {
    if (buf !== '') out.push({ t: 'text', v: buf })
    buf = ''
  }
  const push = (...nodes: Inline[]) => {
    flush()
    out.push(...nodes)
  }
  // 某种分隔符从某位置起已确认找不到闭合：之后的同类开启符直接按文字处理（闭合是否有效与开启符无关）
  const noCloseFrom: Record<string, number> = {}
  const findClose = (d: string, from: number): number => {
    if (from >= (noCloseFrom[d] ?? Number.POSITIVE_INFINITY)) return -1
    for (let j = s.indexOf(d, from); j >= 0; j = s.indexOf(d, j + 1)) {
      if (isSpace(s[j - 1])) continue
      if (d.length === 1 && (s[j + 1] === d || s[j - 1] === d)) continue
      if (d[0] === '_' && ALNUM.test(s[j + d.length] ?? '')) continue
      return j
    }
    noCloseFrom[d] = Math.min(noCloseFrom[d] ?? Number.POSITIVE_INFINITY, from)
    return -1
  }
  let i = 0
  while (i < s.length) {
    const ch = s[i] as string
    if (ch === '\\' && s[i + 1] === '(') {
      const j = s.indexOf('\\)', i + 2)
      if (j > i + 2) {
        push({ t: 'math', v: s.slice(i + 2, j).trim() })
        i = j + 2
        continue
      }
    }
    if (ch === '$') {
      const m = mathAt(s, i, noCloseFrom)
      if (m) {
        push({ t: 'math', v: m.tex })
        i = m.end
        continue
      }
      const d = s[i + 1] === '$' ? '$$' : '$'
      buf += d
      i += d.length
      continue
    }
    if (ch === '\\' && PUNCT.test(s[i + 1] ?? '')) {
      buf += s[i + 1]
      i += 2
      continue
    }
    if (ch === '`') {
      let n = 1
      while (s[i + n] === '`') n++
      const fence = '`'.repeat(n)
      let j = s.indexOf(fence, i + n)
      while (j >= 0 && s[j + n] === '`') {
        let e = j
        while (s[e] === '`') e++
        j = s.indexOf(fence, e)
      }
      if (j < 0) {
        buf += fence
        i += n
        continue
      }
      let code = s.slice(i + n, j).replaceAll('\n', ' ')
      if (code.length > 1 && code.startsWith(' ') && code.endsWith(' ') && code.trim() !== '') code = code.slice(1, -1)
      push({ t: 'code', v: code })
      i = j + n
      continue
    }
    if (ch === '!' && s[i + 1] === '[') {
      const r = linkAt(s, i + 1)
      if (r) {
        const h = safeHref(r.dest)
        push(h ? { t: 'image', alt: r.label, ...h } : { t: 'image', alt: r.label })
        i = r.end
        continue
      }
    }
    if (ch === '[') {
      const r = linkAt(s, i)
      if (r) {
        const h = safeHref(r.dest)
        const children = parseInline(r.label)
        if (h) push({ t: 'link', ...h, c: children })
        else push(...children)
        i = r.end
        continue
      }
    }
    if (ch === '<') {
      const m = AUTOLINK.exec(s.slice(i, i + 2048))
      const h = m ? safeHref(m[1] as string) : null
      if (m && h) {
        push({ t: 'link', ...h, c: [{ t: 'text', v: m[1] as string }] })
        i += m[0].length
        continue
      }
    }
    if ((ch === 'h' || ch === 'H') && !ALNUM.test(s[i - 1] ?? '')) {
      const m = URL_CHARS.exec(s.slice(i, i + 4096))
      if (m) {
        const url = trimUrl(m[0])
        const h = safeHref(url)
        if (h && url.length > 8) {
          push({ t: 'link', ...h, c: [{ t: 'text', v: url }] })
          i += url.length
          continue
        }
      }
    }
    if (ch === '*' || ch === '_' || ch === '~') {
      const double = s[i + 1] === ch
      if (ch === '~' && !double) {
        buf += ch
        i++
        continue
      }
      const d = double ? ch + ch : ch
      const after = s[i + d.length]
      const opens = !isSpace(after) && !(ch === '_' && ALNUM.test(s[i - 1] ?? ''))
      const j = opens ? findClose(d, i + d.length + 1) : -1
      if (j < 0) {
        buf += d
        i += d.length
        continue
      }
      const kind = ch === '~' ? 'del' : double ? 'strong' : 'em'
      push({ t: kind, c: parseInline(s.slice(i + d.length, j)) })
      i = j + d.length
      continue
    }
    buf += ch
    i++
  }
  flush()
  return out
}

// ---------- 块级 ----------

const FENCE = /^( {0,3})(`{3,}|~{3,})[ \t]*([^\s`]*)[^`]*$/
const HEADING = /^ {0,3}(#{1,6})(?:[ \t]+|$)(.*)$/
const HR = /^ {0,3}([-*_])([ \t]*\1){2,}[ \t]*$/
const QUOTE = /^ {0,3}>/
const LIST = /^( *)([-*+]|\d{1,9}[.)])(?:([ \t]+)(.*)|$)/
const TASK = /^\[([ xX])\](?:[ \t]+|$)/
/** 块公式开头：`$$`（可同行接内容）或 `\[`。 */
const MATH_OPEN = /^ {0,3}(\$\$|\\\[)(.*)$/
/** 嵌套深度上限：超过后按段落处理，防止 `>>>>>…` 递归过深。 */
const MAX_DEPTH = 16

const blank = (l: string) => l.trim() === ''
const indentOf = (l: string) => l.length - l.trimStart().length

function isTableStart(lines: string[], i: number): boolean {
  const line = lines[i] as string
  const next = lines[i + 1]
  return (
    line.includes('|') &&
    next !== undefined &&
    isTableSeparator(next) &&
    tableCells(next).length === tableCells(line).length
  )
}

/** 能打断段落的块开头。 */
function interrupts(lines: string[], i: number): boolean {
  const l = lines[i] as string
  if (FENCE.test(l) || HEADING.test(l) || HR.test(l) || QUOTE.test(l) || isTableStart(lines, i)) return true
  if (MATH_OPEN.test(l)) return true
  const m = LIST.exec(l)
  // 有序列表只有从 1 开始时才能打断段落（避免 "2024. 年" 这类文字被误认）
  return (
    !!m &&
    indentOf(l) <= 3 &&
    m[4] !== undefined &&
    m[4].trim() !== '' &&
    (/^[-*+]$/.test(m[2] as string) || /^1[.)]$/.test(m[2] as string))
  )
}

function parseBlocks(lines: string[], depth: number): Block[] {
  const out: Block[] = []
  let i = 0
  const n = lines.length
  while (i < n) {
    const line = lines[i] as string
    if (blank(line)) {
      i++
      continue
    }
    const nested = depth < MAX_DEPTH
    const fence = FENCE.exec(line)
    if (fence) {
      const ind = (fence[1] as string).length
      const mark = fence[2] as string
      const body: string[] = []
      let closed = false
      i++
      for (; i < n; i++) {
        const l = lines[i] as string
        const c = /^ {0,3}(`{3,}|~{3,})[ \t]*$/.exec(l)
        if (c && (c[1] as string)[0] === mark[0] && (c[1] as string).length >= mark.length) {
          closed = true
          i++
          break
        }
        body.push(l.slice(Math.min(ind, indentOf(l))))
      }
      out.push({ type: 'code', lang: fence[3] as string, text: body.join('\n'), closed })
      continue
    }
    const mo = MATH_OPEN.exec(line)
    if (mo) {
      const close = mo[1] === '$$' ? '$$' : '\\]'
      const first = (mo[2] as string).trim()
      // 同一行闭合：$$E=mc^2$$
      if (first.endsWith(close)) {
        const tex = first.slice(0, -close.length).trim()
        if (tex !== '') {
          out.push({ type: 'math', tex, closed: true })
          i++
          continue
        }
      }
      const body: string[] = first === '' ? [] : [first]
      let closed = false
      i++
      for (; i < n; i++) {
        const t = (lines[i] as string).trim()
        if (t.endsWith(close)) {
          const rest = t.slice(0, -close.length).trim()
          if (rest !== '') body.push(rest)
          closed = true
          i++
          break
        }
        body.push(lines[i] as string)
      }
      out.push({ type: 'math', tex: body.join('\n').trim(), closed })
      continue
    }
    const h = HEADING.exec(line)
    if (h) {
      const content = (h[2] as string)
        .replace(/[ \t]+#+[ \t]*$/, '')
        .replace(/^#+[ \t]*$/, '')
        .trim()
      out.push({ type: 'heading', level: (h[1] as string).length, c: parseInline(content) })
      i++
      continue
    }
    if (HR.test(line)) {
      out.push({ type: 'hr' })
      i++
      continue
    }
    if (nested && QUOTE.test(line)) {
      const inner: string[] = []
      while (i < n && QUOTE.test(lines[i] as string)) {
        inner.push((lines[i] as string).replace(/^ {0,3}> ?/, ''))
        i++
      }
      out.push({ type: 'quote', blocks: parseBlocks(inner, depth + 1) })
      continue
    }
    if (isTableStart(lines, i)) {
      const header = tableCells(line)
      const align = tableCells(lines[i + 1] as string).map(cellAlign)
      const rows: Inline[][][] = []
      i += 2
      // GFM：表格持续到空行或其他块开头
      while (i < n && !blank(lines[i] as string) && !interrupts(lines, i)) {
        const r = tableCells(lines[i] as string)
        rows.push(header.map((_, k) => parseInline(r[k] ?? '')))
        i++
      }
      out.push({ type: 'table', align, header: header.map((c) => parseInline(c)), rows })
      continue
    }
    const lm = LIST.exec(line)
    if (nested && lm && indentOf(line) <= 3) {
      const ordered = /\d/.test(lm[2] as string)
      const items: ListItem[] = []
      const start = ordered ? Number.parseInt(lm[2] as string, 10) : 1
      while (i < n) {
        const m = LIST.exec(lines[i] as string)
        if (!m || /\d/.test(m[2] as string) !== ordered || indentOf(lines[i] as string) > 3) break
        const markerIndent = (m[1] as string).length
        const gap = (m[3] ?? '').length
        const contentIndent = markerIndent + (m[2] as string).length + (gap >= 1 && gap <= 4 ? gap : 1)
        const item: string[] = [m[4] ?? '']
        let prevBlank = false
        i++
        while (i < n) {
          const l = lines[i] as string
          if (blank(l)) {
            item.push('')
            prevBlank = true
            i++
            continue
          }
          const ind = indentOf(l)
          if (ind >= contentIndent) {
            item.push(l.slice(contentIndent))
          } else if (ind > markerIndent && LIST.test(l)) {
            // 宽松嵌套：有序列表下两格缩进的子列表
            item.push(l.slice(ind))
          } else if (!prevBlank && !LIST.test(l) && !interrupts(lines, i)) {
            item.push(l.trimStart())
          } else break
          prevBlank = false
          i++
        }
        while (item.length > 0 && blank(item.at(-1) as string)) item.pop()
        const task = TASK.exec(item[0] as string)
        if (task) item[0] = (item[0] as string).slice(task[0].length)
        items.push({
          ...(task ? { task: task[1] !== ' ' } : {}),
          blocks: parseBlocks(item, depth + 1),
        })
      }
      out.push({ type: 'list', ordered, start, items })
      continue
    }
    const para: string[] = []
    while (i < n && !blank(lines[i] as string) && (para.length === 0 || !interrupts(lines, i))) {
      para.push((lines[i] as string).trim())
      i++
    }
    out.push({ type: 'paragraph', c: parseInline(para.join('\n')) })
  }
  return out
}

/** 解析 Markdown 文本为块列表。 */
export function parseMarkdown(text: string): Block[] {
  const lines = text
    .replace(/\r\n?/g, '\n')
    .split('\n')
    .map((l) => l.replace(/^\t+/, (m) => '    '.repeat(m.length)))
  return parseBlocks(lines, 0)
}

// ---------- 纯文本 ----------

function inlinePlain(nodes: Inline[]): string {
  return nodes
    .map((n) => {
      switch (n.t) {
        case 'text':
        case 'code':
        case 'math':
          return n.v
        case 'image':
          return n.alt
        default:
          return inlinePlain(n.c)
      }
    })
    .join('')
}

function blocksPlain(blocks: Block[]): string[] {
  return blocks.flatMap((b): string[] => {
    switch (b.type) {
      case 'heading':
      case 'paragraph':
        return [inlinePlain(b.c)]
      case 'code':
        return b.text === '' ? [] : [b.text]
      case 'math':
        return b.tex === '' ? [] : [b.tex]
      case 'list':
        return b.items.flatMap((it) => blocksPlain(it.blocks))
      case 'quote':
        return blocksPlain(b.blocks)
      case 'table':
        return [b.header, ...b.rows].map((r) => r.map(inlinePlain).join(' | '))
      default:
        return []
    }
  })
}

/** 去掉 Markdown 标记后的纯文本（列表摘要、通知预览等只显示纯文本的地方）。 */
export function markdownPlainText(text: string): string {
  return blocksPlain(parseMarkdown(text)).join('\n')
}
