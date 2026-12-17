/**
 * 自研轻量代码着色（ADR-334）：按语言的关键字表 + 字符串 / 注释 / 数字扫描，输出带类别的片段，
 * 由 Markdown 组件渲染为 React 元素（不使用 innerHTML）。只追求"看得清结构"，不做完整语法分析。
 */

export type TokenKind = 'kw' | 'str' | 'com' | 'num' | 'lit' | 'attr'
export interface Token {
  k?: TokenKind
  v: string
}

interface LangDef {
  keywords: Set<string>
  literals: Set<string>
  /** 行注释前缀。 */
  line: string[]
  /** 块注释 [开, 闭]。 */
  block?: [string, string]
  /** 字符串引号。 */
  quotes: string[]
  /** 关键字不区分大小写（SQL）。 */
  ci?: boolean
  /** 行首的 `键:` 着色为属性（YAML）。 */
  yamlKeys?: boolean
  /** 后面紧跟 `:` 的字符串着色为属性（JSON）。 */
  jsonKeys?: boolean
  /** `<标签` 与属性（HTML / XML）。 */
  markup?: boolean
}

const words = (s: string) => new Set(s.split(/\s+/).filter(Boolean))

const JS_KW =
  'break case catch class const continue debugger default delete do else export extends finally for function if import in instanceof let new return super switch this throw try typeof var void while with yield async await of static get set from as'
const TS_KW = `${JS_KW} interface type enum implements private public protected readonly abstract declare namespace keyof infer is any unknown never number string boolean object symbol bigint`
const JS_LIT = 'true false null undefined NaN Infinity'

const C_LIKE = { line: ['//'], block: ['/*', '*/'] as [string, string] }

const LANGS: Record<string, LangDef> = {
  js: { keywords: words(JS_KW), literals: words(JS_LIT), quotes: ['"', "'", '`'], ...C_LIKE },
  ts: { keywords: words(TS_KW), literals: words(JS_LIT), quotes: ['"', "'", '`'], ...C_LIKE },
  json: { keywords: words(''), literals: words('true false null'), quotes: ['"'], line: [], jsonKeys: true },
  python: {
    keywords: words(
      'and as assert async await break class continue def del elif else except finally for from global if import in is lambda nonlocal not or pass raise return try while with yield print self',
    ),
    literals: words('True False None'),
    quotes: ['"""', "'''", '"', "'"],
    line: ['#'],
  },
  go: {
    keywords: words(
      'break case chan const continue default defer else fallthrough for func go goto if import interface map package range return select struct switch type var string int int64 int32 float64 bool byte rune error any',
    ),
    literals: words('true false nil iota'),
    quotes: ['"', '`', "'"],
    ...C_LIKE,
  },
  java: {
    keywords: words(
      'abstract assert boolean break byte case catch char class const continue default do double else enum extends final finally float for if implements import instanceof int interface long native new package private protected public return short static super switch synchronized this throw throws try void volatile while var record String',
    ),
    literals: words('true false null'),
    quotes: ['"', "'"],
    ...C_LIKE,
  },
  sql: {
    keywords: words(
      'select from where and or not in is null as join left right inner outer full on group by order having limit offset insert into values update set delete create table alter drop index view distinct union all case when then else end with returning primary key references default exists between like ilike asc desc count sum avg min max',
    ),
    literals: words('true false'),
    quotes: ["'", '"'],
    line: ['--'],
    block: ['/*', '*/'],
    ci: true,
  },
  bash: {
    keywords: words(
      'if then else elif fi for while until do done case esac in function return export local readonly echo cd ls cat grep sed awk sudo exit set unset source',
    ),
    literals: words('true false'),
    quotes: ['"', "'"],
    line: ['#'],
  },
  yaml: {
    keywords: words(''),
    literals: words('true false null yes no on off ~'),
    quotes: ['"', "'"],
    line: ['#'],
    yamlKeys: true,
  },
  css: {
    keywords: words('important media import keyframes from to root'),
    literals: words(''),
    quotes: ['"', "'"],
    line: [],
    block: ['/*', '*/'],
  },
  html: {
    keywords: words(''),
    literals: words(''),
    quotes: ['"', "'"],
    line: [],
    block: ['<!--', '-->'],
    markup: true,
  },
}

const ALIASES: Record<string, string> = {
  javascript: 'js',
  jsx: 'js',
  mjs: 'js',
  typescript: 'ts',
  tsx: 'ts',
  py: 'python',
  python3: 'python',
  golang: 'go',
  sh: 'bash',
  shell: 'bash',
  zsh: 'bash',
  console: 'bash',
  yml: 'yaml',
  xml: 'html',
  svg: 'html',
  vue: 'html',
  scss: 'css',
  less: 'css',
  postgresql: 'sql',
  psql: 'sql',
  mysql: 'sql',
  jsonc: 'json',
  json5: 'json',
}

/** 超过这些规模不着色（避免长代码拖慢流式渲染）。 */
const MAX_LINES = 2000
const MAX_CHARS = 100_000

const IDENT_START = /[A-Za-z_$]/
const IDENT = /[A-Za-z0-9_$]/
const NUM = /^(0[xX][0-9a-fA-F_]+|\d[\d_]*(\.\d+)?([eE][+-]?\d+)?)/

/** 规范化语言名；不支持时返回 undefined。 */
export function highlightLang(lang: string): string | undefined {
  const l = lang.trim().toLowerCase()
  const key = ALIASES[l] ?? l
  return LANGS[key] ? key : undefined
}

/** 把代码切成带类别的片段；未知语言或过长时返回 null（按纯文本显示）。拼接所有片段的 v 等于原文。 */
export function highlightCode(lang: string, code: string): Token[] | null {
  const key = highlightLang(lang)
  if (!key) return null
  if (code.length > MAX_CHARS) return null
  let lines = 1
  for (let i = 0; i < code.length; i++) if (code.charCodeAt(i) === 10 && ++lines > MAX_LINES) return null
  const def = LANGS[key] as LangDef
  const out: Token[] = []
  let plain = ''
  const flush = () => {
    if (plain) out.push({ v: plain })
    plain = ''
  }
  const emit = (k: TokenKind, v: string) => {
    flush()
    out.push({ k, v })
  }
  let lineStart = true
  let i = 0
  const n = code.length
  while (i < n) {
    const ch = code[i] as string
    if (ch === '\n') {
      plain += ch
      i++
      lineStart = true
      continue
    }
    // YAML 行首的键
    if (def.yamlKeys && lineStart) {
      const m = /^([ \t]*(?:- )?)([A-Za-z0-9_.\-/]+)(?=:(\s|$))/.exec(code.slice(i, i + 256))
      if (m) {
        plain += m[1]
        emit('attr', m[2] as string)
        i += (m[0] as string).length
        lineStart = false
        continue
      }
    }
    if (ch !== ' ' && ch !== '\t') lineStart = false
    if (def.block && code.startsWith(def.block[0], i)) {
      const end = code.indexOf(def.block[1], i + def.block[0].length)
      const stop = end < 0 ? n : end + def.block[1].length
      emit('com', code.slice(i, stop))
      i = stop
      continue
    }
    const lc = def.line.find((p) => code.startsWith(p, i))
    if (lc && (lc !== '#' || i === 0 || /\s/.test(code[i - 1] as string))) {
      const end = code.indexOf('\n', i)
      const stop = end < 0 ? n : end
      emit('com', code.slice(i, stop))
      i = stop
      continue
    }
    const q = def.quotes.find((p) => code.startsWith(p, i))
    if (q) {
      let j = i + q.length
      while (j < n) {
        if (code[j] === '\\' && q.length === 1) {
          j += 2
          continue
        }
        if (code.startsWith(q, j)) {
          j += q.length
          break
        }
        // 单引号 / 双引号字符串不跨行（未闭合时止于行尾）
        if (code[j] === '\n' && q.length === 1 && q !== '`') break
        j++
      }
      const v = code.slice(i, Math.min(j, n))
      if (def.jsonKeys && /^\s*:/.test(code.slice(j, j + 16))) emit('attr', v)
      else emit('str', v)
      i = Math.min(j, n)
      continue
    }
    if (def.markup && ch === '<') {
      const m = /^<\/?[A-Za-z][\w:-]*/.exec(code.slice(i, i + 128))
      if (m) {
        emit('kw', m[0])
        i += m[0].length
        continue
      }
    }
    if (/[0-9]/.test(ch) && !IDENT.test(code[i - 1] ?? ' ')) {
      const m = NUM.exec(code.slice(i, i + 64))
      if (m) {
        emit('num', m[0])
        i += m[0].length
        continue
      }
    }
    if (IDENT_START.test(ch) && !IDENT.test(code[i - 1] ?? ' ')) {
      let j = i + 1
      while (j < n && IDENT.test(code[j] as string)) j++
      const w = code.slice(i, j)
      const probe = def.ci ? w.toLowerCase() : w
      if (def.markup && /^\s*=/.test(code.slice(j, j + 8))) emit('attr', w)
      else if (def.keywords.has(probe)) emit('kw', w)
      else if (def.literals.has(probe)) emit('lit', w)
      else plain += w
      i = j
      continue
    }
    plain += ch
    i++
  }
  flush()
  return out
}
