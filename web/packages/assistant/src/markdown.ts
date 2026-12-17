import { tableCells as cells, isTableSeparator } from '@zeokeel/ui'

/** 助手回答拆分后的一段：文字或 Markdown 表格（第 14.10 节：数据问答的多行结果以表格回答）。 */
export type MarkdownBlock = { type: 'text'; text: string } | { type: 'table'; header: string[]; rows: string[][] }

const isRow = (line: string) => line.trim().startsWith('|')

/**
 * 把文字中的 GFM 表格（表头行 + 分隔行 + 数据行）拆出来，其余部分按原文保留（去掉首尾空行）。
 * 只识别表格，不解析其他 Markdown 语法。界面渲染已改用 @zeokeel/ui 的 Markdown（ADR-267），本函数保留给只需拆表格的调用方。
 */
export function splitMarkdownTables(text: string): MarkdownBlock[] {
  const lines = text.split('\n')
  const out: MarkdownBlock[] = []
  let buf: string[] = []
  const flush = () => {
    const t = buf.join('\n').replace(/^\n+|\n+$/g, '')
    if (t.trim() !== '') out.push({ type: 'text', text: t })
    buf = []
  }
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i] ?? ''
    const next = lines[i + 1]
    if (isRow(line) && next !== undefined && isTableSeparator(next)) {
      flush()
      const header = cells(line)
      const rows: string[][] = []
      i += 2
      while (i < lines.length && isRow(lines[i] ?? '')) {
        const r = cells(lines[i] ?? '')
        rows.push(header.map((_, k) => r[k] ?? ''))
        i++
      }
      i--
      out.push({ type: 'table', header, rows })
      continue
    }
    buf.push(line)
  }
  flush()
  return out
}
