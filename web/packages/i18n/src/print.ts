import type { Widen } from './widen.ts'

// 打印对话框（规格第 12.3.9 节，ADR-087）。
export const printZhCN = {
  print: {
    button: '打印',
    title: '打印{{object}}',
    template: '打印样式',
    paper: '{{size}} {{orientation}}',
    portrait: '纵向',
    landscape: '横向',
    count: '共 {{count}} 份',
    loading: '正在生成打印内容…',
    progress: '正在生成打印内容（{{done}} / {{total}}）…',
    skipped: '{{count}} 条记录无法打印（没有查看权限或已删除）',
    tooLarge: '内容太多，无法一次打印，请减少选中的记录后重试',
    tooManyPdf: '一次最多下载 {{max}} 条记录的 PDF，请减少选中的记录',
    print: '打印',
    pdf: '下载 PDF',
    pdfDone: 'PDF 已生成，开始下载',
    hint: '在打印窗口中可选择打印机，也可以选择 “另存为 PDF”。',
    failed: '无法生成打印内容：{{reason}}',
    none: '没有可打印的记录',
  },
}

export const printEnUS: Widen<typeof printZhCN> = {
  print: {
    button: 'Print',
    title: 'Print {{object}}',
    template: 'Layout',
    paper: '{{size}} {{orientation}}',
    portrait: 'portrait',
    landscape: 'landscape',
    count: '{{count}} copies',
    loading: 'Preparing the printout…',
    progress: 'Preparing the printout ({{done}} / {{total}})…',
    skipped: '{{count}} records cannot be printed (no access or deleted)',
    tooLarge: 'Too much content to print at once. Select fewer records and try again',
    tooManyPdf: 'PDF download is limited to {{max}} records at a time. Select fewer records',
    print: 'Print',
    pdf: 'Download PDF',
    pdfDone: 'PDF is ready, downloading',
    hint: 'In the print window you can choose a printer or "Save as PDF".',
    failed: 'Could not prepare the printout: {{reason}}',
    none: 'Nothing to print',
  },
}
