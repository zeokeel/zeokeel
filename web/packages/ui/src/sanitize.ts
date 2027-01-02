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

/** sanitizeHtml 返回只含白名单标签的 HTML。 */
export function sanitizeHtml(html: string): string {
  let out = ''
  const stack: string[] = []
  let skipUntil: string | undefined
  let textStart = 0
  let i = 0
  const flushText = (end: number) => {
    if (!skipUntil && end > textStart) out += escapeText(html.slice(textStart, end))
    textStart = end
  }
  while (i < html.length) {
    const lt = html.indexOf('<', i)
    if (lt < 0) break
    if (html.startsWith('<!--', lt)) {
      flushText(lt)
      const end = html.indexOf('-->', lt + 4)
      i = end < 0 ? html.length : end + 3
      textStart = i
      continue
    }
    let p = lt + 1
    let closing = false
    if (html.charAt(p) === '/') {
      closing = true
      p++
    }
    if (!isAsciiLetter(html.charCodeAt(p))) {
      i = lt + 1
      continue
    }
    const nameStart = p
    while (p < html.length && isNameChar(html.charCodeAt(p))) p++
    const name = html.slice(nameStart, p).toLowerCase()
    let q = p
    let quote = ''
    while (q < html.length) {
      const c = html.charAt(q)
      if (quote) {
        if (c === quote) quote = ''
      } else if (c === '"' || c === "'") {
        quote = c
      } else if (c === '>') {
        break
      }
      q++
    }
    if (q >= html.length) {
      i = lt + 1
      continue
    }
    const attrs = html.slice(p, q)
    let attrEnd = attrs.length
    while (attrEnd > 0 && isSpaceChar(attrs.charAt(attrEnd - 1))) attrEnd--
    const selfClosing = attrEnd > 0 && attrs.charAt(attrEnd - 1) === '/'
    flushText(lt)
    i = q + 1
    textStart = i
    if (skipUntil) {
      if (closing && name === skipUntil) skipUntil = undefined
      continue
    }
    if (DROP_WITH_CONTENT.has(name)) {
      if (!closing && !selfClosing) skipUntil = name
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
      const href = hrefOf(attrs)
      out += href ? `<a href="${escapeAttr(href)}" rel="noopener noreferrer" target="_blank">` : '<a>'
    } else {
      out += `<${name}>`
    }
    stack.push(name)
  }
  if (!skipUntil && textStart < html.length) out += escapeText(html.slice(textStart))
  while (stack.length) out += `</${stack.pop()}>`
  return out
}

function isAsciiLetter(code: number): boolean {
  return (code >= 65 && code <= 90) || (code >= 97 && code <= 122)
}

function isNameChar(code: number): boolean {
  return isAsciiLetter(code) || (code >= 48 && code <= 57)
}

function isSpaceChar(ch: string): boolean {
  return /\s/.test(ch)
}
