/**
 * 富渲染的懒加载（ADR-334）：KaTeX 与 Mermaid 只经动态 import() 加载，构建产物中是独立 chunk，不进入首屏。
 * 结果按源码缓存：流式输出中同一段公式 / 图重新渲染时直接复用，不闪烁。
 */

const mathCache = new Map<string, string>()
const CACHE_MAX = 500

function remember(cache: Map<string, string>, key: string, value: string): string {
  if (cache.size >= CACHE_MAX) {
    const first = cache.keys().next().value
    if (first !== undefined) cache.delete(first)
  }
  cache.set(key, value)
  return value
}

/** 已缓存的公式（同步取，避免组件首帧闪烁）。 */
export function cachedMath(tex: string, display: boolean): string | undefined {
  return mathCache.get(`${display ? 'D' : 'I'}${tex}`)
}

/**
 * 公式 → MathML 字符串（浏览器原生排版，不需要 KaTeX 的样式与字体）。
 * trust: false 禁用 \href、\url、\includegraphics 等；throwOnError: false 时错误以红字原文显示。
 */
export async function renderMath(tex: string, display: boolean): Promise<string> {
  const key = `${display ? 'D' : 'I'}${tex}`
  const hit = mathCache.get(key)
  if (hit !== undefined) return hit
  const katex = (await import('katex')).default
  const out = katex.renderToString(tex, {
    displayMode: display,
    output: 'mathml',
    throwOnError: false,
    trust: false,
    strict: 'ignore',
    maxSize: 50,
    maxExpand: 500,
  })
  return remember(mathCache, key, out)
}

export interface MermaidResult {
  /** data:image/svg+xml 地址（以 <img> 显示，图中脚本不会执行）。 */
  src: string
  width: number
  height: number
}

const mermaidCache = new Map<string, MermaidResult | Error>()
let queue: Promise<unknown> = Promise.resolve()
let seq = 0

export function cachedMermaid(code: string, dark: boolean): MermaidResult | Error | undefined {
  return mermaidCache.get(`${dark ? 'D' : 'L'}${code}`)
}

/** Mermaid 源码 → SVG（strict、无 HTML 标签）。mermaid 的配置是全局的，渲染串行执行。 */
const OPEN: Record<string, string> = { '[': ']', '{': '}', '(': ')' }

/**
 * 流程图标签里的 ">" 转为 Mermaid 实体 #gt;：纯文本标签（htmlLabels: false）会把裸 ">" 吞掉，
 * "金额 > 5000?" 显示成 "金额 5000?"。只处理 flowchart / graph 中方括号、花括号、圆括号、引号与 |连线文字| 之内的字符，
 * 箭头（-->、==>）与非对称节点形状（A>文字]）不受影响。
 */
export function escapeMermaidLabels(code: string): string {
  if (!/^\s*(?:flowchart|graph)\b/.test(code)) return code
  let out = ''
  const stack: string[] = []
  let quote = false
  let pipe = false
  for (const ch of code) {
    const inLabel = stack.length > 0 || quote || pipe
    if (ch === '>' && inLabel) {
      out += '#gt;'
      continue
    }
    if (ch === '\n') {
      stack.length = 0
      quote = false
      pipe = false
    } else if (ch === '"') quote = !quote
    else if (!quote) {
      if (ch === '|' && stack.length === 0) pipe = !pipe
      else if (!pipe && OPEN[ch]) stack.push(OPEN[ch] as string)
      else if (!pipe && ch === stack.at(-1)) stack.pop()
    }
    out += ch
  }
  return out
}

export function renderMermaid(code: string, dark: boolean): Promise<MermaidResult> {
  const key = `${dark ? 'D' : 'L'}${code}`
  const hit = mermaidCache.get(key)
  if (hit instanceof Error) return Promise.reject(hit)
  if (hit) return Promise.resolve(hit)
  const job = queue.then(async () => {
    const mermaid = (await import('mermaid')).default
    mermaid.initialize({
      startOnLoad: false,
      securityLevel: 'strict',
      theme: dark ? 'dark' : 'default',
      htmlLabels: false,
      flowchart: { htmlLabels: false },
      suppressErrorRendering: true,
      fontFamily: 'system-ui, -apple-system, "PingFang SC", "Microsoft YaHei", sans-serif',
    })
    try {
      const src = escapeMermaidLabels(code)
      await mermaid.parse(src)
      seq += 1
      const { svg } = await mermaid.render(`zk-mermaid-${seq}`, src)
      const vb = /viewBox="[-\d.]+ [-\d.]+ ([\d.]+) ([\d.]+)"/.exec(svg)
      const res: MermaidResult = {
        src: `data:image/svg+xml;charset=utf-8,${encodeURIComponent(svg)}`,
        width: vb ? Math.ceil(Number(vb[1])) : 0,
        height: vb ? Math.ceil(Number(vb[2])) : 0,
      }
      mermaidCache.set(key, res)
      return res
    } catch (e) {
      const err = e instanceof Error ? e : new Error(String(e))
      mermaidCache.set(key, err)
      throw err
    }
  })
  queue = job.catch(() => undefined)
  return job
}
