// 文件大小显示（1024 进制）的统一样式：文件预览、平台管理（运行日志 / 用量）与记录附件共用一套实现。

/** 文件大小显示风格。 */
export type FileSizeStyle = 'preview' | 'compact' | 'fixed'

export interface FormatFileSizeOptions {
  /**
   * 显示风格：
   * - 'preview'（默认）：文件预览现有写法——KB 小于 10 时保留 1 位小数，否则取整；MB / GB 最多 1 位小数并省略 .0；
   * - 'compact'：最多 1 位小数并省略 .0，支持到 TB（控制台 shared/bytes.ts 的 formatBytes 口径：0 B / 1.5 KB / 1 MB / 1.5 GB）；
   * - 'fixed'：KB / MB / GB 固定 1 位小数（记录附件 files.ts 的 formatSize 口径：512 B / 2.0 KB / 3.0 MB）。
   */
  style?: FileSizeStyle
}

/** formatFileSize：字节数 → 人类可读大小；非有限数或负数视为 0（0 B）。 */
export function formatFileSize(bytes: number, opts: FormatFileSizeOptions = {}): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B'
  switch (opts.style ?? 'preview') {
    case 'compact':
      return formatCompact(bytes)
    case 'fixed':
      return formatFixed(bytes)
    default:
      return formatPreview(bytes)
  }
}

const KB = 1024
const MB = 1024 * 1024
const GB = 1024 * 1024 * 1024

function formatPreview(n: number): string {
  if (n < KB) return `${n} B`
  if (n < MB) return `${(n / KB).toFixed(n < 10 * KB ? 1 : 0)} KB`
  if (n < GB) return `${(n / MB).toFixed(n < 10 * MB ? 1 : 0).replace(/\.0$/, '')} MB`
  return `${(n / GB).toFixed(1).replace(/\.0$/, '')} GB`
}

const COMPACT_UNITS = ['KB', 'MB', 'GB', 'TB'] as const

function formatCompact(bytes: number): string {
  if (bytes < KB) return `${Math.round(bytes)} B`
  let value = bytes / KB
  let i = 0
  while (value >= KB && i < COMPACT_UNITS.length - 1) {
    value /= KB
    i++
  }
  const rounded = Math.round(value * 10) / 10
  const text = Number.isInteger(rounded) ? String(rounded) : rounded.toFixed(1)
  return `${text} ${COMPACT_UNITS[i]}`
}

function formatFixed(n: number): string {
  if (n < KB) return `${n} B`
  if (n < MB) return `${(n / KB).toFixed(1)} KB`
  if (n < GB) return `${(n / MB).toFixed(1)} MB`
  return `${(n / GB).toFixed(1)} GB`
}
