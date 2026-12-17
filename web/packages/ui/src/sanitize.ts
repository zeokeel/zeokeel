// 富文本的白名单清洗：编辑器载入内容前使用。服务端写入时仍做权威清洗（第 5.5.4 节 richtext）。
// 纯字符串实现，不依赖 DOM：标签白名单、去掉全部属性（链接只保留安全的 href）、补齐未闭合标签。

const ALLOWED = new Set([
  'p',
  'b',
  'strong',
  'i',
  'em',
  'u',
  's',
  'ul',
  'ol',
  'li',
  'a',
  'br',
  'h1',
  'h2',
  'h3',
  'blockquote',
  'code',
  'pre',
])
const VOID = new Set(['br'])
const DROP_WITH_CONTENT = new Set([
  'script',
  'style',
  'iframe',
  'object',
  'embed',
  'template',
  'noscript',
  'textarea',
  'title',
])
const SAFE_HREF = /^(https?:|mailto:)/i

const escapeText = (s: string): string =>
  s
    .replace(/&(?![a-zA-Z]+;|#\d+;|#x[0-9a-fA-F]+;)/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
const escapeAttr = (s: string): string => escapeText(s).replace(/"/g, '&quot;')

function decodeEntities(s: string): string {
  return s
    .replace(/&#(\d+);/g, (_, d: string) => String.fromCodePoint(Number(d)))
    .replace(/&#x([0-9a-f]+);/gi, (_, h: string) => String.fromCodePoint(Number.parseInt(h, 16)))
    .replace(/&quot;/g, '"')
    .replace(/&#39;|&apos;/g, "'")
    .replace(/&lt;/g, '<')
    .replace(/&gt;/g, '>')
    .replace(/&amp;/g, '&')
}

function hrefOf(attrs: string): string | undefined {
  const m = /(?:^|\s)href\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'>]+))/i.exec(attrs)
  if (!m) return undefined
  const raw = m[1] ?? m[2] ?? m[3] ?? ''
  // 去掉控制字符与空白后判断协议，防止 "java\tscript:" 之类的绕过
  // biome-ignore lint/suspicious/noControlCharactersInRegex: 有意匹配控制字符
  const probe = decodeEntities(raw).replace(/[\u0000- ]/g, '')
  return SAFE_HREF.test(probe) ? decodeEntities(raw).trim() : undefined
}

const TOKEN = /<!--[\s\S]*?(?:-->|$)|<\/?([a-zA-Z][a-zA-Z0-9]*)((?:[^>"']|"[^"]*"|'[^']*')*)>/g

/** sanitizeHtml 返回只含白名单标签的 HTML。 */
export function sanitizeHtml(html: string): string {
  let out = ''
  const stack: string[] = []
  let last = 0
  let skipUntil: string | undefined
  TOKEN.lastIndex = 0
  for (let m = TOKEN.exec(html); m !== null; m = TOKEN.exec(html)) {
    const text = html.slice(last, m.index)
    last = TOKEN.lastIndex
    if (!skipUntil) out += escapeText(text)
    const tok = m[0]
    if (tok.startsWith('<!--')) continue
    const name = (m[1] ?? '').toLowerCase()
    const closing = tok.startsWith('</')
    if (skipUntil) {
      if (closing && name === skipUntil) skipUntil = undefined
      continue
    }
    if (DROP_WITH_CONTENT.has(name)) {
      if (!closing && !tok.endsWith('/>')) skipUntil = name
      continue
    }
    if (!ALLOWED.has(name)) continue
    if (VOID.has(name)) {
      if (!closing) out += `<${name}>`
      continue
    }
    if (closing) {
      const i = stack.lastIndexOf(name)
      if (i < 0) continue
      while (stack.length > i) out += `</${stack.pop()}>`
      continue
    }
    if (name === 'a') {
      const href = hrefOf(m[2] ?? '')
      out += href ? `<a href="${escapeAttr(href)}" rel="noopener noreferrer" target="_blank">` : '<a>'
    } else {
      out += `<${name}>`
    }
    stack.push(name)
  }
  if (!skipUntil) out += escapeText(html.slice(last))
  while (stack.length) out += `</${stack.pop()}>`
  return out
}
