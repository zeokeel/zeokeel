// 打印（ADR-087，第 12.3.9 节）：模板选择、分批与合并后端返回的打印 HTML。
import type { PrintTemplateDef, UiManifest } from './manifest.ts'

/** 每次调用 <obj>.print 的记录数。 */
export const PRINT_BATCH = 50
/** 合并后的打印内容上限（字节）。 */
export const PRINT_MAX_BYTES = 5 * 1024 * 1024
/** 服务端 PDF 一次最多的记录数（<obj>.print 的 ids 上限）。 */
export const PDF_MAX_IDS = 200

/** 打印模板及其名称（<obj>.print 的 template 参数）。 */
export type NamedPrintTemplate = PrintTemplateDef & { name: string }

/** printTemplatesFor 返回对象的打印模板（manifest 已按读取权限与角色过滤）：单据样式在前（默认选中），标签、清单在后，再按标题排序。 */
export function printTemplatesFor(m: UiManifest, object: string): NamedPrintTemplate[] {
  return Object.entries(m.printTemplates ?? {})
    .filter(([, t]) => t.object === object)
    .map(([name, t]) => ({ ...t, name }))
    .sort(
      (a, b) =>
        Number(a.mode === 'list') - Number(b.mode === 'list') ||
        (a.title ?? a.name).localeCompare(b.title ?? b.name, 'zh-CN') ||
        a.name.localeCompare(b.name),
    )
}

/** chunkIds 去重后按 size 分批。 */
export function chunkIds(ids: readonly string[], size: number): string[][] {
  const uniq = [...new Set(ids)]
  const out: string[][] = []
  for (let i = 0; i < uniq.length; i += size) out.push(uniq.slice(i, i + size))
  return out
}

const DOC_OPEN = '<div class="zk-doc">'
const WATERMARK = '<div class="zk-watermark"'
const PAGE_BREAK = '<div class="zk-pagebreak"></div>'

interface DocParts {
  head: string
  body: string
  tail: string
}

/** split 把一份打印文档拆为：内容之前、内容、内容之后（含水印与 </body></html>）。 */
function split(html: string): DocParts | undefined {
  const start = html.indexOf(DOC_OPEN)
  const end = html.lastIndexOf('</body>')
  if (start < 0 || end < 0) return undefined
  const from = start + DOC_OPEN.length
  const wm = html.lastIndexOf(WATERMARK, end)
  const tailStart = wm > from ? wm : end
  const close = html.lastIndexOf('</div>', tailStart)
  if (close < from) return undefined
  return { head: html.slice(0, from), body: html.slice(from, close), tail: html.slice(close) }
}

/**
 * mergePrintHtml 合并分批取回的打印文档：沿用第一份的样式与水印，记录模式在批之间分页。
 * 超过 PRINT_MAX_BYTES 时抛出 Error('tooLarge')。
 */
export function mergePrintHtml(docs: readonly string[], mode: string | undefined): string {
  let out: string
  if (docs.length <= 1) {
    out = docs[0] ?? ''
  } else {
    const parts = docs.map(split)
    const first = parts[0]
    if (!first || parts.some((p) => !p)) {
      out = docs.join('')
    } else {
      const sep = mode === 'list' ? '' : PAGE_BREAK
      out = first.head + parts.map((p) => p?.body ?? '').join(sep) + first.tail
    }
  }
  if (new TextEncoder().encode(out).length > PRINT_MAX_BYTES) throw new Error('tooLarge')
  return out
}
